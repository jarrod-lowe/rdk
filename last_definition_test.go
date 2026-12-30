package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
)

// A project whose last definition is removed calls no module. Terraform still has to read
// it, and to delete what the definition made. Its state here has a user pool, whose addresses are
// published: a protected one is stopped by the pipeline's check, and the other goes.
func TestTheLastDefinitionCanBeRemoved(t *testing.T) {
	t.Parallel()
	fake := newFakePools()
	parameters := &fakeParameters{parameters: map[string]jsonMap{}}
	server := parameters.serve(fake)
	defer server.Close()
	tf, work := terraformBinary(t), goldenProject(t, "user-pool")
	managedDir := filepath.Join(work, apply.ManagedDir)
	dir, plan := filepath.Join(managedDir, "terraform"), filepath.Join(t.TempDir(), "plan")
	run := func(args ...string) string {
		t.Helper()
		cmd := terraformCommand(tf, dir, args...)
		cmd.Env = append(cmd.Env, "AWS_ENDPOINT_URL="+server.URL, "AWS_ACCESS_KEY_ID=none", "AWS_SECRET_ACCESS_KEY=none")
		out, err := terraformOutput(cmd)
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return out
	}
	script := func(name string, args ...string) (string, error) {
		out, err := exec.Command("bash", append([]string{filepath.Join(managedDir, "pipeline", name)}, args...)...).CombinedOutput()
		return string(out), err
	}
	// generate is rdk apply and init. An apply replaces the directory, so the state is outside it.
	states := t.TempDir()
	generate := func() {
		t.Helper()
		applyNew(t, work)
		writeFiles(t, dir, map[string]string{
			"backend_override.tf.json": `{"terraform": {"backend": {"local": {"workspace_dir": "` + states + `"}}}}`,
			"deployment.tfvars.json":   `{"deployment": {"account": "123456789012", "region": "ap-southeast-2", "alarm_topic": "arn:aws:sns:ap-southeast-2:123456789012:rdk-alarms"}}`,
		})
		initTerraform(t, tf, dir)
		run("validate", "-no-color")
	}
	makePlan := func(env string) {
		t.Helper()
		run("workspace", "select", "-or-create", env)
		run("plan", "-input=false", "-no-color", "-var-file=environments/"+env+".tfvars.json", "-var-file=deployment.tfvars.json", "-out="+plan)
	}

	generate()
	for _, env := range []string{"dev", "prod"} { // only prod's pool is protected
		makePlan(env)
		run("apply", "-input=false", "-no-color", plan)
	}
	published := len(parameters.parameters)
	if len(fake.pools) != 2 || len(fake.domains) != 2 || published == 0 {
		t.Fatalf("%v, %v, %d published", fake.pools, fake.domains, published)
	}

	for _, file := range []string{"people.yaml", "entry-points.yaml"} {
		if err := os.Remove(filepath.Join(work, "rdk", file)); err != nil {
			t.Fatal(err)
		}
	}
	generate()
	for env, stopped := range map[string]bool{"dev": false, "prod": true} {
		makePlan(env)
		file := filepath.Join(t.TempDir(), "plan.json")
		if err := os.WriteFile(file, []byte(run("show", "-json", plan)), 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := script("plan-summary.sh", env, "false", file); err != nil || !strings.Contains(out, "deletes or replaces a user pool") {
			t.Errorf("%s: the summary: %v\n%s", env, err, out)
		}
		if out, err := script("check-deletions.sh", env, file); (err != nil) != stopped || strings.Contains(out, "a Cognito user pool that has deletion protection") != stopped {
			t.Errorf("%s: the check: %v\n%s", env, err, out)
		}
		if !stopped {
			run("apply", "-input=false", "-no-color", plan)
		}
	}
	for name := range parameters.parameters {
		if !strings.HasPrefix(name, "/published/prod/") {
			t.Errorf("%s is left", name)
		}
	}
	if len(parameters.parameters) != published/2 {
		t.Errorf("%d addresses are left of %d, and half are prod's", len(parameters.parameters), published)
	}
	if len(fake.pools) != 1 || fake.domains["demo-prod-people"] == nil || len(fake.domains) != 1 {
		t.Errorf("only prod's pool should be left: %v, %v", fake.pools, fake.domains)
	}
}
