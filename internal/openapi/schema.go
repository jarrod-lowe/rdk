package openapi

import (
	"fmt"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Type is what a value is.
type Type string

const (
	TypeAny     Type = "any" // anything that JSON has
	TypeString  Type = "string"
	TypeInteger Type = "integer"
	TypeNumber  Type = "number"
	TypeBoolean Type = "boolean"
	TypeArray   Type = "array"
	TypeObject  Type = "object" // with the fields of Properties
	TypeMap     Type = "map"    // an object whose names the caller chooses; Items is of its values
)

// Schema is what a value has to fit. The fields are what a type in Go is made from; the
// rest, which only a check of the value needs, is in Keywords. Reading a document refuses
// every keyword that rdk cannot check, or give a type in Go.
type Schema struct {
	// Ref is the name of a schema of Document.Schemas. If it is set, only Nullable, Default
	// and the texts count here, and the rest is there.
	Ref string

	Type        Type
	Nullable    bool
	Title       string
	Description string

	Format string // "" or one of Formats
	// Enum is the values allowed: a text as it is, and any other value in JSON.
	Enum       []EnumValue
	Items      *Schema    // of an array or a map
	Properties []Property // in the document's order

	// Keywords are the limits of the value, such as maxLength, as JSON Schema 2020-12 has
	// them. OpenAPI 3.0's own forms are converted.
	Keywords map[string]any

	// Const says that the one value of Enum is a const. Code can then fill it in.
	Const bool

	// Default is the value, in JSON, that a value has if it is not there, or "".
	Default string
	// Example is the first example of the value, in JSON, or "". Nothing checks that it fits.
	Example string

	// Stated is the data classification that the schema says it has, if it does (DD-89). With several, each is of what the one
	// before it is made of, such as a part that a $ref names, and the first one counts.
	Stated []Classified
	// Parts are those that the parts of an allOf say, of which this is made. Each is a list as Stated is, from the outside in.
	Parts [][]Classified

	At Place
}

// EnumValue is one of the values allowed.
type EnumValue struct {
	Value       string
	Description string
}

// Property is a field of an object.
type Property struct {
	Name     string
	Required bool
	Schema   *Schema
	// Part is the classification of the part of an allOf that the field is from, if that has one.
	Part *Classified
}

// Formats are the formats that rdk checks, by the type that each is of. One that it does
// not know is refused, and not taken for a note as JSON Schema does.
var Formats = map[string]Type{
	"date-time": TypeString, "date": TypeString, "uuid": TypeString, "email": TypeString, "uri": TypeString,
	"ipv4": TypeString, "ipv6": TypeString, "byte": TypeString, "password": TypeString,
	"int32": TypeInteger, "int64": TypeInteger, "float": TypeNumber, "double": TypeNumber,
}

// maxSchemas is how many schemas rdk reads for one document. Schemas that refer to each
// other can stand for far more than are written.
const maxSchemas = 20000

// maxIntegers is how many values an enum of integers has. The check makes two exact
// fractions for each comparison, so 20000 values with this enum take most of a second.
const maxIntegers = 50

// instead says what to do in place of a keyword that rdk does not follow.
var instead = map[string]string{
	"not":                   "say what is allowed, and check the rest in the function",
	"if":                    "check it in the function",
	"then":                  "check it in the function",
	"else":                  "check it in the function",
	"dependentRequired":     "check it in the function",
	"dependentSchemas":      "check it in the function",
	"patternProperties":     "use additionalProperties with a schema",
	"propertyNames":         "check the names in the function",
	"prefixItems":           "use an object with a name for each value",
	"contains":              "check it in the function",
	"unevaluatedProperties": "use additionalProperties: false",
	"unevaluatedItems":      "use items",
	"readOnly":              "use one schema for the request and another for the reply",
	"writeOnly":             "use one schema for the request and another for the reply",
	"discriminator":         "use a call for each kind, or an object with a field for each",
	"xml":                   "remove it: rdk reads and writes JSON",
	"contentEncoding":       "use format: byte for base64",
	"contentMediaType":      "say it in the description",
	"nullable":              "in OpenAPI 3.1, write type: [string, 'null']",
	"$id":                   "remove it: a $ref leads to a place in the document",
	"$anchor":               "remove it: a $ref leads to a place in the document",
	"$dynamicRef":           "use $ref",
	"$dynamicAnchor":        "use $ref",
	"$schema":               "remove it: OpenAPI says which JSON Schema this is",
}

// known are the keywords that rdk follows, and the types that each is for. The ones with
// none are for every type.
var known = map[string][]Type{
	"type": nil, "nullable": nil, "enum": nil, "const": nil, "default": nil, "format": nil,
	"allOf": nil, "oneOf": nil, "anyOf": nil, "$defs": nil,
	"minLength": {TypeString}, "maxLength": {TypeString}, "pattern": {TypeString},
	"minimum": {TypeInteger, TypeNumber}, "maximum": {TypeInteger, TypeNumber},
	"exclusiveMinimum": {TypeInteger, TypeNumber}, "exclusiveMaximum": {TypeInteger, TypeNumber},
	"multipleOf": {TypeInteger, TypeNumber},
	"items":      {TypeArray}, "minItems": {TypeArray}, "maxItems": {TypeArray}, "uniqueItems": {TypeArray},
	"properties": {TypeObject}, "required": {TypeObject}, "additionalProperties": {TypeObject},
	"minProperties": {TypeObject}, "maxProperties": {TypeObject},
}

// schema reads the schema at n. It returns nil if something is wrong with it, which it
// has reported.
func (r *reader) schema(n *node) *Schema {
	if r.budget--; r.budget < 0 {
		if !r.spent {
			who, hint := "the calls use", "split the API into several documents"
			if r.files != nil {
				who, hint = "the files have", "write less in $defs, and more in files of their own"
			}
			r.report(n, RuleUnsupported, fmt.Sprintf("%s more than %d schemas, with those that each $ref stands for", who, maxSchemas), hint)
		}
		r.spent = true
		return nil
	}
	if n.is(boolNode) {
		if n.truth {
			return &Schema{Type: TypeAny, At: place(n)}
		}
		r.reportOnce(n, RuleUnsupported, "nothing fits the schema false", "remove the part that has it")
		return nil
	}
	if !n.is(mapNode) {
		r.reportShape(n, "a schema has to be a mapping")
		return nil
	}
	if ref := n.get("$ref"); ref != nil {
		return r.schemaRef(n, ref)
	}

	refuse := func(at *node, summary, hint string) *Schema {
		r.reportOnce(at, RuleUnsupported, summary, hint)
		return nil
	}
	ok := true
	for _, item := range n.items {
		_, follow := known[item.key]
		if item.key == "nullable" && r.v31 {
			follow = false
		}
		if follow || notes[item.key] || strings.HasPrefix(item.key, "x-") || item.key == versionKey && r.isFile(n) {
			continue
		}
		if (item.key == "readOnly" || item.key == "writeOnly" || item.key == "nullable") && item.is(boolNode) && !item.truth {
			continue // it says what is so without it
		}
		hint := instead[item.key]
		if in := insteadInFile[item.key]; in != "" && r.files != nil {
			hint = in
		}
		if hint == "" {
			hint = "correct the name, or remove it"
		}
		refuse(item, fmt.Sprintf("rdk cannot check the keyword %q, and does not leave it out silently", item.key), hint)
		ok = false
	}
	if !ok {
		return nil
	}

	s := &Schema{Title: n.textOf("title"), Description: n.textOf("description"), Stated: r.stated(n), At: place(n)}
	if d := n.get("default"); d != nil {
		s.Default = d.json()
	}
	s.Example = r.example(n)
	for _, key := range []string{"allOf", "oneOf", "anyOf"} {
		if n.get(key) != nil {
			return r.composed(n, key, s)
		}
	}
	return r.simple(n, s)
}

// example is the first example that a schema or a parameter has, in JSON, or "". The examples
// of a schema are a list of values, and those of a parameter a mapping, with a value in each.
func (r *reader) example(n *node) string {
	if e := n.get("example"); e != nil {
		return e.json()
	}
	all := n.get("examples")
	if all == nil || len(all.items) == 0 {
		return ""
	}
	first := all.items[0]
	if all.is(mapNode) {
		if first = r.resolve(first).get("value"); first == nil {
			return "" // it is in a file somewhere else
		}
	}
	return first.json()
}

// schemaRef reads a schema that is a $ref.
func (r *reader) schemaRef(n, ref *node) *Schema {
	target, found := r.target(ref)
	if !found {
		return nil // walk has reported it
	}
	if name, named := r.nameOf(target); named {
		r.readNamed(name, target)
		return &Schema{Ref: name, Description: n.textOf("description"), Stated: r.stated(n), At: place(n)}
	}
	if slices.Contains(r.inside, target) {
		hint := "move it to components.schemas"
		if r.files != nil {
			hint = "give it a file of its own"
		}
		r.reportOnce(target, RuleUnsupported, "the schema contains itself, and has no name", hint)
		return nil
	}
	r.inside = append(r.inside, target)
	defer func() { r.inside = r.inside[:len(r.inside)-1] }()
	s := r.schema(target)
	if s != nil {
		s.Stated = append(r.stated(n), s.Stated...)
	}
	return s
}

// nameOf is the name of a schema that has one: in components.schemas, or as a file.
func (r *reader) nameOf(n *node) (string, bool) {
	if r.isFile(n) {
		return schemaName(n.file), true
	}
	parent := r.root.get("components").get("schemas")
	return n.key, parent != nil && n.parent == parent
}

// readNamed reads a schema that has a name, once.
func (r *reader) readNamed(name string, n *node) {
	if _, begun := r.schemas[name]; begun {
		return
	}
	if !componentName.MatchString(name) {
		r.reportOnce(n, RuleStructure, fmt.Sprintf("the name %q is not allowed here", name), "use letters, digits, dots, dashes and underscores")
	}
	r.schemas[name] = nil // so that a schema that contains itself ends here
	r.schemas[name] = r.schema(n)
}

var componentName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// checkRefCycles finds schemas that are only another name of each other.
func (r *reader) checkRefCycles() {
	schemas := r.root.get("components").get("schemas")
	for name, s := range r.schemas {
		at := schemas.get(name)
		if r.files != nil {
			at = r.files[name]
		}
		for range len(r.schemas) + 1 {
			if s == nil || s.Ref == "" {
				break
			}
			if s.Ref == name {
				r.report(at, RuleReference, "this $ref leads back to itself", "write the schema out")
				break
			}
			s = r.schemas[s.Ref]
		}
	}
}

// base is the schema that s stands for, with its Ref followed. It is nil if that has a
// mistake, which has been reported.
func (r *reader) base(s *Schema) *Schema {
	for range len(r.schemas) + 1 {
		if s == nil || s.Ref == "" {
			return s
		}
		s = r.schemas[s.Ref]
	}
	return nil
}

func (r *reader) nullable(s *Schema) bool {
	for range len(r.schemas) + 1 {
		if s == nil || s.Nullable || s.Ref == "" {
			break
		}
		s = r.schemas[s.Ref]
	}
	return s != nil && s.Nullable
}

// isPlain reports whether s is a text, a number or a boolean. A schema with a mistake is
// too, so that nothing more is said of it.
func (r *reader) isPlain(s *Schema) bool {
	return s == nil || slices.Contains([]Type{TypeString, TypeInteger, TypeNumber, TypeBoolean}, s.Type)
}

// composed reads a schema with allOf, oneOf or anyOf. Of all that these can say, three
// things have a type in Go: an object made of several, a choice of fixed values, and a
// schema or null.
func (r *reader) composed(n *node, key string, s *Schema) *Schema {
	refuse := func(at *node, summary, hint string) *Schema {
		r.reportOnce(at, RuleUnsupported, summary, hint)
		return nil
	}
	list := n.get(key)
	if !list.is(listNode) || len(list.items) == 0 {
		r.reportShape(list, key+" has to be a list with something in it")
		return nil
	}
	nullable := !r.v31 && r.flag(n, "nullable", false)
	merges := key == "allOf" && (len(list.items) > 1 || n.get("properties") != nil || n.get("required") != nil)
	for _, item := range n.items {
		switch {
		case item.key == key, item.key == "nullable", item.key == "default", item.key == "$defs", notes[item.key], strings.HasPrefix(item.key, "x-"):
		case item.key == "type", item.key == versionKey && r.isFile(n):
		case merges && slices.Contains([]string{"properties", "required", "additionalProperties"}, item.key):
		default:
			return refuse(item, fmt.Sprintf("rdk does not follow %q beside %s", item.key, key), "move it into the parts of "+key)
		}
	}

	if merges {
		s.Type, s.Nullable = TypeObject, nullable
		merged := &merge{r: r, required: map[string]*node{}}
		if !merged.add(n) {
			return nil
		}
		if !merged.typed {
			return refuse(n, "no part of the allOf has a type, so it lets every other type through", "add type: object")
		}
		if !merged.finish(s) {
			return nil
		}
		return s
	}
	if key == "allOf" {
		inner := r.schema(list.items[0])
		t := n.get("type")
		if b := r.base(inner); t != nil && b != nil && !(t.is(stringNode) && (t.text == string(b.Type) || t.text == "object" && b.Type == TypeMap)) {
			return refuse(t, "the part of the allOf is of another type than this", "remove type here")
		}
		if t != nil && !nullable && r.nullable(inner) {
			return refuse(t, "the part of the allOf can be null, and this type leaves null out", "remove type here if null is allowed, or else use a part that cannot be null")
		}
		return wrap(inner, s, nullable)
	}

	// A branch of only null says that the rest can be null.
	var branches []*node
	nullBranch := false
	const twice = "null fits two choices of the oneOf, so it is refused"
	for _, b := range list.items {
		if c := b.get(dataKey); c != nil && !r.published && (isNull(b) || b.get("const") != nil) {
			r.reportOnce(c, RuleExtension, dataKey+" does nothing in one choice of a value", "put it beside "+key)
			return nil
		}
		if isNull(b) {
			if nullBranch && key == "oneOf" {
				return refuse(b, twice, "remove one of them")
			}
			nullable, nullBranch = true, true
			continue
		}
		branches = append(branches, b)
	}
	if values, ok := r.choice(branches); ok && len(branches) > 0 {
		first := branches[0].get("const")
		s.Enum, s.Nullable, s.Type = values, nullable, typeOf(first)
		for _, b := range branches {
			if typeOf(b.get("const")) != s.Type {
				return refuse(b, "the values are of more than one type", "make them all texts, or all integers")
			}
		}
		if t := n.get("type"); t != nil && (!t.is(stringNode) || t.text != string(s.Type)) {
			return refuse(t, "the values are of another type than this", "remove type here, as the values say it")
		} else if t != nil && nullBranch {
			return refuse(t, "one choice is null, and this type leaves null out", "remove type here if null is allowed, or else the choice")
		}
		return r.checkEnum(list, s)
	}
	if len(branches) == 1 && n.get("type") == nil {
		inner := r.schema(branches[0])
		if nullBranch && key == "oneOf" && r.nullable(inner) {
			return refuse(list, twice, "remove the choice of null if null is allowed; the other one has it already")
		}
		return wrap(inner, s, nullable)
	}
	each := "a call"
	if r.files != nil {
		each = "a schema"
	}
	return refuse(list, "rdk makes no type for a choice between schemas", "use "+each+" for each kind, or one object with a field for each. A choice of fixed values, each with const, is allowed, and so is a schema or null")
}

// wrap is inner with what the schema around it says.
func wrap(inner, outer *Schema, nullable bool) *Schema {
	if inner == nil {
		return nil
	}
	inner.Nullable = inner.Nullable || nullable
	if outer.Description != "" {
		inner.Description = outer.Description
	}
	if outer.Default != "" {
		inner.Default = outer.Default
	}
	if outer.Example != "" {
		inner.Example = outer.Example
	}
	inner.Stated = append(slices.Clone(outer.Stated), inner.Stated...)
	return inner
}

// isNull reports whether null, and nothing else, fits n. Each of type, const and enum has to
// allow null, and one of them nothing more: null does not fit an integer whose const is null.
func isNull(n *node) bool {
	only := false
	for _, item := range n.items {
		switch {
		case notes[item.key], strings.HasPrefix(item.key, "x-"):
		case item.key == "type" || item.key == "enum" && item.is(listNode):
			values := []*node{item}
			if item.is(listNode) {
				values = item.items
			}
			null := func(v *node) bool {
				return v.is(nullNode) && item.key == "enum" || v.is(stringNode) && v.text == "null" && item.key == "type"
			}
			if !slices.ContainsFunc(values, null) {
				return false
			}
			only = only || len(values) == 1
		case item.key == "const" && item.is(nullNode):
			only = true
		default:
			return false
		}
	}
	return only
}

// choice is the values of branches that each have only a const and texts.
func (r *reader) choice(branches []*node) ([]EnumValue, bool) {
	var out []EnumValue
	for _, b := range branches {
		c := b.get("const")
		if c == nil || c.kind != stringNode && c.kind != numberNode {
			return nil, false
		}
		for _, item := range b.items {
			if item.key != "const" && !notes[item.key] && !strings.HasPrefix(item.key, "x-") &&
				(item.key != "type" || item.text != string(typeOf(c))) {
				return nil, false
			}
		}
		description := b.textOf("description")
		if description == "" {
			description = b.textOf("title")
		}
		out = append(out, EnumValue{c.text, description})
	}
	return out, true
}

// typeOf is the type of a fixed value.
func typeOf(n *node) Type {
	switch {
	case n.is(stringNode):
		return TypeString
	case n.is(boolNode):
		return TypeBoolean
	case n.is(numberNode):
		if _, ok := integer(n); ok {
			return TypeInteger
		}
		return TypeNumber
	}
	return TypeAny
}

// merge puts the objects of an allOf together into one.
type merge struct {
	r          *reader
	properties []Property
	names      map[string]bool
	required   map[string]*node
	order      []string // of required
	typed      bool     // one of the parts says type: object
	parts      []*node
	inside     []*node
	stated     []Classified   // of the parts that are being read, from the outside in
	classes    [][]Classified // of every part that has one
}

func (m *merge) add(n *node) bool {
	if len(m.inside) > 0 { // the whole one's is read with the rest of it
		outside := len(m.stated)
		defer func() { m.stated = m.stated[:outside] }()
		if here := m.r.statedAlong(n); len(here) > 0 {
			m.stated = append(m.stated, here...)
			m.classes = append(m.classes, slices.Clone(m.stated))
		}
	}
	n = m.r.resolve(n)
	if n == nil {
		return false
	}
	refuse := func(at *node, summary, hint string) bool {
		m.r.reportOnce(at, RuleUnsupported, summary, hint)
		return false
	}
	if !n.is(mapNode) {
		m.r.reportShape(n, "a schema has to be a mapping")
		return false
	}
	if slices.Contains(m.inside, n) {
		return refuse(n, "the schema is a part of itself, through allOf", "write the fields out")
	}
	if len(m.parts) > maxDepth {
		return refuse(n, "the allOf has too many parts", "write the fields out")
	}
	m.inside = append(m.inside, n)
	defer func() { m.inside = m.inside[:len(m.inside)-1] }()

	ok := true
	if n.get("allOf") == nil {
		m.parts = append(m.parts, n)
	}
	for _, item := range n.items {
		switch {
		case notes[item.key], item.key == "allOf", item.key == "$defs", strings.HasPrefix(item.key, "x-"):
		case item.key == versionKey && m.r.isFile(n):
		case len(m.inside) == 1 && (item.key == "nullable" || item.key == "default"): // composed has read them
		case item.key == "type" && item.is(stringNode) && item.text == "object":
			m.typed = true
		case item.key == "properties":
			ok = m.addProperties(item) && ok
		case item.key == "required" && item.is(listNode):
			for _, name := range item.items {
				if _, there := m.required[name.text]; !there {
					m.order = append(m.order, name.text)
				}
				m.required[name.text] = name
			}
		case item.key == "additionalProperties" && item.is(boolNode) && item.truth:
		case item.key == "additionalProperties":
			// Each part of an allOf is checked by itself, so this refuses the other parts' fields.
			ok = refuse(item, "additionalProperties in a part of an allOf refuses the fields of the other parts", "remove it, or write all fields in one object")
		default:
			ok = refuse(item, fmt.Sprintf("rdk does not follow %q in an allOf, where it puts together only the fields of objects", item.key), "write one schema without allOf")
		}
	}
	if list := n.get("allOf"); list.is(listNode) {
		for _, part := range list.items {
			ok = m.add(part) && ok
		}
	}
	return ok
}

func (m *merge) addProperties(list *node) bool {
	if !list.is(mapNode) {
		m.r.reportShape(list, "properties has to be a mapping")
		return false
	}
	ok := true
	for _, item := range list.items {
		if m.names[item.key] {
			m.r.reportOnce(item, RuleUnsupported, fmt.Sprintf("two parts of the allOf have the field %q", item.key), "keep it in one of them")
			ok = false
			continue
		}
		if m.names == nil {
			m.names = map[string]bool{}
		}
		m.names[item.key] = true
		s := m.r.schema(item)
		ok = ok && s != nil
		p := Property{Name: item.key, Schema: s}
		if len(m.stated) > 0 {
			p.Part = new(m.stated[len(m.stated)-1])
		}
		m.properties = append(m.properties, p)
	}
	return ok
}

func (m *merge) finish(s *Schema) bool {
	s.Properties, s.Parts = m.properties, m.classes
	return m.r.setRequired(s, m.order, m.required)
}

func (r *reader) setRequired(s *Schema, order []string, at map[string]*node) bool {
	ok := true
	for _, name := range order {
		i := slices.IndexFunc(s.Properties, func(p Property) bool { return p.Name == name })
		if i < 0 {
			r.reportOnce(at[name], RuleUnsupported, fmt.Sprintf("the field %q is required, and properties does not have it", name), "add it to properties, or correct the name")
			ok = false
			continue
		}
		s.Properties[i].Required = true
	}
	return ok
}

// simple reads a schema with no allOf, oneOf or anyOf.
func (r *reader) simple(n *node, s *Schema) *Schema {
	refuse := func(at *node, summary, hint string) *Schema {
		r.reportOnce(at, RuleUnsupported, summary, hint)
		return nil
	}
	s.Nullable = !r.v31 && r.flag(n, "nullable", false)
	typed := n.get("type")
	switch {
	case typed.is(stringNode):
		s.Type = Type(typed.text)
	case typed.is(listNode) && r.v31:
		var types []string
		for _, t := range typed.items {
			if t.text == "null" {
				s.Nullable = true
				continue
			}
			types = append(types, t.text)
		}
		if len(types) != 1 {
			return refuse(typed, "rdk makes no type for a value of several types", "keep one, and 'null' if you need it")
		}
		s.Type = Type(types[0])
	case typed != nil:
		r.reportShape(typed, "type has to be text")
		return nil
	case n.get("enum").is(listNode) || n.get("const") != nil:
		values := []*node{n.get("const")}
		if n.get("enum") != nil {
			values = n.get("enum").items
		}
		for _, v := range values {
			if !v.is(nullNode) && s.Type == "" {
				s.Type = typeOf(v)
			}
			s.Nullable = s.Nullable || v.is(nullNode)
		}
	default:
		for _, item := range n.items {
			if _, constraint := known[item.key]; constraint && item.key != "default" && item.key != "$defs" && item.key != "nullable" {
				return refuse(n, fmt.Sprintf("the schema has %q and no type, so it lets every other type through", item.key), "add type")
			}
		}
		s.Type = TypeAny
		return s
	}
	if !slices.Contains([]Type{TypeString, TypeInteger, TypeNumber, TypeBoolean, TypeArray, TypeObject}, s.Type) {
		if s.Type == "null" {
			return refuse(n, "rdk makes no type for a value that can only be null", "remove it")
		}
		r.reportShape(n, "type has to be string, integer, number, boolean, array or object")
		return nil
	}

	ok := true
	for _, item := range n.items {
		if types := known[item.key]; types != nil && !slices.Contains(types, s.Type) {
			refuse(item, fmt.Sprintf("%s says nothing about a value of type %s", item.key, s.Type), "remove it, or correct the type")
			ok = false
		}
	}
	if f := n.get("format"); f != nil {
		if f.kind != stringNode {
			r.reportShape(f, "format has to be text")
			return nil
		}
		s.Format = f.text
		if of, there := Formats[f.text]; !there || of != s.Type {
			refuse(f, fmt.Sprintf("rdk does not check the format %q of a value of type %s", f.text, s.Type), "use pattern, or say it in the description; rdk knows "+formatsOf(s.Type))
			ok = false
		}
	}
	if !ok || !r.keywords(n, s) {
		return nil
	}

	switch s.Type {
	case TypeArray:
		s.Items = &Schema{Type: TypeAny, At: s.At}
		if items := n.get("items"); items != nil {
			if s.Items = r.schema(items); s.Items == nil {
				return nil
			}
		}
		// To compare lists and objects with each other takes a time that grows with the square
		// of their number, and a caller chooses that.
		if s.Keywords["uniqueItems"] != nil && !r.isPlain(r.base(s.Items)) {
			return refuse(n.get("uniqueItems"), "rdk compares only texts, numbers and booleans with each other", "remove uniqueItems, and check it in the function")
		}
	case TypeObject:
		if !r.object(n, s) {
			return nil
		}
	}

	list := n.get("enum")
	if c := n.get("const"); c != nil {
		if list != nil {
			return refuse(c, "the schema has both const and enum", "keep one")
		}
		s.Const = true
		list = &node{kind: listNode, parent: c.parent, key: c.key, line: c.line, items: []*node{c}}
	}
	if list == nil {
		return s
	}
	if !list.is(listNode) {
		r.reportShape(list, "enum has to be a list")
		return nil
	}
	hasNull := false
	for _, v := range list.items {
		switch {
		case v.is(nullNode):
			hasNull = true
			continue
		case typeOf(v) != s.Type:
			return refuse(v, fmt.Sprintf("the value is not of type %s", s.Type), "correct the value or the type")
		case v.is(boolNode):
			s.Enum = append(s.Enum, EnumValue{Value: strconv.FormatBool(v.truth)})
		default:
			s.Enum = append(s.Enum, EnumValue{Value: v.text})
		}
	}
	if s.Nullable && !hasNull {
		return refuse(list, "the value can be null by its type, and not by its enum, so null would be refused", "add null to enum, or remove it from the type")
	}
	return r.checkEnum(list, s)
}

func (r *reader) checkEnum(at *node, s *Schema) *Schema {
	refuse := func(summary, hint string) *Schema {
		r.reportOnce(at, RuleUnsupported, summary, hint)
		return nil
	}
	if s.Type != TypeString && s.Type != TypeInteger && s.Type != TypeBoolean {
		return refuse("rdk takes fixed values only of texts, integers and booleans", "use one of those types")
	}
	if s.Type == TypeInteger && len(s.Enum) > maxIntegers {
		return refuse(fmt.Sprintf("more than %d integers are allowed, and to compare a long list with each of them takes too long", maxIntegers), "use minimum and maximum, or texts")
	}
	if len(s.Enum) == 0 {
		return refuse("no value is allowed but null", "add a value")
	}
	if s.Format != "" && s.Format != "password" && s.Format != "int32" && s.Format != "int64" {
		return refuse("the schema has both a format and fixed values", "remove the format")
	}
	seen := map[string]bool{}
	for i, v := range s.Enum {
		if s.Type == TypeInteger {
			n, ok := integer(&node{kind: numberNode, text: v.Value})
			if !ok {
				return refuse(fmt.Sprintf("%s is not an integer that rdk can hold", v.Value), "correct the value")
			}
			if s.Format == "int32" && (n < math.MinInt32 || n > math.MaxInt32) {
				return refuse(fmt.Sprintf("%s does not fit the format int32", v.Value), "correct the value, or use int64")
			}
			s.Enum[i].Value = strconv.FormatInt(n, 10)
		}
		if seen[s.Enum[i].Value] {
			return refuse(fmt.Sprintf("the value %q is there twice", v.Value), "remove one of them")
		}
		seen[s.Enum[i].Value] = true
	}
	return s
}

func formatsOf(t Type) string {
	var out []string
	for f, of := range Formats {
		if of == t {
			out = append(out, f)
		}
	}
	if len(out) == 0 {
		return "none for this type"
	}
	slices.Sort(out)
	return strings.Join(out, ", ")
}

func (r *reader) object(n *node, s *Schema) bool {
	properties, more := n.get("properties"), n.get("additionalProperties")
	if properties != nil && !properties.is(mapNode) {
		r.reportShape(properties, "properties has to be a mapping")
		return false
	}
	closed := more.is(boolNode) && !more.truth
	if closed {
		s.limit("additionalProperties", false)
	}
	if len(properties.keys()) == 0 && !closed {
		s.Type, s.Items = TypeMap, &Schema{Type: TypeAny, At: s.At}
		if more.is(mapNode) {
			if s.Items = r.schema(more); s.Items == nil {
				return false
			}
		}
	} else if more.is(mapNode) && len(more.items) > 0 {
		r.reportOnce(more, RuleUnsupported, "rdk makes no type for an object that has both fields of its own and others with a schema", "put the others in a field, such as extra, that has only additionalProperties")
		return false
	}
	m := &merge{r: r}
	ok := true
	if properties != nil {
		ok = m.addProperties(properties)
	}
	s.Properties = m.properties
	required := n.get("required")
	if required == nil {
		return ok
	}
	if !required.is(listNode) {
		r.reportShape(required, "required has to be a list of names")
		return false
	}
	var order []string
	at := map[string]*node{}
	for _, name := range required.items {
		order = append(order, name.text)
		at[name.text] = name
	}
	return r.setRequired(s, order, at) && ok
}

// keywords reads the limits of a value. What they mean is for the check to know, and that
// they are of the right form is in the specification's own schema.
func (r *reader) keywords(n *node, s *Schema) bool {
	before := len(r.found)
	for _, item := range n.items {
		switch item.key {
		case "minLength", "maxLength", "minItems", "maxItems", "minProperties", "maxProperties":
			if i, ok := integer(item); !ok || i < 0 || i > math.MaxInt32 {
				r.reportShape(item, item.key+" has to be a whole number from 0 to 2147483647")
			}
			s.limit(item.key, item.value())
		case "pattern":
			if _, err := regexp.Compile(item.text); err != nil || !item.is(stringNode) {
				r.reportOnce(item, RuleUnsupported, "rdk cannot check this pattern: Go's regular expressions have no lookahead, no references back, and no more than 1000 repeats", "write it without those")
			}
			s.limit(item.key, item.text)
		case "uniqueItems":
			if r.flag(n, item.key, false) {
				s.limit(item.key, true)
			}
		case "minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf":
			if !r.v31 && item.is(boolNode) && strings.HasPrefix(item.key, "exclusive") {
				continue // 3.0 has a boolean here, which is read with the limit itself
			}
			key := item.key
			if exclusive := map[string]string{"minimum": "exclusiveMinimum", "maximum": "exclusiveMaximum"}[key]; !r.v31 && exclusive != "" && r.flag(n, exclusive, false) {
				key = exclusive
			}
			s.limit(key, item.value())
		}
	}
	return len(r.found) == before
}

func (s *Schema) limit(key string, value any) {
	if s.Keywords == nil {
		s.Keywords = map[string]any{}
	}
	s.Keywords[key] = value
}

// integer is the value of a number that is whole and that an int64 can hold.
func integer(n *node) (int64, bool) {
	if !n.is(numberNode) {
		return 0, false
	}
	if i, err := strconv.ParseInt(n.text, 10, 64); err == nil {
		return i, true
	}
	// Such as 1.0 or 1e3. The check comes first, as a big.Rat of 1e999999 is large.
	if f, err := strconv.ParseFloat(n.text, 64); err != nil || math.Abs(f) > math.MaxInt64 || len(n.text) > 100 {
		return 0, false
	}
	rat, ok := new(big.Rat).SetString(n.text)
	if !ok || !rat.IsInt() || !rat.Num().IsInt64() {
		return 0, false
	}
	return rat.Num().Int64(), true
}
