package settings

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// An entry for a lock says its mode and its days, or that there is no lock. One that only looks
// like a lock is refused, whether or not a bucket asks for it.
func TestALockSaysItsModeAndDays(t *testing.T) {
	both := []parse.Definition{env("dev", "dev"), env("live", "prod")}
	unused := `"lock.c.days" does nothing: it is only for where mode is not disabled, and that is in no environment`
	missing := `"lock.c.days" has no value for the type prod, which the environment live has. It needs one where mode is not disabled`
	for name, tt := range map[string]struct {
		envs []parse.Definition
		lock m
		want []string // code, field, summary and hint
	}{
		"both":                      {both, m{"mode": m{"default": "governance"}, "days": m{"default": 1, "prod": 30}}, nil},
		"compliance in one":         {both, m{"mode": m{"default": "governance", "prod": "compliance"}, "days": m{"default": 1}}, nil},
		"none in dev":               {both, m{"mode": m{"default": "governance", "dev": "disabled"}, "days": m{"prod": 30}}, nil},
		"none":                      {both, m{"mode": m{"default": "disabled"}}, nil},
		"no environments":           {nil, m{"mode": m{"default": "governance", "dev": "disabled"}, "days": m{"prod": 30, "stage": 2}}, nil},
		"no days":                   {both, m{"mode": m{"default": "disabled", "prod": "compliance"}}, []string{diag.CodePolicyEntryIncomplete, "lock.c.days", missing, "add prod, or add default for every type that is not listed"}},
		"days for the wrong type":   {both, m{"mode": m{"default": "disabled", "prod": "governance"}, "days": m{"dev": 1}}, []string{diag.CodePolicyEntryIncomplete, "lock.c.days", missing, "add prod, or add default for every type that is not listed"}},
		"the mode forgotten":        {both, m{"days": m{"default": 30}}, []string{diag.CodePolicyEntryUnused, "lock.c.days", unused, "remove it, or set mode to governance or compliance"}},
		"days that are never used":  {both, m{"mode": m{"default": "disabled"}, "days": m{"default": 30}}, []string{diag.CodePolicyEntryUnused, "lock.c.days", unused, "remove it, or set mode to governance or compliance"}},
		"a mode without a type":     {both, m{"mode": m{"prod": "governance"}, "days": m{"default": 30}}, []string{diag.CodePolicyEntryIncomplete, "lock.c.mode", `"lock.c.mode" has no value for the type dev, which the environment dev has`, "add dev, or add default for every type that is not listed"}},
		"locked where nothing runs": {both, m{"mode": m{"default": "disabled", "stage": "governance"}, "days": m{"stage": 3}}, []string{diag.CodePolicyEntryUnused, "lock.c.days", unused, "remove it, or set mode to governance or compliance"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, ds := Resolve(append([]parse.Definition{files("files.yaml", m{"lock": m{"c": tt.lock}})}, tt.envs...))
			var got []string
			for _, d := range ds {
				got = append(got, d.Code, d.Field, d.Summary, d.Hint)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Error(diff)
			}
		})
	}
}

// The mode and the days that a bucket gets, and what is wrong with them beside its other settings.
func TestABucketsLock(t *testing.T) {
	envs := []parse.Definition{env("dev", "dev"), env("prod", "prod")}
	policy := files("files.yaml", m{
		"lock": m{
			"safe":    m{"mode": m{"default": "governance", "dev": "disabled"}, "days": m{"default": 30}},
			"long":    m{"mode": m{"default": "compliance"}, "days": m{"default": 1, "prod": 365}},
			"none":    m{"mode": m{"default": "disabled"}},
			"one-day": m{"mode": m{"default": "governance"}, "days": m{"default": 1}},
		},
		"retention": m{
			"week":  m{versions: m{"default": 7}},
			"year":  m{versions: m{"default": 365}},
			"never": m{versions: m{"default": "never"}},
			"files": m{days: m{"default": 3}, versions: m{"default": 30}},
		},
	})
	byDefault := files("house.yaml", m{"defaults": m{"lock": m{"default": "safe"}}})
	kept := func(what, old, n string) string {
		return "old versions of " + what + " should be removed after " + old + " in prod, and their lock can last for longer: S3 keeps each until " + n + " after it was written"
	}
	for name, tt := range map[string]struct {
		attrs     m
		more      []parse.Definition
		dev, prod []any    // mode and days
		want      []string // code, field and summary
	}{
		"nothing said":         {m{}, nil, []any{"disabled", nil}, []any{"disabled", nil}, nil},
		"by type":              {m{"lock_policy": "safe"}, nil, []any{"disabled", nil}, []any{"governance", 30}, nil},
		"by a default":         {m{}, []parse.Definition{byDefault}, []any{"disabled", nil}, []any{"governance", 30}, nil},
		"out of the default":   {m{"lock_policy": "none"}, []parse.Definition{byDefault}, []any{"disabled", nil}, []any{"disabled", nil}, nil},
		"no versions, no lock": {m{"versions": false, "lock_policy": "none"}, nil, []any{"disabled", nil}, []any{"disabled", nil}, nil},
		"no versions": {m{"versions": false, "lock_policy": "safe"}, nil, []any{"disabled", nil}, []any{"governance", 30},
			[]string{diag.CodeLockWithoutVersions, "versions", `"versions" is false, and the bucket has a lock in prod, which only works with versions`}},
		"no versions, and a default": {m{"versions": false}, []parse.Definition{byDefault}, []any{"disabled", nil}, []any{"governance", 30},
			[]string{diag.CodeLockWithoutVersions, "versions", `"versions" is false, and the bucket has a lock in prod, which only works with versions`}},
		"rdk's own retention is shorter": {m{"lock_policy": "long"}, nil, []any{"compliance", 1}, []any{"compliance", 365},
			[]string{diag.CodeLockOutlastsRetention, "lock_policy", kept("files", "30 days", "365 days")}},
		"its own is shorter": {m{"lock_policy": "safe", "retention_policy": "week"}, nil, []any{"disabled", nil}, []any{"governance", 30},
			[]string{diag.CodeLockOutlastsRetention, "retention_policy", kept("files", "7 days", "30 days")}},
		"as long":                  {m{"lock_policy": "long", "retention_policy": "year"}, nil, []any{"compliance", 1}, []any{"compliance", 365}, nil},
		"never removed":            {m{"lock_policy": "long", "retention_policy": "never"}, nil, []any{"compliance", 1}, []any{"compliance", 365}, nil},
		"files removed by age":     {m{"lock_policy": "safe", "retention_policy": "files"}, nil, []any{"disabled", nil}, []any{"governance", 30}, nil},
		"longer than a day's lock": {m{"lock_policy": "one-day", "retention_policy": "week"}, nil, []any{"governance", 1}, []any{"governance", 1}, nil},
		"a folder is shorter": {m{"lock_policy": "safe", "folders": m{"a": m{"retention_policy": "week"}}}, nil, []any{"disabled", nil}, []any{"governance", 30},
			[]string{diag.CodeLockOutlastsRetention, "folders.a.retention_policy", kept("files in the folder a", "7 days", "30 days")}},
		"a folder like the rest": {m{"lock_policy": "safe", "retention_policy": "week", "folders": m{"a": m{"retention_policy": "week"}}}, nil, []any{"disabled", nil}, []any{"governance", 30},
			[]string{diag.CodeLockOutlastsRetention, "retention_policy", kept("files", "7 days", "30 days")}},
	} {
		t.Run(name, func(t *testing.T) {
			table, ds := Resolve(append(append(slices.Clone(envs), policy, bucketDef("photos", tt.attrs)), tt.more...))
			got := map[string][]any{}
			for _, s := range table.All("photos") {
				if s.Path[0] == "lock" {
					got["dev"] = append(got["dev"], s.In["dev"].Value)
					got["prod"] = append(got["prod"], s.In["prod"].Value)
				}
			}
			if diff := cmp.Diff(map[string][]any{"dev": tt.dev, "prod": tt.prod}, got); diff != "" {
				t.Error(diff)
			}
			var said []string
			for _, d := range ds {
				said = append(said, d.Code, d.Field, d.Summary)
				if d.File != "photos.yaml" || d.Hint == "" || diag.IsWarning(d.Code) != (d.Code == diag.CodeLockOutlastsRetention) {
					t.Errorf("%+v", d)
				}
			}
			if diff := cmp.Diff(tt.want, said); diff != "" {
				t.Error(diff)
			}
		})
	}
}
