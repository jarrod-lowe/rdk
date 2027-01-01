package events

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func hear(t *testing.T, filter string, events ...string) (Heard, *schema.FieldError) {
	t.Helper()
	if events == nil {
		events = []string{"e"}
	}
	settings := map[string]any{EventsField: events}
	if filter != "" {
		var raw any
		if err := yaml.Unmarshal([]byte(filter), &raw); err != nil {
			t.Fatalf("%v:\n%s", err, filter)
		}
		settings[filterField] = raw
	}
	return ParseHeard(settings)
}

// anEvent is what most cases test, as the relay writes it.
const anEvent = `{"status":"sent","empty":"","code":"250","note":"<Fragile> & \"dear\"","total":250,"price":10.5,"minus":-0.25,` +
	`"long":12345678901234567890123456789012345678,"paid":true,"gift":false,"nothing":null,` +
	`"delivery":{"country":"NZ","box":{"size":3}},"tags":["gift","express",7,true],"none":[],` +
	`"events":[{"name":"mail-sent","kind":"a"},{"name":"mail-arrived"}]}`

// Each case is a queue's filter, exactly what AWS gets for it, and whether the event above passes. AWS's own
// matcher (event-ruler 2.3.0) gave the same answer for each: RDK_FILTER_CASES=<file> writes them for it.
var heardCases = []struct {
	name, filter, aws string
	want              bool
}{
	{"a text", `{ status: [sent] }`, `{"status":["sent"]}`, true},
	{"another text", `{ status: [draft] }`, `{"status":["draft"]}`, false},
	{"one of several", `{ status: [draft, sent] }`, `{"status":["draft","sent"]}`, true},
	{"an empty text", `{ empty: [""] }`, `{"empty":[""]}`, true},
	{"characters that JSON and HTML escape", `{ note: ['<Fragile> & "dear"'] }`, `{"note":["<Fragile> & \"dear\""]}`, true},
	{"a number", `{ total: [250.0] }`, `{"total":[250]}`, true},
	{"a fraction", `{ price: [10.50] }`, `{"price":[10.5]}`, true},
	{"a number for a text", `{ code: [250] }`, `{"code":[250]}`, false},
	{"a text for a number", `{ total: ["250"] }`, `{"total":["250"]}`, false},
	{"true", `{ paid: [true] }`, `{"paid":[true]}`, true},
	{"false", `{ gift: [false] }`, `{"gift":[false]}`, true},
	{"one of each type", `{ paid: [x, 1, true] }`, `{"paid":["x",1,true]}`, true},
	{"a value for a list, which AWS takes for an item", `{ tags: [gift] }`, `{"tags":["gift"]}`, true},
	{"what is not there", `{ missing: [sent] }`, `{"missing":["sent"]}`, false},

	{"starts_with", `{ status: [{ starts_with: se }] }`, `{"status":[{"prefix":"se"}]}`, true},
	{"starts_with for a number", `{ total: [{ starts_with: "2" }] }`, `{"total":[{"prefix":"2"}]}`, false},
	{"ends_with", `{ status: [{ ends_with: nt }] }`, `{"status":[{"suffix":"nt"}]}`, true},
	{"ends_with another", `{ status: [{ ends_with: x }] }`, `{"status":[{"suffix":"x"}]}`, false},
	{"a star is only a star", `{ status: ["s*t"] }`, `{"status":["s*t"]}`, false},

	{"not", `{ status: [{ not: draft }] }`, `{"status":[{"anything-but":["draft"]}]}`, true},
	{"not, and it is", `{ status: [{ not: [draft, sent] }] }`, `{"status":[{"anything-but":["draft","sent"]}]}`, false},
	{"not a number", `{ total: [{ not: 100 }] }`, `{"total":[{"anything-but":[100]}]}`, true},
	{"not a number, and it is", `{ total: [{ not: 250 }] }`, `{"total":[{"anything-but":[250]}]}`, false},
	{"not true", `{ gift: [{ not: true }] }`, `{"gift":[false]}`, true},
	{"not true, and it is", `{ paid: [{ not: true }] }`, `{"paid":[false]}`, false},
	{"not, for what is not there", `{ missing: [{ not: draft }] }`, `{"missing":[{"anything-but":["draft"]}]}`, false},
	{"not, for a value of another type, which AWS lets through", `{ total: [{ not: draft }] }`, `{"total":[{"anything-but":["draft"]}]}`, true},

	{"has_item", `{ tags: [{ has_item: express }] }`, `{"tags":["express"]}`, true},
	{"has_item, a number", `{ tags: [{ has_item: 7 }] }`, `{"tags":[7]}`, true},
	{"has_item that is not in it", `{ tags: [{ has_item: slow }] }`, `{"tags":["slow"]}`, false},
	{"has_item, one of two", `{ tags: [{ has_item: slow }, { has_item: gift }] }`, `{"tags":["slow","gift"]}`, true},

	{"exists", `{ status: [{ exists: true }] }`, `{"status":[{"exists":true}]}`, true},
	{"exists, for what is not there", `{ missing: [{ exists: true }] }`, `{"missing":[{"exists":true}]}`, false},
	{"exists, for a null", `{ nothing: [{ exists: true }] }`, `{"nothing":[{"exists":true}]}`, true},
	{"exists, for a list", `{ tags: [{ exists: true }] }`, `{"tags":[{"exists":true}]}`, true},
	{"exists, for an empty list, which AWS does not see", `{ none: [{ exists: true }] }`, `{"none":[{"exists":true}]}`, false},
	{"exists, for what has fields, which AWS does not see", `{ delivery: [{ exists: true }] }`, `{"delivery":[{"exists":true}]}`, false},
	{"does not exist", `{ missing: [{ exists: false }] }`, `{"missing":[{"exists":false}]}`, true},
	{"does not exist, and it does", `{ status: [{ exists: false }] }`, `{"status":[{"exists":false}]}`, false},
	{"does not exist, or a value", `{ status: [{ exists: false }, sent] }`, `{"status":[{"exists":false},"sent"]}`, true},
	{"does not exist, or another value", `{ status: [{ exists: false }, draft] }`, `{"status":[{"exists":false},"draft"]}`, false},
	{"does not exist, or a value, for what is not there", `{ missing: [draft, { exists: false }] }`, `{"missing":["draft",{"exists":false}]}`, true},

	{"above", `{ total: [{ above: 200 }] }`, `{"total":[{"numeric":[">",200]}]}`, true},
	{"above the same", `{ total: [{ above: 250 }] }`, `{"total":[{"numeric":[">",250]}]}`, false},
	{"at_least the same", `{ total: [{ at_least: 250 }] }`, `{"total":[{"numeric":[">=",250]}]}`, true},
	{"below", `{ minus: [{ below: 0 }] }`, `{"minus":[{"numeric":["<",0]}]}`, true},
	{"at_most the same", `{ price: [{ at_most: 10.5 }] }`, `{"price":[{"numeric":["<=",10.5]}]}`, true},
	{"at_most less", `{ price: [{ at_most: 10.4 }] }`, `{"price":[{"numeric":["<=",10.4]}]}`, false},
	{"in a range", `{ price: [{ above: 10, at_most: 20 }] }`, `{"price":[{"numeric":[">",10,"<=",20]}]}`, true},
	{"outside a range", `{ price: [{ at_least: 11, below: 20 }] }`, `{"price":[{"numeric":[">=",11,"<",20]}]}`, false},
	{"in one of two ranges", `{ price: [{ below: 5 }, { above: 10 }] }`, `{"price":[{"numeric":["<",5]},{"numeric":[">",10]}]}`, true},
	{"above, for a text", `{ code: [{ above: 1 }] }`, `{"code":[{"numeric":[">",1]}]}`, false},
	{"above, for more digits than AWS compares", `{ long: [{ above: 1 }] }`, `{"long":[{"numeric":[">",1]}]}`, false},
	{"the lowest number that AWS compares", `{ total: [{ above: -9007199254740992 }] }`, `{"total":[{"numeric":[">",-9007199254740992]}]}`, true},
	{"the largest number that AWS compares", `{ total: [{ below: 9007199254740992 }] }`, `{"total":[{"numeric":["<",9007199254740992]}]}`, true},

	{"a field in another", `{ delivery: { country: [NZ] } }`, `{"delivery":{"country":["NZ"]}}`, true},
	{"two levels, and one is wrong", `{ delivery: { country: [NZ], box: { size: [4] } } }`, `{"delivery":{"box":{"size":[4]},"country":["NZ"]}}`, false},
	{"a field in any item of a list", `{ events: { name: [mail-arrived] } }`, `{"events":{"name":["mail-arrived"]}}`, true},
	{"two fields that no one item has", `{ events: { name: [mail-arrived], kind: [a] } }`, `{"events":{"kind":["a"],"name":["mail-arrived"]}}`, false},
	{"two fields, and both pass", `{ status: [sent], total: [{ above: 1 }] }`, `{"status":["sent"],"total":[{"numeric":[">",1]}]}`, true},
	{"two fields, and one is wrong", `{ status: [sent], total: [1] }`, `{"status":["sent"],"total":[1]}`, false},
}

func TestAQueuesFilterIsWhatAWSTakes(t *testing.T) {
	var out strings.Builder
	for _, c := range heardCases {
		h, err := hear(t, c.filter)
		if err != nil {
			t.Errorf("%s: %q %s", c.name, err.Field, err.Summary)
			continue
		}
		names, data := h.Patterns()
		if names != `{"event":["e"]}` || data != c.aws {
			t.Errorf("%s: %s and %s, want %s", c.name, names, data, c.aws)
		}
		if got := matchesPattern(t, data, anEvent); got != c.want {
			t.Errorf("%s: %s lets it through: %v, want %v", c.name, data, got, c.want)
		}
		if strings.Contains(data, "wildcard") || strings.Contains(data, "$or") {
			t.Errorf("%s: %s", c.name, data)
		}
		fmt.Fprintf(&out, "%s\t%s\t%v\n", data, anEvent, c.want)
	}
	if file := os.Getenv("RDK_FILTER_CASES"); file != "" {
		if err := os.WriteFile(file, []byte(out.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTheNamesThatAQueueAsksFor(t *testing.T) {
	h, err := hear(t, "", "placed", "gone")
	if err != nil {
		t.Fatal(err)
	}
	// AWS takes only exact values here.
	if names, data := h.Patterns(); names != `{"event":["gone","placed"]}` || data != "" {
		t.Errorf("%s and %q", names, data)
	}
	if h.Events[0] != "placed" {
		t.Error("it changed the definition's list")
	}
}

func TestWhatAQueuesFilterCannotSay(t *testing.T) {
	long := `{ a: ["` + strings.Repeat("é", 2100) + `"] }` // 4,200 bytes
	for _, c := range []struct{ filter, code, field, says string }{
		{`{ note: [{ contains_text: x }] }`, diag.CodeEventTestInvalid, "filter.note[0]", "contains_text"},
		{`{ note: [{ matches: "a*" }] }`, diag.CodeEventTestInvalid, "filter.note[0]", "matches"},
		{`{ note: [{ wildcard: "a*" }] }`, diag.CodeEventTestInvalid, "filter.note[0]", "wildcard"},
		{`{ total: [{ above: "1" }] }`, diag.CodeEventTestInvalid, "filter.total[0]", "without a number"},
		{`{ total: [{ above: 9, below: 9 }] }`, diag.CodeEventTestInvalid, "filter.total[0]", "no number"},
		{`{ a: { total: [1, { above: 9007199254740993 }] } }`, diag.CodeEventTestInvalid, "filter.a.total[1]", "9007199254740992"},
		{`{ total: [{ above: -9007199254740993 }] }`, diag.CodeEventTestInvalid, "filter.total[0]", "9007199254740992"},
		{`{ total: [{ not: -9007199254740994 }] }`, diag.CodeEventTestInvalid, "filter.total[0]", "9007199254740992"},
		{`{ total: [90071992547409920] }`, diag.CodeEventTestInvalid, "filter.total[0]", "9007199254740992"},
		{`{ total: 5 }`, diag.CodeEventTestInvalid, "filter.total", "list"},
		{`{ total: [] }`, diag.CodeEventTestInvalid, "filter.total", "no event passes"},
		{`{ a.b: [1] }`, diag.CodeEventTestInvalid, "filter.a.b", "dot"},
		{`{ $or: [1] }`, diag.CodeEventTestInvalid, "filter.$or", "AWS"},
		{`{}`, diag.CodeEventTestInvalid, "filter", "mapping of the event's fields"},
		{`{ new: 1 }`, diag.CodeEventTestInvalid, "filter.new", ""},
		{long, diag.CodeEventFilterTooLarge, "filter", "4096"},
	} {
		_, err := hear(t, c.filter)
		if err == nil || err.Code != c.code || err.Field != c.field || !strings.Contains(err.Summary, c.says) || err.Hint == "" {
			t.Errorf("%.60s: %+v", c.filter, err)
		}
	}
}

func TestTheNamesAloneCanBeTooLong(t *testing.T) {
	names := func(n int) map[string]any {
		var out []string
		for i := range n {
			out = append(out, fmt.Sprintf("e%063d", i))
		}
		return map[string]any{EventsField: out}
	}
	if _, err := ParseHeard(names(60)); err != nil {
		t.Errorf("60 names fit: %+v", err)
	}
	_, err := ParseHeard(names(62))
	if err == nil || err.Code != diag.CodeEventFilterTooLarge || err.Field != EventsField || !strings.Contains(err.Summary, "4096") || err.Hint == "" {
		t.Errorf("62 names: %+v", err)
	}
}

// AWS counts both filters together, in bytes.
func TestTheSizeOfAQueuesFilter(t *testing.T) {
	const beside = len(`{"event":["e"]}`) + len(`{"a":[""]}`)
	for size, fits := range map[int]bool{4096: true, 4097: false} {
		if _, err := hear(t, `{ a: ["`+strings.Repeat("x", size-beside)+`"] }`); (err == nil) != fits {
			t.Errorf("%d bytes: %+v", size, err)
		}
	}
}

func TestAFilterIsHeldToTheEventsShape(t *testing.T) {
	const reshape = `
event: e
on: [changed]
reshape:
  source: shop
  size: 3
  gift: true
  country: ${new.country}
  total: { now: "${new.total}", was: "${old.total}", unit: cent }
  words: [a, "${new.word}"]
  sizes: [1, 2]
  lines: [{ name: x }, { price: 5 }]
`
	shape := parsed(t, reshape).Shape
	for _, c := range []struct{ filter, code, field, says string }{
		{`{ country: [NZ], total: { now: [{ above: 200 }], unit: [cent] } }`, "", "", ""},
		{`{ country: { code: [NZ] } }`, "", "", ""}, // what is in the row is not known here
		{`{ country: [{ has_item: NZ }] }`, "", "", ""},
		{`{ words: [{ has_item: 7 }] }`, "", "", ""},
		{`{ sizes: [{ has_item: 2 }, { exists: true }] }`, "", "", ""},
		{`{ lines: { name: [x], price: [{ above: 1 }] } }`, "", "", ""},
		{`{ size: [x, 3] }`, diag.CodeEventTestInvalid, "filter.size[0]", "text"},
		{`{ gift: [{ not: true }], source: [{ exists: true }, { starts_with: s }] }`, "", "", ""},

		{`{ missing: [NZ] }`, diag.CodeEventFieldUnknown, "filter.missing", `"e"`},
		{`{ total: { then: [1] } }`, diag.CodeEventFieldUnknown, "filter.total.then", `"e"`},
		{`{ source: { x: [1] } }`, diag.CodeEventFieldUnknown, "filter.source.x", `"e"`},
		{`{ lines: { size: [1] } }`, diag.CodeEventFieldUnknown, "filter.lines.size", `"e"`},
		{`{ new: { country: [NZ] } }`, diag.CodeEventFieldUnknown, "filter.new", `"e"`},
		{`{ total: [{ above: 200 }] }`, diag.CodeEventTestInvalid, "filter.total[0]", "other fields"},
		{`{ lines: [{ exists: true }] }`, diag.CodeEventTestInvalid, "filter.lines[0]", "other fields"},
		{`{ source: [{ above: 200 }] }`, diag.CodeEventTestInvalid, "filter.source[0]", "a number"},
		{`{ size: ["3"] }`, diag.CodeEventTestInvalid, "filter.size[0]", "a text"},
		{`{ size: [{ starts_with: "3" }] }`, diag.CodeEventTestInvalid, "filter.size[0]", "a text"},
		{`{ gift: [1] }`, diag.CodeEventTestInvalid, "filter.gift[0]", "a number"},
		{`{ size: [{ not: x }] }`, diag.CodeEventTestInvalid, "filter.size[0]", "a text"},
		{`{ source: [{ has_item: shop }] }`, diag.CodeEventTestInvalid, "filter.source[0]", "not a list"},
		{`{ sizes: [1] }`, diag.CodeEventTestInvalid, "filter.sizes[0]", "is a list"},
		{`{ sizes: [{ has_item: x }] }`, diag.CodeEventTestInvalid, "filter.sizes[0]", "a text"},
	} {
		h, err := hear(t, c.filter)
		if err != nil {
			t.Errorf("%s: %+v", c.filter, err)
			continue
		}
		err = h.CheckShape("e", shape)
		if c.code == "" {
			if err != nil {
				t.Errorf("%s: %+v", c.filter, err)
			}
			continue
		}
		if err == nil || err.Code != c.code || err.Field != c.field || !strings.Contains(err.Summary, c.says) || err.Hint == "" {
			t.Errorf("%s: %+v", c.filter, err)
		}
	}
}

// The event that the design works through, from the table's row to the queue's filter.
func TestTheQueueOfTheDesign(t *testing.T) {
	e := parsed(t, example)
	h, err := hear(t, `{ total: { now: [{ above: 200 }] } }`, "order-needs-review")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.CheckShape(e.Name, e.Shape); err != nil {
		t.Errorf("%+v", err)
	}
	_, data := h.Patterns()
	for total, want := range map[string]bool{"250": true, "200": false, "150.5": false} {
		event, _ := e.Write(record(t, order(total), order("80")))
		if got := matchesPattern(t, data, string(event)); got != want {
			t.Errorf("%s: %v", event, got)
		}
	}
}

// The one connection of a step function is for either end of the bus, and its settings say for which.
func TestTheTwoSortsOfAStepFunctionsEntries(t *testing.T) {
	sent, heard, err := ParseStep(map[string]any{"event": "closed"})
	if err != nil || heard != nil || sent == nil || sent.Name != "closed" || !sent.BySteps() {
		t.Errorf("%+v, %+v, %+v", sent, heard, err)
	}
	sent, heard, err = ParseStep(map[string]any{"events": []string{"placed"}, "retry_policy": "brief", "filter": map[string]any{"total": []any{1}}})
	if err != nil || sent != nil || heard == nil || heard.Events[0] != "placed" || heard.Retry != "brief" || heard.Filter == nil {
		t.Errorf("%+v, %+v, %+v", sent, heard, err)
	}
	if s, err := parse(t, "event: gone\non: [removed]\nreshape: { id: '${old.id}' }"); err != nil || s.BySteps() {
		t.Errorf("a table's event is one of steps: %+v, %+v", s, err)
	}
	for _, c := range []struct {
		settings          map[string]any
		code, field, says string
	}{
		{map[string]any{}, diag.CodeEventEntryUnclear, "events", "neither"},
		{map[string]any{"event": "a", "events": []string{"b"}}, diag.CodeEventEntryUnclear, "event", "both"},
		{map[string]any{"event": "a", "filter": map[string]any{}}, diag.CodeEventEntryUnclear, "filter", "only for events that start a job"},
		{map[string]any{"event": "a", "retry_policy": "brief"}, diag.CodeEventEntryUnclear, "retry_policy", "only for events that start a job"},
		{map[string]any{"event": "a", "alarm_policy": "loud"}, diag.CodeEventEntryUnclear, "alarm_policy", "only for events that start a job"},
		{map[string]any{"events": []string{"b"}, "filter": map[string]any{}}, diag.CodeEventTestInvalid, "filter", ""},
	} {
		if _, _, err := ParseStep(c.settings); err == nil || err.Code != c.code || err.Field != c.field || !strings.Contains(err.Summary, c.says) || err.Hint == "" {
			t.Errorf("%v: %+v", c.settings, err)
		}
	}
}
