package main

import (
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// sizesOverride has Terraform keep its state here. The server that it asks is terraformAt's to say.
const sizesOverride = `{
  "terraform": {"backend": {"local": {}}},
  "provider": {"aws": {"access_key": "none", "secret_key": "none", "skip_credentials_validation": true, "skip_metadata_api_check": true, "max_retries": 1}}
}`

// How a function gets its memory can change with nothing to do in AWS: from a number to
// a size, and from one value everywhere to one by type of environment. Only an
// environment whose number changes has a change, and nothing is replaced. The same holds
// for how long logs are kept, which was 30 days before there was a setting. This applies
// what rdk generates, with the variables files that it generates. A variable of the
// function's own can move to a value by type of environment in the same way.
func TestAValueThatMovesToAPolicyHasNothingToChange(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	registry := "registry.terraform.io/hashicorp/aws"
	if filepath.Base(tf) == "tofu" {
		registry = "registry.opentofu.org/hashicorp/aws"
	}
	const (
		function = "kind: lambda\nname: thumbnailer\ndescription: d\ninput: { type: In }\noutput: { type: Out }\n"
		policy   = "kind: policy/lambda\nname: sizes\ndescription: d\nsizes:\n  large: { memory_mb: %s }\n"
		house    = "kind: policy/logs\nname: house\ndescription: d\nlogs:\n  normal: { keep_days: %s }\ndefaults: { log: { default: normal } }\n"
	)
	steps := []struct {
		name, setting, size, logs string
		memory                    map[string]float64 // by environment
		// If given, the only change that the plan may have, by environment. It is not
		// applied, as there is no server for logs.
		plan map[string]string
		// The function's PAGE_SIZE, by environment, if it has one.
		pageSize map[string]string
	}{
		{"a number", "memory_mb: 384\n", "", "", map[string]float64{"dev": 384, "prod": 384}, nil, nil},
		{"a size, the same everywhere", "size_policy: large\n", "{ default: 384 }", "", map[string]float64{"dev": 384, "prod": 384}, nil, nil},
		{"a size by type", "size_policy: large\n", "{ default: 384, prod: 512 }", "", map[string]float64{"dev": 384, "prod": 512}, nil, nil},
		{"a default that is rdk's own", "size_policy: large\n", "{ default: 384, prod: 512 }", "{ default: 30 }", map[string]float64{"dev": 384, "prod": 512}, nil, nil},
		// A variable moves between main.tf.json and the variables files in the same way.
		{"a variable", "size_policy: large\nvariables: { PAGE_SIZE: 50 }\n", "{ default: 384, prod: 512 }", "", map[string]float64{"dev": 384, "prod": 512}, nil, map[string]string{"dev": "50", "prod": "50"}},
		{"a variable by type, the same everywhere", "size_policy: large\nvariables: { PAGE_SIZE: { default: 50, prod: \"50\" } }\n", "{ default: 384, prod: 512 }", "", map[string]float64{"dev": 384, "prod": 512}, nil, map[string]string{"dev": "50", "prod": "50"}},
		{"a variable by type", "size_policy: large\nvariables: { PAGE_SIZE: { default: 50, prod: 200 } }\n", "{ default: 384, prod: 512 }", "", map[string]float64{"dev": 384, "prod": 512}, nil, map[string]string{"dev": "50", "prod": "200"}},
		{"a variable that is empty in one", "size_policy: large\nvariables: { PAGE_SIZE: { default: 50, prod: \"\" } }\n", "{ default: 384, prod: 512 }", "", map[string]float64{"dev": 384, "prod": 512}, nil, map[string]string{"dev": "50", "prod": ""}},
		{"a default by type", "size_policy: large\nvariables: { PAGE_SIZE: { default: 50, prod: \"\" } }\n", "{ default: 384, prod: 512 }", "{ default: 7, prod: 365 }", nil,
			map[string]string{"dev": "retention_in_days = 30 -> 7", "prod": "retention_in_days = 30 -> 365"}, nil},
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
				"deployment.json":            `{"deployment": {"account": "123456789012", "region": "ap-southeast-2", "alarm_topic": "arn:aws:sns:ap-southeast-2:123456789012:on-call"}}`,
			})
			store, err := repofs.New(work)
			if err != nil {
				t.Fatal(err)
			}
			api := &fakeFunctions{functions: map[string]map[string]any{}}
			server := httptest.NewServer(api)
			defer server.Close()
			state := lambdaState(registry, deployedFunction{"thumbnailer", "demo-" + env + "-thumbnailer", "demo-" + env + "-thumbnailer", "/rdk/demo/" + env + "/", "demo-" + env + "-rdk-boundary",
				"/demo/" + env + "/thumbnailer", map[string]any{"rdk:project": "demo", "rdk:environment": env}})

			// What the function has: its memory and all its variables.
			type deployed struct {
				memory    any
				variables string
			}
			var before deployed
			for _, s := range steps {
				if err := os.Remove(filepath.Join(work, "rdk", "sizes.yaml")); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				writeFiles(t, work, map[string]string{"rdk/thumbnailer.yaml": function + s.setting})
				if s.size != "" {
					writeFiles(t, work, map[string]string{"rdk/sizes.yaml": strings.Replace(policy, "%s", s.size, 1)})
				}
				if s.logs != "" {
					writeFiles(t, work, map[string]string{"rdk/house.yaml": strings.Replace(house, "%s", s.logs, 1)})
				}
				if _, err := apply.Run(store, "v999.0.0"); err != nil { // writes the whole directory again
					t.Fatalf("%s: %v", s.name, err)
				}
				writeFiles(t, dir, map[string]string{"test_override.tf.json": sizesOverride})
				initTerraform(t, tf, dir)
				writeFiles(t, dir, map[string]string{"terraform.tfstate.d/" + env + "/terraform.tfstate": state}) // init would ask to move it
				runTerraform(t, tf, dir, "workspace", "select", env)

				args := []string{"-input=false", "-no-color", "-refresh=false",
					"-var-file=environments/" + env + ".tfvars.json", "-var-file=" + filepath.Join(work, "deployment.json")}
				if s.plan != nil {
					out, err := terraformAt(server.URL, tf, dir, append([]string{"plan", "-out=p.tfplan"}, args...)...)
					if err != nil {
						t.Fatalf("%s: %v\n%s", s.name, err, out)
					}
					out = strings.Join(strings.Fields(out), " ")
					if !strings.Contains(out, s.plan[env]) || !strings.Contains(out, "0 to add, 1 to change, 0 to destroy") {
						t.Errorf("%s: want only %s\n%s", s.name, s.plan[env], out)
					}
					// The pull request says so where the logs get a shorter time.
					plan, err := terraformOutput(terraformCommand(tf, dir, "show", "-json", "p.tfplan"))
					if err != nil {
						t.Fatalf("%v\n%s", err, plan)
					}
					writeFiles(t, dir, map[string]string{"plan.json": plan})
					comment, err := exec.Command("bash", filepath.Join(work, apply.ManagedDir, "pipeline", "plan-summary.sh"), env, "false", filepath.Join(dir, "plan.json")).CombinedOutput()
					if err != nil {
						t.Fatalf("%v\n%s", err, comment)
					}
					if got := strings.Contains(string(comment), "`module.thumbnailer.aws_cloudwatch_log_group.this` (from 30 days to 7 days)"); got != (env == "dev") {
						t.Errorf("the comment warns: %v\n%s", got, comment)
					}
					break // the last step
				}
				variables := map[string]any{"RDK_ENVIRONMENT": env, "RDK_ENVIRONMENT_TYPE": env, "RDK_LOWEST_LEVEL": "info", "RDK_RECORD_TRACES": "true"}
				if s.pageSize != nil {
					variables["PAGE_SIZE"] = s.pageSize[env]
				}
				want := deployed{s.memory[env], fmt.Sprint(variables)}
				if before == want { // -detailed-exitcode: any change is a failure
					if out, err := terraformAt(server.URL, tf, dir, append([]string{"plan", "-detailed-exitcode"}, args...)...); err != nil {
						t.Fatalf("%s: there is something to change: %v\n%s", s.name, err, out)
					}
				}
				out, err := terraformAt(server.URL, tf, dir, append([]string{"apply", "-auto-approve"}, args...)...)
				calls, other := api.seen()
				if err != nil || len(other) != 0 {
					t.Fatalf("%s: %v, unexpected requests %v\n%s", s.name, err, other, out)
				}
				if strings.Contains(out, "must be replaced") || before != (deployed{}) && before != want && !strings.Contains(out, "0 added, 2 changed, 0 destroyed") {
					t.Errorf("%s: it should only change the function, and move canary\n%s", s.name, out)
				}
				function := api.functions["demo-"+env+"-thumbnailer"]
				if got := (deployed{function["MemorySize"], fmt.Sprint(function["Environment"].(map[string]any)["Variables"])}); got != want {
					t.Errorf("%s: the function has %v, want %v (%v)", s.name, got, want, calls)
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
