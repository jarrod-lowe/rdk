package settings

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/dynamodbtable"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

func busDef(attrs m) parse.Definition {
	return parse.Definition{Kind: "event-bus", Name: "events", File: "events.yaml", Attrs: attrs}
}

func busPolicy(attrs m) parse.Definition {
	return parse.Definition{Kind: "policy/event-bus", Name: "buses", File: "buses.yaml", Attrs: attrs}
}

// How long an event is kept is a setting of the bus. How long to try to deliver one is not: that is
// in the same policy, for the connections to the bus.
func TestTheSettingsOfABus(t *testing.T) {
	policy := busPolicy(m{
		"retention": m{"week": m{"days": m{"default": 7, "prod": 30}}, "day": m{"days": m{"default": 1}}},
		"retries":   m{"short": m{"keep_trying_minutes": m{"default": 60}}},
		"defaults":  m{"retention": m{"default": "week"}, "retry": m{"default": "short"}, "deletion_protection": m{"dev": false}},
	})
	for name, tt := range map[string]struct {
		defs  []parse.Definition
		attrs m
		want  map[string]m
	}{
		"no policy":  {nil, m{}, map[string]m{"dev": {"retention.days": 14, "deletion_protection": true}, "live": {"retention.days": 14, "deletion_protection": true}}},
		"a default":  {[]parse.Definition{policy}, m{}, map[string]m{"dev": {"retention.days": 7, "deletion_protection": false}, "live": {"retention.days": 30, "deletion_protection": true}}},
		"its choice": {[]parse.Definition{policy}, m{"retention_policy": "day"}, map[string]m{"dev": {"retention.days": 1, "deletion_protection": false}, "live": {"retention.days": 1, "deletion_protection": true}}},
	} {
		table, ds := Resolve(append([]parse.Definition{env("dev", "dev"), env("live", "prod"), busDef(tt.attrs)}, tt.defs...))
		if len(ds) != 0 {
			t.Errorf("%s: %+v", name, ds)
		}
		got := map[string]m{"dev": {}, "live": {}}
		for _, s := range table.All("events") {
			for e, v := range s.In {
				got[e][s.Name] = v.Value
			}
		}
		if diff := cmp.Diff(tt.want, got); diff != "" {
			t.Errorf("%s: %s", name, diff)
		}
	}
}

// What a policy says of the tries is checked, though no definition of a bus asks for it.
func TestTheRetriesOfABusAreChecked(t *testing.T) {
	envs := []parse.Definition{env("dev", "dev"), env("live", "prod")}
	for name, tt := range map[string]struct {
		policy m
		want   []string // code, field and hint
	}{
		"a default that nothing defines": {m{"defaults": m{"retry": m{"default": "short"}}},
			[]string{diag.CodePolicyEntryUnknown, "defaults.retry.default", "define it under retries, in this policy or in another"}},
		"no value for a type": {m{"retries": m{"short": m{"keep_trying_minutes": m{"dev": 60}}}},
			[]string{diag.CodePolicyEntryIncomplete, "retries.short.keep_trying_minutes", ""}},
	} {
		_, ds := Resolve(append([]parse.Definition{busPolicy(tt.policy)}, envs...))
		if len(ds) != 1 || ds[0].Code != tt.want[0] || ds[0].Field != tt.want[1] || (tt.want[2] != "" && ds[0].Hint != tt.want[2]) {
			t.Errorf("%s: %+v", name, ds)
		}
	}
}

// A table's events ask for entries of the policy about the bus.
func TestTheSettingsOfATablesEvents(t *testing.T) {
	policy := busPolicy(m{
		"retries":  m{"short": m{"keep_trying_minutes": m{"default": 60, "prod": 90}}, "usual": m{"keep_trying_minutes": m{"default": 600}}},
		"alarms":   m{"calm": m{"waiting_minutes": m{"default": 45}}},
		"defaults": m{"retry": m{"default": "usual"}},
	})
	table := func(alarm, retry string) parse.Definition {
		event := func(name string, more m) m {
			out := m{"event": name, "on": []string{"added"}, "reshape": m{"id": "${new.id}"}}
			for k, v := range more {
				if v != "" {
					out[k] = v
				}
			}
			return out
		}
		attrs := dynamodbtable.New().WithConnections(m{"name": "orders", "partition_key": "PK"}, []emit.Connected{
			{Target: "events", Kind: "event-bus", Entry: 0, Settings: event("a", m{"retry_policy": retry})},
			{Target: "events", Kind: "event-bus", Entry: 1, Settings: event("b", m{"alarm_policy": alarm})},
		})
		return parse.Definition{Kind: "dynamodb-table", Name: "orders", File: "orders.yaml", Attrs: attrs}
	}
	envs := []parse.Definition{env("dev", "dev"), env("live", "prod"), busDef(m{})}
	got, ds := Resolve(append([]parse.Definition{policy, table("calm", "short")}, envs...))
	if len(ds) > 0 {
		t.Fatal(ds)
	}
	said := map[string]any{}
	for _, s := range got.All("orders") {
		said[s.Name] = s.In["live"].Value
	}
	for name, want := range map[string]any{"retries.events/a.keep_trying_minutes": 90, "retries.events/b.keep_trying_minutes": 600, "alarm.waiting_minutes": 45, "alarm.behind_minutes": 15, "alarm.unsent": 1} {
		if said[name] != want {
			t.Errorf("%s is %v, want %v", name, said[name], want)
		}
	}
	for field, d := range map[string]parse.Definition{
		"connections.events[0].retry_policy": table("", "shrot"),
		"connections.events[1].alarm_policy": table("clam", ""),
	} {
		_, ds := Resolve(append([]parse.Definition{policy, d}, envs...))
		if len(ds) != 1 || ds[0].Code != diag.CodePolicyEntryUnknown || ds[0].File != "orders.yaml" || ds[0].Field != field {
			t.Errorf("%s: %+v", field, ds)
		}
	}
	// A table that sends nothing has none of them.
	got, ds = Resolve(append([]parse.Definition{policy, {Kind: "dynamodb-table", Name: "orders", File: "orders.yaml", Attrs: m{"name": "orders"}}}, envs...))
	for _, s := range got.All("orders") {
		if s.Path[0] == "retries" || s.Path[0] == "alarm" {
			t.Errorf("%s, of a table without events", s.Name)
		}
	}
	if len(ds) > 0 {
		t.Error(ds)
	}
}
