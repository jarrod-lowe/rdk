package perm

import (
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

const parameters = "arn:aws:ssm:${region}:${account}:parameter${parameter_path}"

// A denial is made from what a statement with ssm:GetParameter names, so that may be
// nothing but a path of the environment's own. No reason opens more.
func TestWhichParametersMayBeRead(t *testing.T) {
	const reason = "without_tags: a reason that is long enough"
	for _, action := range []string{"ssm:GetParameter", `"ssm:*"`, `"SSM:get*"`, `"ssm:G?tParameter"`, `"ssm:*Parameter"`, `["ssm:PutParameter", "sqs:*", "ssm:GetParameter"]`} {
		for resource, ok := range map[string]bool{
			`"` + parameters + `settings/*"`: true,
			`"` + parameters + `*"`:          true,
			`"arn:${partition}:ssm:${region}:${account}:parameter${parameter_path}a"`:         true,
			`["` + parameters + `a/*", "` + parameters + `${project}/b"]`:                     true,
			`["` + parameters + `a/*", "arn:aws:ssm:${region}:${account}:parameter/other/*"]`: false,
			`"*"`: false,
			`"arn:aws:ssm:${region}:${account}:parameter/*"`:                           false,
			`"arn:aws:ssm:${region}:${account}:parameter*"`:                            false,
			`"arn:aws:ssm:${region}:${account}:parameter/${project}/${environment}/*"`: false,
			`"arn:aws:ssm:${region}:${account}:parameter/x${parameter_path}*"`:         false,
			`"arn:aws:ssm:${region}:${account}:*${parameter_path}*"`:                   false,
			`"arn:aws:ssm:*:${account}:parameter${parameter_path}*"`:                   false,
			`"arn:aws:ssm:${region}:*:parameter${parameter_path}*"`:                    false,
			`"arn:aws:ssm:us-east-1:${account}:parameter${parameter_path}*"`:           false,
			`"arn:aws:ssm:${region}:111122223333:parameter${parameter_path}*"`:         false,
			`"arn:aws:ssm:${region}:${account}:document/${prefix}-x"`:                  false,
			`"arn:aws:sqs:${region}:${account}:${prefix}-x"`:                           false,
			`"` + parameters + `${aws:PrincipalTag/x}/*"`:                              false,
			`"` + parameters + `${*}"`:                                                 false,
		} {
			for _, more := range []string{"", reason} {
				_, problems := parse(t, item(allow(action, resource, more)))
				errs, _ := split(problems)
				if ok && len(errs) > 0 || !ok && !slices.Contains(errs, diag.CodePermissionRefused) {
					t.Errorf("%s on %s (%s): %v", action, resource, more, errs)
				}
			}
		}
	}
	// What cannot read one is as before, and so is access, which the denial does not hold.
	for _, action := range []string{"ssm:PutParameter", "ssm:DescribeParameters", `"ssm:Put*"`, "ssm:GetParameters"} {
		good(t, item(allow(action, `"*"`)))
	}
	goodAccess(t, allow("ssm:GetParameter", `"arn:aws:ssm:*:*:parameter/shared/*"`))
	goodAccess(t, allow("ssm:GetParameter", `"`+parameters+`*"`))
}

func TestTheRefusalSaysHowToOpenAPath(t *testing.T) {
	_, problems := parse(t, item(allow(`"ssm:*"`, `"arn:aws:ssm:*:*:parameter/${prefix}/*"`)))
	if len(problems) != 1 || problems[0].Field != "permissions[0].Resource" || !strings.Contains(problems[0].Hint, parameters+"*") || !strings.Contains(problems[0].Hint, "written out") {
		t.Errorf("%+v", problems)
	}
}

// Both roles may read the settings of what a statement names, in as few statements as
// can be.
func TestWhatBothRolesMayReadBesides(t *testing.T) {
	const tags = `"Condition":{"StringEqualsIfExists":{"aws:ResourceTag/rdk:project":"acme","aws:ResourceTag/rdk:environment":"dev"}}`
	const profile = "Effect: Allow\nAction: \"iam:CreateInstanceProfile\"\nResource: \"arn:aws:iam::${account}:instance-profile/${prefix}-*\""
	const fn = "Effect: Allow\nAction: [\"lambda:*\", \"sqs:*\"]\nResource: [\"arn:aws:lambda:${region}:${account}:layer:${prefix}-*\", \"arn:aws:sqs:*:*:${prefix}-*\"]"
	const delivery = "Effect: Allow\nAction: \"logs:CreateLogDelivery\"\nResource: \"*\""
	const group = "Effect: Allow\nAction: \"logs:PutRetentionPolicy\"\nResource: \"arn:aws:logs:${region}:${account}:log-group:/aws/${prefix}\""
	const path = "Effect: Allow\nAction: [\"ssm:GetParameter\", \"ssm:PutParameter\"]\nResource: \"" + parameters + "settings/*\""
	const path2 = "Effect: Allow\nAction: \"ssm:*\"\nResource: [\"" + parameters + "a\", \"" + parameters + "settings/*\"]"
	const events = `"events:BatchGet*","events:Describe*","events:Get*","events:List*"`
	const sqs = `"sqs:BatchGet*","sqs:Describe*","sqs:Get*","sqs:List*"`
	const ssm = `"ssm:DescribeParameters","ssm:GetParameter","ssm:ListTagsForResource"`
	const never = `{"Sid":"NeverReadContents","Effect":"Deny","Action":[%s],"Resource":"*"}`
	const machine = "Effect: Allow\nAction: [\"states:Create*\", \"states:validatestatemachinedefinition\", \"ssm:GetDocument\", \"ssm:DescribeSessions\"]\nResource: \"*\"\nwithout_tags: a reason that is long enough"
	for name, c := range map[string]struct {
		items []string
		want  []string
	}{
		"one":  {[]string{queue}, []string{`{"Sid":"ReadServices","Effect":"Allow","Action":[` + sqs + `],"Resource":"*",` + tags + `}`}},
		"more": {[]string{queue, schedule, region}, []string{`{"Sid":"ReadServices","Effect":"Allow","Action":[` + events + `,` + sqs + `],"Resource":"*",` + tags + `}`}},
		"held to names": {[]string{fn, profile}, []string{
			`{"Sid":"ReadServices","Effect":"Allow","Action":[` + sqs + `],"Resource":"*",` + tags + `}`,
			`{"Sid":"ReadNamed","Effect":"Allow","Action":["iam:BatchGet*","iam:Describe*","iam:Get*","iam:List*","lambda:BatchGet*","lambda:Describe*","lambda:Get*","lambda:List*"],"Resource":["arn:aws:iam::111122223333:instance-profile/acme-dev-*","arn:aws:lambda:ap-southeast-2:111122223333:layer:acme-dev-*"],` + tags + `}`,
		}},
		"held to a name, and to none": {[]string{group, delivery}, []string{
			`{"Sid":"ReadServices","Effect":"Allow","Action":["logs:BatchGet*","logs:Describe*","logs:Get*","logs:List*"],"Resource":"*",` + tags + `}`,
		}},
		// Of what is written out, only what is known to read; and what returns contents is denied.
		"single ones": {[]string{machine}, []string{
			`{"Sid":"ReadServices","Effect":"Allow","Action":["ssm:DescribeParameters","ssm:GetDocument","ssm:GetParameter","ssm:ListTagsForResource","states:BatchGet*","states:Describe*","states:Get*","states:List*","states:ValidateStateMachineDefinition"],"Resource":"*",` + tags + `}`,
			strings.Replace(never, "%s", `"ssm:GetAccessToken","ssm:GetAutomationExecution","ssm:GetCommandInvocation","ssm:ListCommandInvocations","states:DescribeExecution","states:GetActivityTask","states:GetExecutionHistory","states:RevealSecrets"`, 1),
		}},
		"a path": {[]string{path}, []string{
			`{"Sid":"ReadServices","Effect":"Allow","Action":[` + ssm + `],"Resource":"*",` + tags + `}`,
			strings.Replace(never, "%s", `"ssm:GetAccessToken","ssm:GetAutomationExecution","ssm:GetCommandInvocation","ssm:ListCommandInvocations"`, 1),
			`{"Sid":"NeverReadParameters","Effect":"Deny","Action":"ssm:GetParameter","NotResource":["arn:aws:ssm:ap-southeast-2:111122223333:parameter/published/dev/*","arn:aws:ssm:ap-southeast-2:111122223333:parameter/acme/dev/settings/*"]}`,
		}},
		"two paths": {[]string{path, path2}, []string{
			`{"Sid":"ReadServices","Effect":"Allow","Action":[` + ssm + `],"Resource":"*",` + tags + `}`,
			strings.Replace(never, "%s", `"ssm:GetAccessToken","ssm:GetAutomationExecution","ssm:GetCommandInvocation","ssm:ListCommandInvocations"`, 1),
			`{"Sid":"NeverReadParameters","Effect":"Deny","Action":"ssm:GetParameter","NotResource":["arn:aws:ssm:ap-southeast-2:111122223333:parameter/published/dev/*","arn:aws:ssm:ap-southeast-2:111122223333:parameter/acme/dev/a","arn:aws:ssm:ap-southeast-2:111122223333:parameter/acme/dev/settings/*"]}`,
		}},
	} {
		p := build(t, c.items...)
		b, err := Document(p.Reads(), acme.Fill)
		if err != nil {
			t.Fatal(err)
		}
		if want := `{"Version":"2012-10-17","Statement":[` + strings.Join(c.want, ",") + "]}"; string(b) != want {
			t.Errorf("%s: got\n%s\nwant\n%s", name, b, want)
		}
		if got := strings.Contains(string(b), "NeverReadParameters"); got != p.OpensParameters() {
			t.Errorf("%s: OpensParameters is %v", name, !got)
		}
	}
	if got := (Policy{Access: buildAccess(t, access(t, "x", allow("ssm:GetParameter", byOutput)))}); len(got.Reads()) > 0 || got.OpensParameters() {
		t.Error("access gives the deploy roles something")
	}
}

func TestADenialOfAllButSomeInATemplate(t *testing.T) {
	p := build(t, allow("ssm:GetParameter", `"`+parameters+`x/*"`))
	out := p.Reads()
	text, err := out[len(out)-1].Template("  ")
	if err != nil {
		t.Fatal(err)
	}
	want := "  - Sid: \"NeverReadParameters\"\n    Effect: \"Deny\"\n    Action: \"ssm:GetParameter\"\n    NotResource:\n      - !Sub \"arn:${AWS::Partition}:ssm:${AWS::Region}:${AWS::AccountId}:parameter${PublishedPath}*\"\n      - !Sub \"arn:aws:ssm:${AWS::Region}:${AWS::AccountId}:parameter${ParameterPath}x/*\"\n"
	if text != want {
		t.Errorf("got\n%s\nwant\n%s", text, want)
	}
	if !strings.Contains(out[len(out)-1].Why, "${parameter_path}x/*.") {
		t.Error(out[len(out)-1].Why)
	}
}
