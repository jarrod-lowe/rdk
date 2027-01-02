package settings

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// records is a policy/logs or a policy/traces.
func records(what, file string, attrs m) parse.Definition {
	return parse.Definition{Kind: "policy/" + what, Name: strings.TrimSuffix(file, ".yaml"), File: file, Attrs: attrs}
}

// naming an entry, as parse reads it from the connections.
func logsBy(d parse.Definition, entry string) parse.Definition {
	d.Logs = &parse.Recording{Policy: entry, Place: schema.Place{Line: 5, Field: "connections.$logs[0].log_policy"}}
	return d
}

func tracesBy(d parse.Definition, entry string) parse.Definition {
	d.Traces = &parse.Recording{Policy: entry, Place: schema.Place{Line: 7, Field: "connections.$traces[0].trace_policy"}}
	return d
}

func express(name string) parse.Definition {
	return parse.Definition{Kind: "stepfunction", Name: name, File: name + ".yaml", Attrs: m{"type": "express"}}
}

// What a log and its traces get, for every kind that has them, from the same order as every other setting.
func TestRecords(t *testing.T) {
	envs := []parse.Definition{env("dev", "dev"), env("prod", "prod")}
	entries := m{"brief": m{"keep_days": m{"default": 7, "prod": 90}, "lowest_level": m{"default": "debug", "prod": "warn"}}, "long": m{"keep_days": m{"default": 365}}}
	named := records("logs", "logs.yaml", m{"logs": entries})
	byDefault := records("logs", "logs.yaml", m{"logs": entries, "defaults": m{"log": m{"default": "brief"}}})
	never := records("traces", "traces.yaml", m{"traces": m{"never": m{"record": m{"default": false}}}, "defaults": m{"trace": m{"prod": "never"}}})
	api := parse.Definition{Kind: "http-api", Name: "f", File: "f.yaml", Attrs: m{}}
	f := function("f", m{})
	for name, tt := range map[string]struct {
		defs []parse.Definition
		want map[string]m // by setting and environment, for all that the definition has
	}{
		"rdk's own": {[]parse.Definition{f}, map[string]m{
			"logs.keep_days": {"dev": 30, "prod": 30}, "logs.lowest_level": {"dev": "info", "prod": "info"}, "traces.record": {"dev": true, "prod": true}}},
		"an entry that nothing names": {[]parse.Definition{f, named}, map[string]m{
			"logs.keep_days": {"dev": 30, "prod": 30}, "logs.lowest_level": {"dev": "info", "prod": "info"}, "traces.record": {"dev": true, "prod": true}}},
		"by a default": {[]parse.Definition{f, byDefault, never}, map[string]m{
			"logs.keep_days": {"dev": 7, "prod": 90}, "logs.lowest_level": {"dev": "debug", "prod": "warn"}, "traces.record": {"dev": true, "prod": false}}},
		"by its name, and rdk's own for what the entry leaves out": {[]parse.Definition{tracesBy(logsBy(f, "long"), "never"), byDefault, never}, map[string]m{
			"logs.keep_days": {"dev": 365, "prod": 365}, "logs.lowest_level": {"dev": "info", "prod": "info"}, "traces.record": {"dev": false, "prod": false}}},
		"from a shared policy": {[]parse.Definition{f, source("house-rules", "v1.2.0", byDefault, never)}, map[string]m{
			"logs.keep_days": {"dev": 7, "prod": 90}, "logs.lowest_level": {"dev": "debug", "prod": "warn"}, "traces.record": {"dev": true, "prod": false}}},
		"the repository's own default, in place of a shared one": {[]parse.Definition{f, source("house-rules", "v1.2.0", byDefault), records("logs", "own.yaml", m{"defaults": m{"log": m{"prod": "long"}}})}, map[string]m{
			"logs.keep_days": {"dev": 7, "prod": 365}, "logs.lowest_level": {"dev": "debug", "prod": "info"}, "traces.record": {"dev": true, "prod": true}}},
		"an API has no levels":     {[]parse.Definition{api, byDefault}, map[string]m{"logs.keep_days": {"dev": 7, "prod": 90}}},
		"an express step function": {[]parse.Definition{express("f"), byDefault}, map[string]m{"logs.keep_days": {"dev": 7, "prod": 90}}},
		"a standard step function": {[]parse.Definition{{Kind: "stepfunction", Name: "f", File: "f.yaml", Attrs: m{}}, byDefault}, map[string]m{}},
		"what is not of the log is apart": {[]parse.Definition{function("f", m{"memory_mb": 1024}), byDefault, never}, map[string]m{
			"logs.keep_days": {"dev": 7, "prod": 90}, "logs.lowest_level": {"dev": "debug", "prod": "warn"}, "traces.record": {"dev": true, "prod": false}}},
	} {
		t.Run(name, func(t *testing.T) {
			table, ds := Resolve(append(append([]parse.Definition{}, envs...), tt.defs...))
			if len(ds) > 0 {
				t.Fatalf("%+v", ds)
			}
			got := map[string]m{}
			for _, s := range table.All("f") {
				if !strings.HasPrefix(s.Name, "logs.") && !strings.HasPrefix(s.Name, "traces.") {
					continue
				}
				got[s.Name] = m{}
				for env, v := range s.In {
					got[s.Name][env] = v.Value
				}
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Error(diff)
			}
		})
	}
}

// rdk's own function for the numbers of a CDN has no definition, so nothing can name an entry for it: the project's
// default holds.
func TestTheLogOfRdksOwnFunction(t *testing.T) {
	cdn := parse.Definition{Kind: "cdn", Name: "site", File: "site.yaml", Attrs: m{}}
	logs := records("logs", "logs.yaml", m{"logs": m{"brief": m{"keep_days": m{"default": 7}}}, "defaults": m{"log": m{"default": "brief"}}})
	table, ds := Resolve([]parse.Definition{env("dev", "dev"), cdn, logs})
	if len(ds) > 0 {
		t.Fatalf("%+v", ds)
	}
	if got := table.Of("rdk_cdn_numbers"); len(got) != 1 || got[0].Name != "logs.keep_days" || got[0].Same != 7 {
		t.Errorf("%+v", got)
	}
	if table, _ = Resolve([]parse.Definition{env("dev", "dev"), cdn}); len(table.Of("rdk_cdn_numbers")) != 0 {
		t.Errorf("with no policy: %+v", table.Of("rdk_cdn_numbers"))
	}
	if table, _ = Resolve([]parse.Definition{env("dev", "dev"), function("f", m{}), logs}); len(table.Of("rdk_cdn_numbers")) != 0 {
		t.Errorf("with no CDN: %+v", table.Of("rdk_cdn_numbers"))
	}
}

func TestRecordsThatAreRefused(t *testing.T) {
	logs := records("logs", "logs.yaml", m{"logs": m{"brief": m{"keep_days": m{"default": 7}}}})
	standard := parse.Definition{Kind: "stepfunction", Name: "f", File: "f.yaml", Attrs: m{}}
	table := parse.Definition{Kind: "dynamodb-table", Name: "f", File: "f.yaml", Attrs: m{}}
	for name, tt := range map[string]struct {
		defs        []parse.Definition
		code, field string
		line        int
		says        []string
	}{
		"a standard step function": {[]parse.Definition{logsBy(standard, "brief"), logs}, diag.CodeBadConnections, "connections.$logs", 5,
			[]string{"AWS keeps the history of each job instead", "a stepfunction of the type express"}},
		"a table that sends nothing": {[]parse.Definition{logsBy(table, "brief"), logs}, diag.CodeBadConnections, "connections.$logs", 5,
			[]string{"sends no events"}},
		"traces of an API": {[]parse.Definition{tracesBy(parse.Definition{Kind: "http-api", Name: "f", File: "f.yaml", Attrs: m{}}, "never")}, diag.CodeBadConnections, "connections.$traces", 7,
			[]string{"AWS has no traces", "only a lambda"}},
		"traces of a step function": {[]parse.Definition{tracesBy(express("f"), "never")}, diag.CodeBadConnections, "connections.$traces", 7,
			[]string{"no traces of step functions"}},
		"an entry that no policy has": {[]parse.Definition{logsBy(function("f", m{}), "breif"), logs}, diag.CodePolicyEntryUnknown, "connections.$logs[0].log_policy", 5,
			[]string{`"breif"`, "brief"}},
		"no policy at all": {[]parse.Definition{tracesBy(function("f", m{}), "never")}, diag.CodePolicyEntryUnknown, "connections.$traces[0].trace_policy", 7,
			[]string{`"never"`, "policy/traces"}},
		"a default that no policy has": {[]parse.Definition{function("f", m{}), records("logs", "logs.yaml", m{"defaults": m{"log": m{"default": "brief"}}})}, diag.CodePolicyEntryUnknown, "defaults.log.default", 0,
			[]string{`"brief"`}},
		"a type that is not one": {[]parse.Definition{records("logs", "logs.yaml", m{"logs": m{"brief": m{"keep_days": m{"live": 7, "default": 7}}}})}, diag.CodePolicyTypeUnknown, "logs.brief.keep_days.live", 0,
			[]string{"live"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, ds := Resolve(append([]parse.Definition{env("dev", "dev")}, tt.defs...))
			if len(ds) != 1 {
				t.Fatalf("%+v", ds)
			}
			d := ds[0]
			if d.Code != tt.code || d.Field != tt.field || d.At != tt.line {
				t.Errorf("%+v", d)
			}
			for _, want := range tt.says {
				if !strings.Contains(d.Summary+d.Hint, want) {
					t.Errorf("%q / %q lacks %q", d.Summary, d.Hint, want)
				}
			}
		})
	}
}
