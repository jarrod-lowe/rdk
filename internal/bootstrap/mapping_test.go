package bootstrap

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/perm"
)

const (
	mappingGrant = "  - Effect: Allow\n    Action: [\"lambda:*EventSourceMapping\", \"lambda:TagResource\", \"lambda:UntagResource\"]\n    Resource: \"*\"\n"
	lambdaGrant  = "  - Effect: Allow\n    Action: \"lambda:*\"\n    Resource: \"*\"\n"
)

// added is a policy's statements in the environment that the model of IAM uses.
func added(t *testing.T, out []perm.Out) []map[string]any {
	t.Helper()
	b, err := perm.Document(out, inDev.Fill)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct{ Statement []map[string]any }
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Statement
}

func merge(ks ...keys) keys {
	out := keys{}
	for _, k := range ks {
		maps.Copy(out, k)
	}
	return out
}

func tags(kind, project, env string) keys {
	return keys{"aws:" + kind + "/rdk:project": {project}, "aws:" + kind + "/rdk:environment": {env}}
}

func to(function string) keys { return keys{"lambda:FunctionArn": {function}} }

// The deploy role with a module's lambda statements, by the model of IAM. AWS was
// seen to do the same, by hand (measurement 4). An update has two functions there, the old
// and the new, and each must fit: the model has one, the one that does not.
func TestWhatADeploymentMayDoToMappings(t *testing.T) {
	t.Parallel()
	const esm = "arn:aws:lambda:us-east-1:111111111111:event-source-mapping:x"
	own, other, send := tags("ResourceTag", "acme", "dev"), tags("ResourceTag", "other", "dev"), tags("RequestTag", "acme", "dev")
	made := merge(own, send) // a new thing: its tags count as its own
	ours, theirs := fnARN+"acme-dev-worker", fnARN+"other-dev-worker"
	for name, grant := range map[string]string{"mappings": mappingGrant, "all of lambda": lambdaGrant} {
		statements := append(applyStatements(t, byDefault(t, "acme", "dev")), added(t, policyOf(t, grant).Statements())...)
		for _, c := range []policyCase{
			{"feed our function", true, "lambda:CreateEventSourceMapping", esm, merge(made, to(ours))},
			{"feed a version of it", true, "lambda:CreateEventSourceMapping", esm, merge(made, to(ours+":live"))},
			{"feed another project's", false, "lambda:CreateEventSourceMapping", esm, merge(made, to(theirs))},
			{"feed another environment's", false, "lambda:CreateEventSourceMapping", esm, merge(made, to(fnARN+"acme-prod-worker"))},
			{"feed one in another account", false, "lambda:CreateEventSourceMapping", esm, merge(made, to(strings.Replace(ours, "111111111111", "222222222222", 1)))},
			{"without saying which", false, "lambda:CreateEventSourceMapping", esm, made},
			{"without tags", false, "lambda:CreateEventSourceMapping", esm, to(ours)},
			{"change one of ours", true, "lambda:UpdateEventSourceMapping", esm, merge(own, to(ours))},
			{"move one of ours", false, "lambda:UpdateEventSourceMapping", esm, merge(own, to(theirs))},
			{"change another project's", false, "lambda:UpdateEventSourceMapping", esm, merge(other, to(ours))},
			{"change an untagged one", false, "lambda:UpdateEventSourceMapping", esm, to(ours)},
			{"delete one of ours that calls another project's", true, "lambda:DeleteEventSourceMapping", esm, merge(own, to(theirs))},
			{"tag and delete one of ours", true, "lambda:TagResource lambda:DeleteEventSourceMapping", esm, merge(own, to(ours))},
			{"tag and delete another project's", false, "lambda:TagResource lambda:DeleteEventSourceMapping", esm, merge(other, to(theirs))},
			{"take an untagged one", false, "lambda:TagResource", esm, send},
			{"change another project's function", false, "lambda:UpdateFunctionCode lambda:InvokeFunction", theirs, other},
			{"change our own function still", true, "lambda:UpdateFunctionCode", ours, own},
			{"call our own function", false, "lambda:InvokeFunction", ours, own}, // its answer is data (DD-34)
		} {
			for _, r := range c.requests() {
				if allow, deny := verdict(t, statements, r); (allow && !deny) != c.allowed {
					t.Errorf("%s: %s: %s is allowed %v, denied %v", name, c.name, r.action, allow, deny)
				}
			}
		}
	}
}

// A function that makes mappings when it runs is held to the same.
func TestTheBoundaryHoldsMappingsToo(t *testing.T) {
	t.Parallel()
	policy := withAccess(t, perm.Policy{}, "  - Effect: Allow\n    Action: \"lambda:*EventSourceMapping\"\n    Resource: \"*\"\n")
	statements := append(boundaryStatements(t, byDefault(t, "acme", "dev")), added(t, policy.Access.Statements())...)
	own := tags("ResourceTag", "acme", "dev")
	for function, want := range map[string]bool{fnARN + "acme-dev-worker": true, fnARN + "other-dev-worker": false} {
		for _, action := range []string{"lambda:CreateEventSourceMapping", "lambda:UpdateEventSourceMapping"} {
			allow, deny := verdict(t, statements, request{action, "*", merge(own, to(function))})
			if (allow && !deny) != want {
				t.Errorf("%s to %s is allowed %v, denied %v", action, function, allow, deny)
			}
		}
	}
	text, err := RolesTemplate(policy)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(text), "OwnFunctionsOnly"); n != 1 {
		t.Errorf("the template has the denial %d times", n)
	}
	if !strings.Contains(string(text), `"arn:${AWS::Partition}:lambda:${AWS::Region}:${AWS::AccountId}:function:${Project}-${Environment}-*"`) {
		t.Errorf("the denial's function is not the environment's:\n%s", text)
	}
}

// The approver sees what rdk adds, wherever it goes.
func TestTheApproverSeesTheDenials(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		policy perm.Policy
		want   int
		start  string
	}{
		"permissions": {policyOf(t, mappingGrant), 1, "OwnFunctionsOnly: "},
		"access":      {withAccess(t, perm.Policy{}, "  - Effect: Allow\n    Action: \"lambda:*\"\n    Resource: \"*\"\n"), 1, "In the boundary, OwnFunctionsOnly: "},
		"both":        {withAccess(t, policyOf(t, mappingGrant), "  - Effect: Allow\n    Action: \"lambda:*\"\n    Resource: \"*\"\n"), 2, "In the boundary, OwnFunctionsOnly: "},
	} {
		doc, err := permissionsJSON(c.policy)
		if err != nil {
			t.Fatal(err)
		}
		all := strings.Join(doc.Added, "\n")
		if strings.Count(all, "OwnFunctionsOnly: ") != c.want || !strings.Contains("\n"+all, "\n"+c.start) {
			t.Errorf("%s: %s", name, all)
		}
	}
}
