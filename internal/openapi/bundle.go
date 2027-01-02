package openapi

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"math/big"
	pathpkg "path"
	"regexp"
	"slices"
	"strings"
)

// A document can use the schemas that have files of their own (DD-89): a $ref names the file. Before anything else reads the
// document, each such schema is copied into components.schemas, with those that it uses itself, and every $ref then
// leads there. So the rest of this package has one document, which is also what the API publishes. A copied node knows the
// one that it is from, for the errors.

// schemasDir is where those files are. It is schema.SchemasDir, which this package does not import.
const schemasDir = "schemas"

// source is where n is written: n itself, or what it is a copy of.
func (n *node) source() *node {
	if n != nil && n.origin != nil {
		return n.origin
	}
	return n
}

// refTo is what a $ref leads to when that is not in the document.
type refTo struct {
	file          string // the schema's file in the repository, or "" if the $ref is wrong
	summary, hint string // what is wrong
}

// outside reads a $ref that leads out of the document.
func (r *reader) outside(owner, ref *node) refTo {
	out := refTo{summary: fmt.Sprintf("$ref leads out of the document, to %q", ref.text),
		hint: "copy the part into components, and write $ref: '#/components/…'"}
	if r.published {
		return out
	}
	out.hint += ". Only a schema can be in another file, in the project's own " + schemasDir + "/"
	text, place, _ := strings.Cut(ref.text, "#")
	file := pathpkg.Join(pathpkg.Dir(r.file), text)
	if strings.HasPrefix(text, "/") || strings.Contains(text, ":") || pathpkg.Dir(file) != schemasDir {
		return out
	}
	switch _, there := r.shared[file]; {
	case !isSchemaPlace(owner):
		return refTo{summary: fmt.Sprintf("%q is a schema, and something else has to be here", ref.text), hint: "write the part out, and name the schema in its field schema"}
	case !there:
		hint := "add the file, or correct the $ref"
		for _, name := range slices.Sorted(maps.Keys(r.shared)) {
			if schemaName(name) == schemaName(file) || distance(pathpkg.Base(name), pathpkg.Base(file)) <= 2 {
				hint = fmt.Sprintf("did you mean %s?", strings.TrimSuffix(text, pathpkg.Base(text))+pathpkg.Base(name))
				break
			}
		}
		return refTo{summary: fmt.Sprintf("there is no schema in a file %q", file), hint: hint}
	case strings.Contains(ref.text, "#"):
		if place == "" {
			return refTo{file: file}
		}
		return refTo{summary: fmt.Sprintf("%q is a part of a schema's file", ref.text), hint: "give the part a file of its own in " + schemasDir + "/, and name that"}
	}
	return refTo{file: file}
}

// schemaFields are the fields that have a schema in them, and schemaMaps and schemaLists those that have several.
var (
	schemaFields = map[string]bool{"schema": true, "items": true, "additionalProperties": true, "not": true, "contains": true, "propertyNames": true,
		"if": true, "then": true, "else": true, "unevaluatedItems": true, "unevaluatedProperties": true}
	schemaMaps  = map[string]bool{"properties": true, "patternProperties": true, "$defs": true, "dependentSchemas": true}
	schemaLists = map[string]bool{"allOf": true, "oneOf": true, "anyOf": true, "prefixItems": true}
)

// isSchemaPlace reports whether a schema has to be at n, which is no value of the API's.
func isSchemaPlace(n *node) bool {
	in := n.parent
	switch {
	case in == nil:
		return false
	case in.kind == listNode:
		return schemaLists[in.key]
	case in.parent != nil && in.parent.key == "components" && in.parent.parent != nil && in.parent.parent.parent == nil:
		return in.key == "schemas" // and not a response that is called schema
	}
	return schemaMaps[in.key] || schemaFields[n.key]
}

// eachRef calls f for each $ref in n, whose keys are of the kind, that is one of OpenAPI's.
func (r *reader) eachRef(n *node, kind fieldKind, f func(owner, ref *node)) {
	if n.is(listNode) {
		for _, item := range n.items {
			r.eachRef(item, objectFields, f)
		}
	}
	if !n.is(mapNode) {
		return
	}
	if ref := n.get("$ref"); ref.is(stringNode) && kind != nameFields && kind != linkNames {
		f(n, ref)
	}
	for _, item := range n.items {
		if p := r.partOf(n, item, kind); !p.data && (!p.extension || item.key == anyMethodKey) {
			r.eachRef(item, p.kind, f)
		}
	}
}

// bundle copies the schemas that the document names into it. What is wrong with a $ref, walk says.
func (r *reader) bundle() {
	if r.published {
		return
	}
	c := newCopier(r, func(file string) string { return componentRef + componentOf(file) })
	var inside []*node
	r.eachRef(r.root, objectFields, func(owner, ref *node) {
		if strings.HasPrefix(ref.text, "#") {
			inside = append(inside, ref)
			return
		}
		if to := r.outside(owner, ref); to.file != "" {
			c.refs = append(c.refs, ref)
			c.use(to.file)
		}
	})
	if len(c.refs) == 0 || c.failed {
		return
	}

	parts := r.root.get("components")
	if parts == nil {
		parts = &node{kind: mapNode}
		_ = r.root.addField("components", r.root.line, parts) // there is none
	}
	if parts.is(mapNode) && parts.get("schemas") == nil {
		_ = parts.addField("schemas", parts.line, &node{kind: mapNode})
	}
	schemas := parts.get("schemas")
	if !schemas.is(mapNode) {
		return // which structure says
	}
	own := map[string]bool{}
	for _, item := range schemas.items {
		own[item.key] = true
	}
	for _, name := range slices.Sorted(maps.Keys(c.names)) {
		file := c.names[name]
		switch given := schemas.get(name); {
		case given == nil:
		case slices.Contains(c.refs, given.get("$ref")) && r.outside(given, given.get("$ref")).file == file:
			// The document has given the schema its own name there.
			for _, item := range given.items {
				if item.key != "$ref" {
					r.report(item, RuleReference, fmt.Sprintf("%q is beside the $ref to %s, and is lost: the document gets the schema itself here", item.key, file), "remove it, or change it in "+file)
				}
			}
			schemas.remove(name)
		default:
			r.report(given, RuleName, fmt.Sprintf("the schema in %s gets the name %s here, as the API uses it, and the document has another with that name", file, name),
				"give this one another name; or, if the two are the same, remove this one and use the $ref to the file")
			c.failed = true
			continue
		}
		r.sharedNames[name] = schemaName(file)
		c.add(schemas, name, c.copy(r.shared[file].root, file))
	}
	for i := 0; i < len(c.parts) && !c.failed; i++ { // one can use another, which is then added here
		p := c.parts[i]
		if given := schemas.get(p.name); given != nil {
			r.report(given, RuleName, fmt.Sprintf("a part of %s gets the name %s here, and the document has another with that name", p.file, p.name), "give this one another name")
			c.failed = true
			continue
		}
		c.add(schemas, p.name, c.copy(p.root, p.file))
	}
	for _, ref := range inside {
		name, _, _ := strings.Cut(strings.TrimPrefix(ref.text, componentRef), "/")
		if strings.HasPrefix(ref.text, componentRef) && c.added[name] && !own[name] {
			r.report(ref, RuleReference, fmt.Sprintf("there is nothing at %q in this file", ref.text), "rdk puts a schema there only in what the API publishes: name its file in "+schemasDir+"/ with the $ref")
		}
	}
	for _, ref := range c.refs {
		ref.text = componentRef + componentOf(r.outside(ref.parent, ref).file)
	}
	r.sharedFiles = slices.Sorted(maps.Values(c.names))
}

const componentRef = "#/components/schemas/"

// componentOf is the name that the schema in a file has in a document: that of its type in Go.
func componentOf(file string) string { return GoName(schemaName(file)) }

// remove takes a field out of a mapping.
func (n *node) remove(key string) {
	delete(n.fields, key)
	n.items = slices.DeleteFunc(n.items, func(item *node) bool { return item.key == key })
}

// copier copies the files of schemas.
type copier struct {
	r      *reader
	place  func(file string) string // where the copy of a file is, for a $ref
	refs   []*node                  // those in the document that lead to a file
	files  map[string]*node         // the ones in use
	names  map[string]string
	parts  []copiedPart
	added  map[string]bool // the names that the copies have
	failed bool
}

func newCopier(r *reader, place func(string) string) *copier {
	return &copier{r: r, place: place, files: map[string]*node{}, names: map[string]string{}, added: map[string]bool{}}
}

// copiedPart is a part of a file that a $ref in it names. OpenAPI 3.0 has no $defs, so there it is a schema of its own.
type copiedPart struct {
	name, file string
	root       *node
}

// part is the name of a part of a file in a document of OpenAPI 3.0.
func (c *copier) part(file, place string, root *node) string {
	name := componentOf(file) + "." + notInName.ReplaceAllString(strings.TrimPrefix(strings.TrimPrefix(place, "/$defs"), "/"), ".")
	same := func(p copiedPart) bool { return p.root == root }
	if !slices.ContainsFunc(c.parts, same) {
		c.parts = append(c.parts, copiedPart{name, file, root})
	}
	return c.parts[slices.IndexFunc(c.parts, same)].name
}

var notInName = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// add puts a copy in the document.
func (c *copier) add(schemas *node, name string, copied *node) {
	_ = schemas.addField(name, schemas.line, copied) // the name is free
	c.added[name] = true
}

// use notes that the document needs a file, and what that needs.
func (c *copier) use(file string) {
	if c.files[file] != nil {
		return
	}
	root := c.r.shared[file].root
	c.files[file], c.names[componentOf(file)] = root, file
	c.r.eachRef(root, objectFields, func(_, ref *node) {
		if name, _, _ := strings.Cut(strings.TrimPrefix(ref.text, "./"), "#"); name != "" {
			if next := pathpkg.Join(pathpkg.Dir(file), name); c.r.shared[next].root != nil {
				c.use(next)
			}
		}
	})
}

// made is a new value in the place of from.
func made(from *node, kind nodeKind, text string) *node {
	return &node{kind: kind, text: text, line: from.line, origin: from.source()}
}

// set puts a field in a copy, in place of one that is there.
func set(n *node, key string, v *node) {
	n.remove(key)
	_ = n.addField(key, v.line, v) // it is not there now
}

// raw is a copy of a value as it is.
func (c *copier) raw(n *node) *node {
	out := &node{kind: n.kind, text: n.text, truth: n.truth, line: n.line, origin: n.source()}
	for _, item := range n.items {
		if n.kind == listNode {
			out.addItem(c.raw(item))
		} else {
			_ = out.addField(item.key, item.line, c.raw(item)) // it was there once
		}
	}
	return out
}

// copy is a schema of a file, as the document's version of OpenAPI has it.
func (c *copier) copy(n *node, file string) *node {
	if !n.is(mapNode) {
		if n.is(boolNode) && n.truth && !c.r.v31 {
			return made(n, mapNode, "") // 3.0 has true only for additionalProperties
		}
		return c.raw(n)
	}
	if ref := n.get("$ref"); ref != nil {
		return c.ref(n, ref, file)
	}
	out := made(n, mapNode, "")
	for _, item := range n.items {
		var v *node
		switch {
		case item.key == versionKey && n.parent == nil:
			continue
		case schemaMaps[item.key] && item.is(mapNode):
			if item.key == "$defs" && !c.r.v31 {
				continue // each that is used is a schema of its own
			}
			v = made(item, mapNode, "")
			for _, one := range item.items {
				_ = v.addField(one.key, one.line, c.copy(one, file))
			}
		case schemaLists[item.key] && item.is(listNode):
			v = made(item, listNode, "")
			for _, one := range item.items {
				v.addItem(c.copy(one, file))
			}
		case schemaFields[item.key] && (item.key != "additionalProperties" || item.is(mapNode)):
			v = c.copy(item, file)
		default:
			v = c.raw(item)
		}
		_ = out.addField(item.key, item.line, v)
	}
	if !c.r.v31 {
		return c.as30(n, out)
	}
	return out
}

// ref is a copy of a schema that is a $ref.
func (c *copier) ref(n, ref *node, file string) *node {
	to, place, _ := strings.Cut(strings.TrimPrefix(ref.text, "./"), "#")
	if to != "" {
		file = pathpkg.Join(pathpkg.Dir(file), to)
	}
	out := made(n, mapNode, "")
	lead := made(ref, stringNode, c.place(file))
	if place != "" && !c.r.v31 {
		target, ok := (&reader{files: map[string]*node{}}).target(ref)
		if !ok {
			return out // the files have been checked
		}
		lead.text = componentRef + c.part(file, place, target)
	} else {
		lead.text += place
	}
	_ = out.addField("$ref", ref.line, lead)
	var beside []*node
	for _, item := range n.items {
		if item != ref && item.key != versionKey && (c.r.v31 || item.key != "$comment") {
			beside = append(beside, item)
		}
	}
	if len(beside) > 0 && !c.r.v31 { // 3.0 ignores what is beside a $ref
		out = made(n, mapNode, "")
		c.wrapped(out, lead)
	}
	for _, item := range beside {
		set(out, item.key, c.raw(item))
	}
	if !c.r.v31 {
		firstExample(out)
	}
	return out
}

// lintIgnoreKey is how a document accepts a finding of the code check.
const lintIgnoreKey = "x-lint-ignore"

// wrapped makes out an allOf with only a $ref, which is how 3.0 says more beside one. Only rdk wrote it, so the code check is
// not to say that it is needless.
func (c *copier) wrapped(out, lead *node) {
	only := made(lead, mapNode, "")
	_ = only.addField("$ref", lead.line, lead)
	list := made(lead, listNode, "")
	list.addItem(only)
	set(out, "allOf", list)
	c.ignore(out, "no-unnecessary-combinator")
}

func (c *copier) ignore(n *node, rule string) {
	list := made(n, listNode, "")
	if given := n.get(lintIgnoreKey); given.is(stringNode) {
		list.addItem(made(given, stringNode, given.text))
	} else if given.is(listNode) {
		for _, item := range given.items {
			list.addItem(c.raw(item))
		}
	}
	list.addItem(made(n, stringNode, rule))
	set(n, lintIgnoreKey, list)
}

// firstExample writes the list of examples of 3.1 as the one that 3.0 has.
func firstExample(n *node) {
	if all := n.get("examples"); all != nil {
		n.remove("examples")
		if n.get("example") == nil && len(all.items) > 0 {
			set(n, "example", all.items[0])
		}
	}
}

// as30 writes a schema in the words of OpenAPI 3.0. What is in it has been through this already, and from is where it is in
// the file.
func (c *copier) as30(from, n *node) *node {
	n.remove("$comment")
	firstExample(n)
	null := func() {
		v := made(from, boolNode, "")
		v.truth = true
		set(n, "nullable", v)
	}
	if t := n.get("type"); t.is(listNode) {
		for _, one := range t.items {
			if one.text == "null" {
				null()
			} else {
				set(n, "type", made(t, stringNode, one.text))
			}
		}
	}
	if v := n.get("const"); v != nil {
		n.remove("const")
		list := made(v, listNode, "")
		list.addItem(v)
		set(n, "enum", list)
	}
	if list := n.get("enum"); list.is(listNode) && n.get("type") == nil {
		for _, v := range list.items {
			if v.is(nullNode) {
				null()
			} else {
				set(n, "type", made(list, stringNode, string(typeOf(v))))
			}
		}
	}
	for _, pair := range [][2]string{{"minimum", "exclusiveMinimum"}, {"maximum", "exclusiveMaximum"}} {
		limit, exclusive := pair[0], pair[1]
		v := n.get(exclusive)
		if !v.is(numberNode) {
			continue
		}
		n.remove(exclusive)
		if given := n.get(limit); given != nil && compared(given, v) == map[string]int{"minimum": 1, "maximum": -1}[limit] {
			continue // the other one is the narrower
		}
		set(n, limit, v)
		is := made(v, boolNode, "")
		is.truth = true
		set(n, exclusive, is)
	}
	for _, key := range []string{"oneOf", "anyOf"} {
		if list := n.get(key); list.is(listNode) {
			c.choice30(from, n, key, list, null)
		}
	}
	return n
}

// choice30 writes a choice with null, and one of fixed values, as 3.0 has them.
func (c *copier) choice30(from, n *node, key string, list *node, null func()) {
	var rest []*node
	hasNull := false
	for i, one := range list.items {
		if isNull(from.get(key).items[i]) {
			hasNull = true
			continue
		}
		rest = append(rest, one)
	}
	fixed := len(rest) > 0 && !slices.ContainsFunc(from.get(key).items, func(one *node) bool { return !isNull(one) && one.get("const") == nil })
	if fixed {
		values := made(list, listNode, "")
		for _, one := range rest {
			values.addItem(one.get("enum").items[0]) // which as30 made of its const
			set(n, "type", one.get("type"))
		}
		if hasNull {
			null()
			values.addItem(made(list, nullNode, ""))
		}
		n.remove(key)
		set(n, "enum", values)
		return
	}
	if !hasNull || len(rest) != 1 {
		return
	}
	n.remove(key)
	if lead := rest[0].get("$ref"); lead != nil {
		c.wrapped(n, lead)
	} else {
		for _, item := range slices.Clone(rest[0].items) {
			if n.get(item.key) == nil {
				set(n, item.key, item)
			}
		}
		if values := n.get("enum"); values.is(listNode) && !slices.ContainsFunc(values.items, func(v *node) bool { return v.is(nullNode) }) {
			values.addItem(made(values, nullNode, ""))
		}
	}
	null()
}

// compared is -1, 0 or 1, as the first number is less than the second, the same or more. Two whole numbers can be different and
// the same float64, so those are compared as they are written. A number that a float64 has no place for is not, as it could
// take all memory.
func compared(a, b *node) int {
	x, _ := json.Number(a.text).Float64()
	y, _ := json.Number(b.text).Float64()
	if x == y && x != 0 && !math.IsInf(x, 0) {
		exactX, okX := new(big.Rat).SetString(a.text)
		exactY, okY := new(big.Rat).SetString(b.text)
		if okX && okY {
			return exactX.Cmp(exactY)
		}
	}
	return cmp.Compare(x, y)
}

// sharedFile is a schema's own file, for a document that can name it.
type sharedFile struct {
	raw  []byte
	root *node
}

// ParseWith is Parse for a document that can use the schemas in files, which ReadSchemas has found nothing wrong with.
func ParseWith(raw []byte, file string, files []SchemaFile) (*Document, error) {
	shared := map[string]sharedFile{}
	for _, f := range files {
		root, err := readNodes(f.Raw, f.Path)
		if err != nil {
			return nil, syntaxProblem(err, f.Path)
		}
		root.file = f.Path
		shared[f.Path] = sharedFile{f.Raw, root}
	}
	return parse(raw, file, false, shared)
}

// Lint is a copy of a document with the schemas that it uses, for the code check, which finds only some mistakes in a file
// that a $ref names. It has the document's x- keys.
type Lint struct {
	Copy []byte
	// Places has first a line for each file that the copy is made of: sha256, its SHA-256 and its path. Then it has a line for each
	// line of the copy: the file and the line that it is from. There is no = in it: after a path with "api" in it, a = and a
	// hash look like a secret to the code check for those.
	Places []byte
}

func (r *reader) lint(raw []byte) *Lint {
	var places []byte
	sum := func(raw []byte, file string) {
		places = fmt.Appendf(places, "sha256 %x %s\n", sha256.Sum256(raw), file)
	}
	sum(raw, r.file)
	for _, file := range r.sharedFiles {
		sum(r.shared[file].raw, file)
	}
	var text bytes.Buffer
	line := func(n *node, indent int, s string) {
		from := n.source()
		places = fmt.Appendf(places, "%s:%d\n", cmp.Or(from.top().file, r.file), max(from.line, 1))
		text.WriteString(strings.Repeat("  ", indent) + s + "\n")
	}
	var write func(n *node, indent int, before, after string)
	write = func(n *node, indent int, before, after string) {
		open, end := "{", "}"
		if n.kind == listNode {
			open, end = "[", "]"
		}
		if len(n.items) == 0 {
			line(n, indent, before+plainJSON(n.value())+after)
			return
		}
		line(n, indent, before+open)
		for i, item := range n.items {
			name, comma := "", ","
			if n.kind == mapNode {
				name = plainJSON(item.key) + ": "
			}
			if i == len(n.items)-1 {
				comma = ""
			}
			write(item, indent+1, name, comma)
		}
		line(n, indent, end+after)
	}
	write(r.root, 0, "", "")
	return &Lint{text.Bytes(), places}
}

// plainJSON is a value in JSON, with < and > as they are.
func plainJSON(v any) string {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return "null" // unreachable: see node.value
	}
	return strings.TrimSuffix(b.String(), "\n")
}
