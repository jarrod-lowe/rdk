package events

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/dynamodbtable/relay/rows"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// The other end of a bus: which events a queue gets, or start the jobs of a step function. AWS does all of its tests.

// EventsField is the setting of a connection with the names of the events that the definition gets.
const EventsField = "events"

// NameAttribute is what the relay calls the event's name in what is beside an event, and so
// what a subscriber picks events by.
const NameAttribute = "event"

// Heard is one entry of a queue's connection to a bus, or a step function's.
type Heard struct {
	Bus string
	// Entry is which entry for the bus it is, from 0.
	Entry  int
	Events []string
	Filter map[string]rows.Field // nil for all of them
	// Retry and Alarm are the names of entries of the policy, or empty.
	Retry, Alarm string
}

// At is a field of the entry, as a message names it.
func (h Heard) At(field string) string {
	return fmt.Sprintf("connections.%s[%d].%s", h.Bus, h.Entry, field)
}

// Key tells the entries of one definition apart, in rdk's own names.
func (h Heard) Key() string { return fmt.Sprintf("%s/%d", h.Bus, h.Entry) }

// HeardSettings are the settings of a queue's connection to a bus, before the kind's own.
func HeardSettings(connection []schema.Field) []schema.Field {
	return append([]schema.Field{
		{Name: EventsField, Type: schema.ListType, Required: true, Unique: true, NotEmpty: true,
			Item:        &schema.Field{Type: schema.IdentifierType, MaxLen: maxName, Description: "The name of an event that is sent to the bus.", Example: "order-placed"},
			Description: "The names of the events that the queue gets. A table or a step function of this project has to send each of them to the bus.",
			Example:     "[order-placed]"},
		{Name: filterField, Type: schema.FreeType, LessSafe: schema.NoneLessSafe,
			Description: "Tests of what is in the event, as reshape wrote it. Every field that is listed has to pass, and has a list where one test is enough: " +
				"a value, or starts_with, ends_with, not, has_item, exists, above, at_least, below or at_most. AWS does them, and takes 4,096 bytes in all. A number over 9,007,199,254,740,992, or with more than about 16 digits, passes no number test: test it in the table's refine. Default: every event with one of the names.",
			Example: "{ total: [{ above: 200 }] }"},
	}, connection...)
}

// StepSettings are the settings of a step function's connection to a bus, before the kind's own: those of a queue's, for
// the events that start its jobs, and event in their place for one that its steps send. ParseStep says which an entry is.
func StepSettings(connection []schema.Field) []schema.Field {
	heard := HeardSettings(connection)
	heard[0].Required = false
	heard[0].Description = "The names of the events that start a job, each one job. A table or another step function of this project has to send each of them to the bus."
	return append([]schema.Field{{Name: NameField, Type: schema.IdentifierType, MaxLen: maxName,
		Description: "The name of an event that the steps send, in an entry of its own, which has nothing else. No other entry for the bus can have it, of this definition or another. The steps write what is in it.",
		Example:     "account-closed"}}, heard...)
}

// SentByStep is the change of an event that a step sent. Nothing happened to a row, and what is beside an event has to
// have each of its parts: see the relay and the queue's runtime.
const SentByStep = "sent"

// BySteps says that steps send it, and no table.
func (s Sent) BySteps() bool { return len(s.On) == 1 && s.On[0] == SentByStep }

// ParseStep reads one entry of a step function's connection: what the steps send, or what starts a job. One of the two
// is nil.
func ParseStep(settings map[string]any) (*Sent, *Heard, *schema.FieldError) {
	name, sends := settings[NameField].(string)
	_, listens := settings[EventsField]
	wrong := func(field, summary, hint string) (*Sent, *Heard, *schema.FieldError) {
		return nil, nil, &schema.FieldError{Code: diag.CodeEventEntryUnclear, Field: field, Summary: summary, Hint: hint}
	}
	if sends == listens {
		summary := "has both event, for what the steps send, and events, for what starts a job"
		if !sends {
			return wrong(EventsField, "is not there, and neither is event, so nothing says what the connection is for", "write events: [<name>] for events that start a job, or event: <name> for one that the steps send")
		}
		return wrong(NameField, summary, "make two entries of it")
	}
	if listens {
		h, err := ParseHeard(settings)
		if err != nil {
			return nil, nil, err
		}
		return nil, &h, nil
	}
	for _, other := range []string{filterField, RetryField, AlarmField} {
		if _, given := settings[other]; given {
			return wrong(other, "is only for events that start a job, and this entry is for one that the steps send", "remove it. A step says itself how it tries again, in Retry")
		}
	}
	// What is in it is not known here, as expressions make it. So any test of it can pass.
	return &Sent{Event: rows.Event{Name: name, On: []string{SentByStep}, Shape: rows.Shape{From: []string{SentByStep}}}}, nil, nil
}

// ParseHeard reads the settings of one entry, which are right as HeardSettings describes them.
func ParseHeard(settings map[string]any) (Heard, *schema.FieldError) {
	var h Heard
	h.Events, _ = settings[EventsField].([]string)
	h.Retry, _ = settings[RetryField].(string)
	h.Alarm, _ = settings[AlarmField].(string)
	if raw, given := settings[filterField]; given {
		fields, err := fieldsOf(filterField, raw, queueBlock)
		if err != nil {
			return Heard{}, err
		}
		if err := checkNumbers(filterField, fields); err != nil {
			return Heard{}, err
		}
		h.Filter = fields
	}
	names, data := h.Patterns()
	switch size := len(names) + len(data); {
	case size <= MaxPattern:
	case data == "":
		return Heard{}, &schema.FieldError{Code: diag.CodeEventFilterTooLarge, Field: EventsField,
			Summary: fmt.Sprintf("comes to %d bytes for AWS, and the limit is %d", size, MaxPattern),
			Hint:    "name fewer events, and put the others in another entry"}
	default:
		return Heard{}, &schema.FieldError{Code: diag.CodeEventFilterTooLarge, Field: filterField,
			Summary: fmt.Sprintf("comes to %d bytes for AWS, with the names of the events, and the limit is %d", size, MaxPattern),
			Hint:    "make it shorter. A field in the event that says what the long list says is best: the table's reshape can have it"}
	}
	return h, nil
}

func inOrder(fields map[string]rows.Field) []string { return slices.Sorted(maps.Keys(fields)) }

// maxWhole is the largest whole number that AWS's filter compares exactly:
// https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-create-pattern-operators.html
const maxWhole = 1 << 53

// checkNumbers refuses the numbers that AWS refuses. valueOf has already refused a fraction with too many digits.
func checkNumbers(at string, fields map[string]rows.Field) *schema.FieldError {
	for _, name := range inOrder(fields) {
		f := fields[name]
		if f.Fields != nil {
			if err := checkNumbers(at+"."+name, f.Fields); err != nil {
				return err
			}
		}
		for i, t := range f.Any {
			item := fmt.Sprintf("%s.%s[%d]", at, name, i)
			var numbers []string
			for _, bound := range []*string{t.Above, t.AtLeast, t.Below, t.AtMost} {
				if bound != nil {
					numbers = append(numbers, *bound)
				}
			}
			if len(numbers) == 2 && !less(numbers[0], numbers[1]) {
				return testWrong(item, "is a range that no number is in", "the first number of a range has to be less than the second: { above: 10, below: 20 }. For one number, write the number itself")
			}
			for _, v := range slices.Concat(t.Not, values(t.Equals), values(t.HasItem)) {
				if v.Type == rows.Number {
					numbers = append(numbers, v.Text)
				}
			}
			for _, n := range numbers {
				if size, _ := strconv.ParseFloat(strings.TrimPrefix(n, "-"), 64); size > maxWhole || size == maxWhole && strings.TrimPrefix(n, "-") != strconv.Itoa(maxWhole) {
					return testWrong(item, fmt.Sprintf("has a number that is more than %d, and AWS compares none like that", maxWhole), "send it as a text, or test it in the refine of the table's event")
				}
			}
		}
	}
	return nil
}

func values(v *rows.Value) []rows.Value {
	if v == nil {
		return nil
	}
	return []rows.Value{*v}
}

func less(a, b string) bool {
	x, _ := strconv.ParseFloat(a, 64)
	y, _ := strconv.ParseFloat(b, 64)
	return x < y
}

// Patterns are the two filters of the subscriber, which an event has to pass both: of its name, and of what
// is in it. The second is empty if there are no tests.
func (h Heard) Patterns() (names, data string) {
	names = filterOf(object{NameAttribute: slices.Sorted(slices.Values(h.Events))}).text
	if h.Filter != nil {
		data = filterOf(eventPattern(h.Filter)).text
	}
	return names, data
}

// eventPattern is the tests as AWS takes them. A list of tests is one there too, where one is enough, so
// this never needs $or.
func eventPattern(fields map[string]rows.Field) object {
	out := object{}
	for name, f := range fields {
		if f.Fields != nil {
			out[name] = eventPattern(f.Fields)
			continue
		}
		var tests []any
		for _, t := range f.Any {
			tests = append(tests, eventTest(t))
		}
		out[name] = tests
	}
	return out
}

func eventTest(t rows.Test) any {
	switch {
	case t.Equals != nil:
		return inEvent(*t.Equals)
	case t.HasItem != nil: // AWS looks at each item of a list as it does at a value
		return inEvent(*t.HasItem)
	case t.StartsWith != nil:
		return object{"prefix": *t.StartsWith}
	case t.EndsWith != nil:
		return object{"suffix": *t.EndsWith}
	case t.Exists != nil:
		return object{"exists": *t.Exists}
	case t.Not != nil && t.Not[0].Type == rows.Bool:
		return !t.Not[0].True
	case t.Not != nil:
		var not []any
		for _, v := range t.Not {
			not = append(not, inEvent(v))
		}
		return object{"anything-but": not}
	}
	var numeric []any
	for _, bound := range []struct {
		is string
		n  *string
	}{{">", t.Above}, {">=", t.AtLeast}, {"<", t.Below}, {"<=", t.AtMost}} {
		if bound.n != nil {
			numeric = append(numeric, bound.is, json.Number(*bound.n))
		}
	}
	return object{"numeric": numeric}
}

// inEvent is a value as it is in an event: a number is a number there.
func inEvent(v rows.Value) any {
	if v.Type == rows.Number {
		return json.Number(v.Text)
	}
	return plain(v)
}

// CheckShape says what is wrong with the filter for an event of this shape. What a reference to the row
// gives is not known here, so any test of that is right.
func (h Heard) CheckShape(event string, shape rows.Shape) *schema.FieldError {
	return checkShape(filterField, event, h.Filter, []rows.Shape{shape})
}

// checkShape checks tests of the fields in something that is one of these shapes: a list can have several.
func checkShape(at, event string, fields map[string]rows.Field, in []rows.Shape) *schema.FieldError {
	for _, name := range inOrder(fields) {
		field, f := at+"."+name, fields[name]
		var is []rows.Shape
		var have []string
		for _, s := range in {
			if s.From != nil {
				is = append(is, s)
			}
			if inner, ok := s.Fields[name]; ok {
				is = append(is, inner)
			}
			have = slices.AppendSeq(have, maps.Keys(s.Fields))
		}
		if len(is) == 0 {
			slices.Sort(have)
			hint := "it has no fields in it there"
			if len(have) > 0 {
				hint = "it has " + strings.Join(slices.Compact(have), ", ") + " there"
			}
			return &schema.FieldError{Code: diag.CodeEventFieldUnknown, Field: field,
				Summary: fmt.Sprintf("is a field that the event %q does not have", event),
				Hint:    hint + ". Add the field to the event's reshape, or test another. Every event of an entry needs each field of its filter, so give an event with other fields an entry of its own"}
		}
		items, list := unlisted(is)
		if f.Fields != nil {
			if err := checkShape(field, event, f.Fields, items); err != nil {
				return err
			}
			continue
		}
		for i, t := range f.Any {
			if problem, hint := cannotPass(t, items, list); problem != "" {
				return testWrong(fmt.Sprintf("%s[%d]", field, i), fmt.Sprintf("can never pass for the event %q: %s", event, problem), hint)
			}
		}
	}
	return nil
}

// unlisted is what is in the shapes, where each item of a list counts, as it does to AWS. list says that all
// of them are lists.
func unlisted(in []rows.Shape) (items []rows.Shape, list bool) {
	list = true
	for _, s := range in {
		if s.Items == nil {
			items, list = append(items, s), false
			continue
		}
		inner, _ := unlisted(s.Items)
		items = append(items, inner...)
	}
	return items, list
}

// cannotPass says why no value of these shapes passes the test, or nothing.
func cannotPass(t rows.Test, is []rows.Shape, list bool) (problem, hint string) {
	if slices.ContainsFunc(is, func(s rows.Shape) bool { return s.From != nil }) {
		return "", ""
	}
	types := map[string]bool{}
	for _, s := range is {
		if s.Fixed != nil {
			types[s.Fixed.Type] = true
		}
	}
	if len(types) == 0 {
		return "the field has other fields in it, and no value", "test one of those, inside it: { total: { now: [{ above: 200 }] } }"
	}
	var want string
	switch {
	case t.Exists != nil:
		return "", ""
	case t.HasItem != nil && !list:
		return "the field is not a list", "write the value alone, without has_item"
	case (t.Equals != nil || t.Not != nil) && list:
		return "the field is a list", "test its items with has_item"
	case t.HasItem != nil:
		want = t.HasItem.Type
	case t.Equals != nil:
		want = t.Equals.Type
	case t.Not != nil:
		want = t.Not[0].Type
	case t.StartsWith != nil, t.EndsWith != nil:
		want = rows.Text
	default:
		want = rows.Number
	}
	if types[want] {
		return "", ""
	}
	words := map[string]string{rows.Text: "a text", rows.Number: "a number", rows.Bool: "true or false"}
	return "it asks for " + words[want] + ", and the reshape of the event has something else there", "give the test and the event's reshape the same type of value. A number in quotes is a text"
}
