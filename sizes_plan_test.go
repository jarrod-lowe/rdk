package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// sizesOverride has Terraform keep its state here, and ask a server of the test's.
const sizesOverride = `{
  "terraform": {"backend": {"local": {}}},
  "provider": {"aws": {"access_key": "none", "secret_key": "none", "skip_credentials_validation": true, "skip_metadata_api_check": true, "max_retries": 1,
    "endpoints": {"lambda": "ENDPOINT", "sts": "ENDPOINT"}}}
}`

// How a function gets its memory can change with nothing to do in AWS: from a number to
// a size, and from one value everywhere to one by type of environment. Only an
// environment whose number changes has a change, and nothing is replaced. This applies
// what rdk generates, with the variables files that it generates.
func TestAFunctionThatMovesToASizeHasNothingToChange(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	registry := "registry.terraform.io/hashicorp/aws"
	if filepath.Base(tf) == "tofu" {
		registry = "registry.opentofu.org/hashicorp/aws"
	}
	const (
		function = "kind: lambda\nname: thumbnailer\ndescription: d\ninput: { type: In }\noutput: { type: Out }\n"
		policy   = "kind: policy\nname: sizes\ndescription: d\nsizes:\n  lambda:\n    large: { memory_mb: %s }\n"
	)
	steps := []struct {
		name, setting, size string
		memory              map[string]float64 // by environment
	}{
		{"a number", "memory_mb: 384\n", "", map[string]float64{"dev": 384, "prod": 384}},
		{"a size, the same everywhere", "size: large\n", "{ default: 384 }", map[string]float64{"dev": 384, "prod": 384}},
		{"a size by type", "size: large\n", "{ default: 384, prod: 512 }", map[string]float64{"dev": 384, "prod": 512}},
	}
	for _, env := range []string{"dev", "prod"} {
		t.Run(env, func(t *testing.T) {
			t.Parallel()
			work := t.TempDir()
			dir := filepath.Join(work, apply.ManagedDir, "terraform")
			writeFiles(t, work, map[string]string{
				"go.mod":                     "module example.com/sizes\n\ngo 1.24\n",
				"rdk/config.yaml":            "kind: config\nname: demo\n",
				"rdk/dev.yaml":               "kind: environment\nname: dev\ndescription: d\ntype: dev\naccount: a\n",
				"rdk/prod.yaml":              "kind: environment\nname: prod\ndescription: d\ntype: prod\naccount: a\n",
				".rdk/build/thumbnailer.zip": "not really a zip",
				"deployment.json":            `{"deployment": {"account": "123456789012", "region": "ap-southeast-2"}}`,
			})
			store, err := repofs.New(work)
			if err != nil {
				t.Fatal(err)
			}
			api := &fakeFunctions{functions: map[string]map[string]any{}}
			server := httptest.NewServer(api)
			defer server.Close()
			state := lambdaState(registry, deployedFunction{"thumbnailer", "demo-" + env + "-thumbnailer", "/rdk/demo/" + env + "/", "demo-" + env + "-rdk-boundary",
				"/demo/" + env + "/thumbnailer", map[string]any{"rdk:project": "demo", "rdk:environment": env}})

			before := 0.0
			for _, s := range steps {
				if err := os.Remove(filepath.Join(work, "rdk", "sizes.yaml")); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				writeFiles(t, work, map[string]string{"rdk/thumbnailer.yaml": function + s.setting})
				if s.size != "" {
					writeFiles(t, work, map[string]string{"rdk/sizes.yaml": strings.Replace(policy, "%s", s.size, 1)})
				}
				if _, err := apply.Run(store, "v999.0.0"); err != nil { // writes the whole directory again
					t.Fatalf("%s: %v", s.name, err)
				}
				writeFiles(t, dir, map[string]string{"test_override.tf.json": strings.ReplaceAll(sizesOverride, "ENDPOINT", server.URL)})
				initTerraform(t, tf, dir)
				writeFiles(t, dir, map[string]string{"terraform.tfstate.d/" + env + "/terraform.tfstate": state}) // init would ask to move it
				runTerraform(t, tf, dir, "workspace", "select", env)

				args := []string{"-input=false", "-no-color", "-refresh=false",
					"-var-file=environments/" + env + ".tfvars.json", "-var-file=" + filepath.Join(work, "deployment.json")}
				want := s.memory[env]
				if before == want { // -detailed-exitcode: any change is a failure
					runTerraform(t, tf, dir, append([]string{"plan", "-detailed-exitcode"}, args...)...)
				}
				out, err := terraformOutput(terraformCommand(tf, dir, append([]string{"apply", "-auto-approve"}, args...)...))
				calls, other := api.seen()
				if err != nil || len(other) != 0 {
					t.Fatalf("%s: %v, unexpected requests %v\n%s", s.name, err, other, out)
				}
				if strings.Contains(out, "must be replaced") || before != 0 && before != want && !strings.Contains(out, "0 added, 1 changed, 0 destroyed") {
					t.Errorf("%s: it should only change the function\n%s", s.name, out)
				}
				if got := api.functions["demo-"+env+"-thumbnailer"]["MemorySize"]; got != want {
					t.Errorf("%s: the function has %v MB, want %v (%v)", s.name, got, want, calls)
				}
				before = want
				b, err := os.ReadFile(filepath.Join(dir, "terraform.tfstate.d", env, "terraform.tfstate"))
				if err != nil {
					t.Fatal(err)
				}
				state = string(b)
				if err := os.RemoveAll(filepath.Join(dir, "terraform.tfstate.d")); err != nil { // rdk refuses to delete state
					t.Fatal(err)
				}
			}
		})
	}
}
