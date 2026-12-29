package apigen

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/oapi-codegen/oapi-codegen/v2/pkg/codegen"

	"github.com/jarrod-lowe/rdk/internal/openapi"
)

// generator collects the code for the calls of one function. The library oapi-codegen makes
// the types, from a document that is written here for it: one with only schemas, where each
// type that needs a name is one, so that all names are chosen here. The library's own
// extensions to OpenAPI say the rest.
type generator struct {
	doc      *openapi.Document
	problems openapi.Problems

	names  map[string]openapi.Place // every type, and what it comes from
	types  object                   // the schemas for the library, by their names in Go
	refs   map[string]bool          // the document's schemas in use
	holds  map[string][]string      // the structs that a struct has inside it, not behind a pointer
	defs   schemas
	code   map[string]string // the request and replies of a call, by its name in Go
	routes map[string]string
}

func newGenerator(doc *openapi.Document) *generator {
	return &generator{
		doc: doc, names: map[string]openapi.Place{"Calls": {}, "New": {}}, types: object{}, refs: map[string]bool{}, holds: map[string][]string{},
		defs: newSchemas(), code: map[string]string{}, routes: map[string]string{},
	}
}

func (g *generator) problem(at openapi.Place, summary, hint string) {
	g.problems = append(g.problems, openapi.Problem{Rule: openapi.RuleName, File: g.doc.File, Line: at.Line, Field: at.Field, Summary: summary, Hint: hint})
}

// reserve takes a name for a type. Two types of one name are an error, and not a name with
// a number after it: that would change when something else in the document does.
func (g *generator) reserve(name string, at openapi.Place) {
	other, taken := g.names[name]
	if !taken {
		g.names[name] = at
		return
	}
	where := "one that rdk makes"
	if other.Line > 0 {
		where = fmt.Sprintf("%s, on line %d", other.Field, other.Line)
	}
	g.problem(at, fmt.Sprintf("this becomes the type %s in Go, and so does %s", name, where), "rename one of them")
}

// describe adds a comment, if there is one.
func describe(s object, description any) {
	if text, ok := description.(string); ok && text != "" {
		s["description"] = plain(text)
	}
}

// define gives a type its name, and refers to it.
func (g *generator) define(name string, at openapi.Place, s object) object {
	g.reserve(name, at)
	g.types[name] = s
	return object{"$ref": "#/components/schemas/" + name}
}

// goType is what the library gets for s when it is there and not null. Name is what a new
// type for it is called.
func (g *generator) goType(s object, name string, at openapi.Place) object {
	if ref, ok := s["$ref"].(string); ok {
		return g.named(strings.TrimPrefix(ref, openapi.DefPrefix))
	}
	if either, ok := s["anyOf"].([]any); ok {
		return g.goType(either[0].(object), name, at)
	}
	out := g.shape(s, name, at)
	if out["enum"] != nil || out["properties"] != nil {
		describe(out, s["description"])
		return g.define(name, at, out)
	}
	return out
}

// named is goType for a schema that has a name in the document.
func (g *generator) named(ref string) object {
	name, s := openapi.GoName(ref), g.doc.Schemas[ref]
	if !g.refs[ref] {
		g.refs[ref] = true // before what is in it, as it can contain itself
		g.defs[schemaDef+ref] = checked(s.JSON)
		if name == "" {
			g.problem(s.At, fmt.Sprintf("no name in Go can be made of the schema %q", ref), "use the letters a to z, and digits")
			name = "Schema"
		}
		g.reserve(name, s.At)
		var out object
		if s.JSON["$ref"] != nil || s.JSON["anyOf"] != nil {
			out = g.goType(s.JSON, name, s.At)
			g.holds[name] = append(g.holds[name], strings.TrimPrefix(out["$ref"].(string), "#/components/schemas/"))
		} else {
			out = g.shape(s.JSON, name, s.At)
		}
		out = maps.Clone(out)
		describe(out, s.JSON["description"])
		g.types[name] = out
	}
	return object{"$ref": "#/components/schemas/" + name}
}

// anything is any JSON, as it came: a type of Go would round its large numbers.
var anything = object{"x-go-type": "json.RawMessage", "x-go-type-skip-optional-pointer": true}

// shape is goType for a schema that is no reference, without a name for it.
func (g *generator) shape(s object, name string, at openapi.Place) object {
	kind := openapi.TypeOf(s)
	out := object{"type": kind}
	switch kind {
	case "":
		return maps.Clone(anything)
	case "array":
		out["items"] = g.item(s["items"].(object), name+"Item", at)
	case "object":
		if more, ok := s["additionalProperties"].(object); ok {
			out["additionalProperties"] = g.item(more, name+"Value", at)
			return out
		}
		properties, _ := s["properties"].(object)
		if len(properties) == 0 {
			return object{"x-go-type": "struct{}"}
		}
		f := g.fields(name, name)
		required, _ := s["required"].([]any)
		for _, p := range sortedKeys(properties) {
			f.add(at, p, openapi.GoName(p), properties[p].(object), slices.Contains(required, any(p)))
		}
		return f.schema()
	default:
		if f := s["format"]; f == "date-time" || f == "byte" || f == "int32" || f == "float" {
			out["format"] = f // the other ones are plain texts and numbers in Go
		}
		if values, ok := s["enum"].([]any); ok && kind != "boolean" {
			values = slices.DeleteFunc(slices.Clone(values), func(v any) bool { return v == nil })
			out["enum"] = values
			if kind == "integer" {
				var names []string
				for _, v := range values { // the library's own are such as N1e06
					f, _ := v.(json.Number).Float64()
					names = append(names, strings.Replace("N"+strconv.FormatInt(int64(f), 10), "N-", "Minus", 1))
				}
				out["x-enum-varnames"] = names
			}
		}
	}
	return out
}

// item is goType for what is in a list or a map, which can be null.
func (g *generator) item(s object, name string, at openapi.Place) object {
	out := g.goType(s, name, at)
	if _, null := openapi.Base(g.doc.Schemas, s); null {
		return openapi.Nullable(out)
	}
	return out
}

// structFields are the fields of a struct.
type structFields struct {
	g          *generator
	name       string // of the struct
	inner      string // what the types inside it are named after
	names      map[string]bool
	properties object
	required   []string
}

// fields begins a struct. A request names its inner types after its call. The names in its
// JSON are those in Go, as in the schema that package httpapi has for it.
func (g *generator) fields(name, inner string) *structFields {
	return &structFields{g: g, name: name, inner: inner, names: map[string]bool{}, properties: object{}}
}

// add adds a field. In Go, one that is always there and never null is of its type; one that
// can be missing or null, but not both, is a pointer; and one that can be both is a
// nullable.Nullable. Lists, maps and bytes have a nil of their own in place of a pointer. A
// default fills in for one that is missing.
func (f *structFields) add(at openapi.Place, name, goName string, s object, required bool) {
	base, null := openapi.Base(f.g.doc.Schemas, s)
	there := required || defaultOf(f.g.doc, s) != nil
	out := maps.Clone(f.g.goType(s, f.inner+goName, at))
	if ref, ok := out["$ref"].(string); ok && there && !null && openapi.TypeOf(base) == "object" {
		f.g.holds[f.name] = append(f.g.holds[f.name], strings.TrimPrefix(ref, "#/components/schemas/"))
	}
	if !there && null {
		out = openapi.Nullable(out)
	}
	describe(out, s["description"])
	out["x-omitempty"] = false // which would also leave out an empty list
	out["x-omitzero"] = !there
	f.put(at, name, goName, out, there && !null)
}

// put adds a field that is in the library's form.
func (f *structFields) put(at openapi.Place, name, goName string, s object, required bool) {
	if goName == "" {
		f.g.problem(at, fmt.Sprintf("no name in Go can be made of %q", name), "use the letters a to z, and digits")
	}
	if f.names[goName] {
		f.g.problem(at, fmt.Sprintf("the name %q becomes %s in Go, and something beside it does too", name, goName), "change one by more than its punctuation")
	}
	f.names[goName] = true
	s["x-go-name"] = goName
	key := name
	if f.inner != f.name {
		key = goName
	}
	f.properties[key] = s
	if required {
		f.required = append(f.required, key)
	}
}

// own adds a field of a type in Go that is not in the JSON.
func (f *structFields) own(at openapi.Place, name, goType, description string) {
	f.put(at, name, name, object{"x-go-type": goType, "x-go-json-ignore": true, "x-go-type-skip-optional-pointer": true, "description": plain(description)}, true)
}

func (f *structFields) schema() object {
	return object{"type": "object", "properties": f.properties, "required": f.required}
}

func defaultOf(doc *openapi.Document, s object) any {
	for range len(doc.Schemas) + 1 {
		if s["default"] != nil {
			return s["default"]
		}
		if either, ok := s["anyOf"].([]any); ok {
			s = either[0].(object)
		}
		ref, ok := s["$ref"].(string)
		if !ok {
			break
		}
		s = doc.Schemas[strings.TrimPrefix(ref, openapi.DefPrefix)].JSON
	}
	return nil
}

// codegenMutex is there as the library keeps what it is doing in variables of its package.
var codegenMutex sync.Mutex

// typesFile is the code of the types, without its imports.
func (g *generator) typesFile() (string, error) {
	raw, err := json.Marshal(object{
		"openapi": "3.1.0", "info": object{"title": "", "version": ""}, "paths": object{},
		"components": object{"schemas": g.types},
	})
	if err != nil {
		return "", fmt.Errorf("apigen: write the types: %w", err)
	}
	doc, err := openapi3.NewLoader().LoadFromData(raw) // which reads no other files
	if err != nil {
		return "", fmt.Errorf("apigen: read the types: %w", err)
	}
	to := func(name string) codegen.FormatMapping {
		return codegen.FormatMapping{Default: codegen.SimpleTypeSpec{Type: name}}
	}
	codegenMutex.Lock()
	defer codegenMutex.Unlock()
	out, err := codegen.Generate(doc, codegen.Configuration{
		PackageName:   PackageName,
		Generate:      codegen.GenerateOptions{Models: true},
		Compatibility: codegen.CompatibilityOptions{SchemaMergingBehavior: codegen.SchemaMergingV3, AlwaysPrefixEnumValues: true},
		OutputOptions: codegen.OutputOptions{
			SkipFmt:   true, // goFile does that, and does not look around for imports
			SkipPrune: true, SkipEnumValidate: true, NullableType: true, PreferSkipOptionalPointerOnContainerTypes: true,
			TypeMapping: &codegen.TypeMapping{Integer: to("int64"), Number: to("float64")},
		},
	})
	if err != nil {
		return "", fmt.Errorf("apigen: make the types: %w", err)
	}
	// Before the end of the imports is only what goFile writes itself.
	_, body, ok := strings.Cut(out, "\n)\n")
	if !ok {
		return "", fmt.Errorf("apigen: the types have no imports")
	}
	return body, nil
}

// checkNames finds constants that have the name of something else. The library makes those
// of an enum's values, and makes them different only from each other.
func (g *generator) checkNames(files ...string) error {
	seen := map[string]bool{"Calls": true, "New": true}
	for _, src := range files {
		file, err := parser.ParseFile(token.NewFileSet(), "", "package "+PackageName+"\n"+src, parser.SkipObjectResolution)
		if err != nil {
			return fmt.Errorf("apigen: read the types: %w", err)
		}
		for _, d := range file.Decls {
			decl, ok := d.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range decl.Specs {
				switch spec := spec.(type) {
				case *ast.TypeSpec:
					if _, planned := g.names[spec.Name.Name]; !planned {
						return fmt.Errorf("apigen: the library made the type %s, which is not in the plan", spec.Name.Name)
					}
					seen[spec.Name.Name] = true
				case *ast.ValueSpec:
					name, of := spec.Names[0].Name, spec.Type.(*ast.Ident).Name
					if _, taken := g.names[name]; taken || seen[name] {
						g.problem(g.names[of], fmt.Sprintf("a value of this becomes the constant %s in Go, and something else has that name", name), "rename one of them")
					}
					seen[name] = true
				}
			}
		}
	}
	for name := range g.names {
		if !seen[name] {
			return fmt.Errorf("apigen: the library did not make the type %s", name)
		}
	}
	return nil
}

// checkRecursion finds structs that would contain themselves. Go cannot have one, and no
// JSON could fit it.
func (g *generator) checkRecursion() {
	state := map[string]int{} // 1: being looked at, 2: done
	var visit func(name string)
	visit = func(name string) {
		if state[name] == 1 {
			g.problem(g.names[name], fmt.Sprintf("a value of %s always has another one inside it, without end", name), "make the field that leads back to it optional, or a list")
		}
		if state[name] != 0 {
			return
		}
		state[name] = 1
		for _, inner := range g.holds[name] {
			visit(inner)
		}
		state[name] = 2
	}
	for _, name := range sortedKeys(g.holds) {
		visit(name)
	}
}
