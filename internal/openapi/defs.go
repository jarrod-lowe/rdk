package openapi

import (
	"encoding/json"
	"fmt"
	"strings"
)

const defsRef = "#/$defs/"

// Bundle makes the $defs at the top of another JSON file, which others read without the files that the schemas are from: the
// named schemas and all that they refer to, by their names with the prefix before them. They are JSON Schema 2020-12, with the fields in the order of the files.
// Every $ref in them leads there too: #/$defs/address, and for a part of a schema's file #/$defs/address/$defs/line.
// ReadSchemas has found nothing wrong with the files. The error is Problems.
func Bundle(files []SchemaFile, names []string, prefix string) (map[string]json.RawMessage, error) {
	r := newReader("", nil, false)
	r.v31, r.shared = true, map[string]sharedFile{}
	of := map[string]string{}
	for _, f := range files {
		root, err := readNodes(f.Raw, f.Path)
		if err != nil {
			return nil, syntaxProblem(err, f.Path)
		}
		root.file = f.Path
		r.shared[f.Path], of[schemaName(f.Path)] = sharedFile{f.Raw, root}, f.Path
	}
	c := newCopier(r, func(file string) string { return defsRef + prefix + schemaName(file) })
	for _, name := range names {
		file, there := of[name]
		if !there {
			return nil, fmt.Errorf("there is no schema %q", name)
		}
		c.use(file)
	}
	out := map[string]json.RawMessage{}
	for file, root := range c.files {
		r.eachRef(root, objectFields, func(_, ref *node) {
			if _, place, _ := strings.Cut(ref.text, "#"); place == "" {
				return
			}
			// Only a schema is copied as one, with what it refers to.
			if target, ok := (&reader{files: map[string]*node{}}).target(ref); !ok || !isSchemaPlace(target) {
				r.report(ref, RuleReference, fmt.Sprintf("%q is in no place for a schema, so what uses this schema outside the project could not read it", ref.text), "put the part in $defs")
			}
		})
		out[prefix+schemaName(file)] = inOrder(c.copy(root, file))
	}
	if len(r.found) > 0 {
		return nil, r.problems()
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
