package generate

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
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
		t.Set(e, "photos", naming.Item{Input: "name", Label: "bucket", Name: "demo-" + e + "-photos-{account}"})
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
		if env["type"] != "object({name=string,type=string})" || env["description"] == "" {
			t.Errorf("environment variable = %v", env)
		}
		dep := vars["deployment"].(map[string]any)
		if dep["type"] != "object({account=string,region=string})" || dep["description"] == "" {
			t.Errorf("deployment variable = %v", dep)
		}
		if _, hasDefault := dep["default"]; hasDefault {
			t.Errorf("the deployment variable has a default, so a missing value would not fail: %v", dep)
		}
		names := vars["names"].(map[string]any)
		if names["type"] != "map(map(string))" || names["description"] == "" {
			t.Errorf("names variable = %v", names)
		}
	}
}

// The guard fails closed: the variable has no default, and refuses an account
// that is not twelve digits and a region that is not a region's shape, so an
// empty or missing value never becomes an allowed_account_ids that allows
// nothing, or anything, by accident.
func TestDeploymentVariableRefusesMalformedValues(t *testing.T) {
	files := buildFiles(t, namedDefs(), naming.Table{})
	dep := parseJSON(t, files["rdk-managed/terraform/variables.tf.json"])["variable"].(map[string]any)["deployment"].(map[string]any)
	val, _ := dep["validation"].([]any)
	var conds []string
	for _, v := range val {
		m := v.(map[string]any)
		if m["error_message"] == "" {
			t.Errorf("a validation has no message: %v", m)
		}
		conds = append(conds, m["condition"].(string))
	}
	want := []string{
		`${can(regex("^[0-9]{12}$", var.deployment.account))}`,
		`${can(regex("^[a-z0-9-]+$", var.deployment.region))}`,
	}
	if diff := cmp.Diff(want, conds); diff != "" {
		t.Errorf("validation conditions (-want +got):\n%s", diff)
	}
}

func TestRootConfiguresTheProviderFromTheEnvironment(t *testing.T) {
	files := buildFiles(t, namedDefs(), naming.Table{})
	aws := parseJSON(t, files["rdk-managed/terraform/providers.tf.json"])["provider"].(map[string]any)["aws"].(map[string]any)
	if aws["region"] != "${var.deployment.region}" {
		t.Errorf("region = %v", aws["region"])
	}
	ids, _ := aws["allowed_account_ids"].([]any)
	if len(ids) != 1 || ids[0] != "${var.deployment.account}" {
		t.Errorf("allowed_account_ids = %v", aws["allowed_account_ids"])
	}
}

func TestModuleCallsTakeTheirNamesFromTheNamesVariable(t *testing.T) {
	mods := parseJSON(t, buildFiles(t, namedDefs(), naming.Table{})["rdk-managed/terraform/main.tf.json"])["module"].(map[string]any)
	fn := mods["thumbnailer"].(map[string]any)
	for in, want := range map[string]string{
		"name":           `${replace(var.names["thumbnailer"]["name"], "{account}", var.deployment.account)}`,
		"role_name":      `${replace(var.names["thumbnailer"]["role_name"], "{account}", var.deployment.account)}`,
		"log_group_name": `${replace(var.names["thumbnailer"]["log_group_name"], "{account}", var.deployment.account)}`,
	} {
		if fn[in] != want {
			t.Errorf("thumbnailer %s = %v, want %s", in, fn[in], want)
		}
	}
	if got := mods["photos"].(map[string]any)["name"]; got != `${replace(var.names["photos"]["name"], "{account}", var.deployment.account)}` {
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
	if len(env) != 2 || env["name"] != "dev" || env["type"] != "development" {
		t.Errorf("environment = %v, want only name and type (account and region are the deployment's)", env)
	}
	names := dev["names"].(map[string]any)
	if names["photos"].(map[string]any)["name"] != "demo-dev-photos-{account}" ||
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
	if err != nil || got["name"] != `${replace(var.names["t"]["name"], "{account}", var.deployment.account)}` || got["memory_mb"] != 1 {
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
// differ per deployment, so they come from the deployment's JSON at init
// (-backend-config), beside the data-free backend.s3.tfbackend. use_lockfile needs Terraform or OpenTofu 1.10, so required_version is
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

// One data-free backend file serves every environment and deployment: it holds
// the settings that put state at the object keys bootstrap's bucket policy and
// roles allow (<project>/<env>/terraform.tfstate and its .tflock); the bucket
// and region arrive from the deployment at init.
func TestOneDataFreeBackendFile(t *testing.T) {
	files := buildFiles(t, namedDefs(envDef("dev", "development"), envDef("stage", "stage")), tableFor("dev", "stage"))
	want := `key                  = "terraform.tfstate"
workspace_key_prefix = "demo"
use_lockfile         = true
encrypt              = true
`
	if got := files["rdk-managed/terraform/backend.s3.tfbackend"]; got != want {
		t.Errorf("backend file:\n got: %q\nwant: %q", got, want)
	}
	for p := range files {
		if strings.HasSuffix(p, ".s3.tfbackend") && p != "rdk-managed/terraform/backend.s3.tfbackend" {
			t.Errorf("unexpected backend file %s", p)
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
	table.Set("dev", "photos", naming.Item{Input: "name", Label: "bucket", Name: "demo-dev-photos-{account}"})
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
	// Named by account name (the temporary adapter's names are the numbers),
	// with no parameter files: the deployment's JSON holds them.
	if !has(files) || files["rdk-managed/bootstrap/123456789012/bootstrap.sh"] == "" {
		t.Error("no bootstrap for an environment")
	}
	for p := range files {
		if strings.Contains(p, "/parameters/") {
			t.Errorf("a parameters file, %s: the parameters are in the deployment's JSON", p)
		}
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
