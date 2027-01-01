package bootstrap

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/perm"
)

const (
	queueGrant    = "  - Effect: Allow\n    Action: \"sqs:*\"\n    Resource: \"arn:aws:sqs:*:*:${prefix}-*\"\n"
	scheduleGrant = "  - Effect: Allow\n    Action: \"events:*\"\n    Resource: \"arn:aws:events:*:*:rule/${prefix}-*\"\n"
	apiGrant      = "  - Effect: Allow\n    Action: \"apigateway:*\"\n    Resource: [\"arn:aws:apigateway:*::/apis\", \"arn:aws:apigateway:*::/apis/*\"]\n"
	openGrant     = "  - Effect: Allow\n    Action: \"apigateway:POST\"\n    Resource: \"arn:aws:apigateway:*::/apis/*/stages\"\n    without_tags: The API needs its own throttling\n"
	topicGrant    = "  - Sid: Subscribe\n    Effect: Allow\n    Action: \"sns:Subscribe\"\n    Resource: \"arn:aws:sns:${region}:${account}:alerts\"\n    Condition: { StringLike: { \"sns:Endpoint\": \"arn:aws:sqs:${region}:${account}:${prefix}-*\" } }\n    without_tags: Another team owns the topic\n"
)

// policyOf is the policy of one definition, jobs, with these statements.
func policyOf(t *testing.T, statements ...string) perm.Policy {
	t.Helper()
	n, ok, err := perm.FromYAML([]byte("permissions:\n"+strings.Join(statements, "")), "permissions")
	if err != nil || !ok {
		t.Fatal(err)
	}
	s, problems := perm.Parse(n)
	for _, p := range problems {
		if !diag.IsWarning(p.Code) {
			t.Fatalf("%+v", p)
		}
	}
	p, err := perm.Build([]perm.Declared{{Definition: "jobs", File: "jobs.yaml", Statements: s}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func withPermissions(t *testing.T, statements ...string) Spec {
	t.Helper()
	spec := sample()
	spec.Permissions = policyOf(t, statements...)
	return spec
}

// Without permissions nothing in AWS changes: the template and every other file
// are what they were.
func TestNoPermissionsChangeNothing(t *testing.T) {
	t.Parallel()
	got, err := RolesTemplate(perm.Policy{})
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.ReplaceAll(string(indentLess(rolesTemplate)), templateHashPlaceholder, BaseTemplateSHA256()); string(got) != want {
		t.Error("the template changed")
	}
	for p := range render(t, sample()).Files() {
		if strings.HasSuffix(p, "permissions.json") {
			t.Errorf("%s is written", p)
		}
	}
}

func TestTheTemplateHasThePermissions(t *testing.T) {
	t.Parallel()
	spec := withPermissions(t, queueGrant, apiGrant, topicGrant)
	text := file(t, render(t, spec), "workloads-dev/roles.yaml")
	doc := parseYAML(t, text)
	// All but this repository's own part is as in every repository.
	was, now := rolesDoc(t), doc
	res := now["Resources"].(map[string]any)
	policy := res["Permissions"].(map[string]any)["Properties"].(map[string]any)
	if roles := policy["Roles"].([]any); len(roles) != 1 {
		t.Errorf("the policy is attached to %v", roles)
	}
	delete(res, "Permissions")
	depends := res["Boundary"].(map[string]any)["DependsOn"].([]any)
	if len(depends) != 3 || depends[2] != "Permissions" {
		t.Errorf("the boundary depends on %v, so the stack's deletion could take the permissions first", depends)
	}
	res["Boundary"].(map[string]any)["DependsOn"] = depends[:2]
	out := now["Outputs"].(map[string]any)
	ids := strings.Fields(out["Permissions1"].(map[string]any)["Value"].(string))
	if !slices.Equal(ids, spec.Permissions.IDs()) || len(ids[0]) < 64 {
		t.Errorf("the output has %v", ids)
	}
	// The pipeline tells from this whether the rest is out of date.
	if got := out["BaseSha256"].(map[string]any)["Value"]; got != was["Outputs"].(map[string]any)["TemplateSha256"].(map[string]any)["Value"] || got != BaseTemplateSHA256() {
		t.Errorf("the hash of the template without the permissions is %v", got)
	}
	if _, there := was["Outputs"].(map[string]any)["BaseSha256"]; there {
		t.Error("a template without permissions changed")
	}
	// What both roles read has the statements that the permissions add, after its own.
	reads := at(t, now, "Resources.ReadPolicy.Properties.PolicyDocument").(map[string]any)
	plain := at(t, was, "Resources.ReadPolicy.Properties.PolicyDocument.Statement").([]any)
	if list := reads["Statement"].([]any); len(list) != len(plain)+2 || list[len(plain)].(map[string]any)["Sid"] != "ReadServices" || list[len(plain)+1].(map[string]any)["Sid"] != "NeverReadContents" {
		t.Errorf("the read policy has %d statements, and %d without permissions", len(list), len(plain))
	} else {
		reads["Statement"] = list[:len(plain)]
	}
	delete(out, "BaseSha256")
	delete(out, "Permissions1")
	out["TemplateSha256"] = was["Outputs"].(map[string]any)["TemplateSha256"]
	// And one thing more: it may pass the environment's roles to any service.
	for _, s := range at(t, was, "Resources.ApplyRole.Properties.Policies.0.PolicyDocument.Statement").([]any) {
		if s := s.(map[string]any); s["Sid"] == "PassOwnRoles" {
			delete(s, "Condition")
		}
	}
	a, _ := json.Marshal(was)
	b, _ := json.Marshal(now)
	if string(a) != string(b) {
		t.Error("the shared part of the template changed")
	}
	if out["RolesVersion"].(map[string]any)["Value"] != strconv.Itoa(RolesVersion) {
		t.Error("RolesVersion moved")
	}
	if hash, err := RolesTemplateSHA256(spec.Permissions); err != nil || !strings.Contains(text, hash) || hash == BaseTemplateSHA256() {
		t.Error("the template does not carry the hash of this repository's own")
	}
}

// What the template says is what IAM gets: CloudFormation's Sub gives the policy
// that Document does.
func TestTheTemplatesPolicyIsTheDocument(t *testing.T) {
	t.Parallel()
	policy := policyOf(t, queueGrant, scheduleGrant, apiGrant, openGrant, topicGrant,
		"  - Effect: Allow\n    Action: [\"ssm:*\"]\n    Resource: \"arn:${partition}:ssm:${region}:${account}:parameter${parameter_path}*\"\n    Condition: { StringEquals: { \"aws:RequestTag/a\": [\"${aws:PrincipalTag/x}\", \"it's \\\"q\\\" # ${prefix}\"] } }\n")
	text, err := RolesTemplate(policy)
	if err != nil {
		t.Fatal(err)
	}
	wide, err := wideRoles(policy)
	if err != nil {
		t.Fatal(err)
	}
	source, err := rolesSource(policy)
	if err != nil {
		t.Fatal(err)
	}
	if len(source) >= len(wide) || !reflect.DeepEqual(parseYAML(t, string(source)), parseYAML(t, string(wide))) {
		t.Error("with less indentation the template is not shorter, or says something else")
	}
	b, err := json.Marshal(at(t, parseYAML(t, string(text)), "Resources.Permissions.Properties.PolicyDocument"))
	if err != nil {
		t.Fatal(err)
	}
	filled := strings.NewReplacer("${Project}", "acme", "${Environment}", "dev", "${AWS::AccountId}", "111111111111", "${AWS::Region}", "us-east-1", "${AWS::Partition}", "aws", "${AWS::StackName}", "acme-dev-rdk-bootstrap", "${ParameterPath}", "/acme/dev/", "${!", "${").Replace(string(b))
	want, err := perm.Document(policy.Statements(), inDev.Fill)
	if err != nil {
		t.Fatal(err)
	}
	var x, y any
	if json.Unmarshal([]byte(filled), &x) != nil || json.Unmarshal(want, &y) != nil {
		t.Fatal("not JSON")
	}
	a, _ := json.Marshal(x)
	c, _ := json.Marshal(y)
	if string(a) != string(c) {
		t.Errorf("the template gives\n%s\nand the document is\n%s", a, c)
	}
}

var inDev = perm.Values{Project: "acme", Environment: "dev", Account: "111111111111", Region: "us-east-1", Partition: "aws", Stack: "acme-dev-rdk-bootstrap", ParameterPath: "/acme/dev/", PublishedPath: "/published/dev/"}

// What the apply role may do with permissions, by the same model as its own
// policies: the statements reach only this project's things, and what rdk adds
// cannot be got round.
func TestWhatPermissionsAllow(t *testing.T) {
	t.Parallel()
	own := keys{"aws:ResourceTag/rdk:project": {"acme"}, "aws:ResourceTag/rdk:environment": {"dev"}}
	other := keys{"aws:ResourceTag/rdk:project": {"acme-dev"}, "aws:ResourceTag/rdk:environment": {"x"}}
	sibling := keys{"aws:ResourceTag/rdk:project": {"acme"}, "aws:ResourceTag/rdk:environment": {"prod"}}
	none := keys{}
	taggedStage := keys{"aws:ResourceTag/rdk:project": {"acme"}, "aws:ResourceTag/rdk:environment": {"dev"}, "aws:RequestTag/rdk:project": {"acme"}}
	const sqs, rule, api = "arn:aws:sqs:us-east-1:111111111111:", "arn:aws:events:us-east-1:111111111111:rule/", "arn:aws:apigateway:us-east-1::"
	const wideSSM = "  - {Effect: Allow, Action: \"ssm:P*\", Resource: \"*\"}\n"
	for _, c := range []struct {
		statements string
		cases      []policyCase
	}{
		{queueGrant + scheduleGrant + apiGrant, []policyCase{
			{"its own queue", true, "sqs:CreateQueue sqs:DeleteQueue sqs:TagQueue", sqs + "acme-dev-jobs", own},
			{"receive from it", false, "sqs:ReceiveMessage", sqs + "acme-dev-jobs", own},
			{"another project's queue with a like name", false, "sqs:SendMessage sqs:TagQueue", sqs + "acme-dev-x-jobs", other},
			{"another environment's", false, "sqs:DeleteQueue", sqs + "acme-prod-jobs", sibling},
			{"an untagged queue", false, "sqs:TagQueue sqs:DeleteQueue", sqs + "acme-dev-jobs", none},
			{"a rule", true, "events:PutRule events:PutTargets", rule + "acme-dev-nightly", own},
			{"another's untagged rule, with tags in the request", false, "events:PutRule", rule + "payroll", own},
			{"its API", true, "apigateway:POST apigateway:PATCH apigateway:DELETE", api + "/apis/abc", own},
			{"another's API", false, "apigateway:POST apigateway:PATCH apigateway:DELETE", api + "/apis/abc/routes", other},
			{"a tagged stage on any API", false, "apigateway:POST", api + "/apis/abc/stages", taggedStage},
			{"another service", false, "kinesis:CreateStream", "arn:aws:kinesis:us-east-1:111111111111:stream/acme-dev-x", own},
			{"its own policy", false, "iam:CreatePolicyVersion iam:DeletePolicy iam:DetachRolePolicy iam:SetDefaultPolicyVersion", policyARN + "acme-dev-rdk-bootstrap-Permissions-ABC", own},
		}},
		{apiGrant + openGrant, []policyCase{
			{"a tagged stage, opened", true, "apigateway:POST", api + "/apis/abc/stages", taggedStage},
			{"change another's API still", false, "apigateway:PATCH", api + "/apis/abc", other},
		}},
		{wideSSM, []policyCase{
			{"a parameter of its own", true, "ssm:PutParameter", "arn:aws:ssm:us-east-1:111111111111:parameter/x", own},
			{"another project's", false, "ssm:PutParameter", "arn:aws:ssm:us-east-1:111111111111:parameter/x", other},
		}},
		// With every service that rdk takes, whatever it is, rdk's own things stay as they are.
		{"  - {Effect: Allow, Action: [\"s3:*\", \"lambda:*\", \"sqs:*\", \"iam:CreateServiceLinkedRole\", \"iam:AddRoleToInstanceProfile\"], Resource: \"*\", without_tags: A reason that is long enough}\n", []policyCase{
			{"another project's function and bucket", true, "lambda:UpdateFunctionCode s3:PutObject", "arn:aws:s3:::other", other},
			{"the state bucket's settings", false, "s3:PutBucketPolicy s3:DeleteBucket s3:PutBucketVersioning", stateARN, none},
			{"receiving", false, "sqs:ReceiveMessage", sqs + "x", none},
			{"take the project's tags off", false, "s3:TagResource", "arn:aws:s3:::other", keys{"aws:RequestTag/rdk:project": {"acme-dev"}, "aws:TagKeys": {"rdk:project"}}},
			{"a role outside the path", false, "iam:PassRole iam:CreateRole iam:AttachRolePolicy", "arn:aws:iam::111111111111:role/admin", none},
		}},
	} {
		policy := policyOf(t, c.statements)
		b, err := perm.Document(policy.Statements(), inDev.Fill)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct{ Statement []map[string]any }
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		all := append(applyStatements(t, byDefault(t, "acme", "dev")), doc.Statement...)
		for _, pc := range c.cases {
			for _, r := range pc.requests() {
				allow, deny := verdict(t, all, r)
				if (allow && !deny) != pc.allowed {
					t.Errorf("%s: %s is allowed %v, denied %v", pc.name, r.action, allow, deny)
				}
			}
		}
	}
}

// The person who approves sees the whole of each statement, the widest first.
func TestTheApprovalsText(t *testing.T) {
	t.Parallel()
	doc, err := permissionsJSON(policyOf(t, queueGrant, apiGrant, openGrant, topicGrant, "  - {Effect: Allow, Action: \"kms:*\", Resource: \"*\"}\n",
		"  - {Effect: Allow, Action: [\"ssm:Put*\"], Resource: \"arn:aws:ssm:*:*:parameter/${prefix}-*\"}\n",
		"  - {Effect: Allow, Action: \"ecs:RunTask\", Resource: \"arn:aws:ecs:${region}:${account}:task-definition/${prefix}-*\"}\n",
		"  - {Effect: Allow, Action: \"cloudwatch:PutMetricAlarm\", Resource: \"arn:aws:cloudwatch:${region}:${account}:alarm:${prefix}-*\", without_tags: New ones have no tags}\n"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	last := -1
	for _, g := range doc.Grants {
		at := slices.Index(groups, g.Group)
		if at < last {
			t.Error("the groups are out of order")
		}
		last = at
		got = append(got, g.Group+" | "+g.Label+" | "+strings.Join(g.Lines, " | "))
	}
	all := strings.Join(got, "\n")
	for _, want := range []string{
		"PAST THIS PROJECT | Apigateway228e8490 | apigateway:POST   (NOT tried by rdk) | on arn:aws:apigateway:*::/apis/*/stages | lets a stage be added to any HTTP API in this account, another project's included | NOT LIMITED TO THIS PROJECT | for jobs: \"The API needs its own throttling\"",
		"PAST THIS PROJECT | Kms", "kms:*   (NOT tried by rdk) | on * | may reach past this project: rdk has not tried whether the tags hold this | for jobs",
		"sns:Subscribe   (NOT tried by rdk) | on arn:aws:sns:${region}:${account}:alerts | only if StringLike \"sns:Endpoint\" = \"arn:aws:sqs:${region}:${account}:${prefix}-*\" | NOT LIMITED TO THIS PROJECT | for jobs (Subscribe): \"Another team owns the topic\"",
		"THIS PROJECT'S TAGS | Apigatewaybfd7ccb2 | apigateway:*   (tried by rdk)",
		"THIS PROJECT'S TAGS AND NAMES | Sqs25df322b | sqs:*   (tried by rdk) | on arn:aws:sqs:*:*:${prefix}-* | for jobs",
		"| on arn:aws:ssm:*:*:parameter/${prefix}-* | may reach past this project: rdk has not tried whether the tags hold this | the name may be no limit after a * for the region or account",
		"PAST THIS PROJECT | Ecs", "ecs:RunTask   (NOT tried by rdk) | on arn:aws:ecs:${region}:${account}:task-definition/${prefix}-* | may reach past this project: rdk has not tried whether the tags hold this | for jobs",
		"PAST THIS PROJECT | Cloudwatch", "alarm:${prefix}-* | may reach past this project: its tags are not required, and another project's names can fit too | for jobs",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in\n%s", want, all)
		}
	}
	const about = "Where an entry says NOT LIMITED TO THIS PROJECT, or that it may reach past this project: anyone who can merge here may be able to use it on other projects' things in this account, without asking you again. If it can run code, change code or give credentials, they may get the rights of anything else in the account, an administrator's included. If it can set tags, they can mark other projects' things as this project's, and then every other line here reaches those too."
	if doc.About[groups[0]] != about || len(doc.About) != 1 || strings.Contains(all, "nyone who can merge") {
		t.Errorf("above the groups: %q", doc.About)
	}
	if added := strings.Join(doc.Added, "\n"); !strings.Contains(added, "ApiTags: ") || !strings.Contains(added, "KeepPermissions: ") || !strings.Contains(added, "PassOwnRoles: ") {
		t.Errorf("what rdk adds is %s", added)
	}
}

func TestManyIDsTakeSeveralOutputs(t *testing.T) {
	t.Parallel()
	var ids []string
	for i := range 40 {
		ids = append(ids, "Dynamodb"+strings.Repeat(string(rune('a'+i%6)), 64))
	}
	out := outputs(ids)
	if strings.Join(out, " ") != strings.Join(ids, " ") || len(out) < 2 {
		t.Errorf("%d outputs lose ids", len(out))
	}
	for _, o := range out {
		if len(o) > maxOutput {
			t.Errorf("an output has %d characters", len(o))
		}
	}
}

func TestALongStackNameWithPermissionsIsRefused(t *testing.T) {
	t.Parallel()
	spec := withPermissions(t, queueGrant)
	spec.Environments = slices.Clone(spec.Environments)
	spec.Environments[0].Stack = strings.Repeat("s", 91)
	if _, err := check(spec); err == nil {
		t.Error("a policy whose name could be cut is accepted")
	}
	spec.Permissions = perm.Policy{}
	if _, err := check(spec); err != nil {
		t.Error(err)
	}
}

func TestCfnLintWithPermissions(t *testing.T) {
	t.Parallel()
	lint, err := exec.LookPath("cfn-lint")
	if err != nil {
		t.Skip("cfn-lint is not installed")
	}
	text, err := RolesTemplate(policyOf(t, queueGrant, scheduleGrant, apiGrant, topicGrant, parameterGrant, layerGrant))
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

func TestTheReadmeHasThePermissions(t *testing.T) {
	t.Parallel()
	const plain = "What this repository's own Terraform may do"
	if strings.Contains(file(t, render(t, sample()), "workloads-dev/README.md"), plain) {
		t.Error("the section is there without permissions")
	}
	spec := withPermissions(t, queueGrant, "  - {Effect: Allow, Action: \"sns:Publish\", Resource: \"*\", without_tags: \"``` <b>x</b> [y](z) ```\"}\n")
	text := file(t, render(t, spec), "workloads-dev/README.md")
	for _, want := range []string{plain, "REACHES, OR MAY REACH, PAST THIS PROJECT\n  Where an entry says NOT LIMITED TO THIS PROJECT, or that", "      for jobs: \"``` <b>x</b> [y](z) ```\"\n", `"Sid": "Sqs25df322b"`, "KeepPermissions: "} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q", want)
		}
	}
	// bootstrap.sh does every environment of the account, here dev and stage, so it must
	// wait for the last of them whenever something is taken away.
	flat := strings.Join(strings.Fields(text), " ")
	for from, to := range map[string]string{
		"### To remove one": "### To add and remove", "### To add and remove": "### If something cannot be destroyed",
		"### If something cannot be destroyed": "If one was,", "If one was,": "### Two branches",
	} {
		_, part, _ := strings.Cut(flat, from)
		part, _, found := strings.Cut(part, to)
		if last := strings.LastIndex(part, "main branch"); !found || last < 0 || !strings.Contains(part[:last], "every environment in this account") {
			t.Errorf("%s does not wait for every environment in this account:\n%s", from, part)
		}
	}
	const only = "  Every other service is refused. Whatever"
	if strings.Contains(text, only) || !strings.Contains(file(t, render(t, sample()), "workloads-dev/README.md"), only) {
		t.Error("the README is wrong about what other services the role may use")
	}
	fences := 0
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fences++
		}
	}
	if fences%2 != 0 {
		t.Error("a reason closes a fence")
	}
}

// A module may give the environment's own roles to any service, and only where something
// has been approved: then an apply waits for the roles with it. No other role, ever.
func TestWhoMayPassRoles(t *testing.T) {
	t.Parallel()
	to := func(service string) keys { return keys{"iam:PassedToService": {service + ".amazonaws.com"}} }
	for name, c := range map[string]struct {
		policy perm.Policy
		any    bool
	}{
		"nothing asked":   {perm.Policy{}, false},
		"only access":     {withAccess(t, perm.Policy{}, publish), false},
		"with permission": {policyOf(t, queueGrant), true},
	} {
		text, err := RolesTemplate(c.policy)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(text), "iam:PassedToService") == c.any {
			t.Errorf("%s: the condition is there: %v", name, !c.any)
		}
		statements := roleStatements(t, parseYAML(t, string(text)), "ApplyRole", byDefault(t, "acme", "dev"))
		for _, pc := range []policyCase{
			{"to Lambda", true, "iam:PassRole", ownRole + "acme-dev-api", to("lambda")},
			{"to EventBridge", true, "iam:PassRole", ownRole + "acme-dev-api", to("events")},
			{"to its Scheduler", true, "iam:PassRole", ownRole + "acme-dev-api", to("scheduler")},
			{"to Step Functions", true, "iam:PassRole", ownRole + "acme-dev-api", to("states")},
			{"to another service", c.any, "iam:PassRole", ownRole + "acme-dev-api", to("glue")},
			{"another environment's", false, "iam:PassRole", strings.Replace(ownRole, "/dev/", "/prod/", 1) + "acme-prod-api", to("glue")},
			{"someone else's", false, "iam:PassRole", "arn:aws:iam::111111111111:role/admin", to("glue")},
			{"its own", false, "iam:PassRole", "arn:aws:iam::111111111111:role/acme-dev-rdk-apply", to("glue")},
		} {
			for _, r := range pc.requests() {
				if allow, deny := verdict(t, statements, r); (allow && !deny) != pc.allowed {
					t.Errorf("%s, %s: allowed %v, denied %v", name, pc.name, allow, deny)
				}
			}
		}
	}
}
