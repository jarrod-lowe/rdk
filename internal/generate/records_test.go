package generate

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// What is said of a log and of traces (DD-90) goes to the module, to the annotation of the traces and to the README.
func TestLogsAndTraces(t *testing.T) {
	logs := parse.Definition{Kind: "policy/logs", Name: "logs", File: "logs.yaml", Attrs: map[string]any{"name": "logs",
		"logs":     map[string]any{"normal": map[string]any{"keep_days": map[string]any{"default": 7, "prod": 90}}, "brief": map[string]any{"keep_days": map[string]any{"default": 3}, "lowest_level": map[string]any{"default": "warn"}}},
		"defaults": map[string]any{"log": map[string]any{"default": "normal"}}}}
	traces := parse.Definition{Kind: "policy/traces", Name: "traces", File: "traces.yaml", Attrs: map[string]any{"name": "traces",
		"traces": map[string]any{"never": map[string]any{"record": map[string]any{"default": false}}}}}
	ours := policyDef("our-data", map[string]any{"classifications": map[string]any{
		"internal":  map[string]any{"description": "Counts", "regions": "anywhere"},
		"protected": map[string]any{"description": "Mail", "regions": "anywhere", "maximum_trace_retention_days": 7}}})
	say := func(policy string) *parse.Recording {
		return &parse.Recording{Policy: policy, Stated: &schema.DataStatement{Class: "internal", LoweredFrom: []string{"protected"}, Reason: "Only sizes"}}
	}
	api, other, site := classified(lambdaDef("api", "In", "Out"), "protected"), classified(lambdaDef("other", "In", "Out"), "internal"),
		parse.Definition{Kind: "cdn", Name: "site", File: "site.yaml", Attrs: map[string]any{"name": "site", "description": "d"}}
	api.Logs, api.Traces = say("brief"), say("never")
	api.Logs.Key, other.Logs = "notes-key", &parse.Recording{Key: "notes-key"}
	key := parse.Definition{Kind: "encryption-key", Name: "notes-key", File: "notes-key.yaml", Attrs: map[string]any{"name": "notes-key", "description": "d"}}
	defs := []parse.Definition{envDef("dev", "dev"), envDef("prod", "prod"), ours, logs, traces, api, other, site, key,
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: map[string]any{"name": "demo"}}}
	given, ds := settings.Resolve(defs)
	if len(ds) > 0 {
		t.Fatalf("%+v", ds)
	}
	graph, _ := connect.Resolve(defs, connect.Names{})
	classes := classesFor(t, defs...)
	doc, err := tfDoc(defs, graph, given, classes)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]map[string]any{
		"api": {"logs": map[string]any{"keep_days": 3, "lowest_level": "warn", "classification": "internal", "encryption_key_arn": "${module.notes-key.arn_with_policy}"}, "traces": map[string]any{"record": false}, "classification": "protected"},
		// rdk's own values are in the module, and only what a policy gives is here.
		"other":           {"logs": map[string]any{"keep_days": `${var.settings["other"]["logs.keep_days"]}`, "encryption_key_arn": "${module.notes-key.arn_with_policy}"}, "classification": "internal"},
		"rdk_cdn_numbers": {"logs": map[string]any{"keep_days": `${var.settings["rdk_cdn_numbers"]["logs.keep_days"]}`}, "classification": "rdk:none"},
	} {
		got := map[string]any{}
		for _, input := range []string{"logs", "traces", "classification"} {
			if v, has := doc.Module[name].Inputs[input]; has {
				got[input] = v
			}
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("%s:\n%s", name, diff)
		}
	}
	// Every key lets CloudWatch Logs in for all the project's logs, whichever key they have.
	if got := doc.Module["notes-key"].Inputs["log_groups"]; got != "/demo/${var.environment.name}/*" {
		t.Errorf("the key is for the logs %v", got)
	}
	if got := given.Varying("prod")["rdk_cdn_numbers"]["logs.keep_days"]; got != 90 {
		t.Errorf("%v", got)
	}

	envs := []naming.Environment{{Name: "dev", Type: "dev"}, {Name: "prod", Type: "prod"}}
	text := connectionsSection(graph) + settingsSection(defs, envs, given) + classificationSection(classes, defs)
	for _, want := range []string{
		"### api (lambda)\n\nConnects to:\n\n- `$logs`: the policy `brief`\n  - Encrypted with: `notes-key`\n  - Data: `internal`\n- `$traces`: the policy `never`\n  - Data: `internal`\n",
		"### other (lambda)\n\nConnects to:\n\n- `$logs`: the default policy\n  - Encrypted with: `notes-key`\n- `$traces`: the default policy\n",
		"- `other`: `$logs.keep_days` is 7 in `dev`, 90 in `prod` (log `normal`, from `rdk/logs.yaml`, by a default)\n",
		"- `rdk_cdn_numbers`: `$logs.keep_days` is 7 in `dev`, 90 in `prod`",
		"- `protected`: Mail (anywhere; traces for 7 days at most, so none)\n",
		"- What `api` logs: `internal`, lowered from `protected`. Reason: Only sizes\n- The traces of `api`: `internal`, lowered from `protected`. Reason: Only sizes\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the README has no %q:\n%s", want, text)
		}
	}
	if classes.TracesOf("api") != "internal" || classes.LogsOf("other") != "internal" {
		t.Error("the classification of the traces")
	}
}
