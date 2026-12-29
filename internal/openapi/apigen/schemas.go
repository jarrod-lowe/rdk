package apigen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"regexp/syntax"
	"slices"

	"github.com/jarrod-lowe/rdk/internal/openapi"
)

// SchemasName is the file with the schemas, which the code embeds.
const SchemasName = "schemas.json"

// schemas are the $defs of a JSON Schema document, which package httpapi compiles: the
// schemas that have a name in the API's document, and one for each request and reply.
type schemas map[string]any

// schemaDef is before the name of one that the API's document has.
const schemaDef = "schema."

type object = map[string]any

func ref(def string) object { return object{"$ref": "#/$defs/" + def} }

// newSchemas has the limits of Go's types. JSON has no largest number, so a value could
// pass its check and then not fit its type.
func newSchemas() schemas {
	return schemas{
		"int32":   object{"minimum": math.MinInt32, "maximum": math.MaxInt32},
		"int64":   object{"minimum": math.MinInt64, "maximum": math.MaxInt64},
		"float32": object{"minimum": -math.MaxFloat32, "maximum": math.MaxFloat32},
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

func (f *fieldsSchema) add(name string, s *openapi.Schema, required bool) {
	if f.properties == nil {
		f.properties = object{}
	}
	f.properties[name] = jsonSchema(s)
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

// jsonSchema is s in JSON Schema. The type of Go that package types.go makes of s has to
// take every value that this lets through.
func jsonSchema(s *openapi.Schema) object {
	var out object
	switch {
	case s.Ref != "" && s.Nullable:
		out = object{"anyOf": []any{ref(schemaDef + s.Ref), object{"type": "null"}}}
	case s.Ref != "":
		out = ref(schemaDef + s.Ref)
	default:
		out = plainSchema(s)
	}
	if s.Default != "" {
		out["default"] = json.RawMessage(s.Default)
	}
	return out
}

func plainSchema(s *openapi.Schema) object {
	out := object{}
	maps.Copy(out, s.Keywords)
	name := string(s.Type)
	switch s.Type {
	case openapi.TypeAny:
		return out
	case openapi.TypeInteger:
		limits := "int64"
		if s.Format == "int32" {
			limits = s.Format
		}
		maps.Copy(out, ref(limits))
	case openapi.TypeNumber:
		if s.Format == "float" {
			maps.Copy(out, ref("float32"))
		}
	case openapi.TypeString:
		switch s.Format {
		case "", "password": // which only says how to show it
		case "byte":
			out["contentEncoding"] = "base64"
		default:
			out["format"] = s.Format
		}
	case openapi.TypeArray:
		out["items"] = jsonSchema(s.Items)
	case openapi.TypeMap:
		name = "object"
		out["additionalProperties"] = jsonSchema(s.Items)
	case openapi.TypeObject:
		var f fieldsSchema
		for _, p := range s.Properties {
			f.add(p.Name, p.Schema, p.Required)
		}
		maps.Copy(out, f.schema())
	}
	out["type"] = name
	if s.Nullable {
		out["type"] = []string{name, "null"}
	}
	if len(s.Enum) > 0 {
		var values []any
		for _, v := range s.Enum {
			if s.Type == openapi.TypeString {
				values = append(values, v.Value)
			} else {
				values = append(values, json.RawMessage(v.Value))
			}
		}
		if s.Nullable {
			values = append(slices.Clip(values), nil)
		}
		out["enum"] = values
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
func (g *generator) maxBytes(s *openapi.Schema) int {
	size, seen := 0, map[string]bool{}
	var visit func(s *openapi.Schema)
	visit = func(s *openapi.Schema) {
		if s == nil || seen[s.Ref] {
			return
		}
		if s.Ref != "" {
			seen[s.Ref] = true
			visit(g.doc.Schemas[s.Ref])
			return
		}
		if text, ok := s.Keywords["pattern"].(string); ok {
			// Reading the document has compiled it, so there is no error here.
			if parsed, err := syntax.Parse(text, syntax.Perl); err == nil {
				if program, err := syntax.Compile(parsed.Simplify()); err == nil {
					size = max(size, len(program.Inst))
				}
			}
		}
		visit(s.Items)
		for _, p := range s.Properties {
			visit(p.Schema)
		}
	}
	visit(s)
	if size == 0 || patternSteps/size >= 6<<20 {
		return 0
	}
	return patternSteps / size
}
