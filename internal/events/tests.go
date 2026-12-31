package events

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/dynamodbtable/relay/rows"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func sortedKeys(m map[string]any) []string { return slices.Sorted(maps.Keys(m)) }

const changedKey = "changed"

// The tests by name, those that only refine has, and those that a queue's filter has.
var (
	inFilter   = []string{"starts_with", "ends_with", "not", "has_item", "exists"}
	onlyRefine = []string{"above", "at_least", "below", "at_most", "contains_text", "matches"}
	bounds     = []string{"above", "at_least", "below", "at_most"}
	inQueue    = append(slices.Clone(inFilter), bounds...)
)

// block is where tests are written. Each has other tests.
type block struct {
	tests []string // that it has, beside a plain value
	of    string   // what is tested: a row, or an event
	// elsewhere is the error for a test that only another block has.
	elsewhere func(field, test string) *schema.FieldError
	// simple says that exists sees only a text, a number, and true or false.
	simple bool
}

var (
	filterBlock = block{tests: inFilter, of: "row", elsewhere: wrongBlock, simple: true}
	refineBlock = block{tests: append(slices.Clone(inFilter), onlyRefine...), of: "row"}
	queueBlock  = block{tests: inQueue, of: "event", elsewhere: func(field, test string) *schema.FieldError {
		return testWrong(field, fmt.Sprintf("has the test %s, which a queue's filter has not", test),
			"AWS does the tests of a queue's filter, and it has none like this. Test it in the refine of the table's event, or put a field in the event that says it")
	}}
)

func testWrong(field, summary, hint string) *schema.FieldError {
	return &schema.FieldError{Code: diag.CodeEventTestInvalid, Field: field, Summary: summary, Hint: hint}
}

func wrongBlock(field, test string) *schema.FieldError {
	return &schema.FieldError{Code: diag.CodeEventTestInRefine, Field: field,
		Summary: fmt.Sprintf("has the test %s, which works only in refine", test),
		Hint:    "move it to refine, in the same form. AWS does the tests in filter, and it has none like this. Leave in filter what AWS can do, as that keeps the relay from running for each row"}
}

// testsOf reads filter or refine.
func testsOf(name string, raw map[string]any, on []string) (*rows.Tests, *schema.FieldError) {
	filter, in := name == filterField, refineBlock
	if filter {
		in = filterBlock
	}
	var t rows.Tests
	if len(raw) == 0 {
		return nil, testWrong(name, "is empty", "add a test such as new: { country: [NZ] }, or leave it out")
	}
	for _, key := range sortedKeys(raw) {
		at := name + "." + key
		switch key {
		case rows.New, rows.Old:
			if _, without := has(on, key); len(without) > 0 {
				return nil, noCopy(at, key, on)
			}
			fields, err := fieldsOf(at, raw[key], in)
			if err != nil {
				return nil, err
			}
			if key == rows.New {
				t.New = fields
			} else {
				t.Old = fields
			}
		case changedKey:
			if filter {
				return nil, wrongBlock(name, changedKey)
			}
			paths, err := changedOf(at, raw[key], on)
			if err != nil {
				return nil, err
			}
			t.Changed = paths
		default:
			valid := "new and old"
			if !filter {
				valid = "new, old and changed"
			}
			return nil, testWrong(at, "is not something that "+name+" has", "it has "+valid+". A field of the row goes in one of those, such as new: { country: [NZ] }")
		}
	}
	return &t, nil
}

func changedOf(at string, v any, on []string) ([][]string, *schema.FieldError) {
	if _, without := has(on, rows.New); len(without) > 0 {
		return nil, noCopy(at, rows.New, on)
	}
	if _, without := has(on, rows.Old); len(without) > 0 {
		return nil, noCopy(at, rows.Old, on)
	}
	const hint = "list fields, such as changed: [total, delivery.country], where one is enough"
	list, ok := v.([]any)
	if !ok || len(list) == 0 {
		return nil, testWrong(at, "must be a list of fields", hint)
	}
	var out [][]string
	for i, item := range list {
		name, ok := item.(string)
		path := strings.Split(name, ".")
		if !ok || slices.Contains(path, "") {
			return nil, testWrong(fmt.Sprintf("%s[%d]", at, i), "must be the name of a field", hint)
		}
		if path[0] == rows.New || path[0] == rows.Old {
			return nil, testWrong(fmt.Sprintf("%s[%d]", at, i), fmt.Sprintf("is %q, and a field that changed is in both copies", name), "write the field without "+path[0]+": changed: ["+strings.Join(path[min(1, len(path)-1):], ".")+"]")
		}
		out = append(out, path)
	}
	return out, nil
}

func fieldsOf(at string, v any, in block) (map[string]rows.Field, *schema.FieldError) {
	raw, ok := v.(map[string]any)
	if !ok || len(raw) == 0 {
		return nil, testWrong(at, "must be a mapping of the "+in.of+"'s fields to their tests", "such as { country: [NZ] }")
	}
	out := map[string]rows.Field{}
	for _, name := range sortedKeys(raw) {
		field := at + "." + name
		if strings.Contains(name, ".") {
			outer, inner, _ := strings.Cut(name, ".")
			return nil, testWrong(field, fmt.Sprintf("has a dot in the name %q", name), fmt.Sprintf("write a field that is in another one inside it: %s: { %s: [...] }. rdk can't test a field with a dot in its own name", outer, inner))
		}
		if name == "" || name == "$or" {
			return nil, testWrong(field, fmt.Sprintf("has a field %q, which AWS can't test", name), "give the field another name in the "+map[string]string{"row": "table", "event": "event"}[in.of])
		}
		switch v := raw[name].(type) {
		case map[string]any:
			for _, test := range sortedKeys(v) {
				_, nested := v[test].(map[string]any)
				_, list := v[test].([]any)
				if !nested && !list && (slices.Contains(inFilter, test) || slices.Contains(onlyRefine, test)) {
					return nil, testWrong(field, fmt.Sprintf("has the test %s outside a list", test), fmt.Sprintf("a field has a list of tests: %s: [{ %s: ... }]", name, test))
				}
			}
			inner, err := fieldsOf(field, v, in)
			if err != nil {
				return nil, err
			}
			out[name] = rows.Field{Fields: inner}
		case []any:
			if len(v) == 0 {
				return nil, testWrong(field, "has an empty list, which no "+in.of+" passes", "add a value or a test, or leave the field out")
			}
			var f rows.Field
			for i, item := range v {
				t, err := testOf(fmt.Sprintf("%s[%d]", field, i), item, in)
				if err != nil {
					return nil, err
				}
				f.Any = append(f.Any, t)
			}
			out[name] = f
		default:
			return nil, testWrong(field, "must be a list of tests, or a mapping of the fields in it", fmt.Sprintf("one of the list has to pass, such as %s: [NZ]", name))
		}
	}
	return out, nil
}

// testOf reads one item of a field's list.
func testOf(at string, v any, in block) (rows.Test, *schema.FieldError) {
	var t rows.Test
	raw, ok := v.(map[string]any)
	if !ok {
		value, problem := valueOf(v)
		if problem != "" {
			return t, testWrong(at, problem, "give a text, a number, true or false, or a test such as { exists: true }")
		}
		t.Equals = &value
		return t, nil
	}
	names := sortedKeys(raw)
	known := in.tests
	for _, name := range names {
		if !slices.Contains(known, name) {
			if slices.Contains(onlyRefine, name) {
				return t, in.elsewhere(at, name)
			}
			return t, testWrong(at, fmt.Sprintf("has %q, which is not a test", name), "the tests here are a plain value, "+strings.Join(known[:len(known)-1], ", ")+" and "+known[len(known)-1])
		}
	}
	if len(names) == 0 || len(names) > 1 && slices.ContainsFunc(names, func(n string) bool { return !slices.Contains(bounds, n) }) {
		return t, testWrong(at, "must have one test", "one item of the list has one test, and one item of the list is enough. Only a range has two: { above: 10, below: 20 }")
	}
	if len(names) > 2 || len(names) == 2 && (raw["above"] != nil) == (raw["at_least"] != nil) {
		return t, testWrong(at, "is not a range", "a range has one of above and at_least, and one of below and at_most")
	}
	for _, name := range names {
		if err := oneTest(&t, at, name, raw[name], in); err != nil {
			return t, err
		}
	}
	return t, nil
}

func oneTest(t *rows.Test, at, name string, v any, in block) *schema.FieldError {
	texts := map[string]**string{"starts_with": &t.StartsWith, "ends_with": &t.EndsWith, "contains_text": &t.ContainsText, "matches": &t.Matches}
	numbers := map[string]**string{"above": &t.Above, "at_least": &t.AtLeast, "below": &t.Below, "at_most": &t.AtMost}
	switch {
	case texts[name] != nil:
		s, ok := v.(string)
		if !ok || s == "" {
			return testWrong(at, fmt.Sprintf("has %s without a text", name), fmt.Sprintf("such as { %s: Fragile }, with quotes if it looks like a number", name))
		}
		*texts[name] = &s
	case numbers[name] != nil:
		n, problem := valueOf(v)
		if problem == "" && n.Type != rows.Number {
			problem = fmt.Sprintf("has %s without a number", name)
		}
		if problem != "" {
			return testWrong(at, problem, fmt.Sprintf("such as { %s: 100 }, without quotes. A test of numbers passes only for a number in the %s, and not for a text", name, in.of))
		}
		*numbers[name] = &n.Text
	case name == "exists":
		b, ok := v.(bool)
		if !ok {
			return testWrong(at, "has exists without true or false", "write { exists: true } or { exists: false }")
		}
		if in.simple {
			t.ExistsSimple = &b
		} else {
			t.Exists = &b
		}
	case name == "has_item":
		item, problem := valueOf(v)
		if problem != "" {
			return testWrong(at, problem, "such as { has_item: express }. For several, give the list several tests")
		}
		t.HasItem = &item
	case name == "not":
		list, ok := v.([]any)
		if !ok {
			list = []any{v}
		}
		if len(list) == 0 {
			return testWrong(at, "has not without a value", "such as { not: draft } or { not: [draft, sent] }")
		}
		for _, item := range list {
			value, problem := valueOf(item)
			if problem == "" && len(t.Not) > 0 && t.Not[0].Type != value.Type {
				problem = "has values of more than one type in not"
			}
			if problem == "" && value.Type == rows.Bool && len(t.Not) > 0 {
				problem = "has more than one value of true and false in not"
			}
			if problem != "" {
				return testWrong(at, problem, "such as { not: [draft, sent] }. It passes for a field that has another value of the same type")
			}
			t.Not = append(t.Not, value)
		}
	}
	return nil
}

// maxDigits is how many digits of a number with a fraction are sure to be the ones that were written.
const maxDigits = 15

// valueOf reads a plain value, or says what is wrong with it.
func valueOf(v any) (value rows.Value, problem string) {
	number := func(s string) (rows.Value, string) { return rows.Value{Type: rows.Number, Text: s}, "" }
	switch v := v.(type) {
	case string:
		return rows.Value{Type: rows.Text, Text: v}, ""
	case bool:
		return rows.Value{Type: rows.Bool, True: v}, ""
	case int:
		return number(strconv.Itoa(v))
	case int64:
		return number(strconv.FormatInt(v, 10))
	case uint64:
		return number(strconv.FormatUint(v, 10))
	case float64:
		// https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/Constraints.html
		switch size := math.Abs(v); {
		case v == 0:
			return number("0")
		case math.IsNaN(v) || size >= 1e126 || size < 1e-130:
			return value, "is a number that DynamoDB can't have"
		}
		// The shortest text that is this number, which is what DynamoDB has too: no zeros at the end.
		s := strconv.FormatFloat(v, 'f', -1, 64)
		if digits := strings.Trim(strings.ReplaceAll(strings.TrimPrefix(s, "-"), ".", ""), "0"); len(digits) > maxDigits {
			return value, fmt.Sprintf("is a number with a fraction and more than %d digits, which rdk can't read exactly", maxDigits)
		}
		return number(s)
	case nil:
		return value, "has no value"
	}
	return value, "is not a plain value"
}
