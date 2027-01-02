package classification

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/events"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// end is a definition at one end of a connection.
type end struct {
	name, kind, file string
	class            string // empty for none
	keeps            bool   // it keeps the data that it gets
	result           bool   // class is of a function's result, by its $output
	unseen           bool   // it stands for APIs that rdk cannot see, of another project
	level            Level  // of not_classified, if it has no classification
}

func (e end) String() string {
	what := e.class
	switch {
	case what == "":
		what = "no classification"
	case e.result:
		what = "its result is " + what
	}
	return fmt.Sprintf("%q (%s, %s)", e.name, e.file, what)
}

// part is one way in which data goes: from the sender to the receiver.
type part struct{ from, to end }

// isBack is whether the other part is the same pair, the other way round.
func (p part) isBack(other part) bool {
	return p.from.name == other.to.name && p.to.name == other.from.name
}

// flow is one connection, or one call of an API, with the data that it carries.
type flow struct {
	file     string
	at       schema.Place
	what     string // such as: the call getClient
	parts    []part // none if it carries no data
	stated   *schema.DataStatement
	fields   statementFields
	canState bool
	open     bool // everyone gets what it carries
}

// statementFields is how a statement is written where the flow is.
type statementFields struct{ class, lowered, reason string }

var (
	inConnection = statementFields{schema.DataClassification, schema.LoweredFrom, schema.ClassificationReason}
	inCall       = statementFields{"x-rdk-data-classification", "x-rdk-classification-lowered-from", "x-rdk-classification-reason"}
)

// write is a statement to copy, on lines of its own.
func (f statementFields) write(class string, lowered []string, reason bool) string {
	out := f.class + ": " + class
	switch len(lowered) {
	case 0:
	case 1:
		out += "\n" + f.lowered + ": " + lowered[0]
	default:
		out += "\n" + f.lowered + ": [" + strings.Join(lowered, ", ") + "]"
	}
	if reason {
		out += "\n" + f.reason + ": <why this is so>"
	}
	return out
}

// Connections compares the two ends of each connection and of each call of an API, and looks at what everyone gets
// (DD-78). graph is what the connections of defs come to. Like Resolve it returns mistakes and findings.
func (t Table) Connections(defs []parse.Definition, graph connect.Graph) []diag.Diagnostic {
	// The name of the config is the project's, which one of its definitions can have too.
	defs = slices.DeleteFunc(slices.Clone(defs), func(d parse.Definition) bool { return d.Kind == "config" })
	c := checker{Table: t, defs: map[string]parse.Definition{}}
	for _, d := range defs {
		c.defs[d.Name] = d
	}
	if !t.Any() {
		for _, s := range Statements(defs) {
			c.add(t.unknown(s.File, s.Place, s.Class))
		}
		return c.found
	}
	sorted := slices.Clone(defs)
	slices.SortStableFunc(sorted, func(a, b parse.Definition) int { return strings.Compare(a.Name, b.Name) })
	answers := map[string]bool{} // the functions whose result goes somewhere
	for _, d := range sorted {
		node, _ := graph.Node(d.Name)
		for _, l := range node.Out {
			if l.Edge.Returns {
				answers[l.Target] = true
			}
			c.check(c.connection(d, l))
		}
		var calls []flow
		for _, l := range dataLinks(d) {
			if _, exists := c.defs[l.Other]; !exists {
				continue // it is reported
			}
			if l.Edge.Returns {
				answers[l.Other] = true
			}
			calls = append(calls, c.link(d, l))
		}
		for _, f := range together(calls) {
			c.check(f)
		}
		c.everyone(d)
		c.shared(d)
	}
	for _, d := range sorted {
		if d.Output != nil {
			c.output(d, answers[d.Name])
		}
		c.recording(d, d.Logs, "what it logs is")
		c.recording(d, d.Traces, "its traces are")
	}
	return c.found
}

func dataLinks(d parse.Definition) []offer.DataLink {
	k, _ := kind.Lookup(d.Kind)
	if linker, ok := k.(kind.DataLinker); ok {
		return linker.DataLinks(d.Attrs)
	}
	return nil
}

type checker struct {
	Table
	defs  map[string]parse.Definition
	found []diag.Diagnostic
}

func (c *checker) add(ds ...diag.Diagnostic) { c.found = append(c.found, ds...) }

func dataOf(kindName string) schema.Kind {
	if k, ok := kind.Lookup(kindName); ok {
		return k.Schema()
	}
	return schema.Kind{}
}

func (c *checker) end(name string) end {
	d := c.defs[name]
	out := end{name: name, kind: d.Kind, file: d.File, keeps: dataOf(d.Kind).KeepsData}
	out.class, _ = d.Attrs[schema.DataClassification].(string)
	if out.class == "" {
		out.level = c.levelOf(policy.NotClassified, name, d.Kind)
	}
	return out
}

// answering is a function as the sender of its result.
func (c *checker) answering(name string) end {
	out := c.end(name)
	if o := c.defs[name].Output; o != nil {
		out.class, out.result = o.Class, true
	}
	return out
}

// parts is which data goes where along an edge.
func (c *checker) parts(consumer, target string, edge offer.Edge) []part {
	from, to := c.defs[consumer], c.defs[target]
	fromHandles, toHandles := dataOf(from.Kind).Data == schema.HandlesData, dataOf(to.Kind).Data == schema.HandlesData
	if edge.Carries == offer.CarriesAnswers && fromHandles {
		return c.answersFor(from, to, toHandles)
	}
	if edge.Carries != offer.CarriesData || !fromHandles || !toHandles {
		return nil
	}
	a, b := c.end(consumer), c.end(target)
	switch edge.Data {
	case offer.DataToConsumer:
		return []part{{b, a}}
	case offer.DataToTarget:
		if edge.Returns {
			return []part{{a, b}, {c.answering(target), a}}
		}
		return []part{{a, b}}
	}
	return []part{{a, b}, {b, a}} // both ways, or nobody says
}

// answersFor is what a login for tests carries: a page that logs in with it shows what everything that takes the
// pool's logins answers. Tests without a page make calls of their own, which are connections.
func (c *checker) answersFor(tests, pool parse.Definition, ownPool bool) []part {
	k, _ := kind.Lookup(tests.Kind)
	if _, names := k.(kind.CallNamer); names {
		return nil
	}
	if !ownPool {
		return []part{{end{name: pool.Name, kind: pool.Kind, file: pool.File, unseen: true}, c.end(tests.Name)}}
	}
	var out []part
	for _, d := range c.sorted() {
		k, _ := kind.Lookup(d.Kind)
		takes, ok := k.(kind.TokenChecker)
		if ok && slices.ContainsFunc(takes.TokensOf(d.Attrs), func(u schema.TokenUse) bool { return u.Pool == pool.Name }) {
			out = append(out, part{c.end(d.Name), c.end(tests.Name)})
		}
	}
	return out
}

func (c *checker) sorted() []parse.Definition {
	var out []parse.Definition
	for _, d := range c.defs {
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b parse.Definition) int { return strings.Compare(a.Name, b.Name) })
	return out
}

func (c *checker) connection(d parse.Definition, l connect.Link) flow {
	f := flow{file: d.File, what: "the connection", fields: inConnection, canState: true, parts: c.parts(d.Name, l.Target, l.Edge),
		at: schema.Place{Field: fmt.Sprintf("connections.%s[%d]", l.Target, l.Entry)}}
	for _, cn := range d.Connections {
		if cn.Target == l.Target && cn.Entry == l.Entry {
			f.stated, f.at.Line = cn.Stated, cn.Line
		}
	}
	return f
}

func (c *checker) link(d parse.Definition, l offer.DataLink) flow {
	return flow{file: cmp.Or(l.File, d.File), at: l.At, what: l.What, fields: inCall, canState: l.CanState, open: l.Open,
		stated: l.Stated, parts: c.parts(d.Name, l.Other, l.Edge)}
}

// together makes one of the calls that differ in nothing but their names, as each would get the same message.
func together(calls []flow) []flow {
	type group struct {
		function string
		open     bool
	}
	first := map[group]int{}
	more := map[int]int{}
	var out []flow
	for _, f := range calls {
		if f.stated == nil && len(f.parts) > 0 {
			g := group{f.parts[0].to.name, f.open}
			if i, seen := first[g]; seen {
				more[i]++
				continue
			}
			first[g] = len(out)
		}
		out = append(out, f)
	}
	for i, n := range more {
		out[i].what += fmt.Sprintf(" (and %d more to the same function)", n)
	}
	return out
}

func (c *checker) check(f flow) {
	if f.stated != nil {
		if d, bad := c.unknownIn(f.file, *f.stated); bad {
			c.add(d)
			return
		}
	}
	for _, p := range f.parts {
		for _, e := range []end{p.from, p.to} {
			if _, known := c.classes[e.class]; !e.unseen && !known && (e.class != "" || e.level.Level == policy.LevelError) {
				return // it is reported, and without it there is nothing to compare
			}
		}
	}
	if len(f.parts) == 0 {
		if f.stated != nil {
			c.unused(f.file, *f.stated, "no data goes along "+f.what)
		}
		return
	}
	if f.stated != nil && !c.statement(f) {
		return
	}
	for i, p := range f.parts {
		unclassified := f.stated == nil && (p.from.class == "" || p.to.class == "")
		if unclassified && slices.ContainsFunc(f.parts[:i], p.isBack) {
			continue // the first way has the same message
		}
		c.compare(f, p)
	}
	if f.open {
		c.openCall(f)
	}
}

func (t Table) unknownIn(file string, s schema.DataStatement) (diag.Diagnostic, bool) {
	if _, known := t.classes[s.Class]; known {
		return diag.Diagnostic{}, false
	}
	return t.unknown(file, s.Place, s.Class), true
}

func (c *checker) unused(file string, s schema.DataStatement, why string) {
	c.add(diag.Diagnostic{Code: diag.CodeStatementUnused, File: file, At: s.Line, Field: s.Field,
		Summary: fmt.Sprintf("%q is not needed: %s", s.Field, why), Hint: "remove it, with its reason"})
}

// lowered is the senders' classifications that cannot become class, sorted.
func (t Table) lowered(senders []end, class string) []string {
	var out []string
	for _, e := range senders {
		if e.class != "" && !t.canBecome(e.class, class) {
			out = append(out, e.class)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func (f flow) senders() []end {
	var out []end
	for _, p := range f.parts {
		out = append(out, p.from)
	}
	return out
}

// statement checks what a flow says of its data, and reports whether that can be relied on.
func (c *checker) statement(f flow) bool {
	unclassified := slices.ContainsFunc(f.parts, func(p part) bool { return p.from.class == "" || p.to.class == "" })
	if !unclassified && !slices.ContainsFunc(f.senders(), func(e end) bool { return e.class != f.stated.Class }) {
		c.unused(f.file, *f.stated, "what goes there is "+f.stated.Class+" anyway")
		return false
	}
	return c.reasoned(f.file, *f.stated, f.fields, f.senders(), unclassified)
}

// reasoned checks what a statement lowers, and that it has a reason if it needs one.
func (c *checker) reasoned(file string, s schema.DataStatement, fields statementFields, senders []end, unclassified bool) bool {
	lowered := c.lowered(senders, s.Class)
	given := slices.Clone(s.LoweredFrom)
	slices.Sort(given)
	if !slices.Equal(given, lowered) {
		var from []string
		for _, e := range senders {
			if e.class != "" && !slices.Contains(from, e.String()) {
				from = append(from, e.String())
			}
		}
		d := diag.Diagnostic{Code: diag.CodeStatementLoweredFrom, File: file, At: s.Line, Field: s.Field}
		switch {
		case len(lowered) == 0:
			d.Summary = fmt.Sprintf("%q lowers nothing, and %s says that it lowers from %s", s.Field, fields.lowered, strings.Join(s.LoweredFrom, " and "))
			d.Hint = "look whether the statement is still right, and remove " + fields.lowered
		case len(given) == 0:
			d.Summary = fmt.Sprintf("%q is %s, which is lower than what the data comes from: %s", s.Field, s.Class, settings.And(from))
			d.Hint = "if the data really is " + s.Class + ", say what it is lowered from, and why:\n" + fields.write(s.Class, lowered, s.Reason == "")
		default:
			d.Summary = fmt.Sprintf("%q is lowered from %s, and the data now comes from %s", s.Field, strings.Join(s.LoweredFrom, " and "), settings.And(from))
			d.Hint = "look again whether the data really is " + s.Class + ". If so, write\n" + fields.write(s.Class, lowered, s.Reason == "")
		}
		c.add(d)
		return false
	}
	if s.Reason == "" && (len(lowered) > 0 || unclassified) {
		why := "it lowers the data's classification"
		if len(lowered) == 0 {
			why = "one end has no classification to compare"
		}
		c.add(diag.Diagnostic{Code: diag.CodeStatementNoReason, File: file, At: s.Line, Field: s.Field,
			Summary: fmt.Sprintf("%q needs a reason, as %s", s.Field, why),
			Hint:    "add " + fields.reason + ", such as: Only the IDs of threads that changed"})
		return false
	}
	return true
}

// compare looks whether what one end sends may go to the other.
func (c *checker) compare(f flow, p part) {
	sent := p.from.class
	if f.stated != nil {
		sent = f.stated.Class
	}
	finding := func(name, code, summary, hint string) {
		c.finding(name, []end{p.from, p.to}, diag.Diagnostic{Code: code, File: f.file, At: f.at.Line, Field: f.at.Field, Summary: summary, Hint: hint})
	}
	switch {
	case f.stated != nil && p.to.class == "":
		return // the statement is what the design asks for
	case p.from.unseen && sent == "":
		finding(policy.NotAllowed, diag.CodeNotAllowed,
			fmt.Sprintf("a page that logs in with %q (%s) shows %s what the APIs of another project answer, and rdk cannot see which data that is", p.from.name, p.from.file, p.to),
			"say it on the connection:\n"+f.fields.write(p.to.class, nil, true))
	case sent == "" || p.to.class == "":
		without := p.from
		if p.from.class != "" {
			without = p.to
		}
		hint := "give " + without.name + " a " + schema.DataClassification
		if f.canState {
			class := cmp.Or(p.to.class, sent)
			if class == "" {
				class = "<which data>"
			}
			hint += ", or say which data goes there:\n" + f.fields.write(class, c.lowered(f.senders(), class), true)
		}
		finding(policy.NotAllowed, diag.CodeNotAllowed,
			fmt.Sprintf("%s takes data from %s to %s, and nobody can tell whether it may go there, as %q has no classification", f.what, p.from, p.to, without.name), hint)
	case !c.canBecome(sent, p.to.class):
		summary := fmt.Sprintf("%s takes data from %s to %s, and %s cannot become %s", f.what, p.from, p.to, sent, p.to.class)
		if f.stated != nil {
			summary = fmt.Sprintf("%s takes data from %s to %s, and says that it is %s, which cannot become %s", f.what, p.from, p.to, sent, p.to.class)
		}
		hint := fmt.Sprintf("if that is a mistake, remove it. If %s is prepared for %s data, change its %s", p.to.name, sent, schema.DataClassification)
		if c.mayUpgrade(sent, p.to.class) {
			hint += fmt.Sprintf(", or add %s to the %s of %s", p.to.class, policy.CanBecomeField, sent)
		}
		hint += "."
		if f.canState && f.stated == nil {
			hint += " If what goes there really is " + p.to.class + ", say so there:\n" + f.fields.write(p.to.class, c.lowered(f.senders(), p.to.class), true)
		}
		finding(policy.NotAllowed, diag.CodeNotAllowed, summary, hint)
	case sent != p.to.class && p.to.keeps:
		finding(policy.Upgraded, diag.CodeUpgraded,
			fmt.Sprintf("%s takes %s data from %s to %s, where it is kept as %s from then on", f.what, sent, p.from, p.to, p.to.class),
			fmt.Sprintf("if it belongs there, say so with %s: %s on the connection, or set the level of %s. Otherwise keep it somewhere else", schema.DataClassification, p.to.class, policy.Upgraded))
	}
}

// openCall looks whether everyone may have what an open call carries.
func (c *checker) openCall(f flow) {
	api, function := f.parts[0].from, f.parts[len(f.parts)-1].from
	bad := func(what, hint string) {
		c.finding(policy.OpenToEveryone, []end{api, function}, diag.Diagnostic{Code: diag.CodeOpenToEveryone, File: f.file, At: f.at.Line, Field: f.at.Field,
			Summary: f.what + " is open to everyone, and carries " + what, Hint: hint})
	}
	const ask = "ask for a login or a role, as for other calls. "
	if f.stated != nil {
		if !c.classes[f.stated.Class].MayBePublic {
			bad(fmt.Sprintf("%s data, which has no %s: true in %s", f.stated.Class, policy.MayBePublicField, c.classes[f.stated.Class].File),
				ask+"Or state a classification that may be public, if that is what it carries")
		}
		return
	}
	for _, e := range []end{api, function} {
		if c.classes[e.class].MayBePublic {
			continue
		}
		bad(fmt.Sprintf("the data of %s, which may not be public", e), ask+"Or if both the request and the answer may be public, say so in the call:\n"+c.publicStatement(f))
		return
	}
}

// publicStatement is a statement to copy for an open call, with a classification that may be public.
func (c *checker) publicStatement(f flow) string {
	for _, class := range c.Classes() {
		if class.MayBePublic {
			return f.fields.write(class.Name, c.lowered(f.senders(), class.Name), true)
		}
	}
	return f.fields.write("<one with "+policy.MayBePublicField+": true>", nil, true)
}

// everyone looks at a definition whose data everyone gets, such as a CDN.
func (c *checker) everyone(d parse.Definition) {
	if !dataOf(d.Kind).ServesEveryone {
		return
	}
	e := c.end(d.Name)
	class, known := c.classes[e.class]
	if class.MayBePublic || !known && (e.class != "" || e.level.Level == policy.LevelError) {
		return // the others are reported
	}
	why := fmt.Sprintf("%s has no %s: true in %s", e.class, policy.MayBePublicField, class.File)
	if !known {
		why = "it has no classification"
	}
	c.finding(policy.OpenToEveryone, []end{e}, diag.Diagnostic{Code: diag.CodeOpenToEveryone, File: d.File, Field: schema.DataClassification,
		Summary: fmt.Sprintf("%q (kind %q) gives everyone what it serves, and %s", d.Name, d.Kind, why),
		Hint:    "give it a classification that may be public, if all that it serves is. If " + cmp.Or(e.class, "this data") + " may be public, say so in the policy"})
}

// shared checks what a bus says of the events that roles outside the project may have (DD-91). Nobody here knows who gets
// them, or what that is prepared for, so there is nothing to compare but with the bus itself.
func (c *checker) shared(d parse.Definition) {
	for _, p := range permissions(d) {
		if p.Stated == nil {
			continue
		}
		if bad, unknown := c.unknownIn(d.File, *p.Stated); unknown {
			c.add(bad)
			continue
		}
		e := c.end(d.Name)
		if _, known := c.classes[e.class]; !known && (e.class != "" || e.level.Level == policy.LevelError) {
			continue // reported
		}
		if e.class == p.Stated.Class {
			c.unused(d.File, *p.Stated, "the bus is "+e.class+" anyway")
			continue
		}
		c.reasoned(d.File, *p.Stated, inConnection, []end{e}, e.class == "")
	}
}

func permissions(d parse.Definition) []events.Permission {
	k, _ := kind.Lookup(d.Kind)
	if s, ok := k.(kind.EventSharer); ok {
		return s.SubscribePermissions(d.Attrs)
	}
	return nil
}

// finding reports d at the level that the project has for the ends: the one with the narrowest scope, and the
// strictest of two that are as narrow.
func (c *checker) finding(name string, ends []end, d diag.Diagnostic) {
	var level Level
	for i, e := range ends {
		l := c.levelOf(name, e.name, e.kind)
		wider, narrower := level.width() < l.width(), level.width() > l.width()
		if i == 0 || wider || !narrower && severity(l.Level) > severity(level.Level) {
			level = l
		}
	}
	c.add(finding(level.Level, d)...)
}

// output checks what a function says of its result. goes is whether its result goes anywhere.
func (c *checker) output(d parse.Definition, goes bool) {
	if bad, unknown := c.unknownIn(d.File, *d.Output); unknown {
		c.add(bad)
		return
	}
	e := c.end(d.Name)
	if _, known := c.classes[e.class]; !known && (e.class != "" || e.level.Level == policy.LevelError) {
		return // reported
	}
	switch {
	case !goes:
		c.unused(d.File, *d.Output, fmt.Sprintf("the result of %q goes nowhere, as nothing that calls it takes an answer", d.Name))
	case e.class == d.Output.Class:
		c.unused(d.File, *d.Output, "the result is "+e.class+" anyway")
	default:
		c.reasoned(d.File, *d.Output, inConnection, []end{e}, e.class == "")
	}
}

// recording checks what a definition says of its log, or of its traces (DD-90). What it says holds where nothing is
// recorded too, as that can differ by environment.
func (c *checker) recording(d parse.Definition, r *parse.Recording, is string) {
	if r == nil || r.Stated == nil || dataOf(d.Kind).Data != schema.HandlesData {
		return
	}
	if bad, unknown := c.unknownIn(d.File, *r.Stated); unknown {
		c.add(bad)
		return
	}
	e := c.end(d.Name)
	if _, known := c.classes[e.class]; !known && (e.class != "" || e.level.Level == policy.LevelError) {
		return // reported
	}
	if e.class == r.Stated.Class {
		c.unused(d.File, *r.Stated, is+" "+e.class+" anyway")
		return
	}
	c.reasoned(d.File, *r.Stated, inConnection, []end{e}, e.class == "")
}

// Statement is one place that says which data goes there.
type Statement struct {
	schema.DataStatement
	File string
	// Definition is what has it, and To the other end. What is of a call of an API, and Result is true for a $output. Record is
	// $logs or $traces, for what the definition says of those.
	Definition, To, What, Record string
	Result                       bool
}

// OtherProjects is the other end of what a bus shares. No definition can have this name.
const OtherProjects = "other projects"

// Statements lists what the definitions say of the data that they send or get, sorted by definition: on connections,
// then in calls, then of a result, and then of its log and its traces.
func Statements(defs []parse.Definition) []Statement {
	sorted := slices.Clone(defs)
	slices.SortStableFunc(sorted, func(a, b parse.Definition) int { return strings.Compare(a.Name, b.Name) })
	var out []Statement
	for _, d := range sorted {
		for _, cn := range d.Connections {
			if cn.Stated != nil {
				out = append(out, Statement{DataStatement: *cn.Stated, File: d.File, Definition: d.Name, To: cn.Target})
			}
		}
		for _, l := range dataLinks(d) {
			if l.Stated != nil {
				out = append(out, Statement{DataStatement: *l.Stated, File: cmp.Or(l.File, d.File), Definition: d.Name, To: l.Other, What: l.What})
			}
		}
		for _, p := range permissions(d) {
			if p.Stated != nil {
				out = append(out, Statement{DataStatement: *p.Stated, File: d.File, Definition: d.Name, To: OtherProjects, What: "the events " + strings.Join(p.Events, ", ")})
			}
		}
		if d.Output != nil {
			out = append(out, Statement{DataStatement: *d.Output, File: d.File, Definition: d.Name, Result: true})
		}
		for _, r := range []struct {
			name string
			says *parse.Recording
		}{{schema.LogsName, d.Logs}, {schema.TracesName, d.Traces}} {
			if r.says != nil && r.says.Stated != nil {
				out = append(out, Statement{DataStatement: *r.says.Stated, File: d.File, Definition: d.Name, Record: r.name})
			}
		}
	}
	return out
}
