package httpapi

import (
	"bytes"
	"encoding/json"
	"unicode/utf8"
)

const (
	// maxDepth is how deep a body can be nested. Go's stack would hold more, but nobody
	// writes an API that needs it.
	maxDepth = 64
	// maxValues is how many values a body can have. A body of 6 MB with one character for
	// each value would take hundreds of MB in memory.
	maxValues = 200_000
)

func validText(s string) bool { return utf8.ValidString(s) }

// parseJSON reads a body into maps, lists, strings, booleans, json.Number and nil. It is
// stricter than encoding/json: a name that is there twice is refused, since this package
// and whatever else reads the request could each take another one of the two. The second
// result says why it cannot be read, after "The body".
func parseJSON(raw []byte) (any, string) {
	const invalid = "is not valid JSON"
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return nil, invalid
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()

	type level struct {
		list   []any
		object map[string]any // nil for a list
		name   string
		named  bool // name is of the value that comes next
	}
	var stack []*level
	var values int
	for {
		token, err := d.Token()
		if err != nil {
			return nil, invalid
		}
		var value any
		switch token := token.(type) {
		case json.Delim:
			switch token {
			case '[', '{':
				if len(stack) == maxDepth {
					return nil, "is nested too deeply"
				}
				next := &level{list: []any{}}
				if token == '{' {
					next.object = map[string]any{}
				}
				stack = append(stack, next)
				continue
			}
			done := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			value = done.list
			if done.object != nil {
				value = done.object
			}
		default:
			value = token
		}
		if len(stack) == 0 {
			return value, ""
		}
		top := stack[len(stack)-1]
		if top.object != nil && !top.named {
			top.name, _ = value.(string)
			top.named = true
			if _, twice := top.object[top.name]; twice {
				return nil, "has a name twice in one object"
			}
			continue
		}
		if values++; values > maxValues {
			return nil, "has too many values"
		}
		if top.object != nil {
			top.object[top.name], top.named = value, false
		} else {
			top.list = append(top.list, value)
		}
	}
}
