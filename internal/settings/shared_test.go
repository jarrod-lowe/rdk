package settings

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// source is a definition of external-policies with the policies that it brings.
func source(name, version string, policies ...parse.Definition) parse.Definition {
	d := parse.Definition{Kind: "external-policies", Name: name, File: name + ".yaml", Attrs: map[string]any{"name": name}}
	for _, p := range policies {
		p.File, p.From = "rdk-fetched/"+name+"/"+p.File, parse.Source{Name: name, Version: version}
		d.Shared = append(d.Shared, p)
	}
	return d
}

const logDays = "log_retention_days"

// The design's order, for each type by itself.
func TestASharedDefaultGivesWayToTheRepositorysOwn(t *testing.T) {
	envs := []parse.Definition{env("dev", "dev"), env("stage", "stage"), env("prod", "prod")}
	house := func(v values) parse.Definition {
		return source("house-rules", "v1.2.0", defaults("functions.yaml", map[string]values{logDays: v}))
	}
	for name, tt := range map[string]struct {
		attrs    map[string]any
		own      values
		shared   values
		want     map[string]any
		replaced []string
	}{
		"only shared":                {nil, nil, values{"default": 30, "prod": 365}, map[string]any{"dev": 30, "stage": 30, "prod": 365}, nil},
		"one type of its own":        {nil, values{"dev": 3}, values{"default": 30, "prod": 365}, map[string]any{"dev": 3, "stage": 30, "prod": 365}, []string{"dev 30 3"}},
		"every type of its own":      {nil, values{"default": 7}, values{"prod": 365}, map[string]any{"dev": 7, "stage": 7, "prod": 7}, []string{"prod 365 7"}},
		"the same value of its own":  {nil, values{"default": 7}, values{"default": 7}, map[string]any{"dev": 7, "stage": 7, "prod": 7}, nil},
		"none for a type":            {nil, nil, values{"prod": 365}, map[string]any{"dev": 30, "stage": 30, "prod": 365}, nil},
		"the definition's own value": {map[string]any{logDays: 14}, nil, values{"prod": 365}, map[string]any{"dev": 14, "stage": 14, "prod": 14}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			attrs := tt.attrs
			if attrs == nil {
				attrs = map[string]any{}
			}
			defs := append(slices.Clone(envs), function("f", attrs), house(tt.shared))
			if tt.own != nil {
				defs = append(defs, defaults("house.yaml", map[string]values{logDays: tt.own}))
			}
			table, ds := Resolve(defs)
			if len(ds) > 0 {
				t.Fatalf("%+v", ds)
			}
			got := map[string]any{}
			for _, s := range table.All("f") {
				for env, v := range s.In {
					if s.Name == logDays {
						got[env] = v.Value
					}
				}
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Error(diff)
			}
			var replaced []string
			for _, r := range table.Replaced() {
				if r.Policy != "policy/lambda" || r.Setting != logDays || r.Own.Source.File != "house.yaml" || r.Shared.Source.Shared != (Shared{"house-rules/functions", "v1.2.0"}) {
					t.Errorf("%+v", r)
				}
				replaced = append(replaced, strings.Join([]string{r.Type, textOf(r.Shared), textOf(r.Own)}, " "))
			}
			if diff := cmp.Diff(tt.replaced, replaced); diff != "" {
				t.Error(diff)
			}
		})
	}
}

func textOf(v Value) string { return fmt.Sprint(v.Value) }

// A definition asks for a shared entry as for one of the repository's own, and so does a default
// of the repository's own. What is behind a value is kept, for rdk explain.
func TestASharedEntry(t *testing.T) {
	shared := source("house-rules", "v1.2.0", sizes("functions.yaml", map[string]values{"large": {"default": 384, "prod": 512}}),
		defaults("more.yaml", map[string]values{"memory_mb": {"default": 256}}))
	f := function("f", map[string]any{"size_policy": "large"})
	table, ds := Resolve([]parse.Definition{env("prod", "prod"), f, shared})
	if len(ds) > 0 {
		t.Fatalf("%+v", ds)
	}
	in := table.Of("f")[0]
	if got, want := in.In["prod"].Source.Says("rdk"), `size "large" in house-rules/functions v1.2.0 at rdk-fetched/house-rules/functions.yaml`; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	why := table.Why(f, in, "prod")
	if len(why) != 3 || why[1].Value != 256 || why[1].Source.Says("rdk") != "a default in house-rules/more v1.2.0 at rdk-fetched/house-rules/more.yaml" {
		t.Errorf("%+v", why)
	}

	keep := files("buckets.yaml", m{"retention": m{"keep": m{days: m{"default": 90}}}, "defaults": m{"retention": m{"default": "keep"}}})
	own := files("files.yaml", m{"defaults": m{"retention": m{"prod": "keep"}}})
	table, ds = Resolve([]parse.Definition{env("dev", "dev"), env("prod", "prod"), bucketDef("photos", m{}), source("house-rules", "v1.2.0", keep), own})
	if len(ds) > 0 {
		t.Fatalf("%+v", ds)
	}
	for _, s := range table.All("photos") {
		if s.Name != "retention."+days {
			continue
		}
		if v := s.In["dev"]; v.Value != 90 || v.Source.ByDefault("rdk") != ", by a default" {
			t.Errorf("%+v", v)
		}
		if v := s.In["prod"]; v.Value != 90 || v.Source.ByDefault("rdk") != ", by a default in rdk/files.yaml" {
			t.Errorf("%+v", v)
		}
	}
}

func TestSharedPoliciesThatClash(t *testing.T) {
	large := func(file string, mb int) parse.Definition {
		return sizes(file, map[string]values{"large": {"default": mb}})
	}
	logs := func(file string, v values) parse.Definition {
		return defaults(file, map[string]values{logDays: v})
	}
	for name, tt := range map[string]struct {
		defs             []parse.Definition
		code, file, says string
		hint             string
	}{
		"a size of its own": {[]parse.Definition{large("a.yaml", 128), source("house-rules", "v1.2.0", large("functions.yaml", 384))},
			diag.CodeSizeDuplicate, "a.yaml", `the size "large" is also defined in house-rules/functions v1.2.0 at rdk-fetched/house-rules/functions.yaml`, "another name"},
		"a size of two sources": {[]parse.Definition{source("team", "v2.0.0", large("x.yaml", 128)), source("house-rules", "v1.2.0", large("functions.yaml", 384))},
			diag.CodeSizeDuplicate, "rdk-fetched/team/x.yaml", `the size "large" is defined in team/x v2.0.0 at rdk-fetched/team/x.yaml, and also in house-rules/functions v1.2.0 at rdk-fetched/house-rules/functions.yaml`, "only one of the two sources"},
		"a default of two sources": {[]parse.Definition{source("team", "v2.0.0", logs("x.yaml", values{"prod": 90})), source("house-rules", "v1.2.0", logs("functions.yaml", values{"default": 30}))},
			diag.CodeDefaultDuplicate, "rdk-fetched/team/x.yaml", "the default of log_retention_days in policy/lambda, for the type prod, is given by more than one source: house-rules/functions v1.2.0 at rdk-fetched/house-rules/functions.yaml and team/x v2.0.0 at rdk-fetched/team/x.yaml", "own"},
		"a default of two sources, which it gives for another type": {[]parse.Definition{logs("a.yaml", values{"dev": 1}), source("team", "v2.0.0", logs("x.yaml", values{"default": 90})), source("house-rules", "v1.2.0", logs("functions.yaml", values{"default": 30}))},
			diag.CodeDefaultDuplicate, "rdk-fetched/team/x.yaml", "for the type stage and prod, is given", "what holds for stage and prod"},
		"a default of two sources, which it gives itself": {defs: []parse.Definition{logs("a.yaml", values{"prod": 7}), source("team", "v2.0.0", logs("x.yaml", values{"prod": 90})), source("house-rules", "v1.2.0", logs("functions.yaml", values{"default": 30}))}},
		"two sources for two types":                       {defs: []parse.Definition{source("team", "v2.0.0", logs("x.yaml", values{"prod": 90})), source("house-rules", "v1.2.0", logs("functions.yaml", values{"dev": 30}))}},
		"the name of a policy":                            {defs: []parse.Definition{large("functions.yaml", 128), source("house-rules", "v1.2.0", logs("functions.yaml", values{"dev": 30}))}},
	} {
		t.Run(name, func(t *testing.T) {
			for range 2 { // in any order
				_, ds := Resolve(tt.defs)
				if tt.code == "" {
					if len(ds) > 0 {
						t.Errorf("%+v", ds)
					}
					continue
				}
				if len(ds) != 1 || ds[0].Code != tt.code || ds[0].File != tt.file || !strings.Contains(ds[0].Summary, tt.says) || !strings.Contains(ds[0].Hint, tt.hint) {
					t.Errorf("%+v", ds)
				}
				slices.Reverse(tt.defs)
			}
		})
	}
}

// A source has to be complete by itself, as it does not know who takes it. In a repository that
// takes it, what no environment there needs is then no mistake.
func TestASourceIsCheckedByItself(t *testing.T) {
	capacity := func(v m) parse.Definition {
		return parse.Definition{Kind: "policy/dynamodb-table", Name: "tables", File: "tables.yaml", Attrs: m{"capacity": m{"c": v}}}
	}
	fixed := capacity(m{"mode": m{"default": "on-demand", "prod": "provisioned"}, "read_units": m{"prod": 5}, "write_units": m{"prod": 5}})
	for name, tt := range map[string]struct {
		policy parse.Definition
		codes  []string
		says   string
	}{
		"complete":       {policy: sizes("a.yaml", map[string]values{"large": {"dev": 1, "stage": 2, "prod": 3}})},
		"with a default": {policy: sizes("a.yaml", map[string]values{"large": {"default": 1}})},
		"for one mode":   {policy: fixed},
		"without a type": {sizes("a.yaml", map[string]values{"large": {"dev": 1, "stage": 2}}), []string{diag.CodeSizeIncomplete}, "no value for the type prod, which any repository that takes this policy can have"},
		"an entry that it does not have": {files("a.yaml", m{"retention": m{"keep": m{days: m{"default": 9}}}, "defaults": m{"retention": m{"default": "other"}}}),
			[]string{diag.CodePolicyEntryUnknown}, "in this policy or in another of the same source"},
		"an unknown type": {defaults("a.yaml", map[string]values{logDays: {"live": 9}}), []string{diag.CodePolicyTypeUnknown}, "not a type of environment"},
	} {
		t.Run(name, func(t *testing.T) {
			d := source("house-rules", "v1.2.0", tt.policy)
			var codes []string
			text := ""
			for _, d := range CheckShared(d.Shared) {
				codes = append(codes, d.Code)
				text += d.Summary + " | " + d.Hint
			}
			if !slices.Equal(codes, tt.codes) || !strings.Contains(text, tt.says) {
				t.Errorf("%q: %s", codes, text)
			}
			if len(tt.codes) == 0 {
				if _, ds := Resolve([]parse.Definition{env("dev", "dev"), d}); len(ds) > 0 {
					t.Errorf("where there is only dev: %+v", ds)
				}
			}
		})
	}
}

// policy/alarms has no block of defaults, but gives way in the same way.
func TestASharedPolicyForAlarms(t *testing.T) {
	quiet := source("house-rules", "v1.2.0", alarmPolicy("alarms.yaml", values{"dev": false}))
	table, ds := Resolve([]parse.Definition{env("dev", "dev"), quiet, alarmPolicy("own.yaml", values{"default": true})})
	if len(ds) > 0 {
		t.Fatalf("%+v", ds)
	}
	if r := table.Replaced(); len(r) != 1 || r[0].Policy != "policy/alarms" || r[0].Setting != "send" || r[0].Type != "dev" || r[0].Shared.Value != false || r[0].Own.Value != true {
		t.Errorf("%+v", r)
	}
}

// A policy can be about something else than a kind of resource, and then its blocks are not by type of
// environment: nothing here may check them as if they were.
func TestOnlyBlocksByTypeOfEnvironmentAreEntries(t *testing.T) {
	for at, want := range map[[2]string]string{
		{"policy/lambda", "sizes"}: "size", {"policy/s3-bucket", "retention"}: "retention",
		{"policy/lambda", "classes"}: "", {"policy/data-classification", "classes"}: "", {"policy/data-classification", "sizes"}: "",
	} {
		if got, ok := entryName(at[0], at[1]); got != want || ok != (want != "") {
			t.Errorf("%s: %q, %v", at, got, ok)
		}
	}
	d := defaults("a.yaml", map[string]values{logDays: {"default": 9}})
	if len(defaultsIn(d)) != 1 {
		t.Errorf("%v", defaultsIn(d))
	}
	if d.Kind = "policy/data-classification"; len(defaultsIn(d)) != 0 {
		t.Errorf("%v", defaultsIn(d))
	}
}
