package generate

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// deploymentsOf is what apply's temporary adapter does, for tests here (apply
// cannot be imported): one deployment from the config's repository and each
// environment definition's account, region and reviewers, each account number
// standing as its own name. None without a config.
func deploymentsOf(defs []parse.Definition) []deployment.Deployment {
	var cfg *parse.Definition
	for i, d := range defs {
		if d.Kind == "config" {
			cfg = &defs[i]
		}
	}
	if cfg == nil {
		return nil
	}
	str := func(m map[string]any, k string) string { v, _ := m[k].(string); return v }
	owner, name, _ := strings.Cut(str(cfg.Attrs, "repository"), "/")
	dep := deployment.Deployment{
		Path:         deployment.Path{Host: "github.com", Owner: owner, Name: name},
		File:         "rdk/" + cfg.File,
		RepositoryID: str(cfg.Attrs, "repository_id"),
		OwnerID:      str(cfg.Attrs, "repository_owner_id"),
		StatePrefix:  "rdk-terraform-state",
		StateProfile: "standard",
		Accounts:     map[string]string{},
		Environments: map[string]deployment.DeployedEnvironment{},
	}
	for _, d := range defs {
		if d.Kind != "environment" {
			continue
		}
		acct := str(d.Attrs, "account")
		dep.Accounts[acct] = acct
		reviewers, _ := d.Attrs["reviewers"].([]string)
		dep.Environments[d.Name] = deployment.DeployedEnvironment{
			AccountName: acct, Account: acct, Region: str(d.Attrs, "region"),
			Reviewers: reviewers, File: "rdk/" + d.File,
		}
	}
	return []deployment.Deployment{dep}
}

// dataFreeEnv is an environment definition with nothing per-deployment in it.
func dataFreeEnv(name, typ string) parse.Definition {
	return parse.Definition{Kind: "environment", Name: name, File: name + ".yaml", Attrs: map[string]any{
		"name": name, "description": name, "type": typ}}
}

func demoDeployment(envs map[string]deployment.DeployedEnvironment) deployment.Deployment {
	return deployment.Deployment{
		Path:         deployment.Path{Host: "github.com", Owner: "Fork-Org", Name: "demo-fork"},
		File:         "rdk/deployments/github.com/Fork-Org/demo-fork.yaml",
		RepositoryID: "777",
		OwnerID:      "888",
		StatePrefix:  "fork-state",
		StateProfile: "standard",
		Accounts:     map[string]string{"main": "210987654321"},
		Environments: envs,
	}
}

// Nothing data-shaped is read from the definitions: an environment definition
// with no account, region or reviewers builds when the deployment has them, and
// every output carries the deployment's values.
func TestBuildReadsDeploymentDataNotDefinitions(t *testing.T) {
	defs := []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: map[string]any{"name": "demo"}},
		bucketDef("photos"), lambdaDef("thumbnailer", "In", "Out"),
		dataFreeEnv("dev", "development"), dataFreeEnv("prod", "production"),
	}
	dep := demoDeployment(map[string]deployment.DeployedEnvironment{
		"dev":  {AccountName: "main", Account: "210987654321", Region: "eu-west-1", Reviewers: []string{}, File: "rdk/deployments/github.com/Fork-Org/demo-fork.yaml"},
		"prod": {AccountName: "main", Account: "210987654321", Region: "us-east-1", Reviewers: []string{"fork-org/platform"}, File: "rdk/deployments/github.com/Fork-Org/demo-fork.yaml"},
	})
	files := buildFilesFor(t, defs, []deployment.Deployment{dep}, tableFor("dev", "prod"))

	// Nothing the deployment owns is in the Terraform directory: the backend
	// and guard values are read from its JSON at run time.
	for p, content := range files {
		if !strings.HasPrefix(p, "rdk-managed/terraform/") {
			continue
		}
		if strings.HasSuffix(p, ".tfvars.json") {
			// The names still hold the account number until they are data-free
			// (their own task); the environment's own fields never do.
			var doc struct {
				Environment json.RawMessage `json:"environment"`
			}
			if err := json.Unmarshal([]byte(content), &doc); err != nil {
				t.Fatal(err)
			}
			content = string(doc.Environment)
		}
		for _, not := range []string{"210987654321", "eu-west-1", "us-east-1", "fork-state"} {
			if strings.Contains(content, not) {
				t.Errorf("%s holds %s:\n%s", p, not, content)
			}
		}
	}
	if !strings.Contains(files["rdk-managed/deployments/github.com/Fork-Org/demo-fork.json"], "fork-state-210987654321-us-east-1-an") {
		t.Error("the deployment's JSON lacks the state bucket the pipeline passes to terraform")
	}
	// The pipeline's definitions hold none of the deployment's data; its JSON
	// file has all of it.
	pipe := files["rdk-managed/pipeline/environments.json"]
	for _, not := range []string{"Fork-Org", "777", "210987654321", "eu-west-1", "us-east-1", "fork-org/platform"} {
		if strings.Contains(pipe, not) {
			t.Errorf("environments.json holds %s:\n%s", not, pipe)
		}
	}
	dj := files["rdk-managed/deployments/github.com/Fork-Org/demo-fork.json"]
	for _, want := range []string{`"repository": "Fork-Org/demo-fork"`, `"repository_id": "777"`, `"account": "210987654321"`, `"region": "eu-west-1"`, `fork-org/platform`} {
		if !strings.Contains(dj, want) {
			t.Errorf("the deployment's JSON lacks %s:\n%s", want, dj)
		}
	}
	for _, p := range []string{"rdk-managed/bootstrap/main/README.md", "rdk-managed/bootstrap/github.sh"} {
		if _, ok := files[p]; !ok {
			t.Errorf("no %s in %v", p, slices.Sorted(mapKeys(files)))
		}
	}
	// github.sh reads the repository, ids and reviewers from the deployment's
	// JSON when it runs, so holds none of them.
	got := files["rdk-managed/bootstrap/github.sh"]
	for _, not := range []string{"Fork-Org", "demo-fork", "777", "fork-org/platform"} {
		if strings.Contains(got, not) {
			t.Errorf("github.sh holds %s", not)
		}
	}
}

func mapKeys(m map[string]string) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// When a definition and the deployment disagree, the deployment wins: the
// definition's own values are not read.
func TestDeploymentWinsOverDefinitionFields(t *testing.T) {
	defs := namedDefs(envDef("dev", "development")) // account 123456789012, ap-southeast-2
	dep := demoDeployment(map[string]deployment.DeployedEnvironment{
		"dev": {AccountName: "main", Account: "210987654321", Region: "eu-west-1", Reviewers: []string{}},
	})
	files := buildFilesFor(t, defs, []deployment.Deployment{dep}, tableFor("dev"))
	if strings.Contains(files["rdk-managed/terraform/environments/dev.tfvars.json"], `"account": "123456789012"`) {
		t.Errorf("tfvars read the definition's account:\n%s", files["rdk-managed/terraform/environments/dev.tfvars.json"])
	}
	if !strings.Contains(files["rdk-managed/README.md"], "`210987654321`") || strings.Contains(files["rdk-managed/README.md"], "ap-southeast-2") {
		t.Errorf("README did not take the account and region from the deployment")
	}
}

func TestBuildRefusesWhatItCannotYetServe(t *testing.T) {
	defs := []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: map[string]any{"name": "demo"}},
		dataFreeEnv("dev", "development"),
	}
	dep := demoDeployment(map[string]deployment.DeployedEnvironment{
		"dev": {AccountName: "main", Account: "210987654321", Region: "eu-west-1", Reviewers: []string{}},
	})
	other := dep
	other.Path.Name = "another"
	if _, err := Build(defs, []deployment.Deployment{dep, other}, connect.Graph{}, tableFor("dev"), Context{}); err == nil || !strings.Contains(err.Error(), "more than one deployment") {
		t.Errorf("two deployments: err = %v", err)
	}
	for name, deps := range map[string][]deployment.Deployment{
		"none":            nil,
		"no such entry":   {demoDeployment(map[string]deployment.DeployedEnvironment{})},
		"another's entry": {demoDeployment(map[string]deployment.DeployedEnvironment{"stage": {Account: "210987654321", Region: "eu-west-1"}})},
	} {
		_, err := Build(defs, deps, connect.Graph{}, tableFor("dev"), Context{})
		if err == nil || !strings.Contains(err.Error(), `"dev"`) {
			t.Errorf("%s: err = %v, want one naming environment dev", name, err)
		}
	}
}

var _ = naming.Table{}

// Each deployment gets its own JSON file under the managed directory, at its
// own path, holding its resolved data; and the data-free outputs do not.
func TestBuildWritesOneJSONFilePerDeployment(t *testing.T) {
	defs := []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: map[string]any{"name": "demo"}},
		dataFreeEnv("dev", "development"),
	}
	dep := demoDeployment(map[string]deployment.DeployedEnvironment{
		"dev": {AccountName: "main", Account: "210987654321", Region: "eu-west-1", Reviewers: []string{}, File: "rdk/deployments/github.com/Fork-Org/demo-fork.yaml"},
	})
	files := buildFilesFor(t, defs, []deployment.Deployment{dep}, tableFor("dev"))
	got, ok := files["rdk-managed/deployments/github.com/Fork-Org/demo-fork.json"]
	if !ok {
		t.Fatalf("no deployment JSON in %v", slices.Sorted(mapKeys(files)))
	}
	for _, want := range []string{`"repository": "Fork-Org/demo-fork"`, `"state_bucket": "fork-state-210987654321-eu-west-1-an"`, `"plan_role_arn": "arn:aws:iam::210987654321:role/demo-dev-rdk-plan"`} {
		if !strings.Contains(got, want) {
			t.Errorf("JSON lacks %s:\n%s", want, got)
		}
	}
}

// A deployment with no repository path (a config that has none yet) has no
// file: there is nowhere to put it.
func TestBuildWritesNoDeploymentJSONWithoutARepository(t *testing.T) {
	defs := []parse.Definition{{Kind: "config", Name: "demo", File: "config.yaml", Attrs: map[string]any{"name": "demo"}}}
	files := buildFiles(t, defs, tableFor())
	for p := range files {
		if strings.HasPrefix(p, "rdk-managed/deployments/") {
			t.Errorf("unexpected %s", p)
		}
	}
}
