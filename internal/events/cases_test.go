package events

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind/dynamodbtable/relay/rows"
)

// row is what most cases test, as DynamoDB sends it.
const row = `{
  "PK": {"S": "ORDER#1001"}, "SK": {"S": "SUMMARY"},
  "status": {"S": "sent"}, "empty": {"S": ""}, "code": {"S": "100"}, "note": {"S": "Fragile: <ring> the bell"},
  "total": {"N": "250"}, "price": {"N": "10.5"}, "minus": {"N": "-0.25"}, "long": {"N": "12345678901234567890123456789012345678"},
  "paid": {"BOOL": true}, "gift": {"BOOL": false}, "nothing": {"NULL": true}, "raw": {"B": "aGk="},
  "delivery": {"M": {"country": {"S": "NZ"}, "box": {"M": {"size": {"N": "3"}}}}},
  "tags": {"L": [{"S": "gift"}, {"S": "express"}, {"N": "7"}, {"BOOL": true}, {"M": {"S": {"S": "inner"}}}]},
  "set": {"SS": ["a", "b"]}, "numbers": {"NS": ["1", "2.5"]}
}`

// Each case is what a definition says of the new copy, and whether that row passes. All the tests of a
// filter are here, and AWS's filter and the relay's own check have to agree on each. Those that
// only refine has come after them.
var cases = []struct {
	name, tests string
	want        bool
	refine      bool
}{
	{"a text", `status: [sent]`, true, false},
	{"another text", `status: [draft]`, false, false},
	{"one of several texts", `status: [draft, sent]`, true, false},
	{"an empty text", `empty: [""]`, true, false},
	{"an empty text, and there is one", `status: [""]`, false, false},
	{"a field that is not there", `missing: [sent]`, false, false},
	{"a text in another case", `status: [SENT]`, false, false},
	{"a text with characters that JSON and HTML escape", `note: ["Fragile: <ring> the bell"]`, true, false},
	{"a number", `total: [250]`, true, false},
	{"another number", `total: [25]`, false, false},
	{"a number with a zero at the end", `total: [250.0]`, true, false},
	{"a number with a fraction", `price: [10.50]`, true, false},
	{"a number under zero", `minus: [-0.25]`, true, false},
	{"a number for a text", `code: [100]`, false, false},
	{"a text for a number", `total: ["250"]`, false, false},
	{"a number and a text", `total: ["x", 250]`, true, false},
	{"true", `paid: [true]`, true, false},
	{"not true", `gift: [true]`, false, false},
	{"false", `gift: [false]`, true, false},
	{"a value of each type", `paid: [x, 1, true]`, true, false},
	{"a value for a list", `tags: [gift]`, false, false},
	{"a value for a binary", `raw: [aGk=]`, false, false},

	{"starts_with", `PK: [{ starts_with: "ORDER#" }]`, true, false},
	{"starts_with another", `PK: [{ starts_with: "ITEM#" }]`, false, false},
	{"starts_with for a number", `total: [{ starts_with: "2" }]`, false, false},
	{"starts_with for what is not there", `missing: [{ starts_with: a }]`, false, false},
	{"ends_with", `PK: [{ ends_with: "001" }]`, true, false},
	{"ends_with another", `PK: [{ ends_with: "002" }]`, false, false},
	{"starts_with or a value", `status: [{ starts_with: x }, sent]`, true, false},
	{"starts_with, and a text that looks like the test when it is printed", `status: ["map[prefix:se]", { starts_with: se }]`, true, false},

	{"not", `status: [{ not: draft }]`, true, false},
	{"not, and it is", `status: [{ not: sent }]`, false, false},
	{"not several", `status: [{ not: [draft, old] }]`, true, false},
	{"not several, and it is one", `status: [{ not: [draft, sent] }]`, false, false},
	{"not, for what is not there", `missing: [{ not: draft }]`, false, false},
	{"not a text, for a number", `total: [{ not: draft }]`, false, false},
	{"not a number", `total: [{ not: 100 }]`, true, false},
	{"not a number, and it is", `total: [{ not: [100, 250] }]`, false, false},
	{"not true", `gift: [{ not: true }]`, true, false},
	{"not true, and it is", `paid: [{ not: true }]`, false, false},
	{"not true, for what is not there", `missing: [{ not: true }]`, false, false},

	{"has_item in a list", `tags: [{ has_item: express }]`, true, false},
	{"has_item that is not in the list", `tags: [{ has_item: slow }]`, false, false},
	{"has_item that is deeper", `tags: [{ has_item: inner }]`, false, false},
	{"has_item in a list, a number", `tags: [{ has_item: 7 }]`, true, false},
	{"has_item in a list, true", `tags: [{ has_item: true }]`, true, false},
	{"has_item in a list, false", `tags: [{ has_item: false }]`, false, false},
	{"has_item in a set", `set: [{ has_item: b }]`, true, false},
	{"has_item that is not in the set", `set: [{ has_item: c }]`, false, false},
	{"has_item in a set of numbers", `numbers: [{ has_item: 2.5 }]`, true, false},
	{"has_item that is a text, in a set of numbers", `numbers: [{ has_item: "2.5" }]`, false, false},
	{"has_item in a text", `status: [{ has_item: sent }]`, false, false},
	{"has_item, one of two", `tags: [{ has_item: slow }, { has_item: gift }]`, true, false},

	{"exists for a text", `status: [{ exists: true }]`, true, false},
	{"exists for a number", `total: [{ exists: true }]`, true, false},
	{"exists for false", `gift: [{ exists: true }]`, true, false},
	{"exists for what is not there", `missing: [{ exists: true }]`, false, false},
	{"exists for a list, which AWS does not see", `tags: [{ exists: true }]`, false, false},
	{"exists for a map, which AWS does not see", `delivery: [{ exists: true }]`, false, false},
	{"exists for a null, which AWS does not see", `nothing: [{ exists: true }]`, false, false},
	{"does not exist", `missing: [{ exists: false }]`, true, false},
	{"does not exist, and it does", `status: [{ exists: false }]`, false, false},
	{"does not exist, for a list, which AWS does not see", `tags: [{ exists: false }]`, true, false},
	{"does not exist, or a value", `status: [{ exists: false }, sent]`, true, false},
	{"does not exist, or another value", `status: [{ exists: false }, draft]`, false, false},
	{"does not exist, or a value, for what is not there", `missing: [draft, { exists: false }]`, true, false},

	{"a field in another", `delivery: { country: [NZ] }`, true, false},
	{"another value of a field in another", `delivery: { country: [AU] }`, false, false},
	{"two levels", `delivery: { box: { size: [3] } }`, true, false},
	{"a field that is not in the other", `delivery: { city: [{ exists: false }] }`, true, false},
	{"a field in what is not there", `missing: { country: [NZ] }`, false, false},
	{"a field that does not exist in what is not there", `missing: { country: [{ exists: false }] }`, true, false},
	{"a field in a text", `status: { country: [NZ] }`, false, false},

	{"two fields", `{ status: [sent], total: [250] }`, true, false},
	{"two fields, and one is wrong", `{ status: [sent], total: [251] }`, false, false},
	{"fields at two levels, and one is wrong", `{ status: [draft], delivery: { country: [NZ] } }`, false, false},

	{"above", `total: [{ above: 100 }]`, true, true},
	{"above the same", `total: [{ above: 250 }]`, false, true},
	{"at_least the same", `total: [{ at_least: 250 }]`, true, true},
	{"at_least more", `total: [{ at_least: 250.5 }]`, false, true},
	{"below", `minus: [{ below: 0 }]`, true, true},
	{"below the same", `total: [{ below: 250 }]`, false, true},
	{"at_most the same", `total: [{ at_most: 250 }]`, true, true},
	{"at_most less", `total: [{ at_most: 249 }]`, false, true},
	{"numbers are not compared as texts", `total: [{ above: 9 }]`, true, true},
	{"above, for more digits than a float has", `long: [{ above: 12345678901234567 }]`, true, true},
	{"in a range", `price: [{ above: 10, at_most: 10.5 }]`, true, true},
	{"outside a range", `price: [{ at_least: 11, below: 20 }]`, false, true},
	{"above, for a text", `code: [{ above: 1 }]`, false, true},
	{"above, for what is not there", `missing: [{ above: 1 }]`, false, true},
	{"contains_text", `note: [{ contains_text: the }]`, true, true},
	{"contains_text that is not there", `note: [{ contains_text: The }]`, false, true},
	{"contains_text is not for a list", `tags: [{ contains_text: gift }]`, false, true},
	{"matches", `PK: [{ matches: "ORD*#*1" }]`, true, true},
	{"matches the whole text only", `PK: [{ matches: "ORDER" }]`, false, true},
	{"matches without a *", `status: [{ matches: sent }]`, true, true},
	{"matches with the same characters twice", `status: [{ matches: "sen*ent" }]`, false, true},
	{"exists, for a list, in refine", `tags: [{ exists: true }]`, true, true},
	{"exists, for a null, in refine", `nothing: [{ exists: true }]`, true, true},
	{"does not exist, for a list, in refine", `tags: [{ exists: false }]`, false, true},
	{"does not exist, in refine", `missing: [{ exists: false }]`, true, true},
}

func record(t *testing.T, newCopy, oldCopy string) rows.Record {
	t.Helper()
	var r rows.Record
	if err := json.Unmarshal([]byte(recordText(newCopy, oldCopy)), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func recordText(newCopy, oldCopy string) string {
	var parts []string
	if newCopy != "" {
		parts = append(parts, `"NewImage": `+newCopy)
	}
	if oldCopy != "" {
		parts = append(parts, `"OldImage": `+oldCopy)
	}
	return `{"eventID": "1", "eventName": "X", "dynamodb": {` + strings.Join(parts, ", ") + `}}`
}

func TestTheTestsOfARowAgreeWithAWS(t *testing.T) {
	for _, c := range cases {
		block := filterField
		if c.refine {
			block = refineField
		}
		e := parsed(t, "event: e\non: [added]\n"+block+": { new: "+braces(c.tests)+" }\nreshape: { a: 1 }")
		if got := e.Wants(rows.Added, record(t, row, "")); got != c.want {
			t.Errorf("%s (%s): the relay says %v, want %v", c.name, c.tests, got, c.want)
		}
		if c.refine {
			continue
		}
		pattern := filterOf(patternOf(e.Event, "PK")).text
		if got := matchesPattern(t, pattern, recordText(row, "")); got != c.want {
			t.Errorf("%s (%s): AWS's filter says %v, want %v:\n%s", c.name, c.tests, got, c.want, pattern)
		}
	}
}

func braces(tests string) string {
	if strings.HasPrefix(tests, "{") {
		return tests
	}
	return "{ " + tests + " }"
}

// matchesPattern does what AWS's matcher does, for the operators that rdk uses:
// https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-event-patterns.html
func matchesPattern(t *testing.T, pattern, event string) bool {
	t.Helper()
	var p map[string]any
	var e any
	for text, into := range map[string]any{pattern: &p, event: &e} {
		if err := json.Unmarshal([]byte(text), into); err != nil {
			t.Fatal(err)
		}
	}
	return matchObject(t, p, []any{e})
}

func matchObject(t *testing.T, p map[string]any, at []any) bool {
	t.Helper()
	for key, want := range p {
		if key == "$or" {
			found := false
			for _, one := range want.([]any) {
				found = found || matchObject(t, one.(map[string]any), at)
			}
			if !found {
				return false
			}
			continue
		}
		var next []any // what is there, where each item of a list counts
		for _, v := range at {
			if m, ok := v.(map[string]any); ok {
				if inner, ok := m[key]; ok {
					next = append(next, flat(inner)...)
				}
			}
		}
		if inner, ok := want.(map[string]any); ok {
			// Of a list, one item has to pass all of it.
			one := len(next) == 0 && matchObject(t, inner, nil)
			for _, item := range next {
				one = one || matchObject(t, inner, []any{item})
			}
			if !one {
				return false
			}
			continue
		}
		found := false
		for _, rule := range want.([]any) {
			found = found || matchLeaf(t, rule, next)
		}
		if !found {
			return false
		}
	}
	return true
}

func flat(v any) []any {
	list, ok := v.([]any)
	if !ok {
		return []any{v}
	}
	var out []any
	for _, item := range list {
		out = append(out, flat(item)...)
	}
	return out
}

func matchLeaf(t *testing.T, rule any, at []any) bool {
	t.Helper()
	var leaves []any
	for _, v := range at {
		if _, inner := v.(map[string]any); !inner {
			leaves = append(leaves, v)
		}
	}
	op, ok := rule.(map[string]any)
	if yes, is := op["exists"].(bool); is {
		return yes == (len(leaves) > 0)
	}
	for _, v := range leaves {
		s, _ := v.(string)
		if !ok {
			if v == rule {
				return true
			}
			continue
		}
		for name, arg := range op {
			switch name {
			case "prefix":
				if strings.HasPrefix(s, arg.(string)) {
					return true
				}
			case "suffix":
				if strings.HasSuffix(s, arg.(string)) {
					return true
				}
			case "numeric":
				n, is := v.(float64)
				for i := 0; is && i < len(arg.([]any)); i += 2 {
					limit := arg.([]any)[i+1].(float64)
					is = map[any]bool{">": n > limit, ">=": n >= limit, "<": n < limit, "<=": n <= limit}[arg.([]any)[i]]
				}
				if is && math.Abs(n) <= 1<<53 { // as AWS compares no others
					return true
				}
			case "anything-but":
				hit := false
				for _, not := range arg.([]any) {
					hit = hit || not == v
				}
				if !hit {
					return true
				}
			default:
				t.Fatalf("the operator %s is not in this matcher", name)
			}
		}
	}
	return false
}
