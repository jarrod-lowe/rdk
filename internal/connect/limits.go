package connect

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// resolveLimits resolves a definition's `limits:` (DD-37). links are its connections that
// are good. The policy of a limit is made by the Effects of the targets, from the limit's own
// settings, so that a limit and a connection cannot disagree on what a setting means.
//
// A limit with an error, or on a connection with one, has no Policy, and there is no graph then. The kind still gets it,
// so that all errors are reported at once.
//
// needed is what the definition's role needs besides, to have limits at all.
func resolveLimits(c parse.Definition, links []Link, byName map[string]parse.Definition, lookup func(string) (kind.Kind, bool), pn Names) (limits []offer.Limit, needed []offer.Rendered, ds []diag.Diagnostic) {
	if len(c.Limits) == 0 {
		return nil, nil, nil
	}
	ck, _ := lookup(c.Kind)
	limiter, ok := ck.(kind.Limiter)
	if !ok {
		return nil, nil, []diag.Diagnostic{limitBug(c, "limits", "kind %q has limits but cannot have them; parse should have rejected this", c.Kind)}
	}
	unnamed := false
	through, more := throughLimits(c, links)
	ds = append(ds, more...)
	var allowed []allowedEntry
	for _, given := range c.Limits {
		r := limitResolver{c: c, limiter: limiter, links: links, byName: byName, lookup: lookup, names: pn, through: through,
			field: "limits." + given.Name}
		limit := r.resolve(given)
		limits, ds, allowed = append(limits, limit), append(ds, r.ds...), append(allowed, r.allowed...)
		for _, e := range limit.Allow {
			unnamed = unnamed || pn.unnamed(e.Target)
		}
	}
	ds = append(ds, writableRows(c, limits, allowed)...)
	for _, fe := range limiter.CheckLimits(c.Attrs, limits) {
		if unnamed && fe.Code == diag.CodeLimitPolicyUnchecked {
			continue // the error for the name is enough
		}
		if !diag.Known(fe.Code) {
			ds = append(ds, limitBug(c, "limits", "kind %q reported %q, which is not a registered diagnostic code: %s", c.Kind, fe.Code, fe.Summary))
			continue
		}
		ds = append(ds, diag.Diagnostic{Code: fe.Code, File: c.File, Field: fe.Field, Summary: fe.Summary, Hint: fe.Hint})
	}
	for _, p := range limiter.LimitPolicies() {
		// With no target, there is no output to refer to.
		r, err := offer.PolicyWith(p).Render(func(output, _ string) string {
			ds = append(ds, limitBug(c, "limits", "what the limits of kind %q need refers to the output %q", c.Kind, output))
			return ""
		})
		if err != nil {
			ds = append(ds, limitBug(c, "limits", "what the limits of kind %q need: %v", c.Kind, err))
			continue
		}
		needed = append(needed, r)
	}
	return limits, needed, ds
}

// allowedEntry is what one entry of a limit's allow lets through.
type allowedEntry struct {
	field, target string
	policies      []offer.IdentityPolicy
}

// writableRows refuses each entry of any limit that could write the rows in which a value from
// rows finds a caller's ids. The code could else add an id to the caller's own.
func writableRows(c parse.Definition, limits []offer.Limit, allowed []allowedEntry) []diag.Diagnostic {
	var ds []diag.Diagnostic
	for _, e := range allowed {
		field := writableFrom(limits, e)
		if field == "" {
			continue
		}
		ds = append(ds, diag.Diagnostic{Code: diag.CodeLimitRowsWritable, File: c.File, Field: e.field,
			Summary: fmt.Sprintf("%q could write the rows that say which ids a caller has for %q, so the function could add one", e.field, field),
			Hint:    "make that entry read-only, hold it to other rows, or write those rows in another function"})
	}
	return ds
}

// writableFrom is the first value from rows whose rows the entry could write, or "".
func writableFrom(limits []offer.Limit, e allowedEntry) string {
	for _, l := range limits {
		for _, v := range l.Values {
			if v.Source != offer.FromRows || v.Rows.In != e.target {
				continue
			}
			for _, p := range e.policies {
				writes := p.Effect == "Allow" && slices.ContainsFunc(p.Actions, func(a string) bool {
					return slices.ContainsFunc(v.Rows.Table.Writes, func(w string) bool { return covers(strings.ToLower(a), strings.ToLower(w)) })
				})
				if writes && slices.ContainsFunc(v.Rows.Table.Needs, func(n offer.IdentityPolicy) bool { return !apart(p.Condition, n.Condition) }) {
					return "limits." + l.Name + ".values." + v.Name
				}
			}
		}
	}
	return ""
}

// apart says whether no call can meet both conditions: they have the same test of the same key,
// with no value in common. It can only err by saying no.
func apart(a, b []perm.Operator) bool {
	for _, one := range a {
		if strings.Contains(one.Name, "Not") {
			continue
		}
		for _, other := range b {
			if one.Name != other.Name {
				continue
			}
			for _, k := range one.Keys {
				for _, o := range other.Keys {
					if strings.EqualFold(k.Name, o.Name) && !slices.ContainsFunc(k.Values, func(v string) bool {
						return slices.ContainsFunc(o.Values, func(w string) bool { return overlap(v, w) })
					}) {
						return true
					}
				}
			}
		}
	}
	return false
}

// overlap says whether some text could match both patterns. A caller's value counts as a *.
func overlap(a, b string) bool {
	x, y := []rune(parse.Placeholder.ReplaceAllString(a, "*")), []rune(parse.Placeholder.ReplaceAllString(b, "*"))
	// next[j] says whether the rest of x after i, and of y from j, overlap.
	next := make([]bool, len(y)+1)
	for i := len(x); i >= 0; i-- {
		row := make([]bool, len(y)+1)
		for j := len(y); j >= 0; j-- {
			switch {
			case i == len(x) && j == len(y):
				row[j] = true
			case i < len(x) && x[i] == '*':
				row[j] = next[j] || j < len(y) && row[j+1]
			case j < len(y) && y[j] == '*':
				row[j] = row[j+1] || i < len(x) && next[j]
			case i < len(x) && j < len(y):
				row[j] = next[j+1] && (x[i] == y[j] || x[i] == '?' || y[j] == '?')
			}
		}
		next = row
	}
	return next[0]
}

// passed is what every limit of a definition lets through whole.
type passed struct{ targets, actions []string }

// throughLimits finds it among the connections (offer.PolicyDocument.InLimits). A limit allows
// those actions on anything, which is short, and as AWS takes only what the role allows too,
// that is what the connections give. So no other connection may give one of the actions: the
// limits would let that through as well.
func throughLimits(c parse.Definition, links []Link) (passed, []diag.Diagnostic) {
	var p passed
	for _, l := range links {
		for _, e := range l.Effects {
			if d, ok := e.Document(); ok && d.InLimits {
				p.targets, p.actions = append(p.targets, l.Target), append(p.actions, d.Actions...)
			}
		}
	}
	slices.Sort(p.targets)
	slices.Sort(p.actions)
	p.targets, p.actions = slices.Compact(p.targets), slices.Compact(p.actions)

	var ds []diag.Diagnostic
	reported := map[string]bool{}
	for _, l := range links {
		for _, e := range l.Effects {
			var gives []string
			if policy, ok := e.Policy(); ok && policy.Effect == "Allow" {
				gives = policy.Actions
			}
			if d, ok := e.Document(); ok && !d.InLimits {
				gives = d.Actions
			}
			statements, _ := e.Access()
			for _, s := range statements {
				gives = append(gives, s.Actions...)
			}
			for _, a := range p.actions {
				if reported[l.Target] || !slices.ContainsFunc(gives, func(g string) bool { return covers(strings.ToLower(g), strings.ToLower(a)) }) {
					continue
				}
				reported[l.Target] = true
				ds = append(ds, diag.Diagnostic{Code: diag.CodeLimitLetsThrough, File: c.File, Field: "connections." + l.Target,
					Summary: fmt.Sprintf("the connection to %q also gives %s, which every limit of %q lets through for %s, so no limit would hold what it gives", l.Target, a, c.Name, strings.Join(p.targets, ", ")),
					Hint:    "take that action out of what the connection gives, or give it to another function"})
			}
		}
	}
	return p, ds
}

func limitBug(c parse.Definition, field, format string, args ...any) diag.Diagnostic {
	return diag.Diagnostic{Code: diag.CodeInternal, File: c.File, Field: field, Summary: fmt.Sprintf(format, args...), Hint: "this is an rdk bug: report it"}
}

// limitResolver resolves one limit.
type limitResolver struct {
	c       parse.Definition
	limiter kind.Limiter
	links   []Link
	byName  map[string]parse.Definition
	lookup  func(string) (kind.Kind, bool)
	names   Names
	through passed

	field     string
	variables map[string]offer.Length
	allowed   []allowedEntry
	ds        []diag.Diagnostic
}

func (r *limitResolver) fail(code, field, summary, hint string) {
	r.ds = append(r.ds, diag.Diagnostic{Code: code, File: r.c.File, Field: field, Summary: summary, Hint: hint})
}

func (r *limitResolver) bug(field, format string, args ...any) {
	r.ds = append(r.ds, limitBug(r.c, field, format, args...))
}

func (r *limitResolver) resolve(given parse.Limit) offer.Limit {
	r.variables = map[string]offer.Length{}
	out := offer.Limit{Name: given.Name, Description: given.Description, Values: given.Values, Through: r.through.targets, Variables: r.variables}
	out.Values = slices.Clone(given.Values)
	for i, v := range out.Values {
		if v.Source == offer.FromRows {
			out.Values[i].Rows = r.rows(r.field+".values."+v.Name, *v.Rows)
		}
	}
	var statements []json.RawMessage
	whole := true
	for _, cn := range given.Allow {
		field := fmt.Sprintf("%s.allow.%s[%d]", r.field, cn.Target, cn.Entry)
		settings, policies, ok := r.entry(field, cn, given.Values)
		if !ok {
			whole = false
			continue
		}
		if slices.ContainsFunc(out.Allow, func(e offer.LimitEntry) bool {
			return e.Target == cn.Target && reflect.DeepEqual(e.Settings, settings)
		}) {
			r.fail(diag.CodeConnectionMultiple, field, fmt.Sprintf("%q allows the same as an entry before it", field), "remove one of them")
			continue
		}
		r.allowed = append(r.allowed, allowedEntry{field, cn.Target, policies})
		out.Allow = append(out.Allow, offer.LimitEntry{Target: cn.Target, Settings: settings})
		for _, p := range policies {
			text, err := r.statement(cn.Target, p)
			if err != nil {
				r.bug(field, "a statement for %q cannot be in a limit: %v", cn.Target, err)
				break
			}
			if !slices.ContainsFunc(statements, func(s json.RawMessage) bool { return bytes.Equal(s, text) }) {
				statements = append(statements, text)
			}
		}
	}
	if len(r.through.actions) > 0 {
		text, err := r.statement("", offer.IdentityPolicy{Effect: "Allow", Actions: r.through.actions, Resources: []offer.Value{offer.Literal("*")}})
		if err != nil {
			r.bug(r.field, "what %s gives cannot be in a limit: %v", strings.Join(r.through.targets, ", "), err)
		}
		statements = append(statements, text)
	}
	// As written, so that an entry with another error does not also make its values unused.
	used := map[string]bool{}
	for _, cn := range given.Allow {
		for _, setting := range cn.Settings {
			for _, text := range parse.Texts(setting) {
				for _, m := range parse.Placeholder.FindAllStringSubmatch(text, -1) {
					used[m[1]] = true
				}
			}
		}
	}
	for _, v := range given.Values {
		if !used[v.Name] {
			r.fail(diag.CodeLimitValueUnused, r.field+".values."+v.Name,
				fmt.Sprintf("nothing in %q uses the value %q", r.field+".allow", v.Name),
				fmt.Sprintf("put ${%s} in a setting there, or remove the value", v.Name))
		}
	}
	policy, err := plainJSON(struct {
		Version   string
		Statement []json.RawMessage
	}{"2012-10-17", statements})
	if err != nil {
		r.bug(r.field, "writing the policy: %v", err)
	}
	if whole && len(r.ds) == 0 {
		out.Policy = string(policy)
	}
	return out
}

// rows checks where a caller's ids are: in a table that the function may query for them, by its
// connections. It returns that with what the table's kind says.
func (r *limitResolver) rows(field string, rows offer.LimitRows) *offer.LimitRows {
	if hint, ok := r.connected(rows.In, "add the connection: the function reads the rows itself"); !ok {
		r.fail(diag.CodeLimitNotConnected, field+".in", fmt.Sprintf("%q is %q, which %q does not connect to", field+".in", rows.In, r.c.Name), hint)
		return &rows
	}
	t := r.byName[rows.In]
	tk, _ := r.lookup(t.Kind)
	keeper, ok := tk.(kind.RowKeeper)
	if !ok {
		r.fail(diag.CodeLimitRowsNoTable, field+".in", fmt.Sprintf("%q is %q, whose kind is %q and has no rows", field+".in", rows.In, t.Kind), "name a dynamodb-table that the function connects to")
		return &rows
	}
	var given []offer.IdentityPolicy
	linked := false
	for _, l := range r.links {
		if l.Target == rows.In {
			linked = true
			given = append(given, statementsOf(l.Effects)...)
		}
	}
	if !linked {
		return &rows // the connection has an error, which is reported
	}
	rows.Table = keeper.RowTable(t.Attrs, rows.Partition)
	if rows.Variable, _, ok = r.delivered(rows.In, rows.Table.Name); !ok {
		r.bug(field, "the connection to %q does not deliver the output %q", rows.In, rows.Table.Name)
	}
	if err := excess(rows.Table.Needs, given); err != nil {
		hint := fmt.Sprintf("connect to %q without rows; the profile read-only is enough", rows.In)
		if start, _, _ := strings.Cut(rows.Partition, "${"); start != "" {
			hint = fmt.Sprintf("give the function a connection to %q with rows: [%q]; the profile read-only is enough", rows.In, start+"*")
		}
		r.fail(diag.CodeLimitRowsNotReadable, field+".partition", fmt.Sprintf("the function cannot read the rows that %q names: %v", field+".partition", err), hint)
	}
	return &rows
}

// connected says whether the definition connects to the target, and if not, what to do.
func (r *limitResolver) connected(target, hint string) (string, bool) {
	var connected []string
	for _, o := range r.c.Connections {
		connected = append(connected, o.Target)
	}
	if best, near := parse.Nearest(target, connected); near {
		hint = fmt.Sprintf("did you mean %q?", best)
	}
	return hint, slices.Contains(connected, target)
}

// delivered is the variable in which a connection delivers an output of its target.
func (r *limitResolver) delivered(target, output string) (string, offer.Length, bool) {
	for _, l := range r.links {
		if l.Target != target {
			continue
		}
		for _, e := range l.Effects {
			kv, ok := e.Pair()
			if !ok {
				continue
			}
			if o, s, isRef := kv.Value.Ref(); isRef && o == output && s == "" {
				return r.limiter.DeliveredKey(target, kv.Key), kv.ValueLength, true
			}
		}
	}
	return "", offer.Length{}, false
}

// entry checks one entry of allow. It returns its settings, and what they allow.
func (r *limitResolver) entry(field string, cn parse.Connection, values []offer.LimitValue) (map[string]any, []offer.IdentityPolicy, bool) {
	at := r.field + ".allow." + cn.Target
	if hint, ok := r.connected(cn.Target, "add the connection: a limit narrows what a connection gives, and gives nothing itself"); !ok {
		r.fail(diag.CodeLimitNotConnected, at, fmt.Sprintf("%q allows something on %q, which %q does not connect to", at, cn.Target, r.c.Name), hint)
		return nil, nil, false
	}
	var given []offer.IdentityPolicy
	linked := false
	for _, l := range r.links {
		if l.Target == cn.Target {
			linked = true
			given = append(given, statementsOf(l.Effects)...)
		}
	}
	if !linked {
		return nil, nil, false // the connection has an error, which is reported
	}

	if slices.Contains(r.through.targets, cn.Target) {
		r.fail(diag.CodeLimitTargetCannotNarrow, at,
			fmt.Sprintf("%q is not needed in a limit: every limit of %q lets the function use it already, the same for all callers", cn.Target, r.c.Name),
			"remove it from allow, and keep the connection")
		return nil, nil, false
	}
	t := r.byName[cn.Target]
	tk, _ := r.lookup(t.Kind)
	target, off, _ := kind.OfferTo(tk, t.Attrs, r.limiter.Capabilities()) // it is connected, so it has an offer
	if slices.Contains(off.Requires, offer.Secret) {
		r.fail(diag.CodeLimitTargetCannotNarrow, at,
			fmt.Sprintf("%q cannot be in a limit: %q reads a secret by itself, and it is the same for all callers", cn.Target, r.c.Name),
			"remove it from allow, and keep the connection: the code that rdk writes reads the secret, and the credentials of a limit cannot")
		return nil, nil, false
	}
	if !slices.ContainsFunc(off.Settings, func(f schema.Field) bool { return f.InLimit }) {
		r.fail(diag.CodeLimitTargetCannotNarrow, at,
			fmt.Sprintf("%q cannot be in a limit: no setting of a connection to it (kind %q) can hold a value of the caller", cn.Target, t.Kind),
			"remove it: the credentials of a limit then reach nothing there; only a connection to an s3-bucket, a dynamodb-table or a vector-bucket can be narrowed. For the rest, use a function without limits")
		return nil, nil, false
	}
	settings, err := parse.ValidateLimitSettings(r.c.File, field, off.Settings, cn.Settings)
	if err != nil {
		var de *diag.Error
		if errors.As(err, &de) {
			r.ds = append(r.ds, de.Diagnostic)
		} else {
			r.bug(field, "validating settings: %v", err)
		}
		return nil, nil, false
	}
	if checker, ok := target.(kind.LimitEntryChecker); ok {
		if fe := checker.CheckLimitEntry(settings); fe != nil {
			at := field + "." + fe.Field
			if !diag.Known(fe.Code) {
				r.bug(at, "kind %q reported %q, which is not a registered diagnostic code: %s", t.Kind, fe.Code, fe.Summary)
			} else {
				r.fail(fe.Code, at, fmt.Sprintf("%q %s", at, fe.Summary), fe.Hint)
			}
			return nil, nil, false
		}
	}
	if !r.placeholders(field, off.Settings, settings, values) {
		return nil, nil, false
	}

	effects, err := target.Effects(cn.Target, t.Attrs, settings, r.names.primary(cn.Target), r.limiter.Capabilities())
	if err != nil {
		r.bug(field, "kind %q failed to compute the effects of a limit on %q: %v", t.Kind, cn.Target, err)
		return nil, nil, false
	}
	for _, e := range effects {
		if err := e.Valid(); err != nil {
			r.bug(field, "kind %q returned an invalid effect for a limit on %q: %v", t.Kind, cn.Target, err)
			return nil, nil, false
		}
	}
	policies := statementsOf(effects)
	if len(policies) == 0 {
		r.bug(field, "kind %q allows nothing in a limit on %q", t.Kind, cn.Target)
		return nil, nil, false
	}
	if err := excess(policies, given); err != nil {
		r.fail(diag.CodeLimitExceedsConnection, field, fmt.Sprintf("%q allows more than the connection to %q gives: %v", field, cn.Target, err),
			"allow less, or widen the connection; settings that are left out have the same defaults as in a connection")
		return nil, nil, false
	}
	return settings, policies, true
}

// placeholders checks that each ${name} in the settings is one of the values.
func (r *limitResolver) placeholders(field string, fields []schema.Field, settings map[string]any, values []offer.LimitValue) bool {
	var names []string
	for _, v := range values {
		names = append(names, v.Name)
	}
	ok := true
	for _, f := range fields {
		if !f.InLimit {
			continue // parse has refused any there
		}
		for i, text := range parse.Texts(settings[f.Name]) {
			at := field + "." + f.Name
			if f.Type == schema.ListType {
				at = fmt.Sprintf("%s[%d]", at, i)
			}
			for _, m := range parse.Placeholder.FindAllStringSubmatch(text, -1) {
				if slices.Contains(names, m[1]) {
					continue
				}
				ok = false
				hint := "the values are " + strings.Join(names, ", ") + ": use one, or add it to values"
				if len(names) == 0 {
					hint = fmt.Sprintf("the limit has no values: add values: { %s: { from: <where it comes from> } }, or write the text itself", m[1])
				}
				if best, near := parse.Nearest(m[1], names); near {
					hint = fmt.Sprintf("did you mean %q?", best)
				}
				r.fail(diag.CodeLimitValueUndefined, at, fmt.Sprintf("%q uses ${%s}, which is not one of the limit's values", at, m[1]), hint)
			}
		}
	}
	return ok
}

// statement is one statement of a limit's policy. What refers to an output of the target
// becomes the variable that the connection delivers it in.
func (r *limitResolver) statement(target string, p offer.IdentityPolicy) (json.RawMessage, error) {
	var bad error
	text := func(v offer.Value) string {
		return v.Render(func(output, suffix string) string {
			if key, length, ok := r.delivered(target, output); ok {
				r.variables[key] = length
				return "${env:" + key + "}" + suffix
			}
			bad = fmt.Errorf("it refers to the output %q, which the connection does not deliver", output)
			return ""
		})
	}
	var resources []string
	for _, v := range p.Resources {
		resources = append(resources, text(v))
	}
	for _, a := range p.Actions {
		// A role that is assumed does not keep the limit.
		if service, _, _ := strings.Cut(a, ":"); covers(service, "sts") {
			return nil, fmt.Errorf("the action %q could assume a role, which would lose the limit", a)
		}
	}
	out := struct {
		Effect           string
		Action, Resource any
		Condition        map[string]map[string]any `json:",omitempty"`
	}{Effect: p.Effect, Action: shortList(p.Actions), Resource: shortList(resources)}
	seen := map[string]bool{}
	for _, op := range p.Condition {
		for _, key := range op.Keys {
			// In one statement IAM would take a second as more values for the first.
			id := op.Name + " " + strings.ToLower(key.Name)
			if seen[id] {
				return nil, fmt.Errorf("it has two conditions %s on %s", op.Name, key.Name)
			}
			seen[id] = true
			if out.Condition == nil {
				out.Condition = map[string]map[string]any{}
			}
			if out.Condition[op.Name] == nil {
				out.Condition[op.Name] = map[string]any{}
			}
			out.Condition[op.Name][key.Name] = shortList(key.Values)
		}
	}
	b, err := plainJSON(out)
	return b, errors.Join(bad, err)
}

// shortList is a list as IAM's shorter form has it: a list of one is its item.
func shortList(in []string) any {
	if len(in) == 1 {
		return in[0]
	}
	return in
}

// plainJSON is v without the escapes that JSON for a web page needs, which would make a
// policy longer.
func plainJSON(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(b.Bytes()), nil
}

// statementsOf is the statements for the consumer's role among effects.
func statementsOf(effects []offer.Effect) []offer.IdentityPolicy {
	var out []offer.IdentityPolicy
	for _, e := range effects {
		if p, ok := e.Policy(); ok {
			out = append(out, p)
		}
	}
	return out
}

// excess says what a limit allows that the connection does not, or nil. AWS would refuse it
// anyway, as the credentials can do only what both allow. But the author thinks otherwise.
//
// Each action on each resource has to be within one statement of the connection. It can only
// err by refusing: a limit whose access is split over two statements, say.
func excess(limit, connection []offer.IdentityPolicy) error {
	for _, p := range limit {
		if p.Effect != "Allow" {
			continue
		}
		for _, action := range p.Actions {
			var may []offer.IdentityPolicy
			for _, c := range connection {
				if c.Effect == "Allow" && slices.ContainsFunc(c.Actions, func(a string) bool { return covers(strings.ToLower(a), strings.ToLower(action)) }) {
					may = append(may, c)
				}
			}
			if len(may) == 0 {
				return fmt.Errorf("the connection does not allow %s", action)
			}
			for _, resource := range p.Resources {
				if !slices.ContainsFunc(may, func(c offer.IdentityPolicy) bool {
					return slices.ContainsFunc(c.Resources, func(r offer.Value) bool { return within(resource, r) }) && conditionsHold(p.Condition, c.Condition)
				}) {
					return fmt.Errorf("the connection allows %s on less", action)
				}
			}
		}
	}
	return nil
}

// within says whether every resource of one value is also of the other.
func within(narrow, wide offer.Value) bool {
	if text, ok := wide.Literal(); ok && text == "*" {
		return true
	}
	output, suffix, isRef := narrow.Ref()
	wideOutput, wideSuffix, wideRef := wide.Ref()
	if isRef != wideRef || output != wideOutput {
		return false
	}
	if !isRef {
		suffix, _ = narrow.Literal()
		wideSuffix, _ = wide.Literal()
	}
	return covers(wideSuffix, suffix)
}

// conditionsHold says whether each of the connection's conditions is among the limit's, with
// no other values.
func conditionsHold(limit, connection []perm.Operator) bool {
	for _, op := range connection {
		for _, wide := range op.Keys {
			if !slices.ContainsFunc(limit, func(l perm.Operator) bool {
				return l.Name == op.Name && slices.ContainsFunc(l.Keys, func(narrow perm.Key) bool {
					return strings.EqualFold(narrow.Name, wide.Name) && valuesHold(op.Name, narrow.Values, wide.Values)
				})
			}) {
				return false
			}
		}
	}
	return true
}

// valuesHold says whether a condition with the narrow values is met only if one with the
// wide values is.
func valuesHold(operator string, narrow, wide []string) bool {
	if strings.Contains(operator, "Not") { // there, fewer values allow more
		return slices.Equal(narrow, wide)
	}
	like := strings.Contains(operator, "Like")
	return !slices.ContainsFunc(narrow, func(v string) bool {
		return !slices.ContainsFunc(wide, func(w string) bool { return v == w || like && covers(w, v) })
	})
}

// covers says whether IAM's pattern matches everything that text does, which can be a
// pattern, too, or have a caller's value in it. Only a * takes in a * or a value.
func covers(pattern, text string) bool {
	const value = '\x00'
	t := []rune(parse.Placeholder.ReplaceAllString(text, string(value)))
	// reach[i] says whether the pattern so far matches the first i characters.
	reach := make([]bool, len(t)+1)
	reach[0] = true
	for _, c := range pattern {
		next := make([]bool, len(t)+1)
		for i := range next {
			switch {
			case c == '*':
				next[i] = reach[i] || i > 0 && next[i-1]
			case i > 0 && reach[i-1]:
				next[i] = t[i-1] == c || c == '?' && t[i-1] != '*' && t[i-1] != value
			}
		}
		reach = next
	}
	return reach[len(t)]
}
