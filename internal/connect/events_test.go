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
