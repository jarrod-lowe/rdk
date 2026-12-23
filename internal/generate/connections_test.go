package generate

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

func connectedDefs() []parse.Definition {
	l := lambdaDef("thumbnailer", "In", "Out")
	l.Connections = []parse.Connection{
		{Target: "archive", Settings: map[string]any{}},
		{Target: "photos", Settings: map[string]any{"profile": "read-only"}},
	}
	return []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: map[string]any{"name": "demo"}},
		{Kind: "s3-bucket", Name: "archive", File: "archive.yaml", Attrs: map[string]any{"name": "archive", "description": "d"}},
		{Kind: "s3-bucket", Name: "photos", File: "photos.yaml", Attrs: map[string]any{"name": "photos", "description": "d"}},
		l,
	}
}

func resolved(t *testing.T, defs []parse.Definition) connect.Graph {
	t.Helper()
	g, ds := connect.Resolve(defs, connect.Names{})
	if err := connect.Error(ds); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	return g
}

func mainTF(t *testing.T, defs []parse.Definition) map[string]any {
	t.Helper()
	set, err := Build(defs, deploymentsOf(defs), resolved(t, defs), naming.Table{}, Context{ModulePath: "example.com/m"})
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(read(t, materialize(t, set), "rdk-managed/terraform/main.tf.json")), &doc); err != nil {
		t.Fatal(err)
	}
	return doc["module"].(map[string]any)
}

func TestBuildWiresConnectionEffectsIntoTheConsumersModuleCall(t *testing.T) {
	mods := mainTF(t, connectedDefs())
	call := mods["thumbnailer"].(map[string]any)

	vals, ok := call["connection_values"].(map[string]any)
	if !ok {
		t.Fatalf("no connection_values in %v", call)
	}
	for k, want := range map[string]string{
		"PHOTOS_BUCKET_NAME":  "${module.photos.name}",
		"PHOTOS_BUCKET_ARN":   "${module.photos.arn}",
		"ARCHIVE_BUCKET_NAME": "${module.archive.name}",
		"ARCHIVE_BUCKET_ARN":  "${module.archive.arn}",
	} {
		if vals[k] != want {
			t.Errorf("connection_values[%s] = %v, want %s", k, vals[k], want)
		}
	}
	stmts, _ := call["policy_statements"].([]any)
	if len(stmts) == 0 {
		t.Fatalf("no policy_statements in %v", call)
	}
	b, _ := json.Marshal(stmts)
	if !strings.Contains(string(b), "${module.photos.arn}/*") {
		t.Errorf("policy_statements lack the photos object ARN: %s", b)
	}
	// Buckets have no connections, so their module calls are untouched.
	if _, has := mods["photos"].(map[string]any)["policy_statements"]; has {
		t.Error("a bucket module call carries policy_statements")
	}
}

func TestBuildWithoutConnectionsAddsNoConnectionInputs(t *testing.T) {
	l := lambdaDef("thumbnailer", "In", "Out")
	call := mainTF(t, []parse.Definition{l})["thumbnailer"].(map[string]any)
	for _, k := range []string{"policy_statements", "connection_values"} {
		if _, has := call[k]; has {
			t.Errorf("%s present without connections", k)
		}
	}
}

func TestMergeInputsRefusesToOverwrite(t *testing.T) {
	base := map[string]any{"name": "x", "memory_mb": 1}
	got, err := mergeInputs("thumbnailer.yaml", "thumbnailer", base, map[string]any{"policy_statements": 1})
	if err != nil || got["policy_statements"] != 1 || got["name"] != "x" {
		t.Fatalf("merge = %v, %v", got, err)
	}
	_, err = mergeInputs("thumbnailer.yaml", "thumbnailer", base, map[string]any{"memory_mb": 2})
	if err == nil || !strings.Contains(err.Error(), "thumbnailer") || !strings.Contains(err.Error(), "memory_mb") {
		t.Fatalf("err = %v, want it to name the definition and the key", err)
	}
}

func TestBuildRefusesAConsumerWhoseConnectionsAreMissingFromTheGraph(t *testing.T) {
	// Connections declared but an empty graph: dropping them silently would
	// generate a Lambda with no IAM, so it is an internal error.
	_, err := Build(connectedDefs(), deploymentsOf(connectedDefs()), connect.Graph{}, naming.Table{}, Context{ModulePath: "example.com/m"})
	if err == nil || !strings.Contains(err.Error(), "thumbnailer") || !strings.Contains(err.Error(), "internal error") {
		t.Fatalf("err = %v, want an internal error naming the definition", err)
	}
}
