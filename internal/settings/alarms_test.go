package settings

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

func alarmPolicy(file string, send values) parse.Definition {
	return parse.Definition{Kind: "policy/alarms", Name: file, File: file, Attrs: m{"send": send}}
}

// calling is the attributes of a definition whose connection to a function has these settings.
func calling(function string, settings m) m {
	return lambda.WithFunction(m{}, []emit.Connected{{Target: function, Kind: lambda.Name, Settings: settings}})
}

// policy/alarms holds for every definition that has alarms, whatever its kind.
func TestWhetherAlarmsSend(t *testing.T) {
	defs := []parse.Definition{
		env("dev", "dev"), env("prod", "prod"),
		function("api", m{}),
		{Kind: "queue", Name: "jobs", File: "jobs.yaml", Attrs: calling("api", m{})},
		{Kind: "queue", Name: "store", File: "store.yaml", Attrs: m{}}, // no function, and so no alarms
		{Kind: "s3-bucket", Name: "photos", File: "photos.yaml", Attrs: m{}},
	}
	table, ds := Resolve(defs)
	if len(ds) > 0 || table.Varies() || len(table.Of("api")) > 0 {
		t.Fatalf("with no policy nothing is said: %+v", ds)
	}
	table, ds = Resolve(append(slices.Clone(defs), alarmPolicy("b.yaml", values{"dev": false}), alarmPolicy("a.yaml", values{"default": true})))
	if len(ds) > 0 {
		t.Fatalf("%+v", ds)
	}
	want := map[string]map[string]any{"api": {"alarm.send": false}, "jobs": {"alarm.send": false}}
	if diff := cmp.Diff(want, table.Varying("dev")); diff != "" {
		t.Error(diff)
	}
	for _, s := range table.Of("jobs") {
		if diff := cmp.Diff([]string{"alarm", "send"}, s.Path); diff != "" {
			t.Error(diff)
		}
		if got := s.In["dev"]; got != (Value{Value: false, Source: Source{File: "b.yaml", Key: "dev"}}) {
			t.Errorf("%+v", got)
		}
	}
}

func TestAPolicyForAlarmsThatIsWrong(t *testing.T) {
	envs := []parse.Definition{env("dev", "dev"), env("prod-eu", "prod")}
	for name, tt := range map[string]struct {
		defs                          []parse.Definition
		code, file, field, text, hint string
	}{
		"twice": {[]parse.Definition{alarmPolicy("a.yaml", values{"dev": false}), alarmPolicy("b.yaml", values{"dev": true, "prod": true})},
			diag.CodeDefaultDuplicate, "b.yaml", "send.dev", `"send.dev" is also given in a.yaml`, "keep one of the two"},
		"the name of an environment": {[]parse.Definition{alarmPolicy("a.yaml", values{"prod-eu": false})},
			diag.CodePolicyTypeUnknown, "a.yaml", "send.prod-eu", `"send" has the key "prod-eu", which is not a type of environment`,
			"the keys are dev, stage, prod and default. The environment prod-eu has the type prod"},
	} {
		_, ds := Resolve(append(slices.Clone(envs), tt.defs...))
		if len(ds) != 1 || ds[0].Code != tt.code || ds[0].File != tt.file || ds[0].Field != tt.field || ds[0].Summary != tt.text || ds[0].Hint != tt.hint {
			t.Errorf("%s: %+v", name, ds)
		}
	}
}

// A queue asks for one of the entries by name, and a function's policy has other settings.
func TestWhenAlarmsGoOff(t *testing.T) {
	defs := []parse.Definition{
		env("dev", "dev"), env("prod", "prod"),
		function("api", m{"alarm_policy": "some"}),
		{Kind: "queue", Name: "jobs", File: "jobs.yaml", Attrs: calling("api", m{"alarm_policy": "slow"})},
		{Kind: "policy/queue", Name: "q", File: "q.yaml", Attrs: m{"alarms": m{"slow": m{"oldest_minutes": m{"default": 60, "prod": 30}}}}},
		{Kind: "policy/lambda", Name: "l", File: "l.yaml", Attrs: m{"alarms": m{"some": m{"errors": m{"default": 5}}}}},
	}
	table, ds := Resolve(defs)
	if len(ds) > 0 {
		t.Fatalf("%+v", ds)
	}
	want := map[string]map[string]any{"jobs": {"alarm.oldest_minutes": 30}}
	if diff := cmp.Diff(want, table.Varying("prod")); diff != "" {
		t.Error(diff)
	}
	if of := table.Of("api"); len(of) != 1 || of[0].Name != "alarm.errors" || of[0].Same != 5 {
		t.Errorf("%+v", of)
	}
	_, ds = Resolve(slices.DeleteFunc(defs, func(d parse.Definition) bool { return d.Kind == "policy/queue" }))
	if len(ds) != 1 || ds[0].Code != diag.CodePolicyEntryUnknown || ds[0].Field != "connections.api[0].alarm_policy" {
		t.Errorf("%+v", ds)
	} else if want := "add a file such as rdk/alarms.yaml:\n  kind: policy/queue\n  name: alarms\n  description: What each name for alarm means\n  alarms:\n    slow: { set_aside: { default: 1 }, oldest_minutes: { default: 15 } }"; ds[0].Hint != want {
		t.Error(cmp.Diff(want, ds[0].Hint))
	}
}

// A source of shared policies is checked by itself, so its places need a value for every type, and its default
// has to name one of its own (DD-79, DD-85).
func TestPlacesInASharedSource(t *testing.T) {
	shared := func(attrs m) []parse.Definition {
		return []parse.Definition{{Kind: "policy/alarms", Name: "alarms", File: "alarms.yaml", Attrs: attrs, From: parse.Source{Name: "house-rules", Version: "v1.2.0"}}}
	}
	place := func(topic values, name string) m {
		return m{"places": m{"on-call": m{"topic": topic}}, "defaults": m{"place": m{"default": name}}}
	}
	if ds := CheckShared(shared(place(values{"default": "on-call"}, "on-call"))); len(ds) > 0 {
		t.Errorf("%+v", ds)
	}
	for field, attrs := range map[string]m{
		"places.on-call.topic":   place(values{"prod": "on-call"}, "on-call"),
		"defaults.place.default": place(values{"default": "on-call"}, "team"),
	} {
		ds := CheckShared(shared(attrs))
		if len(ds) == 0 || slices.ContainsFunc(ds, func(d diag.Diagnostic) bool { return d.Field != field }) {
			t.Errorf("%s: %+v", field, ds)
		}
	}
}
