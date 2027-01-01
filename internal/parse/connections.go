package parse

import (
	"fmt"
	"maps"
	"slices"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/jarrod-lowe/rdk/internal/diag"
)

// connectionsField is the reserved field name for a definition's connections.
// It is not part of any kind's schema: parse owns its shape, and the kind only
// says (by implementing kind.Consumer) whether it may be used.
const connectionsField = "connections"

// parseConnections checks the shape of a definition's `connections` value:
// a mapping of target name to a list of settings mappings. It
// looks nothing up and validates no settings, because it cannot see other
// files; the resolver does both, and says which targets take several entries. Targets are visited in sorted order so the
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
	out, err := parseEntries(file, connectionsField, raw, lines, bad, func(target string, entries int) error {
		field := connectionsField + "." + target
		if entries == 0 {
			return diag.New(diag.Diagnostic{
				Code:    diag.CodeConnectionEmpty,
				File:    file,
				Field:   field,
				Summary: fmt.Sprintf("%q has no entries", field),
				Hint:    "write `- {}` to take the offer's defaults, or remove the target",
			})
		}
		if target == self {
			return diag.New(diag.Diagnostic{
				Code:    diag.CodeConnectionSelf,
				File:    file,
				Field:   field,
				Summary: fmt.Sprintf("%q connects %q to itself", field, self),
				Hint:    "connect to a different resource, or remove the entry",
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for i, c := range out {
		out[i].Stated, out[i].Settings, err = takeStatement(file, fmt.Sprintf("%s.%s[%d]", connectionsField, c.Target, c.Entry), c.Settings, c.Line)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// parseEntries checks the shape that `connections` and a limit's `allow` share. bad makes
// the error for a wrong shape, and check looks at one target, with its number of entries.
func parseEntries(file, parent string, raw any, lines map[string]int, bad func(field, format string, args ...any) error, check func(target string, entries int) error) ([]Connection, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, bad(parent, "must be a mapping of target names to lists of settings, got %s", showValue(raw))
	}
	var out []Connection
	for _, target := range slices.Sorted(maps.Keys(m)) {
		field := parent + "." + target
		if !identifierPattern.MatchString(target) {
			return nil, bad(field, "is not a legal resource name; names are lowercase letters, digits and dashes, starting with a letter and not ending with a dash")
		}
		list, ok := m[target].([]any)
		if !ok {
			return nil, bad(field, "must be a list of settings mappings, got %s", showValue(m[target]))
		}
		if err := check(target, len(list)); err != nil {
			return nil, err
		}
		for i, item := range list {
			entry, ok := item.(map[string]any)
			if !ok {
				return nil, bad(fmt.Sprintf("%s[%d]", field, i), "must be a mapping of settings, got %s", showValue(item))
			}
			out = append(out, Connection{Target: target, Entry: i, Settings: entry, Line: lines[target]})
		}
	}
	return out, nil
}

// keyLines maps each key of the mapping at a path of keys to its line, for diagnostics that
// want to point at the source. It is best effort: the YAML has already decoded, so a failure
// here only means a line of 0.
func keyLines(raw []byte, path ...string) map[string]int {
	lines := map[string]int{}
	f, err := parser.ParseBytes(raw, 0)
	if err != nil || len(f.Docs) == 0 {
		return lines
	}
	at := f.Docs[0].Body
	for _, key := range path {
		m, ok := unwrap(at).(*ast.MappingNode)
		if !ok {
			return lines
		}
		i := slices.IndexFunc(m.Values, func(kv *ast.MappingValueNode) bool {
			tok := kv.Key.GetToken()
			return tok != nil && tok.Value == key
		})
		if i < 0 {
			return lines
		}
		at = m.Values[i].Value
	}
	if m, ok := unwrap(at).(*ast.MappingNode); ok {
		for _, kv := range m.Values {
			if tok := kv.Key.GetToken(); tok != nil && tok.Position != nil {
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
