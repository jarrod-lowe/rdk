package perm

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// parse is the statements and problems of a definition's YAML.
func parse(t *testing.T, yaml string) ([]Statement, []Problem) {
	t.Helper()
	n, ok, err := FromYAML([]byte(yaml), Field)
	if err != nil || !ok {
		t.Fatalf("no permissions in the test's YAML (%v):\n%s", err, yaml)
	}
	s, problems := Parse(n)
	for _, p := range problems {
		if !diag.Known(p.Code) || p.Summary == "" || p.Hint == "" || !strings.HasPrefix(p.Field, Field) {
			t.Errorf("a problem lacks something: %+v", p)
		}
		if strings.ContainsAny(p.Summary+p.Hint, "\x1b\n\u202e") {
			t.Errorf("a problem shows a control character: %q", p.Summary)
		}
	}
	return s, problems
}

// item is one statement's lines as an item of the list.
func item(lines ...string) string {
	return "permissions:\n  - " + strings.Join(strings.Split(strings.Join(lines, "\n"), "\n"), "\n    ") + "\n"
}

func split(problems []Problem) (errs, warnings []string) {
	for _, p := range problems {
		if diag.IsWarning(p.Code) {
			warnings = append(warnings, p.Code)
		} else {
			errs = append(errs, p.Code)
		}
	}
	return errs, warnings
}

// good is a list with no errors.
func good(t *testing.T, yaml string) []Statement {
	t.Helper()
	s, problems := parse(t, yaml)
	if errs, _ := split(problems); len(errs) > 0 {
		t.Fatalf("refused: %+v\n%s", problems, yaml)
	}
	return s
}

const (
	queue    = "Effect: Allow\nAction: \"sqs:*\"\nResource: \"arn:aws:sqs:*:*:${prefix}-*\""
	schedule = "Effect: Allow\nAction: \"events:*\"\nResource: \"arn:aws:events:*:*:rule/${prefix}-*\""
	api      = "Effect: Allow\nAction: \"apigateway:*\"\nResource:\n  - \"arn:aws:apigateway:*::/apis\"\n  - \"arn:aws:apigateway:*::/apis/*\""
	open     = "Effect: Allow\nAction: \"apigateway:POST\"\nResource: \"arn:aws:apigateway:*::/apis/*/stages\"\nwithout_tags: The API needs its own throttling, so the module makes the stage"
	region   = queue + "\nCondition: { StringEquals: { \"aws:RequestedRegion\": \"ap-southeast-2\" } }"
	topic    = "Effect: Allow\nAction: \"sns:Subscribe\"\nResource: \"arn:aws:sns:${region}:${account}:platform-alerts\"\nCondition:\n  StringEquals:\n    \"sns:Protocol\": sqs\n  StringLike:\n    \"sns:Endpoint\": \"arn:aws:sqs:${region}:${account}:${prefix}-*\"\nwithout_tags: The platform team owns the alerts topic. We subscribe our queue to it"
	leave    = "Effect: Allow\nAction: \"sns:Unsubscribe\"\nResource: \"arn:aws:sns:${region}:${account}:platform-alerts\"\nwithout_tags: Removes our subscription. SNS has no condition to hold this to ours"
	logs     = "Effect: Allow\nAction:\n  - logs:CreateLogDelivery\n  - logs:GetLogDelivery\n  - logs:UpdateLogDelivery\n  - logs:DeleteLogDelivery\n  - logs:ListLogDeliveries\nResource: \"*\"\nwithout_tags: Access logs of the API. AWS has no resource to name for log delivery"
	why      = "\nwithout_tags: a reason that is long enough"
)

func list(items ...string) string {
	out := "permissions:\n"
	for _, i := range items {
		out += strings.TrimPrefix(item(i), "permissions:\n")
	}
	return out
}

func build(t *testing.T, items ...string) Policy {
	t.Helper()
	p, err := Build([]Declared{{"jobs", "jobs.yaml", good(t, list(items...))}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

var acme = Values{Project: "acme", Environment: "dev", Account: "111122223333", Region: "ap-southeast-2", Partition: "aws", Stack: "acme-dev-rdk-bootstrap"}

// The examples of the design, as the text in it.
func TestTheDesignsExamples(t *testing.T) {
	const tags = `"aws:ResourceTag/rdk:project":"acme","aws:ResourceTag/rdk:environment":"dev"`
	for _, c := range []struct {
		name  string
		items []string
		want  []string
		reach []bool
		limit []Limit
		tried []bool
	}{
		{"queue", []string{queue}, []string{
			`{"Sid":"Sqs2d5ea5c1","Effect":"Allow","Action":"sqs:*","Resource":"arn:aws:sqs:*:*:acme-dev-*","Condition":{"StringEquals":{` + tags + `}}}`,
		}, []bool{false}, []Limit{TagsAndNames}, []bool{true}},
		{"schedule", []string{schedule}, []string{
			`{"Sid":"Events83f6668c","Effect":"Allow","Action":"events:*","Resource":"arn:aws:events:*:*:rule/acme-dev-*","Condition":{"StringEquals":{` + tags + `}}}`,
		}, []bool{false}, []Limit{TagsAndNames}, []bool{true}},
		{"closed API", []string{api}, []string{
			`{"Sid":"Apigatewayc7a8c175","Effect":"Allow","Action":"apigateway:*","Resource":["arn:aws:apigateway:*::/apis","arn:aws:apigateway:*::/apis/*"],"Condition":{"StringEquals":{` + tags + `}}}`,
			`{"Sid":"ApiTags","Effect":"Allow","Action":["apigateway:DELETE","apigateway:POST","apigateway:PUT"],"Resource":"arn:aws:apigateway:*:*:/tags/*"}`,
			`{"Sid":"NoTaggedStages","Effect":"Deny","Action":"apigateway:POST","Resource":"arn:aws:apigateway:*:*:/apis/*/stages","Condition":{"Null":{"aws:RequestTag/rdk:project":"false"}}}`,
		}, []bool{false}, []Limit{Tags}, []bool{true}},
		{"open API", []string{api, open}, []string{
			`{"Sid":"Apigatewayc7a8c175","Effect":"Allow","Action":"apigateway:*","Resource":["arn:aws:apigateway:*::/apis","arn:aws:apigateway:*::/apis/*"],"Condition":{"StringEquals":{` + tags + `}}}`,
			`{"Sid":"ApiTags","Effect":"Allow","Action":["apigateway:DELETE","apigateway:POST","apigateway:PUT"],"Resource":"arn:aws:apigateway:*:*:/tags/*"}`,
		}, []bool{true, false}, []Limit{Unlimited, Tags}, []bool{true, true}},
		{"topic", []string{topic, leave}, []string{
			`{"Sid":"Sns0fa926c4","Effect":"Allow","Action":"sns:Subscribe","Resource":"arn:aws:sns:ap-southeast-2:111122223333:platform-alerts","Condition":{"StringEquals":{"sns:Protocol":"sqs"},"StringLike":{"sns:Endpoint":"arn:aws:sqs:ap-southeast-2:111122223333:acme-dev-*"}}}`,
			`{"Sid":"Sns4afa0b1f","Effect":"Allow","Action":"sns:Unsubscribe","Resource":"arn:aws:sns:ap-southeast-2:111122223333:platform-alerts"}`,
		}, []bool{true, true}, []Limit{Unlimited, Unlimited}, []bool{false, false}},
		{"one region", []string{region}, []string{
			`{"Sid":"Sqs4d723c54","Effect":"Allow","Action":"sqs:*","Resource":"arn:aws:sqs:*:*:acme-dev-*","Condition":{"StringEquals":{` + tags + `,"aws:RequestedRegion":"ap-southeast-2"}}}`,
		}, []bool{false}, []Limit{TagsAndNames}, []bool{true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := build(t, c.items...)
			out := p.Statements()
			var got []string
			for _, o := range out {
				b, err := o.JSON(acme.Fill)
				if err != nil {
					t.Fatal(err)
				}
				got = append(got, string(b))
			}
			keep := `{"Sid":"KeepPermissions","Effect":"Deny","NotAction":["iam:Get*","iam:List*"],"Resource":"arn:aws:iam::111122223333:policy/acme-dev-rdk-bootstrap-Permissions-*"}`
			if want := append(slices.Clone(c.want), keep); !slices.Equal(got, want) {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			for i, g := range p.Grants {
				if g.Reaches() != c.reach[i] || g.Limit != c.limit[i] || g.Tried != c.tried[i] {
					t.Errorf("%s: reaches %v, %v, tried %v", Short(g.ID), g.Reaches(), g.Limit, g.Tried)
				}
			}
		})
	}
	if s, problems := parse(t, list(logs)); len(s) != 1 || len(problems) != 0 {
		t.Errorf("log delivery: %+v", problems)
	}
	if ids := build(t, api, open).IDs(); Short(ids[0]) != "Apigatewaya2e676fd" {
		t.Errorf("the id of opening is %s", ids[0])
	}
}

func TestWhatIsRefused(t *testing.T) {
	const bad, refused, res, ph, cond, stages = diag.CodePermissionBadStatement, diag.CodePermissionRefused, diag.CodePermissionBadResource, diag.CodePermissionBadPlaceholder, diag.CodePermissionBadCondition, diag.CodePermissionStages
	st := func(action, resource, more string) string {
		return item("Effect: Allow", "Action: "+action, "Resource: "+resource+more)
	}
	act := func(a string) string { return st(a, `"*"`, "") }
	rsc := func(r string) string { return st(`"sqs:*"`, r, "") }
	con := func(c string) string {
		return st(`"sqs:SendMessage"`, `"arn:aws:sqs:*:*:${prefix}-*"`, "\nCondition: "+c)
	}
	for name, c := range map[string]struct{ yaml, code, says string }{
		"a mapping":                  {"permissions: {Version: x, Statement: []}\n", bad, "only the list"},
		"a string":                   {"permissions: sqs\n", bad, "must be a list"},
		"nothing":                    {"permissions:\n", bad, "got nothing"},
		"an empty list":              {"permissions: []\n", bad, "empty list"},
		"a service":                  {"permissions: [sqs]\n", bad, "must be an IAM statement"},
		"an alias":                   {"permissions:\n  - &a {Effect: Allow}\n", bad, "anchor"},
		"no Effect":                  {item("Action: \"sqs:*\"", "Resource: \"*\""), bad, "no Effect"},
		"no Action":                  {item("Effect: Allow", "Resource: \"*\""), bad, "no Action"},
		"no Resource":                {item("Effect: Allow", "Action: \"sqs:*\""), bad, "no Resource"},
		"Deny":                       {strings.Replace(item(queue), "Allow", "Deny", 1), bad, "narrower"},
		"allow":                      {strings.Replace(item(queue), "Allow", "allow", 1), bad, "must be Allow"},
		"NotAction":                  {item(queue, "NotAction: \"iam:*\""), bad, "new AWS services"},
		"NotResource":                {item(queue, "NotResource: \"*\""), bad, "new AWS services"},
		"Principal":                  {item(queue, "Principal: \"*\""), bad, "policy on a resource"},
		"action":                     {strings.Replace(item(queue), "Action", "action", 1), bad, "did you mean Action"},
		"withouttags":                {item(queue, "without_tag: a reason that is long"), bad, "did you mean without_tags"},
		"a short reason":             {item(queue, "without_tags: because"), bad, "10 to 200"},
		"a reason of two lines":      {item(queue, `without_tags: "a reason that is\nlong enough"`), bad, "one line"},
		"a reason that hides":        {item(queue, "without_tags: \"a reason \u202e that is long\""), bad, "bidirectional"},
		"a reason with a blank":      {item(queue, "without_tags: \"a reason \u3164\u2800 that is long\""), bad, "invisible"},
		"a reason with escape codes": {item(queue, `without_tags: "a reason \e[31m that is long"`), bad, "control"},
		"a reason with a secret":     {item(queue, `without_tags: "see {{resolve:secretsmanager:x}} here"`), bad, "secret"},
		"a placeholder with spaces":  {item(queue, `without_tags: " <why it needs this> "`), bad, "in place of <"},
		"a placeholder as a reason":  {item(queue, `without_tags: "<why the module makes its own stage>"`), bad, "in place of <"},
		"spaces in a reason":         {item(queue, "without_tags: \"a reason  that is long enough\""), bad, "two spaces"},
		"a long reason":              {item(queue, "without_tags: "+strings.Repeat("r", 201)), bad, "10 to 200"},
		"a Sid":                      {item(queue, "Sid: \"a b\""), bad, "letters and digits"},

		"every action":            {act(`"*"`), refused, "service must be written out"},
		"every service":           {act(`"*:*"`), refused, "service must be written out"},
		"part of a service":       {act(`"sq?:Get"`), refused, "service must be written out"},
		"no colon":                {act("sqs"), bad, "not an IAM action"},
		"two colons":              {act(`"sqs:a:b"`), bad, "not an IAM action"},
		"a letter like another":   {act("\"sq\u0455:Get\""), bad, "not an IAM action"},
		"a space":                 {act(`"sqs: SendMessage"`), bad, "not an IAM action"},
		"a secret in an action":   {act(`"sqs:{{resolve:ssm:x}}"`), bad, "not an IAM action"},
		"a placeholder":           {act(`"sqs:${project}"`), ph, "write the action out"},
		"no actions":              {act("[]"), bad, "empty list"},
		"IAM":                     {act(`"IAM:CreateRole"`), refused, "roles and policies"},
		"passing a role":          {act(`"IAM:passrole"`), refused, "already pass the project's own roles to Lambda"},
		"another's credentials":   {act("eks-auth:AssumeRoleForPodIdentity"), refused, "credentials of another role"},
		"tags in an update":       {st("cognito-idp:UpdateUserPool", `"*"`, why), refused, "take it over"},
		"iam among others":        {act(`["sqs:*", "Iam:*"]`), refused, "roles and policies"},
		"receiving":               {act("SQS:receivemessage"), refused, "DD-24"},
		"receiving, reason":       {st("sqs:ReceiveMessage", `"*"`, why), refused, "DD-24"},
		"a command":               {act("ssm:SendCommand"), refused, "starts code"},
		"a command, reason":       {st("ssm:sendcommand", `"*"`, why), refused, "starts code"},
		"a task in a window":      {st("ssm:RegisterTaskWithMaintenanceWindow", `"arn:aws:ssm:*:*:maintenancewindow/*"`, ""), refused, "starts code"},
		"a container":             {st("ecs:RunTask", `"arn:aws:ecs:*:*:task-definition/${prefix}-*"`, "\nCondition: {ArnLike: {\"ecs:cluster\": \"arn:aws:ecs:*:*:cluster/${prefix}-*\"}}"), refused, "not supported yet"},
		"access to a cluster":     {act("eks:CreateAccessEntry"), refused, "starts code"},
		"a wildcard, reason":      {st(`"sns:Pub*"`, `"*"`, why), refused, "written in full"},
		"code, reason":            {st("codebuild:UpdateProject", `"*"`, why), refused, "change code"},
		"tagging, reason":         {st("sqs:tagqueue", `"*"`, why), refused, "take it over"},
		"tagging, oddly":          {st("ec2:CREATETAGS", `"*"`, why), refused, "take it over"},
		"tagging an API":          {st("apigateway:PATCH", `"arn:aws:apigateway:*::/apis/*"`, why), refused, "take it over"},
		"tagging by PUT":          {st("apigateway:put", `"*"`, why), refused, "take it over"},
		"every rule":              {st(`"events:*"`, `"*"`, ""), refused, "environment's names"},
		"any rule":                {st("events:PutRule", `"arn:aws:events:*:*:rule/*"`, ""), refused, "environment's names"},
		"a rule on someone's bus": {st("events:PutRule", `"arn:aws:events:*:*:rule/other-bus/${prefix}-*"`, ""), refused, "event bus"},
		"a rule on any bus":       {st("events:PutRule", `"arn:aws:events:*:*:rule/*/${prefix}-*"`, ""), refused, "environment's names"},
		"rules among others":      {st(`["events:PutRule", "sqs:*"]`, `"*"`, ""), refused, "environment's names"},

		"no resources":         {rsc("[]"), bad, "empty list"},
		"a number":             {rsc("12"), bad, "in quotes"},
		"five parts":           {rsc(`"arn:aws:sqs:*:*"`), res, "not an ARN"},
		"a name":               {rsc(`"${prefix}-jobs"`), res, "not an ARN"},
		"any partition":        {rsc(`"arn:*:sqs:*:*:x"`), res, "partition"},
		"any service":          {rsc(`"arn:aws:*:*:*:x"`), res, "service"},
		"a service filled in":  {rsc(`"arn:aws:${aws:PrincipalTag/s}:*:*:x"`), res, "service"},
		"a region filled in":   {rsc(`"arn:aws:sqs:${aws:RequestedRegion}:*:x"`), res, "region"},
		"an account filled in": {rsc(`"arn:aws:sqs:*:${aws:PrincipalAccount}:x"`), res, "account"},
		"API tags":             {st(`"apigateway:*"`, `"arn:aws:apigateway:*::/tags/*"`, ""), res, "rdk adds"},
		"spaces in a name":     {rsc(`"arn:aws:sqs:*:*:a  b"`), bad, "two spaces"},
		"a secret in a name":   {rsc(`"arn:aws:sqs:*:*:{{resolve:ssm:x}}"`), bad, "secret"},
		"a hidden character":   {rsc("\"arn:aws:sqs:*:*:a\u200bb\""), bad, "invisible"},
		"another alphabet":     {rsc("\"arn:aws:sqs:*:*:\u0430\""), bad, "does not take"},
		"Prefix":               {rsc(`"arn:aws:sqs:*:*:${Prefix}-*"`), ph, "not a placeholder"},
		"the stack":            {rsc(`"arn:aws:sqs:*:*:${stack}-*"`), ph, "not a placeholder"},
		"escaped":              {rsc(`"arn:aws:sqs:*:*:$${prefix}-*"`), ph, "not an escape"},
		"open":                 {rsc(`"arn:aws:sqs:*:*:${prefix-*"`), ph, "not closed"},
		"Sub's own escape":     {rsc(`"arn:aws:sqs:*:*:${!aws:x}"`), ph, "not a placeholder"},
		"another environment":  {rsc(`"arn:aws:sqs:*:*:${prefix}*"`), ph, "another environment"},
		"an output":            {rsc(`"${outputs.queue_arn}"`), ph, "not a placeholder"},

		"no conditions":           {con("{}"), cond, "at least one operator"},
		"no keys":                 {con("{StringEquals: {}}"), cond, "at least one condition key"},
		"no values":               {con(`{StringEquals: {"aws:x": []}}`), cond, "none of AWS's"},
		"no value":                {con(`{StringEquals: {"sqs:x": }}`), cond, "in quotes"},
		"an empty list of values": {con(`{StringEquals: {"sqs:x": []}}`), cond, "no values"},
		"stringEquals":            {con(`{stringEquals: {"sqs:x": y}}`), cond, "did you mean StringEquals"},
		"NullIfExists":            {con(`{NullIfExists: {"sqs:x": true}}`), cond, "does not have"},
		"twice IfExists":          {con(`{BoolIfExistsIfExists: {"sqs:x": true}}`), cond, "does not have"},
		"both beginnings":         {con(`{"ForAllValues:ForAnyValue:StringLike": {"sqs:x": y}}`), cond, "does not have"},
		"a key that YAML split":   {con("{Bool: {aws:SecureTransport: true}}"), cond, "in quotes"},
		"an unknown key":          {con(`{StringEquals: {"aws:RequestRegion": x}}`), cond, "did you mean aws:RequestedRegion"},
		"no tag name":             {con(`{StringEquals: {"aws:ResourceTag": x}}`), cond, "name of a tag"},
		"a placeholder in a key":  {con(`{StringEquals: {"aws:ResourceTag/${project}": x}}`), cond, "in a key"},
		"spaces in a key":         {con(`{StringEquals: {"aws:ResourceTag/a  b": x}}`), bad, "two spaces"},
		"spaces in a value":       {con(`{StringEquals: {"aws:ResourceTag/a": "x      = Sqs2d5ea5c1"}}`), bad, "two spaces"},
		"a key with a value":      {con(`{StringEquals: {"sns:Endpoint = arn:aws:sqs:*:*:x": y}}`), cond, "not a condition key"},
		"a key with a quote":      {con(`{StringEquals: {'aws:ResourceTag/a" = "b': y}}`), cond, "not a condition key"},
		"an empty value":          {con(`{StringEquals: {"aws:ResourceTag/a": ""}}`), cond, "it is empty"},
		"an empty value of many":  {con(`{StringLike: {"aws:ResourceTag/a": [x, ""]}}`), cond, "it is empty"},
		"a secret in a key":       {con(`{StringEquals: {"aws:ResourceTag/{{resolve:ssm:x}}": x}}`), bad, "secret"},
		"a secret in a value":     {con(`{StringEquals: {"aws:ResourceTag/a": "{{resolve:ssm:x}}"}}`), bad, "secret"},
		"a key twice":             {con(`{StringEquals: {"aws:ResourceTag/a": x, "AWS:resourcetag/A": y}}`), cond, "one key"},
		"yes":                     {con(`{Bool: {"aws:SecureTransport": yes}}`), cond, "true or false"},
		"True":                    {con(`{Bool: {"aws:SecureTransport": True}}`), cond, "true or false"},
		"hexadecimal":             {con(`{StringEquals: {"sqs:x": 0x10}}`), cond, "own meaning"},
		"underscores":             {con(`{StringEquals: {"sqs:x": 1_000}}`), cond, "own meaning"},
		"a tilde":                 {con(`{StringEquals: {"sqs:x": ~}}`), cond, "in quotes"},
		"a word for a number":     {con(`{NumericLessThan: {"sqs:x": ten}}`), cond, "a number"},
		"a bad date":              {con(`{DateLessThan: {"aws:CurrentTime": tomorrow}}`), cond, "a date"},
		"a bad address":           {con(`{IpAddress: {"aws:SourceIp": 10.0.0}}`), cond, "address"},
		"a bad ARN":               {con(`{ArnLike: {"aws:PrincipalArn": "*"}}`), cond, "six parts"},
		"bad base64":              {con(`{BinaryEquals: {"sqs:x": "%%"}}`), cond, "base64"},
		"a variable in a number":  {con(`{NumericEquals: {"sqs:x": "${aws:userid}"}}`), ph, "IAM variable"},

		"stages, no reason":    {list(api, "Effect: Allow\nAction: \"apigateway:POST\"\nResource: \"arn:aws:apigateway:*::/apis/*/stages\""), stages, "exactly"},
		"stages, more actions": {list(api, strings.Replace(open, `"apigateway:POST"`, `["apigateway:POST", "apigateway:GET"]`, 1)), stages, "exactly"},
		"stages of one API":    {list(api, strings.Replace(open, "/apis/*/", "/apis/abc/", 1)), stages, "exactly"},
		"stages, condition":    {list(api, open+"\nCondition: {Bool: {\"aws:SecureTransport\": true}}"), stages, "Condition"},
		"stages alone":         {list(open), stages, "no statement without a reason"},
		"stages, only reading": {list(strings.Replace(api, "apigateway:*", "apigateway:GET", 1), open), stages, "no statement without a reason"},
		"stages of REST APIs":  {list(api, strings.Replace(open, "/apis/", "/restapis/", 1)), stages, "no statement without a reason"},
	} {
		t.Run(name, func(t *testing.T) {
			_, problems := parse(t, c.yaml)
			if !slices.ContainsFunc(problems, func(p Problem) bool {
				return p.Code == c.code && strings.Contains(p.Summary+" "+p.Hint, c.says)
			}) {
				t.Errorf("want %s saying %q, got %+v\n%s", c.code, c.says, problems, c.yaml)
			}
		})
	}
}

// Only one pair of brackets round all of it is a place to fill in.
func TestAReasonWithBrackets(t *testing.T) {
	for _, reason := range []string{"<b>AWS has no tags</b>", "<team> owns the topic <alerts>", "< the limit, and also > the floor >"} {
		good(t, item(strings.Replace(queue, "sqs:*", "sqs:SendMessage", 1), `without_tags: "`+reason+`"`))
	}
}

// Each refused service is refused in any letter case, with a wildcard and with a
// reason; each action that starts code in any way of writing it, and each that
// changes code with a reason and only then.
func TestEveryRefusal(t *testing.T) {
	refused := func(action, more string) bool {
		_, problems := parse(t, item("Effect: Allow", `Action: "`+action+`"`, `Resource: "*"`+more))
		return slices.ContainsFunc(problems, func(p Problem) bool { return p.Code == diag.CodePermissionRefused })
	}
	for svc := range refusedServices {
		for _, a := range []string{svc + ":*", strings.ToUpper(svc) + ":GetX", svc + ":Get?"} {
			if !refused(a, "") || !refused(a, why) {
				t.Errorf("%s is not refused", a)
			}
		}
	}
	for _, a := range startsCode {
		if !refused(a, "") || !refused(strings.ToUpper(a), why) {
			t.Errorf("%s is not refused", a)
		}
	}
	for _, a := range givesCredentials {
		if !refused(a, "") || !refused(strings.ToUpper(a), why) || has(startsCode, a) {
			t.Errorf("%s is not refused, or is in two lists", a)
		}
	}
	for _, a := range changesWithTags {
		if !refused(a, why) || refusedServices[service(a)] != "" {
			t.Errorf("%s must be refused with a reason, and its service must not be", a)
		}
		// Held to the names it is allowed, but for what changes code.
		svc := service(a)
		for arn, ok := range map[string]bool{"${region}:${account}:${prefix}-*": true, "*:${account}:${prefix}-*": false, "${region}:${account}:x/*": false} {
			_, problems := parse(t, item("Effect: Allow", "Action: "+a, `Resource: "arn:aws:`+svc+":"+arn+`"`+why))
			errs, _ := split(problems)
			if allowed := len(errs) == 0; allowed != (ok && !has(changesCode, a)) {
				t.Errorf("%s on %s: allowed %v", a, arn, allowed)
			}
		}
	}
	for _, a := range opensData {
		if refused(a, "") || !refused(a, why) {
			t.Errorf("%s must be refused with a reason and no names, and only then", a)
		}
	}
	for _, a := range []string{"cognito-idp:UpdateUserPool", "codebuild:UpdateReportGroup", "codebuild:UpdateFleet", "mobiletargeting:UpdateSegment", "cloudwatch:PutDashboard"} {
		if !has(changesWithTags, a) {
			t.Errorf("%s is not in the table", a)
		}
	}
	for _, a := range []string{"cloudwatch:PutMetricAlarm", "ssm:PutParameter", "logs:PutDeliverySource", "events:PutRule"} {
		if has(changesWithTags, a) || refused(a, why) {
			t.Errorf("%s is refused, and was measured not to change tags", a)
		}
	}
	for _, a := range changesCode {
		if refused(a, "") || !refused(a, why) || !refused(strings.ToLower(a), why) {
			t.Errorf("%s must be refused with a reason, and only then", a)
		}
		if has(startsCode, a) {
			t.Errorf("%s is in both lists", a)
		}
	}
	for _, a := range []string{"sqs:TagQueue", "sqs:UntagQueue", "ec2:CreateTags", "rds:AddTagsToResource", "s3tables:TagResource", "route53:ChangeTagsForResource", "autoscaling:CreateOrUpdateTags", "sagemaker-mlflow:SetTag"} {
		if refused(a, "") || !refused(a, why) {
			t.Errorf("%s must be refused with a reason, and only then", a)
		}
	}
	for _, a := range []string{"dynamodb:ListTagsOfResource", "logs:CreateLogDelivery", "ivs:CreateStage", "qdeveloper:StartAgentSession", "rds:CreateDataGroup"} {
		if refused(a, why) {
			t.Errorf("%s is refused, and changes no tags", a)
		}
	}
}

// A wildcard that includes an action that starts code is allowed, and that action
// is denied: whatever the wildcard.
func TestAWildcardCannotStartCode(t *testing.T) {
	for _, a := range slices.Concat(startsCode, givesCredentials) {
		svc, name, _ := strings.Cut(a, ":")
		for _, pattern := range []string{"*", name[:3] + "*", "*" + strings.ToUpper(name[2:]), "?" + name[1:]} {
			out := build(t, "Effect: Allow\nAction: \""+svc+":"+pattern+"\"\nResource: \"*\"").Statements()
			i := slices.IndexFunc(out, func(o Out) bool { return o.Sid == "NoCode" })
			if i < 0 || !out[i].Deny || !slices.Contains(out[i].Actions, a) || !slices.Equal(out[i].Resources, []string{"*"}) || out[i].Condition != nil {
				t.Errorf("%s:%s can do %s", svc, pattern, a)
			}
		}
	}
	for _, s := range build(t, queue, schedule, api, open, topic, leave).Statements() {
		if s.Sid == "NoCode" {
			t.Errorf("a denial that is not needed: %v", s.Actions)
		}
	}
}

// Tags alone count only where they were tried.
func TestWhatMayReachPastTheProject(t *testing.T) {
	for _, c := range []struct {
		action, resource, more string
		limit                  Limit
		reaches                bool
	}{
		{"sqs:*", "arn:aws:sqs:*:*:${prefix}-*", "", TagsAndNames, false},
		{"sqs:*", "arn:aws:sqs:*:*:x-${prefix}-*", "", Tags, true},
		{"sqs:*", "arn:aws:sqs:*:*:*", "", Tags, true},
		{"sqs:*", "*", "", Tags, true},
		{"dynamodb:*", "arn:aws:dynamodb:*:*:table/${prefix}-*", "", Tags, true},
		{"dynamodb:*", "arn:aws:dynamodb:${region}:${account}:table/${prefix}-*", "", TagsAndNames, false},
		{"events:*", "arn:aws:events:*:*:rule/${prefix}-*", "", TagsAndNames, false},
		{"cloudwatch:PutMetricAlarm", "arn:aws:cloudwatch:*:*:alarm:${prefix}-*", why, Unlimited, true},
		{"cloudwatch:PutMetricAlarm", "arn:aws:cloudwatch:*:${account}:alarm:${prefix}-*", why, Unlimited, true},
		{"cloudwatch:PutMetricAlarm", "arn:aws:cloudwatch:${region}:${account}:alarm:${prefix}-*", why, Names, false},
		{"sqs:DeleteQueue", "arn:aws:sqs:*:*:${prefix}-*", why, Unlimited, true},
		{"sqs:DeleteQueue", "arn:aws:sqs:*:${account}:${prefix}-*", why, Unlimited, true},
		{"sqs:DeleteQueue", "arn:aws:sqs:${region}:*:${prefix}-*", why, Unlimited, true},
		{"sqs:DeleteQueue", "arn:aws:sqs:${region}:${account}:${prefix}-*", why, Names, false},
		{"events:DeleteRule", "arn:aws:events:*:*:rule/${prefix}-*", why, Unlimited, true},
		{"events:DeleteRule", "arn:aws:events:${region}:${account}:rule/${prefix}-*", why, Names, false},
		{"sns:*", "arn:aws:sns:*:*:${prefix}-*", "", Tags, true},
		{"sns:*", "arn:aws:sns:${region}:${account}:${prefix}-*", "", TagsAndNames, false},
		// A wildcard in either part, of either sort.
		{"dynamodb:*", "arn:aws:dynamodb:us-east-?:${account}:table/${prefix}-*", "", Tags, true},
		{"dynamodb:*", "arn:aws:dynamodb:${region}:11111111111?:table/${prefix}-*", "", Tags, true},
		{"dynamodb:*", "arn:aws:dynamodb:${region}:*:table/${prefix}-*", "", Tags, true},
		{"dynamodb:GetItem", "arn:aws:dynamodb:${region}:*:table/${prefix}-*", why, Unlimited, true},
		{"dynamodb:GetItem", "arn:aws:dynamodb:us-east-?:${account}:table/${prefix}-*", why, Unlimited, true},
		{"dynamodb:GetItem", "arn:aws:dynamodb:${region}:11111111111?:table/${prefix}-*", why, Unlimited, true},
		{"dynamodb:*", "arn:aws:dynamodb:*:*:table/*", "", Tags, true},
		{"kms:*", "arn:aws:kms:*:*:key/*", "", Tags, true},
		{"cloudwatch:*", "arn:aws:cloudwatch:*:*:alarm:${prefix}-*", "", Tags, true},
		{"cloudwatch:*", "arn:aws:cloudwatch:${region}:${account}:alarm:${prefix}-*", "", TagsAndNames, false},
		{"apigateway:*", "arn:aws:apigateway:*::/apis/*", "", Tags, false},
		{"apigateway:*", "arn:aws:apigateway:*::/restapis/*", "", Tags, true},
		{"apigateway:*", "arn:aws:apigateway:*::/*", "", Tags, true},
		{"apigateway:*", "*", "", Tags, true},
		{"sns:Publish", "arn:aws:sns:${region}:${account}:${prefix}-x", why, Names, false},
		{"sns:Publish", "arn:aws:sns:*:${account}:${prefix}-x", why, Unlimited, true},
		{"sns:Publish", "arn:aws:sns:${region}:${account}:x", why, Unlimited, true},
	} {
		g := build(t, fmt.Sprintf("Effect: Allow\nAction: %q\nResource: %q%s", c.action, c.resource, c.more)).Grants[0]
		if g.Limit != c.limit || g.Reaches() != c.reaches {
			t.Errorf("%s on %s: %v, reaches %v", c.action, c.resource, g.Limit, g.Reaches())
		}
	}
	// The weakest resource decides.
	g := build(t, "Effect: Allow\nAction: \"sqs:*\"\nResource: [\"arn:aws:sqs:*:*:${prefix}-*\", \"arn:aws:sqs:*:*:x\"]").Grants[0]
	if g.Limit != Tags || !g.Reaches() {
		t.Errorf("one resource hides another: %v", g.Limit)
	}
}

// A name inside something of another project's is not this project's.
func TestWhoseNameItIs(t *testing.T) {
	for r, want := range map[string]bool{
		"sqs:r:a:${prefix}-*":                                        true,
		"sns:r:a:${prefix}-*":                                        true,
		"sns:r:a:other-topic:${prefix}-*":                            false,
		"codepipeline:r:a:webhook:${prefix}-*":                       true,
		"codepipeline:r:a:other-pipeline/${prefix}-*":                false,
		"execute-api:r:a:abc123/${prefix}-*":                         false,
		"events:r:a:rule/${prefix}-*":                                true,
		"events:r:a:rule/${prefix}-bus/*":                            true,
		"events:r:a:event-bus/${prefix}-*":                           true,
		"events:r:a:rule/other-bus/${prefix}-*":                      false,
		"logs:r:a:log-group:${prefix}-*":                             true,
		"logs:r:a:log-group:${prefix}-x:log-stream:*":                true,
		"logs:r:a:log-group:/aws/lambda/${prefix}-*":                 true,
		"logs:r:a:log-group:shared:log-stream:${prefix}-*":           false,
		"ssm:r:a:parameter/${prefix}/*":                              true,
		"ssm:r:a:parameter/shared/${prefix}":                         true,
		"secretsmanager:r:a:secret:shared/${prefix}-*":               true,
		"ecr:r:a:repository/team/${prefix}-*":                        true,
		"kms:r:a:alias/team/${prefix}-*":                             true,
		"elasticloadbalancing:r:a:loadbalancer/app/${prefix}-*":      true,
		"elasticloadbalancing:r:a:listener/net/${prefix}-*":          true,
		"elasticloadbalancing:r:a:targetgroup/${prefix}-*":           true,
		"elasticloadbalancing:r:a:loadbalancer/app/other/${prefix}*": false,
		"scheduler:r:a:schedule/default/${prefix}-*":                 true,
		"scheduler:r:a:schedule/other/${prefix}-*":                   false,
		"wafv2:r:a:regional/webacl/${prefix}-*":                      true,
		"ecs:r:a:service/${prefix}-c/*":                              true,
		"ecs:r:a:service/other-cluster/${prefix}-*":                  false,
		"dynamodb:r:a:table/other/index/${prefix}-*":                 false,
		"codeartifact:r:a:repository/other-domain/${prefix}-*":       false,
		"lambda:r:a:function:other:${prefix}-*":                      false,
		"cassandra:r:a:/keyspace/${prefix}/*":                        true,
		"cassandra:r:a:/keyspace/other/table/${prefix}-*":            false,
	} {
		if got := named("arn:aws:" + r); got != want {
			t.Errorf("%s: %v, want %v", r, got, want)
		}
	}
	// With a reason a rule on another bus is allowed, and shown for what it is.
	g := build(t, "Effect: Allow\nAction: events:PutRule\nResource: \"arn:aws:events:${region}:${account}:rule/other-bus/${prefix}-*\""+why).Grants[0]
	if g.Limit != Unlimited || g.Tried || !g.Reaches() {
		t.Errorf("a rule on another bus: %v, tried %v", g.Limit, g.Tried)
	}
	// Without the parent's name an update that takes tags is not held.
	_, problems := parse(t, item("Effect: Allow", "Action: codebuild:UpdateReportGroup", `Resource: "arn:aws:codebuild:${region}:${account}:report-group/other/${prefix}-*"`+why))
	if errs, _ := split(problems); !slices.Equal(errs, []string{diag.CodePermissionRefused}) {
		t.Errorf("an update inside another's parent: %+v", problems)
	}
}

// AWS does not count the tags of a new alarm or report group.
func TestWhatCannotBeCreated(t *testing.T) {
	const named = "arn:aws:cloudwatch:${region}:${account}:alarm:${prefix}-*"
	st := func(action, resource, more string) string {
		return "Effect: Allow\nAction: \"" + action + "\"\nResource: \"" + resource + "\"" + more
	}
	asks := func(operator, value string) string {
		return "\nCondition: {" + operator + ": {\"aws:RequestTag/rdk:project\": \"" + value + "\"}}"
	}
	for name, c := range map[string]struct {
		items []string
		says  string
	}{
		"an alarm":                       {[]string{st("cloudwatch:PutMetricAlarm", named, "")}, named},
		"every action":                   {[]string{st("cloudwatch:*", named, "")}, "without_tags"},
		"every action on anything":       {[]string{st("cloudwatch:Put*", "*", "")}, "without_tags"},
		"a report group":                 {[]string{st("codebuild:Create*", "arn:aws:codebuild:*:*:report-group/${prefix}-*", "")}, "report-group/${prefix}-*"},
		"as the hint says":               {[]string{st("cloudwatch:*", named, ""), st("cloudwatch:PutMetricAlarm", named, why)}, ""},
		"not alarms":                     {[]string{st("cloudwatch:*", "arn:aws:cloudwatch::${account}:dashboard/${prefix}-*", "")}, ""},
		"only deleting":                  {[]string{st("cloudwatch:DeleteAlarms", named, "")}, ""},
		"another project of its kind":    {[]string{st("codebuild:*", "arn:aws:codebuild:${region}:${account}:project/${prefix}-*", "")}, ""},
		"an alarm in China":              {[]string{st("cloudwatch:*", strings.Replace(named, "arn:aws:", "arn:aws-cn:", 1), "")}, "arn:aws-cn:cloudwatch:"},
		"in whichever partition":         {[]string{st("cloudwatch:Put*", "*", "")}, "arn:${partition}:cloudwatch:"},
		"another alarm's":                {[]string{st("cloudwatch:*", named, ""), st("cloudwatch:PutMetricAlarm", "arn:aws:cloudwatch:${region}:${account}:alarm:other-*", why)}, named},
		"one alarm's of two":             {[]string{"Effect: Allow\nAction: \"cloudwatch:*\"\nResource: [\"" + named + "\", \"arn:aws:cloudwatch:${region}:${account}:alarm:x\"]", st("cloudwatch:PutMetricAlarm", named, why)}, "alarm:x"},
		"a narrower one's":               {[]string{st("cloudwatch:*", named, ""), st("cloudwatch:PutMetricAlarm", strings.Replace(named, "-*", "-jobs-*", 1), why)}, ""},
		"the region written out":         {[]string{st("cloudwatch:*", named, ""), st("cloudwatch:PutMetricAlarm", strings.Replace(named, "${region}", "us-east-1", 1), why)}, ""},
		"a second one with the tags":     {[]string{st("cloudwatch:*", named, ""), st("cloudwatch:PutMetricAlarm", named, "")}, named},
		"asking for the request's tags":  {[]string{st("cloudwatch:PutMetricAlarm", named, why+asks("StringEquals", "x"))}, "aws:RequestTag"},
		"that does not count for others": {[]string{st("cloudwatch:*", named, ""), st("cloudwatch:PutMetricAlarm", named, why+asks("StringEquals", "x"))}, named},
		"asking for the keys":            {[]string{st("cloudwatch:PutMetricAlarm", named, why+"\nCondition: {\"ForAnyValue:StringEquals\": {\"aws:TagKeys\": team}}")}, "aws:TagKeys"},
		"asking of keys, if any":         {[]string{st("cloudwatch:PutMetricAlarm", named, why+"\nCondition: {\"ForAllValues:StringEquals\": {\"aws:TagKeys\": team}}")}, ""},
		"asking that there is a tag":     {[]string{st("cloudwatch:PutMetricAlarm", named, why+asks("Null", "false"))}, "aws:RequestTag"},
		"asking only if there is one":    {[]string{st("cloudwatch:PutMetricAlarm", named, why+asks("StringEqualsIfExists", "x"))}, ""},
		"asking that there is none":      {[]string{st("cloudwatch:PutMetricAlarm", named, why+asks("Null", "true"))}, ""},
		"asking on another action":       {[]string{st("cloudwatch:DeleteAlarms", named, why+asks("StringEquals", "x"))}, ""},
	} {
		var declared []Declared
		var together []Declared
		for i, item := range c.items {
			s := good(t, list(item))
			declared = append(declared, Declared{Definition: fmt.Sprint("d", i), File: fmt.Sprintf("d%d.yaml", i), Statements: s})
		}
		together = []Declared{{Definition: "d", File: "d.yaml", Statements: good(t, list(c.items...))}}
		// In one definition or in several, as they become one policy.
		for how, ds := range map[string][]Declared{"together": together, "apart": declared} {
			got := ""
			for _, p := range Creations(ds) {
				if p.Code != diag.CodePermissionCannotCreate || !strings.HasPrefix(p.File, "d") || !strings.HasPrefix(p.Field, "permissions[") {
					t.Errorf("%s: %+v", name, p)
				}
				got += p.Summary + p.Hint
			}
			if (got == "") != (c.says == "") || !strings.Contains(got, c.says) {
				t.Errorf("%s, %s: %q, want %q", name, how, got, c.says)
			}
		}
	}
}

// One resource without the names is enough to refuse, and what is allowed is shown as
// held by names alone.
func TestUpdatesWithTagsNeedTheNames(t *testing.T) {
	const group = "arn:aws:codebuild:${region}:${account}:report-group/${prefix}-*"
	g := build(t, "Effect: Allow\nAction: codebuild:UpdateReportGroup\nResource: \""+group+"\""+why).Grants[0]
	if g.Limit != Names || g.Tried || g.Reaches() {
		t.Errorf("limit %v, tried %v", g.Limit, g.Tried)
	}
	for _, other := range []string{"*", "arn:aws:codebuild:${region}:${account}:report-group/x"} {
		_, problems := parse(t, item("Effect: Allow", "Action: [codebuild:DeleteReportGroup, codebuild:UpdateReportGroup]", `Resource: ["`+group+`", "`+other+`"]`+why))
		if errs, _ := split(problems); !slices.Equal(errs, []string{diag.CodePermissionRefused}) || !strings.Contains(problems[0].Summary+problems[0].Hint, "${region}:${account}") {
			t.Errorf("beside %s: %+v", other, problems)
		}
	}
}

// The approver is told of each condition that may hold when its author thinks it
// does not, and of no other.
func TestWeakness(t *testing.T) {
	for _, c := range []struct{ condition, want string }{
		{`{StringLikeIfExists: {"sns:Endpont": "arn:aws:sqs:*:*:x"}}`, "MAY LIMIT NOTHING"},
		{`{StringNotEquals: {"sns:Protocol": sqs}}`, "MAY LIMIT NOTHING"},
		{`{NotIpAddress: {"aws:SourceIp": 10.0.0.0/8}}`, "MAY LIMIT NOTHING"},
		{`{"ForAllValues:StringEquals": {"aws:TagKeys": [a, b]}}`, "MAY LIMIT NOTHING"},
		{`{"Null": {"sns:Protocol": true}}`, "MAY LIMIT NOTHING"},
		{`{"Null": {"sns:Protocol": [true, false]}}`, "LIMITS NOTHING"},
		{`{StringLike: {"sns:Protocol": "*"}}`, "LIMITS ALMOST NOTHING"},
		{`{"ForAnyValue:StringLike": {"sns:Protocol": [x, "?*"]}}`, "LIMITS ALMOST NOTHING"},
		{`{ArnLike: {"aws:SourceArn": "arn:*:*:*:*:*"}}`, "LIMITS ALMOST NOTHING"},
		{`{IpAddress: {"aws:SourceIp": 0.0.0.0/0}}`, "LIMITS ALMOST NOTHING"},
		{`{StringLikeIfExists: {"sns:Protocol": "**"}}`, "LIMITS NOTHING"},
		{`{StringEquals: {"sns:Endpoint": "${sns:Endpoint}"}}`, "LIMITS ALMOST NOTHING"},
		{`{StringLike: {"sns:Endpoint": "*${SNS:endpoint, 'x'}*"}}`, "LIMITS ALMOST NOTHING"},
		{`{StringEqualsIfExists: {"sns:Endpoint": "${sns:Endpoint}"}}`, "LIMITS NOTHING"},
		{`{StringEquals: {"aws:RequestedRegion": "${aws:RequestedRegion}"}}`, "LIMITS NOTHING"},
		{`{StringLike: {"aws:PrincipalArn": "*"}}`, "LIMITS NOTHING"},
		{`{"Null": {"aws:RequestedRegion": false}}`, "LIMITS NOTHING"},
		{`{Bool: {"aws:SecureTransport": [true, false]}}`, "LIMITS NOTHING"},
		{`{"ForAnyValue:StringNotEqualsIfExists": {"aws:TagKeys": a}}`, "MAY LIMIT NOTHING"},
		{`{"ForAnyValue:StringNotEquals": {"aws:TagKeys": a}}`, ""},
		{`{StringEquals: {"aws:ResourceAccount": "${aws:PrincipalAccount}"}}`, ""},
		{`{StringNotEquals: {"aws:RequestedRegion": "${aws:RequestedRegion}"}}`, ""}, // never holds
		{`{StringEquals: {"sns:Protocol": sqs}}`, ""},
		{`{StringEquals: {"sns:Protocol": "*"}}`, ""}, // a star is itself here
		{`{StringLike: {"sns:Protocol": "?"}}`, ""},
		{`{StringNotLike: {"aws:PrincipalArn": "*"}}`, ""}, // never holds
		{`{"Null": {"sns:Protocol": false}}`, ""},
		{`{StringNotEquals: {"aws:RequestedRegion": x}}`, ""}, // always sent
		{`{StringEqualsIfExists: {"AWS:requestedregion": x}}`, ""},
	} {
		op := good(t, item("Effect: Allow", "Action: sns:Subscribe", `Resource: "*"`+why, "Condition: "+c.condition))[0].Condition[0]
		got := op.Weakness(op.Keys[0])
		if c.want == "" && got != "" || !strings.HasPrefix(got, c.want) {
			t.Errorf("%s: %q, want %q", c.condition, got, c.want)
		}
	}
}

// Whatever can create a stage gets the denial, however it is written.
func TestStagesAreClosed(t *testing.T) {
	sids := func(items ...string) []string {
		var out []string
		for _, s := range build(t, items...).Statements() {
			if s.Grant == nil {
				out = append(out, s.Sid)
			}
		}
		return out
	}
	for _, c := range []struct {
		action, resource string
		http, rest       bool
	}{
		{"apigateway:*", "*", true, true},
		{"APIGATEWAY:post", "arn:aws:apigateway:*::/apis/*", true, false},
		{"apigateway:P*", "arn:aws:apigateway:${region}::/api*", true, false},
		{"apigateway:P??T", "arn:aws:apigateway:*:*:*", true, true},
		{"apigateway:*", "arn:aws:apigateway:*::/restapis/*", false, true},
		{"apigateway:*", "arn:aws:apigateway:*::/${aws:PrincipalTag/x}", true, true},
		{"apigateway:PATCH", "arn:aws:apigateway:*::/apis/*", false, false},
		{"apigateway:*", "arn:aws:apigateway:*::/domainnames/*", false, false},
	} {
		got := sids(fmt.Sprintf("Effect: Allow\nAction: %q\nResource: %q", c.action, c.resource))
		if slices.Contains(got, "NoTaggedStages") != c.http || slices.Contains(got, "NoTaggedRestStages") != c.rest || !slices.Contains(got, "ApiTags") {
			t.Errorf("%s on %s: %v", c.action, c.resource, got)
		}
	}
	rest := strings.ReplaceAll(api, "/apis", "/restapis")
	if got := sids(api, rest, open); slices.Contains(got, "NoTaggedStages") || !slices.Contains(got, "NoTaggedRestStages") {
		t.Errorf("opening one sort of API: %v", got)
	}
	if got := sids(queue, schedule); !slices.Equal(got, []string{"KeepPermissions"}) {
		t.Errorf("statements that no one needs: %v", got)
	}
	if got := sids(strings.Replace(api, "apigateway:*", "apigateway:GET", 1)); !slices.Equal(got, []string{"KeepPermissions"}) {
		t.Errorf("reading an API needs %v", got)
	}
}

func TestPlaceholdersBesideIAMsVariables(t *testing.T) {
	s := good(t, item("Effect: Allow", `Action: "sqs:SendMessage"`, `Resource: "arn:${partition}:sqs:${region}:${account}:${prefix}-${aws:PrincipalTag/team}-${*}"`,
		`Condition: {StringLike: {"aws:ResourceTag/a": ["${aws:PrincipalTag/team}", "/${project}/${environment}/$"]}}`))
	p, err := Build([]Declared{{"a", "a.yaml", s}})
	if err != nil {
		t.Fatal(err)
	}
	text, err := p.Statements()[0].Template("  ")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`Resource: !Sub "arn:${AWS::Partition}:sqs:${AWS::Region}:${AWS::AccountId}:${Project}-${Environment}-${!aws:PrincipalTag/team}-${!*}"`,
		`- "${aws:PrincipalTag/team}"`, `- !Sub "/${Project}/${Environment}/$"`, `"aws:ResourceTag/rdk:project": !Sub "${Project}"`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("no %s in\n%s", want, text)
		}
	}
	b, _ := p.Statements()[0].JSON(acme.Fill)
	if want := `"Resource":"arn:aws:sqs:ap-southeast-2:111122223333:acme-dev-${aws:PrincipalTag/team}-${*}"`; !strings.Contains(string(b), want) {
		t.Errorf("no %s in %s", want, b)
	}
}

func TestValuesKeepTheirText(t *testing.T) {
	s := good(t, item(strings.Replace(queue, "sqs:*", "sqs:SendMessage", 1), "Condition:",
		"  StringEquals:", "    aws:PrincipalAccount: 012345678901", "    sqs:v: [1.10, true, 10]", "    sqs:d: 2026-12-25T00:00:00Z",
		"  Null:", "    sqs:v: true", "  NumericLessThan: {\"s3:max-keys\": 10}", "  DateLessThan: {\"aws:EpochTime\": 1798156800}",
		"  IpAddress: {\"aws:SourceIp\": [10.0.0.0/8, \"::1\"]}"))
	got, err := s[0].form()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"aws:principalaccount":["012345678901"]`, `"sqs:v":["1.10","10","true"]`, `"sqs:d":["2026-12-25T00:00:00Z"]`, `"Null":{"sqs:v":["true"]}`, `["10.0.0.0/8","::1"]`} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in %s", want, got)
		}
	}
}

func TestEveryOperator(t *testing.T) {
	example := map[family]string{text: "x", numeric: "1", date: "2026-12-25", boolean: "true", binary: "eA==", address: "10.0.0.1", arn: "arn:aws:iam::1:x"}
	names := operatorNames()
	if len(names) != 6*(len(operators)-1)+1 {
		t.Errorf("%d operators", len(names))
	}
	for _, name := range names {
		s := good(t, item(strings.Replace(queue, "sqs:*", "sqs:SendMessage", 1), fmt.Sprintf("Condition: {%q: {\"sqs:x\": %q}}", name, example[operators[base(name)]])))
		if s[0].Condition[0].Name != name {
			t.Errorf("%s became %s", name, s[0].Condition[0].Name)
		}
		for _, wrong := range []string{strings.ToLower(name), name + "x"} {
			if _, problems := parse(t, item(queue, fmt.Sprintf("Condition: {%q: {\"sqs:x\": x}}", wrong))); len(problems) == 0 {
				t.Errorf("%s is accepted", wrong)
			}
		}
	}
}

// A condition can only narrow: rdk's two keys are there whatever the author's are,
// with rdk's values alone, and the author cannot name them.
func TestAConditionNeverLoosens(t *testing.T) {
	for _, name := range operatorNames() {
		for _, key := range []string{"aws:ResourceTag/rdk:project", "AWS:resourcetag/RDK:Environment", "aws:RequestTag/rdk:project", "ec2:ResourceTag/rdk:project", "aws:ResourceTag/rdk:anything"} {
			_, problems := parse(t, item(queue, fmt.Sprintf("Condition: {%q: {%q: x}}", name, key)))
			if !slices.ContainsFunc(problems, func(p Problem) bool { return strings.Contains(p.Summary, "rdk adds its own tags") }) {
				t.Errorf("%s may be used under %s", key, name)
			}
		}
	}
	// With a reason rdk adds nothing, so there is nothing to loosen.
	good(t, item("Effect: Allow", "Action: sns:Publish", `Resource: "*"`, `Condition: {StringEquals: {"aws:ResourceTag/rdk:project": other}}`+why))

	for _, c := range []string{`{StringEquals: {"aws:ResourceTag/team": [a, b]}}`, `{StringLike: {"aws:RequestedRegion": "eu-*"}}`, `{StringEquals: {"aws:RequestedRegion": x}, Null: {"aws:TagKeys": true}}`, `{"ForAllValues:StringEquals": {"aws:TagKeys": rdk:project}}`} {
		b, err := build(t, queue+"\nCondition: "+c).Statements()[0].JSON(acme.Fill)
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Condition map[string]map[string]any
		}
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		if eq := got.Condition["StringEquals"]; eq["aws:ResourceTag/rdk:project"] != "acme" || eq["aws:ResourceTag/rdk:environment"] != "dev" {
			t.Errorf("%s lost rdk's tags: %s", c, b)
		}
	}
}

func TestWarnings(t *testing.T) {
	for name, c := range map[string]struct {
		yaml string
		want []string
	}{
		"nothing":                   {item(queue), nil},
		"a key always there":        {item(region), nil},
		"a key some lack":           {item(queue, `Condition: {StringEquals: {"aws:RequestTag/team": x}}`), []string{diag.CodePermissionKeyMayBeMissing}},
		"a key that may be missing": {item(queue, `Condition: {StringEqualsIfExists: {"aws:RequestTag/team": x}}`), nil},
		"one action":                {item(strings.Replace(queue, "sqs:*", "sqs:CreateQueue", 1), `Condition: {StringEquals: {"aws:RequestTag/team": x}}`), nil},
		"another service's key":     {item(strings.Replace(queue, "sqs:*", "sqs:CreateQueue", 1), `Condition: {StringEquals: {"sns:Protocol": x}}`), []string{diag.CodePermissionServiceMismatch}},
		"another service's ARN":     {item(strings.Replace(queue, "sqs:*", "sns:*", 1)), []string{diag.CodePermissionServiceMismatch}},
		"like anything":             {item(queue, `Condition: {StringLike: {"aws:RequestedRegion": "*"}}`), []string{diag.CodePermissionNoLimit}},
	} {
		errs, warnings := split(func() []Problem { _, p := parse(t, c.yaml); return p }())
		if len(errs) > 0 || !slices.Equal(warnings, c.want) {
			t.Errorf("%s: errors %v, warnings %v, want %v", name, errs, warnings, c.want)
		}
	}
}

func TestCheckAgainstWhereItIsDeployed(t *testing.T) {
	places := []Place{{"dev", "github.com/a/b", "aws"}, {"prod", "github.com/a/b", "aws-cn"}}
	p := Check(good(t, item(queue)), "acme", places)
	if len(p) != 1 || p[0].Code != diag.CodePermissionPartition || !strings.Contains(p[0].Summary, "prod of github.com/a/b") {
		t.Errorf("another partition: %+v", p)
	}
	if p := Check(good(t, item(strings.Replace(queue, "arn:aws:", "arn:${partition}:", 1))), "acme", places); len(p) != 0 {
		t.Errorf("a partition filled in: %+v", p)
	}
	p = Check(good(t, item(strings.Replace(queue, "${prefix}-", "acme-dev-", 1))), "acme", places[:1])
	if len(p) != 1 || p[0].Code != diag.CodePermissionNameWrittenOut {
		t.Errorf("a name written out: %+v", p)
	}
}

func TestTheIDIsWhatIsAskedFor(t *testing.T) {
	id := func(yaml string) string {
		t.Helper()
		p, err := Build([]Declared{{"a", "a.yaml", good(t, yaml)}})
		if err != nil {
			t.Fatal(err)
		}
		return p.Grants[0].ID
	}
	base := "Effect: Allow\nAction: [%s]\nResource: [\"arn:aws:sqs:*:*:b\", \"arn:aws:sqs:*:*:a\"]\nCondition: {StringEquals: {\"aws:ResourceTag/t\": [y, x]}}"
	one := id(item(fmt.Sprintf(base, "sqs:SendMessage, sqs:DeleteQueue")))
	if len(one) != 3+64 || Short(one) != one[:11] {
		t.Errorf("the id is %s, and short %s", one, Short(one))
	}
	same := id(item(fmt.Sprintf(base, "SQS:deletequeue, sqs:sendmessage, sqs:SendMessage"), "Sid: Label"))
	if same != one {
		t.Error("order, letter case or a label changes the id")
	}
	seen := map[string]bool{one: true}
	for _, change := range [][2]string{{"sqs:DeleteQueue", "sqs:PurgeQueue"}, {":a\"", ":c\""}, {"[y, x]", "[y]"}, {"StringEquals", "StringLike"}, {"Tag/t", "Tag/u"}} {
		other := id(item(strings.Replace(fmt.Sprintf(base, "sqs:SendMessage, sqs:DeleteQueue"), change[0], change[1], 1)))
		if seen[other] {
			t.Errorf("changing %s keeps the id", change[0])
		}
		seen[other] = true
	}
	reasoned := id(item(fmt.Sprintf(base, "sqs:SendMessage, sqs:DeleteQueue") + why))
	if seen[reasoned] || reasoned != id(item(fmt.Sprintf(base, "sqs:SendMessage, sqs:DeleteQueue")+why+" and more")) {
		t.Error("a reason must change the id, and its words must not")
	}
}

func TestTheSameFromTwoDefinitions(t *testing.T) {
	a := Declared{"a", "a.yaml", good(t, item("Effect: Allow", "Action: [sqs:GetX, sqs:PutX]", `Resource: "arn:aws:sqs:*:*:x"`))}
	b := Declared{"b", "b.yaml", good(t, list("Effect: Allow\nAction: [sqs:putx, SQS:getx]\nResource: [\"arn:aws:sqs:*:*:x\"]", queue))}
	one, err := Build([]Declared{a, b})
	if err != nil {
		t.Fatal(err)
	}
	two, err := Build([]Declared{b, a})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(one) != fmt.Sprint(two) || len(one.Grants) != 2 {
		t.Errorf("the order of the definitions matters:\n%v\n%v", one, two)
	}
	if !slices.ContainsFunc(one.Grants, func(g Grant) bool { return len(g.Askers) == 2 }) {
		t.Errorf("one of the askers is lost: %v", one.Grants)
	}
}

// canMatch against a slow and simple version of the same question.
func TestCanMatch(t *testing.T) {
	var slow func(a, b string) bool
	slow = func(a, b string) bool {
		switch {
		case a == "" && b == "":
			return true
		case a != "" && a[0] == '*':
			return slow(a[1:], b) || b != "" && slow(a, b[1:])
		case b != "" && b[0] == '*':
			return slow(a, b[1:]) || a != "" && slow(a[1:], b)
		case a == "" || b == "":
			return false
		}
		return (a[0] == b[0] || a[0] == '?' || b[0] == '?') && slow(a[1:], b[1:])
	}
	words := []string{""}
	for i := 0; i < len(words) && len(words[i]) < 4; i++ {
		for _, c := range "ab*?" {
			words = append(words, words[i]+string(c))
		}
	}
	for _, a := range words {
		for _, b := range words {
			if canMatch(a, b) != slow(a, b) {
				t.Fatalf("%q and %q: %v", a, b, canMatch(a, b))
			}
		}
	}
}

func TestSizes(t *testing.T) {
	for _, c := range []struct {
		name  string
		items []string
		most  int
	}{{"queue", []string{queue}, 560}, {"schedule", []string{schedule}, 570}, {"closed API", []string{api}, 950}, {"open API", []string{api, open}, 760}, {"topic", []string{topic, leave}, 760}, {"three", []string{queue, schedule, api}, 1480}} {
		usual, err := Document(build(t, c.items...).Statements(), acme.Fill)
		if err != nil {
			t.Fatal(err)
		}
		long, _ := Document(build(t, c.items...).Statements(), Longest.Fill)
		t.Logf("%s: %d, %d at the longest", c.name, len(usual), len(long))
		if len(long) > c.most {
			t.Errorf("%s is %d characters at the longest, more than %d", c.name, len(long), c.most)
		}
	}
}
