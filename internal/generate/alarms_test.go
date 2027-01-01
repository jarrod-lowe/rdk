package generate

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// What a policy says of alarms is with the alarms, and not among the other settings.
func TestTheReadmeSaysWhenAlarmsGoOff(t *testing.T) {
	defs := []parse.Definition{
		envDef("dev", "dev"), envDef("prod", "prod"),
		{Kind: "queue", Name: "store", File: "store.yaml", Attrs: map[string]any{"name": "store"}},
		{Kind: "queue", Name: "jobs", File: "jobs.yaml", Attrs: lambda.WithFunction(map[string]any{"name": "jobs"},
			[]emit.Connected{{Target: "api", Kind: lambda.Name, Settings: map[string]any{"alarm_policy": "slow"}}})},
		{Kind: "policy/queue", Name: "q", File: "q.yaml", Attrs: map[string]any{"alarms": map[string]any{"slow": map[string]any{"oldest_minutes": map[string]any{"default": 60, "prod": 30}}}}},
		{Kind: "policy/alarms", Name: "quiet", File: "quiet.yaml", Attrs: map[string]any{"send": map[string]any{"dev": false}}},
	}
	envs := environmentsOf(defs)
	given, ds := settings.Resolve(defs)
	if len(ds) > 0 {
		t.Fatal(ds)
	}
	got := alarmsSection(defs, envs, given)
	want := "Whether alarms send messages: false in `dev` (a default, from `rdk/quiet.yaml`), true in `prod` (rdk's default).\n\nWhen each goes off:\n\n" +
		"- `jobs`: `alarm.set_aside` is 1 in every environment (rdk's default)\n" +
		"- `jobs`: `alarm.oldest_minutes` is 60 in `dev`, 30 in `prod` (alarm `slow`, from `rdk/q.yaml`)\n"
	if !strings.HasSuffix(got, "\n\n"+want) || !strings.Contains(got, "`alarm_topic`") || strings.Contains(got, "rdk-alarms") {
		t.Errorf("%s", got)
	}
	if got := settingsSection(defs, envs, given); got != "" {
		t.Errorf("they are here too:\n%s", got)
	}
	if got := alarmsSection(defs[:3], envs, given); got != "" {
		t.Errorf("without an alarm there is a section:\n%s", got)
	}
}

// The README is the same for every deployment, so it has what policies say and nothing of a deployment file.
func TestTheReadmeSaysWhereAlarmsGo(t *testing.T) {
	type m = map[string]any
	defs := []parse.Definition{
		envDef("dev", "dev"), envDef("prod", "prod"), envDef("stage", "stage"),
		{Kind: "lambda", Name: "api", File: "api.yaml", Attrs: m{"name": "api"}},
		{Kind: "policy/alarms", Name: "ours", File: "ours.yaml", Attrs: m{"send": m{"dev": false},
			"places": m{"on-call": m{"topic": m{"default": "on-call"}, "account": m{"default": "555555555555"}}, "team": m{"topic": m{"default": "team"}}}}},
		{Kind: "policy/alarms", Name: "where", File: "where.yaml", Attrs: m{"defaults": m{"place": m{"default": "on-call", "stage": "team"}}}},
	}
	envs := environmentsOf(defs)
	given, ds := settings.Resolve(defs)
	if len(ds) > 0 {
		t.Fatal(ds)
	}
	want := "then shows both:\n\n" +
		"- `prod`: the topic `on-call` in the account `555555555555` (place `on-call`, from `rdk/ours.yaml`, by a default in `rdk/where.yaml`)\n" +
		"- `stage`: the topic `team` in the environment's own account (place `team`, from `rdk/ours.yaml`, by a default in `rdk/where.yaml`)\n"
	if got := alarmsSection(defs, envs, given); !strings.Contains(got, want) {
		t.Errorf("%s", got)
	}
}
