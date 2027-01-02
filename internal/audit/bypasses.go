package audit

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/classification"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/httpapi"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/settings"
	"github.com/jarrod-lowe/rdk/internal/sharedbus"
)

// Bypass is one thing that is less safe than rdk's own default. It is in another part of the report, too.
type Bypass struct {
	Type string `json:"type"`
	// Resource is the definition that it is about. It is empty for what is about the whole project.
	Resource string `json:"resource,omitempty"`
	// File is empty for what one run of the pipeline does.
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	Setting string `json:"setting,omitempty"`
	// About is what it is, where no setting says so: a call, a rule, a vulnerability.
	About   string `json:"about,omitempty"`
	Value   any    `json:"value,omitempty"`
	Default any    `json:"rdk_default,omitempty"`
	// Environments are those that it holds in, for what can differ between them. While there are none, they are types.
	Environments []string `json:"environments,omitempty"`
	// Until is the last day of it.
	Until string `json:"until,omitempty"`
	// StartedBy and Run are who started the run of the pipeline that it is about, and its address.
	StartedBy string `json:"started_by,omitempty"`
	Run       string `json:"run,omitempty"`
	// Reason is the author's, or null if none is written.
	Reason *string `json:"reason"`
}

// The bypasses that no value of a field says by itself. The others have their names from schema.LessSafe.
const (
	openCall       = "open-call"
	ownPermissions = "own-permissions" // also of a field
	acceptedFound  = "finding-accepted"
	acceptedSecret = "secret-accepted"
	checkSettings  = "check-settings-own"
	ruleOff        = "rule-switched-off"
	noReviewers    = "production-without-reviewers"
	rolloutSkipped = "rollout-bypassed"
	auditElsewhere = "audit-place-own"

	sharedEverywhere = "shared-in-every-environment"
	sharedWithAny    = "shared-with-any-project"
	sharedUnchecked  = "shared-events-unchecked" // also of a field
)

// groups are what people see the bypasses under, in this order. A test finds a bypass of a field that is in none.
var groups = []struct {
	title string
	types []string
}{
	{"Protection turned off", []string{"deletion-protection-off", "account-local-off", "versions-off", "backups-off", "key-rotation-off", "capacity-unlimited"}},
	{"Alarms and logins", []string{"alarms-silent", "test-logins"}},
	{"Open to anyone", []string{openCall}},
	{"Permissions", []string{ownPermissions}},
	{"Events for other projects", []string{sharedEverywhere, sharedWithAny, sharedUnchecked}},
	{"Data classification", []string{policy.FindingException, policy.FindingLowered, schema.ClassificationLowered}},
	{"Schemas", []string{policy.NoSchemaAccepted, policy.NoSchemaLowered}},
	{"Packages", []string{"new-package"}},
	{"Accepted findings", []string{acceptedFound, acceptedSecret}},
	{"Checks changed", []string{checkSettings}},
	{"Comments", []string{ruleOff}},
	{"Deployment", []string{rolloutSkipped, noReviewers, policy.RolloutAtOnce, policy.RolloutNoCalls}},
	{"The audit itself", []string{"audit-unanswered-continues", auditElsewhere}},
}

func groupOf(bypass string) int {
	for i, g := range groups {
		if slices.Contains(g.types, bypass) {
			return i
		}
	}
	return len(groups)
}

// elsewhere are the bypasses of fields that are found in another way, as that knows more of them.
var elsewhere = []string{ownPermissions, sharedUnchecked, policy.FindingException, policy.FindingLowered, schema.ClassificationLowered, policy.NoSchemaAccepted, policy.NoSchemaLowered}

// bypasses lists what is less safe, out of what the rest of the report has.
func (b *builder) bypasses() {
	add := func(x Bypass) { b.report.Bypasses = append(b.report.Bypasses, x) }
	for _, d := range b.project.Definitions {
		b.ofSettings(d)
	}
	for _, d := range b.project.Definitions {
		b.ofCalls(d)
	}
	for _, p := range b.report.Permissions {
		about := "for what runs: "
		if p.For == deploying {
			about = "for deploying: "
		}
		add(Bypass{Type: ownPermissions, Resource: p.Definition, File: p.File, Setting: p.setting,
			About: about + strings.Join(p.Actions, ", ") + " on " + strings.Join(p.Resources, ", "), Reason: p.Reason})
	}
	b.ofSharedEvents()
	b.ofClassifications()
	b.ofSchemas()
	for _, c := range b.report.Checks {
		switch {
		case c.Type == accepted && c.Check == secretScanner:
			about := "a finding of " + c.Check
			if c.ID != "" {
				about = fmt.Sprintf("%s, at %s:%d", c.ID, c.In, c.At)
			}
			add(Bypass{Type: acceptedSecret, File: c.File, Line: c.Line, About: about})
		case c.Type == accepted:
			add(Bypass{Type: acceptedFound, File: c.File, Line: c.Line, About: c.ID, Until: c.Until, Reason: c.Reason})
		case c.Type == ownSettings && *c.Used:
			add(Bypass{Type: checkSettings, File: c.File, About: "it takes the place of rdk's settings for " + c.Check})
		case c.Type == comment:
			about := c.Form
			if len(c.Rules) > 0 {
				about += ": " + strings.Join(c.Rules, ", ")
			}
			add(Bypass{Type: ruleOff, File: c.File, Line: c.Line, About: about, Reason: c.Reason})
		}
	}
	for _, f := range b.report.Environments {
		var without []string
		for _, e := range f.Environments {
			if e.Type == naming.TypeProd && len(e.Reviewers) == 0 {
				without = append(without, e.Name)
			}
		}
		if len(without) > 0 {
			add(Bypass{Type: noReviewers, File: f.File, Setting: "reviewers", Environments: without})
		}
	}
	b.ofAudit()
	slices.SortStableFunc(b.report.Bypasses, func(x, y Bypass) int { return groupOf(x.Type) - groupOf(y.Type) })
}

// ofSettings is each setting of a definition that has a less safe value (schema.LessSafe), once for each value and file
// that gives it. A value that rdk has by itself is never one.
func (b *builder) ofSettings(d parse.Definition) {
	fields := map[string]schema.Field{}
	project := map[string]bool{}
	for _, r := range b.rows(d) {
		fields[r.Name], project[r.Name] = r.Setting.Field(), r.Setting.OfProject()
	}
	k, _ := kind.Lookup(d.Kind)
	marked(k.Schema().Fields, d.Attrs, nil, fields)
	for _, have := range b.report.Definitions {
		if have.File != fileOf(d) {
			continue
		}
		for _, s := range have.Settings {
			says := fields[s.Setting].LessSafe
			if !s.Differs || s.Unused != "" || !says.Than(s.Value, s.Default) || slices.Contains(elsewhere, says.Bypass) {
				continue
			}
			x := Bypass{Type: says.Bypass, Resource: d.Name, Setting: s.Setting, Value: s.Value, Default: s.Default, Environments: []string{s.Environment}}
			if s.From != nil {
				x.File = *s.From
			}
			if project[s.Setting] {
				x.Resource = "" // a policy says it once, for all that have it
			}
			items, isList := s.Value.([]any)
			if !isList || len(says.Values) > 0 {
				b.add(x)
				continue
			}
			x.Environments = nil         // such a list is the same in all of them
			for i, item := range items { // each has a reason of its own, if the kind asks for one
				x.Setting, x.Value, x.Reason = fmt.Sprintf("%s[%d]", s.Setting, i), item, nil
				if fields, ok := item.(map[string]any); ok {
					why, _ := fields["reason"].(string)
					x.Reason = reason(why)
				}
				b.add(x)
			}
		}
	}
}

// ofAudit is what makes the audit itself say less. It is about no definition, so no settings of one have it.
func (b *builder) ofAudit() {
	for _, e := range b.envs {
		says := b.project.Settings.Audit(e.Type)
		if len(says.Address) == 0 {
			continue // nobody is asked, so there is no answer to miss
		}
		for _, f := range policy.AuditFields() {
			if f.Name != policy.AuditUnanswered {
				continue
			}
			is, own := says.Unanswered[0], settings.Default(f, e.Type)
			if f.LessSafe.Has(is.Value) && !same(is.Value, own) {
				b.add(Bypass{Type: f.LessSafe.Bypass, File: is.Source.Path(apply.DefsDir), Setting: f.Name, Value: is.Value, Default: own, Environments: []string{e.Name}})
			}
		}
		if shared, ok := says.InPlaceOfShared(); ok {
			is := says.Address[0]
			b.add(Bypass{Type: auditElsewhere, File: is.Source.ChosenPath(apply.DefsDir), Setting: "defaults.place", Value: is.Value,
				About: fmt.Sprintf("reports go to another place than the shared one, %v", shared.Value), Environments: []string{e.Name}})
		}
	}
}

// add adds a bypass, or its environment to the same one.
func (b *builder) add(x Bypass) {
	n := slices.IndexFunc(b.report.Bypasses, func(y Bypass) bool {
		return x.Type == y.Type && x.Resource == y.Resource && x.Setting == y.Setting && x.File == y.File && same(x.Value, y.Value) && same(x.Default, y.Default)
	})
	if n < 0 {
		b.report.Bypasses = append(b.report.Bypasses, x)
		return
	}
	y := &b.report.Bypasses[n]
	for _, e := range x.Environments {
		if !slices.Contains(y.Environments, e) {
			y.Environments = append(y.Environments, e)
		}
	}
}

// marked adds the fields that walk makes settings of, by the names that it gives them.
func marked(fields []schema.Field, attrs map[string]any, at []string, to map[string]schema.Field) {
	for _, f := range fields {
		mark(f, attrs[f.Name], append(slices.Clone(at), f.Name), to)
	}
}

func mark(f schema.Field, v any, at []string, to map[string]schema.Field) {
	inside, _ := v.(map[string]any)
	switch {
	case f.Type == schema.ObjectType && inside != nil:
		marked(f.Fields, inside, at, to)
	case f.Type == schema.MapType && inside != nil:
		for key, value := range inside {
			mark(*f.Item, value, append(slices.Clone(at), key), to)
		}
	default:
		if name := schema.SettingName(at...); to[name].Name == "" {
			to[name] = f
		}
	}
}

// ofCalls is the calls of an API that anyone may make.
func (b *builder) ofCalls(d parse.Definition) {
	k, ok := kind.Lookup(d.Kind)
	api, is := k.(httpapi.Kind)
	if !ok || !is {
		return
	}
	about, err := api.API(d.Attrs)
	if err != nil {
		return // unreachable: the document has been read
	}
	for _, c := range about.Copies {
		for _, call := range c.Document.Calls {
			if open, why := call.Open(); open {
				b.report.Bypasses = append(b.report.Bypasses, Bypass{Type: openCall, Resource: d.Name, File: c.File, Line: call.At.Line,
					About: call.RouteKey() + " (" + call.OperationID + ")", Reason: reason(why)})
			}
		}
	}
}

// ofSharedEvents is each description of roles outside the project that is wider than it should be (DD-91), and the check of them
// that is switched off.
func (b *builder) ofSharedEvents() {
	for _, d := range b.project.Definitions {
		for _, p := range sharedbus.Of(d) {
			for _, g := range p.Roles {
				x := Bypass{Resource: d.Name, File: fileOf(d), Setting: g.Field}
				if g.Everywhere() {
					x.Type, x.About = sharedEverywhere, "one role could have these events in every environment: "+strings.Join(p.Events, ", ")
					b.report.Bypasses = append(b.report.Bypasses, x)
				}
				if g.AnyProject() {
					x.Type, x.About = sharedWithAny, "it names no project, so roles of any could have these events: "+strings.Join(p.Events, ", ")
					b.report.Bypasses = append(b.report.Bypasses, x)
				}
			}
		}
	}
	for _, k := range kind.All() {
		for _, f := range k.Schema().Findings {
			file, from, given := b.project.Settings.FindingFrom(k.Name(), f.Name)
			if is := b.project.Settings.FindingLevel(k.Name(), f.Name); given && f.LessSafe.Has(is) {
				b.report.Bypasses = append(b.report.Bypasses, Bypass{Type: f.LessSafe.Bypass, File: from.Path(apply.DefsDir, file), Setting: policy.FindingsField + "." + f.Name, Value: is, Default: f.RdkDefault})
			}
		}
	}
}

// ofClassifications is the levels that are lower than rdk's own, and the data that is said to be less than its sender's.
func (b *builder) ofClassifications() {
	for _, l := range b.project.Classes.Levels() {
		if !l.Loosened() {
			continue
		}
		x := Bypass{Type: policy.FindingLowered, File: l.Shared.Path(apply.DefsDir, l.File), Setting: l.Field, About: l.Finding.Name, Value: l.Level, Default: l.Finding.Default, Reason: reason(l.Reason)}
		switch {
		case l.Resource != "":
			x.Type, x.Resource = policy.FindingException, l.Resource
			if l.Accepted != "" {
				x.About += " in " + l.Accepted.String()
			}
		case l.Kind != "":
			x.About += " for the kind " + l.Kind
		}
		b.report.Bypasses = append(b.report.Bypasses, x)
	}
	files := map[string]parse.Definition{}
	for _, d := range b.project.Definitions {
		files[d.Name] = d
	}
	for _, s := range classification.Statements(b.project.Definitions) {
		if len(s.LoweredFrom) == 0 {
			continue
		}
		file := s.File // of a document it is from the root already
		if d := files[s.Definition]; file == d.File {
			file = fileOf(d)
		}
		about := "the data between it and " + s.To
		switch {
		case s.Result:
			about = "its result"
		case s.Record == schema.LogsName:
			about = "what it logs"
		case s.Record == schema.TracesName:
			about = "its traces"
		case s.What != "":
			about = "the data of " + s.What
		}
		b.report.Bypasses = append(b.report.Bypasses, Bypass{Type: schema.ClassificationLowered, Resource: s.Definition, File: file, Line: s.Line,
			About: about + ", lowered from " + strings.Join(s.LoweredFrom, ", "), Value: s.Class, Reason: reason(s.Reason)})
	}
}

// ofSchemas is where less is made of a place without a schema than in the rest of the project, or than a shared policy does.
// rdk itself makes nothing of it, so the value to compare with is that one, and not rdk's.
func (b *builder) ofSchemas() {
	for _, l := range b.project.SchemaRules.Lowered() {
		x := Bypass{Type: policy.NoSchemaLowered, File: l.Shared.Path(apply.DefsDir, l.File), Setting: l.Field, About: l.Finding.Name, Value: l.Level.Level, Reason: reason(l.Reason)}
		switch {
		case l.Resource != "":
			x.Type, x.Resource = policy.NoSchemaAccepted, l.Resource
		case l.Kind != "":
			x.About += " for the kind " + l.Kind
		}
		x.About += ", which is otherwise " + l.From
		b.report.Bypasses = append(b.report.Bypasses, x)
	}
}

// text is a value in words, on one line. The reason in it is for another line.
func text(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case map[string]any:
		var out []string
		for _, key := range slices.Sorted(maps.Keys(v)) {
			if key != "reason" {
				out = append(out, text(v[key]))
			}
		}
		return strings.Join(out, ", ")
	}
	out, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(out)
}
