package connect

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/eventbus"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/kind/queue"
	"github.com/jarrod-lowe/rdk/internal/kind/rawterraform"
	"github.com/jarrod-lowe/rdk/internal/kind/schedule"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// fakeTimer connects to the function that it calls, as a queue does, and has nothing to say in that
// connection. It can connect to another kind too.
type fakeTimer struct{ fakeConsumer }

func newTimer() fakeTimer {
	return fakeTimer{fakeConsumer{name: "timer", caps: []offer.Capability{offer.CallsFunctions, offer.Principal}}}
}

func (fakeTimer) TargetKinds() []string                             { return []string{lambda.Name, "target"} }
func (fakeTimer) ModuleCall(map[string]any) (map[string]any, error) { return nil, nil }
func (fakeTimer) CallGoRequires() []emit.GoRequire                  { return nil }
func (fakeTimer) CheckLinks([]emit.Connected) *schema.FieldError    { return nil }
func (fakeTimer) GenerateCalls(string, []map[string]any, emit.Context, emit.Emitter) error {
	return nil
}
func (fakeTimer) CallEdge() offer.Edge {
	return offer.Edge{Type: "calls", Description: "starts", Data: offer.DataToTarget, Carries: offer.CarriesData}
}
func (fakeTimer) WithConnections(attrs map[string]any, to []emit.Connected) map[string]any {
	return lambda.WithFunction(attrs, to)
}
func (fakeTimer) CallsFunctions(attrs map[string]any) []schema.FunctionUse {
	if f := lambda.FunctionOf(attrs); f != "" {
		return []schema.FunctionUse{{Function: f, Field: lambda.ConnectionField(f)}}
	}
	return nil
}

var _ kind.FunctionConnector = fakeTimer{}

func callingKinds() kinds {
	ks := stdKinds()
	ks["timer"], ks["lambda"], ks["queue"], ks["event-bus"], ks["terraform"] = newTimer(), lambda.New(), queue.New(), eventbus.New(), rawterraform.New()
	ks["schedule"] = schedule.New()
	return ks
}

// `connections: { nightly: [{}] }` is all that a kind with no settings for a function needs.
func TestAConnectionToAFunctionWithNothingToSay(t *testing.T) {
	ks := callingKinds()
	defs := WithConnections([]parse.Definition{
		def("timer", "clock", "clock.yaml", conn("nightly", nil), conn("photos", nil)),
		def("lambda", "nightly", "nightly.yaml"), def("target", "photos", "photos.yaml"),
	}, ks.lookup)
	if calls := newTimer().CallsFunctions(defs[0].Attrs); len(calls) != 1 || calls[0].Function != "nightly" {
		t.Errorf("%+v", calls)
	}
	g, ds := ResolveWith(defs, ks.lookup, Names{})
	if len(ds) > 0 {
		t.Fatalf("%+v", ds)
	}
	n, _ := g.Node("clock")
	if len(n.Out) != 2 || n.Out[0].Target != "nightly" || n.Out[0].Edge.Type != "calls" || len(n.Out[0].Effects)+len(n.Out[0].Grants) != 0 || len(n.Out[1].Effects) == 0 {
		t.Errorf("%+v", n.Out)
	}
}

// What a function offers a module is not for a queue, nor the other way round: which settings there are
// depends on who connects.
func TestTheSettingsOfAConnectionToAFunctionAreTheCallers(t *testing.T) {
	ks := callingKinds()
	message := map[string]any{"message": map[string]any{"type": "Job"}}
	invoke := map[string]any{"profile": "invoke", "service": "events.amazonaws.com", "source": "arn"}
	for name, tt := range map[string]struct {
		from  parse.Definition
		code  string
		field string
	}{
		"a queue":                 {def("queue", "from", "from.yaml", conn("nightly", message)), "", ""},
		"a queue as a module":     {def("queue", "from", "from.yaml", conn("nightly", invoke)), diag.CodeUnknownField, "connections.nightly[0].profile"},
		"a module as a queue":     {def("terraform", "from", "from.yaml", conn("nightly", message)), diag.CodeUnknownField, "connections.nightly[0].message"},
		"a timer as a queue":      {def("timer", "from", "from.yaml", conn("nightly", message)), diag.CodeUnknownField, "connections.nightly[0].message"},
		"a queue to a queue":      {def("queue", "from", "from.yaml", conn("jobs", nil)), diag.CodeConnectionTargetRefused, "connections.jobs"},
		"a queue as a table":      {def("queue", "from", "from.yaml", conn("events", map[string]any{"event": "x"})), diag.CodeUnknownField, "connections.events[0].event"},
		"nobody else has a claim": {def("consumer", "from", "from.yaml", conn("nightly", nil)), diag.CodeConnectionCapabilityMissing, "connections.nightly"},
	} {
		_, ds := ResolveWith([]parse.Definition{tt.from, def("lambda", "nightly", "nightly.yaml"), def("queue", "jobs", "jobs.yaml"), bus("events")}, ks.lookup, Names{})
		if tt.code == "" && len(ds) == 0 {
			continue
		}
		if len(ds) != 1 || ds[0].Code != tt.code || ds[0].Field != tt.field {
			t.Errorf("%s: %+v", name, ds)
		}
	}
}

// Only a schedule says what the message is, and it can say nothing else. A function and a queue can be the
// targets of one schedule.
func TestTheSettingsOfAConnectionToAQueueDependOnWhoSends(t *testing.T) {
	ks := callingKinds()
	message := map[string]any{"message": map[string]any{"task": "sweep"}}
	for name, tt := range map[string]struct {
		from  parse.Definition
		code  string
		field string
	}{
		"a schedule":                      {def("schedule", "from", "from.yaml", conn("jobs", message), conn("nightly", nil)), diag.CodeScheduleStartsFunction, "connections.nightly"},
		"a schedule with no message":      {def("schedule", "from", "from.yaml", conn("jobs", nil)), diag.CodeMissingField, "connections.jobs[0].message"},
		"a schedule with a profile":       {def("schedule", "from", "from.yaml", conn("jobs", map[string]any{"profile": "send"})), diag.CodeUnknownField, "connections.jobs[0].profile"},
		"a schedule with an empty one":    {def("schedule", "from", "from.yaml", conn("jobs", map[string]any{"message": map[string]any{}})), diag.CodeFieldNotObject, "connections.jobs[0].message"},
		"a function with a message":       {def("lambda", "from", "from.yaml", conn("jobs", message)), diag.CodeUnknownField, "connections.jobs[0].message"},
		"a schedule that asks a function": {def("schedule", "from", "from.yaml", conn("nightly", message)), diag.CodeUnknownField, "connections.nightly[0].message"},
		"a schedule to an event bus":      {def("schedule", "from", "from.yaml", conn("events", message)), diag.CodeConnectionTargetRefused, "connections.events"},
		"a schedule with no connection":   {def("schedule", "from", "from.yaml"), diag.CodeConnectionMissing, "connections"},
	} {
		defs := WithConnections([]parse.Definition{tt.from, def("lambda", "nightly", "nightly.yaml"), def("queue", "jobs", "jobs.yaml"), def("event-bus", "events", "events.yaml")}, ks.lookup)
		_, ds := ResolveWith(defs, ks.lookup, Names{})
		if len(ds) != 1 || ds[0].Code != tt.code || ds[0].Field != tt.field {
			t.Errorf("%s: %+v", name, ds)
		}
	}
}

// A warning about one connection does not hide a mistake in what they come to together.
func TestAWarningDoesNotHideAMistake(t *testing.T) {
	ks := callingKinds()
	defs := WithConnections([]parse.Definition{
		def("schedule", "from", "from.yaml", conn("jobs", map[string]any{"message": map[string]any{"a": "${now}"}}), conn("nightly", nil)),
		def("lambda", "nightly", "nightly.yaml"), def("queue", "jobs", "jobs.yaml"),
	}, ks.lookup)
	_, ds := ResolveWith(defs, ks.lookup, Names{})
	var codes []string
	for _, d := range ds {
		codes = append(codes, d.Code)
	}
	if !slices.Contains(codes, diag.CodeScheduleMessage) || !slices.Contains(codes, diag.CodeScheduleStartsFunction) || len(codes) != 2 {
		t.Errorf("%+v", ds)
	}
}

// One queue can connect to a function and to buses, or to either. A setting that is for the other says so, as both are
// in the one list.
func TestAQueueConnectsToAFunctionAndToBuses(t *testing.T) {
	toFunction := func(more map[string]any) parse.Connection {
		settings := map[string]any{"message": map[string]any{"type": "Job"}, "retry_policy": "patient", "alarm_policy": "strict"}
		maps.Copy(settings, more)
		return conn("worker", settings)
	}
	toBus := func(more map[string]any) parse.Connection {
		c := eventsFrom("events", 0, nil, "placed")
		c.Settings["retry_policy"], c.Settings["alarm_policy"] = "brief", "calm"
		maps.Copy(c.Settings, more)
		return c
	}
	second := eventsFrom("events", 1, map[string]any{"source": []any{"shop"}}, "gone")
	for name, tt := range map[string]struct {
		conns                []parse.Connection
		links                int
		field, summary, hint string
	}{
		"both":            {conns: []parse.Connection{toBus(nil), second, toFunction(nil)}, links: 3},
		"a bus only":      {conns: []parse.Connection{toBus(nil), second}, links: 2},
		"a function only": {conns: []parse.Connection{toFunction(nil)}, links: 1},
		"nothing":         {},
		"a function's setting for a bus": {[]parse.Connection{toBus(map[string]any{"max_concurrent": 3}), toFunction(nil)}, 0, "connections.events[0].max_concurrent",
			`"connections.events[0].max_concurrent" is a setting of a connection to the kind lambda, and "events" is of the kind event-bus`, "a connection to the kind event-bus takes events, filter, retry_policy, alarm_policy"},
		"a bus's setting for a function": {[]parse.Connection{toBus(nil), toFunction(map[string]any{"filter": map[string]any{"source": []any{"shop"}}})}, 0, "connections.worker[0].filter",
			`"connections.worker[0].filter" is a setting of a connection to the kind event-bus, and "worker" is of the kind lambda`, "a connection to the kind lambda takes message, schemas, retry_policy, max_concurrent, messages_per_call, alarm_policy"},
		"a function with a bus's settings only": {[]parse.Connection{conn("worker", map[string]any{"events": []any{"placed"}})}, 0, "connections.worker[0].events",
			`"connections.worker[0].events" is a setting of a connection to the kind event-bus`, "message"},
		"a bus with a function's settings only": {[]parse.Connection{conn("events", map[string]any{"message": map[string]any{"type": "Job"}})}, 0, "connections.events[0].message",
			`"connections.events[0].message" is a setting of a connection to the kind lambda`, "filter"},
		"what is a setting of neither": {[]parse.Connection{toBus(map[string]any{"profile": "send"})}, 0, "connections.events[0].profile", `unknown field "connections.events[0].profile"`, "valid fields: events, filter"},
	} {
		defs := WithConnections([]parse.Definition{bus("events"), def("lambda", "worker", "worker.yaml"),
			sending("orders", eventTo("events", 0, "placed"), eventTo("events", 1, "gone")), listening("jobs", tt.conns...)}, kind.Lookup)
		g, ds := resolve(defs, kind.Lookup)
		if tt.field != "" {
			if len(ds) != 1 || ds[0].Code != diag.CodeUnknownField || ds[0].File != "jobs.yaml" || ds[0].Field != tt.field || !strings.HasPrefix(ds[0].Summary, tt.summary) || !strings.Contains(ds[0].Hint, tt.hint) {
				t.Errorf("%s: %+v", name, ds)
			}
			continue
		}
		if n, _ := g.Node("jobs"); len(ds) > 0 || len(n.Out) != tt.links {
			t.Errorf("%s: %d links, %+v", name, len(n.Out), ds)
		}
	}
	// Two functions are refused beside a bus too.
	other := conn("other", map[string]any{"message": map[string]any{"type": "Job"}})
	_, ds := resolve(WithConnections([]parse.Definition{bus("events"), def("lambda", "worker", "worker.yaml"), def("lambda", "other", "other.yaml"),
		sending("orders", eventTo("events", 0, "placed")), listening("jobs", toBus(nil), other, toFunction(nil))}, kind.Lookup), kind.Lookup)
	if d := only(t, ds, diag.CodeQueueFunctionsSeveral); d.File != "jobs.yaml" {
		t.Errorf("%+v", d)
	}
}
