package classification

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// SchemaRules is how strict the project is about what names no schema (DD-89): what its policies of the kind policy/schemas
// come to. They need no classifications, and have the same levels.
type SchemaRules struct {
	levelSet
	kinds map[string]string // of each definition, by its name
}

// schemaPolicies are those policies.
var schemaPolicies = policies{kind: policy.Schemas, findings: policy.SchemaFindings, nothing: namesNoSchema}

// ResolveSchemaRules decides it, and returns what is wrong with the policies. Shared ones count too.
func ResolveSchemaRules(defs []parse.Definition) (SchemaRules, []diag.Diagnostic) {
	r := SchemaRules{levelSet{of: schemaPolicies}, map[string]string{}}
	for _, d := range defs {
		if d.Kind != "config" { // its name is the project's
			r.kinds[d.Name] = d.Kind
		}
	}
	ds := r.read(defs, sourcesIn(defs), true, func(l Level) (problem, hint string) {
		if l.Resource == "" {
			return "", ""
		}
		const remove = "remove it, or correct the name"
		if of, there := r.kinds[l.Resource]; there {
			if problem, _ := namesNoSchema(of); problem != "" {
				return fmt.Sprintf("%q is of the kind %q, which never names a schema", l.Resource, of), remove
			}
			return "", ""
		}
		problem = fmt.Sprintf("there is no resource %q", l.Resource)
		var names []string
		for name := range r.kinds {
			names = append(names, name)
		}
		slices.Sort(names)
		if near, ok := parse.Nearest(l.Resource, names); ok {
			problem += fmt.Sprintf("; did you mean %q?", near)
		}
		return problem, remove
	})
	return r, ds
}

// CheckSharedSchemaRules checks the policies of one source by themselves.
func CheckSharedSchemaRules(policies []parse.Definition) []diag.Diagnostic {
	_, ds := schemaPolicies.levelsIn(policies)
	return ds
}

// Missing is a place that could name a schema and names none.
type Missing struct {
	Definition parse.Definition
	File       string
	schema.Place
	// Summary says what it is, and Hint what to write.
	Summary, Hint string
}

// Missing is what to say of places without a schema, at the level of each, and of exceptions that are for none.
func (r SchemaRules) Missing(places []Missing) []diag.Diagnostic {
	var ds []diag.Diagnostic
	has := map[string]bool{}
	for _, p := range places {
		d := p.Definition
		has[d.Name] = true
		ds = append(ds, finding(r.levelOf(policy.NoSchema, d.Name, d.Kind).Level,
			diag.Diagnostic{Code: diag.CodeNoSchema, File: p.File, At: p.Line, Field: p.Field, Summary: p.Summary, Hint: p.Hint})...)
	}
	for _, l := range r.held {
		if l.Resource != "" && !has[l.Resource] {
			ds = append(ds, unusedLevel(l, fmt.Sprintf("%q names a schema wherever it can", l.Resource), "remove the exception"))
		}
	}
	return ds
}

// Lowered is a level that makes less of a finding than what would hold without it, which is From.
type Lowered struct {
	Level
	From string
}

// Lowered is every level that does: one for a resource or a kind that is lower than that of what is around it, and one of the
// project's own that takes the place of a shared one.
func (r SchemaRules) Lowered() []Lowered {
	var out []Lowered
	for _, l := range r.held {
		from := l.Finding.Default
		about := l.Kind
		if l.Resource != "" {
			about = r.kinds[l.Resource]
		}
		for _, wider := range r.held { // from the widest to the narrowest
			if wider.Finding.Name == l.Finding.Name && wider.width() < l.width() && (wider.Kind == "" || wider.Kind == about) {
				from = wider.Level
			}
		}
		for _, other := range r.replaced {
			if other.Own == l && severity(other.Shared.Level) > severity(from) {
				from = other.Shared.Level
			}
		}
		if severity(l.Level) < severity(from) {
			out = append(out, Lowered{l, from})
		}
	}
	return out
}

// namesNoSchema is why a definition of a kind never names a schema, and what to do. It is empty for one that can.
func namesNoSchema(name string) (problem, hint string) {
	names := canNameSchemas()
	if slices.Contains(names, name) {
		return "", ""
	}
	hint = "the kinds that can name one are " + strings.Join(names, ", ")
	if _, known := kind.Lookup(name); known {
		return fmt.Sprintf("a definition of the kind %q never names a schema", name), hint
	}
	problem = fmt.Sprintf("there is no kind %q", name)
	if near, ok := parse.Nearest(name, names); ok {
		problem += fmt.Sprintf("; did you mean %q?", near)
	}
	return problem, hint
}

// canNameSchemas is the kinds whose definitions can name a schema: on a connection, or somewhere else. It is sorted.
func canNameSchemas() []string {
	var out []string
	for _, k := range kind.All() {
		_, namer := k.(kind.SchemaNamer)
		if namer || slices.ContainsFunc(kind.All(), func(target kind.Kind) bool { return namesOnConnection(k, target) }) {
			out = append(out, k.Name())
		}
	}
	slices.Sort(out)
	return out
}

// namesOnConnection reports whether a connection from one kind to another can name schemas.
func namesOnConnection(from, target kind.Kind) bool {
	consumer, ok := from.(kind.Consumer)
	if !ok {
		return false
	}
	if c, some := from.(kind.Connector); some && !slices.Contains(c.TargetKinds(), target.Name()) {
		return false
	}
	_, o, ok := kind.OfferTo(from, target, nil)
	return ok && !slices.ContainsFunc(o.Requires, func(need offer.Capability) bool { return !offer.Has(consumer.Capabilities(), need) }) &&
		slices.ContainsFunc(o.Settings, func(f schema.Field) bool { return f.Name == schema.SchemasField })
}
