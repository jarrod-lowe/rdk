package settings

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

func tableDef(name string, attrs map[string]any) parse.Definition {
	return parse.Definition{Kind: "dynamodb-table", Name: name, File: name + ".yaml", Attrs: attrs}
}

// tables is a policy with one capacity, and what else is given.
func tables(name string, capacity, defaults m) parse.Definition {
	attrs := m{"capacity": m{name: capacity}}
	if defaults != nil {
		attrs["defaults"] = defaults
	}
	return parse.Definition{Kind: "policy/dynamodb-table", Name: "tables", File: "tables.yaml", Attrs: attrs}
}

// A level is only for one of the modes, so what a policy says of it is checked only where
// that is the mode, whether or not a table asks for the entry.
func TestALevelIsOnlyForItsMode(t *testing.T) {
	both := []parse.Definition{env("dev", "dev"), env("live", "prod")}
	steady := m{"default": "on-demand", "prod": "provisioned"}
	for name, tt := range map[string]struct {
		envs     []parse.Definition
		capacity m
		want     []string // code, field and summary
	}{
		"provisioned in one":        {both, m{"mode": steady, "read_units": m{"prod": 20}, "write_units": m{"prod": 10}}, nil},
		"a value for every type":    {both, m{"mode": steady, "read_units": m{"default": 20}, "write_units": m{"default": 10}, "max_read_units": m{"default": 5}}, nil},
		"a ceiling for one":         {both, m{"mode": steady, "read_units": m{"prod": 20}, "write_units": m{"prod": 10}, "max_read_units": m{"dev": 5}}, nil},
		"only a ceiling":            {both, m{"max_write_units": m{"default": "unlimited"}}, nil},
		"no environments":           {nil, m{"mode": steady, "read_units": m{"prod": 20}, "write_units": m{"prod": 10}}, nil},
		"a level that is left out":  {both, m{"mode": steady, "read_units": m{"prod": 20}}, []string{diag.CodePolicyEntryIncomplete, "capacity.c.write_units", `"capacity.c.write_units" has no value for the type prod, which the environment live has. It needs one where mode is provisioned`}},
		"a level for another type":  {both, m{"mode": steady, "read_units": m{"prod": 20}, "write_units": m{"dev": 10}}, []string{diag.CodePolicyEntryIncomplete, "capacity.c.write_units", `"capacity.c.write_units" has no value for the type prod, which the environment live has. It needs one where mode is provisioned`}},
		"left out, no environments": {nil, m{"mode": steady, "read_units": m{"prod": 20}}, []string{diag.CodePolicyEntryIncomplete, "capacity.c.write_units", `"capacity.c.write_units" has no value. It needs one where mode is provisioned`}},
		"a ceiling without a type":  {both, m{"max_read_units": m{"prod": 5}}, []string{diag.CodePolicyEntryIncomplete, "capacity.c.max_read_units", `"capacity.c.max_read_units" has no value for the type dev, which the environment dev has. It needs one where mode is on-demand`}},
		"a level that nothing uses": {both, m{"mode": m{"default": "on-demand"}, "read_units": m{"default": 5}}, []string{diag.CodePolicyEntryUnused, "capacity.c.read_units", `"capacity.c.read_units" does nothing: it is only for where mode is provisioned, and that is in no environment`}},
		"a level and rdk's mode":    {both, m{"read_units": m{"default": 5}}, []string{diag.CodePolicyEntryUnused, "capacity.c.read_units", `"capacity.c.read_units" does nothing: it is only for where mode is provisioned, and that is in no environment`}},
		"a ceiling that nothing uses": {both, m{"mode": m{"default": "provisioned"}, "read_units": m{"default": 5}, "write_units": m{"default": 5}, "max_read_units": m{"default": 5}},
			[]string{diag.CodePolicyEntryUnused, "capacity.c.max_read_units", `"capacity.c.max_read_units" does nothing: it is only for where mode is on-demand, and that is in no environment`}},
		// One mistake, one error.
		"a mode without a type": {both, m{"mode": m{"prod": "provisioned"}, "read_units": m{"prod": 20}, "write_units": m{"prod": 20}, "max_read_units": m{"dev": 5}},
			[]string{diag.CodePolicyEntryIncomplete, "capacity.c.mode", `"capacity.c.mode" has no value for the type dev, which the environment dev has`}},
	} {
		t.Run(name, func(t *testing.T) {
			_, ds := Resolve(append([]parse.Definition{tables("c", tt.capacity, nil)}, tt.envs...))
			var got []string
			for _, d := range ds {
				if d.File != "tables.yaml" || d.Hint == "" {
					t.Errorf("%+v", d)
				}
				got = append(got, d.Code, d.Field, d.Summary)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Error(diff)
			}
		})
	}
}

// The module gets no level for a mode that the environment does not have, and rdk explain
// says why there is none.
func TestWhatATableGets(t *testing.T) {
	defs := []parse.Definition{env("dev", "dev"), env("live", "prod"), tableDef("main", m{"capacity_policy": "c"}), tableDef("plain", m{}),
		tables("c", m{"mode": m{"default": "on-demand", "prod": "provisioned"}, "read_units": m{"default": 20}, "write_units": m{"default": 10}, "max_read_units": m{"default": "unlimited"}},
			m{"deletion_protection": m{"dev": false}})}
	table, ds := Resolve(defs)
	if len(ds) != 1 || ds[0].Code != diag.CodeTableProvisioned || ds[0].File != "main.yaml" || ds[0].Field != "capacity_policy" ||
		ds[0].Summary != `AWS charges for this table all the time, used or not: 20 read units and 10 write units in live ("c" in tables.yaml)` {
		t.Fatalf("%+v", ds)
	}
	for name, want := range map[string]map[string]m{
		"dev":  {"main": {"capacity.mode": "on-demand", "capacity.max_read_units": "unlimited", "capacity.read_units": nil, "capacity.write_units": nil, "deletion_protection": false}, "plain": {"deletion_protection": false}},
		"live": {"main": {"capacity.mode": "provisioned", "capacity.max_read_units": nil, "capacity.read_units": 20, "capacity.write_units": 10, "deletion_protection": true}, "plain": {"deletion_protection": true}},
	} {
		if diff := cmp.Diff(want, table.Varying(name)); diff != "" {
			t.Errorf("%s: %s", name, diff)
		}
	}
	for _, s := range table.All("main") {
		if s.Name != "capacity.read_units" {
			continue
		}
		why := table.Why(defs[2], s, "dev")
		if len(why) != 1 || why[0] != (Value{Source: Source{Unused: "capacity.mode is on-demand"}}) {
			t.Errorf("%+v", why)
		}
		if why := table.Why(defs[2], s, "prod"); len(why) != 1 || why[0].Value != 20 {
			t.Errorf("%+v", why)
		}
	}
}

// One ceiling can be unlimited, and not both. An environment where the table is provisioned
// has no ceilings.
func TestATableWithNoCeiling(t *testing.T) {
	free := m{"default": "unlimited"}
	for name, tt := range map[string]struct {
		capacity m
		want     string
	}{
		"reads":            {m{"max_read_units": free}, ""},
		"writes":           {m{"max_write_units": free}, ""},
		"both":             {m{"max_read_units": free, "max_write_units": free}, "in dev"},
		"both in one":      {m{"max_read_units": free, "max_write_units": m{"default": 5, "prod": "unlimited"}}, "in live"},
		"one in each":      {m{"max_read_units": m{"default": 5, "prod": "unlimited"}, "max_write_units": m{"default": "unlimited", "prod": 5}}, ""},
		"both, not in use": {m{"mode": m{"default": "on-demand", "prod": "provisioned"}, "read_units": m{"prod": 2}, "write_units": m{"prod": 2}, "max_read_units": m{"default": 5, "prod": "unlimited"}, "max_write_units": free}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, ds := Resolve([]parse.Definition{env("dev", "dev"), env("live", "prod"), tableDef("main", m{"capacity_policy": "c"}), tables("c", tt.capacity, nil)})
			var got []diag.Diagnostic
			for _, d := range ds {
				if d.Code != diag.CodeTableProvisioned {
					got = append(got, d)
				}
			}
			if tt.want == "" {
				if len(got) > 0 {
					t.Fatalf("%+v", got)
				}
				return
			}
			if len(got) != 1 || got[0].Code != diag.CodeTableNoCeiling || got[0].File != "main.yaml" || got[0].Field != "capacity_policy" || got[0].Hint == "" ||
				got[0].Summary != `both ceilings of this table are unlimited `+tt.want+` ("c" in tables.yaml), and every plan would then show a change that does nothing` {
				t.Fatalf("%+v", got)
			}
		})
	}
}

// With no policy a table is on-demand in every environment and nobody is warned, and the
// module's own values hold.
func TestATableThatNoPolicySaysAnythingOf(t *testing.T) {
	for _, envs := range [][]parse.Definition{nil, {env("dev", "dev"), env("live", "prod")}} {
		table, ds := Resolve(append(envs, tableDef("main", m{})))
		if len(ds) > 0 || len(table.Of("main")) > 0 || table.Varies() {
			t.Errorf("%+v, %+v", ds, table.Of("main"))
		}
		for _, s := range table.All("main") {
			if s.Name == "capacity.mode" && s.Same != "on-demand" || s.Name == "deletion_protection" && s.Same != true {
				t.Errorf("%s is %v", s.Name, s.Same)
			}
		}
	}
}

// The default of a policy can make a table provisioned too, and the warning is the same.
func TestATableThatADefaultMakesProvisioned(t *testing.T) {
	steady := tables("steady", m{"mode": m{"default": "provisioned"}, "read_units": m{"default": 2, "prod": 20}, "write_units": m{"default": 1}}, m{"capacity": m{"default": "steady"}})
	_, ds := Resolve([]parse.Definition{env("dev", "dev"), env("live", "prod"), tableDef("main", m{}), steady})
	if len(ds) != 1 || !diag.IsWarning(ds[0].Code) || !strings.Contains(ds[0].Summary, `2 read units and 1 write units in dev ("steady" in tables.yaml), and 20 read units and 1 write units in live`) {
		t.Errorf("%+v", ds)
	}
	_, ds = Resolve([]parse.Definition{tableDef("main", m{}), steady})
	if len(ds) != 1 || !strings.Contains(ds[0].Summary, "in an environment of type prod") {
		t.Errorf("%+v", ds)
	}
}

func TestTheHintForACapacityThatNoPolicyHas(t *testing.T) {
	_, ds := Resolve([]parse.Definition{tableDef("main", m{"capacity_policy": "small"})})
	if len(ds) != 1 || ds[0].Field != "capacity_policy" || !strings.Contains(ds[0].Hint, "capacity:\n    small: { mode: { default: on-demand }, max_read_units: { default: 1000 }, max_write_units: { default: 500 } }") {
		t.Errorf("%+v", ds)
	}
}
