package perm

import (
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// bothFields is the codes of the errors that an item gets in permissions and in access.
func bothFields(t *testing.T, item string) map[string][]string {
	t.Helper()
	_, p := parse(t, list(item))
	_, a := accessOf(t, item)
	inPermissions, _ := split(p)
	inAccess, _ := split(a)
	return map[string][]string{"permissions": inPermissions, "access": inAccess}
}

// The direct ways round the approval stay closed, however they are written and with a
// reason or without.
func TestWhatStaysRefused(t *testing.T) {
	const reason = "without_tags: a reason that is long enough"
	check := func(action string, fields ...string) {
		t.Helper()
		for _, more := range [][]string{nil, {reason}} {
			for in, errs := range bothFields(t, allow(`"`+action+`"`, `"*"`, more...)) {
				if want := slices.Contains(fields, in); slices.Contains(errs, diag.CodePermissionRefused) != want {
					t.Errorf("%s in %s with %v: %v, want refused: %v", action, in, more, errs, want)
				}
			}
		}
	}
	for _, a := range []string{
		"*", "*:*", "i*:*", "I?M:CreateRole", "?am:*", "s*:*", "cloud*:UpdateStack", "**:PassRole",
		"iam:*", "IAM:PassRole", "iam:passrole", "Iam:Create*", "iam:*Role", "iam:?assRole", "iam:CreatePolicyVersion", "iam:*InstanceProfile", "iam:*ServiceLinkedRole", "iam:CreateServiceLinkedRole*", "iam:CreateServiceSpecificCredential", "iam:GetRole*?x*Pass", "iam:G*", "iam:*Get",
		"cloudformation:*", "CloudFormation:UpdateStack", "cloudformation:CreateResource", "cloudformation:?pdateStack",
		"sso:*", "SSO:CreatePermissionSet", "sso-directory:*", "identitystore:Create*", "IdentityStore:CreateGroupMembership",
	} {
		if strings.HasPrefix(a, "iam:Get") {
			check(a, "permissions")
			continue
		}
		check(a, "permissions", "access")
	}
	for _, a := range []string{"sts:AssumeRole", "STS:*", "sts:Get*"} {
		check(a, "permissions")
	}
	// What only reads, for access.
	for _, a := range []string{"iam:GetRole", "iam:List*", "cloudformation:Describe*"} {
		check(a, "permissions")
	}
	// One refused action refuses the statement.
	for in, errs := range bothFields(t, allow(`["sqs:*", "IAM:*"]`, `"*"`, reason)) {
		if !slices.Contains(errs, diag.CodePermissionRefused) {
			t.Errorf("among others, in %s: %v", in, errs)
		}
	}
	for _, key := range []string{"NotAction", "NotResource", "notaction", "NOTRESOURCE"} {
		for in, errs := range bothFields(t, allow("sqs:SendMessage", `"*"`, reason, key+`: "iam:*"`)) {
			if len(errs) == 0 {
				t.Errorf("%s is allowed in %s", key, in)
			}
		}
	}
}

// With a reason, whatever is not one of those may be asked for: rdk has no list of what
// AWS's services do.
func TestAReasonOpensTheRest(t *testing.T) {
	const reason = "without_tags: a reason that is long enough"
	for _, a := range []string{
		"s3:*", "lambda:*", "lambda:UpdateFunctionCode", "ec2:*", "ec2:CreateTags", "ecs:RunTask", "ssm:SendCommand", "ssm:Put*", "sqs:ReceiveMessage",
		"eks-auth:AssumeRoleForPodIdentity", "codebuild:UpdateProject", "cognito-idp:UpdateUserPool", "apigateway:*", "apigateway:PATCH", "events:*", "kms:PutKeyPolicy",
		"organizations:*", "servicecatalog:*", "rolesanywhere:*", "madeup-service:DoAnything",
		"iam:CreateServiceLinkedRole", "IAM:createInstanceProfile", "iam:AddRoleToInstanceProfile", "iam:RemoveRoleFromInstanceProfile", "iam:DeleteInstanceProfile", "iam:TagInstanceProfile", "iam:UntagInstanceProfile",
	} {
		for in, errs := range bothFields(t, allow(`"`+a+`"`, `"*"`, reason)) {
			if len(errs) > 0 {
				t.Errorf("%s in %s: %v", a, in, errs)
			}
		}
		g := build(t, allow(`"`+a+`"`, `"*"`, reason)).Grants[0]
		if g.Limit != Unlimited || g.Tried || !g.Reaches() {
			t.Errorf("%s is shown as %v, tried %v", a, g.Limit, g.Tried)
		}
	}
	// Without a reason, the tags are added to anything too.
	for _, a := range []string{"s3:*", "ecs:RunTask", "ssm:SendCommand", "events:*", "apigateway:POST"} {
		for in, errs := range bothFields(t, allow(`"`+a+`"`, `"*"`)) {
			if len(errs) > 0 {
				t.Errorf("%s in %s: %v", a, in, errs)
			}
		}
	}
}

// A line approved when NoCode took things out of it allows more now, so it must be
// approved again. What access allows is the same, and its ids must be too: bootstrap.sh
// would stop at every deployed role that has an old one.
func TestAnApprovedLineIsApprovedAgain(t *testing.T) {
	const before = "Ssm82723b8bb19a5dae82eefa8c9a2ebe09879f950918c9d59d042fb0464ad5bb8a"
	// Parse refuses it now, for the parameters that it reads. The id is of the text.
	p, err := Build([]Declared{{"jobs", "jobs.yaml", goodAccess(t, allow(`"ssm:*"`, `"*"`))}})
	if err != nil {
		t.Fatal(err)
	}
	if id := p.IDs()[0]; id == before || !strings.HasPrefix(id, "Ssm") {
		t.Errorf("ssm:* has the id %s, as when rdk took commands out of it", id)
	}
	for _, s := range p.Statements() {
		if s.Deny && s.Sid != "KeepPermissions" {
			t.Errorf("%s takes something out of what was approved", s.Sid)
		}
	}
	const boundary = "AccessSnsb3f7565993b3691f53b89162588d8eaacb88d69cef4eeb322784eeb3e19a5cc1"
	if id := buildAccess(t, access(t, "x", allow("sns:Publish", byOutput))).IDs()[0]; id != boundary {
		t.Errorf("an entry of access has the id %s, and had %s", id, boundary)
	}
}

// A new stage is judged by its own tags, for a function that makes one as for the
// deployment. So the boundary has the same denials, by the same rule.
func TestStagesAreDeniedInTheBoundary(t *testing.T) {
	const reason = "without_tags: a reason that is long enough"
	denied := func(items ...string) string {
		var sids []string
		for _, o := range buildAccess(t, access(t, "x", items...)).Statements() {
			if text, err := o.JSON(acme.Fill); o.Deny && (err != nil || o.Grant != nil || !strings.Contains(string(text), `"Condition":{"Null":{"aws:RequestTag/rdk:project":"false"}}`)) {
				t.Errorf("%s, %v", text, err)
			} else if o.Deny {
				sids = append(sids, o.Sid)
			}
		}
		return strings.Join(sids, " ")
	}
	for item, want := range map[string]string{
		allow("apigateway:POST", `"arn:aws:apigateway:*::/apis/*"`):                                 "NoTaggedStages",
		allow(`"APIGateway:*"`, `"*"`):                                                              "NoTaggedStages NoTaggedRestStages",
		allow("apigateway:POST", byOutput):                                                          "NoTaggedStages NoTaggedRestStages",
		allow("apigateway:POST", `"arn:aws:apigateway:*::/apis/*/stages"`, reason):                  "",
		allow("apigateway:GET", `"*"`):                                                              "",
		allow("apigateway:POST", `"*"`, reason, `Condition: {Bool: {"aws:SecureTransport": true}}`): "NoTaggedStages NoTaggedRestStages",
	} {
		if got := denied(item); got != want {
			t.Errorf("%s\nis denied by %q, want %q", item, got, want)
		}
	}
	// What opens them for one opens them for all.
	if got := denied(allow(`"apigateway:*"`, `"*"`), allow("apigateway:POST", `"arn:aws:apigateway:*::/apis/*/stages"`, reason)); got != "NoTaggedRestStages" {
		t.Errorf("beside the statement that opens them: %q", got)
	}
}

// Stages are opened by a statement with a reason that can make one, and by nothing else.
func TestWhatOpensStages(t *testing.T) {
	const reason = "without_tags: a reason that is long enough"
	denied := func(items ...string) bool {
		return slices.ContainsFunc(build(t, items...).Statements(), func(o Out) bool { return o.Sid == "NoTaggedStages" })
	}
	for name, c := range map[string]struct {
		item  string
		opens bool
	}{
		"its path":               {open, true},
		"the action another way": {allow(`"APIGateway:P*"`, `"arn:aws:apigateway:*::/apis/*/stages"`, reason), true},
		"everything":             {allow(`"apigateway:*"`, `"*"`, reason), true},
		"one API's":              {allow("apigateway:POST", `"arn:aws:apigateway:*::/apis/abc/stages"`, reason), true},
		"no reason":              {allow("apigateway:POST", `"arn:aws:apigateway:*::/apis/*/stages"`), false},
		"another action":         {allow("apigateway:PATCH", `"*"`, reason), false},
		"another sort of API":    {allow("apigateway:POST", `"arn:aws:apigateway:*::/restapis/*/stages"`, reason), false},
		// The denial cannot go for some calls only, and the approver was shown a limit.
		"a condition": {open + "\nCondition: {Bool: {\"aws:SecureTransport\": true}}", false},
	} {
		if got := !denied(api, c.item); got != c.opens {
			t.Errorf("%s: open %v", name, got)
		}
	}
}
