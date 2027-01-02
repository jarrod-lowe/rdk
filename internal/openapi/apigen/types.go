package apigen

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/jarrod-lowe/rdk/internal/openapi"
	"github.com/jarrod-lowe/rdk/internal/openapi/apigen/httpapi"
)

// generator collects the code for the calls of one function.
type generator struct {
	doc      *openapi.Document
	options  Options
	problems openapi.Problems

	names  map[string]openapi.Place // every type, and what it comes from
	decls  map[string]string        // the types of schemas, by their names in Go
	enums  map[string]*openapi.Schema
	holds  map[string][]string // the structs that a struct has inside it, not behind a pointer
	types  map[string]bool     // the schemas in use, by their names in the document
	defs   schemas
	filled []*openapi.Schema // the ones with a default
	code   map[string]string // the request and replies of a call, by its name in Go
	routes map[string]string
	// shared is for the package with the types of schemas that have files of their own: see Schemas. optional says that it
	// needs the type Optional.
	shared, optional bool
	// importsShared says that the code for an API uses a type of that package.
	importsShared bool
	// within is the data classification around what is being made, or "" (DD-89).
	within string
	// sharedParts are the parts of those files that are schemas of their own in a document of OpenAPI 3.0, and that a type of
	// that package has in it. They get a type here only if one of the API's own types uses them.
	sharedParts map[string]bool
}

func newGenerator(doc *openapi.Document) *generator {
	g := &generator{
		doc: doc, names: map[string]openapi.Place{}, decls: map[string]string{}, enums: map[string]*openapi.Schema{}, holds: map[string][]string{},
		types: map[string]bool{}, sharedParts: map[string]bool{}, defs: newSchemas(), code: map[string]string{}, routes: map[string]string{},
	}
	for _, name := range []string{"Calls", "New"} {
		g.names[name] = openapi.Place{}
	}
	return g
}

func (g *generator) problem(at openapi.Place, summary, hint string) {
	g.problems = append(g.problems, openapi.Problem{Rule: openapi.RuleName, File: cmp.Or(at.File, g.doc.File), Line: at.Line, Field: at.Field, Summary: summary, Hint: hint})
}

// reserve takes a name for a type. Two types of one name are an error, and not a name with
// a number after it: that would change when something else in the document does.
func (g *generator) reserve(name string, at openapi.Place) bool {
	other, taken := g.names[name]
	if !taken {
		g.names[name] = at
		return true
	}
	where := "one that rdk makes"
	if other.Line > 0 {
		where = strings.TrimPrefix(fmt.Sprintf("%s, on line %d", other.Field, other.Line), ", ")
		if other.File != "" {
			where += " of " + other.File
		}
	}
	g.problem(at, fmt.Sprintf("this becomes the type %s in Go, and so does %s", name, where), "rename one of them")
	return false
}

func (g *generator) fieldName(at openapi.Place, name string) string {
	out := openapi.GoName(name)
	if out == "" {
		g.problem(at, fmt.Sprintf("no name in Go can be made of %q", name), "use the letters a to z, and digits")
	}
	return out
}

// base is what s stands for.
func (g *generator) base(s *openapi.Schema) *openapi.Schema {
	for s.Ref != "" {
		s = g.doc.Schemas[s.Ref]
	}
	return s
}

func (g *generator) nullable(s *openapi.Schema) bool {
	for !s.Nullable && s.Ref != "" {
		s = g.doc.Schemas[s.Ref]
	}
	return s.Nullable
}

func (g *generator) defaultOf(s *openapi.Schema) string {
	for s.Default == "" && s.Ref != "" {
		s = g.doc.Schemas[s.Ref]
	}
	return s.Default
}

// hasNil reports whether the Go type of s has a nil of its own, and so needs no pointer.
func (g *generator) hasNil(s *openapi.Schema) bool {
	b := g.base(s)
	return b.Type == openapi.TypeAny || b.Type == openapi.TypeArray || b.Type == openapi.TypeMap || b.Format == "byte"
}

// fieldType is the Go type of a field that can be missing, null or both. A default fills
// in for one that is missing.
func (g *generator) fieldType(s *openapi.Schema, required bool, name string) string {
	return g.presence(s, required || g.fillsIn(s), name)
}

// fillsIn reports whether a field of s that is missing gets a default. Package httpapi does that, and nothing does it
// for a message, whose field is then just not there.
func (g *generator) fillsIn(s *openapi.Schema) bool { return !g.shared && g.defaultOf(s) != "" }

// bodyType is fieldType where a default does not count.
func (g *generator) bodyType(s *openapi.Schema, required bool, name string) string {
	return g.presence(s, required, name)
}

func (g *generator) presence(s *openapi.Schema, there bool, name string) string {
	t := g.goType(s, name)
	null := g.nullable(s) && g.base(s).Type != openapi.TypeAny
	switch {
	case !there && null:
		if g.shared {
			g.optional = true
			return optionalType + "[" + t + "]"
		}
		return "httpapi.Optional[" + t + "]"
	case (!there || null) && !g.hasNil(s):
		return "*" + t
	}
	return t
}

// goType is the Go type of s when it is there and not null. Name is what a new type for it
// is called.
func (g *generator) goType(s *openapi.Schema, name string) string {
	defer func(before string) { g.within = before }(g.within)
	g.within = cmp.Or(statedBy(s), g.within)
	g.checkDefault(s)
	if s.Ref != "" {
		return g.named(s.Ref)
	}
	switch {
	case s.Type == openapi.TypeObject:
		g.structType(s, name)
		return name
	case len(s.Enum) > 0 && s.Type != openapi.TypeBoolean:
		g.enumType(s, name)
		return name
	}
	return g.plainType(s, name)
}

// plainType is the Go type of a schema that needs no name of its own.
func (g *generator) plainType(s *openapi.Schema, name string) string {
	switch s.Type {
	case openapi.TypeString:
		switch s.Format {
		case "date-time":
			return "time.Time"
		case "byte":
			return "[]byte"
		}
		return "string"
	case openapi.TypeInteger:
		if s.Format == "int32" {
			return "int32"
		}
		return "int64"
	case openapi.TypeNumber:
		// Also for the format float. The check is of the number as a float64, and rounding it
		// to a float32 could take it over a limit: 1e-100 would be 0.
		return "float64"
	case openapi.TypeBoolean:
		return "bool"
	case openapi.TypeArray:
		return "[]" + g.bodyType(s.Items, true, name+"Item")
	case openapi.TypeMap:
		return "map[string]" + g.bodyType(s.Items, true, name+"Value")
	}
	return "json.RawMessage"
}

// named is the Go type of a schema that has a name in the document.
func (g *generator) named(ref string) string {
	name := openapi.GoName(ref)
	file, hasFile := g.doc.Shared[ref]
	if hasFile {
		name = SharedPackage + "." + openapi.GoName(file)
		g.importsShared = true
	}
	if g.types[ref] {
		return name
	}
	s := g.doc.Schemas[ref]
	defer func(before string) { g.within = before }(g.within)
	g.within = statedBy(s)
	g.types[ref] = true // before what is in it, as it can contain itself
	g.defs[schemaDef+ref] = jsonSchema(s)
	if hasFile {
		g.sharedType(s)
		return name
	}
	if name == "" {
		g.problem(s.At, fmt.Sprintf("no name in Go can be made of the schema %q", ref), "use the letters a to z, and digits")
		name = "Schema"
	}
	g.checkDefault(s)
	switch {
	case s.Ref != "":
		if g.reserve(name, s.At) {
			to := g.named(s.Ref)
			g.holds[name] = append(g.holds[name], to)
			g.decls[name] = g.about(name, s) + fmt.Sprintf("type %s = %s\n", name, to)
		}
	case s.Type == openapi.TypeObject:
		g.structType(s, name)
	case len(s.Enum) > 0 && s.Type != openapi.TypeBoolean:
		g.enumType(s, name)
	default:
		if g.reserve(name, s.At) {
			equals := ""
			// A new type would lose the methods that read and write these in JSON.
			if s.Format == "date-time" || s.Type == openapi.TypeAny {
				equals = "= "
			}
			g.decls[name] = g.about(name, s) + fmt.Sprintf("type %s %s%s\n", name, equals, g.plainType(s, name))
		}
	}
	return name
}

// sharedType looks at a schema whose type is in the package of Schemas, for what an API needs besides that type: the schemas
// that it uses itself, and that each default can be filled in.
//
// The type serves an API as it is. It has a pointer for a field with a default, where the API's own types have none, as
// nothing fills one in for a message. Here package httpapi does, in the JSON, so the pointer of a request is never nil.
func (g *generator) sharedType(s *openapi.Schema) {
	g.checkDefault(s)
	if s.Ref != "" {
		if _, hasFile := g.doc.Shared[s.Ref]; hasFile {
			g.named(s.Ref)
		} else if !g.sharedParts[s.Ref] {
			part := g.doc.Schemas[s.Ref]
			g.sharedParts[s.Ref] = true
			g.defs[schemaDef+s.Ref] = jsonSchema(part)
			g.sharedType(part)
		}
		return
	}
	if s.Items != nil {
		g.sharedType(s.Items)
	}
	for _, p := range s.Properties {
		g.sharedType(p.Schema)
		g.checkCount(s, p)
	}
}

// checkCount refuses a default that could be one field too many, as it is filled in after the check.
func (g *generator) checkCount(s *openapi.Schema, p openapi.Property) bool {
	if p.Required || g.defaultOf(p.Schema) == "" || s.Keywords["maxProperties"] == nil {
		return true
	}
	g.problem(p.Schema.At, "a field with a default cannot be in an object with maxProperties", "remove the default, or maxProperties")
	return false
}

// about is the comment of a type.
func (g *generator) about(name string, s *openapi.Schema) string {
	return g.describe(name, s) + classifiedNote(g.base(s), s)
}

func (g *generator) describe(name string, s *openapi.Schema) string {
	if g.shared {
		return sharedAbout(name, s)
	}
	out := fmt.Sprintf("// %s is %s in the API's document.\n", name, s.At.Field)
	for _, text := range []string{s.Title, s.Description} {
		if text != "" {
			out += "//\n" + comment(text)
		}
	}
	return out
}

// jsonName is what encoding/json takes as the name in a tag.
var jsonName = regexp.MustCompile(`^[A-Za-z0-9!#$%&()*+./:;<=>?@^_{|}~ \[\]-]+$`)

func (g *generator) structType(s *openapi.Schema, name string) {
	if !g.reserve(name, s.At) {
		return
	}
	fields := g.members()
	if g.within != "" { // Go has tags only for fields
		fields.lines.WriteString("_ struct{} `" + classifiedTag(g.within) + "`\n")
	}
	whole := g.within
	defer func() { g.within = whole }()
	for _, p := range s.Properties {
		at := p.Schema.At
		field := g.fieldName(at, p.Name)
		if !jsonName.MatchString(p.Name) {
			g.problem(at, fmt.Sprintf("Go cannot read a field with the name %q", p.Name), "leave out quotes, commas and backslashes")
			continue
		}
		g.within = whole
		if p.Part != nil {
			g.within = p.Part.Class
		}
		tag := g.classifiedTagOf(p.Schema)
		if tag != "" {
			tag = " " + tag
		}
		t := g.fieldType(p.Schema, p.Required, name+field)
		if g.base(p.Schema).Type == openapi.TypeObject && !strings.Contains(t, ".") && !strings.HasPrefix(t, "*") && !strings.Contains(t, "[") {
			g.holds[name] = append(g.holds[name], t)
		}
		options := ""
		if !p.Required && !g.fillsIn(p.Schema) {
			options = ",omitzero"
		} else {
			g.checkCount(s, p)
		}
		fields.add(at, field, fmt.Sprintf("%s %s `json:\"%s%s\"%s`", field, t, p.Name, options, tag), p.Schema.Description)
	}
	g.decls[name] = g.about(name, s) + fmt.Sprintf("type %s struct {\n%s}\n", name, fields.lines.String()) + g.fillMethod(name, s)
}

func (g *generator) enumType(s *openapi.Schema, name string) {
	if !g.reserve(name, s.At) {
		return
	}
	bare := *s
	bare.Enum = nil
	g.enums[name] = s
	g.decls[name] = g.about(name, s) + fmt.Sprintf("type %s %s\n", name, g.plainType(&bare, name))
}

// signed is a number with a sign, which would otherwise be lost in a name.
var signed = regexp.MustCompile(`^[+-][0-9]`)

// constants are those of the values of an enum. A value whose name another thing has, or
// that has no name, gets a comment in place of a constant: it can be written as it is.
func (g *generator) constants(name string) string {
	s := g.enums[name]
	if s == nil {
		return ""
	}
	var b source
	b.addf("\n// The values of %s.\nconst (\n", name)
	for _, v := range s.Enum {
		value := strconv.Quote(v.Value)
		if s.Type == openapi.TypeInteger {
			value = v.Value
		}
		word := signed.ReplaceAllStringFunc(v.Value, func(sign string) string {
			return map[string]string{"-": "minus ", "+": "plus "}[sign[:1]] + sign[1:]
		})
		constant := name + strings.TrimPrefix(openapi.GoName("a "+word), "A")
		if v.Description != "" {
			b.WriteString(comment(v.Description))
		}
		if _, taken := g.names[constant]; taken || constant == name || openapi.GoName(word) == "" {
			b.addf("// %s has no constant: its name would be empty, or that of another. Write it as it is.\n", value)
			continue
		}
		g.names[constant] = s.At
		b.addf("%s %s = %s\n", constant, name, value)
	}
	b.WriteString(")\n")
	return b.String()
}

// checkDefault notes a default, for checkDefaults.
func (g *generator) checkDefault(s *openapi.Schema) {
	if s.Default == "" {
		return
	}
	of := g.base(s).Type
	empty := s.Default == "[]" || s.Default == "{}" && of == openapi.TypeMap || s.Default == "null"
	if slices.Contains([]openapi.Type{openapi.TypeObject, openapi.TypeMap, openapi.TypeArray, openapi.TypeAny}, of) && !empty {
		g.problem(s.At, "rdk fills in a default only if it is a text, a number, a boolean, or an empty list or map", "remove the default, and set it in the function")
		return
	}
	g.filled = append(g.filled, s)
}

// checkDefaults checks that each default fits its own schema, as nothing does later. It
// compiles all the schemas for that, so ones that do not compile never get to a project.
func (g *generator) checkDefaults() error {
	all := maps.Clone(g.defs)
	for i, s := range g.filled {
		all[fmt.Sprintf("default.%d", i)] = jsonSchema(s)
	}
	raw, err := all.file()
	if err != nil {
		return err
	}
	compiled, err := httpapi.Compile(raw)
	if err != nil {
		return fmt.Errorf("apigen: %w", err)
	}
	for i, s := range g.filled {
		value, err := jsonschema.UnmarshalJSON(strings.NewReader(s.Default))
		if err != nil {
			return fmt.Errorf("apigen: the default of %s: %w", s.At.Field, err)
		}
		// As package httpapi does with a number that is sent.
		if n, ok := value.(json.Number); ok && g.base(s).Type == openapi.TypeNumber {
			f, err := n.Float64()
			if err != nil {
				return fmt.Errorf("apigen: the default of %s: %w", s.At.Field, err)
			}
			value = json.Number(strconv.FormatFloat(f, 'g', -1, 64))
		}
		if compiled[fmt.Sprintf("default.%d", i)].Validate(value) != nil {
			g.problem(s.At, "the default does not fit its own schema", "correct the default, or the schema")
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
