package parse

import (
	"fmt"
	"sort"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/jarrod-lowe/rdk/internal/diag"
)

// connectionsField is the reserved field name for a definition's connections.
// It is not part of any kind's schema: parse owns its shape, and the kind only
// says (by implementing kind.Consumer) whether it may be used.
const connectionsField = "connections"

// parseConnections checks the shape of a definition's `connections` value:
// a mapping of target name to a one-element list of settings mappings. It
// looks nothing up and validates no settings, because it cannot see other
// files; the resolver does both. Targets are visited in sorted order so the
// first error reported, and the result, are deterministic (DD-1).
func parseConnections(file, self string, raw any, lines map[string]int) ([]Connection, error) {
	bad := func(field, format string, args ...any) error {
		return diag.New(diag.Diagnostic{
			Code:    diag.CodeBadConnections,
			File:    file,
			Field:   field,
			Summary: fmt.Sprintf("%q "+format, append([]any{field}, args...)...),
			Hint:    "write connections: { <target>: [ { <setting>: <value> } ] }, or `- {}` to take the offer's defaults",
		})
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, bad(connectionsField, "must be a mapping of target names to lists of settings, got %s", showValue(raw))
	}
	targets := make([]string, 0, len(m))
	for t := range m {
		targets = append(targets, t)
	}
	sort.Strings(targets)

	var out []Connection
	for _, target := range targets {
		field := connectionsField + "." + target
		if !identifierPattern.MatchString(target) {
			return nil, bad(field, "is not a legal resource name; names are lowercase letters, digits and dashes, starting with a letter and not ending with a dash")
		}
		list, ok := m[target].([]any)
		if !ok {
			return nil, bad(field, "must be a list of settings mappings, got %s", showValue(m[target]))
		}
		switch {
		case len(list) == 0:
			return nil, diag.New(diag.Diagnostic{
				Code:    diag.CodeConnectionEmpty,
				File:    file,
				Field:   field,
				Summary: fmt.Sprintf("%q has no entries", field),
				Hint:    "write `- {}` to take the offer's defaults, or remove the target",
			})
		case len(list) > 1:
			return nil, diag.New(diag.Diagnostic{
				Code:    diag.CodeConnectionMultiple,
				File:    file,
				Field:   field,
				Summary: fmt.Sprintf("%q has %d entries; one connection per target is supported", field, len(list)),
				Hint:    "several entries per target are planned but not yet supported; keep one",
			})
		}
		entry, ok := list[0].(map[string]any)
		if !ok {
			return nil, bad(field+"[0]", "must be a mapping of settings, got %s", showValue(list[0]))
		}
		if target == self {
			return nil, diag.New(diag.Diagnostic{
				Code:    diag.CodeConnectionSelf,
				File:    file,
				Field:   field,
				Summary: fmt.Sprintf("%q connects %q to itself", field, self),
				Hint:    "connect to a different resource, or remove the entry",
			})
		}
		out = append(out, Connection{Target: target, Settings: entry, Line: lines[target]})
	}
	return out, nil
}

// connectionLines maps each target under `connections` to the line of its key,
// for diagnostics that want to point at the source. It is best effort: the
// YAML has already decoded, so a failure here only means a line of 0.
func connectionLines(raw []byte) map[string]int {
	lines := map[string]int{}
	f, err := parser.ParseBytes(raw, 0)
	if err != nil || len(f.Docs) == 0 {
		return lines
	}
	top, ok := f.Docs[0].Body.(*ast.MappingNode)
	if !ok {
		return lines
	}
	for _, kv := range top.Values {
		if tok := kv.Key.GetToken(); tok == nil || tok.Value != connectionsField {
			continue
		}
		conns, ok := unwrap(kv.Value).(*ast.MappingNode)
		if !ok {
			return lines
		}
		for _, c := range conns.Values {
			if tok := c.Key.GetToken(); tok != nil && tok.Position != nil {
				lines[tok.Value] = tok.Position.Line
			}
		}
	}
	return lines
}

// unwrap strips anchors and tags, which wrap the node they decorate.
func unwrap(n ast.Node) ast.Node {
	for {
		switch x := n.(type) {
		case *ast.AnchorNode:
			n = x.Value
		case *ast.TagNode:
			n = x.Value
		default:
			return n
		}
	}
}
