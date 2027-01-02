package generate

import (
	"encoding/json"
	"io/fs"
	"path"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

func envDef(name, typ string) parse.Definition {
	return parse.Definition{Kind: "environment", Name: name, File: name + ".yaml", Attrs: map[string]any{
		"name": name, "description": name, "type": typ, "account": "workloads-dev"}}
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

// demoConfig is a config: the project's name and nothing else.
func demoConfig() map[string]any {
	return map[string]any{"name": "demo"}
}

// rdkNames fills the names rdk asks for itself in each environment.
func rdkNames(t *naming.Table, envs ...string) {
	for _, e := range envs {
		t.Set(e, "rdk", naming.Item{Input: "plan_role_name", Label: "plan role", Name: "demo-" + e + "-rdk-plan", Order: 0})
		t.Set(e, "rdk", naming.Item{Input: "apply_role_name", Label: "apply role", Name: "demo-" + e + "-rdk-apply", Order: 1})
		t.Set(e, "rdk", naming.Item{Input: "stack_name", Label: "bootstrap stack", Name: "demo-" + e + "-rdk-bootstrap", Order: 9})
		// Not the default policy's, so a path built anywhere else shows.
		t.Set(e, "rdk", naming.Item{Input: "role_boundary_name", Label: "permissions boundary", Name: "limits-" + e, Order: 2})
		t.Set(e, "rdk", naming.Item{Input: "read_policy_name", Label: "read policy", Name: "reads-" + e, Order: 3})
		t.Set(e, "rdk", naming.Item{Input: "deploy_policy_name", Label: "deploy policy", Name: "deploys-" + e, Order: 4})
		t.Set(e, "rdk", naming.Item{Input: "web_policy_name", Label: "web policy", Name: "sites-" + e, Order: 5})
		t.Set(e, "rdk", naming.Item{Input: "events_policy_name", Label: "events policy", Name: "events-" + e, Order: 6})
		t.Set(e, "rdk", naming.Item{Input: "settings_policy_name", Label: "settings policy", Name: "settings-" + e, Order: 7})
		t.Set(e, "rdk", naming.Item{Input: "services_policy_name", Label: "services policy", Name: "services-" + e, Order: 8})
		t.Set(e, "rdk", naming.Item{Input: "role_path", Label: "path of the roles it deploys", Name: "/teams/" + e + "/", Order: 100})
		t.Set(e, "rdk", naming.Item{Input: "parameter_path", Label: "path of its SSM parameters", Name: "/values/" + e + "/", Order: 101})
		t.Set(e, "rdk", naming.Item{Input: "published_path", Label: "path of all addresses", Name: "/shared/" + e + "/", Order: 102})
		t.Set(e, "rdk", naming.Item{Input: "project_published_path", Label: "path of its addresses", Name: "/shared/" + e + "/of-demo/", Order: 103})
	}
}

// tableFor fills the names the default policy would, by hand, so these tests
// do not depend on it (apply cannot be imported here).
func tableFor(envs ...string) naming.Table {
	var t naming.Table
	rdkNames(&t, envs...)
	for _, e := range envs {
		t.Set(e, "photos", naming.Item{Input: "name", Label: "bucket", Name: "demo-" + e + "-photos-{account}-{region}-an"})
		t.Set(e, "thumbnailer", naming.Item{Input: "name", Label: "function", Name: "demo-" + e + "-thumbnailer", Order: 0})
		t.Set(e, "thumbnailer", naming.Item{Input: "role_name", Label: "execution role", Name: "demo-" + e + "-thumbnailer", Order: 1})
		t.Set(e, "thumbnailer", naming.Item{Input: "log_group_name", Label: "log group", Name: "/demo/" + e + "/thumbnailer", Order: 2})
		t.Set(e, "thumbnailer", naming.Item{Input: "errors_alarm_name", Label: "alarm for errors", Name: "demo-" + e + "-thumbnailer-errors", Order: 3})
	}
	return t
}

func buildFiles(t *testing.T, defs []parse.Definition, table naming.Table) map[string]string {
	t.Helper()
	return buildFilesFor(t, defs, nil, table)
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
	for _, envs := range [][]parse.Definition{nil, {envDef("dev", "dev")}} {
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
		if dep["type"] != "object({account=string,region=string,alarm_topic=string})" || dep["description"] == "" {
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

// Terraform refuses an empty "module" block, so a project with no definition of a resource
// has none. The rest of the root stays: the workspace is checked all the same.
func TestRootWithoutResourcesHasNoModuleBlock(t *testing.T) {
	for _, envs := range [][]parse.Definition{nil, {envDef("dev", "dev")}} {
		table := naming.Table{}
		if len(envs) > 0 {
			table = tableFor("dev")
		}
		defs := append([]parse.Definition{{Kind: "config", Name: "demo", File: "config.yaml", Attrs: demoConfig()}}, envs...)
		root := parseJSON(t, buildFiles(t, defs, table)["rdk-managed/terraform/main.tf.json"])
		if module, ok := root["module"]; ok {
			t.Errorf("the root has a module block: %v", module)
		}
		if root["terraform"] == nil || root["resource"] == nil {
			t.Errorf("the root = %v", root)
		}
	}
}

// Every module that creates roles, of any kind, takes the path and the boundary
// that the naming policy chose for the environment; no other module does.
func TestRolesGetThePolicysPathAndBoundary(t *testing.T) {
	files := buildFiles(t, namedDefs(envDef("dev", "dev"), envDef("prod", "prod")), tableFor("dev", "prod"))
	for env, want := range map[string]map[string]any{
		"dev":  {"path": "/teams/dev/", "boundary": "limits-dev", "parameter_path": "/values/dev/"},
		"prod": {"path": "/teams/prod/", "boundary": "limits-prod", "parameter_path": "/values/prod/"},
	} {
		got := parseJSON(t, files["rdk-managed/terraform/environments/"+env+".tfvars.json"])["roles"]
		if diff := cmp.Diff(any(want), got); diff != "" {
			t.Errorf("%s roles (-want +got):\n%s", env, diff)
		}
	}
	v := parseJSON(t, files["rdk-managed/terraform/variables.tf.json"])["variable"].(map[string]any)["roles"].(map[string]any)
	if _, has := v["default"]; has || v["type"] != "object({path=string,boundary=string,parameter_path=string})" {
		t.Errorf("roles variable = %v", v)
	}
	mods := parseJSON(t, files["rdk-managed/terraform/main.tf.json"])["module"].(map[string]any)
	fn, bucket := mods["thumbnailer"].(map[string]any), mods["photos"].(map[string]any)
	if fn["role_path"] != "${var.roles.path}" || fn["role_boundary_name"] != "${var.roles.boundary}" {
		t.Errorf("thumbnailer = %v", fn)
	}
	if _, has := bucket["role_path"]; has {
		t.Errorf("photos creates no role: %v", bucket)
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
		`${can(regex("^(arn:aws[a-z-]*:sns:[a-z0-9-]+:[0-9]{12}:[A-Za-z0-9_-]+)?$", var.deployment.alarm_topic))}`,
	}
	if diff := cmp.Diff(want, conds); diff != "" {
		t.Errorf("validation conditions (-want +got):\n%s", diff)
	}
}

func TestRootConfiguresTheProviderFromTheEnvironment(t *testing.T) {
	files := buildFiles(t, namedDefs(), naming.Table{})
	for i, aws := range providersOf(t, files) {
		if aws["region"] != "${var.deployment.region}" {
			t.Errorf("provider %d: region = %v", i, aws["region"])
		}
		ids, _ := aws["allowed_account_ids"].([]any)
		if len(ids) != 1 || ids[0] != "${var.deployment.account}" {
			t.Errorf("provider %d: allowed_account_ids = %v", i, aws["allowed_account_ids"])
		}
	}
}

// providersOf is the usual provider, and then the one that puts no tags on anything.
func providersOf(t *testing.T, files map[string]string) (out []map[string]any) {
	t.Helper()
	for _, p := range parseJSON(t, files["rdk-managed/terraform/providers.tf.json"])["provider"].(map[string]any)["aws"].([]any) {
		out = append(out, p.(map[string]any))
	}
	if len(out) != 2 {
		t.Fatalf("there are %d providers, want 2", len(out))
	}
	return out
}

// Only a module that says so gets the provider without tags, and the one without tags is
// the one that has an alias, so that nothing is made with it by mistake.
func TestTheProviderWithoutTags(t *testing.T) {
	files := buildFiles(t, namedDefs(), naming.Table{})
	providers := providersOf(t, files)
	if providers[0]["alias"] != nil || providers[1]["alias"] != "untagged" || providers[1]["default_tags"] != nil {
		t.Errorf("the providers are %v", providers)
	}
	for name, m := range parseJSON(t, files["rdk-managed/terraform/main.tf.json"])["module"].(map[string]any) {
		if got := m.(map[string]any)["providers"]; got != nil {
			t.Errorf("%s gets %v", name, got)
		}
	}
	call, err := newModuleCall("./m", nil)
	call.Untagged = true
	b, _ := json.Marshal(call)
	if want := `{"providers":{"aws":"aws","aws.untagged":"aws.untagged"},"source":"./m"}`; err != nil || string(b) != want {
		t.Errorf("got %s, %v; want %s", b, err, want)
	}
}

// Every resource carries the project's and the environment's tag, which is what
// the apply role's permissions rest on (DD-21).
func TestRootTagsEverything(t *testing.T) {
	files := buildFiles(t, namedDefs(), naming.Table{})
	aws := providersOf(t, files)[0]
	want := []any{map[string]any{"tags": map[string]any{
		"rdk:project":     "demo",
		"rdk:environment": "${var.environment.name}",
	}}}
	if diff := cmp.Diff(want, aws["default_tags"]); diff != "" {
		t.Errorf("default_tags (-want +got):\n%s", diff)
	}
}

// A resource's own tags override the provider's, so a module that set one of
// rdk's would undo the tag its permissions rest on.
func TestNoModuleSetsAnRdkTag(t *testing.T) {
	checked := 0
	for _, k := range kind.All() {
		r, ok := k.(kind.Resource)
		if !ok {
			continue
		}
		err := fs.WalkDir(r.ModuleFS(), ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := fs.ReadFile(r.ModuleFS(), p)
			if err != nil {
				return err
			}
			checked++
			text := strings.ToLower(string(b))
			if k.Name() == "queue" || k.Name() == "event-bus" || k.Name() == "cdn" || k.Name() == "secret" || k.Name() == "stepfunction" || k.Name() == "encryption-key" || k.Name() == "dynamodb-table" { // a tag of its own, which the apply role deletes one by
				text = strings.ReplaceAll(text, `"rdk:deletable" = "true"`, "")
			}
			if k.Name() == "user-pool" { // whose tests may log in too, which the permissions boundary asks
				text = strings.ReplaceAll(text, `"rdk:test-logins-for" = "/${join("/", local.for_projects)}/"`, "")
			}
			text = strings.ReplaceAll(text, `{ "rdk:classification" = var.logs.classification }`, "") // of a log with its own

			if path.Base(p) == "classification.tf" { // which has no part in what the roles may do
				text = strings.ReplaceAll(text, "rdk:classification", "")
				text = strings.ReplaceAll(text, policy.Unclassified, "")
			}
			if strings.Contains(text, "rdk:") {
				t.Errorf("%s: %s names an rdk: tag; the provider's default_tags sets them", k.Name(), p)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if checked == 0 {
		t.Error("no module was checked")
	}
}

func TestModuleCallsTakeTheirNamesFromTheNamesVariable(t *testing.T) {
	mods := parseJSON(t, buildFiles(t, namedDefs(), naming.Table{})["rdk-managed/terraform/main.tf.json"])["module"].(map[string]any)
	fn := mods["thumbnailer"].(map[string]any)
	for in, want := range map[string]string{
		"name":           `${replace(replace(var.names["thumbnailer"]["name"], "{account}", var.deployment.account), "{region}", var.deployment.region)}`,
		"role_name":      `${replace(replace(var.names["thumbnailer"]["role_name"], "{account}", var.deployment.account), "{region}", var.deployment.region)}`,
		"log_group_name": `${replace(replace(var.names["thumbnailer"]["log_group_name"], "{account}", var.deployment.account), "{region}", var.deployment.region)}`,
	} {
		if fn[in] != want {
			t.Errorf("thumbnailer %s = %v, want %s", in, fn[in], want)
		}
	}
	if got := mods["photos"].(map[string]any)["name"]; got != `${replace(replace(var.names["photos"]["name"], "{account}", var.deployment.account), "{region}", var.deployment.region)}` {
		t.Errorf("photos name = %v", got)
	}
}

func TestOneVariablesFilePerEnvironment(t *testing.T) {
	// "prod" has no resource that needs a name: it still gets its file.
	defs := namedDefs(envDef("stage", "stage"), envDef("dev", "dev"))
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
	if len(env) != 2 || env["name"] != "dev" || env["type"] != "dev" {
		t.Errorf("environment = %v, want only name and type (account and region are the deployment's)", env)
	}
	names := dev["names"].(map[string]any)
	if names["photos"].(map[string]any)["name"] != "demo-dev-photos-{account}-{region}-an" ||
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
		envDef("dev", "dev"),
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
	a := buildFiles(t, namedDefs(envDef("dev", "dev"), envDef("stage", "stage")), tableFor("dev", "stage"))
	b := buildFiles(t, namedDefs(envDef("stage", "stage"), envDef("dev", "dev")), tableFor("stage", "dev"))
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
	if err != nil || got["name"] != `${replace(replace(var.names["t"]["name"], "{account}", var.deployment.account), "{region}", var.deployment.region)}` || got["memory_mb"] != 1 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func rootOf(t *testing.T) map[string]any {
	t.Helper()
	files := buildFiles(t, namedDefs(envDef("dev", "dev")), tableFor("dev"))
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
	files := buildFiles(t, namedDefs(envDef("dev", "dev"), envDef("stage", "stage")), tableFor("dev", "stage"))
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
	defs := namedDefs(envDef("dev", "dev"))
	var table naming.Table
	rdkNames(&table, "dev")
	table.Set("dev", "photos", naming.Item{Input: "name", Label: "bucket", Name: "demo-dev-photos-{account}-{region}-an"})
	table.Set("dev", "thumbnailer", naming.Item{Input: "name", Label: "function", Name: "demo-dev-thumbnailer"})
	table.Set("dev", "thumbnailer", naming.Item{Input: "errors_alarm_name", Label: "alarm for errors", Name: "demo-dev-thumbnailer-errors"})
	// role_name and log_group_name are missing; the first in input order is reported
	_, err := Build(defs, nil, resolved(t, defs), table, Context{ModulePath: "example.com/m"})
	if err == nil || !strings.Contains(err.Error(), "internal error") || !strings.Contains(err.Error(), `"log_group_name"`) ||
		!strings.Contains(err.Error(), `"thumbnailer"`) || !strings.Contains(err.Error(), `"dev"`) {
		t.Fatalf("err = %v", err)
	}
}

// rdk's roles and stack are CloudFormation's: Terraform neither needs their
// names nor should its variables file change when they do.
func TestVariablesFilesDoNotCarryRdksOwnNames(t *testing.T) {
	files := buildFiles(t, namedDefs(envDef("dev", "dev")), tableFor("dev"))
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
	files := buildFiles(t, namedDefs(envDef("dev", "dev")), tableFor("dev"))
	// Named by account name, with no parameter files: the deployment's JSON
	// holds them.
	if !has(files) || files["rdk-managed/bootstrap/workloads-dev/bootstrap.sh"] == "" {
		t.Error("no bootstrap for an environment")
	}
	for p := range files {
		if strings.Contains(p, "/parameters/") {
			t.Errorf("a parameters file, %s: the parameters are in the deployment's JSON", p)
		}
	}
}
