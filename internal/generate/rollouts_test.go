package generate

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

func TestTheReadmeSaysHowNewCodeGetsItsCalls(t *testing.T) {
	type m = map[string]any
	given, ds := settings.Resolve([]parse.Definition{{Kind: "policy/rollout", Name: "rollout", File: "rollout.yaml", Attrs: m{
		"rollouts": m{"slow": m{"strategy": "canary", "steps": []m{{"share": "5%", "test_runs": 10, "wait_after_each": "90 seconds"}}}},
		"defaults": m{"rollout": m{"prod": "slow", "stage": "immediate"}}}}})
	if len(ds) > 0 {
		t.Fatal(ds)
	}
	envs := []naming.Environment{{Name: "dev", Type: "dev"}, {Name: "test", Type: "stage"}, {Name: "live", Type: "prod"}}
	got := rolloutsSection(envs, []string{"api"}, given)
	for _, want := range []string{
		"| `dev` | `quick` | 0%, and then all | 0 seconds |\n", "| `test` | `immediate` | all at once | none |\n", "| `live` | `slow` | 5%, and then all | 15 minutes |\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the README lacks %q:\n%s", want, got)
		}
	}
	if rolloutsSection(envs, nil, given) != "" || rolloutsSection(nil, []string{"api"}, given) != "" {
		t.Error("it says so without functions, or without environments")
	}
}
