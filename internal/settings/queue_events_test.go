package settings

import (
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/kind/queue"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// A queue with a function and a bus has a retry_policy and an alarm_policy in both connections. Those for the function
// are of policy/queue, and those for the bus of policy/event-bus, also when an entry of each has the same name.
func TestTheTwoPoliciesOfAQueueWithAFunctionAndABus(t *testing.T) {
	queues := parse.Definition{Kind: "policy/queue", Name: "queues", File: "queues.yaml", Attrs: m{
		"retries":  m{"quick": m{"waits_seconds": m{"default": []int{7}}}},
		"alarms":   m{"calm": m{"set_aside": m{"default": 9}}},
		"defaults": m{"alarm": m{"default": "calm"}, "max_concurrent": m{"default": 4}},
	}}
	buses := busPolicy(m{
		"retries":  m{"quick": m{"keep_trying_minutes": m{"default": 5}}},
		"alarms":   m{"calm": m{"undelivered": m{"default": 6}}},
		"defaults": m{"retry": m{"default": "quick"}},
	})
	jobs := func(function, bus m) parse.Definition {
		return parse.Definition{Kind: "queue", Name: "jobs", File: "jobs.yaml", Attrs: queue.New().WithConnections(m{"name": "jobs"}, []emit.Connected{
			{Target: "events", Kind: "event-bus", Settings: bus}, {Target: "worker", Kind: lambda.Name, Settings: function}})}
	}
	names := func(more m) m {
		out := m{"events": []string{"placed"}}
		for k, v := range more {
			out[k] = v
		}
		return out
	}
	envs := []parse.Definition{env("dev", "dev"), busDef(m{}), function("worker", m{})}
	values := func(d parse.Definition) map[string]any {
		got, ds := Resolve(append([]parse.Definition{queues, buses, d}, envs...))
		if len(ds) > 0 {
			t.Fatalf("%+v", ds)
		}
		out := map[string]any{}
		for _, s := range got.All("jobs") {
			out[s.Name] = s.In["dev"].Value
		}
		return out
	}
	for name, c := range map[string]struct {
		function, bus m
		want          map[string]any
	}{
		"both name them":   {m{"retry_policy": "quick"}, names(m{"alarm_policy": "calm"}), map[string]any{"alarm.set_aside": 9, "alarm.undelivered": 6, "alarm.unrecorded": 1, "alarm.oldest_minutes": 15, "retries.events/0.keep_trying_minutes": 5, "max_concurrent": 4}},
		"neither does":     {m{}, names(nil), map[string]any{"alarm.set_aside": 9, "alarm.undelivered": 1, "retries.events/0.keep_trying_minutes": 5}},
		"the queue's only": {m{"alarm_policy": "calm"}, names(nil), map[string]any{"alarm.set_aside": 9, "alarm.undelivered": 1}},
	} {
		got := values(jobs(c.function, c.bus))
		for setting, want := range c.want {
			if got[setting] != want {
				t.Errorf("%s: %s is %v, want %v", name, setting, got[setting], want)
			}
		}
	}
	for field, d := range map[string]parse.Definition{
		"connections.worker[0].retry_policy": jobs(m{"retry_policy": "brief"}, names(nil)),
		"connections.events[0].retry_policy": jobs(m{}, names(m{"retry_policy": "brief"})),
	} {
		_, ds := Resolve(append([]parse.Definition{queues, buses, d}, envs...))
		if len(ds) != 1 || ds[0].Code != diag.CodePolicyEntryUnknown || ds[0].Field != field {
			t.Errorf("%s: %+v", field, ds)
		}
	}
}
