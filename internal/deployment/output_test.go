package deployment

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/jarrod-lowe/rdk/internal/naming"
)

func outputNames(envs ...string) naming.Table {
	var t naming.Table
	for _, e := range envs {
		t.Set(e, "rdk", naming.Item{Input: "plan_role_name", Name: "demo-" + e + "-rdk-plan"})
		t.Set(e, "rdk", naming.Item{Input: "apply_role_name", Name: "demo-" + e + "-rdk-apply"})
		t.Set(e, "rdk", naming.Item{Input: "role_path", Name: "/rdk/demo/" + e + "/"})
		t.Set(e, "rdk", naming.Item{Input: "parameter_path", Name: "/demo/" + e + "/"})
		t.Set(e, "rdk", naming.Item{Input: "published_path", Name: "/published/" + e + "/"})
		t.Set(e, "rdk", naming.Item{Input: "project_published_path", Name: "/published/" + e + "/demo/"})
		t.Set(e, "rdk", naming.Item{Input: "role_boundary_name", Name: "demo-" + e + "-rdk-boundary"})
		t.Set(e, "rdk", naming.Item{Input: "read_policy_name", Name: "demo-" + e + "-rdk-read"})
		t.Set(e, "rdk", naming.Item{Input: "deploy_policy_name", Name: "demo-" + e + "-rdk-deploy"})
		t.Set(e, "rdk", naming.Item{Input: "web_policy_name", Name: "demo-" + e + "-rdk-web"})
		t.Set(e, "rdk", naming.Item{Input: "events_policy_name", Name: "demo-" + e + "-rdk-events"})
		t.Set(e, "rdk", naming.Item{Input: "settings_policy_name", Name: "demo-" + e + "-rdk-settings"})
		t.Set(e, "rdk", naming.Item{Input: "services_policy_name", Name: "demo-" + e + "-rdk-services"})
		t.Set(e, "rdk", naming.Item{Input: "stack_name", Name: "demo-" + e + "-rdk-bootstrap"})
	}
	return t
}

func twoAccounts() Deployment {
	return Deployment{
		Path: Path{Host: "github.com", Owner: "Acme-Org", Name: "acme"}, File: "rdk/deployments/github.com/Acme-Org/acme.yaml",
		RepositoryID: "1508062318", OwnerID: "41766555", StatePrefix: "acme-state", StateProfile: "standard",
		Accounts: map[string]string{"nonprod": "123456789012", "prod": "210987654321"},
		Environments: map[string]DeployedEnvironment{
			"dev":   {AccountName: "nonprod", Account: "123456789012", Region: "ap-southeast-2", Reviewers: nil},
			"stage": {AccountName: "nonprod", Account: "123456789012", Region: "ap-southeast-2", Reviewers: []string{}},
			"prod":  {AccountName: "prod", Account: "210987654321", Region: "us-gov-west-1", Reviewers: []string{"zed", "acme-org/platform"}, AlarmTopic: "arn:aws-us-gov:sns:us-gov-west-1:333333333333:on-call"},
		},
	}
}

func TestManagedPath(t *testing.T) {
	if got, want := twoAccounts().ManagedPath(), "deployments/github.com/Acme-Org/acme.json"; got != want {
		t.Errorf("ManagedPath = %q, want %q", got, want)
	}
}

func TestOutputContent(t *testing.T) {
	out, err := twoAccounts().Output("demo", outputNames("dev", "stage", "prod"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"repository": "Acme-Org/acme", "repository_id": "1508062318", "owner_id": "41766555",
		"state_prefix": "acme-state", "state_profile": "standard@1",
		"accounts": map[string]any{"nonprod": "123456789012", "prod": "210987654321"},
		"environments": map[string]any{
			"dev": map[string]any{
				"account_name": "nonprod", "account": "123456789012", "region": "ap-southeast-2",
				"alarm_topic":    "",
				"dns_zones":      map[string]any{},
				"plan_role_arn":  "arn:aws:iam::123456789012:role/demo-dev-rdk-plan",
				"apply_role_arn": "arn:aws:iam::123456789012:role/demo-dev-rdk-apply",
				"state_bucket":   "acme-state-123456789012-ap-southeast-2-an",
				"reviewers":      []any{},
				"stack_parameters": map[string]any{
					"ApplyRoleName": "demo-dev-rdk-apply", "Environment": "dev", "PlanRoleName": "demo-dev-rdk-plan",
					"AlarmTopic": "", "RolePath": "/rdk/demo/dev/", "BoundaryPolicyName": "demo-dev-rdk-boundary", "ReadPolicyName": "demo-dev-rdk-read", "DeployPolicyName": "demo-dev-rdk-deploy", "WebPolicyName": "demo-dev-rdk-web", "EventsPolicyName": "demo-dev-rdk-events", "SettingsPolicyName": "demo-dev-rdk-settings", "ServicesPolicyName": "demo-dev-rdk-services", "ParameterPath": "/demo/dev/",
					"PublishedPath": "/published/dev/", "ProjectPublishedPath": "/published/dev/demo/",
					"Project": "demo", "RepositoryId": "1508062318", "RepositoryName": "acme", "RepositoryOwner": "Acme-Org",
					"RepositoryOwnerId": "41766555", "StateBucket": "acme-state-123456789012-ap-southeast-2-an",
					"CertificateNames": "none.invalid", "DnsNames": "none.invalid", "DnsProofNames": "_none.none.invalid", "DnsZoneIds": "none",
					"DnsReadRoles": "arn:aws:iam::000000000000:role/none", "DnsWriteRoles": "arn:aws:iam::000000000000:role/none", "DnsZoneArns": "arn:aws:route53:::hostedzone/NONE",
				},
			},
		},
	}
	// Compare the stable parts in full, and the rest by spot checks below.
	for _, k := range []string{"repository", "repository_id", "owner_id", "state_prefix", "accounts"} {
		if diff := cmp.Diff(want[k], got[k]); diff != "" {
			t.Errorf("%s (-want +got):\n%s", k, diff)
		}
	}
	envs, _ := got["environments"].(map[string]any)
	if len(envs) != 3 {
		t.Fatalf("environments = %v", envs)
	}
	if diff := cmp.Diff(want["environments"].(map[string]any)["dev"], envs["dev"]); diff != "" {
		t.Errorf("dev (-want +got):\n%s", diff)
	}
	if got["state_profile"] == "" || !strings.HasPrefix(got["state_profile"].(string), "standard@") {
		t.Errorf("state_profile = %v", got["state_profile"])
	}
	prod := envs["prod"].(map[string]any)
	if prod["plan_role_arn"] != "arn:aws-us-gov:iam::210987654321:role/demo-prod-rdk-plan" {
		t.Errorf("prod plan_role_arn = %v (partition comes from the region)", prod["plan_role_arn"])
	}
	if prod["alarm_topic"] != "arn:aws-us-gov:sns:us-gov-west-1:333333333333:on-call" {
		t.Errorf("prod alarm_topic = %v, want the deployment's own", prod["alarm_topic"])
	}
	if got := prod["stack_parameters"].(map[string]any)["AlarmTopic"]; got != prod["alarm_topic"] {
		t.Errorf("the roles of prod may read %v, and its topic is %v", got, prod["alarm_topic"])
	}
	if diff := cmp.Diff([]any{"acme-org/platform", "zed"}, prod["reviewers"]); diff != "" {
		t.Errorf("reviewers are sorted (-want +got):\n%s", diff)
	}
	if rs, ok := envs["stage"].(map[string]any)["reviewers"].([]any); !ok || len(rs) != 0 {
		t.Errorf("stage reviewers = %#v, want an empty array, not null", envs["stage"].(map[string]any)["reviewers"])
	}

	// One entry per account and region, each with and without the provider.
	stacks, _ := got["account_stacks"].(map[string]any)
	wantStacks := map[string]any{
		"nonprod": map[string]any{"ap-southeast-2": map[string]any{
			"with_oidc_provider":    map[string]any{"CreateOIDCProvider": "true", "StatePrefix": "acme-state"},
			"without_oidc_provider": map[string]any{"CreateOIDCProvider": "false", "StatePrefix": "acme-state"},
		}},
		"prod": map[string]any{"us-gov-west-1": map[string]any{
			"with_oidc_provider":    map[string]any{"CreateOIDCProvider": "true", "StatePrefix": "acme-state"},
			"without_oidc_provider": map[string]any{"CreateOIDCProvider": "false", "StatePrefix": "acme-state"},
		}},
	}
	if diff := cmp.Diff(wantStacks, stacks); diff != "" {
		t.Errorf("account_stacks (-want +got):\n%s", diff)
	}
}

func TestOutputWithNoEnvironmentsHasEmptyMaps(t *testing.T) {
	dep := twoAccounts()
	dep.Accounts = map[string]string{}
	dep.Environments = map[string]DeployedEnvironment{}
	out, err := dep.Output("demo", naming.Table{})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	for _, want := range []string{`"accounts":{}`, `"environments":{}`, `"account_stacks":{}`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("%s lacks %s", b, want)
		}
	}
}

func TestOutputIsIndependentOfMapOrder(t *testing.T) {
	first, _ := json.Marshal(mustOutput(t, twoAccounts()))
	for range 20 {
		again, _ := json.Marshal(mustOutput(t, twoAccounts()))
		if string(first) != string(again) {
			t.Fatalf("output varies:\n%s\n%s", first, again)
		}
	}
}

func mustOutput(t *testing.T, d Deployment) Output {
	t.Helper()
	out, err := d.Output("demo", outputNames("dev", "stage", "prod"))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestOutputErrors(t *testing.T) {
	if _, err := twoAccounts().Output("demo", outputNames("dev", "stage")); err == nil || !strings.Contains(err.Error(), "prod") {
		t.Errorf("a missing role name should name the environment, got %v", err)
	}
	dep := twoAccounts()
	dep.StateProfile = "bogus"
	if _, err := dep.Output("demo", outputNames("dev", "stage", "prod")); err == nil || !strings.Contains(err.Error(), "bogus") {
		t.Errorf("an unknown state profile should be named, got %v", err)
	}
}
