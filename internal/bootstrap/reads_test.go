package bootstrap

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/perm"
)

const (
	parameterGrant = "  - Effect: Allow\n    Action: [\"ssm:GetParameter\", \"ssm:PutParameter\"]\n    Resource: \"arn:aws:ssm:${region}:${account}:parameter${parameter_path}settings/*\"\n"
	machineGrant   = "  - Effect: Allow\n    Action: [\"states:CreateStateMachine\", \"states:ValidateStateMachineDefinition\", \"ssm:GetDocument\", \"codebuild:CreateProject\"]\n    Resource: \"*\"\n    without_tags: a reason that is long enough\n"
	layerGrant     = "  - Effect: Allow\n    Action: \"lambda:PublishLayerVersion\"\n    Resource: \"arn:aws:lambda:${region}:${account}:layer:${prefix}-*\"\n"
)

// What both roles may read when definitions have permissions, by the template that they
// are deployed with.
func TestWhatPermissionsLetBothRolesRead(t *testing.T) {
	t.Parallel()
	const account = ":us-east-1:111111111111:"
	const param, queue = "arn:aws:ssm" + account + "parameter", "arn:aws:sqs" + account
	otherEnvironment := keys{"aws:ResourceTag/rdk:project": {"acme"}, "aws:ResourceTag/rdk:environment": {"prod"}}
	bySSM := keys{"kms:ViaService": {"ssm.us-east-1.amazonaws.com"}}
	type test struct {
		name       string
		statements []string
		cases      []policyCase
	}
	for _, c := range []test{
		{"a service", []string{queueGrant}, []policyCase{
			{"its own queue", true, "sqs:GetQueueAttributes sqs:ListQueueTags sqs:GetQueueUrl", queue + "acme-dev-jobs", ownTags},
			{"one with no tags", true, "sqs:GetQueueAttributes", queue + "x", nil},
			{"a list of all", true, "sqs:ListQueues", queue + "*", nil},
			{"another project's", false, "sqs:GetQueueAttributes", queue + "other-dev-jobs", otherTags},
			{"another environment's", false, "sqs:GetQueueAttributes", queue + "acme-prod-jobs", otherEnvironment},
			{"messages", false, "sqs:ReceiveMessage", queue + "acme-dev-jobs", ownTags},
			{"a service that none names", false, "events:DescribeRule", "arn:aws:events" + account + "rule/acme-dev-x", ownTags},
			{"parameters", false, "ssm:GetParameter ssm:GetParametersByPath ssm:ListTagsForResource", param + "/acme/dev/settings/a", ownTags},
			{"what is published", true, "ssm:GetParameter ssm:GetParametersByPath", param + "/published/dev/other/api/url", otherTags},
		}},
		{"user pools", []string{strings.ReplaceAll(queueGrant, "sqs", "cognito-idp")}, []policyCase{
			{"another service that logs people in to its pool", true, "cognito-idp:DescribeIdentityProvider", poolARN, ownTags},
			{"another project's pool, and its clients' secrets", false, "cognito-idp:DescribeUserPool cognito-idp:DescribeUserPoolClient cognito-idp:DescribeIdentityProvider", poolARN, otherTags},
			{"another environment's", false, "cognito-idp:DescribeUserPool cognito-idp:DescribeUserPoolClient cognito-idp:DescribeIdentityProvider", poolARN, otherEnvironment},
			{"users and tokens", false, "cognito-idp:ListUsers cognito-idp:AdminGetUser cognito-idp:ListUserPoolClientSecrets cognito-idp:GetTokensFromRefreshToken", poolARN, ownTags},
		}},
		{"a service held to names", []string{layerGrant}, []policyCase{
			{"its own layer", true, "lambda:GetLayerVersion", "arn:aws:lambda" + account + "layer:acme-dev-x", nil},
			{"another's layer", false, "lambda:GetLayerVersion", "arn:aws:lambda" + account + "layer:other", nil},
			{"another's function", false, "lambda:GetFunction lambda:GetFunctionConfiguration", fnARN + "other", nil},
			{"a call to its own", false, "lambda:InvokeFunction", fnARN + "acme-dev-x", ownTags},
		}},
		{"a path of parameters", []string{parameterGrant}, []policyCase{
			{"a parameter in it", true, "ssm:GetParameter ssm:ListTagsForResource", param + "/acme/dev/settings/a", ownTags},
			{"one that something else put there", true, "ssm:GetParameter", param + "/acme/dev/settings/b", nil},
			{"one with another project's tags", false, "ssm:GetParameter", param + "/acme/dev/settings/b", otherTags},
			{"one beside it", false, "ssm:GetParameter", param + "/acme/dev/other", ownTags},
			{"the other environment's", false, "ssm:GetParameter", param + "/acme/prod/settings/a", nil},
			{"another project's", false, "ssm:GetParameter", param + "/payroll/dev/settings/a", nil},
			{"one in another account", false, "ssm:GetParameter", "arn:aws:ssm:us-east-1:222222222222:parameter/acme/dev/settings/a", nil},
			{"the other ways to read it", false, "ssm:GetParameters ssm:GetParametersByPath ssm:GetParameterHistory", param + "/acme/dev/settings/a", ownTags},
			// The denial is another then, and leaves these out as well.
			{"what another project publishes", true, "ssm:GetParameter ssm:GetParametersByPath", param + "/published/dev/other/api/url", nil},
			{"what is published in another environment", false, "ssm:GetParameter ssm:GetParametersByPath", param + "/published/prod/other/api/url", nil},
			{"the history of what is published", false, "ssm:GetParameterHistory ssm:GetParameters", param + "/published/dev/other/api/url", nil},
			{"an encrypted one's key", false, "kms:Decrypt", "arn:aws:kms" + account + "key/k", bySSM},
			{"what there is", true, "ssm:DescribeParameters", "*", nil},
			{"what a command said, and a way in", false, "ssm:GetCommandInvocation ssm:ListCommandInvocations ssm:GetAccessToken", "*", ownTags},
			{"what no statement writes out", false, "ssm:GetDocument ssm:DescribeSessions ssm:ListCommands", "*", nil},
		}},
		{"all of Bedrock", []string{"  - Effect: Allow\n    Action: \"bedrock:*\"\n    Resource: \"arn:aws:bedrock:us-west-2:${account}:*\"\n"}, []policyCase{
			{"its settings", true, "bedrock:GetGuardrail", "arn:aws:bedrock" + account + "guardrail/g", ownTags},
			{"a model's answer", false, "bedrock:InvokeModel bedrock:InvokeModelWithResponseStream", profileARN, ownTags},
			{"the model behind it", false, "bedrock:InvokeModel bedrock:InvokeModelWithResponseStream", modelARN, keys{"bedrock:InferenceProfileArn": {profileARN}}},
		}},
		{"reads that a statement writes out", []string{machineGrant}, []policyCase{
			{"in a plan, which checks a machine", true, "states:ValidateStateMachineDefinition", "*", nil},
			{"a machine", true, "states:DescribeStateMachine states:ListTagsForResource", "arn:aws:states" + account + "stateMachine:acme-dev-x", ownTags},
			{"what went through it", false, "states:DescribeExecution states:GetExecutionHistory", "arn:aws:states" + account + "execution:acme-dev-x:1", ownTags},
			{"a document", true, "ssm:GetDocument", "arn:aws:ssm" + account + "document/acme-dev-x", ownTags},
			{"many at once", true, "codebuild:BatchGetProjects", "arn:aws:codebuild" + account + "project/acme-dev-x", ownTags},
		}},
	} {
		text, err := RolesTemplate(policyOf(t, c.statements...))
		if err != nil {
			t.Fatal(err)
		}
		doc := parseYAML(t, string(text))
		for _, role := range []string{"PlanRole", "ApplyRole"} {
			statements := roleStatements(t, doc, role, byDefault(t, "acme", "dev"))
			// All that every repository's roles are refused is refused still.
			for _, pc := range append(c.cases, readRefused()...) {
				for _, r := range pc.requests() {
					if allow, deny := verdict(t, statements, r); (allow && !deny) != pc.allowed {
						t.Errorf("%s, %s: %s: %s on %s: allowed %v, denied %v", c.name, role, pc.name, r.action, r.resource, allow, deny)
					}
				}
			}
		}
		// The denial is not only that nothing allows it: a resource's own policy may.
		for _, pc := range c.cases {
			for _, r := range pc.requests() {
				if !strings.HasPrefix(r.action, "ssm:GetParameter") {
					continue
				}
				if _, deny := verdict(t, readStatements(t, doc, byDefault(t, "acme", "dev")), r); deny == pc.allowed && r.key("aws:ResourceTag/rdk:project") == nil {
					t.Errorf("%s: %s: %s: denied %v", c.name, pc.name, r.action, deny)
				}
			}
		}
	}
}

// What rdk counts of its own is what the template has, with the longest names.
func TestTheReadPolicysSize(t *testing.T) {
	t.Parallel()
	l := perm.Longest
	measured := func(policy perm.Policy) int {
		text, err := RolesTemplate(policy)
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(at(t, parseYAML(t, string(text)), "Resources.ReadPolicy.Properties.PolicyDocument"))
		if err != nil {
			t.Fatal(err)
		}
		s := strings.NewReplacer("${Project}", l.Project, "${Environment}", l.Environment, "${AWS::AccountId}", l.Account, "${AWS::Region}", l.Region, "${AWS::Partition}", l.Partition,
			"${StateBucket}", strings.Repeat("b", 63), "${AWS::StackName}", l.Stack, "${ParameterPath}", l.ParameterPath,
			"${PublishedPath}", l.PublishedPath, "${ProjectPublishedPath}", l.PublishedPath,
			"${RolePath}", "/"+strings.Repeat("r", naming.MaxRolePathLength-2)+"/").Replace(string(b))
		if strings.Contains(s, "${") {
			t.Fatalf("not filled in: %s", s)
		}
		return utf8.RuneCountInString(s)
	}
	if got := measured(perm.Policy{}); got != ReadOwn {
		t.Errorf("rdk's own statements are %d characters, and ReadOwn is %d", got, ReadOwn)
	}
	for _, statements := range [][]string{{queueGrant}, {queueGrant, apiGrant, layerGrant}, {parameterGrant, scheduleGrant}} {
		policy := policyOf(t, statements...)
		if got, err := ReadSize(policy); err != nil || got != measured(policy) {
			t.Errorf("%d by ReadSize (%v), and %d by the template", got, err, measured(policy))
		}
	}
}

// The person who approves is told what any branch can then read.
func TestTheApprovalSaysWhatBothRolesRead(t *testing.T) {
	t.Parallel()
	spec := withPermissions(t, queueGrant, parameterGrant, layerGrant)
	files := render(t, spec)
	doc, err := permissionsJSON(spec.Permissions)
	if err != nil {
		t.Fatal(err)
	}
	added := strings.Join(doc.Added, "\n")
	readme := strings.ReplaceAll(file(t, files, "workloads-dev/README.md"), "\n"+foldMark, " ")
	for _, want := range []string{
		"ReadServices: Both roles, and so any branch, may make every BatchGet, Describe, Get and List call, on everything, in sqs; and read in ssm what a parameter needs, and the settings that a statement writes out a call for. That is settings, and whatever else those calls return that rdk does not deny. What has another project's or environment's tags is refused, where the service shows them to IAM.",
		"ReadNamed: Both roles, and so any branch, may make every BatchGet, Describe, Get and List call in lambda on what the statements name. That is settings, and whatever else those calls return that rdk does not deny.",
		"NeverReadContents: Neither role may make the calls of ssm that rdk knows to return what is stored, or a way in, whatever the statements say.",
		"NeverReadParameters: Any branch can read the plain (not encrypted) parameters in ${parameter_path}settings/*. Of the others, only what projects publish for each other can be read, and no encrypted one.",
	} {
		if !strings.Contains(added, want) {
			t.Errorf("permissions.json lacks %q:\n%s", want, added)
		}
		if !strings.Contains(readme, want) {
			t.Errorf("the README lacks %q", want)
		}
	}
	if !strings.Contains(string(doc.Reads), `"NotResource"`) || !strings.Contains(readme, `"Sid": "NeverReadParameters"`) {
		t.Error("the statements themselves are not shown")
	}
	if doc, err := permissionsJSON(withAccess(t, perm.Policy{}, publish)); err != nil || doc.Reads != nil || strings.Contains(strings.Join(doc.Added, " "), "oth roles") {
		t.Errorf("access alone adds reads: %v, %v", doc.Added, err)
	}
}
