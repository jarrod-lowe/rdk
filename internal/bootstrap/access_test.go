package bootstrap

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/perm"
)

const (
	publish   = "  - Effect: Allow\n    Action: \"sns:Publish\"\n    Resource: \"${outputs.topic_arn}\"\n"
	getAndPut = "  - Effect: Allow\n    Action: [\"ssm:GetParameter\", \"ssm:PutParameter\"]\n    Resource: \"${outputs.parameter_arn}\"\n    Condition: { ArnLike: { \"lambda:SourceFunctionArn\": \"arn:${partition}:lambda:${region}:${account}:function:${prefix}-*\" } }\n"
	model     = "  - Effect: Allow\n    Action: \"bedrock:InvokeModel\"\n    Resource: \"arn:aws:bedrock:eu-west-1::foundation-model/example\"\n    without_tags: \"Models are AWS's, and have no tags\"\n"
	startAny  = "  - Effect: Allow\n    Action: \"states:Start*\"\n    Resource: \"${outputs.machine_arn}\"\n"
)

// profile is the profile publish of the definition news, with these statements.
func profile1(t *testing.T, statements ...string) perm.Access {
	t.Helper()
	n, ok, err := perm.FromYAML([]byte("permissions:\n"+strings.Join(statements, "")), "permissions")
	if err != nil || !ok {
		t.Fatal(err)
	}
	s, problems := perm.ParseAccess(n, "access.publish.statements")
	for _, p := range problems {
		if !diag.IsWarning(p.Code) {
			t.Fatalf("%+v", p)
		}
	}
	a, err := perm.BuildAccess([]perm.Profile{{Definition: "news", File: "news.yaml", Name: "publish", Description: "Announce something", Statements: s}})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func withAccess(t *testing.T, policy perm.Policy, statements ...string) perm.Policy {
	t.Helper()
	policy.Access = profile1(t, statements...)
	return policy
}

func boundaryPolicy(t *testing.T, text []byte) []any {
	t.Helper()
	return at(t, parseYAML(t, string(text)), "Resources.Boundary.Properties.PolicyDocument.Statement").([]any)
}

func TestTheBoundaryHasTheAccess(t *testing.T) {
	t.Parallel()
	for name, permissions := range map[string]perm.Policy{"alone": {}, "with permissions": policyOf(t, queueGrant)} {
		t.Run(name, func(t *testing.T) {
			policy := withAccess(t, permissions, publish, getAndPut, model)
			with, err := RolesTemplate(policy)
			if err != nil {
				t.Fatal(err)
			}
			without, err := RolesTemplate(permissions)
			if err != nil {
				t.Fatal(err)
			}
			old, now := parseYAML(t, string(without)), parseYAML(t, string(with))
			own, all := boundaryPolicy(t, without), boundaryPolicy(t, with)
			b, _ := json.Marshal(all[len(own):])
			filled := strings.NewReplacer("${Project}", "acme", "${Environment}", "dev", "${AWS::AccountId}", "111111111111", "${AWS::Region}", "us-east-1", "${AWS::Partition}", "aws").Replace(string(b))
			want, err := perm.Document(policy.Access.Statements(), inDev.Fill)
			if err != nil {
				t.Fatal(err)
			}
			var x, y any
			if json.Unmarshal([]byte(filled), &x) != nil || json.Unmarshal(want, &y) != nil {
				t.Fatal("not JSON")
			}
			got, _ := json.Marshal(x)
			expected, _ := json.Marshal(y.(map[string]any)["Statement"])
			if string(got) != string(expected) || len(all)-len(own) != 3 {
				t.Errorf("the boundary gets\n%s\nand the document has\n%s", got, expected)
			}
			out := now["Outputs"].(map[string]any)
			if ids := strings.Fields(out["Permissions1"].(map[string]any)["Value"].(string)); !slices.Equal(ids, policy.IDs()) || !slices.IsSorted(ids) || len(ids) != 4+len(permissions.Grants) {
				t.Errorf("the output has %v", ids)
			}
			if got := out["BaseSha256"].(map[string]any)["Value"]; got != BaseTemplateSHA256() {
				t.Errorf("BaseSha256 is %v", got)
			}
			// Nothing else differs: not RolesVersion, and not the deploy role's policy.
			at(t, now, "Resources.Boundary.Properties.PolicyDocument").(map[string]any)["Statement"] = own
			now["Outputs"], old["Outputs"] = nil, nil
			a, _ := json.Marshal(old)
			b, _ = json.Marshal(now)
			if string(a) != string(b) || out["RolesVersion"].(map[string]any)["Value"] != strconv.Itoa(RolesVersion) {
				t.Error("something else in the template changed")
			}
		})
	}
}

// The boundary by the model that the other roles are tested with. The tests in AWS found
// the same for these services.
func TestWhatTheBoundaryAllowsWithAccess(t *testing.T) {
	t.Parallel()
	added, err := perm.Document(profile1(t, publish, model).Statements(), inDev.Fill)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct{ Statement []map[string]any }
	if err := json.Unmarshal(added, &doc); err != nil {
		t.Fatal(err)
	}
	statements := append(boundaryStatements(t, byDefault(t, "acme", "dev")), doc.Statement...)
	own := keys{"aws:ResourceTag/rdk:project": {"acme"}, "aws:ResourceTag/rdk:environment": {"dev"}}
	for _, c := range []policyCase{
		{"its own topic", true, "sns:Publish", "arn:aws:sns:us-east-1:111111111111:x", own},
		{"another project's", false, "sns:Publish", "arn:aws:sns:us-east-1:111111111111:x", keys{"aws:ResourceTag/rdk:project": {"other"}, "aws:ResourceTag/rdk:environment": {"dev"}}},
		{"another environment's", false, "sns:Publish", "arn:aws:sns:us-east-1:111111111111:x", keys{"aws:ResourceTag/rdk:project": {"acme"}, "aws:ResourceTag/rdk:environment": {"prod"}}},
		{"an untagged one", false, "sns:Publish", "arn:aws:sns:us-east-1:111111111111:x", keys{}},
		{"another action", false, "sns:Subscribe", "arn:aws:sns:us-east-1:111111111111:x", own},
		{"the model", true, "bedrock:InvokeModel", "arn:aws:bedrock:eu-west-1::foundation-model/example", keys{}},
		{"another model", false, "bedrock:InvokeModel", "arn:aws:bedrock:eu-west-1::foundation-model/other", keys{}},
	} {
		for _, r := range c.requests() {
			if allow, deny := verdict(t, statements, r); (allow && !deny) != c.allowed {
				t.Errorf("%s: %s is allowed %v, denied %v", c.name, r.action, allow, deny)
			}
		}
	}
}

// What rdk counts of its own is what the template has, with the longest names.
func TestTheBoundarysOwnSize(t *testing.T) {
	t.Parallel()
	doc := at(t, rolesDoc(t), "Resources.Boundary.Properties.PolicyDocument")
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	l := perm.Longest
	text := strings.NewReplacer("${Project}", l.Project, "${Environment}", l.Environment, "${AWS::AccountId}", l.Account, "${AWS::Region}", l.Region, "${AWS::Partition}", l.Partition,
		"${StateBucket}", strings.Repeat("b", 63)).Replace(string(b))
	if strings.Contains(text, "${") {
		t.Fatalf("not filled in: %s", text)
	}
	if got := utf8.RuneCountInString(text); got != BoundaryOwn {
		t.Errorf("rdk's own statements are %d characters, and BoundaryOwn is %d", got, BoundaryOwn)
	}
	if got, err := BoundarySize(perm.Access{}); err != nil || got != BoundaryOwn {
		t.Errorf("%d, %v", got, err)
	}
	a := profile1(t, publish, model)
	added, err := perm.Document(a.Statements(), l.Fill)
	if err != nil {
		t.Fatal(err)
	}
	var y struct{ Statement json.RawMessage }
	if err := json.Unmarshal(added, &y); err != nil {
		t.Fatal(err)
	}
	// Without the brackets, and with a comma before.
	if got, err := BoundarySize(a); err != nil || got != BoundaryOwn+len(y.Statement)-2+1 {
		t.Errorf("%d, %v, and the statements are %s", got, err, y.Statement)
	}
}

func TestTheApprovalsTextForAccess(t *testing.T) {
	t.Parallel()
	doc, err := permissionsJSON(withAccess(t, perm.Policy{}, publish, getAndPut, model, startAny))
	if err != nil {
		t.Fatal(err)
	}
	if doc.Policy != nil || doc.Added != nil || doc.Boundary == nil {
		t.Errorf("%+v", doc)
	}
	var got []string
	for _, g := range doc.Grants {
		if g.Group != groups[accessGroup] {
			t.Errorf("group %s", g.Group)
		}
		got = append(got, g.Label+" | "+strings.Join(g.Lines, " | "))
	}
	all := strings.Join(got, "\n")
	for _, want := range []string{
		`sns:Publish   (tried by rdk) | on anything with this project's and environment's tags | for news, publish: "Announce something"`,
		`ssm:PutParameter   (tried by rdk) | on anything with this project's and environment's tags | only if ArnLike "lambda:SourceFunctionArn" = "arn:${partition}:lambda:${region}:${account}:function:${prefix}-*" | for news`,
		`bedrock:InvokeModel   (NOT tried by rdk) | on arn:aws:bedrock:eu-west-1::foundation-model/example | NOT LIMITED TO THIS PROJECT | for news, publish: "Announce something" | without the tags, because: "Models are AWS's, and have no tags"`,
		`states:Start*   (NOT tried by rdk) | on anything with this project's and environment's tags | may reach past this project: rdk has not tried whether the tags hold this | for`,
	} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in\n%s", want, all)
		}
	}
	about := doc.About[groups[accessGroup]]
	for _, want := range []string{"any role", "without asking you", "outside this account", "this account may use. " + aboutReach, "Where an entry says NOT LIMITED"} {
		if !strings.Contains(groups[accessGroup]+" "+about, want) && !strings.Contains(strings.ToLower(groups[accessGroup])+" "+about, want) {
			t.Errorf("no %q in %q", want, about)
		}
	}
	// The warning is not above what was all tried.
	if doc, err = permissionsJSON(withAccess(t, perm.Policy{}, publish)); err != nil || strings.Contains(doc.About[groups[accessGroup]], "NOT LIMITED") {
		t.Errorf("%v, above what was tried: %q", err, doc.About)
	}
	// A repository with permissions alone has the list that it had.
	b, err := permissionsFile(policyOf(t, queueGrant))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "about") || strings.Contains(string(b), "boundary\"") {
		t.Errorf("%s", b)
	}
}

func TestTheReadmeHasTheAccess(t *testing.T) {
	t.Parallel()
	const role = "WHAT ANY ROLE DEPLOYED IN THIS ENVIRONMENT MAY BE GIVEN, FROM NOW ON"
	spec := sample()
	spec.Permissions = withAccess(t, perm.Policy{}, publish)
	text := file(t, render(t, spec), "workloads-dev/README.md")
	for _, want := range []string{role, "sns:Publish", `"Action": "sns:Publish"`, "Every other service is refused. Whatever", "event source mapping"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q", want)
		}
	}
	for _, not := range []string{"RDK ADDS", ": null", "are the policy `Permissions`"} {
		if strings.Contains(text, not) {
			t.Errorf("%q, without permissions", not)
		}
	}
	spec.Permissions = withAccess(t, policyOf(t, queueGrant), publish)
	text = file(t, render(t, spec), "workloads-dev/README.md")
	for _, want := range []string{role, "RDK ADDS", "are the policy `Permissions`", `"Sid": "Sqs25df322b"`} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q", want)
		}
	}
	spec.Permissions = policyOf(t, queueGrant)
	if text = file(t, render(t, spec), "workloads-dev/README.md"); strings.Contains(text, role) {
		t.Error("the group is there without access")
	}
}

// CloudFormation cuts only the name of the deploy role's own policy.
func TestALongStackNameWithAccess(t *testing.T) {
	t.Parallel()
	spec := sample()
	spec.Permissions = withAccess(t, perm.Policy{}, publish)
	spec.Environments = slices.Clone(spec.Environments)
	spec.Environments[0].Stack = strings.Repeat("s", 91)
	if _, err := check(spec); err != nil {
		t.Error(err)
	}
}

func TestCfnLintWithAccess(t *testing.T) {
	t.Parallel()
	lint, err := exec.LookPath("cfn-lint")
	if err != nil {
		t.Skip("cfn-lint is not installed")
	}
	text, err := RolesTemplate(withAccess(t, policyOf(t, queueGrant), publish, getAndPut, model))
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "roles.yaml")
	if err := os.WriteFile(f, text, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(lint, "--non-zero-exit-code", "warning", f).CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}

// How far an entry reaches is said for each: all that has the tags, one thing and only
// with the tags, or one thing whoever's it is.
func TestHowFarAnEntryReaches(t *testing.T) {
	t.Parallel()
	const reason = "    without_tags: \"The address is not a resource of ours\"\n"
	const tags = "on anything with this project's and environment's tags"
	for name, c := range map[string]struct {
		statement string
		has       []string
		not       string
	}{
		"by the tags alone":      {publish, []string{tags}, "NOT LIMITED"},
		"anything, whoever's":    {"  - Effect: Allow\n    Action: \"ses:SendEmail\"\n    Resource: \"*\"\n" + reason, []string{"on *", "NOT LIMITED TO THIS PROJECT"}, tags},
		"one by hand, with tags": {"  - Effect: Allow\n    Action: \"sns:Publish\"\n    Resource: \"arn:aws:sns:*:*:x\"\n", []string{"on arn:aws:sns:*:*:x", "only if it has this project's and environment's tags"}, "NOT LIMITED"},
	} {
		lines := accessLines(profile1(t, c.statement).Grants[0])
		for _, want := range c.has {
			if !slices.Contains(lines, want) {
				t.Errorf("%s: no %q in %q", name, want, lines)
			}
		}
		if strings.Contains(strings.Join(lines, "\n"), c.not) {
			t.Errorf("%s: %q in %q", name, c.not, lines)
		}
	}
}
