package generate

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// dataFreeEnv is an environment definition with nothing per-deployment in it:
// the name of its account, and no number, region or reviewers.
func dataFreeEnv(name, typ string) parse.Definition {
	return parse.Definition{Kind: "environment", Name: name, File: name + ".yaml", Attrs: map[string]any{
		"name": name, "description": name, "type": typ, "account": "main"}}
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
	for _, not := range []string{"Fork-Org", `"777"`, "210987654321", "eu-west-1", "us-east-1", "fork-org/platform"} {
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

// Whatever the deployments are, every generated file but their own JSON is the
// same: with none, with one, and with a second, the definitions alone decide.
func TestEveryFileButTheDeploymentJSONIsTheSameWhateverTheDeployments(t *testing.T) {
	defs := []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: map[string]any{"name": "demo"}},
		bucketDef("photos"), lambdaDef("thumbnailer", "In", "Out"),
		dataFreeEnv("dev", "development"), dataFreeEnv("prod", "production"),
	}
	own := demoDeployment(map[string]deployment.DeployedEnvironment{
		"dev":  {AccountName: "main", Account: "210987654321", Region: "eu-west-1", Reviewers: []string{}},
		"prod": {AccountName: "main", Account: "210987654321", Region: "us-east-1", Reviewers: []string{"fork-org/platform"}},
	})
	other := demoDeployment(map[string]deployment.DeployedEnvironment{
		"dev":  {AccountName: "main", Account: "123456789012", Region: "ap-southeast-2", Reviewers: []string{}},
		"prod": {AccountName: "main", Account: "123456789012", Region: "ap-northeast-1", Reviewers: []string{"elsewhere"}},
	})
	other.Path = deployment.Path{Host: "github.com", Owner: "Elsewhere", Name: "demo"}
	other.File = "rdk/deployments/github.com/Elsewhere/demo.yaml"
	other.StatePrefix, other.RepositoryID, other.OwnerID = "else-state", "123", "456"
	none := buildFilesFor(t, defs, nil, tableFor("dev", "prod"))
	one := buildFilesFor(t, defs, []deployment.Deployment{own}, tableFor("dev", "prod"))
	two := buildFilesFor(t, defs, []deployment.Deployment{other, own}, tableFor("dev", "prod"))
	isJSON := func(p string) bool { return strings.HasPrefix(p, "rdk-managed/deployments/") }
	if len(none) < 20 {
		t.Fatalf("only %d files", len(none))
	}
	for p, c := range none {
		if one[p] != c || two[p] != c {
			t.Errorf("%s depends on the deployments", p)
		}
	}
	var jsons []string
	for p := range two {
		if _, ok := none[p]; !ok {
			if !isJSON(p) {
				t.Errorf("%s appears only with deployments", p)
			}
			jsons = append(jsons, p)
		}
	}
	slices.Sort(jsons)
	if want := []string{"rdk-managed/deployments/github.com/Elsewhere/demo.json", "rdk-managed/deployments/github.com/Fork-Org/demo-fork.json"}; !slices.Equal(jsons, want) {
		t.Errorf("deployment JSON files = %v, want %v", jsons, want)
	}
	// Each file holds its own values and none of the other's.
	if !strings.Contains(two[jsons[0]], "ap-northeast-1") || strings.Contains(two[jsons[0]], "eu-west-1") {
		t.Errorf("%s:\n%s", jsons[0], two[jsons[0]])
	}
	if !strings.Contains(two[jsons[1]], "eu-west-1") || strings.Contains(two[jsons[1]], "ap-northeast-1") {
		t.Errorf("%s:\n%s", jsons[1], two[jsons[1]])
	}
	// The order the deployments are given in changes nothing.
	rev := buildFilesFor(t, defs, []deployment.Deployment{own, other}, tableFor("dev", "prod"))
	if !maps.Equal(two, rev) {
		t.Error("the output depends on the order of the deployments")
	}
}

// A deployment that lacks an environment's entry still builds: apply has
// refused that already, so what is here is only what the deployment has.
func TestBuildWithADeploymentThatLacksAnEnvironment(t *testing.T) {
	defs := []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: map[string]any{"name": "demo"}},
		dataFreeEnv("dev", "development"), dataFreeEnv("prod", "production"),
	}
	dep := demoDeployment(map[string]deployment.DeployedEnvironment{
		"dev": {AccountName: "main", Account: "210987654321", Region: "eu-west-1", Reviewers: []string{}},
	})
	files := buildFilesFor(t, defs, []deployment.Deployment{dep}, tableFor("dev", "prod"))
	if got := files["rdk-managed/deployments/github.com/Fork-Org/demo-fork.json"]; !strings.Contains(got, `"dev"`) || strings.Contains(got, `"prod"`) {
		t.Errorf("JSON:\n%s", got)
	}
}

// A deployment the roles cannot be described for (no ids) is refused rather
// than written.
func TestBuildRefusesADeploymentWithoutIDs(t *testing.T) {
	defs := []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: map[string]any{"name": "demo"}},
		dataFreeEnv("dev", "development"),
	}
	dep := demoDeployment(map[string]deployment.DeployedEnvironment{"dev": {AccountName: "main", Account: "210987654321", Region: "eu-west-1"}})
	dep.RepositoryID = ""
	if _, err := Build(defs, []deployment.Deployment{dep}, connect.Graph{}, tableFor("dev"), Context{}); err == nil || !strings.Contains(err.Error(), "repository id") {
		t.Errorf("err = %v", err)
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

// With no deployment there is no deployment JSON, and everything else is
// still generated.
func TestBuildWritesNoDeploymentJSONWithoutADeployment(t *testing.T) {
	defs := []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: map[string]any{"name": "demo"}},
		dataFreeEnv("dev", "development"),
	}
	files := buildFilesFor(t, defs, nil, tableFor("dev"))
	for p := range files {
		if strings.HasPrefix(p, "rdk-managed/deployments/") {
			t.Errorf("unexpected %s", p)
		}
	}
	if files["rdk-managed/bootstrap/main/bootstrap.sh"] == "" {
		t.Error("the bootstrap files are not written without a deployment")
	}
}

// A deployment with no ids lists nothing to deploy (apply refuses one that
// does), so it builds: its JSON holds no ids, which every consumer refuses.
func TestBuildAcceptsADeploymentWithoutIDsAndNoEnvironments(t *testing.T) {
	defs := []parse.Definition{{Kind: "config", Name: "demo", File: "config.yaml", Attrs: map[string]any{"name": "demo"}}}
	dep := demoDeployment(map[string]deployment.DeployedEnvironment{})
	dep.RepositoryID, dep.OwnerID = "", ""
	files := buildFilesFor(t, defs, []deployment.Deployment{dep}, tableFor())
	got, ok := files["rdk-managed/deployments/github.com/Fork-Org/demo-fork.json"]
	if !ok {
		t.Fatalf("no deployment JSON in %v", slices.Sorted(mapKeys(files)))
	}
	if !strings.Contains(got, `"repository_id": ""`) || !strings.Contains(got, `"owner_id": ""`) {
		t.Errorf("JSON:\n%s", got)
	}
}
