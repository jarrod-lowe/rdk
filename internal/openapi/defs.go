package openapi

import (
	"encoding/json"
	"fmt"
	"maps"
	pathpkg "path"
	"slices"
	"strings"
)

// Bundled is schemas for another JSON file, which others read without the files that the schemas are from. They are JSON
// Schema 2020-12, with the fields in the order of the files.
type Bundled struct {
	// Schemas has each of the schemas by its name. One that something refers to, or that is used more than once, is only a $ref
	// here.
	Schemas map[string]json.RawMessage
	// Defs is for $defs at the top of that file, where every $ref leads: #/$defs/address, and for a part of a schema's file
	// #/$defs/address/$defs/line.
	Defs map[string]json.RawMessage
}

const defsRef = "#/$defs/"

// Bundle makes what a JSON file needs for the schemas that it uses, which are named once for each use. ReadSchemas has found
// nothing wrong with the files. The error is Problems.
func Bundle(files []SchemaFile, uses []string) (Bundled, error) {
	r := newReader("", nil, false)
	r.v31, r.shared = true, map[string]sharedFile{}
	of := map[string]string{}
	for _, f := range files {
		root, err := readNodes(f.Raw, f.Path)
		if err != nil {
			return Bundled{}, syntaxProblem(err, f.Path)
		}
		root.file = f.Path
		r.shared[f.Path], of[schemaName(f.Path)] = sharedFile{f.Raw, root}, f.Path
	}
	c := newCopier(r, func(file string) string { return defsRef + schemaName(file) })
	apart := map[string]bool{} // the names of those in Defs
	used := map[string]bool{}
	for _, name := range uses {
		file, there := of[name]
		if !there {
			return Bundled{}, fmt.Errorf("there is no schema %q", name)
		}
		apart[name] = used[name]
		used[name] = true
		c.use(file)
	}
	for _, file := range slices.Sorted(maps.Keys(c.files)) {
		r.eachRef(c.files[file], objectFields, func(_, ref *node) {
			to, place, _ := strings.Cut(strings.TrimPrefix(ref.text, "./"), "#")
			if to == "" {
				to = pathpkg.Base(file)
			}
			apart[schemaName(to)] = true
			if place == "" {
				return
			}
			// Only a schema is copied as one, with what it refers to.
			if target, ok := (&reader{files: map[string]*node{}}).target(ref); !ok || !isSchemaPlace(target) {
				r.report(ref, RuleReference, fmt.Sprintf("%q is in no place for a schema, so what uses this schema outside the project could not read it", ref.text), "put the part in $defs")
			}
		})
	}
	if len(r.found) > 0 {
		return Bundled{}, r.problems()
	}
	out := Bundled{map[string]json.RawMessage{}, map[string]json.RawMessage{}}
	for name := range apart {
		if apart[name] {
			out.Defs[name] = inOrder(c.copy(c.files[of[name]], of[name]))
		}
	}
	for name := range used {
		if apart[name] {
			out.Schemas[name] = json.RawMessage(plainJSON(map[string]string{"$ref": defsRef + name}))
		} else {
			out.Schemas[name] = inOrder(c.copy(c.files[of[name]], of[name]))
		}
	}
	return out, nil
}

// inOrder is n in JSON, with the fields in their order.
func inOrder(n *node) json.RawMessage {
	var parts []string
	for _, item := range n.items {
		text := string(inOrder(item))
		if n.kind == mapNode {
			text = plainJSON(item.key) + ":" + text
		}
		parts = append(parts, text)
	}
	switch n.kind {
	case mapNode:
		return json.RawMessage("{" + strings.Join(parts, ",") + "}")
	case listNode:
		return json.RawMessage("[" + strings.Join(parts, ",") + "]")
	}
	return json.RawMessage(plainJSON(n.value()))
}
