package schemas

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"

	"github.com/jarrod-lowe/rdk/internal/openapi"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// FillIn is a value of a definition, as YAML gives it, with each fixed value that the schema requires and that is not there.
// It adds them at every level that is there, and no object that is not. The value does not change: it is a copy.
func (s Set) FillIn(name string, value any) any {
	p, of, ok := s.find(name)
	if !ok {
		return value
	}
	return p.fillIn(of, value)
}

func (s part) fillIn(of *openapi.Schema, value any) any {
	b, _ := s.base(of)
	switch v := value.(type) {
	case []any:
		if b.Type != openapi.TypeArray {
			return value
		}
		out := make([]any, len(v))
		for i := range v {
			out[i] = s.fillIn(b.Items, v[i])
		}
		return out
	case map[string]any:
		out := maps.Clone(v)
		if b.Type == openapi.TypeMap {
			for name := range v {
				out[name] = s.fillIn(b.Items, v[name])
			}
		}
		if b.Type != openapi.TypeObject {
			return out
		}
		if out == nil {
			out = map[string]any{}
		}
		for _, p := range b.Properties {
			field, null := s.base(p.Schema)
			if given, there := v[p.Name]; there {
				out[p.Name] = s.fillIn(p.Schema, given)
			} else if p.Required && field.Const && !null {
				out[p.Name] = fixedValue(field)
			}
		}
		return out
	}
	return value
}

// fixedValue is a const as YAML would give it.
func fixedValue(s *openapi.Schema) any {
	text := s.Enum[0].Value
	switch s.Type {
	case openapi.TypeInteger:
		if n, err := strconv.ParseInt(text, 10, 64); err == nil {
			return n
		}
	case openapi.TypeNumber:
		if f, err := strconv.ParseFloat(text, 64); err == nil {
			return f
		}
	case openapi.TypeBoolean:
		return text == "true"
	}
	return text
}

// Mismatch is one way in which a value does not fit a schema.
type Mismatch struct {
	// At is the place in the value, such as .total.now or .items[1], or "" for the whole.
	At            string
	Summary, Hint string
}

// Check compares a value that a definition has with a schema. unknown says of a text that what it stands for is not known, such
// as ${new.total}: then only that the field is there counts, and that the schema has it.
func (s Set) Check(name string, value any, unknown func(string) bool) []Mismatch {
	p, schema, ok := s.find(name)
	if !ok {
		return nil
	}
	_, own := split(name)
	var out []Mismatch
	var stands []string // the places of those texts, as the library has them
	var walk func(of *openapi.Schema, v any, at, pointer string) any
	walk = func(of *openapi.Schema, v any, at, pointer string) any {
		var b *openapi.Schema
		if of != nil {
			b, _ = p.base(of)
		}
		is := func(t openapi.Type) bool { return b != nil && b.Type == t }
		switch v := v.(type) {
		case string:
			if !unknown(v) {
				return v
			}
			if b != nil && b.Const {
				out = append(out, Mismatch{at, fmt.Sprintf("it is %s, and the schema has the fixed value %s there", v, b.Enum[0].Value), "leave it out if the schema requires it, as rdk fills it in; or write the fixed value itself"})
			}
			stands = append(stands, pointer)
			return fmt.Sprintf("%d %s", len(stands), v) // no two are the same, for uniqueItems
		case []any:
			var items *openapi.Schema
			if is(openapi.TypeArray) {
				items = b.Items
			}
			to := make([]any, len(v))
			for i := range v {
				to[i] = walk(items, v[i], fmt.Sprintf("%s[%d]", at, i), fmt.Sprintf("%s/%d", pointer, i))
			}
			return to
		case map[string]any:
			to := make(map[string]any, len(v))
			for _, field := range slices.Sorted(maps.Keys(v)) {
				var inner *openapi.Schema
				switch {
				case is(openapi.TypeMap):
					inner = b.Items
				case is(openapi.TypeObject):
					var names []string
					for _, p := range b.Properties {
						names = append(names, p.Name)
						if p.Name == field {
							inner = p.Schema
						}
					}
					if inner == nil {
						hint := "remove it, or add it to the schema"
						if near, ok := parse.Nearest(field, names); ok {
							hint = fmt.Sprintf("did you mean %q?", near)
						}
						out = append(out, Mismatch{at + "." + field, "the schema has no such field", hint})
					}
				}
				to[field] = walk(inner, v[field], at+"."+field, pointer+pointerOf([]string{field}))
			}
			return to
		}
		return v
	}
	given := walk(schema, value, "", "")
	raw, err := json.Marshal(given)
	if err != nil {
		return nil // the kind says what cannot be sent
	}
	instance, err := jsonschema.UnmarshalJSON(strings.NewReader(string(raw)))
	if err != nil {
		return nil // unreachable: it was written just now
	}
	var found *jsonschema.ValidationError
	if !errors.As(p.checks[own].Validate(instance), &found) {
		return out
	}
	var add func(e *jsonschema.ValidationError)
	add = func(e *jsonschema.ValidationError) {
		if slices.Contains(stands, pointerOf(e.InstanceLocation)) {
			return
		}
		at := placeOf(given, e.InstanceLocation)
		switch k := e.ErrorKind.(type) {
		case *kind.AnyOf: // a schema or null: the first says more
			if len(e.Causes) > 0 {
				add(e.Causes[0])
			}
		case *kind.AdditionalProperties: // said above
		case *kind.Required:
			for _, field := range k.Missing {
				out = append(out, Mismatch{at + "." + field, "it is not there, and the schema requires it", "add it"})
			}
		default:
			if len(e.Causes) == 0 {
				out = append(out, Mismatch{at, e.ErrorKind.LocalizedString(english), "correct it, or the schema"})
			}
			for _, c := range e.Causes {
				add(c)
			}
		}
	}
	add(found)
	slices.SortStableFunc(out, func(a, b Mismatch) int {
		return strings.Compare(a.At+" "+a.Summary, b.At+" "+b.Summary)
	})
	return slices.Compact(out)
}

var english = message.NewPrinter(language.English)

// inPointer writes a name as JSON Pointer does, so that the field a/b is not the field b of a.
var inPointer = strings.NewReplacer("~", "~0", "/", "~1")

func pointerOf(tokens []string) string {
	var b strings.Builder
	for _, t := range tokens {
		b.WriteString("/" + inPointer.Replace(t))
	}
	return b.String()
}

// placeOf is a place as a person reads it.
func placeOf(v any, tokens []string) string {
	var b strings.Builder
	for _, t := range tokens {
		if list, ok := v.([]any); ok {
			b.WriteString("[" + t + "]")
			v = nil
			if i, err := strconv.Atoi(t); err == nil && i < len(list) {
				v = list[i]
			}
			continue
		}
		b.WriteString("." + t)
		fields, _ := v.(map[string]any)
		v = fields[t]
	}
	return b.String()
}
