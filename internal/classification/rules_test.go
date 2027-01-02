package classification

import (
	"slices"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind/policy"
)

// A new kind that can name a schema belongs in the README too.
func TestTheKindsThatCanNameASchema(t *testing.T) {
	want := []string{"dynamodb-table", "lambda", "live-updates", "queue", "schedule", "stepfunction", "terraform"}
	if got := canNameSchemas(); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
}

func TestWhichLevelsAboutSchemasAreLowered(t *testing.T) {
	f := policy.SchemaFindings[0]
	level := func(kind, resource, is string) Level {
		return Level{Finding: f, Kind: kind, Resource: resource, Level: is}
	}
	all, queues, shared := level("", "", "error"), level("queue", "", "warning"), level("", "", "error")
	shared.File = "shared.yaml"
	own := level("", "", "warning")
	for name, tc := range map[string]struct {
		held     []Level
		replaced []Replaced
		want     []string
	}{
		"nothing":                       {nil, nil, nil},
		"stricter than rdk":             {[]Level{all}, nil, nil},
		"ignored, as by rdk":            {[]Level{level("", "", "ignore")}, nil, nil},
		"a kind is lower":               {[]Level{all, queues}, nil, []string{"warning in place of error"}},
		"a kind is higher":              {[]Level{own, level("queue", "", "error")}, nil, nil},
		"a resource, below its kind":    {[]Level{all, queues, level("", "jobs", "ignore")}, nil, []string{"warning in place of error", "ignore in place of warning"}},
		"a resource as its kind":        {[]Level{queues, level("", "jobs", "warning")}, nil, nil},
		"a resource of another kind":    {[]Level{all, queues, level("", "api", "warning")}, nil, []string{"warning in place of error", "warning in place of error"}},
		"in place of a shared one":      {[]Level{own}, []Replaced{{shared, own}}, []string{"warning in place of error"}},
		"higher than the one it was":    {[]Level{all}, []Replaced{{own, all}}, nil},
		"an exception with no more say": {[]Level{level("", "jobs", "ignore")}, nil, nil},
	} {
		r := SchemaRules{levelSet{schemaPolicies, tc.held, tc.replaced}, map[string]string{"jobs": "queue", "api": "lambda"}}
		var got []string
		for _, l := range r.Lowered() {
			got = append(got, l.Level.Level+" in place of "+l.From)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}
