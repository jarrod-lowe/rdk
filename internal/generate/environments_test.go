package generate

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

func envDef(name, typ string) parse.Definition {
	return parse.Definition{Kind: "environment", Name: name, File: name + ".yaml", Attrs: map[string]any{
		"name": name, "description": name, "type": typ, "account": "123456789012", "region": "ap-southeast-2"}}
}

func bucketDef(name string) parse.Definition {
	return parse.Definition{Kind: "s3-bucket", Name: name, File: name + ".yaml",
		Attrs: map[string]any{"name": name, "description": "d"}}
}

// namedDefs is a project with a lambda and a bucket, and the given environments.
func namedDefs(envs ...parse.Definition) []parse.Definition {
	defs := []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: demoConfig()},
		bucketDef("photos"), lambdaDef("thumbnailer", "In", "Out"),
	}
	return append(defs, envs...)
}

// demoConfig is a config with a repository, which environments require.
func demoConfig() map[string]any {
	return map[string]any{"name": "demo", "repository": "acme-org/demo", "repository_id": "1508062318", "repository_owner_id": "41766555"}
}

// rdkNames fills the names rdk asks for itself in each environment.
func rdkNames(t *naming.Table, envs ...string) {
	for _, e := range envs {
		t.Set(e, "rdk", naming.Item{Input: "plan_role_name", Label: "plan role", Name: "demo-" + e + "-rdk-plan", Order: 0})
		t.Set(e, "rdk", naming.Item{Input: "apply_role_name", Label: "apply role", Name: "demo-" + e + "-rdk-apply", Order: 1})
		t.Set(e, "rdk", naming.Item{Input: "stack_name", Label: "bootstrap stack", Name: "demo-" + e + "-rdk-bootstrap", Order: 2})
	}
}

// tableFor fills the names the default policy would, by hand, so these tests
// do not depend on it (apply cannot be imported here).
func tableFor(envs ...string) naming.Table {
	var t naming.Table
	rdkNames(&t, envs...)
	for _, e := range envs {
		t.Set(e, "photos", naming.Item{Input: "name", Label: "bucket", Name: "demo-" + e + "-photos-123456789012"})
		t.Set(e, "thumbnailer", naming.Item{Input: "name", Label: "function", Name: "demo-" + e + "-thumbnailer", Order: 0})
		t.Set(e, "thumbnailer", naming.Item{Input: "role_name", Label: "execution role", Name: "demo-" + e + "-thumbnailer", Order: 1})
		t.Set(e, "thumbnailer", naming.Item{Input: "log_group_name", Label: "log group", Name: "/demo/" + e + "/thumbnailer", Order: 2})
	}
	return t
}

func buildFiles(t *testing.T, defs []parse.Definition, table naming.Table) map[string]string {
	t.Helper()
	return buildFilesFor(t, defs, deploymentsOf(defs), table)
}

func buildFilesFor(t *testing.T, defs []parse.Definition, deps []deployment.Deployment, table naming.Table) map[string]string {
	t.Helper()
	set, err := Build(defs, deps, resolved(t, defs), table, Context{ModulePath: "example.com/m"})
	if err != nil {
		t.Fatal(err)
	}
	m := materialize(t, set)
	out := map[string]string{}
	for p, b := range m.Files() {
		out[p] = string(b)
	}
	return out
}

func parseJSON(t *testing.T, s string) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("%v in %s", err, s)
	}
	return v
}

func TestRootDeclaresEnvironmentAndNamesVariables(t *testing.T) {
	for _, envs := range [][]parse.Definition{nil, {envDef("dev", "development")}} {
		table := naming.Table{}
		if len(envs) > 0 {
			table = tableFor("dev")
		}
		files := buildFiles(t, namedDefs(envs...), table)
		vars := parseJSON(t, files["rdk-managed/terraform/variables.tf.json"])["variable"].(map[string]any)
		env := vars["environment"].(map[string]any)
		if env["type"] != "object({name=string,type=string,account=string,region=string})" || env["description"] == "" {
			t.Errorf("environment variable = %v", env)
		}
		names := vars["names"].(map[string]any)
		if names["type"] != "map(map(string))" || names["description"] == "" {
			t.Errorf("names variable = %v", names)
		}
	}
}

func TestRootConfiguresTheProviderFromTheEnvironment(t *testing.T) {
	files := buildFiles(t, namedDefs(), naming.Table{})
	aws := parseJSON(t, files["rdk-managed/terraform/providers.tf.json"])["provider"].(map[string]any)["aws"].(map[string]any)
	if aws["region"] != "${var.environment.region}" {
		t.Errorf("region = %v", aws["region"])
	}
	ids, _ := aws["allowed_account_ids"].([]any)
	if len(ids) != 1 || ids[0] != "${var.environment.account}" {
		t.Errorf("allowed_account_ids = %v", aws["allowed_account_ids"])
	}
}

func TestModuleCallsTakeTheirNamesFromTheNamesVariable(t *testing.T) {
	mods := parseJSON(t, buildFiles(t, namedDefs(), naming.Table{})["rdk-managed/terraform/main.tf.json"])["module"].(map[string]any)
	fn := mods["thumbnailer"].(map[string]any)
	for in, want := range map[string]string{
		"name":           `${var.names["thumbnailer"]["name"]}`,
		"role_name":      `${var.names["thumbnailer"]["role_name"]}`,
		"log_group_name": `${var.names["thumbnailer"]["log_group_name"]}`,
	} {
		if fn[in] != want {
			t.Errorf("thumbnailer %s = %v, want %s", in, fn[in], want)
		}
	}
	if got := mods["photos"].(map[string]any)["name"]; got != `${var.names["photos"]["name"]}` {
		t.Errorf("photos name = %v", got)
	}
}

func TestOneVariablesFilePerEnvironment(t *testing.T) {
	// "prod" has no resource that needs a name: it still gets its file.
	defs := namedDefs(envDef("stage", "stage"), envDef("dev", "development"))
	files := buildFiles(t, defs, tableFor("dev", "stage"))
	var got []string
	for p := range files {
		if strings.Contains(p, "tfvars") {
			got = append(got, p)
		}
	}
	if len(got) != 2 {
		t.Fatalf("tfvars files = %v", got)
	}
	dev := parseJSON(t, files["rdk-managed/terraform/environments/dev.tfvars.json"])
	env := dev["environment"].(map[string]any)
	if env["name"] != "dev" || env["type"] != "development" || env["account"] != "123456789012" || env["region"] != "ap-southeast-2" {
		t.Errorf("environment = %v", env)
	}
	names := dev["names"].(map[string]any)
	if names["photos"].(map[string]any)["name"] != "demo-dev-photos-123456789012" ||
		names["thumbnailer"].(map[string]any)["log_group_name"] != "/demo/dev/thumbnailer" {
		t.Errorf("names = %v", names)
	}
	if parseJSON(t, files["rdk-managed/terraform/environments/stage.tfvars.json"])["environment"].(map[string]any)["type"] != "stage" {
		t.Error("stage file has the wrong type")
	}
}

func TestAnEnvironmentWithNoNamedResourceStillGetsAFile(t *testing.T) {
	defs := []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: demoConfig()},
		envDef("dev", "development"),
	}
	var table naming.Table
	rdkNames(&table, "dev")
	files := buildFiles(t, defs, table)
	v := parseJSON(t, files["rdk-managed/terraform/environments/dev.tfvars.json"])
	if names, ok := v["names"].(map[string]any); !ok || len(names) != 0 {
		t.Errorf("names = %v, want an empty object", v["names"])
	}
}

func TestNoEnvironmentsNoVariablesFiles(t *testing.T) {
	for p := range buildFiles(t, namedDefs(), naming.Table{}) {
		if strings.Contains(p, "tfvars") {
			t.Errorf("unexpected %s", p)
		}
	}
}

func TestEnvironmentsDoNotDependOnDefinitionOrder(t *testing.T) {
	a := buildFiles(t, namedDefs(envDef("dev", "development"), envDef("stage", "stage")), tableFor("dev", "stage"))
	b := buildFiles(t, namedDefs(envDef("stage", "stage"), envDef("dev", "development")), tableFor("stage", "dev"))
	for p, content := range a {
		if b[p] != content {
			t.Errorf("%s differs with definition order", p)
		}
	}
}

func TestNameInputClashingWithAModuleInputIsInternal(t *testing.T) {
	_, err := withNameInputs("thumbnailer.yaml", "thumbnailer", map[string]any{"name": "x"}, []string{"name"})
	if err == nil || !strings.Contains(err.Error(), "internal error") || !strings.Contains(err.Error(), "name") {
		t.Fatalf("err = %v", err)
	}
	got, err := withNameInputs("t.yaml", "t", map[string]any{"memory_mb": 1}, []string{"name"})
	if err != nil || got["name"] != `${var.names["t"]["name"]}` || got["memory_mb"] != 1 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func rootOf(t *testing.T) map[string]any {
	t.Helper()
	files := buildFiles(t, namedDefs(envDef("dev", "development")), tableFor("dev"))
	return parseJSON(t, files["rdk-managed/terraform/main.tf.json"])
}

// State lives in the shared S3 bucket that bootstrap creates (DD-15). The
// root's backend block is empty on purpose: the bucket, region and key layout
// differ per environment, so they come from environments/<env>.s3.tfbackend at
// init. use_lockfile needs Terraform or OpenTofu 1.10, so required_version is
// raised to match; an older binary would ignore the setting and not lock.
func TestRootUsesAnEmptyS3Backend(t *testing.T) {
	tf := rootOf(t)["terraform"].(map[string]any)
	backend := tf["backend"].(map[string]any)
	s3, ok := backend["s3"].(map[string]any)
	if len(backend) != 1 || !ok || len(s3) != 0 {
		t.Errorf("backend = %v, want only an empty s3 block", backend)
	}
	if tf["required_version"] != ">= 1.10" { // use_lockfile
		t.Errorf("required_version = %v", tf["required_version"])
	}
}

// Each environment gets a backend file whose settings put its state at the
// object keys bootstrap's bucket policy and roles allow: <project>/<env>/
// terraform.tfstate and its .tflock.
func TestEachEnvironmentGetsABackendFile(t *testing.T) {
	files := buildFiles(t, namedDefs(envDef("dev", "development"), envDef("stage", "stage")), tableFor("dev", "stage"))
	want := `bucket               = "rdk-terraform-state-123456789012-ap-southeast-2-an"
region               = "ap-southeast-2"
key                  = "terraform.tfstate"
workspace_key_prefix = "demo"
use_lockfile         = true
encrypt              = true
`
	for _, env := range []string{"dev", "stage"} {
		if got := files["rdk-managed/terraform/environments/"+env+".s3.tfbackend"]; got != want {
			t.Errorf("%s backend file:\n got: %q\nwant: %q", env, got, want)
		}
	}
}

// A variables file for one environment applied in another's workspace would
// put its names in the wrong state, so the plan must fail, not warn.
func TestRootRefusesAWorkspaceThatIsNotTheEnvironment(t *testing.T) {
	guard := rootOf(t)["resource"].(map[string]any)["terraform_data"].(map[string]any)["workspace_guard"].(map[string]any)
	pre := guard["lifecycle"].(map[string]any)["precondition"].(map[string]any)
	if pre["condition"] != `${terraform.workspace == var.environment.name && terraform.workspace != "default"}` {
		t.Errorf("condition = %v", pre["condition"])
	}
	msg, _ := pre["error_message"].(string)
	if !strings.Contains(msg, "terraform workspace select -or-create") || !strings.Contains(msg, "-var-file") {
		t.Errorf("error_message = %q", msg)
	}
}

// A Named kind with no name for an input in an environment would deploy with
// an empty name; that is an rdk bug and generation refuses.
func TestBuildRefusesAMissingName(t *testing.T) {
	defs := namedDefs(envDef("dev", "development"))
	var table naming.Table
	rdkNames(&table, "dev")
	table.Set("dev", "photos", naming.Item{Input: "name", Label: "bucket", Name: "demo-dev-photos-123456789012"})
	table.Set("dev", "thumbnailer", naming.Item{Input: "name", Label: "function", Name: "demo-dev-thumbnailer"})
	// role_name and log_group_name are missing; the first in input order is reported
	_, err := Build(defs, deploymentsOf(defs), resolved(t, defs), table, Context{ModulePath: "example.com/m"})
	if err == nil || !strings.Contains(err.Error(), "internal error") || !strings.Contains(err.Error(), `"log_group_name"`) ||
		!strings.Contains(err.Error(), `"thumbnailer"`) || !strings.Contains(err.Error(), `"dev"`) {
		t.Fatalf("err = %v", err)
	}
}

// rdk's roles and stack are CloudFormation's: Terraform neither needs their
// names nor should its variables file change when they do.
func TestVariablesFilesDoNotCarryRdksOwnNames(t *testing.T) {
	files := buildFiles(t, namedDefs(envDef("dev", "development")), tableFor("dev"))
	v := parseJSON(t, files["rdk-managed/terraform/environments/dev.tfvars.json"])
	names := v["names"].(map[string]any)
	if _, ok := names["rdk"]; ok || len(names) != 2 {
		t.Errorf("names = %v", names)
	}
}

func TestBootstrapIsWrittenOnlyForEnvironments(t *testing.T) {
	has := func(files map[string]string) bool {
		for p := range files {
			if strings.HasPrefix(p, "rdk-managed/bootstrap/") {
				return true
			}
		}
		return false
	}
	if has(buildFiles(t, namedDefs(), naming.Table{})) {
		t.Error("bootstrap written with no environment")
	}
	files := buildFiles(t, namedDefs(envDef("dev", "development")), tableFor("dev"))
	if !has(files) || files["rdk-managed/bootstrap/123456789012/parameters/roles-dev.json"] == "" {
		t.Error("no bootstrap for an environment")
	}
}

// apply reports a missing repository as a diagnostic first; Build still must
// not write a trust policy that names nobody.
func TestBuildRefusesBootstrapWithoutARepository(t *testing.T) {
	defs := namedDefs(envDef("dev", "development"))
	defs[0].Attrs = map[string]any{"name": "demo"}
	_, err := Build(defs, deploymentsOf(defs), resolved(t, defs), tableFor("dev"), Context{ModulePath: "example.com/m"})
	if err == nil || !strings.Contains(err.Error(), "repository") {
		t.Fatalf("err = %v", err)
	}
}

// Nor one that cannot name GitHub's immutable subject.
func TestBuildRefusesBootstrapWithoutTheRepositoryIDs(t *testing.T) {
	defs := namedDefs(envDef("dev", "development"))
	defs[0].Attrs = map[string]any{"name": "demo", "repository": "acme-org/demo"}
	_, err := Build(defs, deploymentsOf(defs), resolved(t, defs), tableFor("dev"), Context{ModulePath: "example.com/m"})
	if err == nil || !strings.Contains(err.Error(), "repository id") {
		t.Fatalf("err = %v", err)
	}
}
