package classification

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// situation is one environment of one deployment, or one environment that no deployment has.
type situation struct {
	schema.DataIn
	region string // empty if no deployment says
	file   string // the deployment's
}

// handler looks at what one definition does with its data.
type handler struct {
	Table
	r         Resource
	classes   []Class
	in        []situation
	does      []schema.DataHandled // in each of those
	sure      bool                 // every environment has a deployment, so nothing is left out for want of one
	found     []diag.Diagnostic
	triggered map[string]bool // the findings that there would be, at any level
	// about is empty for the definition itself. For its log or its traces with a classification of their own, it is
	// the words that go before its name and before that classification.
	about [2]string
	// logs and traces is where the definition names an entry of a policy for them, if it has the connection.
	logsAt, tracesAt schema.Place
	logKey           string // the encryption-key of its log, or empty for one of AWS's
	// parts is its log and its traces, if they have a classification of their own.
	parts []*handler
}

// Handling looks at where the data of each definition is in each environment, with which TLS someone gets at it, how long
// its logs are kept (DD-78), and with whose key it is encrypted (DD-84). given is what the settings of defs come to, and deps the deployments. Like Resolve
// it returns mistakes and findings. It comes after Resolve, and has nothing to say in a project with no classifications.
func (t Table) Handling(defs []parse.Definition, given settings.Table, deps []deployment.Deployment) []diag.Diagnostic {
	if !t.Any() {
		return nil
	}
	zones, byName := map[string]bool{}, map[string]parse.Definition{}
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		if _, ok := k.(kind.ZoneKeeper); ok {
			zones[d.Name] = true
		}
		if d.Kind != "config" { // its name is the project's
			byName[d.Name] = d
		}
	}
	var ds []diag.Diagnostic
	keys := keysOf(defs)
	for _, r := range t.resources {
		d := byName[r.Name]
		k, _ := kind.Lookup(d.Kind)
		teller, ok := k.(kind.DataTeller)
		if !ok {
			continue // a test over the registry shows that all are
		}
		h := handler{Table: t, r: r, classes: t.classesOf(r), triggered: map[string]bool{}}
		h.in, h.sure = situations(d, zones, given.Together(d, defs), deps)
		for _, in := range h.in {
			h.does = append(h.does, teller.DataHandled(d.Attrs, in.DataIn))
		}
		h.logsAt, h.tracesAt = placeOf(d.Logs), placeOf(d.Traces)
		if d.Logs != nil {
			h.logKey = d.Logs.Key
		}
		h.split()
		for _, part := range append([]*handler{&h}, h.parts...) {
			for _, c := range part.classes {
				part.regions(c)
				part.tls(c)
				part.logs(c)
				part.traces(c)
				part.encryption(c, keys)
				part.recordsEncryption(c, keys)
			}
		}
		for _, part := range h.parts {
			h.found = append(h.found, part.found...)
		}
		h.exceptions()
		ds = append(ds, h.found...)
	}
	return ds
}

// aboutLogs is the words around a definition's name where its log is meant (handler.about).
var aboutLogs = [2]string{"what ", " logs is "}

func placeOf(r *parse.Recording) schema.Place {
	if r == nil {
		return schema.Place{}
	}
	return r.Place
}

// split takes the log and the traces that have a classification of their own (DD-90) out of what the definition does.
// Each is then a part, in the environment's Region, whose findings count as the definition's.
func (h *handler) split() {
	part := func(class string, about [2]string, move func(from, to *schema.DataHandled)) {
		c, known := h.Table.classes[class]
		if !known {
			return
		}
		p := *h
		p.about, p.classes, p.does, p.parts, p.found = about, []Class{c}, nil, nil, nil
		for i := range h.does {
			does := schema.DataHandled{OldestTLS: schema.TLSNoWayIn, AtRest: schema.AtRestNothing}
			move(&h.does[i], &does)
			if len(does.Logs) > 0 || does.Traces {
				does.Places = []schema.DataPlace{{}}
			}
			p.does = append(p.does, does)
		}
		h.parts = append(h.parts, &p)
	}
	part(h.Table.logs[h.r.Name], aboutLogs, func(from, to *schema.DataHandled) {
		to.Logs, from.Logs = from.Logs, nil
	})
	part(h.Table.traces[h.r.Name], [2]string{"the traces of ", " are "}, func(from, to *schema.DataHandled) {
		to.Traces, from.Traces = from.Traces, false
	})
}

func situations(d parse.Definition, zones map[string]bool, each []schema.Settings, deps []deployment.Deployment) (out []situation, sure bool) {
	asks := "" // the zone in which it asks for a name
	for _, cn := range d.Connections {
		if zones[cn.Target] {
			asks = cn.Target
		}
	}
	sure = true
	for _, s := range each {
		deployed := false
		for _, dep := range deps {
			e, ok := dep.Environments[s.Environment]
			if !ok || s.Environment == "" {
				continue
			}
			deployed = true
			named := asks != "" && e.DNSZones[asks].Type != "" && e.DNSZones[asks].Type != deployment.ZoneNone
			out = append(out, situation{schema.DataIn{Settings: s, OwnName: named}, e.Region, dep.File})
		}
		if !deployed {
			out, sure = append(out, situation{DataIn: schema.DataIn{Settings: s, OwnName: asks != ""}}), false
		}
	}
	return out, sure
}

// where is the environments with some answer, in words that begin with a space. It is empty if all have it, unless
// the answer is the environment's own.
func (h *handler) where(some []situation, own bool) string {
	var names []string
	files := map[string]bool{}
	for _, s := range some {
		if name := strings.TrimPrefix(s.Where, "in "); !slices.Contains(names, name) {
			names = append(names, name)
		}
		if s.file != "" {
			files[s.file] = true
		}
	}
	switch {
	case !own && len(some) == len(h.in):
		return ""
	case !own:
		return " in " + settings.And(names)
	}
	var in []string
	for f := range files {
		in = append(in, f)
	}
	slices.Sort(in)
	return " in " + settings.And(names) + ", by " + settings.And(in)
}

// is is the definition with the classification whose rule it is about.
func (h *handler) is(c Class) string {
	who := fmt.Sprintf("%q (kind %q)", h.r.Name, h.r.Kind)
	if h.about[0] != "" {
		return h.about[0] + who + h.about[1] + c.Name
	}
	if h.r.Class == "" {
		return who + " has no classification, and what is said of its connections gives it data that is " + c.Name
	}
	return who + " is " + c.Name
}

// anException is how to accept a finding for one definition.
func (h *handler) anException(finding, more string) string {
	return fmt.Sprintf("To accept it for this one definition, add an exception for %s with a reason to a %s, under %s%s", finding, policy.DataClassification, policy.ExceptionsField, more)
}

func (h *handler) report(level Level, d diag.Diagnostic) {
	d.File, d.Field = h.r.File, cmp.Or(d.Field, schema.DataClassification)
	h.found = append(h.found, finding(level.Level, d)...)
}

// outside is one place where the data may not be, and the situations with it.
type outside struct {
	place schema.DataPlace
	in    []situation
}

// at is the Region of a place in one environment. It is empty if it is worldwide, or if nobody knows.
func at(p schema.DataPlace, s situation) string {
	if p.Worldwide != "" {
		return ""
	}
	return cmp.Or(p.Region, s.region)
}

// outsides is every place outside the Regions of a classification, by the Region.
func (h *handler) outsides(c Class) []outside {
	var out []outside
	if !c.Regions.Listed() {
		return nil
	}
	for i, s := range h.in {
		for _, p := range h.does[i].Places {
			own := p.Region == "" && p.Worldwide == ""
			region := at(p, s)
			if p.Worldwide == "" && (region == "" || c.Regions.Has(region)) {
				continue
			}
			found := schema.DataPlace{Region: region, Worldwide: p.Worldwide, Field: p.Field}
			if own {
				found.Field = "" // no field of the definition says it
			}
			n := slices.IndexFunc(out, func(o outside) bool { return o.place == found })
			if n < 0 {
				n, out = len(out), append(out, outside{place: found})
			}
			out[n].in = append(out[n].in, s)
		}
	}
	return out
}

func (h *handler) regions(c Class) {
	exception, wider := h.regionLevels(h.r)
	for _, o := range h.outsides(c) {
		h.triggered[policy.OutsideRegions] = true
		p := o.place
		level, accept := wider, p.Region
		covers := exception.Accepted.Has(p.Region)
		if p.Worldwide != "" {
			accept, covers = policy.Anywhere, exception.Accepted == policy.Anywhere
		}
		if exception.Level == policy.LevelError || covers {
			level = exception
		}
		d := diag.Diagnostic{Code: diag.CodeOutsideRegions, Field: p.Field}
		rule := fmt.Sprintf("%s, which may be only in %s (%s)", h.is(c), c.Regions, c.File)
		if p.Worldwide != "" {
			d.Summary = fmt.Sprintf("%s, and its data %s%s", rule, p.Worldwide, h.where(o.in, false))
			d.Hint = "keep this data out of it: give it a classification that may be " + policy.Anywhere + ", if its data is that. "
		} else {
			d.Summary = fmt.Sprintf("%s, and its data is in %s%s", rule, p.Region, h.where(o.in, p.Field == ""))
			d.Hint = fmt.Sprintf("move it to one of those Regions. Or if data that is %s may be in %s too, add that to its %s. ", c.Name, p.Region, policy.RegionsField)
			if p.Field == "" {
				d.Hint = "the Region is the environment's own, from the deployment file: change it there if nothing is deployed yet. " +
					fmt.Sprintf("Or if data that is %s may be in %s too, add that to its %s. ", c.Name, p.Region, policy.RegionsField)
			}
		}
		more := fmt.Sprintf(", with %s: [%s]", policy.ExceptionRegions, accept)
		if accept == policy.Anywhere {
			more = fmt.Sprintf(", with %s: %s", policy.ExceptionRegions, accept)
		}
		if exception.Accepted != "" && !covers {
			d.Hint += fmt.Sprintf("Its exception (%s in %s) accepts %s, and not this: that takes %s", exception.Field, exception.File, exception.Accepted, strings.TrimPrefix(more, ", with "))
		} else {
			d.Hint += h.anException(policy.OutsideRegions, more)
		}
		h.report(level, d)
	}
}

func (h *handler) tls(c Class) {
	if c.MinimumTLS == "" {
		return
	}
	var versions []string
	by := map[string][]situation{}
	hint := ""
	for i, s := range h.in {
		v := h.does[i].OldestTLS
		if v == schema.TLSNoWayIn || v == schema.TLSUnknown || v >= c.MinimumTLS {
			continue
		}
		if by[v] == nil {
			versions = append(versions, v)
		}
		by[v], hint = append(by[v], s), h.does[i].TLSHint
	}
	for _, v := range versions {
		h.triggered[policy.TLSTooOld] = true
		if hint == "" {
			hint = "AWS has no setting for it here. If data that is " + c.Name + " may go with TLS " + v + ", lower its " + policy.MinimumTLSField
		}
		h.report(h.levelOf(policy.TLSTooOld, h.r.Name, h.r.Kind), diag.Diagnostic{Code: diag.CodeTLSTooOld,
			Summary: fmt.Sprintf("%s, which needs TLS %s or newer (%s), and it accepts TLS %s%s", h.is(c), c.MinimumTLS, c.File, v, h.where(by[v], false)),
			Hint:    hint + ". " + h.anException(policy.TLSTooOld, "")})
	}
}

func days(n int) string {
	if n == 1 {
		return "1 day"
	}
	return strconv.Itoa(n) + " days"
}

func (h *handler) logs(c Class) {
	type key struct {
		log    schema.DataLog
		source string // the policy that says how long
	}
	if c.MaximumLogDays == 0 {
		return
	}
	var order []key
	by := map[key][]situation{}
	for i, s := range h.in {
		for _, l := range h.does[i].Logs {
			if l.Days <= c.MaximumLogDays {
				continue
			}
			k := key{l, s.Origins[l.Field].File}
			if by[k] == nil {
				order = append(order, k)
			}
			by[k] = append(by[k], s)
		}
	}
	for _, k := range order {
		h.triggered[policy.LogsKeptTooLong] = true
		says := ""
		if k.source != "" {
			says = ", by " + k.source
		}
		longest := 0 // that CloudWatch takes
		for _, n := range schema.LogRetentionDays {
			if n <= c.MaximumLogDays {
				longest = max(longest, n)
			}
		}
		hint := fmt.Sprintf("name an entry of a %s whose %s is %d or less, with %s under %s in its connections, or change what the policy says. If it logs only what has a lower classification, say so there instead. ",
			policy.Logs, schema.KeepDays, longest, policy.LogField().Name, schema.LogsName)
		h.report(h.levelOf(policy.LogsKeptTooLong, h.r.Name, h.r.Kind), diag.Diagnostic{Code: diag.CodeLogsKeptTooLong, At: h.logsAt.Line, Field: h.logsAt.Field,
			Summary: fmt.Sprintf("%s, whose logs may be kept for %s at most (%s), and %s is kept for %s%s%s", h.is(c), days(c.MaximumLogDays), c.File, k.log.Name, days(k.log.Days), h.where(by[k], false), says),
			Hint:    hint + h.anException(policy.LogsKeptTooLong, "")})
	}
}

// recorded is where traces of it are recorded.
func (h *handler) recorded() []situation {
	var out []situation
	for i, s := range h.in {
		if h.does[i].Traces {
			out = append(out, s)
		}
	}
	return out
}

// traces looks whether any are recorded that AWS keeps for longer than the classification allows.
func (h *handler) traces(c Class) {
	recorded := h.recorded()
	if !c.NoTraces() || len(recorded) == 0 {
		return
	}
	h.triggered[policy.TracesKeptTooLong] = true
	h.report(h.levelOf(policy.TracesKeptTooLong, h.r.Name, h.r.Kind), diag.Diagnostic{Code: diag.CodeTracesKeptTooLong, At: h.tracesAt.Line, Field: h.tracesAt.Field,
		Summary: fmt.Sprintf("%s, whose traces may be kept for %s at most (%s), and traces are recorded%s, which AWS keeps for %s", h.is(c), c.TraceDays(), c.File, h.where(recorded, false), days(schema.TraceRetentionDays)),
		Hint: fmt.Sprintf("nobody can change how long AWS keeps them. Name an entry of a %s with %s: false, with %s under %s in its connections, or make one the default. If its traces have only what has a lower classification, say so there instead. ",
			policy.Traces, schema.RecordField, policy.TraceField().Name, schema.TracesName) + h.anException(policy.TracesKeptTooLong, "")})
}

// exceptions finds those of the definition that are not needed, or not all of them, so that none is left behind.
func (h *handler) exceptions() {
	for _, l := range h.levels {
		if l.Resource != h.r.Name {
			continue
		}
		switch l.Finding.Name {
		case policy.OutsideRegions:
			if l.Accepted == "" {
				if !h.triggered[l.Finding.Name] && h.sure && !h.more() {
					h.unneeded(l, fmt.Sprintf("the data of %q is in no Region that its classification does not allow", h.r.Name), "remove the exception")
				}
				continue
			}
			h.acceptedRegions(l)
		case policy.TLSTooOld:
			if !h.triggered[l.Finding.Name] && h.sure {
				h.unneeded(l, fmt.Sprintf("%q accepts no version of TLS that is too old for its classification", h.r.Name), "remove the exception")
			}
		case policy.LogsKeptTooLong:
			if !h.triggered[l.Finding.Name] {
				h.unneeded(l, fmt.Sprintf("%q keeps no log for longer than its classification allows", h.r.Name), "remove the exception")
			}
		case policy.TracesKeptTooLong:
			if !h.triggered[l.Finding.Name] {
				h.unneeded(l, fmt.Sprintf("%q records no traces that AWS keeps for longer than their classification allows", h.r.Name), "remove the exception")
			}
		case policy.EncryptionTooWeak:
			if !h.triggered[l.Finding.Name] {
				h.unneeded(l, fmt.Sprintf("%q stores and records nothing with weaker encryption than the classification of it asks for", h.r.Name), "remove the exception")
			}
		}
	}
}

func (h *handler) unneeded(l Level, problem, hint string) {
	h.found = append(h.found, unusedLevel(l, problem, hint))
}

// more reports whether AWS alone knows some of the Regions.
func (h *handler) more() bool {
	return slices.ContainsFunc(h.does, func(d schema.DataHandled) bool { return d.MorePlaces })
}

// acceptedRegions finds each accepted Region that is not needed: one that the classification allows, or where the
// definition does nothing. A function can need any, as its role is let call AWS there.
func (h *handler) acceptedRegions(l Level) {
	_, listed := h.RegionRule(h.r.Name)
	classes := slices.Clone(h.classes)
	for _, p := range h.parts {
		classes = append(classes, p.classes...)
		listed = listed || p.classes[0].Regions.Listed()
	}
	if !listed {
		h.unneeded(l, fmt.Sprintf("the classification of %q lists no Regions, or it has none", h.r.Name), "remove the exception")
		return
	}
	needed, worldwide := map[string]bool{}, false
	for _, part := range append([]*handler{h}, h.parts...) {
		for _, c := range part.classes {
			for _, o := range part.outsides(c) {
				needed[o.place.Region] = true
				worldwide = worldwide || o.place.Worldwide != ""
			}
		}
	}
	if l.Accepted == policy.Anywhere {
		if !worldwide {
			h.unneeded(l, fmt.Sprintf("%s is only for what is in no list of Regions, such as a CDN, and %q is not", policy.Anywhere, h.r.Name),
				"list the Regions that it needs, such as "+policy.ExceptionRegions+": [us-west-2]. The rest is then still a finding")
		}
		return
	}
	calls := slices.ContainsFunc(h.does, func(d schema.DataHandled) bool { return d.CallsAWS })
	for _, region := range l.Accepted.List() {
		allowed := !slices.ContainsFunc(classes, func(c Class) bool { return c.Regions.Listed() && !c.Regions.Has(region) })
		switch {
		case allowed:
			h.unneeded(l, fmt.Sprintf("its %s has %s, which the classification of %q allows", policy.ExceptionRegions, region, h.r.Name), "remove that Region, or the exception if it has no other")
		case needed[region] || !h.sure || h.more() || calls:
		default:
			h.unneeded(l, fmt.Sprintf("its %s has %s, and %q has no data there", policy.ExceptionRegions, region, h.r.Name), "remove that Region, or the exception if it has no other")
		}
	}
}
