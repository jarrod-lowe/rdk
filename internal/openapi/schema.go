package openapi

import (
	"fmt"
	"maps"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Object is a JSON object. A schema is one, in JSON Schema 2020-12 but for its formats, which
// are OpenAPI's. It has only what rdk can check and can make a type in Go for, as reading a
// document refuses every other keyword, and only these forms:
//
//   - a reference, with DefPrefix and a name of Document.Schemas
//   - an anyOf of a reference and null
//   - a type, or a type and null, with the keywords for it. An object has either
//     additionalProperties with a schema, or fields of its own. What an allOf puts together
//     is one object here, and a choice of fixed values is an enum
//   - none of these, for anything that JSON has
type Object = map[string]any

// DefPrefix begins the $ref to a schema with a name.
const DefPrefix = "#/$defs/schema."

// Schema is a schema with its place.
type Schema struct {
	JSON Object
	At   Place
}

// Default is a default that some schema has.
type Default struct {
	Schema // that it has to fit
	Value  any
}

// Base is the schema that s stands for, with its references followed, and whether the value
// can be null. It is nil if that schema has a mistake.
func Base(schemas map[string]*Schema, s Object) (of Object, nullable bool) {
	for range len(schemas) + 1 {
		if either, ok := s["anyOf"].([]any); ok {
			s, nullable = either[0].(Object), true
		}
		ref, ok := s["$ref"].(string)
		if !ok {
			_, null := s["type"].([]any)
			return s, nullable || null
		}
		target := schemas[strings.TrimPrefix(ref, DefPrefix)]
		if target == nil {
			return nil, nullable
		}
		s = target.JSON
	}
	return nil, nullable
}

// TypeOf is the type of a schema that Base has returned, without null, or "" for any.
func TypeOf(s Object) string {
	if both, ok := s["type"].([]any); ok {
		return both[0].(string)
	}
	t, _ := s["type"].(string)
	return t
}

// Nullable is s, or null.
func Nullable(s Object) Object {
	out := maps.Clone(s)
	switch {
	case s["$ref"] != nil:
		delete(out, "$ref")
		out["anyOf"] = []any{Object{"$ref": s["$ref"]}, Object{"type": "null"}}
	case s["type"] != nil:
		out["type"] = []any{TypeOf(s), "null"}
		if values, ok := s["enum"].([]any); ok && !slices.Contains(values, nil) {
			out["enum"] = append(slices.Clone(values), nil)
		}
	}
	return out
}

// The types of values in JSON.
const (
	typeString  = "string"
	typeInteger = "integer"
	typeNumber  = "number"
	typeBoolean = "boolean"
	typeArray   = "array"
	typeObject  = "object"
)

// Formats are the formats that rdk checks, by the type that each is for. One that it does
// not know is refused, and not taken for a note as JSON Schema does.
var Formats = map[string]string{
	"date-time": typeString, "date": typeString, "uuid": typeString, "email": typeString, "uri": typeString,
	"ipv4": typeString, "ipv6": typeString, "byte": typeString, "password": typeString,
	"int32": typeInteger, "int64": typeInteger, "float": typeNumber, "double": typeNumber,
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
var known = map[string][]string{
	"type": nil, "nullable": nil, "enum": nil, "const": nil, "default": nil, "format": nil,
	"allOf": nil, "oneOf": nil, "anyOf": nil, "$defs": nil,
	"minLength": {typeString}, "maxLength": {typeString}, "pattern": {typeString},
	"minimum": {typeInteger, typeNumber}, "maximum": {typeInteger, typeNumber},
	"exclusiveMinimum": {typeInteger, typeNumber}, "exclusiveMaximum": {typeInteger, typeNumber},
	"multipleOf": {typeInteger, typeNumber},
	"items":      {typeArray}, "minItems": {typeArray}, "maxItems": {typeArray}, "uniqueItems": {typeArray},
	"properties": {typeObject}, "required": {typeObject}, "additionalProperties": {typeObject},
	"minProperties": {typeObject}, "maxProperties": {typeObject},
}

// schema reads the schema at n. It returns nil if something is wrong with it, which it
// has reported.
func (r *reader) schema(n *node) Object {
	if r.budget--; r.budget < 0 {
		if !r.spent {
			r.report(n, RuleUnsupported, fmt.Sprintf("the calls use more than %d schemas, with those that each $ref stands for", maxSchemas), "split the API into several documents")
		}
		r.spent = true
		return nil
	}
	if n.is(boolNode) {
		if n.truth {
			return Object{}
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

	refuse := func(at *node, summary, hint string) Object {
		r.reportOnce(at, RuleUnsupported, summary, hint)
		return nil
	}
	ok := true
	for _, item := range n.items {
		_, follow := known[item.key]
		if item.key == "nullable" && r.v31 {
			follow = false
		}
		if follow || notes[item.key] || strings.HasPrefix(item.key, "x-") {
			continue
		}
		if (item.key == "readOnly" || item.key == "writeOnly" || item.key == "nullable") && item.is(boolNode) && !item.truth {
			continue // it says what is so without it
		}
		hint := instead[item.key]
		if hint == "" {
			hint = "correct the name, or remove it"
		}
		refuse(item, fmt.Sprintf("rdk cannot check the keyword %q, and does not leave it out silently", item.key), hint)
		ok = false
	}
	if !ok {
		return nil
	}

	s := Object{}
	if d := n.textOf("title") + "\n\n" + n.textOf("description"); strings.TrimSpace(d) != "" {
		s["description"] = strings.TrimSpace(d)
	}
	out := r.shape(n, s)
	if d := n.get("default"); d != nil && out != nil {
		out["default"] = d.value()
		r.defaults = append(r.defaults, Default{Schema{out, place(n)}, d.value()})
	}
	return out
}

// shape adds to s what n says of the value.
func (r *reader) shape(n *node, s Object) Object {
	for _, key := range []string{"allOf", "oneOf", "anyOf"} {
		if n.get(key) != nil {
			return r.composed(n, key, s)
		}
	}
	return r.simple(n, s)
}

// schemaRef reads a schema that is a $ref.
func (r *reader) schemaRef(n, ref *node) Object {
	target, found := r.target(ref)
	if !found {
		return nil // walk has reported it
	}
	if parent := r.root.get("components").get("schemas"); parent != nil && target.parent == parent {
		name := target.key
		if _, begun := r.schemas[name]; !begun {
			if !componentName.MatchString(name) {
				r.reportOnce(target, RuleStructure, fmt.Sprintf("the name %q is not allowed here", name), "use letters, digits, dots, dashes and underscores")
			}
			r.schemas[name] = nil // so that a schema that contains itself ends here
			if s := r.schema(target); s != nil {
				r.schemas[name] = &Schema{s, place(target)}
			}
		}
		out := Object{"$ref": DefPrefix + name}
		if d := n.textOf("description"); d != "" {
			out["description"] = d
		}
		return out
	}
	if slices.Contains(r.inside, target) {
		r.reportOnce(target, RuleUnsupported, "the schema contains itself, and has no name", "move it to components.schemas")
		return nil
	}
	r.inside = append(r.inside, target)
	defer func() { r.inside = r.inside[:len(r.inside)-1] }()
	return r.schema(target)
}

var componentName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// checkRefCycles finds schemas that are only another name of each other.
func (r *reader) checkRefCycles() {
	if len(r.found) > 0 {
		return // a schema with a mistake looks the same
	}
	for _, name := range slices.Sorted(maps.Keys(r.schemas)) {
		if s, _ := Base(r.schemas, Object{"$ref": DefPrefix + name}); s == nil {
			r.report(r.root.get("components").get("schemas").get(name), RuleReference, "this $ref leads back to itself", "write the schema out")
		}
	}
}

// isPlain reports whether s is a text, a number or a boolean. A schema with a mistake is
// too, so that nothing more is said of it.
func isPlain(s Object) bool {
	return s == nil || slices.Contains([]string{typeString, typeInteger, typeNumber, typeBoolean}, TypeOf(s))
}

// composed reads a schema with allOf, oneOf or anyOf. Of all that these can say, three
// things have a type in Go: an object made of several, a choice of fixed values, and a
// schema or null.
func (r *reader) composed(n *node, key string, s Object) Object {
	refuse := func(at *node, summary, hint string) Object {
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
		case item.key == "type":
		case merges && slices.Contains([]string{"properties", "required", "additionalProperties"}, item.key):
		default:
			return refuse(item, fmt.Sprintf("rdk does not follow %q beside %s", item.key, key), "move it into the parts of "+key)
		}
	}

	if merges {
		merged := &merge{r: r, required: map[string]*node{}}
		if !merged.add(n) || !merged.finish(s) {
			return nil
		}
		s["type"] = typeObject
		if nullable {
			return Nullable(s)
		}
		return s
	}
	if key == "allOf" {
		inner := r.schema(list.items[0])
		t := n.get("type")
		if b, _ := Base(r.schemas, inner); t != nil && b != nil && (!t.is(stringNode) || t.text != TypeOf(b)) {
			return refuse(t, "the part of the allOf is of another type than this", "remove type here")
		}
		return wrap(inner, s, nullable)
	}

	// A branch of only null says that the rest can be null.
	var branches []*node
	for _, b := range list.items {
		if isNull(b) {
			nullable = true
			continue
		}
		branches = append(branches, b)
	}
	if values, ok := choice(branches); ok && len(branches) > 0 {
		s["type"], s["enum"] = typeOf(values.items[0]), values.value()
		if t := n.textOf("type"); t != "" && t != s["type"] {
			return refuse(n.get("type"), "the values are of another type than this", "correct the type")
		}
		if !r.checkEnum(values, s) {
			return nil
		}
		if nullable {
			return Nullable(s)
		}
		return s
	}
	if len(branches) == 1 && n.get("type") == nil {
		return wrap(r.schema(branches[0]), s, nullable)
	}
	return refuse(list, "rdk makes no type for a choice between schemas", "use a call for each kind, or one object with a field for each. A choice of fixed values, each with const, is allowed, and so is a schema or null")
}

// wrap is inner with what the schema around it says.
func wrap(inner, outer Object, nullable bool) Object {
	if inner == nil {
		return nil
	}
	if nullable {
		inner = Nullable(inner)
	}
	maps.Copy(inner, outer)
	return inner
}

func isNull(n *node) bool {
	for _, item := range n.keys() {
		if item != "type" && item != "const" && item != "enum" && !notes[item] {
			return false
		}
	}
	t, c, e := n.get("type"), n.get("const"), n.get("enum")
	return t.is(stringNode) && t.text == "null" && c == nil && e == nil || c.is(nullNode) ||
		e.is(listNode) && len(e.items) == 1 && e.items[0].is(nullNode)
}

// choice is the values of branches that each have only a const and texts, as a list.
func choice(branches []*node) (*node, bool) {
	out := &node{kind: listNode}
	for _, b := range branches {
		c := b.get("const")
		if c == nil || c.kind != stringNode && c.kind != numberNode {
			return nil, false
		}
		for _, item := range b.items {
			if item.key != "const" && !notes[item.key] && !strings.HasPrefix(item.key, "x-") &&
				(item.key != "type" || item.text != typeOf(c)) {
				return nil, false
			}
		}
		out.items = append(out.items, c)
	}
	return out, true
}

// typeOf is the type of a fixed value.
func typeOf(n *node) string {
	switch {
	case n.is(stringNode):
		return typeString
	case n.is(boolNode):
		return typeBoolean
	case n.is(numberNode):
		if _, ok := integer(n); ok {
			return typeInteger
		}
		return typeNumber
	}
	return ""
}

// merge puts the objects of an allOf together into one.
type merge struct {
	r          *reader
	properties Object
	names      map[string]string // the fields' names, by what they are in Go
	required   map[string]*node
	order      []string // of required
	parts      []*node
	inside     []*node
}

func (m *merge) add(n *node) bool {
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
		case len(m.inside) == 1 && (item.key == "nullable" || item.key == "default"): // composed has read them
		case item.key == "type" && item.is(stringNode) && item.text == "object":
		case item.key == "properties":
			ok = m.addProperties(item) && ok
		case item.key == "required" && item.is(listNode):
			m.addRequired(item)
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
		field := GoName(item.key)
		other, taken := m.names[field]
		var summary, hint string
		switch {
		case taken && other == item.key:
			summary, hint = fmt.Sprintf("two parts of the allOf have the field %q", item.key), "keep it in one of them"
		case field == "":
			summary, hint = fmt.Sprintf("no name in Go can be made of %q", item.key), "use the letters a to z, and digits"
		case !jsonName.MatchString(item.key):
			summary, hint = fmt.Sprintf("Go cannot read a field with the name %q", item.key), "leave out quotes, commas and backslashes"
		case taken:
			summary, hint = fmt.Sprintf("the name becomes %s in Go, and that of the field %q beside it does too", field, other), "change one by more than its punctuation"
		}
		s := m.r.schema(item)
		if ok = ok && s != nil && summary == ""; summary != "" {
			m.r.reportOnce(item, RuleName, summary, hint)
			continue
		}
		if m.names == nil {
			m.names, m.properties = map[string]string{}, Object{}
		}
		m.names[field], m.properties[item.key] = item.key, s
	}
	return ok
}

// jsonName is what encoding/json takes as the name in a tag.
var jsonName = regexp.MustCompile(`^[A-Za-z0-9!#$%&()*+./:;<=>?@^_{|}~ \[\]-]+$`)

// finish puts the fields into s.
func (m *merge) finish(s Object) bool {
	ok := true
	var required []any
	for _, name := range m.order {
		if _, there := m.properties[name]; !there {
			m.r.reportOnce(m.required[name], RuleUnsupported, fmt.Sprintf("the field %q is required, and properties does not have it", name), "add it to properties, or correct the name")
			ok = false
			continue
		}
		required = append(required, name)
	}
	if m.properties != nil {
		s["properties"] = m.properties
	}
	if required != nil {
		s["required"] = required
	}
	return ok
}

// simple reads a schema with no allOf, oneOf or anyOf.
func (r *reader) simple(n *node, s Object) Object {
	refuse := func(at *node, summary, hint string) Object {
		r.reportOnce(at, RuleUnsupported, summary, hint)
		return nil
	}
	kind, nullable := "", !r.v31 && r.flag(n, "nullable", false)
	typed := n.get("type")
	switch {
	case typed.is(stringNode):
		kind = typed.text
	case typed.is(listNode) && r.v31:
		var types []string
		for _, t := range typed.items {
			if t.text == "null" {
				nullable = true
				continue
			}
			types = append(types, t.text)
		}
		if len(types) != 1 {
			return refuse(typed, "rdk makes no type for a value of several types", "keep one, and 'null' if you need it")
		}
		kind = types[0]
	case typed != nil:
		r.reportShape(typed, "type has to be text")
		return nil
	case n.get("enum").is(listNode) || n.get("const") != nil:
		values := []*node{n.get("const")}
		if n.get("enum") != nil {
			values = n.get("enum").items
		}
		for _, v := range values {
			if !v.is(nullNode) && kind == "" {
				kind = typeOf(v)
			}
			nullable = nullable || v.is(nullNode)
		}
	default:
		for _, item := range n.items {
			if _, constraint := known[item.key]; constraint && item.key != "default" && item.key != "$defs" && item.key != "nullable" {
				return refuse(n, fmt.Sprintf("the schema has %q and no type, so it lets every other type through", item.key), "add type")
			}
		}
		return s
	}
	if !slices.Contains([]string{typeString, typeInteger, typeNumber, typeBoolean, typeArray, typeObject}, kind) {
		if kind == "null" {
			return refuse(n, "rdk makes no type for a value that can only be null", "remove it")
		}
		r.reportShape(n, "type has to be string, integer, number, boolean, array or object")
		return nil
	}

	ok := true
	for _, item := range n.items {
		if types := known[item.key]; types != nil && !slices.Contains(types, kind) {
			refuse(item, fmt.Sprintf("%s says nothing about a value of type %s", item.key, kind), "remove it, or correct the type")
			ok = false
		}
	}
	if f := n.get("format"); f != nil {
		if f.kind != stringNode {
			r.reportShape(f, "format has to be text")
			return nil
		}
		s["format"] = f.text
		if of, there := Formats[f.text]; !there || of != kind {
			refuse(f, fmt.Sprintf("rdk does not check the format %q of a value of type %s", f.text, kind), "use pattern, or say it in the description; rdk knows "+formatsOf(kind))
			ok = false
		}
	}
	if !ok || !r.keywords(n, s) {
		return nil
	}

	s["type"] = kind
	switch kind {
	case typeArray:
		s["items"] = Object{}
		if items := n.get("items"); items != nil {
			inner := r.schema(items)
			if inner == nil {
				return nil
			}
			s["items"] = inner
		}
		// To compare lists and objects with each other takes a time that grows with the square
		// of their number, and a caller chooses that.
		if s["uniqueItems"] != nil {
			r.later = append(r.later, func() {
				if of, _ := Base(r.schemas, s["items"].(Object)); !isPlain(of) {
					refuse(n.get("uniqueItems"), "rdk compares only texts, numbers and booleans with each other", "remove uniqueItems, and check it in the function")
				}
			})
		}
	case typeObject:
		if !r.object(n, s) {
			return nil
		}
	}
	if !r.enum(n, s, nullable) {
		return nil
	}
	if nullable {
		return Nullable(s)
	}
	return s
}

// enum reads the fixed values of a schema that has a type.
func (r *reader) enum(n *node, s Object, nullable bool) bool {
	refuse := func(at *node, summary, hint string) bool {
		r.reportOnce(at, RuleUnsupported, summary, hint)
		return false
	}
	list := n.get("enum")
	if c := n.get("const"); c != nil {
		if list != nil {
			return refuse(c, "the schema has both const and enum", "keep one")
		}
		list = &node{kind: listNode, parent: c.parent, key: c.key, line: c.line, items: []*node{c}}
	}
	if list == nil {
		return true
	}
	if !list.is(listNode) {
		r.reportShape(list, "enum has to be a list")
		return false
	}
	values := &node{kind: listNode}
	for _, v := range list.items {
		if v.is(nullNode) {
			continue
		}
		if typeOf(v) != s["type"] {
			return refuse(v, fmt.Sprintf("the value is not of type %s", s["type"]), "correct the value or the type")
		}
		values.items = append(values.items, v)
	}
	if nullable && len(values.items) == len(list.items) {
		return refuse(list, "the value can be null by its type, and not by its enum, so null would be refused", "add null to enum, or remove it from the type")
	}
	s["enum"] = values.value()
	values.parent, values.key, values.line = list.parent, list.key, list.line
	return r.checkEnum(values, s)
}

func (r *reader) checkEnum(list *node, s Object) bool {
	refuse := func(at *node, summary, hint string) bool {
		if at.parent == nil {
			at = at.items[0] // a list that choice has made
		}
		r.reportOnce(at, RuleUnsupported, summary, hint)
		return false
	}
	kind := s["type"]
	if len(list.items) == 0 {
		return refuse(list, "no value is allowed but null", "add a value")
	}
	if kind != typeString && kind != typeInteger && kind != typeBoolean {
		return refuse(list, "rdk takes fixed values only of texts, integers and booleans", "use one of those types")
	}
	if kind == typeInteger && len(list.items) > maxIntegers {
		return refuse(list, fmt.Sprintf("more than %d integers are allowed, and to compare a long list with each of them takes too long", maxIntegers), "use minimum and maximum, or texts")
	}
	if f := s["format"]; f != nil && f != "password" && f != "int32" && f != "int64" {
		return refuse(list, "the schema has both a format and fixed values", "remove the format")
	}
	seen := map[string]bool{}
	for _, v := range list.items {
		value := v.json()
		switch i, whole := integer(v); {
		case typeOf(v) != kind:
			return refuse(v, "the values are of more than one type", "make them all texts, or all integers")
		case whole && (i > maxExact || i < -maxExact):
			return refuse(v, "a fixed value of more than 53 bits is rounded on its way to Go", "use texts")
		case whole:
			value = strconv.FormatInt(i, 10)
		case kind == typeString && strings.ContainsFunc(v.text, func(c rune) bool { return c == '"' || c == '`' || unicode.IsControl(c) }):
			return refuse(v, "rdk makes no constant in Go of a text with quotes or control characters", "use pattern")
		}
		if seen[value] {
			return refuse(v, fmt.Sprintf("the value %s is there twice", value), "remove one of them")
		}
		seen[value] = true
	}
	return true
}

// maxExact is the largest integer that a float64 holds, like each one below it.
const maxExact = 1 << 53

func formatsOf(t string) string {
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

func (r *reader) object(n *node, s Object) bool {
	properties, more := n.get("properties"), n.get("additionalProperties")
	if properties != nil && !properties.is(mapNode) {
		r.reportShape(properties, "properties has to be a mapping")
		return false
	}
	closed := more.is(boolNode) && !more.truth
	if closed {
		s["additionalProperties"] = false
	}
	if len(properties.keys()) == 0 && !closed {
		s["additionalProperties"] = Object{}
		if more.is(mapNode) {
			inner := r.schema(more)
			if inner == nil {
				return false
			}
			s["additionalProperties"] = inner
		}
	} else if more.is(mapNode) && len(more.items) > 0 {
		r.reportOnce(more, RuleUnsupported, "rdk makes no type for an object that has both fields of its own and others with a schema", "put the others in a field, such as extra, that has only additionalProperties")
		return false
	}
	m := &merge{r: r, required: map[string]*node{}}
	ok := properties == nil || m.addProperties(properties)
	if required := n.get("required"); required != nil {
		if !required.is(listNode) {
			r.reportShape(required, "required has to be a list of names")
			return false
		}
		m.addRequired(required)
	}
	return m.finish(s) && ok
}

func (m *merge) addRequired(list *node) {
	for _, name := range list.items {
		if _, there := m.required[name.text]; !there {
			m.order = append(m.order, name.text)
			m.required[name.text] = name
		}
	}
}

// keywords reads the limits of a value. What they mean is for the check to know, and that
// they are of the right form is in the specification's own schema.
func (r *reader) keywords(n *node, s Object) bool {
	before := len(r.found)
	for _, item := range n.items {
		switch item.key {
		case "minLength", "maxLength", "minItems", "maxItems", "minProperties", "maxProperties":
			if i, ok := integer(item); !ok || i < 0 || i > math.MaxInt32 {
				r.reportShape(item, item.key+" has to be a whole number from 0 to 2147483647")
			}
			s[item.key] = item.value()
		case "pattern":
			if _, err := regexp.Compile(item.text); err != nil || !item.is(stringNode) {
				r.reportOnce(item, RuleUnsupported, "rdk cannot check this pattern: Go's regular expressions have no lookahead, no references back, and no more than 1000 repeats", "write it without those")
			}
			s[item.key] = item.text
		case "uniqueItems":
			if r.flag(n, item.key, false) {
				s[item.key] = true
			}
		case "minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf":
			if !r.v31 && item.is(boolNode) && strings.HasPrefix(item.key, "exclusive") {
				continue // 3.0 has a boolean here, which is read with the limit itself
			}
			key := item.key
			if exclusive := map[string]string{"minimum": "exclusiveMinimum", "maximum": "exclusiveMaximum"}[key]; !r.v31 && exclusive != "" && r.flag(n, exclusive, false) {
				key = exclusive
			}
			s[key] = item.value()
		}
	}
	return len(r.found) == before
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
