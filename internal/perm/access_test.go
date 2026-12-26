package perm

import (
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

const statementsField = "access.publish.statements"

func accessOf(t *testing.T, items ...string) ([]Statement, []Problem) {
	t.Helper()
	n, _, err := FromYAML([]byte(list(items...)), Field)
	if err != nil {
		t.Fatal(err)
	}
	s, problems := ParseAccess(n, statementsField)
	for _, p := range problems {
		if !diag.Known(p.Code) || p.Summary == "" || p.Hint == "" || !strings.HasPrefix(p.Field, statementsField) || strings.Contains(p.Summary+p.Hint, "deploy role") {
			t.Errorf("a problem lacks something, or speaks of the deploy role: %+v", p)
		}
	}
	return s, problems
}

func goodAccess(t *testing.T, items ...string) []Statement {
	t.Helper()
	s, problems := accessOf(t, items...)
	if errs, _ := split(problems); len(errs) > 0 {
		t.Fatalf("refused: %+v\n%s", problems, list(items...))
	}
	return s
}

func allow(action, resource string, more ...string) string {
	return strings.Join(append([]string{"Effect: Allow", "Action: " + action, "Resource: " + resource}, more...), "\n")
}

const byOutput = `"${outputs.topic_arn}"`

func TestWhatAccessTakes(t *testing.T) {
	reason := "without_tags: a reason that is long enough"
	for name, item := range map[string]string{
		"an output":                allow("sns:Publish", byOutput),
		"an output with an ending": allow("dynamodb:Query", `["${outputs.table_arn}", "${outputs.table_arn}/index/*"]`),
		"wildcards, with tags":     allow(`"sns:*"`, byOutput),
		"an ARN by hand":           allow("sns:Publish", `"arn:aws:sns:${region}:${account}:${prefix}-news"`),
		"a condition":              allow("sns:Publish", byOutput, `Condition: {StringEquals: {"aws:RequestedRegion": "${region}"}}`),
		"a model":                  allow("bedrock:InvokeModel", `"arn:aws:bedrock:*::foundation-model/x"`, reason),
		"anything, with a reason":  allow("ses:SendEmail", `"*"`, reason),
		"receiving messages":       allow("sqs:ReceiveMessage", byOutput),
		"objects":                  allow("s3:GetObject", `"${outputs.bucket_arn}/*"`),
		"calling a function":       allow("lambda:InvokeFunction", byOutput),
		"code, with a reason":      allow("lambda:UpdateFunctionCode", `"arn:aws:lambda:*:*:function:x"`, reason),
		"starting something":       allow("states:StartExecution", byOutput),
		"credentials":              allow("cognito-identity:GetCredentialsForIdentity", `"*"`, reason),
		"another role":             allow("sts:AssumeRole", `"arn:aws:iam::111122223333:role/x"`, reason),
		"reading IAM":              allow("[iam:GetRole, iam:List*, cloudformation:DescribeStacks]", `"*"`),
		"sending an event":         allow("events:PutEvents", byOutput),
		"reading an API":           allow("apigateway:GET", `"arn:aws:apigateway:*::/apis/*"`),
	} {
		t.Run(name, func(t *testing.T) { goodAccess(t, item) })
	}
}

func TestWhatAccessRefuses(t *testing.T) {
	const refused, bad, ph = diag.CodePermissionRefused, diag.CodePermissionBadStatement, diag.CodePermissionBadPlaceholder
	reason := "without_tags: a reason that is long enough"
	for name, c := range map[string]struct{ item, code, says string }{
		"making a role":            {allow("iam:CreateRole", `"*"`), refused, "without the boundary"},
		"passing a role":           {allow("iam:PassRole", byOutput), refused, "without the boundary"},
		"all of IAM":               {allow(`"iam:*"`, `"*"`), refused, "without the boundary"},
		"some of IAM":              {allow(`"iam:?et*"`, `"*"`), refused, "without the boundary"},
		"stacks":                   {allow("cloudformation:UpdateStack", `"*"`), refused, "rdk's own"},
		"people's access":          {allow("sso:CreateAccountAssignment", `"*"`), refused, "give it to people"},
		"Deny":                     {"Effect: Deny\nAction: sns:Publish\nResource: " + byOutput, bad, "narrower"},
		"NotAction":                {"Effect: Allow\nNotAction: sns:Publish\nResource: " + byOutput, bad, "NotAction"},
		"an output with a reason":  {allow("sns:Publish", byOutput, reason), ph, "could not see what it stands for"},
		"an output in a condition": {allow("sns:Publish", byOutput, `Condition: {ArnLike: {"aws:SourceArn": "${outputs.x}"}}`), ph, "could not see what it stands for"},
		"an output in the middle":  {allow("sns:Publish", `"arn:aws:sns:*:*:${outputs.name}"`), ph, "at the start"},
		"two outputs":              {allow("sns:Publish", `"${outputs.a}${outputs.b}"`), ph, "at the start"},
		"not an output's name":     {allow("sns:Publish", `"${outputs.Topic-Arn}"`), ph, "not a placeholder"},
		"a hidden character":       {allow("sns:Publish", "\"${outputs.topic_arn}\u200b\""), bad, "invisible"},
		"an ending with a space":   {allow("sns:Publish", `"${outputs.topic_arn} x"`), diag.CodePermissionBadResource, "space"},
	} {
		t.Run(name, func(t *testing.T) {
			_, problems := accessOf(t, c.item)
			if !slices.ContainsFunc(problems, func(p Problem) bool {
				return p.Code == c.code && strings.Contains(p.Summary+" "+p.Hint, c.says)
			}) {
				t.Errorf("want %s saying %q, got %+v", c.code, c.says, problems)
			}
		})
	}
	if _, problems := ParseAccess(Node{Kind: List}, statementsField); len(problems) != 1 || !strings.Contains(problems[0].Summary, statementsField) {
		t.Errorf("an empty list: %+v", problems)
	}
}

// What a definition's outputs are is not known here, so the caller asks.
func TestTheOutputsThatAccessNames(t *testing.T) {
	s := goodAccess(t, allow("sns:Publish", byOutput), allow("dynamodb:Query", `["${outputs.table_arn}/index/*", "arn:aws:dynamodb:*:*:table/${prefix}-x", "${outputs.table_arn}"]`))
	var got []string
	for _, u := range Outputs(s) {
		got = append(got, u.Field+" "+u.Name)
	}
	if want := []string{statementsField + "[0].Resource topic_arn", statementsField + "[1].Resource table_arn"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func access(t *testing.T, name string, items ...string) Profile {
	t.Helper()
	return Profile{Definition: "news", File: "news.yaml", Name: name, Description: "Announce something", Statements: goodAccess(t, items...)}
}

func buildAccess(t *testing.T, profiles ...Profile) Access {
	t.Helper()
	a, err := BuildAccess(profiles)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestTheBoundarysStatement(t *testing.T) {
	a := buildAccess(t, access(t, "publish", allow("sns:Publish", byOutput)))
	if len(a.Grants) != 1 || !strings.HasPrefix(a.Grants[0].ID, "AccessSns") || len(a.Grants[0].ID) != len("AccessSns")+digest {
		t.Fatalf("%+v", a.Grants)
	}
	doc, err := Document(a.Statements(), acme.Fill)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"Version":"2012-10-17","Statement":[{"Sid":"` + Short(a.Grants[0].ID) + `","Effect":"Allow","Action":"sns:Publish","Resource":"*","Condition":{"StringEquals":{"aws:ResourceTag/rdk:project":"acme","aws:ResourceTag/rdk:environment":"dev"}}}]}`
	if string(doc) != want {
		t.Errorf("got  %s\nwant %s", doc, want)
	}
	if !buildAccess(t).Empty() || a.Empty() {
		t.Error("Empty is wrong")
	}
}

// An action more in a profile is an entry more and takes none away, and names of
// things in the repository are nobody's business but the repository's.
func TestAnEntryIsOneAction(t *testing.T) {
	ids := func(p ...Profile) []string { return buildAccess(t, p...).IDs() }
	one := ids(access(t, "publish", allow("sns:Publish", byOutput)))
	two := ids(access(t, "publish", allow("[sns:GetTopicAttributes, sns:Publish]", byOutput)))
	if len(one) != 1 || len(two) != 2 || !slices.Contains(two, one[0]) {
		t.Errorf("one %v, two %v", one, two)
	}
	renamed := access(t, "send", allow("sns:publish", `"${outputs.other}/x"`))
	renamed.Definition, renamed.Description = "alerts", "Something else"
	if got := ids(renamed); !slices.Equal(got, one) {
		t.Errorf("a rename has another id: %v, %v", got, one)
	}
	if got := ids(access(t, "publish", allow("sns:Publish", `"*"`))); !slices.Equal(got, one) {
		t.Errorf("the same limit has another id: %v, %v", got, one)
	}
	for name, item := range map[string]string{
		"by hand":     allow("sns:Publish", `"arn:aws:sns:*:*:${prefix}-x"`),
		"a condition": allow("sns:Publish", byOutput, `Condition: {StringEquals: {"aws:RequestedRegion": eu-west-1}}`),
		"a reason":    allow("sns:Publish", `"*"`, "without_tags: a reason that is long enough"),
	} {
		if got := ids(access(t, "publish", item)); slices.Equal(got, one) {
			t.Errorf("%s has the same id", name)
		}
	}
	// `permissions` with the same statement is something else.
	if got := build(t, allow("sns:Publish", `"*"`)).IDs(); slices.Equal(got, one) {
		t.Error("an entry of the boundary and one of the deploy role have one id")
	}
	shared := buildAccess(t, access(t, "publish", allow("sns:Publish", byOutput)), access(t, "send", allow("sns:Publish", byOutput)))
	if len(shared.Grants) != 1 || len(shared.Grants[0].Askers) != 2 || shared.Grants[0].Askers[0].Profile != "publish" || shared.Grants[0].Askers[0].Description != "Announce something" {
		t.Errorf("%+v", shared.Grants)
	}
}

func TestEntriesThatDifferOnlyInTheActionAreOneStatement(t *testing.T) {
	a := buildAccess(t, access(t, "publish", allow("[sns:Publish, sns:GetTopicAttributes, sqs:SendMessage]", byOutput), allow("sns:Subscribe", `"arn:aws:sns:*:*:${prefix}-x"`)))
	out := a.Statements()
	if len(a.Grants) != 4 || len(out) != 2 {
		t.Fatalf("%d grants, %d statements", len(a.Grants), len(out))
	}
	var actions []string
	sids := map[string]bool{}
	for _, o := range out {
		actions = append(actions, o.Actions...)
		sids[o.Sid] = true
	}
	slices.Sort(actions)
	if !slices.Equal(actions, []string{"sns:GetTopicAttributes", "sns:Publish", "sns:Subscribe", "sqs:SendMessage"}) || len(sids) != 2 {
		t.Errorf("%v %v", actions, sids)
	}
}

// The function's own policy names the real things, and its Sids are the boundary's
// ids, by which bootstrap.sh finds who still needs an entry.
func TestTheConsumersPolicy(t *testing.T) {
	read := access(t, "read", allow("dynamodb:Query", `["${outputs.table_arn}", "${outputs.table_arn}/index/*"]`, `Condition: {StringEquals: {"aws:RequestedRegion": "${region}"}}`), allow("s3:GetObject", `"arn:aws:s3:::${prefix}-x/${aws:userid}"`))
	more := access(t, "more", allow("dynamodb:Query", `"${outputs.other_arn}"`, `Condition: {StringEquals: {"aws:RequestedRegion": "${region}"}}`))
	out, err := ConsumerPolicy(slices.Concat(read.Statements, more.Statements))
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 {
		t.Fatalf("%d statements: %+v", len(out), out)
	}
	ids := buildAccess(t, read, more).Grants
	for i, o := range out {
		if o.Sid != Short(ids[i].ID) || len(o.Actions) != 1 {
			t.Errorf("%+v is not of %s", o, ids[i].ID)
		}
	}
	doc, _ := Document(out, acme.Fill)
	for _, want := range []string{`"Resource":["${outputs.other_arn}","${outputs.table_arn}","${outputs.table_arn}/index/*"]`, `"Condition":{"StringEquals":{"aws:RequestedRegion":"ap-southeast-2"}}`, `"arn:aws:s3:::acme-dev-x/${aws:userid}"`} {
		if !strings.Contains(string(doc), want) {
			t.Errorf("no %s in %s", want, doc)
		}
	}
	if strings.Contains(string(doc), "ResourceTag") {
		t.Errorf("the tags belong in the boundary: %s", doc)
	}
}

// A function sends its ARN with every call that it makes, to any service. So this is how
// an entry is limited to functions, for one action or many. Nothing calls as the deploy
// role from inside a function, so in `permissions` it never fits.
func TestALimitToFunctions(t *testing.T) {
	const condition = `Condition: {ArnLike: {"lambda:SourceFunctionArn": "arn:${partition}:lambda:${region}:${account}:function:${prefix}-*"}}`
	for _, action := range []string{"sns:Publish", "[sns:Publish, dynamodb:PutItem, ssm:GetParameter]", `"sns:*"`} {
		s, problems := accessOf(t, allow(action, byOutput, condition))
		if len(problems) != 0 {
			t.Errorf("%s: %+v", action, problems)
		}
		a := buildAccess(t, Profile{Definition: "news", Name: "publish", Statements: s})
		doc, err := Document(a.Statements(), acme.Fill)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{`"lambda:SourceFunctionArn":"arn:aws:lambda:ap-southeast-2:`, `:function:acme-dev-*"`, `"aws:ResourceTag/rdk:project":"acme"`} {
			if !strings.Contains(string(doc), want) {
				t.Errorf("no %s in %s", want, doc)
			}
		}
	}
	n, _, err := FromYAML([]byte(list(allow("sns:Publish", `"arn:aws:sns:*:*:${prefix}-x"`, condition))), Field)
	if err != nil {
		t.Fatal(err)
	}
	if _, problems := Parse(n); !slices.ContainsFunc(problems, func(p Problem) bool { return p.Code == diag.CodePermissionServiceMismatch }) {
		t.Errorf("permissions says nothing: %+v", problems)
	}
}

// The tags were seen to hold in a boundary for four services.
func TestWhatIsTriedInTheBoundary(t *testing.T) {
	for item, want := range map[string]bool{
		allow("sns:Publish", byOutput): true, allow("dynamodb:Query", byOutput): true, allow("ssm:GetParameter", byOutput): true, allow(`"sqs:*"`, byOutput): true,
		allow("states:DescribeExecution", byOutput): false,
		allow("ssm:StartSession", byOutput):         false, // only parameters were tried
		allow(`"ssm:*"`, byOutput):                  false, allow(`"SSM:Get*parameter*"`, byOutput): true,
		allow("sns:Publish", `"*"`, "without_tags: a reason that is long enough"): false,
		// Tried for the deploy role, and not here.
		allow("events:PutRule", `"arn:aws:events:${region}:${account}:rule/${prefix}-job"`): false,
	} {
		if g := buildAccess(t, access(t, "x", item)).Grants[0]; g.Tried != want {
			t.Errorf("%s\ntried: %v", item, g.Tried)
		}
	}
}

// What stands in for a name is counted as long as the name can be.
func TestTheLengthIsForTheLongestNames(t *testing.T) {
	const arn = "arn:${partition}:sns:${region}:${account}:${prefix}-x"
	policy := goodAccess(t, allow("sns:Publish", "\""+arn+"\""))
	short, err := ConsumerPolicy(policy)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := Document(short, same)
	if err != nil {
		t.Fatal(err)
	}
	want := len(doc) - len(arn) + len("arn:aws-us-gov:sns::"+":-x") + 14 + 12 + 20 + 1 + 8
	if got, err := InlineSize(policy); err != nil || got != want {
		t.Errorf("%d, %v, want %d", got, err, want)
	}
}

// The length of a consumer's policy, with something for each output.
func TestTheLengthOfAConsumersPolicy(t *testing.T) {
	s := goodAccess(t, allow("sns:Publish", byOutput), allow("dynamodb:Query", `["${outputs.t}", "${outputs.t}/index/*"]`))
	policy, err := ConsumerPolicy(s)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := Document(policy, same)
	if err != nil {
		t.Fatal(err)
	}
	want := len(doc) - len("${outputs.topic_arn}") - 2*len("${outputs.t}") + 3*OutputLength
	if got, err := InlineSize(s); err != nil || got != want {
		t.Errorf("%d, %v, want %d", got, err, want)
	}
}
