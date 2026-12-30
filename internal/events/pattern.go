package events

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/kind/dynamodbtable/relay/rows"
)

// What Lambda takes for one trigger:
// https://docs.aws.amazon.com/lambda/latest/dg/invocation-eventfiltering.html
// https://docs.aws.amazon.com/lambda/latest/api/API_Filter.html
const (
	maxFilters = 5
	MaxPattern = 4096
	// MaxCombinations is what EventBridge says of $or in a filter. Lambda's documentation has no
	// number, and says that its rules are the same.
	MaxCombinations = 1000
)

// object is a part of a pattern.
type object = map[string]any

// or is a pattern that any one of several passes.
func or(any []object) object {
	if len(any) == 1 {
		return any[0]
	}
	return object{"$or": any}
}

func exists(yes bool) []any { return []any{object{"exists": yes}} }

// filter is a pattern, and how much of AWS's limits it takes.
type filter struct {
	pattern      object
	text         string
	combinations int
}

func filterOf(pattern object) filter {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(pattern) // cannot fail: all of it is texts, true and false
	return filter{pattern, strings.TrimSuffix(b.String(), "\n"), combinations(pattern)}
}

func (f filter) fits() bool { return len(f.text) <= MaxPattern && f.combinations <= MaxCombinations }

// combinations is how many patterns without $or this one stands for.
func combinations(v any) int {
	n := 1
	o, _ := v.(object)
	for key, inner := range o {
		if any, is := inner.([]object); is && key == "$or" {
			sum := 0
			for _, one := range any {
				sum += combinations(one)
			}
			n *= sum
		} else {
			n *= combinations(inner)
		}
		n = min(n, MaxCombinations+1) // enough to know, and never too large for an int
	}
	return n
}

// Fits says how large the event's own filter is, and whether AWS takes it.
func Fits(e rows.Event, key string) (size, combinations int, ok bool) {
	f := filterOf(patternOf(e, key))
	return len(f.text), f.combinations, f.fits()
}

// Filters are the filters of the trigger that runs the relay. A change of a row that gives one of the
// events passes one of them. Others can, as the relay does every test again. None at all means
// that every change passes. key is the table's partition key.
func Filters(events []rows.Event, key string) []string {
	var all []filter
	add := func(to []filter, f filter) []filter {
		if slices.ContainsFunc(to, func(have filter) bool { return have.text == f.text }) {
			return to
		}
		return append(to, f)
	}
	var wide []filter // the same events by on alone
	for _, e := range events {
		p := patternOf(e, key)
		if len(p) == 0 {
			return nil
		}
		all = add(all, filterOf(p))
		wide = add(wide, filterOf(onPattern(e.On, key)))
	}
	shared, ok := share(all)
	if !ok {
		shared, ok = share(wide)
	}
	if !ok {
		return nil // unreachable: there are only a few sorts of on, and they are short
	}
	var out []string
	for _, f := range shared {
		out = append(out, f.text)
	}
	slices.Sort(out)
	return out
}

// share puts the filters in as many as AWS takes. ok is false if they do not fit.
func share(all []filter) ([]filter, bool) {
	if len(all) <= maxFilters {
		return all, !slices.ContainsFunc(all, func(f filter) bool { return !f.fits() })
	}
	// The largest first, each to where there is the most room.
	sorted := slices.Clone(all)
	slices.SortStableFunc(sorted, func(a, b filter) int { return len(b.text) - len(a.text) })
	groups := make([][]object, maxFilters)
	out := make([]filter, maxFilters)
	for _, f := range sorted {
		smallest := 0
		for i := range out {
			if len(out[i].text) < len(out[smallest].text) {
				smallest = i
			}
		}
		groups[smallest] = append(groups[smallest], f.pattern)
		out[smallest] = filterOf(or(groups[smallest]))
		if !out[smallest].fits() {
			return nil, false
		}
	}
	return out, true
}

// images are what a record of the stream calls the two copies.
var images = map[string]string{rows.New: "NewImage", rows.Old: "OldImage"}

// onPattern is what the values of on come to: which copies of the row the record has, by whether the
// partition key is in them, as AWS can only test fields. It cannot tell expired from removed.
func onPattern(on []string, key string) object {
	there := func(is bool, copyName string, p object) object {
		p[images[copyName]] = object{key: object{rows.Text: exists(is)}}
		return p
	}
	added, changed := slices.Contains(on, rows.Added), slices.Contains(on, rows.Changed)
	gone := slices.Contains(on, rows.Removed) || slices.Contains(on, rows.Expired)
	record := func(p object) object { return object{"dynamodb": p} }
	switch {
	case added && changed && gone:
		return object{}
	case added && changed:
		return record(there(true, rows.New, object{}))
	case changed && gone:
		return record(there(true, rows.Old, object{}))
	case added && gone:
		return or([]object{record(there(false, rows.Old, object{})), record(there(false, rows.New, object{}))})
	case changed:
		return record(there(true, rows.Old, there(true, rows.New, object{})))
	case added:
		return record(there(false, rows.Old, there(true, rows.New, object{})))
	}
	return record(there(true, rows.Old, there(false, rows.New, object{})))
}

// patternOf is on and filter of one event.
func patternOf(e rows.Event, key string) object {
	p := onPattern(e.On, key)
	if e.Filter == nil {
		return p
	}
	// With tests of a copy, every value of on has that copy, so there is a record with fields.
	record := object{}
	if r, ok := p["dynamodb"].(object); ok {
		record = r
	}
	for copyName, tests := range map[string]map[string]rows.Field{rows.New: e.Filter.New, rows.Old: e.Filter.Old} {
		if len(tests) == 0 {
			continue
		}
		image := fieldsPattern(tests)
		if of, ok := record[images[copyName]].(object); ok {
			if _, tested := image[key]; !tested { // a test of the key has it there too
				image[key] = of[key]
			}
		}
		record[images[copyName]] = image
	}
	return object{"dynamodb": record}
}

func fieldsPattern(fields map[string]rows.Field) object {
	out := object{}
	for name, f := range fields {
		if f.Fields != nil {
			out[name] = object{rows.Map: fieldsPattern(f.Fields)}
		} else {
			out[name] = anyOf(f.Any)
		}
	}
	return out
}

// anyOf is a pattern that a field passes with one of the tests. Each type that a value can have is a
// field of its own to AWS, so tests of several types are alternatives.
func anyOf(tests []rows.Test) object {
	byType := map[string][]any{}
	add := func(kind string, test any) {
		if !slices.ContainsFunc(byType[kind], func(have any) bool { return fmt.Sprint(have) == fmt.Sprint(test) }) {
			byType[kind] = append(byType[kind], test)
		}
	}
	inList := map[string][]any{}
	missing := false
	for _, t := range tests {
		switch {
		case t.Equals != nil:
			add(t.Equals.Type, plain(*t.Equals))
		case t.StartsWith != nil:
			add(rows.Text, object{"prefix": *t.StartsWith})
		case t.EndsWith != nil:
			add(rows.Text, object{"suffix": *t.EndsWith})
		case t.Not != nil && t.Not[0].Type == rows.Bool:
			add(rows.Bool, !t.Not[0].True)
		case t.Not != nil:
			var not []any
			for _, v := range t.Not {
				not = append(not, plain(v))
			}
			add(t.Not[0].Type, object{"anything-but": not})
		case t.HasItem != nil:
			inList[t.HasItem.Type] = append(inList[t.HasItem.Type], plain(*t.HasItem))
		case *t.ExistsSimple:
			for _, kind := range simple {
				add(kind, object{"exists": true})
			}
		default:
			missing = true
		}
	}
	var out []object
	for _, kind := range simple {
		if len(byType[kind]) > 0 {
			out = append(out, object{kind: byType[kind]})
		}
		if len(inList[kind]) > 0 {
			out = append(out, object{rows.List: object{kind: inList[kind]}})
			if kind != rows.Bool { // there is no set of those
				out = append(out, object{kind + "S": inList[kind]})
			}
		}
	}
	if missing {
		none := object{}
		for _, kind := range simple {
			none[kind] = exists(false)
		}
		out = append(out, none)
	}
	return or(out)
}

var simple = []string{rows.Text, rows.Number, rows.Bool}

// plain is a value as it is in the stream: a number is a text there.
func plain(v rows.Value) any {
	if v.Type == rows.Bool {
		return v.True
	}
	return v.Text
}
