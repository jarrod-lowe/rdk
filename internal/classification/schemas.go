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
	"github.com/jarrod-lowe/rdk/internal/openapi"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/schemas"
)

// A schema and its fields can each say of which classification they are (DD-89). Each has to be one of the project's. What is
// in something has to be of the same classification, or one that can become it. And all of them have to be the same as what
// carries the data, or able to become that. Nothing that a connection states excuses that: it would say that the data was
// removed, and the schema says that it is there.

// Schemas checks the classifications in the schemas: those of the project, and those in the documents of its APIs. graph is
// what the connections of defs come to.
func (t Table) Schemas(defs []parse.Definition, graph connect.Graph, set schemas.Set) []diag.Diagnostic {
	c := schemaChecker{checker{Table: t, defs: map[string]parse.Definition{}}, set, map[string]bool{}}
	for _, d := range defs {
		if d.Kind != "config" { // its name is the project's
			c.defs[d.Name] = d
		}
	}
	for _, name := range set.Names() {
		// Another repository's names mean nothing in a project that has none of its own.
		if source, _ := schema.SplitSchema(name); source == "" || t.Any() {
			c.stated(set.Classes(name), "")
		}
	}
	sorted := c.sorted()
	for _, d := range sorted {
		for _, l := range dataLinks(d) {
			c.stated(l.Sent, l.File)
			c.stated(l.Answered, l.File)
		}
	}
	if !t.Any() {
		return c.found
	}
	sent := c.events()
	for _, d := range sorted {
		flows := map[string]flow{} // by the other end
		node, _ := graph.Node(d.Name)
		for _, l := range node.Out {
			f := c.connection(d, l)
			if len(f.parts) == 0 { // such as a schedule, whose message is its author's: what it names, the other one gets
				f.parts = []part{{c.end(d.Name), c.end(l.Target)}}
			}
			flows[l.Target] = f
			for _, cn := range d.Connections {
				if cn.Target != l.Target || cn.Entry != l.Entry {
					continue
				}
				for _, name := range texts(cn.Settings[schema.SchemasField]) {
					c.carries(f, false, set.Classes(name), fmt.Sprintf("the schema %q", name), "")
				}
				for _, event := range heard(cn.Settings) {
					for _, name := range sent[cn.Target+"/"+event] {
						c.carries(f, false, set.Classes(name), fmt.Sprintf("the schema %q, which the event %q has,", name, event), "")
					}
				}
			}
		}
		for _, l := range dataLinks(d) {
			if _, exists := c.defs[l.Other]; exists {
				f := c.link(d, l)
				c.carries(f, false, l.Sent, "the request", l.File)
				c.carries(f, true, l.Answered, "an answer", l.File)
			}
		}
		k, _ := kind.Lookup(d.Kind)
		namer, ok := k.(kind.SchemaNamer)
		if !ok {
			continue
		}
		for _, use := range namer.SchemasNamed(d.Attrs) {
			what := fmt.Sprintf("the schema %q", use.Name)
			place := schema.Place{Line: use.Line, Field: use.Field}
			if use.Function != "" {
				if f, connected := flows[use.Function]; connected { // a step: its file says more than the connection
					f.what, f.file, f.at = "the step", cmp.Or(use.File, d.File), place
					c.carries(f, use.Back, set.Classes(use.Name), what, "")
				}
				continue
			}
			e := c.end(d.Name)
			if use.Back {
				e = c.answering(d.Name)
			}
			own := flow{file: cmp.Or(use.File, d.File), at: place, what: use.Field, parts: []part{{e, e}}}
			c.carries(own, false, set.Classes(use.Name), what, "")
		}
	}
	return c.found
}

type schemaChecker struct {
	checker
	set  schemas.Set
	told map[string]bool
}

// place is where a classification is, and file is the document's, if that has it.
func place(c openapi.Classified, file string) (string, schema.Place) {
	return cmp.Or(c.At.File, file), schema.Place{Line: c.At.Line, Field: c.At.Field}
}

// written is the same in words.
func written(c openapi.Classified, file string) string {
	file, at := place(c, file)
	return fmt.Sprintf("%s:%d", file, at.Line)
}

// stated checks the classifications in some schemas by themselves. Several APIs can use one schema, and it is told once.
func (c *schemaChecker) stated(classes openapi.Classes, document string) {
	for _, s := range classes {
		file, at := place(s.Classified, document)
		key := fmt.Sprintf("%s:%d:%s", file, at.Line, at.Field)
		if _, known := c.classes[s.Class]; !known {
			if !c.told[key] {
				c.told[key] = true
				wrong := c.unknown(file, at, s.Class)
				if strings.HasPrefix(file, schema.FetchedDir+"/") {
					wrong.Hint = fmt.Sprintf("the schema is another repository's, and its names have to be this project's too. Add %q to the %s of a policy here, or take a version of it without that", s.Class, policy.ClassificationsField)
				}
				c.add(wrong)
			}
			continue
		}
		if s.In == nil {
			continue
		}
		if _, known := c.classes[s.In.Class]; !known || c.canBecome(s.Class, s.In.Class) {
			continue
		}
		if key += " " + written(*s.In, document); c.told[key] {
			continue
		}
		c.told[key] = true
		hint := "give what it is in the stricter of the two, or correct this one"
		if c.mayUpgrade(s.Class, s.In.Class) {
			hint += fmt.Sprintf(", or add %s to the %s of %s", s.In.Class, policy.CanBecomeField, s.Class)
		}
		// A schema is of no kind, and is no resource.
		c.finding(policy.NotAllowed, []end{{}}, diag.Diagnostic{Code: diag.CodeNotAllowed, File: file, At: at.Line, Field: at.Field,
			Summary: fmt.Sprintf("%q is %s, and it is in what is %s (%s), which %s cannot become", at.Field, s.Class, s.In.Class, written(*s.In, document), s.Class), Hint: hint})
	}
}

// carries checks what a flow carries against the classifications in a schema: all of them have to be the same, or able to
// become it. back says that the data is an answer.
func (c *schemaChecker) carries(f flow, back bool, classes openapi.Classes, what, document string) {
	n := 0
	if back {
		n = 1
	}
	if len(f.parts) <= n {
		return
	}
	p := f.parts[n]
	class := cmp.Or(p.from.class, p.to.class)
	is := fmt.Sprintf("%s takes data from %s to %s", f.what, p.from, p.to)
	switch {
	case p.from.name == p.to.name:
		is = fmt.Sprintf("%q is of %s", f.what, p.from)
	case f.stated != nil:
		class = f.stated.Class
		is += ", and says that it is " + class
	}
	if _, known := c.classes[class]; !known {
		return // it has none, or that is reported
	}
	var told []string
	for _, s := range classes {
		if _, known := c.classes[s.Class]; !known || c.canBecome(s.Class, class) || slices.Contains(told, s.Class) {
			continue
		}
		told = append(told, s.Class)
		hint := fmt.Sprintf("use a schema without that data, or correct its classification if it is wrong. If what handles it here is prepared for %s data, change the %s of that", s.Class, schema.DataClassification)
		if f.stated != nil {
			hint += ". A reason does not excuse it: the statement says that the data was removed, and the schema says that it is there"
		}
		_, at := place(s.Classified, document)
		c.finding(policy.NotAllowed, []end{p.from, p.to}, diag.Diagnostic{Code: diag.CodeNotAllowed, File: f.file, At: f.at.Line, Field: f.at.Field,
			Summary: fmt.Sprintf("%s, and %s has %s data in it (%s, %s), which cannot become %s", is, what, s.Class, written(s.Classified, document), at.Field, class), Hint: hint})
	}
}

// events is the schemas of each event that something sends to a bus, by the bus and the event's name.
func (c *schemaChecker) events() map[string][]string {
	out := map[string][]string{}
	for _, d := range c.sorted() {
		for _, cn := range d.Connections {
			if event, _ := cn.Settings[events.NameField].(string); event != "" && c.defs[cn.Target].Kind == busKind {
				out[cn.Target+"/"+event] = append(out[cn.Target+"/"+event], texts(cn.Settings[schema.SchemasField])...)
			}
		}
	}
	return out
}

const busKind = "event-bus"

// heard is the events that a connection to a bus gets.
func heard(settings map[string]any) []string { return texts(settings[events.EventsField]) }

// texts is a list of texts, as a file has it, or once it has been checked.
func texts(v any) []string {
	switch v := v.(type) {
	case []string:
		return v
	case []any:
		var out []string
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}
