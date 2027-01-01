package openapi

import (
	"fmt"
	"maps"
	pathpkg "path"
	"slices"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// A schema can have a file of its own (DD-89), which a definition names and other such files refer to. The same reader
// reads it as the schemas of an OpenAPI document, so both have the same keywords, and the same types in Go.

// SchemaFile is one such file.
type SchemaFile struct {
	// Path is where it is in the repository, for the errors. The schema's name is that of the file, without what
	// follows the dot.
	Path string
	Raw  []byte
}

const (
	openAPISpecification = "the OpenAPI Specification"
	jsonSchema2020       = "JSON Schema 2020-12"

	versionKey = "$schema"
	// version2020 is the only version of JSON Schema that a file can be in.
	version2020 = "https://json-schema.org/draft/2020-12/schema"
)

// insteadInFile is instead, where a schema's own file needs another answer.
var insteadInFile = map[string]string{
	"$id":           "remove it: it changes what a $ref means. The schema's name is that of its file",
	versionKey:      "write it only at the top of the file",
	"nullable":      "write type: [string, 'null']",
	"readOnly":      "use a schema for each of the two",
	"writeOnly":     "use a schema for each of the two",
	"discriminator": "use a schema for each kind, or an object with a field for each",
}

// schemaName is the name of the schema in a file.
func schemaName(file string) string {
	return strings.TrimSuffix(pathpkg.Base(file), pathpkg.Ext(file))
}

// top is the top of the file that n is in.
func (n *node) top() *node {
	for n.parent != nil {
		n = n.parent
	}
	return n
}

// isFile reports whether n is the whole of a schema's own file.
func (r *reader) isFile(n *node) bool { return r.files != nil && n.parent == nil }

// specification is what the files have to follow.
func (r *reader) specification() string {
	if r.files != nil {
		return jsonSchema2020
	}
	return openAPISpecification
}

var metaschema = sync.OnceValue(func() *jsonschema.Schema {
	c := jsonschema.NewCompiler()
	c.UseLoader(noLoader{}) // the library has this one built in
	return c.MustCompile(version2020)
})

// ReadSchemas reads the files of a project's schemas, which can refer to each other. The Document has only Schemas,
// each with its file in its At. The error is always Problems, with everything that is wrong in all the files.
func ReadSchemas(files []SchemaFile) (*Document, error) {
	r := newReader("", nil, false)
	r.v31, r.files = true, map[string]*node{}
	var unread Problems
	for _, f := range files {
		root, err := readNodes(f.Raw, f.Path)
		if err != nil {
			p := syntaxProblem(err, f.Path)
			if strings.Contains(p[0].Hint, "API") || strings.Contains(p[0].Hint, "components") {
				p[0].Hint = "write it out in plain YAML, as one schema; a part that others share can have a file of its own, which $ref names"
			}
			unread = append(unread, p...)
			continue
		}
		root.file = f.Path
		r.files[schemaName(f.Path)] = root
	}
	if len(unread) > 0 { // a $ref to one of them would only repeat it
		return nil, unread.Sorted()
	}
	names := slices.Sorted(maps.Keys(r.files))
	for _, name := range names {
		r.checkFile(r.files[name])
	}
	for _, name := range names {
		if r.files[name].is(mapNode) {
			r.readNamed(name, r.files[name])
		}
	}
	r.checkRefCycles()
	if len(r.found) > 0 {
		return nil, r.problems()
	}
	return &Document{Schemas: r.schemas}, nil
}

// checkFile checks what does not depend on what the schema says.
func (r *reader) checkFile(n *node) {
	if !n.is(mapNode) {
		r.report(n, RuleStructure, "the file is not a schema", "it starts with "+versionKey+": "+version2020)
		return
	}
	if v := n.get(versionKey); v != nil && strings.TrimSuffix(v.text, "#") != version2020 {
		r.report(v, RuleStructure, "rdk reads JSON Schema of the version 2020-12 only", "write "+versionKey+": "+version2020)
		return
	}
	if d := n.get("description"); d == nil || d.is(stringNode) && strings.TrimSpace(d.text) == "" {
		r.report(n, RuleStructure, "the schema has no description", "add one at the top of the file, which says what the data is")
	}
	r.validate(metaschema(), n.value(), func(tokens []string) *node {
		at, _ := n.at(tokens)
		return at
	})
	r.walk(n, objectFields)
}

// checkFileExtension checks a key of rdk's, or one for another tool that chooses names in Go.
func (r *reader) checkFileExtension(ext *node) {
	switch name := strings.ToLower(ext.key); {
	case slices.Contains([]string{dataKey, reasonKey, loweredKey}, name):
		if owner := ext.parent; ext.key != name {
			r.report(ext, RuleExtension, fmt.Sprintf("rdk has no field %q in a schema", ext.key), "write "+name+", in small letters")
		} else if owner.parent == nil || isSchemaPlace(owner) {
			r.checkClassified(ext)
		} else {
			r.report(ext, RuleExtension, ext.key+" does nothing here", "put it in a schema, or in a field of one")
		}
	case strings.HasPrefix(name, "x-rdk"):
		r.report(ext, RuleExtension, fmt.Sprintf("rdk has no field %q in a schema", ext.key), "remove it")
	case strings.HasPrefix(name, "x-go-"), strings.HasPrefix(name, "x-oapi-codegen-"):
		r.report(ext, RuleExtension, fmt.Sprintf("rdk does not follow %s: it chooses the names and types in Go itself", ext.key), "remove it")
	}
}

// fileNamed is the file that a $ref names.
func (r *reader) fileNamed(ref string) (*node, bool) {
	ref = strings.TrimPrefix(ref, "./")
	n := r.files[schemaName(ref)]
	return n, n != nil && pathpkg.Base(n.file) == ref
}

// checkFileRef checks that a $ref in a schema's own file names another, or a place in the same one.
func (r *reader) checkFileRef(ref *node) {
	if _, ok := r.target(ref); ok {
		return
	}
	if strings.HasPrefix(ref.text, "#") {
		r.report(ref, RuleReference, fmt.Sprintf("there is nothing at %q", ref.text), "correct the $ref, or give the part a file of its own")
		return
	}
	file, place, _ := strings.Cut(strings.TrimPrefix(ref.text, "./"), "#")
	if _, whole := r.fileNamed(file); whole && place != "" {
		r.report(ref, RuleReference, fmt.Sprintf("%q is a part of another file", ref.text), "give the part a file of its own, and name that")
		return
	}
	if file == "" || strings.ContainsAny(file, "/:\\") {
		r.report(ref, RuleReference, fmt.Sprintf("$ref leads to %q, which is not one of the schemas", ref.text), "write the name of a file in the same directory, such as address.yaml")
		return
	}
	var names []string
	for _, n := range r.files {
		names = append(names, pathpkg.Base(n.file))
	}
	slices.Sort(names)
	hint := "add the file, or correct the $ref"
	if near := slices.MinFunc(names, func(a, b string) int { return distance(file, a) - distance(file, b) }); distance(file, near) <= 2 || schemaName(near) == schemaName(file) {
		hint = fmt.Sprintf("did you mean %s?", near)
	}
	r.report(ref, RuleReference, fmt.Sprintf("there is no schema in a file %q", file), hint)
}
