package openapi

import (
	"encoding/json"
	"errors"
	"strings"
)

// NodeKind is what a Node is.
type NodeKind int

// The kinds of Node.
const (
	Null NodeKind = iota
	Bool
	Number
	Text
	List
	Map
)

// Node is one value of a YAML or JSON file, and where it is. It is for the other files that a definition can
// name, such as the steps of a step function, so that one reader has the limits that keep a hostile file from
// using up the memory, and the refusals of what JSON does not have.
type Node struct {
	Kind NodeKind
	Line int
	Key  string // in the parent, if that is a Map
	// Text is a text, or a number as JSON writes it.
	Text  string
	Truth bool
	Items []*Node // of a List, and of a Map in the file's order
}

// Get is a Map's value, or nil. It works on nil and on other kinds.
func (n *Node) Get(key string) *Node {
	if n != nil && n.Kind == Map {
		for _, item := range n.Items {
			if item.Key == key {
				return item
			}
		}
	}
	return nil
}

// Value is n as encoding/json gives it with UseNumber.
func (n *Node) Value() any {
	if n == nil {
		return nil
	}
	switch n.Kind {
	case Bool:
		return n.Truth
	case Number:
		return json.Number(n.Text)
	case Text:
		return n.Text
	case List:
		out := make([]any, len(n.Items))
		for i, item := range n.Items {
			out[i] = item.Value()
		}
		return out
	case Map:
		out := make(map[string]any, len(n.Items))
		for _, item := range n.Items {
			out[item.Key] = item.Value()
		}
		return out
	default:
		return nil
	}
}

// ReadTree reads a YAML or JSON file that is no OpenAPI document. A problem has the line, and says nothing of
// OpenAPI.
func ReadTree(raw []byte, file string) (*Node, *Problem) {
	root, err := readNodes(raw, file)
	if err == nil {
		return treeOf(root), nil
	}
	p := &Problem{Rule: RuleSyntax, File: file, Summary: err.Error()}
	var s *syntaxError
	if errors.As(err, &s) {
		p.Line, p.Hint = s.line, s.hint
	}
	if strings.Contains(p.Hint, "$ref") || strings.Contains(p.Hint, "API") {
		p.Hint = "write it out in plain YAML, as one document"
	}
	return nil, p
}

func treeOf(n *node) *Node {
	out := &Node{Kind: NodeKind(n.kind), Line: n.line, Key: n.key, Text: n.text, Truth: n.truth}
	for _, item := range n.items {
		out.Items = append(out.Items, treeOf(item))
	}
	return out
}
