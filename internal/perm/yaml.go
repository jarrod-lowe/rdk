package perm

import (
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
)

// FromYAML is the value of one top-level field of a definition, with the author's
// text. ok is false when the document has no such field. The document has been read
// once already, so an error here is one that the reader did not see.
func FromYAML(raw []byte, field string) (n Node, ok bool, err error) {
	file, err := parser.ParseBytes(raw, 0)
	if err != nil {
		return Node{}, false, err
	}
	for _, doc := range file.Docs {
		for _, v := range values(doc.Body) {
			if keyText(v.Key) == field {
				return fromAST(v.Value), true, nil
			}
		}
	}
	return Node{}, false, nil
}

// Get is the value of a key, if n is a mapping that has it.
func (n Node) Get(key string) (Node, bool) {
	for _, p := range n.Pairs {
		if p.Key == key {
			return p.Value, true
		}
	}
	return Node{}, false
}

// values is a mapping's entries. The parser gives a mapping of one as its entry.
func values(n ast.Node) []*ast.MappingValueNode {
	switch n := n.(type) {
	case *ast.MappingNode:
		return n.Values
	case *ast.MappingValueNode:
		return []*ast.MappingValueNode{n}
	}
	return nil
}

func keyText(k ast.MapKeyNode) string {
	if s, ok := k.(*ast.StringNode); ok {
		return s.Value
	}
	if q, ok := k.(*ast.MappingKeyNode); ok {
		return q.GetToken().Value
	}
	return k.GetToken().Value
}

func fromAST(n ast.Node) Node {
	switch n := n.(type) {
	case nil, *ast.NullNode:
		return Node{Kind: Null}
	case *ast.StringNode:
		t := n.GetToken().Type
		return Node{Kind: String, Text: n.Value, Quoted: t == token.SingleQuoteType || t == token.DoubleQuoteType}
	case *ast.LiteralNode:
		return Node{Kind: String, Text: n.Value.Value, Quoted: true}
	case *ast.IntegerNode, *ast.FloatNode, *ast.BoolNode, *ast.InfinityNode, *ast.NanNode:
		return Node{Kind: Literal, Text: n.GetToken().Value}
	case *ast.SequenceNode:
		out := Node{Kind: List}
		for _, v := range n.Values {
			out.Items = append(out.Items, fromAST(v))
		}
		return out
	case *ast.MappingNode, *ast.MappingValueNode:
		out := Node{Kind: Map}
		for _, v := range values(n) {
			if v.Key.IsMergeKey() {
				return Node{Kind: Other, Text: "a merge (<<), which is not read here: write it out"}
			}
			out.Pairs = append(out.Pairs, Pair{Key: keyText(v.Key), Value: fromAST(v.Value)})
		}
		return out
	case *ast.AliasNode, *ast.AnchorNode:
		return Node{Kind: Other, Text: "a YAML anchor or alias, which is not read here: write it out, and put a * in quotes"}
	}
	return Node{Kind: Other, Text: "a YAML form that is not read here: put the text in quotes"}
}
