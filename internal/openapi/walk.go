package openapi

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const (
	functionKey  = "x-rdk-function"
	authKey      = "x-rdk-auth"
	poolKey      = "x-rdk-user-pool"
	requestsKey  = "x-rdk-requests-per-second"
	burstKey     = "x-rdk-burst"
	dataKey      = "x-rdk-data-classification"
	reasonKey    = "x-rdk-classification-reason"
	loweredKey   = "x-rdk-classification-lowered-from"
	anyMethodKey = "x-amazon-apigateway-any-method"
)

// methods are the fields of a path item that are operations, and their methods in a route.
var methods = map[string]string{
	"get": "GET", "put": "PUT", "post": "POST", "delete": "DELETE",
	"options": "OPTIONS", "head": "HEAD", "patch": "PATCH", anyMethodKey: AnyMethod,
}

// fieldKind says what the keys of a mapping are.
type fieldKind int

const (
	objectFields fieldKind = iota // fields of OpenAPI's, and extensions
	nameFields                    // names that the author chose, such as those of schemas
	statusFields                  // of responses, or extensions
	linkNames                     // names of links
	linkFields                    // fields of a link
)

// nameMaps are the fields whose keys are names, where one that begins with x- is no
// extension.
var nameMaps = map[string]bool{
	"properties": true, "patternProperties": true, "$defs": true, "dependentSchemas": true,
	"schemas": true, "parameters": true, "headers": true, "requestBodies": true, "securitySchemes": true,
	"callbacks": true, "pathItems": true, "webhooks": true, "content": true,
	"encoding": true, "variables": true, "mapping": true, "scopes": true, "examples": true,
	"dependentRequired": true,
}

// data are the fields that hold values of the API's, not OpenAPI. So does a list named
// examples; a mapping of that name has objects of OpenAPI's, with a value in each.
var data = map[string]bool{"example": true, "value": true, "default": true, "enum": true, "const": true, "security": true}

// part is what one field of a mapping is.
type part struct {
	extension bool      // of the author's, or of a tool's
	data      bool      // a value of the API's
	kind      fieldKind // otherwise, what the keys in it are
}

// partOf says what item is, in the mapping n whose keys are of the kind.
func (r *reader) partOf(n, item *node, kind fieldKind) part {
	switch {
	case kind == nameFields:
		return part{kind: objectFields}
	case kind == linkNames:
		return part{kind: linkFields}
	case strings.HasPrefix(strings.ToLower(item.key), "x-"):
		return part{extension: true}
	case kind == statusFields:
		return part{kind: objectFields}
	case kind == linkFields && (item.key == "parameters" || item.key == "requestBody"):
		return part{data: true}
	case data[item.key] || item.key == "examples" && item.kind == listNode:
		return part{data: true}
	case item.key == "responses" && n != r.root.get("components"):
		return part{kind: statusFields}
	case item.key == "links":
		return part{kind: linkNames}
	case nameMaps[item.key] || item.key == "responses":
		return part{kind: nameFields}
	}
	return part{kind: objectFields}
}

// walk checks what does not depend on whether a call uses it: extensions and references.
func (r *reader) walk(n *node, kind fieldKind) {
	if n.is(listNode) {
		for _, item := range n.items {
			r.walk(item, objectFields)
		}
		return
	}
	if !n.is(mapNode) {
		return
	}
	if ref := n.get("$ref"); ref != nil && (kind == objectFields || kind == linkFields) {
		r.checkRef(n, ref)
	}
	for _, item := range n.items {
		switch p := r.partOf(n, item, kind); {
		case p.extension:
			r.checkExtension(n, item)
			if item.key == anyMethodKey {
				r.walk(item, objectFields)
			}
		case !p.data:
			r.walk(item, p.kind)
		}
	}
}

func (r *reader) checkExtension(owner, ext *node) {
	if r.published {
		return // it means nothing to rdk there
	}
	name := strings.ToLower(ext.key)
	if r.files != nil {
		r.checkFileExtension(ext)
		return
	}
	switch {
	case strings.HasPrefix(name, "x-rdk"):
		switch ext.key {
		case functionKey:
			if owner != r.root && !r.isPathItem(owner) && !(r.isPathItem(owner.parent) && methods[owner.key] != "") {
				r.report(ext, RuleExtension, functionKey+" does nothing here", "put it at the top of the document, in a path, or in an operation")
			}
		case authKey:
			if !r.isScheme(owner) {
				r.report(ext, RuleExtension, authKey+" does nothing here", "put it in a security scheme, in components.securitySchemes")
				return
			}
			// A token scheme has to say whose, and an open one why, also one that no call uses.
			switch r.authCheck(ext) {
			case AuthToken:
				r.poolOf(owner)
			case AuthOpen:
				r.open(owner)
			}
		case poolKey:
			if check := owner.get(authKey); !r.isScheme(owner) || !check.is(stringNode) || check.text != string(AuthToken) {
				r.report(ext, RuleExtension, poolKey+" does nothing here", "put it beside "+authKey+": token, in a security scheme in components.securitySchemes")
			}
		case requestsKey, burstKey:
			if !r.isScheme(owner) || owner.textOf(authKey) != string(AuthOpen) {
				r.report(ext, RuleExtension, ext.key+" does nothing here", "put it beside "+authKey+": open, in a security scheme in components.securitySchemes; every other call shares the API's own limit")
			}
		case dataKey, reasonKey, loweredKey:
			if isSchemaPlace(owner) {
				r.checkClassified(ext)
			} else if !r.isPathItem(owner.parent) || methods[owner.key] == "" {
				r.report(ext, RuleExtension, ext.key+" does nothing here", "put it in an operation, as each call says for itself which data it carries, or in a schema")
			}
		default:
			near := slices.MinFunc([]string{functionKey, authKey, poolKey, requestsKey, burstKey, dataKey, reasonKey, loweredKey}, func(a, b string) int { return distance(name, a) - distance(name, b) })
			r.report(ext, RuleExtension, fmt.Sprintf("rdk has no field %q", ext.key), "did you mean "+near+"?")
		}
	case strings.HasPrefix(name, "x-go-"), strings.HasPrefix(name, "x-oapi-codegen-"):
		// Other tools take the names and types of Go from these, so whoever writes one
		// expects something of it.
		r.report(ext, RuleExtension, fmt.Sprintf("rdk does not follow %s: it chooses the names and types in Go itself", ext.key), "remove it")
	case strings.HasPrefix(name, "x-amazon-"):
		// AWS would act on these if it ever read the document. One of them,
		// x-amazon-apigateway-auth, can even open a call to anyone.
		if ext.key == anyMethodKey && r.isPathItem(owner) {
			return
		}
		hint := "remove it: rdk sets up the API itself, from the rest of the document"
		if name == anyMethodKey {
			hint = "write it in small letters, in a path"
		}
		r.report(ext, RuleExtension, fmt.Sprintf("rdk does not follow %s here", ext.key), hint)
	}
}

// isScheme reports whether n is a security scheme. One that is a $ref is not: what is beside
// the $ref would not count.
func (r *reader) isScheme(n *node) bool {
	schemes := r.root.get("components").get("securitySchemes")
	return schemes != nil && n.parent == schemes && n.get("$ref") == nil
}

func (r *reader) isPathItem(n *node) bool {
	if n == nil || n.parent == nil {
		return false
	}
	paths, shared := r.root.get("paths"), r.root.get("components").get("pathItems")
	return paths != nil && n.parent == paths && strings.HasPrefix(n.key, "/") || shared != nil && n.parent == shared
}

// notes are the fields that say something to people only.
var notes = map[string]bool{
	"title": true, "summary": true, "description": true, "example": true, "examples": true,
	"deprecated": true, "externalDocs": true, "$comment": true,
}

// checkRef checks one $ref: that it stays in the document, that something is there, and
// that nothing beside it is lost.
func (r *reader) checkRef(owner, ref *node) {
	if ref.kind != stringNode {
		r.reportShape(ref, "$ref has to be text")
		return
	}
	if r.files != nil {
		r.checkFileRef(ref)
	} else if !strings.HasPrefix(ref.text, "#") {
		if to := r.outside(owner, ref); to.file == "" {
			r.report(ref, RuleReference, to.summary, to.hint)
		}
		return // one that is right is there only if bundle found something else
	} else if _, ok := r.target(ref); !ok {
		r.report(ref, RuleReference, fmt.Sprintf("there is nothing at %q", ref.text), "correct the $ref, or add the part to components")
	}
	for _, item := range owner.items {
		// 3.0 says that whatever is beside a $ref is ignored. 3.1 allows it, in schemas.
		if item == ref || strings.HasPrefix(item.key, "x-") || r.v31 && notes[item.key] || item.key == versionKey && r.isFile(owner) {
			continue
		}
		r.report(item, RuleUnsupported, fmt.Sprintf("%q is beside a $ref, where it does not count", item.key), "remove it, or put it in the part that $ref names")
	}
}

var unescape = strings.NewReplacer("~1", "/", "~0", "~")

// target is what a $ref names.
func (r *reader) target(ref *node) (*node, bool) {
	if !ref.is(stringNode) {
		return nil, false
	}
	root := r.root
	if r.files != nil {
		root = ref.top()
		if ref.text == "#" {
			return root, true
		}
		if !strings.HasPrefix(ref.text, "#") {
			return r.fileNamed(ref.text)
		}
	}
	rest, ok := strings.CutPrefix(ref.text, "#/")
	if !ok {
		return nil, false
	}
	tokens := strings.Split(rest, "/")
	for i, t := range tokens {
		tokens[i] = unescape.Replace(decodePercent(t))
	}
	return root.at(tokens)
}

var percent = regexp.MustCompile(`%[0-9A-Fa-f]{2}`)

func decodePercent(s string) string {
	return percent.ReplaceAllStringFunc(s, func(hex string) string {
		var b byte
		_, _ = fmt.Sscanf(hex[1:], "%02x", &b)
		return string([]byte{b})
	})
}

// resolve follows a $ref, and any that it leads to. It returns nil if it leads nowhere,
// which walk has reported.
func (r *reader) resolve(n *node) *node {
	var seen []*node
	for n.is(mapNode) && n.get("$ref") != nil {
		if slices.Contains(seen, n) {
			r.report(n, RuleReference, "this $ref leads back to itself", "write the part out")
			return nil
		}
		seen = append(seen, n)
		next, ok := r.target(n.get("$ref"))
		if !ok {
			return nil
		}
		n = next
	}
	return n
}

// distance is how many letters have to change to make b of a.
func distance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range len(a) {
		before := row[0]
		row[0] = i + 1
		for j := range len(b) {
			cost := 1
			if a[i] == b[j] {
				cost = 0
			}
			before, row[j+1] = row[j+1], min(row[j+1]+1, row[j]+1, before+cost)
		}
	}
	return row[len(b)]
}
