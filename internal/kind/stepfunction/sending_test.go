package stepfunction

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/asl"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/naming"
)

func toBus(entry int, settings map[string]any) emit.Connected {
	return emit.Connected{Target: "news", Kind: busKind, Entry: entry, Settings: settings}
}

// What listens has to find in the event what it finds in one of a table's. The relay's own test holds that one
// (relay/sending).
func TestAnEventThatAStepSends(t *testing.T) {
	to := []emit.Connected{toBus(0, map[string]any{"event": "closed"}), toBus(1, map[string]any{"event": "asked"})}
	got := sending(asl.Direct{Connection: "news", Event: "asked"}, to, map[string]any{"id": 1})
	entry := got["Entries"].([]any)[0].(map[string]any)
	metadata := entry["Metadata"].(map[string]any)
	if got["EventBusArn"] != "@rdk-value@news/arn@" || len(got) != 2 || len(entry) != 3 || !reflect.DeepEqual(entry["Data"], map[string]any{"id": 1}) ||
		!reflect.DeepEqual(entry["SystemMetadata"], map[string]any{"ContentType": "application/json"}) {
		t.Errorf("%v", got)
	}
	for name, want := range map[string]string{"event": "asked", "change": "sent", "time": "{% $states.context.State.EnteredTime %}"} {
		if metadata[name] != want {
			t.Errorf("%s: %v", name, metadata[name])
		}
	}
	// It must be the same for each try, so no part of it may be one of the try.
	id := metadata["id"].(string)
	for _, part := range []string{"Execution.Id", "State.Name", "State.EnteredTime", "$states.input", `"SHA-256"`} {
		if !strings.Contains(id, part) {
			t.Errorf("the id has no %s: %s", part, id)
		}
	}
	// AWS refuses the whole step function for this, as only a Map's ItemSelector has it (seen in AWS, 2 January 2027).
	if strings.Contains(id, "context.Map") {
		t.Errorf("a step cannot read its place in a Map: %s", id)
	}
	if len(metadata) != 4 || strings.Contains(id, "RetryCount") || strings.Contains(id, "$uuid") || strings.Contains(id, "$now") {
		t.Errorf("%v", metadata)
	}
	// One that is the only one need not be named.
	if got := eventOf(asl.Direct{}, to[:1]); got != "closed" {
		t.Errorf("%q", got)
	}
}

// An event that the bus refused makes the step fail, whatever its output is.
func TestTheOutputOfAStepThatSends(t *testing.T) {
	const test, fails = "{% $states.result.FailedEntryCount = 0 ? (", ") : $error("
	for name, c := range map[string]struct {
		given asl.Output
		want  func(any) any // the text with the test in it
		value string
	}{
		"none":          {asl.Output{}, func(v any) any { return v }, "$states.result"},
		"an expression": {asl.Output{Has: true, Given: "{% $states.input %}"}, func(v any) any { return v }, "$states.input"},
		"a text":        {asl.Output{Has: true, Given: `a "b"`}, func(v any) any { return v }, `"a \"b\""`},
		"a number":      {asl.Output{Has: true, Given: 5}, func(v any) any { return v }, "5"},
		"nothing in it": {asl.Output{Has: true, Given: map[string]any{}}, func(v any) any { return v }, "{}"},
		"null":          {asl.Output{Has: true}, func(v any) any { return v }, "null"},
		"fields":        {asl.Output{Has: true, Given: map[string]any{"b": "x", "a": "{% 1 %}"}}, func(v any) any { return v.(map[string]any)["a"] }, "1"},
		"a field in a field": {asl.Output{Has: true, Given: map[string]any{"a": []any{map[string]any{"c": true}, 2}}},
			func(v any) any { return v.(map[string]any)["a"].([]any)[0].(map[string]any)["c"] }, "true"},
	} {
		got, _ := c.want(tested(c.given)).(string)
		if !strings.HasPrefix(got, test+c.value+fails) || !strings.HasSuffix(got, " %}") {
			t.Errorf("%s: %s", name, got)
		}
	}
	given := map[string]any{"a": "{% 1 %}", "b": "x"}
	if got := tested(asl.Output{Has: true, Given: given}).(map[string]any); got["b"] != "x" || given["a"] != "{% 1 %}" {
		t.Errorf("the rest has changed: %v, %v", got, given)
	}
}

func TestBothEndsOfABus(t *testing.T) {
	k := New()
	attrs := k.WithConnections(map[string]any{}, []emit.Connected{
		toBus(0, map[string]any{"events": []string{"placed"}, "retry_policy": "brief"}), toBus(1, map[string]any{"event": "closed"}),
		toBus(2, map[string]any{"event": "asked"}), toBus(3, map[string]any{}), {Target: "main", Kind: tableKind}})
	heard, sent := k.HeardEvents(attrs), k.SentEvents(attrs)
	if len(heard) != 1 || heard[0].Key() != "news/0" || len(sent) != 2 || sent[0].Name != "asked" || sent[0].Entry != 2 || sent[1].Bus != "news" {
		t.Errorf("%+v, %+v", heard, sent)
	}
	if to := thingsOf(attrs); len(to["news"]) != 2 || len(to["main"]) != 1 {
		t.Errorf("%+v", to)
	}
	if got := k.EntryNames(attrs); !slices.Equal(got, []string{"news/0", "role", "undelivered", "undelivered_alarm", "unrecorded_alarm"}) {
		t.Errorf("%v", got)
	}
	needs, err := k.NameNeeds(attrs, naming.Environment{Name: "dev", Account: "123456789012", Region: "ap-southeast-2"})
	if err != nil || len(needs) != 9 {
		t.Errorf("%v, %v", needs, err)
	}
	uses := k.EntryUses(attrs)
	if len(uses) != 3 || !slices.Equal(uses[1].To, []string{"event_retries", "news/0"}) || uses[1].Name != "brief" || uses[2].To[0] != "alarm" {
		t.Errorf("%+v", uses)
	}
	if k.EntryNames(map[string]any{}) != nil || k.SentEvents(map[string]any{}) != nil {
		t.Error("a step function without a bus has something of events")
	}
}
