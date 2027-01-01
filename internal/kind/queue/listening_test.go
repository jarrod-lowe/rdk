package queue

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/events"
	"github.com/jarrod-lowe/rdk/internal/kind/eventbus"
	"github.com/jarrod-lowe/rdk/internal/kind/listening"
	"github.com/jarrod-lowe/rdk/internal/naming"
)

// from is one entry of a connection to a bus.
func from(bus string, entry int, more map[string]any, names ...string) emit.Connected {
	settings := map[string]any{"events": names}
	for k, v := range more {
		settings[k] = v
	}
	return emit.Connected{Target: bus, Kind: eventbus.Name, Entry: entry, Settings: settings}
}

func reviews(connections ...emit.Connected) map[string]any {
	return New().WithConnections(map[string]any{"name": "reviews", "description": "d"}, connections)
}

func TestAQueueThatGetsNoEventsIsAsBefore(t *testing.T) {
	k := New()
	wrong := from("events", 0, map[string]any{"filter": map[string]any{"a": "b"}}, "a") // the resolver reports it
	for name, in := range map[string]map[string]any{"no connection": reviews(), "one with something wrong": reviews(wrong)} {
		inputs, err := k.ModuleCall(in)
		if err != nil || len(inputs) != 1 || k.MakesAlarms(in) || k.MakesRole(in) || k.EntryNames(in) != nil || k.EntryUses(in) != nil || k.CheckReceived(in, nil, nil) != nil {
			t.Errorf("%s: %v, %v", name, inputs, err)
		}
		if needs, err := k.NameNeeds(in, naming.Environment{Account: "1", Region: "r"}); err != nil || len(needs) != 5 {
			t.Errorf("%s: %v, %v", name, needs, err)
		}
	}
}

func TestTheInputsForEvents(t *testing.T) {
	k := New()
	in := reviews(from("other", 0, nil, "c"), from("events", 1, map[string]any{"filter": map[string]any{"x": []any{"${a} %{b} <&>"}}}, "b", "a"), from("events", 0, map[string]any{"retry_policy": "brief"}, "c"))
	inputs, err := k.ModuleCall(in)
	want := map[string]any{"description": "d", "events": map[string]any{
		"events/0": map[string]any{"bus": "${module.events.arn}", "names": `{"event":["c"]}`},
		"events/1": map[string]any{"bus": "${module.events.arn}", "names": `{"event":["a","b"]}`, "data": `{"x":["$${a} %%{b} <&>"]}`},
		"other/0":  map[string]any{"bus": "${module.other.arn}", "names": `{"event":["c"]}`},
	}}
	if diff := cmp.Diff(want, inputs); err != nil || diff != "" {
		t.Error(err, diff)
	}
	if !k.MakesAlarms(in) || !k.MakesRole(in) {
		t.Error("it has no alarms or no role")
	}
	var uses []string
	for _, u := range k.EntryUses(in) {
		uses = append(uses, fmt.Sprintf("%s %s=%s to %s", u.At, u.Field.Name, u.Name, strings.Join(u.To, ".")))
	}
	if diff := cmp.Diff([]string{
		"connections.events[0].retry_policy retry_policy=brief to retries.events/0",
		"connections.events[1].retry_policy retry_policy= to retries.events/1",
		"connections.other[0].retry_policy retry_policy= to retries.other/0",
		"connections.events[0].alarm_policy alarm_policy= to alarm",
	}, uses); diff != "" {
		t.Error(diff)
	}
	if facts := k.CatalogueItem(in); len(facts) != 2 || facts[1].Value != "c from events; b, a from events, if they pass a filter; c from other" {
		t.Errorf("%+v", facts)
	}
}

func TestTheNamesForEvents(t *testing.T) {
	k := New()
	in := reviews(from("events", 0, nil, "a"), from("events", 1, nil, "b"))
	needs, err := k.NameNeeds(in, naming.Environment{Name: "dev", Account: "123456789012", Region: "ap-southeast-2"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	names := map[string]bool{}
	for _, n := range needs {
		if entry, ok := strings.CutPrefix(n.Input, listening.NamesInput+"/"); ok {
			got = append(got, entry)
		}
		if key := n.Namespace + n.Qualifier; names[key] {
			t.Errorf("%s has the name of another", n.Input)
		} else {
			names[key] = true
		}
	}
	slices.Sort(got)
	if diff := cmp.Diff(k.EntryNames(in), got); diff != "" {
		t.Error(diff)
	}
	b, err := fs.ReadFile(k.ModuleFS(), "events.tf")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`var\.event_names\.([a-z_]+)`).FindAllStringSubmatch(string(b), -1) {
		if !slices.Contains(got, m[1]) {
			t.Errorf("the module uses the name %s, which nobody gives it", m[1])
		}
	}
}

func TestWhatIsWrongWithAQueuesEntriesTogether(t *testing.T) {
	var many []emit.Connected
	for i := range listening.MaxEntries + 1 {
		many = append(many, from("events", i, nil, fmt.Sprint("e", i)))
	}
	policy := func(name string) map[string]any { return map[string]any{"alarm_policy": name} }
	if got := New().CheckReceived(reviews(append([]emit.Connected{from("a", 0, policy("x"), "e"), from("b", 0, policy("x"), "e")}, many[:listening.MaxEntries-2]...)...), nil, nil); len(got) > 0 {
		t.Errorf("%+v", got)
	}
	for name, c := range map[string]struct {
		in          map[string]any
		code, field string
	}{
		"too many entries":             {reviews(many...), diag.CodeEventEntriesTooMany, "connections"},
		"limits of alarms that differ": {reviews(from("a", 0, policy("x"), "e"), from("b", 0, policy("y"), "e")), diag.CodeEventPoliciesDiffer, "connections.b[0].alarm_policy"},
	} {
		if got := New().CheckReceived(c.in, nil, nil); len(got) != 1 || got[0].Code != c.code || got[0].Field != c.field || got[0].Hint == "" {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// rdk's own values are in the schema of the bus's connections and in the module.
func TestTheModuleHasRdksOwnValuesForEvents(t *testing.T) {
	b, err := fs.ReadFile(New().ModuleFS(), "variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	module := strings.Join(strings.Fields(string(b)), " ")
	for _, f := range append(eventbus.RetryPolicy().Entry, eventbus.ListenerAlarms().Entry...) {
		if want := fmt.Sprintf("%s = optional(number, %v)", f.Name, f.RdkDefault); !strings.Contains(module, want) {
			t.Errorf("the module does not have %s", want)
		}
	}
}

// The attributes that the subscriber puts beside an event are what the relay sends and the runtime reads, and no
// others: an event without one of them would be set aside.
func TestTheSubscribersAttributes(t *testing.T) {
	b, err := fs.ReadFile(New().ModuleFS(), "subscriber/main.tf")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`for name in (\[.*?\]) : name => \{ DataType = "String", StringValue = "\{% \$events\.Metadata\.\$\{name\} %\}" \}`).FindSubmatch(b)
	if m == nil {
		t.Fatal("this test cannot read the attributes")
	}
	var names []string
	if err := json.Unmarshal(m[1], &names); err != nil || !slices.Equal(names, []string{"change", events.NameAttribute, "id", "time"}) {
		t.Errorf("%v, %v", names, err)
	}
	runtime, err := fs.ReadFile(runtimeFS, "queueruntime/queue.go")
	if err != nil || !strings.Contains(string(runtime), `[]string{"event", "change", "id", "time"}`) {
		t.Errorf("the runtime reads others: %v", err)
	}
	relay, err := os.ReadFile("../dynamodbtable/relay/sending/sending.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if !strings.Contains(string(relay), fmt.Sprintf("%q: e.", name)) {
			t.Errorf("the relay does not send %s", name)
		}
	}
}
