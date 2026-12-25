package bootstrap

import (
	"slices"
	"strings"
	"testing"
)

const firstDeploy = "cloudformation deploy"

// twoRegions is the sample with stage in a second region of the same account.
func twoRegions(t *testing.T) []fakeDeployment {
	t.Helper()
	spec := sample()
	spec.Environments = slices.Clone(spec.Environments)
	for i := range spec.Environments {
		if spec.Environments[i].Name == "stage" {
			spec.Environments[i].Region = "eu-west-1"
		}
	}
	return []fakeDeployment{{"github.com/Acme-Org/acme", jsonOf(t, docFor(spec))}}
}

// The script does all of an account's environments, so a "no" or a problem at the
// last must not leave the first changed.
func TestNothingIsChangedUntilEveryStackIsChecked(t *testing.T) {
	queue, both := policyOf(t, queueGrant), policyOf(t, queueGrant, topicGrant)
	ids := strings.Join(both.IDs(), " ")
	present := []rule{{match: devStatus, out: "CREATE_COMPLETE"}, {match: devIDs, out: ids}}
	for name, c := range map[string]struct {
		o     options
		rules []rule
		says  string
	}{
		"no to the second addition":       {options{permissions: queue, answers: "yes\nno\n"}, nil, "not approved, so nothing was changed"},
		"no to the second removal":        {options{permissions: queue, answers: "yes\nno\n"}, append([]rule{{match: stagStatus, out: "CREATE_COMPLETE"}, {match: stagIDs, out: ids}}, present...), "not approved, so nothing was changed"},
		"the second cannot be updated":    {options{}, []rule{{match: stagStatus, out: "ROLLBACK_COMPLETE"}}, "acme-stage-rdk-bootstrap in ap-southeast-2 failed to create"},
		"the second is being updated":     {options{}, []rule{{match: stagStatus, out: "UPDATE_IN_PROGRESS"}}, "in the state UPDATE_IN_PROGRESS"},
		"the second is another's":         {options{}, []rule{{match: stagStatus, out: "CREATE_COMPLETE"}, {match: "acme-stage-rdk-bootstrap --query Stacks[0].Parameters", out: "999"}}, "deployed for the repository with id 999"},
		"the second region's bucket":      {options{deployments: twoRegions(t)}, []rule{{match: "--region eu-west-1 --stack-name rdk-terraform-state --query Stacks[0].StackStatus", out: "CREATE_COMPLETE"}, {match: tagCall, out: "standard@x"}}, "malformed profile tag"},
		"the second region's roles":       {options{deployments: twoRegions(t)}, []rule{{match: stageElsewhere, out: "ROLLBACK_COMPLETE"}}, "acme-stage-rdk-bootstrap in eu-west-1 failed to create"},
		"an error in the second's policy": {options{permissions: queue, args: []string{"--allow-new"}}, []rule{{match: "permissions-stage.json", out: `{"findings":[{"findingType":"ERROR","issueCode":"C","findingDetails":"d"}]}`}}, "AWS finds an error"},
	} {
		t.Run(name, func(t *testing.T) {
			r := runWith(t, c.o, c.rules...)
			out := r.stdout + r.stderr
			if r.code == 0 || !strings.Contains(out, c.says) {
				t.Errorf("exit %d, want %q in:\n%s", r.code, c.says, out)
			}
			if strings.Contains(r.calls, firstDeploy) || strings.Contains(r.calls, "termination-protection") {
				t.Errorf("something was changed:\n%s", r.calls)
			}
		})
	}
}

const stageElsewhere = "--region eu-west-1 --stack-name acme-stage-rdk-bootstrap --query Stacks[0].StackStatus"

func TestEveryQuestionComesBeforeTheFirstChange(t *testing.T) {
	r := runWith(t, options{permissions: policyOf(t, queueGrant), deployments: twoRegions(t), answers: "yes\nyes\n"})
	before, after, _ := strings.Cut(r.calls, firstDeploy)
	if r.code != 0 || strings.Count(before, "validate-policy") != 2 || strings.Contains(after, "describe-") || strings.Contains(after, "list-") || strings.Contains(after, "validate-policy") {
		t.Errorf("exit %d:\n%s\n%s", r.code, r.stdout+r.stderr, r.calls)
	}
	if n := strings.Count(r.calls, firstDeploy); n != 4 {
		t.Errorf("%d stacks deployed, want 4:\n%s", n, r.calls)
	}
	last := strings.LastIndex(r.stdout, "Type yes")
	if first := strings.Index(r.stdout, ": deploying"); first < last {
		t.Errorf("a question after a change:\n%s", r.stdout)
	}
}

// The account has one GitHub provider for all regions. Both regions are looked at before
// either is changed, so the second must know that the first will make it.
func TestOneRegionMakesTheProvider(t *testing.T) {
	r := runWith(t, options{deployments: twoRegions(t)})
	if r.code != 0 {
		t.Fatalf("exit %d:\n%s", r.code, r.stderr)
	}
	for file, want := range map[string]bool{"account-ap-southeast-2-oidc.json": true, "account-ap-southeast-2.json": false, "account-eu-west-1-oidc.json": false, "account-eu-west-1.json": true} {
		if _, ok := r.params[file]; ok != want {
			t.Errorf("%s was used: %v, want %v", file, ok, want)
		}
	}
	// A stack that says it has the provider keeps it, and the other region uses that.
	r = runWith(t, options{deployments: twoRegions(t)},
		rule{match: "--region eu-west-1 --stack-name rdk-terraform-state --query Stacks[0].StackStatus", out: "CREATE_COMPLETE"},
		rule{match: tagCall, out: "standard@1"}, rule{match: "OIDCProviderArn", out: "arn:aws:iam::111111111111:oidc-provider/token.actions.githubusercontent.com"},
		rule{match: "list-open-id-connect-providers", out: "arn:aws:iam::111111111111:oidc-provider/token.actions.githubusercontent.com"})
	_, first := r.params["account-ap-southeast-2.json"]
	_, second := r.params["account-eu-west-1-oidc.json"]
	if r.code != 0 || !first || !second {
		t.Errorf("exit %d, %v:\n%s", r.code, r.params, r.stderr)
	}
}
