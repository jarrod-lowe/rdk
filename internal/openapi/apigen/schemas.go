package apigen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"regexp/syntax"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/openapi"
	"github.com/jarrod-lowe/rdk/internal/openapi/apigen/httpapi"
)

// SchemasName is the file with the schemas, which the code embeds.
const SchemasName = "schemas.json"

// schemas are the $defs of a JSON Schema document, which package httpapi compiles: the
// schemas that have a name in the API's document, and one for each request and reply.
type schemas map[string]any

// schemaDef is before the name of one that the API's document has.
const schemaDef = "schema."

type object = openapi.Object

func ref(def string) object { return object{"$ref": "#/$defs/" + def} }

// newSchemas has the limits of Go's types. JSON has no largest number, so a value could
// pass its check and then not fit its type.
func newSchemas() schemas {
	return schemas{
		"int32": object{"minimum": math.MinInt32, "maximum": math.MaxInt32},
		"int64": object{"minimum": math.MinInt64, "maximum": math.MaxInt64},
		"float": object{"minimum": -math.MaxFloat32, "maximum": math.MaxFloat32},
	}
}

// file is the document in JSON, with every name in order.
func (d schemas) file() ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	if err := e.Encode(object{"$schema": "https://json-schema.org/draft/2020-12/schema", "$defs": d}); err != nil {
		return nil, fmt.Errorf("apigen: write the schemas: %w", err)
	}
	return b.Bytes(), nil
}

// fieldsSchema is the schema of a request or a reply: an object with the fields of its struct.
type fieldsSchema struct {
	properties object
	required   []string
}

func (f *fieldsSchema) add(name string, s object, required bool) {
	if f.properties == nil {
		f.properties = object{}
	}
	f.properties[name] = checked(s)
	if required {
		f.required = append(f.required, name)
	}
}

func (f *fieldsSchema) schema() object {
	out := object{"type": "object"}
	if len(f.properties) > 0 {
		out["properties"] = f.properties
	}
	if len(f.required) > 0 {
		out["required"] = f.required
	}
	return out
}

// checked is s as the check has it. The types that oapi-codegen makes of s have to take
// every value that this lets through.
func checked(s object) object {
	out := maps.Clone(s)
	delete(out, "description")
	for _, key := range []string{"items", "additionalProperties"} {
		if inner, ok := s[key].(object); ok {
			out[key] = checked(inner)
		}
	}
	if properties, ok := s["properties"].(object); ok {
		inner := object{}
		for name, p := range properties {
			inner[name] = checked(p.(object))
		}
		out["properties"] = inner
	}
	kind, format := openapi.TypeOf(s), s["format"]
	switch {
	case format == "int32" || format == "float":
		delete(out, "format")
		maps.Copy(out, ref(format.(string)))
	case kind == "integer":
		delete(out, "format")
		maps.Copy(out, ref("int64"))
	case format == "byte":
		delete(out, "format")
		out["contentEncoding"] = "base64"
	case format == "password" || format == "double": // which say nothing of the value
		delete(out, "format")
	}
	return out
}

// patternSteps is how many steps the check of a body's patterns takes at most. A second is
// some 130 million of them.
const patternSteps = 100_000_000

// maxBytes is how large a body can be for its patterns to be checked in time, or 0 if they
// set no limit of their own. The time that Go takes for a pattern is the size of the text
// times the size of the pattern, which is large for one such as [a-z]{1000}. A maxLength
// does not help: the library looks at the pattern all the same.
func (g *generator) maxBytes(s object) int {
	size, seen := 0, map[any]bool{}
	var visit func(s object)
	visit = func(s object) {
		if text, ok := s["pattern"].(string); ok {
			// Reading the document has compiled it, so there is no error here.
			if parsed, err := syntax.Parse(text, syntax.Perl); err == nil {
				if program, err := syntax.Compile(parsed.Simplify()); err == nil {
					size = max(size, len(program.Inst))
				}
			}
		}
		if ref, ok := s["$ref"].(string); ok && !seen[ref] {
			seen[ref] = true
			visit(g.doc.Schemas[strings.TrimPrefix(ref, openapi.DefPrefix)].JSON)
		}
		if either, ok := s["anyOf"].([]any); ok {
			visit(either[0].(object))
		}
		for _, key := range []string{"items", "additionalProperties"} {
			if inner, ok := s[key].(object); ok {
				visit(inner)
			}
		}
		properties, _ := s["properties"].(object)
		for _, p := range properties {
			visit(p.(object))
		}
	}
	visit(s)
	if size == 0 || patternSteps/size >= 6<<20 {
		return 0
	}
	return patternSteps / size
}

// checkDefaults checks that each default fits its own schema, as nothing does later. It
// compiles all the schemas for that, so ones that do not compile never get to a project.
func (g *generator) checkDefaults() error {
	all := maps.Clone(g.defs)
	for name, s := range g.doc.Schemas {
		all[schemaDef+name] = checked(s.JSON)
	}
	name := func(i int) string { return fmt.Sprintf("default.%d", i) }
	for i, d := range g.doc.Defaults {
		all[name(i)] = checked(d.JSON)
	}
	raw, err := all.file()
	if err != nil {
		return err
	}
	compiled, err := httpapi.Compile(raw)
	if err != nil {
		return fmt.Errorf("apigen: %w", err)
	}
	for i, d := range g.doc.Defaults {
		if compiled[name(i)].Validate(d.Value) != nil {
			g.problem(d.At, "the default does not fit its own schema", "correct the default, or the schema")
		}
		switch v := d.Value.(type) {
		case []any:
			if len(v) == 0 {
				continue
			}
		case object:
			if base, _ := openapi.Base(g.doc.Schemas, d.JSON); base["additionalProperties"] != nil && len(v) == 0 {
				continue
			}
		default:
			if base, _ := openapi.Base(g.doc.Schemas, d.JSON); openapi.TypeOf(base) != "" || v == nil {
				continue
			}
		}
		g.problem(d.At, "rdk fills in a default only if it is a text, a number, a boolean, or an empty list or map", "remove the default, and set it in the function")
	}
	return nil
}
