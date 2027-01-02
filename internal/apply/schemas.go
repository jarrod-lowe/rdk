package apply

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/classification"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/events"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/eventbus"
	"github.com/jarrod-lowe/rdk/internal/kind/externalschemas"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/kind/queue"
	"github.com/jarrod-lowe/rdk/internal/kind/schedule"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/schemas"
)

// madeUpTime is in the place of ${due_at} when a schedule's message is compared with its schema.
const madeUpTime = "2027-01-01T00:00:00Z"

// carried is one connection that names schemas, or a queue's to its function that names none. What is wrong with its
// settings otherwise, the resolver says.
type carried struct {
	file, at string // at is the entry, as in connections.work[0]
	names    []string
	settings map[string]any
}

// withSchemas puts the schemas that connections name to use (DD-89). It fills in the fixed values that a schema requires
// of what a definition sends itself: a schedule's message, and the event of a table. It reports a schema that is not there,
// data that does not fit its schema, a sender whose schema the other side does not take, and schemas on one queue that
// nothing tells apart. defs is not modified.
func withSchemas(defs []parse.Definition, set schemas.Set) ([]parse.Definition, []diag.Diagnostic) {
	byName := map[string]parse.Definition{}
	for _, d := range defs {
		if d.Kind != "config" { // its name is the project's, and not a resource's
			byName[d.Name] = d
		}
	}
	var ds []diag.Diagnostic
	out := slices.Clone(defs)
	takes := map[string]carried{}     // by the queue
	sent := map[string][]carried{}    // by the queue
	happened := map[string]carried{}  // by the bus and the event's name
	hears := map[string][][2]string{} // by the queue: each event that it gets, as happened has it
	eventKey := func(bus, event string) string { return bus + "/" + event }
	for i, d := range out {
		k, _ := kind.Lookup(d.Kind)
		if n, ok := k.(kind.SchemaNamer); ok {
			for _, use := range n.SchemasNamed(d.Attrs) {
				file := use.File
				if file == "" {
					file = d.File
				}
				ds = append(ds, notUsable(set, file, use.Line, use.Field, use.Name)...)
			}
		}
		connections := slices.Clone(d.Connections)
		for j, c := range connections {
			target, there := byName[c.Target]
			if !there {
				continue
			}
			to, _ := kind.Lookup(target.Kind)
			_, offered, ok := kind.OfferTo(k, to, target.Attrs)
			if !ok {
				continue
			}
			at := fmt.Sprintf("connections.%s[%d]", c.Target, c.Entry)
			c.Settings = emptyFilledIn(set, c.Settings)
			connections[j].Settings = c.Settings
			settings, err := parse.ValidateSettings(d.File, at, offered.Settings, c.Settings)
			if err != nil {
				continue // the resolver says so
			}
			if d.Kind == queue.Name && target.Kind == eventbus.Name {
				heard, _ := settings[events.EventsField].([]string)
				for _, event := range heard {
					hears[d.Name] = append(hears[d.Name], [2]string{eventKey(c.Target, event), event})
				}
				continue
			}
			names, _ := settings[schema.SchemasField].([]string)
			if len(names) == 0 {
				continue
			}
			this := carried{d.File, at, names, settings}
			wrong := sameInGo(this)
			for n, name := range names {
				wrong = append(wrong, notUsable(set, d.File, 0, fmt.Sprintf("%s.%s[%d]", at, schema.SchemasField, n), name)...)
			}
			if len(wrong) > 0 {
				ds = append(ds, wrong...)
				continue
			}
			switch {
			case d.Kind == queue.Name && target.Kind == lambda.Name:
				takes[d.Name] = this
				ds = append(ds, toldApart(set, this)...)
				continue
			case target.Kind == queue.Name:
				sent[c.Target] = append(sent[c.Target], this)
			case target.Kind == eventbus.Name:
				event, _ := settings[events.NameField].(string)
				happened[eventKey(c.Target, event)] = this
			}
			field, as := "", func(v any) any { return v }
			switch {
			case d.Kind == schedule.Name:
				field, as = offer.MessageSetting, dueThen
			case target.Kind == eventbus.Name:
				field = events.ReshapeField
			default:
				continue // the sender has code of its own
			}
			filled := maps.Clone(c.Settings)
			filled[field] = set.FillIn(names[0], settings[field])
			connections[j].Settings = filled
			for _, m := range set.Check(names[0], as(filled[field]), func(s string) bool { return field == events.ReshapeField && strings.Contains(s, "${") }) {
				ds = append(ds, diag.Diagnostic{Code: diag.CodeSchemaMismatch, File: d.File, Field: at + "." + field + m.At,
					Summary: fmt.Sprintf("the %s %q sends what does not fit the schema %q (%s): %s", d.Kind, d.Name, names[0], set.File(names[0]), m.Summary),
					Hint:    m.Hint})
			}
		}
		out[i].Connections = connections
	}
	for _, name := range slices.Sorted(maps.Keys(takes)) {
		q := takes[name]
		for _, s := range sent[name] {
			ds = append(ds, notTaken(s, name, q, "sends to the queue")...)
		}
		for _, event := range hears[name] {
			if s, ok := happened[event[0]]; ok {
				ds = append(ds, notTaken(s, name, q, fmt.Sprintf("sends the event %q, which goes to the queue", event[1]))...)
			}
		}
	}
	return out, ds
}

// withoutSchemas is each connection, and each other place, that could name a schema and names none, for the project's policies
// to say how bad that is. Each side of a connection is one by itself: what the other one names is in the hint. What gets its
// events from a bus does not name the schema again, so a connection to get them is none of these.
func withoutSchemas(defs []parse.Definition) []classification.Missing {
	byName := map[string]parse.Definition{}
	for _, d := range defs {
		if d.Kind != "config" {
			byName[d.Name] = d
		}
	}
	var out []classification.Missing
	type side struct {
		target string
		gives  bool // to the function of a queue, and not to the queue
	}
	named := map[side][]string{}
	var others []side // of out, in the same order
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		for _, c := range d.Connections {
			target, there := byName[c.Target]
			if !there || d.Kind == "config" {
				continue
			}
			to, _ := kind.Lookup(target.Kind)
			_, offered, ok := kind.OfferTo(k, to, target.Attrs)
			if !ok || !slices.ContainsFunc(offered.Settings, func(f schema.Field) bool { return f.Name == schema.SchemasField }) {
				continue
			}
			at := fmt.Sprintf("connections.%s[%d]", c.Target, c.Entry)
			settings, err := parse.ValidateSettings(d.File, at, offered.Settings, c.Settings)
			if err != nil {
				continue // the resolver says so
			}
			here, other := side{c.Target, false}, side{c.Target, true}
			if d.Kind == queue.Name {
				here, other = side{d.Name, true}, side{d.Name, false}
			}
			if names, _ := settings[schema.SchemasField].([]string); len(names) > 0 {
				named[here] = append(named[here], names...)
				continue
			}
			if message, _ := settings[messageField].(schema.TypeRef); message.AWS != "" {
				continue
			}
			what := fmt.Sprintf("the connection to the %s %q", target.Kind, c.Target)
			if event, _ := settings[events.NameField].(string); event != "" {
				what += fmt.Sprintf(", for the event %q,", event)
			}
			out = append(out, classification.Missing{Definition: d, File: d.File, Place: schema.Place{Line: c.Line, Field: at},
				Summary: what + " names no schema", Hint: "add " + schema.SchemasField + ": [<name>]"})
			others = append(others, other)
		}
	}
	for i := range out {
		names := slices.Compact(slices.Sorted(slices.Values(named[others[i]])))
		if len(names) > 0 {
			who := "what sends to the queue names "
			if others[i].gives {
				who = "the queue's function takes "
			}
			out[i].Summary += ", and " + who + strings.Join(names, ", ")
			out[i].Hint = "add " + schema.SchemasField + ": [" + names[0] + "]"
			if len(names) > 1 {
				out[i].Hint += ", or the right one of the others"
			}
		}
	}
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		n, ok := k.(kind.SchemaNamer)
		if !ok {
			continue
		}
		for _, use := range n.SchemasNotNamed(d.Attrs) {
			hint := "write { schema: <name> } in its place"
			if use.File != "" {
				hint = "write " + use.Field[strings.LastIndex(use.Field, ".")+1:] + "-schema: <name> in its place"
			}
			out = append(out, classification.Missing{Definition: d, File: cmp.Or(use.File, d.File), Place: schema.Place{Line: use.Line, Field: use.Field},
				Summary: fmt.Sprintf("%q names the Go type %s, and no schema", use.Field, use.Type), Hint: hint})
		}
	}
	for i := range out {
		out[i].Hint += ". A schema is a file in " + schema.SchemasDir + "/, or another repository's, from an " + externalschemas.Name + ". If this one is right without, add an exception with a reason to a " + policy.Schemas + ", under " + policy.ExceptionsField
	}
	return out
}

// messageField is the setting of a queue's connection to its function with the Go type of a message.
const messageField = "message"

// emptyFilledIn is settings with the fixed values of its schema in an empty message or event, as a schema may need nothing
// else from the author. An empty one with no fixed values is a mistake, which the check of the settings reports.
func emptyFilledIn(set schemas.Set, settings map[string]any) map[string]any {
	names, _ := settings[schema.SchemasField].([]any)
	if len(names) != 1 {
		return settings
	}
	name, _ := names[0].(string)
	for _, field := range []string{offer.MessageSetting, events.ReshapeField} {
		if m, ok := settings[field].(map[string]any); ok && len(m) == 0 {
			settings = maps.Clone(settings)
			settings[field] = set.FillIn(name, m)
		}
	}
	return settings
}

// notUsable reports a name that no schema has, or one of a schema that can be null as a whole, which its Go type cannot say.
func notUsable(set schemas.Set, file string, line int, field, name string) []diag.Diagnostic {
	if set.CanBeNull(name) {
		return []diag.Diagnostic{{Code: diag.CodeSchemaCanBeNull, File: file, At: line, Field: field,
			Summary: fmt.Sprintf("the schema %q (%s) can be null as a whole, and what is sent here cannot", name, set.File(name)),
			Hint:    "take null out of the schema, and say it in each field that can be null: anyOf: [{ $ref: " + name + ".yaml }, { type: 'null' }]"}}
	}
	if set.Has(name) {
		return nil
	}
	source, _ := schema.SplitSchema(name)
	hint := "add " + schema.SchemasDir + "/" + name + ".yaml"
	if source != "" {
		hint = fmt.Sprintf("%s has no schema of that name in the version that is taken here", source)
		if len(set.NamesOf(source)) == 0 {
			hint = fmt.Sprintf("there is no definition %q of the kind %s: add one, and run rdk fetch", source, externalschemas.Name)
		}
	}
	if near, ok := parse.Nearest(name, set.Names()); ok {
		hint = fmt.Sprintf("did you mean %q?", near)
	} else if names := set.Names(); len(names) > 0 {
		hint += ", or name one of the schemas there are: " + strings.Join(names, ", ")
	}
	return []diag.Diagnostic{{Code: diag.CodeSchemaUnknown, File: file, At: line, Field: field,
		Summary: fmt.Sprintf("there is no schema called %q", name), Hint: hint}}
}

// sameInGo reports schemas of one connection that would give methods the same name, as the project's own mailer-index-job does
// that of mailer/index-job.
func sameInGo(c carried) []diag.Diagnostic {
	var out []diag.Diagnostic
	is := map[string]string{}
	for i, name := range c.names {
		method := schema.SchemaGoName(name)
		if other, twice := is[method]; twice {
			out = append(out, diag.Diagnostic{Code: diag.CodeSchemaName, File: c.file, Field: fmt.Sprintf("%s.%s[%d]", c.at, schema.SchemasField, i),
				Summary: fmt.Sprintf("the schemas %q and %q would both be %s in the name of a method in Go", other, name, method),
				Hint:    "rename one of them, or the source, so that they differ in more than dashes"})
		}
		is[method] = name
	}
	return out
}

// toldApart checks that the function of a queue can tell which schema a message is of.
func toldApart(set schemas.Set, q carried) []diag.Diagnostic {
	if len(q.names) < 2 {
		return nil
	}
	if _, _, ok := set.ToldApart(q.names); ok {
		return nil
	}
	return []diag.Diagnostic{{Code: diag.CodeSchemaNotToldApart, File: q.file, Field: q.at + "." + schema.SchemasField,
		Summary: fmt.Sprintf("nothing in a message says which of the schemas %s it is of", strings.Join(q.names, ", ")),
		Hint:    "give each of them a field of the same name, such as type, that it requires, with a const in it that none of the others has: a text, a whole number, or true or false. Or make a queue for each"}}
}

// notTaken reports each schema of a sender that the function of a queue does not take.
func notTaken(s carried, name string, q carried, does string) []diag.Diagnostic {
	var out []diag.Diagnostic
	for i, sends := range s.names {
		if !slices.Contains(q.names, sends) {
			out = append(out, diag.Diagnostic{Code: diag.CodeSchemaNotTaken, File: s.file, Field: fmt.Sprintf("%s.%s[%d]", s.at, schema.SchemasField, i),
				Summary: fmt.Sprintf("this %s %q with the schema %q, and the queue's function takes %s (%s in %s)", does, name, sends, strings.Join(q.names, ", "), q.at+"."+schema.SchemasField, q.file),
				Hint:    fmt.Sprintf("name a schema that the function takes, or add %s to those of the queue", sends)})
		}
	}
	return out
}

// dueThen is a schedule's message as it is at the made-up time.
func dueThen(v any) any {
	switch v := v.(type) {
	case string:
		return strings.ReplaceAll(v, schedule.Placeholder, madeUpTime)
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = dueThen(v[i])
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for k := range v {
			out[k] = dueThen(v[k])
		}
		return out
	}
	return v
}
