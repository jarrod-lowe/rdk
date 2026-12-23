package apply

import (
	"slices"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

func adapterDefs() []parse.Definition {
	return []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: map[string]any{
			"name": "demo", "repository": "Acme-Org/demo", "repository_id": "1508062318", "repository_owner_id": "41766555",
			"state": map[string]any{"prefix": "my-state"}}},
		{Kind: "environment", Name: "prod", File: "prod.yaml", Attrs: map[string]any{
			"name": "prod", "type": "production", "account": "222222222222", "region": "us-east-1", "reviewers": []string{"acme-org/platform"}}},
		{Kind: "environment", Name: "dev", File: "dev.yaml", Attrs: map[string]any{
			"name": "dev", "type": "development", "account": "111111111111", "region": "ap-southeast-2"}},
	}
}

func TestAdapterBuildsOneDeploymentFromTodaysFields(t *testing.T) {
	got := deploymentFromDefinitions(adapterDefs())
	if len(got) != 1 {
		t.Fatalf("got %d deployments", len(got))
	}
	d := got[0]
	if d.Path != (deployment.Path{Host: "github.com", Owner: "Acme-Org", Name: "demo"}) {
		t.Errorf("path = %+v", d.Path)
	}
	if d.File != "rdk/config.yaml" || d.RepositoryID != "1508062318" || d.OwnerID != "41766555" || d.StatePrefix != "my-state" || d.StateProfile != "standard" {
		t.Errorf("deployment = %+v", d)
	}
	if d.Accounts["111111111111"] != "111111111111" || d.Accounts["222222222222"] != "222222222222" || len(d.Accounts) != 2 {
		t.Errorf("accounts = %v", d.Accounts)
	}
	prod := d.Environments["prod"]
	if prod.AccountName != "222222222222" || prod.Account != "222222222222" || prod.Region != "us-east-1" || prod.File != "rdk/prod.yaml" || !slices.Equal(prod.Reviewers, []string{"acme-org/platform"}) {
		t.Errorf("prod = %+v", prod)
	}
	if dev := d.Environments["dev"]; dev.Reviewers == nil || len(dev.Reviewers) != 0 {
		t.Errorf("dev reviewers = %#v, want empty and not nil", dev.Reviewers)
	}
}

func TestAdapterGivesNoDeploymentWithoutAConfig(t *testing.T) {
	if got := deploymentFromDefinitions(adapterDefs()[1:]); len(got) != 0 {
		t.Errorf("got %+v", got)
	}
}

// Each deployment is checked on its own and the diagnostics name its own file:
// two deployments with the same long prefix and unreviewed production
// environments get two sets.
func TestDeploymentChecksRunPerDeploymentAndNameItsFile(t *testing.T) {
	mk := func(file string) deployment.Deployment {
		return deployment.Deployment{
			File: file, StatePrefix: "a-very-long-prefix-that-leaves-no-room-in-any-bucket-name",
			Accounts: map[string]string{"main": "123456789012"},
			Environments: map[string]deployment.DeployedEnvironment{
				"prod": {AccountName: "main", Account: "123456789012", Region: "ap-southeast-2", Reviewers: []string{}, File: file},
			},
		}
	}
	defs := []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: map[string]any{"name": "demo", "repository": "a/b", "repository_id": "1", "repository_owner_id": "2"}},
		{Kind: "environment", Name: "prod", File: "prod.yaml", Attrs: map[string]any{"name": "prod", "type": "production"}},
	}
	ds := checkDeployment(defs, []deployment.Deployment{mk("rdk/deployments/github.com/a/one.yaml"), mk("rdk/deployments/github.com/a/two.yaml")})
	var got []string
	for _, d := range ds {
		got = append(got, d.Code+" "+d.File)
	}
	want := []string{
		diag.CodeStatePrefixTooLong + " rdk/deployments/github.com/a/one.yaml",
		diag.CodeStatePrefixTooLong + " rdk/deployments/github.com/a/two.yaml",
		diag.CodeProductionUnreviewed + " rdk/deployments/github.com/a/one.yaml",
		diag.CodeProductionUnreviewed + " rdk/deployments/github.com/a/two.yaml",
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("diagnostics:\n%v\nwant\n%v", got, want)
	}
}
