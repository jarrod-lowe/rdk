package connect

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

func sending(name string, conns ...parse.Connection) parse.Definition {
	d := def("dynamodb-table", name, name+".yaml", conns...)
	for k, v := range map[string]any{"description": "d", "partition_key": "PK", "sort_key": "SK", "expiry": "ttl"} {
		d.Attrs[k] = v
	}
	return d
}

func eventTo(bus string, entry int, event string) parse.Connection {
	return parse.Connection{Target: bus, Entry: entry, Settings: map[string]any{"event": event,
		"filter":  map[string]any{"new": map[string]any{"kind": []any{event}}},
		"reshape": map[string]any{"id": "${new.id}", "who": map[string]any{"name": "${new.name}"}, "source": "shop"}}}
}

func bus(name string) parse.Definition {
	d := def("event-bus", name, name+".yaml")
	d.Attrs["description"] = "d"
	return d
}

// What the queue's connection is to use: the names of the events on a bus, and the shape of each.
func TestTheEventsOnABus(t *testing.T) {
	bad := eventTo("events", 2, "wrong")
	bad.Settings["on"] = []any{"never"}
	defs := WithConnections([]parse.Definition{bus("events"), bus("other"),
		sending("orders", eventTo("events", 0, "placed"), eventTo("events", 1, "gone"), bad, eventTo("nowhere", 0, "x")),
		sending("people", eventTo("events", 0, "joined"), eventTo("other", 0, "placed"))}, kind.Lookup)
	got := map[string][]string{}
	for on, sent := range EventsOn(defs, kind.Lookup) {
		for _, e := range sent {
			var fields []string
			for name := range e.Shape.Fields {
				fields = append(fields, name)
			}
			slices.Sort(fields)
			got[on] = append(got[on], e.Name+" of "+e.Sender+" in "+e.File+": "+strings.Join(fields, " "))
		}
	}
	want := map[string][]string{
		"events": {"gone of orders in orders.yaml: id source who", "joined of people in people.yaml: id source who", "placed of orders in orders.yaml: id source who"},
		"other":  {"placed of people in people.yaml: id source who"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Error(diff)
	}
}

func TestOneNameForTwoEventsOfABus(t *testing.T) {
	defs := WithConnections([]parse.Definition{bus("events"), bus("other"),
		sending("orders", eventTo("events", 0, "placed"), eventTo("other", 0, "joined")),
		sending("people", eventTo("events", 0, "joined"), eventTo("events", 1, "placed"))}, kind.Lookup)
	_, ds := resolve(defs, kind.Lookup)
	d := only(t, ds, diag.CodeEventNameTaken)
	if d.File != "people.yaml" || d.Field != "connections.events[1].event" || !strings.Contains(d.Summary, `"orders" in orders.yaml`) {
		t.Errorf("%+v", d)
	}
}

func TestOnlyATableSendsToABusAndOnlyToThat(t *testing.T) {
	lambda := def("lambda", "api", "api.yaml", conn("events", map[string]any{"event": "x"}))
	queue := def("queue", "jobs", "jobs.yaml")
	queue.Attrs["description"] = "d"
	for name, defs := range map[string][]parse.Definition{
		"a function to a bus": {bus("events"), lambda},
		"a table to a queue":  {queue, sending("orders", conn("jobs", nil))},
	} {
		_, ds := resolve(WithConnections(defs, kind.Lookup), kind.Lookup)
		if len(ds) == 0 || slices.ContainsFunc(ds, func(d diag.Diagnostic) bool { return d.Code == diag.CodeInternal || d.Summary == "" }) {
			t.Errorf("%s: %+v", name, ds)
		}
	}
	// It need not connect to anything.
	if _, ds := resolve([]parse.Definition{sending("orders")}, kind.Lookup); len(ds) > 0 {
		t.Error(ds)
	}
}

func listening(name string, conns ...parse.Connection) parse.Definition {
	d := def("queue", name, name+".yaml", conns...)
	d.Attrs["description"] = "d"
	return d
}

func eventsFrom(bus string, entry int, filter map[string]any, names ...string) parse.Connection {
	var asked []any
	for _, n := range names {
		asked = append(asked, n)
	}
	settings := map[string]any{"events": asked}
	if filter != nil {
		settings["filter"] = filter
	}
	return parse.Connection{Target: bus, Entry: entry, Settings: settings}
}

// What a queue asks for is held against what the tables send.
func TestWhatAQueueAsksOfABus(t *testing.T) {
	is := func(v any) []any { return []any{v} }
	bad := eventTo("events", 2, "wrong")
	bad.Settings["on"] = []any{"never"}
	tables := []parse.Definition{bus("events"), bus("other"), bus("quiet"),
		sending("orders", eventTo("events", 0, "placed"), eventTo("events", 1, "gone"), bad), sending("people", eventTo("other", 0, "joined"))}
	fields := func(name string, tests []any) map[string]any { return map[string]any{name: tests} }
	for name, c := range map[string]struct {
		queue                   parse.Definition
		code, field, says, hint string
	}{
		"all is well":                 {queue: listening("jobs", eventsFrom("events", 0, map[string]any{"source": is("shop"), "who": fields("name", is("x"))}, "placed", "gone"), eventsFrom("other", 0, nil, "joined"))},
		"one name on two buses":       {queue: listening("jobs", eventsFrom("events", 0, nil, "placed"), eventsFrom("other", 0, nil, "joined"))},
		"nothing sends it":            {listening("jobs", eventsFrom("events", 0, nil, "gone", "place")), diag.CodeEventUnknown, "connections.events[0].events[1]", `"place"`, `did you mean "placed"?`},
		"it is on another bus":        {listening("jobs", eventsFrom("events", 0, nil, "joined")), diag.CodeEventUnknown, "connections.events[0].events[0]", `"events"`, "gone, placed"},
		"a bus that nothing sends to": {listening("jobs", eventsFrom("quiet", 0, nil, "placed")), diag.CodeEventUnknown, "connections.quiet[0].events[0]", `"quiet"`, "no table sends anything to quiet"},
		"twice":                       {listening("jobs", eventsFrom("events", 0, nil, "placed"), eventsFrom("events", 1, fields("source", is("shop")), "gone", "placed")), diag.CodeEventTwice, "connections.events[1].events[1]", `"connections.events[0].events"`, "one of them"},
		"a field that it does not have": {listening("jobs", eventsFrom("events", 0, map[string]any{"who": fields("age", is(1))}, "placed")),
			diag.CodeEventFieldUnknown, "connections.events[0].filter.who.age", `"orders" in orders.yaml`, "it has name there"},
		"a test that never passes": {listening("jobs", eventsFrom("events", 0, fields("source", is(map[string]any{"above": 1})), "placed")),
			diag.CodeEventTestInvalid, "connections.events[0].filter.source[0]", "can never pass", ""},
		"a test that AWS does not have": {listening("jobs", eventsFrom("events", 0, fields("source", is(map[string]any{"matches": "a*"})), "placed")),
			diag.CodeEventTestInvalid, "connections.events[0].filter.source[0]", "matches", ""},
	} {
		_, ds := resolve(WithConnections(append(slices.Clone(tables), c.queue), kind.Lookup), kind.Lookup)
		ds = slices.DeleteFunc(ds, func(d diag.Diagnostic) bool { return d.File == "orders.yaml" }) // the wrong one's own
		if c.code == "" {
			if len(ds) > 0 {
				t.Errorf("%s: %+v", name, ds)
			}
			continue
		}
		if len(ds) != 1 || ds[0].Code != c.code || ds[0].File != "jobs.yaml" || ds[0].Field != c.field || !strings.Contains(ds[0].Summary, c.says) || !strings.Contains(ds[0].Hint, c.hint) {
			t.Errorf("%s: %+v", name, ds)
		}
	}
	// An entry that is wrong has an error of its own, which is enough.
	_, ds := resolve(WithConnections(append(slices.Clone(tables), listening("jobs", eventsFrom("events", 0, nil, "wrong"))), kind.Lookup), kind.Lookup)
	if slices.ContainsFunc(ds, func(d diag.Diagnostic) bool { return d.File != "orders.yaml" }) || len(ds) == 0 {
		t.Errorf("%+v", ds)
	}
}

func TestAQueueConnectsOnlyToABus(t *testing.T) {
	_, ds := resolve(WithConnections([]parse.Definition{listening("a"), listening("b", conn("a", nil))}, kind.Lookup), kind.Lookup)
	if len(ds) != 1 || ds[0].File != "b.yaml" || ds[0].Code == diag.CodeInternal {
		t.Errorf("%+v", ds)
	}
	// The two ends of a bus have settings of their own.
	_, ds = resolve(WithConnections([]parse.Definition{bus("events"), sending("orders", eventTo("events", 0, "placed")), listening("jobs", eventsFrom("events", 0, nil, "placed"))}, kind.Lookup), kind.Lookup)
	if len(ds) > 0 {
		t.Errorf("%+v", ds)
	}
}
