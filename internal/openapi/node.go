package openapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
)

// The limits of a document. They are far above any API that AWS can hold, and keep a
// hostile one from using up the memory or the stack.
const (
	maxBytes = 2 << 20
	maxDepth = 100
)

type nodeKind int

const (
	nullNode nodeKind = iota
	boolNode
	numberNode
	stringNode
	listNode
	mapNode
)

// node is a value of the document, which knows where it is. YAML and JSON both become
// this, so that nothing after it has to know which it was.
type node struct {
	kind   nodeKind
	line   int
	parent *node
	key    string // in the parent, if that is a mapping
	index  int    // in the parent, if that is a list
	file   string // of the top of a schema's own file, and empty for an OpenAPI document
	origin *node  // of a copy that bundle made: what it is a copy of

	text   string // of a string or a number, the latter as JSON writes it
	truth  bool
	items  []*node // of a list, and of a mapping in the document's order
	fields map[string]*node
}

// get is a mapping's value, or nil. It works on nil and on other kinds, so that a chain
// of them needs no checks: the structure is checked elsewhere.
func (n *node) get(key string) *node {
	if n == nil {
		return nil
	}
	return n.fields[key]
}

func (n *node) is(kind nodeKind) bool { return n != nil && n.kind == kind }

var plainKey = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$-]*$`)

// path is the place of n as a person reads it.
func (n *node) path() string {
	if n == nil || n.parent == nil {
		return ""
	}
	before := n.parent.path()
	switch {
	case n.parent.kind == listNode:
		return fmt.Sprintf("%s[%d]", before, n.index)
	case !plainKey.MatchString(n.key):
		return fmt.Sprintf("%s[%q]", before, n.key)
	case before == "":
		return n.key
	}
	return before + "." + n.key
}

// value is n as encoding/json gives it with UseNumber, which is what the JSON Schema
// library reads.
func (n *node) value() any {
	switch n.kind {
	case boolNode:
		return n.truth
	case numberNode:
		return json.Number(n.text)
	case stringNode:
		return n.text
	case listNode:
		out := make([]any, len(n.items))
		for i, item := range n.items {
			out[i] = item.value()
		}
		return out
	case mapNode:
		out := make(map[string]any, len(n.items))
		for _, item := range n.items {
			out[item.key] = item.value()
		}
		return out
	default:
		return nil
	}
}

// json is n in JSON.
func (n *node) json() string {
	b, err := json.Marshal(n.value())
	if err != nil {
		return "null" // unreachable: value has only what JSON has
	}
	return string(b)
}

func (n *node) addItem(item *node) {
	item.parent, item.index = n, len(n.items)
	n.items = append(n.items, item)
}

func (n *node) addField(key string, line int, item *node) error {
	if n.fields[key] != nil {
		return &syntaxError{line, fmt.Sprintf("the key %q is there twice in one mapping", key), "remove one of them"}
	}
	if n.fields == nil {
		n.fields = map[string]*node{}
	}
	item.parent, item.key, item.line = n, key, line
	n.fields[key] = item
	n.items = append(n.items, item)
	return nil
}

type syntaxError struct {
	line          int
	summary, hint string
}

func (e *syntaxError) Error() string { return e.summary }

func errTooDeep(line int) error {
	return &syntaxError{line, fmt.Sprintf("the document has more than %d levels", maxDepth), "move the inner parts to components, and refer to them with $ref"}
}

// isSaneNumber reports whether a number is one of JSON's, and can be held in a float64
// without becoming infinite or zero. To compute with others exactly takes a lot of memory.
func isSaneNumber(text string) bool {
	f, err := strconv.ParseFloat(text, 64)
	if err != nil || len(text) > 400 || !json.Valid([]byte(text)) {
		return false
	}
	digits, _, _ := strings.Cut(strings.ToLower(text), "e")
	return f != 0 || !strings.ContainsAny(digits, "123456789")
}

func errNumber(line int) error {
	return &syntaxError{line, "the document has a number that JSON does not have, or that is too large or too small", "write a plain number"}
}

// readNodes reads a YAML or JSON document.
func readNodes(raw []byte, file string) (*node, error) {
	if len(raw) > maxBytes {
		return nil, &syntaxError{0, fmt.Sprintf("the document is larger than %d MiB", maxBytes>>20), "split the API into several documents"}
	}
	// YAML's parser reads most JSON, but not all, and it is slower.
	if strings.HasSuffix(strings.ToLower(file), ".json") || json.Valid(raw) {
		return readJSON(raw)
	}
	return readYAML(raw)
}

func readJSON(raw []byte) (*node, error) {
	lineAt := func(offset int64) int {
		return 1 + bytes.Count(raw[:min(max(offset, 0), int64(len(raw)))], []byte("\n"))
	}
	var any json.RawMessage
	if err := json.Unmarshal(raw, &any); err != nil {
		line := 1
		var at *json.SyntaxError
		if errors.As(err, &at) {
			line = lineAt(at.Offset)
		}
		return nil, &syntaxError{line, "the file is not valid JSON: " + err.Error(), "correct the JSON; a name that does not end in .json is read as YAML"}
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	return readJSONValue(d, lineAt, 0)
}

func readJSONValue(d *json.Decoder, lineAt func(int64) int, depth int) (*node, error) {
	t, err := d.Token()
	line := lineAt(d.InputOffset())
	if err != nil {
		return nil, &syntaxError{line, "the file is not valid JSON: " + err.Error(), ""} // unreachable: it was read once
	}
	if depth > maxDepth {
		return nil, errTooDeep(line)
	}
	n := &node{line: line}
	switch t := t.(type) {
	case bool:
		n.kind, n.truth = boolNode, t
	case json.Number:
		n.kind, n.text = numberNode, t.String()
		if !isSaneNumber(n.text) {
			return nil, errNumber(line)
		}
	case string:
		n.kind, n.text = stringNode, t
	case json.Delim:
		n.kind = mapNode
		if t == '[' {
			n.kind = listNode
		}
		for d.More() {
			var key string
			if n.kind == mapNode {
				k, err := d.Token()
				if err != nil {
					return nil, &syntaxError{line, "the file is not valid JSON: " + err.Error(), ""}
				}
				key, _ = k.(string)
			}
			keyLine := lineAt(d.InputOffset())
			item, err := readJSONValue(d, lineAt, depth+1)
			if err != nil {
				return nil, err
			}
			if n.kind == listNode {
				n.addItem(item)
			} else if err := n.addField(key, keyLine, item); err != nil {
				return nil, err
			}
		}
		if _, err := d.Token(); err != nil && !errors.Is(err, io.EOF) {
			return nil, &syntaxError{line, "the file is not valid JSON: " + err.Error(), ""}
		}
	}
	return n, nil
}

func readYAML(raw []byte) (n *node, err error) {
	if line := tooDeepForYAML(raw); line > 0 {
		return nil, errTooDeep(line)
	}
	// The parser is not ours. A document must not be able to stop rdk with a stack trace.
	defer func() {
		if p := recover(); p != nil {
			n, err = nil, &syntaxError{0, "the file cannot be read as YAML", "look for a mistake in the indentation, or an open quote or bracket"}
		}
	}()
	file, err := parser.ParseBytes(raw, 0)
	if err != nil {
		return nil, yamlError(err)
	}
	var body ast.Node
	for _, doc := range file.Docs {
		if doc.Body == nil {
			continue
		}
		if body != nil {
			return nil, &syntaxError{doc.Body.GetToken().Position.Line, "the file has more than one YAML document, with --- between them", "keep one API in each file"}
		}
		body = doc.Body
	}
	if body == nil {
		return nil, &syntaxError{1, "the file is empty", "write an OpenAPI document, which starts with openapi: 3.1.0"}
	}
	return fromYAML(body, 0)
}

// tooDeepForYAML returns the line where a document is so deep that the parser would take
// long, or 0. The parser calls itself for each level, and has no limit. Block mappings
// need a longer line for each level, so only brackets and dashes can be this deep.
func tooDeepForYAML(raw []byte) int {
	open := 0
	for i, line := range bytes.Split(raw, []byte("\n")) {
		dashes := 0
		for rest := bytes.TrimLeft(line, " "); len(rest) > 1 && rest[0] == '-' && rest[1] == ' '; rest = bytes.TrimLeft(rest[1:], " ") {
			dashes++
		}
		if indent := len(line) - len(bytes.TrimLeft(line, " ")); dashes > maxDepth || indent > 100*maxDepth {
			return i + 1
		}
		for _, c := range line {
			switch c {
			case '[', '{':
				open++
			case ']', '}':
				open = max(open-1, 0)
			}
			// Text can have a few that do not close.
			if open > 5*maxDepth {
				return i + 1
			}
		}
	}
	return 0
}

// yamlError takes the line and the message out of the parser's error, which also shows a
// part of the file.
func yamlError(err error) error {
	out := &syntaxError{0, "the file is not valid YAML", "correct the YAML"}
	var at interface{ GetToken() *token.Token }
	if errors.As(err, &at) && at.GetToken() != nil && at.GetToken().Position != nil {
		out.line = at.GetToken().Position.Line
	}
	var said interface{ GetMessage() string }
	if errors.As(err, &said) {
		out.summary += ": " + said.GetMessage()
	}
	return out
}

func fromYAML(y ast.Node, depth int) (*node, error) {
	if y == nil {
		return &node{}, nil
	}
	n := &node{}
	if t := y.GetToken(); t != nil && t.Position != nil {
		n.line = t.Position.Line
	}
	if depth > maxDepth {
		return nil, errTooDeep(n.line)
	}
	switch y := y.(type) {
	case *ast.NullNode:
	case *ast.BoolNode:
		n.kind, n.truth = boolNode, y.Value
	case *ast.IntegerNode:
		n.kind, n.text = numberNode, fmt.Sprint(y.Value)
	case *ast.FloatNode:
		n.kind, n.text = numberNode, strconv.FormatFloat(y.Value, 'g', -1, 64)
	case *ast.StringNode:
		n.kind, n.text = stringNode, y.Value
	case *ast.LiteralNode:
		n.kind = stringNode
		if y.Value != nil {
			n.text = y.Value.Value
		}
	case *ast.SequenceNode:
		n.kind = listNode
		for _, v := range y.Values {
			item, err := fromYAML(v, depth+1)
			if err != nil {
				return nil, err
			}
			n.addItem(item)
		}
	case *ast.MappingNode:
		n.kind = mapNode
		return n, n.addYAML(y.Values, depth)
	case *ast.MappingValueNode: // a mapping with one key
		n.kind = mapNode
		return n, n.addYAML([]*ast.MappingValueNode{y}, depth)
	case *ast.AnchorNode, *ast.AliasNode:
		return nil, &syntaxError{n.line, "the document uses YAML's anchors (&) or aliases (*), which JSON does not have", "put the shared part in components, and refer to it with $ref"}
	case *ast.TagNode:
		return nil, &syntaxError{n.line, "the document uses a YAML tag (!), which JSON does not have", "remove it, and put text in quotes"}
	default:
		return nil, &syntaxError{n.line, "the document has a YAML value that JSON does not have", "write it as text in quotes, or as a plain number"}
	}
	if n.kind == numberNode && !isSaneNumber(n.text) {
		return nil, errNumber(n.line)
	}
	return n, nil
}

func (n *node) addYAML(values []*ast.MappingValueNode, depth int) error {
	for _, v := range values {
		if v == nil || v.Key == nil {
			continue
		}
		at := v.Key.GetToken()
		line := n.line
		if at != nil && at.Position != nil {
			line = at.Position.Line
		}
		if v.Key.IsMergeKey() {
			return &syntaxError{line, "the document uses a YAML merge (<<), which JSON does not have", "write the fields out, or use $ref"}
		}
		var key string
		switch k := v.Key.(type) {
		case *ast.StringNode:
			key = k.Value
		case *ast.IntegerNode, *ast.FloatNode, *ast.BoolNode, *ast.NullNode:
			key = at.Value // as it is written, such as the status 200
		default:
			return &syntaxError{line, "the document has a key that is not text", "write a plain key"}
		}
		item, err := fromYAML(v.Value, depth+1)
		if err != nil {
			return err
		}
		if err := n.addField(key, line, item); err != nil {
			return err
		}
	}
	return nil
}

// keys are a mapping's keys, in the document's order.
func (n *node) keys() []string {
	if !n.is(mapNode) {
		return nil
	}
	out := make([]string, len(n.items))
	for i, item := range n.items {
		out[i] = item.key
	}
	return out
}

// within reports whether n is at other, or inside it.
func (n *node) within(other *node) bool {
	for ; n != nil; n = n.parent {
		if n == other {
			return true
		}
	}
	return false
}

// at follows a JSON Pointer's tokens from n. It returns the last node that is there, and
// whether that is the one asked for.
func (n *node) at(tokens []string) (*node, bool) {
	for _, t := range tokens {
		next := n.get(t)
		if n.kind == listNode {
			if i := slices.IndexFunc(n.items, func(item *node) bool { return strconv.Itoa(item.index) == t }); i >= 0 {
				next = n.items[i]
			}
		}
		if next == nil {
			return n, false
		}
		n = next
	}
	return n, true
}
