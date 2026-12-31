package events

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/google/go-cmp/cmp"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/dynamodbtable/relay/rows"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func parse(t *testing.T, text string) (Sent, *schema.FieldError) {
	t.Helper()
	var settings map[string]any
	if err := yaml.Unmarshal([]byte(text), &settings); err != nil {
		t.Fatalf("%v:\n%s", err, text)
	}
	on := []string{rows.Added}
	if list, ok := settings[onField].([]any); ok { // parse.ValidateSettings makes the list
		on = nil
		for _, v := range list {
			on = append(on, v.(string))
		}
	}
	settings[onField] = on
	return Parse(settings)
}

func parsed(t *testing.T, text string) Sent {
	t.Helper()
	e, err := parse(t, text)
	if err != nil {
		t.Fatalf("%q %s (%s)\n%s", err.Field, err.Summary, err.Hint, text)
	}
	return e
}

const example = `
event: order-needs-review
on: [changed]
filter:
  new:
    discountCode: [{ exists: true }]
    delivery:
      country: [NZ]
    tags: [{ has_item: express }]
refine:
  changed: [orderTotal]
  new:
    orderTotal: [{ above: 100 }]
    delivery:
      notes: [{ contains_text: Fragile }]
reshape:
  orderId: ${new.orderId}
  country: ${new.delivery.country}
  total:
    now: ${new.orderTotal}
    was: ${old.orderTotal}
`

func order(total string) string {
	return `{"PK": {"S": "ORDER#1001"}, "SK": {"S": "SUMMARY"}, "orderId": {"S": "1001"}, "orderTotal": {"N": "` + total + `"},
"discountCode": {"S": "SUMMER"}, "delivery": {"M": {"country": {"S": "NZ"}, "notes": {"S": "Fragile: ring the bell"}}},
"tags": {"L": [{"S": "gift"}, {"S": "express"}]}}`
}

func TestTheExampleOfTheDesign(t *testing.T) {
	e := parsed(t, example)
	r := record(t, order("250"), order("80"))
	if !e.Wants(rows.Changed, r) {
		t.Error("the order gives no event")
	}
	event, missing := e.Write(r)
	if want := `{"country":"NZ","orderId":"1001","total":{"now":250,"was":80}}`; string(event) != want || missing != nil {
		t.Errorf("the event is %s without %v, want %s", event, missing, want)
	}
	if e.Wants(rows.Changed, record(t, order("250"), order("250"))) {
		t.Error("an order whose total did not change gives an event")
	}
	if e.Wants(rows.Added, record(t, order("250"), "")) {
		t.Error("a new order gives an event")
	}
	want := []string{`{"dynamodb":{"NewImage":{"PK":{"S":[{"exists":true}]},"delivery":{"M":{"country":{"S":["NZ"]}}},"discountCode":{"$or":[{"S":[{"exists":true}]},{"N":[{"exists":true}]},{"BOOL":[{"exists":true}]}]},` +
		`"tags":{"$or":[{"L":{"S":["express"]}},{"SS":["express"]}]}},"OldImage":{"PK":{"S":[{"exists":true}]}}}}`}
	if diff := cmp.Diff(want, Filters([]rows.Event{e.Event}, "PK")); diff != "" {
		t.Errorf("AWS's filter (-want +got):\n%s", diff)
	}
}

func TestOnPicksTheChangeInAWSAndInTheRelay(t *testing.T) {
	row := `{"PK": {"S": "a"}}`
	records := map[string]string{rows.Added: recordText(row, ""), rows.Changed: recordText(row, row), rows.Removed: recordText("", row)}
	all := []string{rows.Added, rows.Changed, rows.Removed, rows.Expired}
	for set := 1; set < 1<<len(all); set++ {
		var on []string
		for i, what := range all {
			if set&(1<<i) != 0 {
				on = append(on, what)
			}
		}
		e := parsed(t, "event: e\non: ["+strings.Join(on, ", ")+"]\nreshape: { a: 1 }")
		filters := Filters([]rows.Event{e.Event}, "PK")
		for what, text := range records {
			// AWS cannot tell the two ways to go apart, and the relay does.
			want := slices.Contains(on, what) || what == rows.Removed && slices.Contains(on, rows.Expired)
			got := len(filters) == 0
			for _, f := range filters {
				got = got || matchesPattern(t, f, text)
			}
			if got != want {
				t.Errorf("on %v: AWS's filter for %s says %v, want %v:\n%s", on, what, got, want, filters)
			}
		}
	}
}

func TestATestOfTheKeyTakesThePlaceOfItsPresence(t *testing.T) {
	e := parsed(t, `{event: e, on: [added], filter: {new: {PK: [{starts_with: "A#"}]}}, reshape: {a: 1}}`)
	want := []string{`{"dynamodb":{"NewImage":{"PK":{"S":[{"prefix":"A#"}]}},"OldImage":{"PK":{"S":[{"exists":false}]}}}}`}
	if diff := cmp.Diff(want, Filters([]rows.Event{e.Event}, "PK")); diff != "" {
		t.Error(diff)
	}
}

func TestFiltersAreSharedWhenThereAreMoreThanAWSTakes(t *testing.T) {
	event := func(i, size int) rows.Event {
		return parsed(t, fmt.Sprintf("{event: e%d, filter: {new: {kind: [k%d%s]}}, reshape: {a: 1}}", i, i, strings.Repeat("x", size))).Event
	}
	many := func(n, size int) (out []rows.Event) {
		for i := range n {
			out = append(out, event(i, size))
		}
		return out
	}
	if got := Filters(slices.Concat(many(5, 0), many(5, 0)), "PK"); len(got) != 5 {
		t.Errorf("events with the same filters have %d", len(got))
	}
	for _, c := range []struct {
		name    string
		n, size int
		filters int
		stops   bool
	}{{"a few more", 12, 0, 5, true}, {"too much for five", 12, 2000, 1, false}} {
		got := Filters(many(c.n, c.size), "PK")
		if len(got) != c.filters {
			t.Fatalf("%s: %d filters, want %d", c.name, len(got), c.filters)
		}
		pass := func(kind string) bool {
			return slices.ContainsFunc(got, func(f string) bool {
				if len(f) > MaxPattern {
					t.Errorf("%s: a filter has %d bytes", c.name, len(f))
				}
				return matchesPattern(t, f, recordText(`{"PK": {"S": "a"}, "kind": {"S": "`+kind+`"}}`, ""))
			})
		}
		for i := range c.n {
			if !pass(fmt.Sprintf("k%d%s", i, strings.Repeat("x", c.size))) {
				t.Errorf("%s: the filters stop event %d", c.name, i)
			}
		}
		if pass("other") == c.stops {
			t.Errorf("%s: another row passes: %v", c.name, !c.stops)
		}
	}
	all := parsed(t, "{event: all, on: [added, changed, removed, expired], reshape: {a: 1}}").Event
	if got := Filters(append(many(2, 0), all), "PK"); got != nil {
		t.Errorf("with an event for every change, the filters are %v", got)
	}
}

func TestAFilterThatIsTooLargeForAWS(t *testing.T) {
	big := parsed(t, "{event: e, filter: {new: {kind: ["+strings.Repeat("x", MaxPattern)+"]}}, reshape: {a: 1}}").Event
	if size, _, ok := Fits(big, "PK"); ok || size <= MaxPattern {
		t.Errorf("one with %d bytes fits", size)
	}
	var fields []string
	for i := range 10 {
		fields = append(fields, fmt.Sprintf("f%d: [{has_item: a}]", i))
	}
	many := parsed(t, "{event: e, filter: {new: {"+strings.Join(fields, ", ")+"}}, reshape: {a: 1}}").Event
	if _, n, ok := Fits(many, "PK"); ok || n <= MaxCombinations {
		t.Errorf("one with %d combinations fits", n)
	}
	few := parsed(t, "{event: e, filter: {new: {"+strings.Join(fields[:3], ", ")+"}}, reshape: {a: 1}}").Event
	if _, n, ok := Fits(few, "PK"); !ok || n != 8 {
		t.Errorf("three tests of two each have %d combinations, and fit: %v", n, ok)
	}
}

func TestWhatDefinitionsCannotSay(t *testing.T) {
	const good = "\nreshape: { a: 1 }"
	for _, c := range []struct{ name, settings, code, field, says string }{
		{"above in filter", "filter: { new: { total: [{ above: 1 }] } }" + good, diag.CodeEventTestInRefine, "filter.new.total[0]", "above"},
		{"matches in filter", "filter: { new: { a: { b: [x, { matches: 'a*' }] } } }" + good, diag.CodeEventTestInRefine, "filter.new.a.b[1]", "matches"},
		{"contains_text in filter", "filter: { new: { a: [{ contains_text: b }] } }" + good, diag.CodeEventTestInRefine, "filter.new.a[0]", "contains_text"},
		{"changed in filter", "on: [changed]\nfilter: { changed: [a] }" + good, diag.CodeEventTestInRefine, "filter", "changed"},
		{"old for added", "filter: { old: { a: [1] } }" + good, diag.CodeEventCopyMissing, "filter.old", "added"},
		{"new for removed", "on: [changed, removed]\nrefine: { new: { a: [1] } }" + good, diag.CodeEventCopyMissing, "refine.new", "removed"},
		{"new for expired", "on: [expired]\nfilter: { new: { a: [1] } }" + good, diag.CodeEventCopyMissing, "filter.new", "expired"},
		{"changed for added", "on: [added, changed]\nrefine: { changed: [a] }" + good, diag.CodeEventCopyMissing, "refine.changed", "added"},
		{"changed for removed", "on: [removed]\nrefine: { changed: [a] }" + good, diag.CodeEventCopyMissing, "refine.changed", "removed"},
		{"a reference to old for added", "reshape: { a: { b: '${old.x}' } }", diag.CodeEventCopyMissing, "reshape.a.b", "old"},
		{"a field outside new", "filter: { country: [NZ] }" + good, diag.CodeEventTestInvalid, "filter.country", "filter has"},
		{"an empty new", "filter: { new: {} }" + good, diag.CodeEventTestInvalid, "filter.new", "mapping"},
		{"a value without a list", "filter: { new: { a: NZ } }" + good, diag.CodeEventTestInvalid, "filter.new.a", "list"},
		{"a test without a list", "refine: { new: { a: { above: 1 } } }" + good, diag.CodeEventTestInvalid, "refine.new.a", "above outside a list"},
		{"an empty list", "filter: { new: { a: [] } }" + good, diag.CodeEventTestInvalid, "filter.new.a", "empty"},
		{"an unknown test", "filter: { new: { a: [{ like: b }] } }" + good, diag.CodeEventTestInvalid, "filter.new.a[0]", `"like"`},
		{"two tests in one item", "filter: { new: { a: [{ starts_with: b, ends_with: c }] } }" + good, diag.CodeEventTestInvalid, "filter.new.a[0]", "one test"},
		{"no range", "refine: { new: { a: [{ above: 1, at_least: 2 }] } }" + good, diag.CodeEventTestInvalid, "refine.new.a[0]", "range"},
		{"no range either", "refine: { new: { a: [{ below: 1, at_most: 2 }] } }" + good, diag.CodeEventTestInvalid, "refine.new.a[0]", "range"},
		{"three bounds", "refine: { new: { a: [{ above: 1, below: 2, at_most: 2 }] } }" + good, diag.CodeEventTestInvalid, "refine.new.a[0]", "range"},
		{"an empty item", "filter: { new: { a: [{}] } }" + good, diag.CodeEventTestInvalid, "filter.new.a[0]", "one test"},
		{"null", "filter: { new: { a: [null] } }" + good, diag.CodeEventTestInvalid, "filter.new.a[0]", "no value"},
		{"a list in a list", "filter: { new: { a: [[b]] } }" + good, diag.CodeEventTestInvalid, "filter.new.a[0]", "plain value"},
		{"above a text", "refine: { new: { a: [{ above: '1' }] } }" + good, diag.CodeEventTestInvalid, "refine.new.a[0]", "without a number"},
		{"starts_with a number", "filter: { new: { a: [{ starts_with: 1 }] } }" + good, diag.CodeEventTestInvalid, "filter.new.a[0]", "without a text"},
		{"starts_with nothing", "filter: { new: { a: [{ starts_with: '' }] } }" + good, diag.CodeEventTestInvalid, "filter.new.a[0]", "without a text"},
		{"exists as a text", "filter: { new: { a: [{ exists: 'yes' }] } }" + good, diag.CodeEventTestInvalid, "filter.new.a[0]", "true or false"},
		{"not of two types", "filter: { new: { a: [{ not: [1, b] }] } }" + good, diag.CodeEventTestInvalid, "filter.new.a[0]", "more than one type"},
		{"not true and not false", "filter: { new: { a: [{ not: [true, false] }] } }" + good, diag.CodeEventTestInvalid, "filter.new.a[0]", "more than one value"},
		{"not nothing", "filter: { new: { a: [{ not: [] }] } }" + good, diag.CodeEventTestInvalid, "filter.new.a[0]", "without a value"},
		{"a field with a dot", "filter: { new: { a.b: [c] } }" + good, diag.CodeEventTestInvalid, "filter.new.a.b", "dot"},
		{"the field $or", "filter: { new: { $or: [c] } }" + good, diag.CodeEventTestInvalid, "filter.new.$or", "$or"},
		{"too many digits", "refine: { new: { a: [{ above: 0.12345678901234567 }] } }" + good, diag.CodeEventTestInvalid, "refine.new.a[0]", "exactly"},
		{"changed without a list", "on: [changed]\nrefine: { changed: a }" + good, diag.CodeEventTestInvalid, "refine.changed", "list"},
		{"changed with new", "on: [changed]\nrefine: { changed: [new.a.b] }" + good, diag.CodeEventTestInvalid, "refine.changed[0]", "both copies"},
		{"changed with an empty part", "on: [changed]\nrefine: { changed: [a..b] }" + good, diag.CodeEventTestInvalid, "refine.changed[0]", "name"},
		{"text around a reference", "reshape: { a: 'Order ${new.id}' }", diag.CodeEventReshapeInvalid, "reshape.a", "not a reference"},
		{"two references", "reshape: { a: '${new.id}${new.b}' }", diag.CodeEventReshapeInvalid, "reshape.a", "not a reference"},
		{"a reference that is not closed", "reshape: { a: '${new.id' }", diag.CodeEventReshapeInvalid, "reshape.a", "not a reference"},
		{"a reference with an empty part", "reshape: { a: '${new..id}' }", diag.CodeEventReshapeInvalid, "reshape.a", "not a reference"},
		{"a reference to something else", "reshape: { a: '${row.id}' }", diag.CodeEventReshapeInvalid, "reshape.a", "new or old"},
		{"the whole row", "reshape: { a: '${new}' }", diag.CodeEventReshapeInvalid, "reshape.a", "whole row"},
		{"an empty part", "reshape: { a: {} }", diag.CodeEventReshapeInvalid, "reshape.a", "empty"},
		{"an empty list in it", "reshape: { a: [] }", diag.CodeEventReshapeInvalid, "reshape.a", "empty"},
		{"null in it", "reshape: { a: [1, null] }", diag.CodeEventReshapeInvalid, "reshape.a[1]", "no value"},
	} {
		_, err := parse(t, "event: e\n"+c.settings)
		switch {
		case err == nil:
			t.Errorf("%s: nothing is wrong", c.name)
		case err.Code != c.code || err.Field != c.field || !strings.Contains(err.Summary, c.says) || err.Hint == "":
			t.Errorf("%s: %s in %q: %s (%s)\nwant %s in %q, with %q", c.name, err.Code, err.Field, err.Summary, err.Hint, c.code, c.field, c.says)
		}
	}
}

func TestOneOfSeveralCopiesIsEnoughForReshape(t *testing.T) {
	e := parsed(t, "{event: e, on: [added, changed], reshape: {was: '${old.a}', now: '${new.a}'}}")
	event, missing := e.Write(record(t, `{"a": {"N": "1"}}`, ""))
	if string(event) != `{"now":1}` || !slices.Equal(missing, []string{"old.a"}) {
		t.Errorf("a new row gives %s without %v", event, missing)
	}
}

func TestTheSmallestAndLargestNumbersOfDynamoDB(t *testing.T) {
	const good = "\nreshape: { a: 1 }"
	for number, ok := range map[string]bool{
		"1.0e-130": true, "-1.0e-130": true, "9.9e-131": false, "9.9e+125": true, "-9.9e+125": true, "1.0e+126": false,
	} {
		_, err := parse(t, "event: e\nrefine: { new: { a: [{ above: "+number+" }] } }"+good)
		if (err == nil) != ok {
			t.Errorf("%s: got %v, want accepted = %v", number, err, ok)
		}
	}
}
