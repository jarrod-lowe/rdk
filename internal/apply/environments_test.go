package apply

import (
	"maps"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/generate"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

const (
	stageYAML = "kind: environment\nname: stage\ndescription: Pre-production\ntype: stage\naccount: \"123456789012\"\nregion: ap-southeast-2\n"
	devYAML   = "kind: environment\nname: dev\ndescription: Dev\ntype: development\naccount: \"123456789012\"\nregion: ap-southeast-2\n"
)

func envDef(name, account string) parse.Definition {
	return parse.Definition{Kind: "environment", Name: name, File: name + ".yaml", Attrs: map[string]any{
		"name": name, "type": "development", "account": account, "region": "ap-southeast-2", "description": "x"}}
}

func TestEnvironmentsAreSortedByNameAndSkipOtherKinds(t *testing.T) {
	defs := []parse.Definition{
		envDef("stage", "1"), {Kind: "s3-bucket", Name: "a", Attrs: map[string]any{"name": "a"}},
		envDef("dev", "2"), envDef("prod", "3"),
	}
	got := environments(defs)
	want := []naming.Environment{
		{Name: "dev", Type: "development", Account: "2", Region: "ap-southeast-2"},
		{Name: "prod", Type: "development", Account: "3", Region: "ap-southeast-2"},
		{Name: "stage", Type: "development", Account: "1", Region: "ap-southeast-2"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func noEnvWarnings(res Result) []diag.Diagnostic {
	var out []diag.Diagnostic
	for _, w := range res.Warnings {
		if w.Code == diag.CodeNoEnvironments {
			out = append(out, w)
		}
	}
	return out
}

func TestRunWarnsWhenNoEnvironmentIsDefinedAndStillGenerates(t *testing.T) {
	res, err := Run(repoOf(t, map[string]string{"rdk/photos.yaml": photosYAML}), "test")
	if err != nil {
		t.Fatal(err)
	}
	ws := noEnvWarnings(res)
	if len(ws) != 1 || ws[0].File != "rdk" || ws[0].Hint == "" {
		t.Fatalf("warnings = %+v", res.Warnings)
	}
	if res.FilesWritten == 0 {
		t.Error("nothing generated")
	}
}

func TestRunDoesNotWarnWithAnEnvironment(t *testing.T) {
	res, err := Run(repoOf(t, map[string]string{"rdk/photos.yaml": photosYAML, "rdk/stage.yaml": stageYAML}), "test")
	if err != nil {
		t.Fatal(err)
	}
	if ws := noEnvWarnings(res); len(ws) != 0 {
		t.Fatalf("warnings = %+v", ws)
	}
}

// An environment adds only its own variables file and its account's
// bootstrap: it is not a module, and resources get no other file for it.
func TestEnvironmentGeneratesOnlyItsVariablesFile(t *testing.T) {
	without := []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: map[string]any{"name": "demo", "repository": "acme-org/demo", "repository_id": "1508062318", "repository_owner_id": "41766555"}},
		{Kind: "s3-bucket", Name: "photos", File: "photos.yaml", Attrs: map[string]any{"name": "photos", "description": "p"}},
	}
	with := append([]parse.Definition{envDef("dev", "123456789012")}, without...)
	a, err := generate.Build(without, deploymentFromDefinitions(without), connect.Graph{}, naming.Table{}, generate.Context{})
	if err != nil {
		t.Fatal(err)
	}
	table, ds := NameTable(with, naming.Default{})
	if len(ds) != 0 {
		t.Fatal(ds)
	}
	b, err := generate.Build(with, deploymentFromDefinitions(with), connect.Graph{}, table, generate.Context{})
	if err != nil {
		t.Fatal(err)
	}
	files := func(set *repofs.FileSet) map[string]string {
		m := repofs.NewMem()
		set.AllowOutside(".github/workflows/rdk.yml") // the pipeline's workflow
		if err := m.Materialize(ManagedDir, set); err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for p, b := range m.Files() {
			out[p] = string(b)
		}
		return out
	}
	fa, fb := files(a), files(b)
	if _, ok := fb[ManagedDir+"/terraform/environments/dev.tfvars.json"]; !ok {
		t.Fatalf("no variables file for dev in %d files", len(fb))
	}
	delete(fb, ManagedDir+"/terraform/environments/dev.tfvars.json")
	if _, ok := fb[ManagedDir+"/terraform/environments/dev.s3.tfbackend"]; !ok {
		t.Fatalf("no backend file for dev in %d files", len(fb))
	}
	delete(fb, ManagedDir+"/terraform/environments/dev.s3.tfbackend")
	// ...and the account's bootstrap, which an environment is what asks for.
	for p := range fb {
		if strings.HasPrefix(p, ManagedDir+"/bootstrap/") {
			delete(fb, p)
		}
	}
	// ...and the pipeline: its workflow, and what the workflow runs.
	for p := range fb {
		if strings.HasPrefix(p, ManagedDir+"/pipeline/") || p == ".github/workflows/rdk.yml" {
			delete(fb, p)
		}
	}
	// ...and its seeded hooks (DD-10).
	for p := range fb {
		if strings.HasPrefix(p, "hooks/") {
			delete(fb, p)
		}
	}
	// ...and the deployment's JSON, which lists its environments (empty maps
	// without any).
	for _, m := range []map[string]string{fa, fb} {
		for p := range m {
			if strings.HasPrefix(p, ManagedDir+"/deployments/") {
				delete(m, p)
			}
		}
	}
	// The README describes environments, so it differs too.
	delete(fa, ManagedDir+"/README.md")
	delete(fb, ManagedDir+"/README.md")
	if len(fa) == 0 || !maps.Equal(fa, fb) {
		t.Fatalf("an environment changed the generated files:\nwithout %d files, with %d", len(fa), len(fb))
	}
}
