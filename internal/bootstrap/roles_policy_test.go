package bootstrap

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/naming"
)

// These tests hold the apply role's policies (DD-21) to what they are for, by
// evaluating them as IAM documents say it does: the caller may do what some
// statement allows and none denies. The evaluator knows only the operators the
// template uses and fails on any other, and it is a model: the live test in
// Sandbox is what shows that AWS agrees.

// request is one call: the action, the resource's ARN, and the condition keys
// it has. A key that is not there is missing, as in IAM.
type request struct {
	action, resource string
	keys             map[string][]string
}

// glob matches IAM's wildcards; path.Match will not do, as its * stops at "/".
func glob(pattern, s string) bool {
	re, ok := globs[pattern]
	if !ok {
		re = regexp.MustCompile("^" + strings.ReplaceAll(strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*"), `\?`, ".") + "$")
		globs[pattern] = re
	}
	return re.MatchString(s)
}

// globs holds the compiled patterns; these tests do not run in parallel.
var globs = map[string]*regexp.Regexp{}

func list(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case []any:
		var out []string
		for _, e := range x {
			out = append(out, e.(string))
		}
		return out
	}
	return nil
}

// conditions says whether every condition of a statement holds.
func conditions(t *testing.T, s map[string]any, r request) bool {
	t.Helper()
	conds, _ := s["Condition"].(map[string]any)
	for op, block := range conds {
		for key, v := range block.(map[string]any) {
			want, have := list(v), r.keys[key]
			present := len(have) > 0
			ok := false
			switch op {
			case "StringEquals":
				ok = present && slices.Contains(want, have[0])
			case "StringEqualsIfExists":
				ok = !present || slices.Contains(want, have[0])
			case "StringNotEquals": // true when the key is missing
				ok = !present || !slices.Contains(want, have[0])
			case "Null":
				ok = want[0] == map[bool]string{true: "false", false: "true"}[present]
			case "ForAnyValue:StringEqualsIgnoreCase":
				ok = slices.ContainsFunc(have, func(h string) bool {
					return slices.ContainsFunc(want, func(w string) bool { return strings.EqualFold(h, w) })
				})
			default:
				t.Fatalf("the test's evaluator does not know the condition operator %s", op)
			}
			if !ok {
				return false
			}
		}
	}
	return true
}

func applies(t *testing.T, s map[string]any, r request) bool {
	t.Helper()
	act := func(a string) bool { return glob(strings.ToLower(a), strings.ToLower(r.action)) }
	if s["NotAction"] != nil {
		if slices.ContainsFunc(list(s["NotAction"]), act) {
			return false
		}
	} else if !slices.ContainsFunc(actions(s), act) {
		return false
	}
	if s["Resource"] == nil {
		t.Fatalf("a statement without Resource: %v", s)
	}
	return slices.ContainsFunc(list(s["Resource"]), func(p string) bool { return glob(p, r.resource) }) && conditions(t, s, r)
}

// applyStatements is every statement of the apply role's inline policies with
// the parameters filled in, for project acme and environment dev.
func applyStatements(t *testing.T, project, env string) []map[string]any {
	t.Helper()
	doc := rolesDoc(t)
	b, err := json.Marshal(at(t, doc, "Resources.ApplyRole.Properties.Policies"))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.NewReplacer(
		"${Project}", project, "${Environment}", env,
		"${AWS::Partition}", "aws", "${AWS::Region}", "us-east-1", "${AWS::AccountId}", "111111111111",
		"${StateBucket}", "state-111111111111-us-east-1-an",
		"${PlanRoleName}", project+"-"+env+"-rdk-plan", "${ApplyRoleName}", project+"-"+env+"-rdk-apply",
	).Replace(string(b))
	if i := strings.Index(text, "${"); i >= 0 {
		t.Fatalf("an unknown substitution: %.60s", text[i:])
	}
	var policies []struct {
		PolicyDocument struct{ Statement []map[string]any }
	}
	if err := json.Unmarshal([]byte(text), &policies); err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, p := range policies {
		out = append(out, p.PolicyDocument.Statement...)
	}
	return out
}

const (
	fnARN     = "arn:aws:lambda:us-east-1:111111111111:function:"
	logARN    = "arn:aws:logs:us-east-1:111111111111:log-group:"
	roleARN   = "arn:aws:iam::111111111111:role/"
	stateARN  = "arn:aws:s3:::state-111111111111-us-east-1-an"
	stackARN  = "arn:aws:cloudformation:us-east-1:111111111111:stack/"
	oidcARN   = "arn:aws:iam::111111111111:oidc-provider/token.actions.githubusercontent.com"
	bucketARN = "arn:aws:s3:::"
)

type keys = map[string][]string

// policyCase is some actions on one resource, and whether they are allowed.
type policyCase struct {
	name    string
	allowed bool
	actions string
	on      string
	keys    keys
}

// requests is the case's calls. "*" stands for a resource of the action's own
// service, in own names.
func (c policyCase) requests() []request {
	resourceFor := map[string]string{"lambda": fnARN + "acme-dev-api", "logs": logARN + "/acme/dev/api", "s3": bucketARN + "acme-dev-photos", "iam": roleARN + "acme-dev-api"}
	var out []request
	for _, a := range strings.Fields(c.actions) {
		r := request{action: a, resource: c.on, keys: c.keys}
		if c.on == "*" {
			service, _, _ := strings.Cut(a, ":")
			if r.resource = resourceFor[service]; r.resource == "" {
				r.resource = "arn:aws:" + service + ":us-east-1:111111111111:thing/acme-dev-x"
			}
		}
		out = append(out, r)
	}
	return out
}

// verdict is whether some statement allows the request, and whether one denies it.
func verdict(t *testing.T, statements []map[string]any, r request) (allow, deny bool) {
	t.Helper()
	for _, s := range statements {
		if applies(t, s, r) {
			allow = allow || s["Effect"] == "Allow"
			deny = deny || s["Effect"] == "Deny"
		}
	}
	return allow, deny
}

// applyCases is what the apply role's inline policies must allow and refuse, and
// guardCases what a Deny must refuse, or (allowed) must not: rdk's own things are
// not refused only for want of an Allow, which another policy could give.
func applyCases() (applyCases, guardCases []policyCase) {
	merge := func(ks ...keys) keys {
		out := keys{}
		for _, k := range ks {
			maps.Copy(out, k)
		}
		return out
	}
	tags := func(kind, project, env string) keys {
		k := keys{"aws:" + kind + "/rdk:project": {project}, "aws:" + kind + "/rdk:environment": {env}}
		if kind == "RequestTag" {
			k["aws:TagKeys"] = []string{"rdk:project", "rdk:environment"}
		}
		return k
	}
	send, own := tags("RequestTag", "acme", "dev"), tags("ResourceTag", "acme", "dev")
	other := tags("ResourceTag", "acme-dev", "x") // whose names begin acme-dev- too
	sibling := tags("ResourceTag", "acme", "prod")
	toLambda := keys{"iam:PassedToService": {"lambda.amazonaws.com"}}
	purpose := keys{"aws:RequestTag/Purpose": {"p"}, "aws:TagKeys": {"Purpose"}}
	none := keys{}

	applyCases = []policyCase{
		// What the generated Terraform does.
		{"create a function", true, "lambda:CreateFunction lambda:TagResource", fnARN + "acme-dev-api", send},
		{"change a function", true, "lambda:UpdateFunctionCode lambda:UpdateFunctionConfiguration lambda:DeleteFunction", fnARN + "acme-dev-api", own},
		{"add another tag to a function", true, "lambda:TagResource", fnARN + "acme-dev-api", merge(own, purpose)},
		{"create a log group", true, "logs:CreateLogGroup logs:TagResource", logARN + "/acme/dev/api", send},
		{"change a log group", true, "logs:PutRetentionPolicy logs:DeleteLogGroup", logARN + "/acme/dev/api:*", own},
		{"create a bucket", true, "s3:CreateBucket s3:TagResource", bucketARN + "acme-dev-photos-111111111111-us-east-1-an", send},
		{"set up a bucket whose tags do not count yet", true, "s3:PutBucketAbac s3:PutBucketPublicAccessBlock s3:DeleteBucket", bucketARN + "acme-dev-photos", none},
		{"the same once they do", true, "s3:PutBucketAbac s3:PutBucketPublicAccessBlock s3:DeleteBucket s3:PutBucketVersioning", bucketARN + "acme-dev-photos", own},
		{"create a role", true, "iam:CreateRole iam:TagRole", roleARN + "acme-dev-api", send},
		{"change a role", true, "iam:PutRolePolicy iam:AttachRolePolicy iam:UpdateAssumeRolePolicy iam:DetachRolePolicy iam:DeleteRolePolicy iam:UpdateRole iam:UpdateRoleDescription iam:DeleteRole", roleARN + "acme-dev-api", own},
		{"change a role's description tag", true, "iam:TagRole", roleARN + "acme-dev-api", merge(own, purpose)},
		{"give a role to a function", true, "iam:PassRole", roleARN + "acme-dev-api", toLambda},
		{"read and write its state, and lock it", true, "s3:GetObject s3:PutObject", stateARN + "/acme/dev/terraform.tfstate", none},
		{"lock and unlock its state", true, "s3:GetObject s3:PutObject s3:DeleteObject", stateARN + "/acme/dev/terraform.tfstate.tflock", none},
		// Its tags do not count, and only the description changed: the provider
		// sends that tag alone, and before it turns the bucket's ABAC on again.
		{"change the description of a bucket whose tags do not count", true, "s3:TagResource", bucketARN + "acme-dev-photos", purpose},
		{"adopt what has its name and no tags (a stated limit)", true, "lambda:TagResource logs:TagResource iam:TagRole s3:TagResource", "*", send},
		{"adopt another project's bucket whose tags do not count (a stated limit)", true, "s3:TagResource s3:PutBucketAbac", bucketARN + "acme-dev-x-photos", send},
		{"and then change it", true, "s3:PutBucketPolicy", bucketARN + "acme-dev-x-photos", own},
		{"and delete its objects", true, "s3:DeleteObject", bucketARN + "acme-dev-x-photos/a/b", own},

		// Creating without both tags, or with a wrong one, or elsewhere.
		{"create untagged", false, "lambda:CreateFunction", fnARN + "acme-dev-api", none},
		{"create a bucket untagged, as the provider retries", false, "s3:CreateBucket", bucketARN + "acme-dev-photos", none},
		{"create a log group untagged", false, "logs:CreateLogGroup", logARN + "/acme/dev/api", none},
		{"create a role untagged", false, "iam:CreateRole", roleARN + "acme-dev-api", none},
		{"create with one tag", false, "lambda:CreateFunction", fnARN + "acme-dev-api", keys{"aws:RequestTag/rdk:project": {"acme"}}},
		{"create for another environment", false, "lambda:CreateFunction lambda:TagResource", fnARN + "acme-dev-api", tags("RequestTag", "acme", "prod")},
		{"create under another name", false, "lambda:CreateFunction", fnARN + "acme-prod-api", send},
		{"create a role under another name", false, "iam:CreateRole", roleARN + "admin", send},

		// Other projects and environments, names overlapping or not.
		{"change another project's function", false, "lambda:UpdateFunctionCode lambda:DeleteFunction", fnARN + "acme-dev-x-api", other},
		{"take another project's function", false, "lambda:TagResource", fnARN + "acme-dev-x-api", merge(other, send)},
		{"change another project's bucket", false, "s3:DeleteBucket s3:PutBucketAbac s3:PutBucketPolicy", bucketARN + "acme-dev-x-photos", other},
		{"tag another project's bucket", false, "s3:TagResource", bucketARN + "acme-dev-x-photos", merge(other, purpose)},
		{"tag a bucket with another name", false, "s3:TagResource", bucketARN + "photos", purpose},
		{"change another project's role", false, "iam:PutRolePolicy iam:AttachRolePolicy iam:UpdateAssumeRolePolicy iam:DeleteRole iam:DetachRolePolicy", roleARN + "acme-dev-x-api", other},
		{"take another project's role", false, "iam:TagRole", roleARN + "acme-dev-x-api", merge(other, send)},
		{"change another environment's log group", false, "logs:DeleteLogGroup", logARN + "/acme/prod/api", sibling},
		{"change an untagged function", false, "lambda:UpdateFunctionCode", fnARN + "acme-dev-api", none},
		{"change an untagged role", false, "iam:PutRolePolicy iam:AttachRolePolicy iam:DeleteRole", roleARN + "acme-dev-api", none},
		{"write to a bucket whose tags do not count", false, "s3:PutBucketPolicy s3:PutObject", bucketARN + "acme-dev-photos", none},

		// Its own tags are what everything rests on.
		{"change the project tag", false, "lambda:TagResource logs:TagResource logs:TagLogGroup s3:TagResource iam:TagRole", "*", merge(own, tags("RequestTag", "other", "dev"))},
		{"give a bucket whose tags do not count a wrong project tag", false, "s3:TagResource", bucketARN + "acme-dev-photos", tags("RequestTag", "other", "dev")},
		{"change the environment tag", false, "lambda:TagResource logs:TagResource logs:TagLogGroup s3:TagResource iam:TagRole", "*", merge(own, tags("RequestTag", "acme", "prod"))},
		{"give a bucket whose tags do not count a wrong environment tag", false, "s3:TagResource", bucketARN + "acme-dev-photos", tags("RequestTag", "acme", "prod")},
		{"remove a tag", false, "lambda:UntagResource logs:UntagResource logs:UntagLogGroup s3:UntagResource iam:UntagRole", "*", merge(own, keys{"aws:TagKeys": {"RDK:Project"}})},
		{"remove some other tag", true, "lambda:UntagResource iam:UntagRole", "*", merge(own, keys{"aws:TagKeys": {"Purpose"}})},
		{"replace a bucket's tags where they cannot be checked", false, "s3:PutBucketTagging", bucketARN + "acme-dev-photos", own},

		// Passing roles.
		{"pass a role to another service", false, "iam:PassRole", roleARN + "acme-dev-api", keys{"iam:PassedToService": {"ec2.amazonaws.com"}}},
		{"pass a role with another name", false, "iam:PassRole", roleARN + "admin", toLambda},
		{"pass its own role", false, "iam:PassRole", roleARN + "acme-dev-rdk-apply", merge(own, toLambda)},

		// rdk's own things, which carry this project's tags and name too.
		{"change its own role", false, "iam:PutRolePolicy iam:AttachRolePolicy iam:DetachRolePolicy iam:DeleteRolePolicy iam:UpdateAssumeRolePolicy iam:UpdateRole iam:TagRole iam:UntagRole iam:DeleteRole iam:PutRolePermissionsBoundary iam:DeleteRolePermissionsBoundary", roleARN + "acme-dev-rdk-apply", merge(own, send)},
		{"change the plan role", false, "iam:PutRolePolicy iam:AttachRolePolicy iam:UpdateAssumeRolePolicy iam:DeleteRole iam:TagRole", roleARN + "acme-dev-rdk-plan", merge(own, send)},
		{"change a bootstrap stack", false, "cloudformation:UpdateStack cloudformation:DeleteStack cloudformation:CreateChangeSet cloudformation:ExecuteChangeSet cloudformation:SetStackPolicy cloudformation:UpdateTerminationProtection", stackARN + "acme-dev-rdk-bootstrap/1", own},
		{"change the OIDC provider", false, "iam:DeleteOpenIDConnectProvider iam:AddClientIDToOpenIDConnectProvider iam:UpdateOpenIDConnectProviderThumbprint iam:TagOpenIDConnectProvider", oidcARN, none},
		{"change the state bucket", false, "s3:DeleteBucket s3:PutBucketPolicy s3:DeleteBucketPolicy s3:PutLifecycleConfiguration s3:PutBucketVersioning s3:PutBucketAbac s3:TagResource", stateARN, merge(own, send)},
		{"delete its state", false, "s3:DeleteObject s3:DeleteObjectVersion", stateARN + "/acme/dev/terraform.tfstate", none},
		{"write another environment's state", false, "s3:PutObject", stateARN + "/acme/prod/terraform.tfstate", none},

		// Everything rdk has no kind for.
		{"use another service", false, "ssm:PutParameter dynamodb:CreateTable ec2:RunInstances", "*", merge(own, send)},
		{"make other identities", false, "iam:CreateUser iam:CreatePolicy iam:CreateInstanceProfile iam:CreateServiceLinkedRole", "*", merge(own, send)},
	}
	guardCases = []policyCase{
		{"its own roles", false, "iam:AttachRolePolicy iam:CreateRole iam:DeleteRole iam:DetachRolePolicy iam:PassRole iam:PutRolePolicy iam:PutRolePermissionsBoundary iam:TagRole iam:UpdateAssumeRolePolicy", roleARN + "acme-dev-rdk-apply", merge(own, send)},
		{"the plan role", false, "iam:PutRolePolicy iam:UpdateRole", roleARN + "acme-dev-rdk-plan", own},
		// No action with these verbs is on a role today.
		{"its own roles, by verbs IAM has for other things", false, "iam:AddRoleToInstanceProfile iam:SetDefaultPolicyVersion", roleARN + "acme-dev-rdk-apply", own},
		{"some other tag of its own role", false, "iam:UntagRole", roleARN + "acme-dev-rdk-apply", merge(own, keys{"aws:TagKeys": {"Purpose"}})},
		{"the roles stack", false, "cloudformation:CancelUpdateStack cloudformation:ContinueUpdateRollback cloudformation:CreateStack cloudformation:CreateChangeSet cloudformation:DeleteStack cloudformation:DeleteChangeSet cloudformation:ExecuteChangeSet cloudformation:RollbackStack cloudformation:SetStackPolicy cloudformation:SignalResource cloudformation:TagResource cloudformation:UntagResource cloudformation:UpdateStack cloudformation:UpdateTerminationProtection", stackARN + "acme-dev-rdk-bootstrap/1", own},
		{"the account stack", false, "cloudformation:UpdateStack cloudformation:DeleteStack", stackARN + "state/1", none},
		{"reading a stack", true, "cloudformation:DescribeStacks cloudformation:GetTemplate cloudformation:ListStackResources", stackARN + "state/1", none},
		{"the OIDC provider", false, "iam:DeleteOpenIDConnectProvider iam:AddClientIDToOpenIDConnectProvider", oidcARN, none},
		{"the state bucket", false, "s3:DeleteBucket s3:PutBucketPolicy s3:PutBucketAbac s3:TagResource", stateARN, own},
		{"its state's old versions", false, "s3:DeleteObjectVersion", stateARN + "/acme/dev/terraform.tfstate", none},
		// Terraform lists the bucket to find its workspaces, and the bootstrap
		// check reads its tags, both by ReadOnlyAccess.
		{"reading the state bucket", true, "s3:ListBucket s3:GetBucketTagging", stateARN, none},
		{"using the state", true, "s3:GetObject s3:PutObject s3:DeleteObject", stateARN + "/acme/dev/terraform.tfstate.tflock", none},
	}
	return applyCases, guardCases
}

func TestApplyRolePolicies(t *testing.T) {
	statements := applyStatements(t, "acme", "dev")
	cases, guarded := applyCases()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, r := range c.requests() {
				if allow, deny := verdict(t, statements, r); (allow && !deny) != c.allowed {
					t.Errorf("%s on %s: allowed %v, want %v", r.action, r.resource, !c.allowed, c.allowed)
				}
			}
		})
	}
	for _, c := range guarded {
		t.Run("guard: "+c.name, func(t *testing.T) {
			for _, r := range c.requests() {
				if _, deny := verdict(t, statements, r); deny == c.allowed {
					t.Errorf("%s on %s: denied %v, want %v", r.action, r.resource, deny, !c.allowed)
				}
			}
		})
	}
}

// Every action a statement names is there for a case above: without it, one of
// them comes out differently. So an action cannot be dropped by accident, nor
// one added that no case needs.
func TestEveryActionIsTested(t *testing.T) {
	statements := applyStatements(t, "acme", "dev")
	cases, guarded := applyCases()
	broken := func() bool {
		for _, c := range cases {
			for _, r := range c.requests() {
				if allow, deny := verdict(t, statements, r); (allow && !deny) != c.allowed {
					return true
				}
			}
		}
		for _, c := range guarded {
			for _, r := range c.requests() {
				if _, deny := verdict(t, statements, r); deny == c.allowed {
					return true
				}
			}
		}
		return false
	}
	if broken() {
		t.Fatal("a case fails already: see TestApplyRolePolicies")
	}
	for _, s := range statements {
		for _, field := range []string{"Action", "NotAction"} {
			all := list(s[field])
			for i, action := range all {
				var rest []any
				for j, a := range all {
					if j != i {
						rest = append(rest, a)
					}
				}
				was := s[field]
				s[field] = rest
				if !broken() {
					t.Errorf("%v: no case needs %s", s["Sid"], action)
				}
				s[field] = was
			}
		}
	}
}

// The apply role is held to names as well as tags, by the default policy's
// shape. A kind whose names the policy makes differently, or a policy that
// changed, would be refused by AWS; this finds it first.
func TestDefaultPolicyNamesMatchTheApplyRole(t *testing.T) {
	statements := applyStatements(t, "acme", "dev")
	env := naming.Environment{Name: "dev", Account: "workloads-dev"}
	for _, c := range []struct {
		action, prefix string
		style          naming.Style
	}{
		{"lambda:CreateFunction", fnARN, naming.Flat}, {"s3:CreateBucket", bucketARN, naming.Flat},
		{"iam:CreateRole", roleARN, naming.Flat}, {"logs:CreateLogGroup", logARN, naming.Path},
	} {
		name, err := naming.Default{}.NewNamer().Name(naming.NameRequest{
			Data:  naming.NameData{Project: "acme", Environment: env, Resource: "api"},
			Shape: naming.NameShape{Style: c.style, MinLength: 1, MaxLength: 64},
		})
		if err != nil {
			t.Fatal(err)
		}
		r := request{action: c.action, resource: c.prefix + name, keys: map[string][]string{
			"aws:RequestTag/rdk:project": {"acme"}, "aws:RequestTag/rdk:environment": {"dev"},
		}}
		if !slices.ContainsFunc(statements, func(s map[string]any) bool { return s["Effect"] == "Allow" && applies(t, s, r) }) {
			t.Errorf("the apply role may not %s %s, which the naming policy chose", c.action, name)
		}
	}
}

// Every Allow is conditional on both tags, but for the few that cannot be. A
// new statement has to be conditional too, or be added here with its reason.
func TestEveryAllowIsHeldToTheTags(t *testing.T) {
	exceptions := map[string]string{
		"PassOwnRolesToLambda": "AWS does not support tag conditions on iam:PassRole reliably",
		"State":                "exact keys in the state bucket, which carries no project's tags",
		"ReleaseTheLock":       "exact key in the state bucket",
	}
	seen := map[string]bool{}
	for _, s := range statements(t, rolesDoc(t), "ApplyRole", "deploy-rdk") {
		sid, _ := s["Sid"].(string)
		if s["Effect"] != "Allow" {
			t.Errorf("%s is a %v; denials belong in guard-rdk", sid, s["Effect"])
		}
		for _, r := range list(s["Resource"]) {
			if r == "*" {
				t.Errorf("%s allows its actions on everything", sid)
			}
		}
		if exceptions[sid] != "" {
			seen[sid] = true
			continue
		}
		both := map[string]int{}
		conds, _ := s["Condition"].(map[string]any)
		for _, block := range conds {
			for key, v := range block.(map[string]any) {
				if _, tag, ok := strings.Cut(key, "Tag/"); ok {
					both[tag]++
					if want := map[string]string{TagProject: "${Project}", TagEnvironment: "${Environment}"}[tag]; v != want {
						t.Errorf("%s compares %s with %v, want %s", sid, key, v, want)
					}
				}
			}
		}
		if both[TagProject] == 0 || both[TagProject] != both[TagEnvironment] {
			t.Errorf("%s is not conditional on both tags: %v", sid, conds)
		}
	}
	for sid, why := range exceptions {
		if !seen[sid] {
			t.Errorf("no statement %s, which is excepted because %s", sid, why)
		}
	}
	for _, s := range statements(t, rolesDoc(t), "ApplyRole", "guard-rdk") {
		if s["Effect"] != "Deny" {
			t.Errorf("the guard policy has a %v statement", s["Effect"])
		}
	}
}

// Two keys in one StringNotEquals are ANDed: a statement denying "either tag is
// wrong" would deny only when both are.
func TestDenialsTestOneTagEach(t *testing.T) {
	for _, s := range statements(t, rolesDoc(t), "ApplyRole", "guard-rdk") {
		conds, _ := s["Condition"].(map[string]any)
		if block, ok := conds["StringNotEquals"].(map[string]any); ok && len(block) != 1 {
			t.Errorf("%v compares %d keys in StringNotEquals", s["Sid"], len(block))
		}
	}
}

// IAM counts a role's inline policies together, without whitespace, and takes
// no more than 10,240 characters.
func TestApplyRolePoliciesFit(t *testing.T) {
	project, env := strings.Repeat("p", 20), strings.Repeat("e", 8)
	total := 0
	for _, s := range applyStatements(t, project, env) {
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		// The bucket's and the partition's longest names are longer than the
		// ones filled in above.
		text := strings.ReplaceAll(string(b), "state-111111111111-us-east-1-an", strings.Repeat("s", 63))
		total += len(strings.ReplaceAll(text, "arn:aws:", "arn:aws-us-gov:")) + 1
	}
	if total > 9000 {
		t.Errorf("the apply role's inline policies are %d characters, close to IAM's 10,240: move a service into a managed policy", total)
	}
	if n := len(file(t, render(t, sample()), "workloads-dev/roles.yaml")); n > 45000 {
		t.Errorf("roles.yaml is %d bytes, close to the 51,200 CloudFormation takes inline", n)
	}
}

// The version tells the pipeline whether deployed roles can deploy this rdk's
// Terraform. The hash pins the template: when this fails, decide whether roles
// from the previous template can still deploy the generated Terraform, and may. If
// not, raise RolesVersion here and in roles.yaml; then update the hash.
func TestRolesVersionIsPinnedToTheTemplate(t *testing.T) {
	const version, hash = 2, "6fa43951113504d0cc82175749ee9bb68218e5bfe2db5a0502c41ee43cd87417"
	if RolesVersion != version {
		t.Errorf("RolesVersion = %d, and the template pinned here is version %d", RolesVersion, version)
	}
	if got := RolesTemplateSHA256(); got != hash {
		t.Errorf("the roles template's hash is %s, want %s", got, hash)
	}
	if got := at(t, rolesDoc(t), "Outputs.RolesVersion.Value"); got != "2" {
		t.Errorf("the RolesVersion output is %v, want 2", got)
	}
}
