package settings

import (
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

func rolloutPolicy(file string, rollouts m, defaults values) parse.Definition {
	d := parse.Definition{Kind: policy.Rollout, Name: strings.TrimSuffix(file, ".yaml"), File: file, Attrs: m{"defaults": m{}}}
	if rollouts != nil {
		d.Attrs["rollouts"] = rollouts
	}
	if defaults != nil {
		d.Attrs["defaults"] = m{"rollout": map[string]any(defaults)}
	}
	return d
}

func canaryOf(share string, runs int, wait string) m {
	return m{"strategy": "canary", "steps": []map[string]any{{"share": share, "test_runs": runs, "wait_after_each": wait}}}
}

func sharedFrom(source string, d parse.Definition) parse.Definition {
	d.File = "rdk-fetched/" + source + "/" + d.File
	d.From = parse.Source{Name: source, Version: "v1.0.0"}
	return parse.Definition{Kind: "external-policies", Name: source, File: source + ".yaml", Shared: []parse.Definition{d}}
}

func TestWhichRolloutAnEnvironmentHas(t *testing.T) {
	envs := []parse.Definition{env("dev", "dev"), env("prod-eu", "prod"), function("api", m{})}
	with := func(ds ...parse.Definition) []parse.Definition { return append(slices.Clone(envs), ds...) }
	slow := m{"slow": canaryOf("10%", 10, "1 minute")}
	for name, tt := range map[string]struct {
		defs      []parse.Definition
		dev, prod string // the name, its shares, and the files that define and name it
	}{
		"no policy":         {envs, "quick 0%  ", "careful 0%, 10%, 50%  "},
		"one of rdk's":      {with(rolloutPolicy("a.yaml", nil, values{"prod": "quick"})), "quick 0%  ", "quick 0%  a.yaml"},
		"one of its own":    {with(rolloutPolicy("a.yaml", slow, values{"default": "slow"})), "slow 10% a.yaml a.yaml", "slow 10% a.yaml a.yaml"},
		"in two files":      {with(rolloutPolicy("a.yaml", slow, nil), rolloutPolicy("b.yaml", nil, values{"prod": "slow"})), "quick 0%  ", "slow 10% a.yaml b.yaml"},
		"in place of rdk's": {with(rolloutPolicy("a.yaml", m{"careful": canaryOf("20%", 10, "1 minute")}, nil)), "quick 0%  ", "careful 20% a.yaml "},
		"shared, and its own for one type": {with(sharedFrom("house", rolloutPolicy("r.yaml", slow, values{"default": "slow"})), rolloutPolicy("a.yaml", nil, values{"dev": "immediate"})),
			"immediate   a.yaml", "slow 10% rdk-fetched/house/r.yaml rdk-fetched/house/r.yaml"},
	} {
		table, ds := Resolve(tt.defs)
		if len(ds) > 0 {
			t.Errorf("%s: %+v", name, ds)
		}
		for typ, want := range map[string]string{"dev": tt.dev, "prod": tt.prod} {
			got := table.Rollout(typ)
			if text := strings.Join([]string{got.Name, got.Shares(), got.DefinedIn.File, got.Source.File}, " "); text != want {
				t.Errorf("%s, %s: %q, want %q", name, typ, text, want)
			}
		}
	}
}

func TestARolloutPolicyThatIsWrong(t *testing.T) {
	envs := []parse.Definition{env("dev", "dev"), env("prod-eu", "prod"), function("api", m{})}
	slow := m{"slow": canaryOf("10%", 10, "1 minute")}
	for name, tt := range map[string]struct {
		defs              []parse.Definition
		code, file, field string
	}{
		"no such rollout": {[]parse.Definition{rolloutPolicy("a.yaml", nil, values{"prod": "slow"})}, diag.CodePolicyEntryUnknown, "a.yaml", "defaults.rollout.prod"},
		"two of a name":   {[]parse.Definition{rolloutPolicy("a.yaml", slow, nil), rolloutPolicy("b.yaml", slow, nil)}, diag.CodePolicyEntryDuplicate, "b.yaml", "rollouts.slow"},
		"two defaults": {[]parse.Definition{rolloutPolicy("a.yaml", nil, values{"prod": "quick"}), rolloutPolicy("b.yaml", nil, values{"prod": "careful"})},
			diag.CodeDefaultDuplicate, "b.yaml", "defaults.rollout.prod"},
		"the name of an environment": {[]parse.Definition{rolloutPolicy("a.yaml", nil, values{"prod-eu": "quick"})}, diag.CodePolicyTypeUnknown, "a.yaml", "defaults.rollout.prod-eu"},
		"too short for alarms":       {[]parse.Definition{rolloutPolicy("a.yaml", m{"short": canaryOf("10%", 1, "1 minute")}, values{"default": "short"})}, diag.CodeRolloutTooShort, "a.yaml", "rollouts.short"},
		"no wait, with real calls":   {[]parse.Definition{rolloutPolicy("a.yaml", m{"short": canaryOf("10%", 1, "0 seconds")}, values{"default": "short"})}, diag.CodeRolloutTooShort, "a.yaml", "rollouts.short"},
	} {
		_, ds := Resolve(append(slices.Clone(envs), tt.defs...))
		if len(ds) != 1 || ds[0].Code != tt.code || ds[0].File != tt.file || ds[0].Field != tt.field || ds[0].Hint == "" {
			t.Errorf("%s: %+v", name, ds)
		}
	}
	// One that no environment has is not worth a warning, nor is one in a project with no functions.
	short := m{"short": canaryOf("10%", 1, "1 minute")}
	if _, ds := Resolve(append(slices.Clone(envs), rolloutPolicy("a.yaml", short, values{"stage": "short"}))); len(ds) > 0 {
		t.Errorf("not in use: %+v", ds)
	}
	if _, ds := Resolve([]parse.Definition{env("dev", "dev"), rolloutPolicy("a.yaml", short, values{"default": "short"})}); len(ds) > 0 {
		t.Errorf("no functions: %+v", ds)
	}
}

// A source of shared policies is checked by itself: it can name only its own rollouts and rdk's.
func TestSharedRollouts(t *testing.T) {
	for want, name := range map[int]string{0: "immediate", 1: "ours"} {
		if ds := CheckShared([]parse.Definition{rolloutPolicy("a.yaml", nil, values{"default": name})}); len(ds) != want {
			t.Errorf("%s: %+v", name, ds)
		}
	}
}

func TestARolloutIsExplained(t *testing.T) {
	table, _ := Resolve([]parse.Definition{env("dev", "dev"), env("prod", "prod"), function("api", m{}),
		rolloutPolicy("a.yaml", m{"slow": canaryOf("10%", 10, "1 minute")}, nil), rolloutPolicy("b.yaml", nil, values{"prod": "slow", "dev": "immediate"})})
	got := map[string]map[string]Value{}
	for _, s := range table.All("api") {
		got[s.Name] = s.In
	}
	for row, want := range map[string]map[string]Value{
		"rollout":          {"prod": {Value: "slow", Source: Source{File: "b.yaml", Key: "prod"}}, "dev": {Value: "immediate", Source: Source{File: "b.yaml", Key: "dev"}}},
		"rollout.strategy": {"prod": {Value: "canary", Source: Source{File: "a.yaml", Field: "rollout", Entry: "slow", Chosen: "b.yaml"}}},
		"rollout.steps": {"prod": {Value: "10%", Source: Source{File: "a.yaml", Field: "rollout", Entry: "slow", Chosen: "b.yaml"}},
			"dev": {Source: Source{Unused: "rollout.strategy is all_at_once"}}},
	} {
		for e, v := range want {
			if got[row][e] != v {
				t.Errorf("%s in %s: %+v, want %+v", row, e, got[row][e], v)
			}
		}
	}
	if len(table.Of("api")) > 0 {
		t.Errorf("the module is told %+v", table.Of("api"))
	}
}
