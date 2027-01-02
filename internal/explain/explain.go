// Package explain says what each setting of a resource comes to in each environment, and
// which file says so (DD-31). It only reads the definitions, and for where alarms go the deployment files too. The values are those that
// rdk apply uses, as internal/settings decides both.
package explain

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jarrod-lowe/rdk/internal/classification"
	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/environment"
	"github.com/jarrod-lowe/rdk/internal/kind/externalpolicies"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/settings"
	"github.com/jarrod-lowe/rdk/internal/sharedpolicies"
)

// Explanation is the answer in its two forms: a table for a person, and a record for each
// setting in each environment for a script.
type Explanation struct {
	Text    diag.Diagnostic
	Records []diag.Diagnostic
}

// Resource explains one resource, in the environment with the given name, or in all of
// them if it is empty. The warnings are of files in dir that were passed over, one of
// which may be what the user is looking for, so they are returned with an error too.
func Resource(store repofs.Store, dir, name, env string) (Explanation, []diag.Diagnostic, error) {
	defs, warnings, err := parse.Dir(store, dir)
	if err != nil {
		return Explanation{}, warnings, err
	}
	defs = connect.WithConnections(defs, kind.Lookup)
	defs, unread := sharedpolicies.Read(store, defs)
	classes, found := classification.Resolve(defs)
	found = classification.Mistakes(found) // rdk apply says what has no classification, and so does the table
	rules, wrongRules := classification.ResolveSchemaRules(defs)
	found = append(found, wrongRules...)
	for _, d := range defs {
		if err := connect.Error(unread); err != nil && d.Name == name && d.Kind == externalpolicies.Name {
			return Explanation{}, warnings, err
		}
		if d.Name == name && (audits(d) || slices.ContainsFunc(d.Shared, audits)) {
			x, err := audit(defs, dir, d, env, append(unread, found...))
			if err == nil && slices.ContainsFunc(d.Shared, classifies) { // a source can have both
				more := classifications(dir, d, classes, rules)
				x.Text.Summary += "\n\n" + more.Text.Summary
				x.Records = append(x.Records, more.Records...)
			}
			return x, warnings, err
		}
		if d.Name != name || !classifies(d) && !slices.ContainsFunc(d.Shared, classifies) {
			continue
		}
		if _, _, err := columns(defs, dir, env); err != nil {
			return Explanation{}, warnings, err
		}
		if err := connect.Error(unread); err != nil {
			return Explanation{}, warnings, err
		}
		if err := connect.Error(found); err != nil {
			return Explanation{}, warnings, err
		}
		return classifications(dir, d, classes, rules), warnings, nil
	}
	d, err := find(defs, dir, name)
	if err != nil {
		return Explanation{}, warnings, err
	}
	t := table{dir: dir, def: d, one: env != ""}
	if t.columns, t.byType, err = columns(defs, dir, env); err != nil {
		return Explanation{}, warnings, err
	}
	if err := connect.Error(unread); err != nil {
		return Explanation{}, warnings, err
	}
	// With anything in a policy that rdk apply refuses, no value is certain.
	resolved, wrong := settings.Resolve(defs)
	if err := connect.Error(append(wrong, found...)); err != nil {
		return Explanation{}, warnings, err
	}
	var files []deployment.File
	if k, _ := kind.Lookup(d.Kind); kind.AlarmsOf(k, d.Attrs) {
		var more []diag.Diagnostic
		if files, more, err = deployment.Load(store, deployment.DefaultDir); err != nil {
			return Explanation{}, warnings, err
		}
		warnings = append(warnings, more...)
	}
	t.rows = Rows(dir, d, resolved, files, t.columns)
	for _, v := range resolved.Variables(d.Name) { // a definition's own, which nothing is behind
		r := Row{Name: v.Name}
		for _, e := range t.columns {
			r.Cells = append(r.Cells, []settings.Value{v.For(e.Type)})
		}
		t.rows = append(t.rows, r)
	}
	unclassified, class := "", ""
	for _, r := range classes.Resources() {
		if !classes.Any() || r.Name != d.Name {
			continue
		}
		if r.Class == "" {
			unclassified = notClassified[r.Level.Level]
			if r.Level.Shared != (settings.Shared{}) {
				unclassified += ": " + r.Level.Finding.Name + " is " + r.Level.Level + " in " + r.Level.Shared.Says(dir, r.Level.File)
			}
			continue
		}
		row := Row{Name: schema.DataClassification}
		for range t.columns {
			row.Cells = append(row.Cells, []settings.Value{{Value: r.Class, Source: settings.Source{File: d.File}}})
		}
		t.rows = append(t.rows, row)
		for _, c := range classes.Classes() {
			if c.Name == r.Class && c.Shared != (settings.Shared{}) {
				class = "the classification " + c.Name + " is from " + c.Shared.Says(dir, c.File)
			}
		}
	}
	if len(t.rows) == 0 {
		says := diag.Diagnostic{Code: diag.CodeExplained,
			Summary: fmt.Sprintf("no policy can give a value to a resource of this kind: each setting is as %s/%s says, or is rdk's own default", dir, d.File),
			Attrs:   []diag.Attr{diag.Str("resource", d.Name), diag.Str("kind", d.Kind)}}
		if unclassified != "" {
			says.Summary += "\n\n" + unclassified
		}
		for _, more := range stated(d) {
			says.Summary += "\n\n" + more
		}
		return Explanation{says, []diag.Diagnostic{says}}, warnings, nil
	}
	text, records := t.text(), t.records()
	note := func(says string) {
		text += "\n\n" + says
		records = append(records, diag.Diagnostic{Code: diag.CodeExplained, Summary: says,
			Attrs: []diag.Attr{diag.Str("resource", d.Name), diag.Str("kind", d.Kind)}})
	}
	for _, says := range []string{class, unclassified} {
		if says != "" {
			note(says)
		}
	}
	for _, says := range stated(d) {
		note(says)
	}
	k, _ := kind.Lookup(d.Kind)
	if n, ok := k.(kind.Noter); ok {
		note(n.ExplainNote())
	}
	return Explanation{diag.Diagnostic{Code: diag.CodeExplained, Summary: text}, records}, warnings, nil
}

// Row is one setting of a definition.
type Row struct {
	Name string
	// Cells is, for each environment, what gives the setting a value: the first holds.
	Cells [][]settings.Value
	// Setting is the one that a policy can give. It is empty for any other.
	Setting settings.Setting
}

// Rows is each setting of d that a policy can give, and where its alarms go if it has any, in each of the
// environments. files are the deployment files, and dir is where the definitions are.
func Rows(dir string, d parse.Definition, resolved settings.Table, files []deployment.File, envs []naming.Environment) []Row {
	var out []Row
	for _, s := range resolved.All(d.Name) {
		r := Row{Name: schema.RecordSettingName(s.Path...), Setting: s}
		for _, e := range envs {
			r.Cells = append(r.Cells, resolved.Why(d, s, e.Type))
		}
		out = append(out, r)
	}
	if k, _ := kind.Lookup(d.Kind); kind.AlarmsOf(k, d.Attrs) {
		out = append(out, alarmTopics(dir, resolved, files, envs)...)
	}
	return out
}

// Environments is those of the project, by type, as in settings.Types, and then by name. While there are none, it is
// one for each type, and byType is true.
func Environments(defs []parse.Definition) (envs []naming.Environment, byType bool) {
	envs, byType, _ = columns(defs, "", "") // an error is only for a name that was asked for
	return envs, byType
}

// alarmTopics is where the alarms of the resource go (DD-85): a row for each deployment file, as each can name a topic of
// its own, which comes before any policy. There is none if nothing could name a topic yet.
func alarmTopics(dir string, resolved settings.Table, files []deployment.File, envs []naming.Environment) []Row {
	name := func(deployment.File) string { return "alarm.topic" }
	if len(files) > 1 {
		name = func(f deployment.File) string { return "alarm.topic (" + f.Path.Repository() + ")" }
	}
	named := len(files) > 0
	if !named {
		// It is then the policies' only, and a topic that is missing would be for a deployment file to name.
		files = []deployment.File{{File: deployment.DefaultDir}}
	}
	in := func(topic, account string) string {
		if account == "" {
			return topic
		}
		return topic + " in " + account
	}
	var out []Row
	for _, f := range files {
		r := Row{Name: name(f)}
		file := strings.TrimPrefix(f.File, dir+"/") // as the files of definitions are, in settings.Source
		for _, e := range envs {
			if !resolved.AlarmsSend(e.Type) {
				r.Cells = append(r.Cells, []settings.Value{{Source: settings.Source{Unused: "alarm.send is false"}}})
				continue
			}
			var c []settings.Value
			if part := strings.Split(f.Environments[e.Name].AlarmTopic, ":"); len(part) == 6 { // arn:<partition>:sns:<region>:<account>:<name>
				c = append(c, settings.Value{Value: in(part[5], part[4]), Source: settings.Source{File: file}})
			}
			for _, p := range resolved.AlarmPlaces(e.Type) {
				c = append(c, settings.Value{Value: in(p.Topic, p.Account), Source: p.Source})
			}
			named = named || len(c) > 0
			if len(c) == 0 {
				c = append(c, settings.Value{Source: settings.Source{File: file}})
			}
			r.Cells = append(r.Cells, c)
		}
		out = append(out, r)
	}
	if !named {
		return nil
	}
	return out
}

// stated is what the definition says of the data on its connections, of its result, and of its log and its traces: the
// classification, and the schemas. Those in a file that the definition names, as a step function's steps are, aren't read.
// It is also the key of its log, which no policy can set.
func stated(d parse.Definition) []string {
	out := carries(d)
	for _, s := range classification.Statements([]parse.Definition{d}) {
		says := "between it and " + s.To + " the data is " + s.Class
		switch {
		case s.Result:
			says = "its result is " + s.Class
		case s.Record == schema.LogsName:
			says = "what it logs is " + s.Class
		case s.Record == schema.TracesName:
			says = "its traces are " + s.Class
		}
		if len(s.LoweredFrom) > 0 {
			says += ", lowered from " + settings.And(s.LoweredFrom)
		}
		if s.Reason != "" {
			says += ": " + s.Reason
		}
		out = append(out, says)
	}
	if d.Logs != nil && d.Logs.Key != "" {
		out = append(out, "its log is encrypted with "+d.Logs.Key)
	}
	return out
}

// carries is the schemas (DD-89) that the definition names.
func carries(d parse.Definition) []string {
	var out []string
	schemas := func(names []string) string {
		if len(names) == 1 {
			return "the schema " + names[0]
		}
		return "the schemas " + settings.And(names)
	}
	for _, c := range d.Connections {
		list, _ := c.Settings[schema.SchemasField].([]any)
		var names []string
		for _, name := range list {
			if s, ok := name.(string); ok {
				names = append(names, s)
			}
		}
		if len(names) > 0 {
			out = append(out, fmt.Sprintf("what connections.%s[%d] carries has %s", c.Target, c.Entry, schemas(names)))
		}
	}
	k, _ := kind.Lookup(d.Kind)
	if n, ok := k.(kind.SchemaNamer); ok {
		for _, use := range n.SchemasNamed(d.Attrs) {
			out = append(out, use.Field+" has "+schemas([]string{use.Name}))
		}
	}
	return out
}

// notClassified is what to say of a resource that handles data and has no classification, by the level
// that the project gives that.
var notClassified = map[string]string{
	policy.LevelError:   "it handles data and has no " + schema.DataClassification + ", so rdk apply will refuse it",
	policy.LevelWarning: "it handles data and has no " + schema.DataClassification + ", of which rdk apply warns",
	policy.LevelIgnore:  "it handles data and has no " + schema.DataClassification + ", which a policy accepts",
}

// classifies reports whether a policy has classifications or levels of findings.
func classifies(d parse.Definition) bool {
	return d.Kind == policy.DataClassification || d.Kind == policy.Schemas
}

func audits(d parse.Definition) bool { return d.Kind == policy.Audit }

// audit is where the audit reports of each environment go (DD-88), and what the pipeline does with the answer. It is
// the same for every policy that says something of it, as they hold together.
func audit(defs []parse.Definition, dir string, d parse.Definition, env string, wrong []diag.Diagnostic) (Explanation, error) {
	t := table{dir: dir, def: d, one: env != ""}
	var err error
	if t.columns, t.byType, err = columns(defs, dir, env); err != nil {
		return Explanation{}, err
	}
	resolved, more := settings.Resolve(defs)
	if err := connect.Error(append(wrong, more...)); err != nil {
		return Explanation{}, err
	}
	address, wait, unanswered := Row{Name: "audit." + policy.AuditAddress}, Row{Name: "audit." + policy.AuditWait}, Row{Name: "audit." + policy.AuditUnanswered}
	for _, e := range t.columns {
		says := resolved.Audit(e.Type)
		if len(says.Address) == 0 {
			nowhere := []settings.Value{{Source: settings.Source{Unused: "no policy names a place"}}}
			says = settings.Audit{Address: nowhere, Wait: nowhere, Unanswered: nowhere}
		}
		address.Cells, wait.Cells, unanswered.Cells = append(address.Cells, says.Address), append(wait.Cells, says.Wait), append(unanswered.Cells, says.Unanswered)
	}
	t.rows = []Row{address, wait, unanswered}
	return Explanation{diag.Diagnostic{Code: diag.CodeExplained, Summary: t.text()}, t.records()}, nil
}

// leveled is what the policies of one kind come to, whose findings have levels.
type leveled interface {
	Levels() []classification.Level
	Replaced() []classification.Replaced
}

// classifications is what a policy/data-classification or a policy/schemas says, or the shared ones that an external-policies
// brings: each classification, with the resources that have it, and each level.
func classifications(dir string, d parse.Definition, classes classification.Table, rules classification.SchemaRules) Explanation {
	files := map[string]bool{d.File: true}
	for _, p := range d.Shared {
		files[p.File] = true
	}
	var lines []string
	var records []diag.Diagnostic
	say := func(line, end string, from settings.Shared, file string, attrs ...diag.Attr) {
		about := []diag.Attr{diag.Str("policy", d.Name)}
		if from != (settings.Shared{}) {
			line += " (" + from.Says(dir, file) + ")"
			about = []diag.Attr{diag.Str("source", file), diag.Str("policy", from.Policy), diag.Str("version", from.Version)}
		}
		line += end
		lines = append(lines, line)
		records = append(records, diag.Diagnostic{Code: diag.CodeExplained, Summary: line, Attrs: append(about, attrs...)})
	}
	for _, c := range classes.Classes() {
		if !files[c.File] {
			continue
		}
		var users []string
		for _, r := range classes.Resources() {
			if r.Class == c.Name {
				users = append(users, r.Name)
			}
		}
		by := "nothing"
		if len(users) > 0 {
			by = settings.And(users)
		}
		rules, attrs := "", []diag.Attr{diag.Str("classification", c.Name), diag.Str("description", c.Description), diag.Str("resources", strings.Join(users, " "))}
		if c.Regions.Listed() {
			rules += "Only in " + c.Regions.String() + ". "
		} else {
			rules += "May be anywhere. "
		}
		attrs = append(attrs, diag.Str(policy.RegionsField, string(c.Regions)))
		if len(c.CanBecome) > 0 {
			rules += "Can become " + settings.And(c.CanBecome) + ". "
			attrs = append(attrs, diag.Str(policy.CanBecomeField, strings.Join(c.CanBecome, " ")))
		}
		if c.MayBePublic {
			rules += "May be public. "
			attrs = append(attrs, diag.Str(policy.MayBePublicField, "true"))
		}
		if c.Encryption != "" {
			rules += "Encrypted with " + c.Encryption + ". "
			attrs = append(attrs, diag.Str(policy.EncryptionField, c.Encryption))
		}
		if c.MinimumTLS != "" {
			rules += "TLS " + c.MinimumTLS + " or newer. "
			attrs = append(attrs, diag.Str(policy.MinimumTLSField, c.MinimumTLS))
		}
		if c.MaximumLogDays > 0 {
			rules += fmt.Sprintf("Logs for at most %s. ", c.LogDays())
			attrs = append(attrs, diag.Int(policy.MaximumLogsField, c.MaximumLogDays))
		}
		if c.MaximumTraceDays > 0 {
			rules += fmt.Sprintf("Traces for at most %s", c.TraceDays())
			if c.NoTraces() {
				rules += fmt.Sprintf(", so none, as AWS keeps them for %d", schema.TraceRetentionDays)
			}
			rules += ". "
			attrs = append(attrs, diag.Int(policy.MaximumTracesField, c.MaximumTraceDays))
		}
		say(fmt.Sprintf("%s: %s. %sUsed by %s", c.Name, strings.TrimSuffix(cell(settings.Value{Value: c.Description}), "."), rules, by), "", c.Shared, c.File, attrs...)
	}
	level := func(l classification.Level, end string, more ...diag.Attr) {
		about, attrs := "the whole project", []diag.Attr{diag.Str("finding", l.Finding.Name), diag.Str("level", l.Level)}
		switch {
		case l.Resource != "":
			about, attrs = l.Resource, append(attrs, diag.Str("resource", l.Resource), diag.Str("reason", l.Reason))
			if l.Accepted != "" {
				about += ", for " + l.Accepted.String()
				attrs = append(attrs, diag.Str(policy.ExceptionRegions, string(l.Accepted)))
			}
		case l.Kind != "":
			about, attrs = "the kind "+l.Kind, append(attrs, diag.Str("kind", l.Kind))
		}
		say(fmt.Sprintf("%s is %s for %s", l.Finding.Name, l.Level, about), end, l.Shared, l.File, append(attrs, more...)...)
	}
	for _, of := range []leveled{classes, rules} {
		for _, l := range of.Levels() {
			if !files[l.File] {
				continue
			}
			end := ""
			if l.Reason != "" {
				end = ": " + l.Reason
			}
			var replaced [][]diag.Attr
			for _, r := range of.Replaced() {
				if r.Own == l {
					end += fmt.Sprintf(", in place of %s in %s", r.Shared.Level, r.Shared.Shared.Says(dir, r.Shared.File))
					replaced = append(replaced, []diag.Attr{diag.Str("level", r.Shared.Level), diag.Str("source", r.Shared.File),
						diag.Str("policy", r.Shared.Shared.Policy), diag.Str("version", r.Shared.Shared.Version)})
				}
			}
			if len(replaced) > 0 {
				level(l, end, diag.List("in_place_of", replaced))
				continue
			}
			level(l, end)
		}
		for _, r := range of.Replaced() {
			if files[r.Shared.File] {
				own := r.Own.Shared.Path(dir, r.Own.File)
				level(r.Shared, fmt.Sprintf(", but %s has %s, which holds", own, r.Own.Level), diag.Str("replaced_by", own))
			}
		}
	}
	if len(lines) == 0 {
		why := "nothing here uses it, as the project has no data classifications"
		if classes.Any() || !slices.ContainsFunc(append([]parse.Definition{d}, d.Shared...), func(d parse.Definition) bool { return d.Kind == policy.DataClassification }) {
			why = "nothing here uses it, as the project's own policies say the same"
		}
		say(why, "", settings.Shared{}, "")
	}
	return Explanation{diag.Diagnostic{Code: diag.CodeExplained, Summary: strings.Join(lines, "\n")}, records}
}

// find is the definition of a resource, or an error that lists all there are.
func find(defs []parse.Definition, dir, name string) (parse.Definition, error) {
	var known []string
	summary := ""
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		if _, ok := k.(kind.Module); ok {
			if d.Name == name {
				return d, nil
			}
			known = append(known, d.Name)
		} else if d.Name == name {
			summary = fmt.Sprintf("%q is not a resource: its kind is %s (%s/%s)", name, d.Kind, dir, d.File)
		}
	}
	return parse.Definition{}, unknown(diag.CodeResourceUnknown, "resource", name, summary, known,
		"there are none yet: add a definition in "+dir+"/")
}

// columns is the environments to explain, by type, as in settings.Types, and then by name.
// While there are none, it is all the types.
func columns(defs []parse.Definition, dir, only string) (envs []naming.Environment, byType bool, err error) {
	for _, d := range defs {
		if d.Kind == "environment" {
			envs = append(envs, environment.FromAttrs(d.Attrs))
		}
	}
	slices.SortFunc(envs, func(a, b naming.Environment) int {
		byType := cmp.Compare(slices.Index(settings.Types, a.Type), slices.Index(settings.Types, b.Type))
		return cmp.Or(byType, strings.Compare(a.Name, b.Name))
	})
	if only != "" {
		var known []string
		for _, e := range envs {
			if e.Name == only {
				return []naming.Environment{e}, false, nil
			}
			known = append(known, e.Name)
		}
		return nil, false, unknown(diag.CodeEnvironmentUnknown, "environment", only, "", known,
			"there are none yet: add a definition in "+dir+"/, or leave the name out to see each type of environment")
	}
	if len(envs) > 0 {
		return envs, false, nil
	}
	for _, typ := range settings.Types {
		envs = append(envs, naming.Environment{Name: typ, Type: typ})
	}
	return envs, true, nil
}

// unknown is the error for a name that is not among those known. A summary replaces the
// usual one.
func unknown(code, what, name, summary string, known []string, none string) error {
	slices.Sort(known)
	if summary == "" {
		summary = fmt.Sprintf("there is no %s called %q", what, name)
		if near, ok := parse.Nearest(name, known); ok {
			summary += fmt.Sprintf("; did you mean %q?", near)
		}
	}
	hint := fmt.Sprintf("the %ss are %s", what, settings.And(known))
	switch len(known) {
	case 0:
		hint = none
	case 1:
		hint = fmt.Sprintf("the only %s is %s", what, known[0])
	}
	return diag.New(diag.Diagnostic{Code: code, Summary: summary, Hint: hint})
}

type table struct {
	dir     string
	def     parse.Definition
	columns []naming.Environment
	byType  bool // the columns are the types of environment, as there are no environments
	one     bool // one environment was asked for
	rows    []Row
}

const (
	gap  = "  "
	none = "none"
	dash = "-" // for a setting that does not count
)

// text is the table: a row for each setting, a column for each environment, and then who
// says so. If that differs between environments, there is a line for each.
func (t table) text() string {
	first, width := 0, 0
	for _, r := range t.rows {
		first = max(first, len(r.Name))
		for _, c := range r.Cells {
			width = max(width, utf8.RuneCountInString(cell(c[0])))
		}
	}
	for _, e := range t.columns {
		width = max(width, len(e.Name))
	}
	pad := func(s string, to int) string {
		return s + strings.Repeat(" ", to-utf8.RuneCountInString(s)) + gap
	}

	var lines, notes []string
	if !t.one {
		line := pad("", first)
		for _, e := range t.columns {
			line += pad(e.Name, width)
		}
		lines = append(lines, line)
	}
	for _, r := range t.rows {
		line := pad(r.Name, first)
		var sources []string
		from := map[string][]string{} // source -> the names of its columns
		var missing []string
		for i, c := range r.Cells {
			line += pad(cell(c[0]), width)
			source := t.source(c[0].Source, t.one)
			if from[source] == nil {
				sources = append(sources, source)
			}
			from[source] = append(from[source], t.columns[i].Name)
			if c[0].Value == nil && c[0].Source.Unused == "" {
				missing = append(missing, t.columns[i].Name)
			}
		}
		for i, source := range sources {
			if i > 0 {
				line = strings.Repeat(" ", utf8.RuneCountInString(line))
			}
			says := source
			if len(sources) > 1 {
				says = strings.Join(from[source], ", ") + ": " + source
			}
			lines = append(lines, line+says)
		}
		if len(missing) > 0 {
			notes = append(notes, fmt.Sprintf("%s has no value for %s: rdk apply will refuse such an environment", r.Name, settings.And(missing)))
		}
		notes = append(notes, t.replaced(r)...)
	}
	if t.byType {
		notes = append(notes, "there are no environments yet, so the columns are the types of environment")
	}
	if len(notes) > 0 {
		lines = append(append(lines, ""), notes...)
	}
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	return strings.Join(lines, "\n")
}

// replaced is a line for each shared policy whose value something here is in place of, as the table has only
// the values that hold.
func (t table) replaced(r Row) []string {
	var sources []string
	values := map[string][]string{} // source -> its values, and where
	for i, c := range r.Cells {
		for _, v := range c[1:] {
			if v.Source.Shared == (settings.Shared{}) && v.Source.ChosenShared == (settings.Shared{}) {
				continue
			}
			source := t.source(v.Source, false)
			if values[source] == nil {
				sources = append(sources, source)
			}
			values[source] = append(values[source], cell(v)+" in "+t.columns[i].Name)
		}
	}
	var out []string
	for _, source := range sources {
		out = append(out, fmt.Sprintf("%s is in place of %s: %s", r.Name, settings.And(values[source]), source))
	}
	return out
}

// plain is a value as text. A list of texts has only addresses, which have no spaces in them.
func plain(v any) string {
	if list, ok := v.([]string); ok {
		return strings.Join(list, " ")
	}
	return schema.ValueText(v)
}

// cell is a value in the table. Without one, rdk apply refuses the environment. A text
// that the table would hide, break or confuse with that is in quotes.
func cell(v settings.Value) string {
	if v.Source.Unused != "" {
		return dash
	}
	if v.Value == nil {
		return none
	}
	text := plain(v.Value)
	quoted := strconv.Quote(text)
	if text == "" || text == none || strings.TrimSpace(text) != text || len(quoted) != len(text)+len(`""`) {
		return quoted
	}
	return text
}

// source is where a value came from, in words, and under which key if asked. For a
// setting that does not count it is why.
func (t table) source(s settings.Source, key bool) string {
	out := s.Says(t.dir)
	if key && s.Key != "" {
		out += ", under " + s.Key
	}
	return out + s.ByDefault(t.dir)
}

// records is one record for each setting in each environment.
func (t table) records() []diag.Diagnostic {
	var out []diag.Diagnostic
	for _, r := range t.rows {
		for i, c := range r.Cells {
			e := t.columns[i]
			attrs := []diag.Attr{diag.Str("resource", t.def.Name), diag.Str("setting", r.Name)}
			if !t.byType {
				attrs = append(attrs, diag.Str("environment", e.Name))
			}
			attrs = append(append(attrs, diag.Str("type", e.Type)), t.attrs(c[0])...)
			var lost []string
			items := [][]diag.Attr{}
			for _, v := range c[1:] {
				lost = append(lost, fmt.Sprintf("%s (%s)", plain(v.Value), t.source(v.Source, true)))
				items = append(items, t.attrs(v))
			}
			text := fmt.Sprintf("%s is %s in %s: %s", r.Name, cell(c[0]), e.Name, t.source(c[0].Source, true))
			switch {
			case c[0].Source.Unused != "":
				text = fmt.Sprintf("%s in %s: %s", r.Name, e.Name, t.source(c[0].Source, true))
			case c[0].Value == nil:
				text = fmt.Sprintf("%s has no value in %s: %s gives none, so rdk apply will refuse such an environment", r.Name, e.Name, strings.TrimPrefix(t.source(c[0].Source, true), "from "))
			}
			if len(lost) > 0 {
				text += ", in place of " + settings.And(lost)
			}
			out = append(out, diag.Diagnostic{Code: diag.CodeExplained, Summary: text, Attrs: append(attrs, diag.List("in_place_of", items))})
		}
	}
	return out
}

// attrs is a value and its source for a script. With no source it is rdk's own
// default. (The key "file" is the logger's own.)
func (t table) attrs(v settings.Value) []diag.Attr {
	var out []diag.Attr
	switch value := v.Value.(type) {
	case nil: // an entry with none, or a setting that does not count
		if v.Source.Unused != "" {
			out = append(out, diag.Bool("unused", true))
		}
	case int:
		out = append(out, diag.Int("value", value))
	case bool:
		out = append(out, diag.Bool("value", value))
	default:
		out = append(out, diag.Str("value", plain(value)))
	}
	if v.Source.File != "" {
		out = append(out, diag.Str("source", v.Source.Path(t.dir)))
	}
	if v.Source.Shared != (settings.Shared{}) {
		out = append(out, diag.Str("policy", v.Source.Shared.Policy), diag.Str("version", v.Source.Shared.Version))
	}
	if v.Source.Key != "" {
		out = append(out, diag.Str("key", v.Source.Key))
	}
	if v.Source.Entry != "" {
		out = append(out, diag.Str(v.Source.Field, v.Source.Entry))
	}
	if v.Source.Chosen != "" {
		out = append(out, diag.Str("default_in", v.Source.ChosenPath(t.dir)))
	}
	if v.Source.ChosenShared != (settings.Shared{}) {
		out = append(out, diag.Str("default_policy", v.Source.ChosenShared.Policy), diag.Str("default_version", v.Source.ChosenShared.Version))
	}
	return out
}
