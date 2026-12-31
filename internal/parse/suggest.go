package parse

import (
	"fmt"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/suggest"
)

// Typos are the common case for an unrecognised kind or field, so the error
// text names the likely intended spelling. The comparison lives here rather
// than in schema because it serves error messages only — nothing about a kind
// depends on how close two names look.

// didYouMean renders the suggestion clause for an error message, or "" when no
// candidate is close enough. Returning the whole clause keeps the callers'
// format strings readable, since the clause is optional in every one of them.
func didYouMean(s string, candidates []string) string {
	if best, ok := Nearest(s, candidates); ok {
		return fmt.Sprintf("; did you mean %q?", best)
	}
	return ""
}

// suggestKind is didYouMean for a kind. For the first part of longer names, such as
// policy, it lists all of those.
func suggestKind(s string, known []string) string {
	var longer []string
	for _, k := range known {
		if strings.HasPrefix(k, s+"/") {
			longer = append(longer, fmt.Sprintf("%q", k))
		}
	}
	if len(longer) == 0 {
		return didYouMean(s, known)
	}
	return "; did you mean " + strings.Join(longer, " or ") + "?"
}

// knownKinds is every registered kind name, in the registry's sorted order (DD-1).
func knownKinds() []string {
	all := kind.All()
	names := make([]string, 0, len(all))
	for _, k := range all {
		names = append(names, k.Name())
	}
	return names
}

// Nearest is suggest.Nearest, which a kind can use too.
func Nearest(s string, candidates []string) (string, bool) { return suggest.Nearest(s, candidates) }

// yamlType names the YAML type of a decoded value. Error messages address
// someone editing YAML, so "number" is the useful word for what they wrote;
// "uint64" is an artifact of how rdk happens to decode it.
func yamlType(v any) string {
	switch v.(type) {
	case string:
		return "string"
	case bool:
		return "boolean"
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return "number"
	case []any:
		return "list"
	case map[string]any, map[any]any:
		return "mapping"
	case nil:
		return "null"
	}
	return "value"
}
