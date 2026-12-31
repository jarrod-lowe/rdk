package queue

import (
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func toFunction(name, message string) emit.Connected {
	return emit.Connected{Target: name, Kind: "lambda", Settings: map[string]any{"message": schema.TypeRef{Type: message}, "retry_policy": "patient"}}
}

// Its function, and all that follows from having one, is of the connection to a function only, wherever that is
// among the queue's connections.
func TestOnlyAConnectionToAFunctionGivesAFunction(t *testing.T) {
	bus := from("events", 0, map[string]any{"retry_policy": "quick"}, "placed")
	attrs := map[string]any{"name": "jobs", "description": "d"}

	alone := New().WithConnections(attrs, []emit.Connected{bus})
	if _, has := alone["retry_policy"]; has || len(New().CallsFunctions(alone)) != 0 || len(New().HeardEvents(alone)) != 1 {
		t.Errorf("a connection to a bus alone gives %v", alone)
	}
	if inputs, err := New().ModuleCall(alone); err != nil || inputs["function_arn"] != nil || inputs["events"] == nil {
		t.Errorf("%v, %v", inputs, err)
	}
	for _, to := range [][]emit.Connected{{bus, toFunction("worker", "Job")}, {toFunction("worker", "Job"), bus}} {
		both := New().WithConnections(attrs, to)
		if calls := New().CallsFunctions(both); len(calls) != 1 || calls[0].Function != "worker" || both["retry_policy"] != "patient" {
			t.Errorf("%v", both)
		}
		if fe := New().CheckLinks(to); fe != nil {
			t.Errorf("%+v", fe)
		}
	}
	if len(attrs) != 2 {
		t.Errorf("the definition's own attributes are changed: %v", attrs)
	}
}

// A queue with a function and buses has all of both, and neither changes what the other gives. Both connections have a
// retry_policy and an alarm_policy, which are of two policies.
func TestAFunctionAndBusesOnOneQueue(t *testing.T) {
	k := New()
	attrs := map[string]any{"name": "jobs", "description": "d"}
	buses := []emit.Connected{from("events", 0, map[string]any{"retry_policy": "brief", "alarm_policy": "calm"}, "placed"), from("other", 0, nil, "gone")}
	only, heard := k.WithConnections(attrs, []emit.Connected{toFunction("worker", "Job")}), k.WithConnections(attrs, buses)
	both := k.WithConnections(attrs, append(slices.Clone(buses), toFunction("worker", "Job")))

	want := map[string]any{}
	for _, in := range []map[string]any{only, heard} {
		inputs, err := k.ModuleCall(in)
		if err != nil {
			t.Fatal(err)
		}
		maps.Copy(want, inputs)
	}
	if got, err := k.ModuleCall(both); err != nil || !reflect.DeepEqual(got, want) || len(got) != 5 {
		t.Errorf("%v, %v", got, err)
	}
	if got, want := k.EntryUses(both), append(k.EntryUses(only), k.EntryUses(heard)...); !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
	about := map[string]string{}
	for _, u := range k.EntryUses(both) {
		about[u.At] = u.About + " " + u.Name
	}
	if want := map[string]string{
		"connections.worker[0].retry_policy": "queue patient", "connections.worker[0].alarm_policy": "queue ",
		"connections.events[0].retry_policy": "event-bus brief", "connections.events[0].alarm_policy": "event-bus calm",
		"connections.other[0].retry_policy": "event-bus ",
	}; !reflect.DeepEqual(about, want) {
		t.Errorf("%v", about)
	}
	if facts := k.CatalogueItem(both); len(facts) != len(k.CatalogueItem(only))+1 || facts[len(facts)-1].Name != "Events" {
		t.Errorf("%+v", facts)
	}
	if !k.MakesAlarms(both) || !k.MakesRole(both) || k.MakesRole(only) {
		t.Error("it has no alarms or no role, or has a role without a bus")
	}
}

func TestCheckLinks(t *testing.T) {
	if fe := New().CheckLinks([]emit.Connected{toFunction("a", "Job"), toFunction("b", "Job")}); fe == nil || fe.Code != diag.CodeQueueFunctionsSeveral || fe.Field != "connections.b" || !strings.Contains(fe.Summary, `"a" and "b"`) {
		t.Errorf("%+v", fe)
	}
	if fe := New().CheckLinks([]emit.Connected{toFunction("a", "Handler")}); fe == nil || fe.Code != diag.CodeBadTypeRef || fe.Field != "connections.a[0].message" {
		t.Errorf("%+v", fe)
	}
}

func TestEntryUses(t *testing.T) {
	uses := New().EntryUses(handled(map[string]any{"retry_policy": "patient"}))
	if len(uses) != 2 {
		t.Fatalf("%+v", uses)
	}
	for i, want := range []schema.EntryUse{
		{About: "queue", Name: "patient", At: "connections.worker[0].retry_policy", To: []string{"retry"}},
		{About: "queue", At: "connections.worker[0].alarm_policy", To: []string{"alarm"}},
	} {
		got := uses[i]
		got.Field = schema.Field{}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%+v", got)
		}
	}
}

func TestMoved(t *testing.T) {
	if got := moved(map[string]any{"name": "a", "senders": []any{}, "deletion_protection": false}); got != nil {
		t.Errorf("%+v", got)
	}
	for name, tt := range map[string]struct {
		doc                  map[string]any
		field, summary, hint string
	}{
		"all": {map[string]any{"function": "worker", "message": map[string]any{"type": "Job"}, "retry_policy": "patient", "max_concurrent": 3, "messages_per_call": 2, "alarm_policy": "strict"}, "function",
			"function, message, retry_policy, max_concurrent, messages_per_call and alarm_policy are settings",
			"  connections:\n    worker:\n      - message: { type: Job }\n        retry_policy: patient\n        max_concurrent: 3\n        messages_per_call: 2\n        alarm_policy: strict"},
		"no function": {map[string]any{"alarm_policy": "strict"}, "alarm_policy", "alarm_policy is a setting",
			"  connections:\n    <function>:\n      - message: { type: <Name> }\n        alarm_policy: strict"},
		// These were wrong before, too. The hint still has what was written.
		"wrong values": {map[string]any{"function": 3, "message": "Job", "max_concurrent": []any{1, "a"}}, "function", "function, message and max_concurrent are",
			"  connections:\n    <function>:\n      - message: Job\n        max_concurrent: [1, a]"},
	} {
		got := moved(tt.doc)
		if len(got) != 1 || got[0].Code != diag.CodeFieldMoved || got[0].Field != tt.field || !strings.HasPrefix(got[0].Summary, tt.summary) || !strings.HasSuffix(got[0].Hint, ":\n"+tt.hint) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
