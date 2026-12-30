package queue

import (
	"reflect"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func toFunction(name, message string) emit.Connected {
	return emit.Connected{Target: name, Kind: "lambda", Settings: map[string]any{"message": schema.TypeRef{Type: message}, "retry_policy": "patient"}}
}

// A queue may come to connect to other things than a function. Its function, and all that follows from
// having one, is of the connection to a function only, wherever that is among them.
func TestOnlyAConnectionToAFunctionGivesAFunction(t *testing.T) {
	bus := emit.Connected{Target: "events", Kind: "event-bus", Settings: map[string]any{"retry_policy": "quick", "events": []string{"placed"}}}
	attrs := map[string]any{"name": "jobs", "description": "d"}

	alone := New().WithConnections(attrs, []emit.Connected{bus})
	if !reflect.DeepEqual(alone, attrs) || len(New().CallsFunctions(alone)) != 0 || New().MakesAlarms(alone) || New().EntryUses(alone) != nil {
		t.Errorf("a connection to a bus alone gives %v", alone)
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
