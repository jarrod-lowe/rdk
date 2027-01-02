package bootstrap

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// These tests hold the apply role's policies (DD-21) and the boundary of the
// execution roles (DD-22) to what they are for, by evaluating them as IAM
// documents say it does: the caller may do what some statement allows and none
// denies, and, with a boundary, what the boundary allows too. The evaluator knows only the operators the
// template uses and fails on any other, and it is a model: the live test in
// Sandbox is what shows that AWS agrees.

// request is one call: the action, the resource's ARN, and the condition keys
// it has. A key that is not there is missing, as in IAM.
type request struct {
	action, resource string
	keys             map[string][]string
}

// gone is the ARN with which IAM checks a call about a role that does not exist: it does
// not know the path, so there is none (seen in AWS, December 2026). The same goes for what
// else has a path in IAM, such as an instance profile. The names of log groups and
// parameters only look as if they had one. There are no tags either.
func gone(arn string) string {
	p := strings.SplitN(arn, ":", 6)
	if sort, rest, ok := strings.Cut(p[5], "/"); ok && p[2] == "iam" {
		p[5] = sort + "/" + rest[strings.LastIndex(rest, "/")+1:]
	}
	return strings.Join(p, ":")
}

// glob matches IAM's wildcards; path.Match will not do, as its * stops at "/".
func glob(pattern, s string) bool {
	re, ok := globs.Load(pattern)
	if !ok {
		re = regexp.MustCompile("^" + strings.ReplaceAll(strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*"), `\?`, ".") + "$")
		globs.Store(pattern, re)
	}
	return re.(*regexp.Regexp).MatchString(s)
}

// globs holds the compiled patterns, for tests that run in parallel.
var globs sync.Map

// list is a string or a list of them. One in a list that is not filled in can be an !If,
// which the parser leaves as a list of its parts.
func list(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case []any:
		var out []string
		for _, e := range x {
			out = append(out, list(e)...)
		}
		return out
	}
	return nil
}

// key is the request's values for a condition key, whose name IAM compares
// without regard to case, the tag in it included.
func (r request) key(name string) []string {
	for k, v := range r.keys {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return nil
}

// conditions says whether every condition of a statement holds.
func conditions(t *testing.T, s map[string]any, r request) bool {
	t.Helper()
	conds, _ := s["Condition"].(map[string]any)
	for op, block := range conds {
		for key, v := range block.(map[string]any) {
			want, have := list(v), r.key(key)
			present := len(have) > 0
			ok := false
			switch op {
			case "StringEquals":
				ok = present && slices.Contains(want, have[0])
			case "NumericEquals":
				ok = present && slices.Contains(want, have[0])
			case "StringEqualsIfExists":
				ok = !present || slices.Contains(want, have[0])
			case "StringNotEquals": // true when the key is missing
				ok = !present || !slices.Contains(want, have[0])
			case "StringLike":
				ok = present && slices.ContainsFunc(want, func(w string) bool { return glob(w, have[0]) })
			case "ForAllValues:StringEquals": // true when the key is missing
				ok = !slices.ContainsFunc(have, func(h string) bool { return !slices.Contains(want, h) })
			case "ForAllValues:StringLike": // true when the key is missing
				ok = !slices.ContainsFunc(have, func(h string) bool {
					return !slices.ContainsFunc(want, func(w string) bool { return glob(w, h) })
				})
			case "ArnLike":
				ok = present && slices.ContainsFunc(want, func(w string) bool { return glob(w, have[0]) })
			case "ArnNotLike": // true when the key is missing
				ok = !present || !slices.ContainsFunc(want, func(w string) bool { return glob(w, have[0]) })
			case "Bool":
				ok = present && slices.Contains(want, have[0])
			case "BoolIfExists":
				ok = !present || slices.Contains(want, have[0])
			case "Null":
				ok = want[0] == map[bool]string{true: "false", false: "true"}[present]
			case "ForAnyValue:StringEquals":
				ok = slices.ContainsFunc(have, func(h string) bool { return slices.Contains(want, h) })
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
	if (s["Resource"] == nil) == (s["NotResource"] == nil) {
		t.Fatalf("a statement without one of Resource and NotResource: %v", s)
	}
	on := func(field string) bool {
		return slices.ContainsFunc(list(s[field]), func(p string) bool { return glob(p, r.resource) })
	}
	if s["NotResource"] != nil {
		return !on("NotResource") && conditions(t, s, r)
	}
	return on("Resource") && conditions(t, s, r)
}

// fill is the parameters that a test fills the roles template in with.
type fill struct {
	project, env, path, boundary, read, deploy, web, events, settings, services, stack, parameters, published, projectPublished, topic string
	dns                                                                                                                                names
}

// names is the parameters for domain names. The zero value is an environment without any.
type names struct{ zones, own, proofs, certificates, readRoles, writeRoles []string }

// The zones, names and roles of the tests. acme-dev has a name in a zone of its own account,
// and one in a zone that it reaches by role.
const (
	zoneID       = "arn:aws:route53:::hostedzone/Z0123456789ABCDEFGHIJ"
	changeID     = "arn:aws:route53:::change/C0123456789ABCDEFGHIJ"
	ownName      = "login.example.com"
	elsewhere    = "login.example.net"
	zoneReader   = "arn:aws:iam::222222222222:role/dns-read"
	zoneWriter   = "arn:aws:iam::222222222222:role/dns-write"
	certARN      = "arn:aws:acm:us-east-1:111111111111:certificate/0f0f0f0f-0f0f-0f0f-0f0f-0f0f0f0f0f0f"
	recordNames  = "route53:ChangeResourceRecordSetsNormalizedRecordNames"
	recordTypes  = "route53:ChangeResourceRecordSetsRecordTypes"
	firstNameTag = "aws:PrincipalTag/rdk:domain-name"
)

func withNames() names {
	return names{[]string{zoneID}, []string{ownName}, []string{anyProof + ownName}, []string{ownName, elsewhere}, []string{zoneReader}, []string{zoneWriter}}
}

// byDefault is them for a project and environment as the default policy has it.
func byDefault(t *testing.T, project, env string) fill {
	t.Helper()
	p, err := naming.Default{}.NewNamer().RolePath(project, naming.Environment{Name: env})
	if err != nil {
		t.Fatal(err)
	}
	own := project + "-" + env + "-rdk-"
	return fill{project, env, p, own + "boundary", own + "read", own + "deploy", own + "web", own + "events", own + "settings", own + "services", own + "bootstrap", "/" + project + "/" + env + "/", "/published/" + env + "/", "/published/" + env + "/" + project + "/", onCallARN, withNames()}
}

// filled decodes part of the roles template into out, with the parameters
// filled in.
func filled(t *testing.T, doc map[string]any, part string, f fill, out any) {
	t.Helper()
	project, env := f.project, f.env
	b, err := json.Marshal(at(t, doc, part))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.NewReplacer(
		"${Project}", project, "${Environment}", env,
		"${AWS::Partition}", "aws", "${AWS::Region}", "us-east-1", "${AWS::AccountId}", "111111111111",
		"${RolePath}", f.path, "${BoundaryPolicyName}", f.boundary, "${ReadPolicyName}", f.read, "${DeployPolicyName}", f.deploy, "${WebPolicyName}", f.web, "${EventsPolicyName}", f.events, "${SettingsPolicyName}", f.settings, "${ServicesPolicyName}", f.services, "${AWS::StackName}", f.stack, "${ParameterPath}", f.parameters,
		"${PublishedPath}", f.published, "${ProjectPublishedPath}", f.projectPublished,
		"${StateBucket}", "state-111111111111-us-east-1-an",
		"${PlanRoleName}", project+"-"+env+"-rdk-plan", "${ApplyRoleName}", project+"-"+env+"-rdk-apply",
	).Replace(string(b))
	none := parametersMap(zoneParameters(Environment{}))
	for param, values := range map[string][]string{"DnsZoneArns": f.dns.zones, "DnsNames": f.dns.own, "DnsProofNames": f.dns.proofs,
		"CertificateNames": f.dns.certificates, "DnsReadRoles": f.dns.readRoles, "DnsWriteRoles": f.dns.writeRoles} {
		if values == nil {
			values = []string{none[param]}
		}
		list, err := json.Marshal(values)
		if err != nil {
			t.Fatal(err)
		}
		text = strings.ReplaceAll(text, `"`+param+`"`, string(list))
	}
	// The parser drops !If and leaves its three parts.
	const topic = `["HasAlarmTopic","AlarmTopic","AWS::NoValue"]`
	if f.topic == "" {
		text = strings.ReplaceAll(text, ","+topic, "")
	}
	text = strings.ReplaceAll(text, topic, strconv.Quote(f.topic))
	// It drops !Sub, !Join and !Split too. AppSync takes no dash in a data source's name.
	const names = `{"E":["_",["-","Environment"]],"P":["_",["-","Project"]]}`
	text = regexp.MustCompile(`\[("[^"]*"),`+regexp.QuoteMeta(names)+`\]`).ReplaceAllString(text, "$1")
	text = strings.NewReplacer("${P}", strings.ReplaceAll(project, "-", "_"), "${E}", strings.ReplaceAll(env, "-", "_")).Replace(text)
	if i := strings.Index(text, "${"); i >= 0 {
		t.Fatalf("an unknown substitution: %.60s", text[i:])
	}
	if err := json.Unmarshal([]byte(text), out); err != nil {
		t.Fatal(err)
	}
}

// applyStatements is every statement of the apply role.
func applyStatements(t *testing.T, f fill) []map[string]any {
	t.Helper()
	return roleStatements(t, rolesDoc(t), "ApplyRole", f)
}

// roleStatements is every statement of one deploy role: of its inline policies, of the
// four managed ones that only the apply role has, and of the two that both have.
func roleStatements(t *testing.T, template map[string]any, role string, f fill) []map[string]any {
	t.Helper()
	out := append(inlineStatements(t, template, role, f), readStatements(t, template, f)...)
	if role == "ApplyRole" {
		out = append(out, deployStatements(t, template, f)...)
		out = append(out, webStatements(t, template, f)...)
		out = append(out, eventsStatements(t, template, f)...)
		out = append(out, servicesStatements(t, template, f)...)
	}
	if resources := template["Resources"].(map[string]any); role == "ApplyRole" && resources[perm.PolicyName] != nil {
		var doc struct{ Statement []map[string]any }
		filled(t, template, "Resources."+perm.PolicyName+".Properties.PolicyDocument", f, &doc)
		out = append(out, doc.Statement...)
	}
	return out
}

// readStatements is every statement that both deploy roles have: of ReadPolicy, and of
// SettingsPolicy. TestRolesTrust holds both roles to have them.
func readStatements(t *testing.T, template map[string]any, f fill) []map[string]any {
	t.Helper()
	var doc struct{ Statement []map[string]any }
	filled(t, template, "Resources.ReadPolicy.Properties.PolicyDocument", f, &doc)
	return append(doc.Statement, settingsStatements(t, template, f)...)
}

// webStatements is every statement of WebPolicy, which only the apply role has too.
func webStatements(t *testing.T, template map[string]any, f fill) []map[string]any {
	t.Helper()
	var doc struct{ Statement []map[string]any }
	filled(t, template, "Resources.WebPolicy.Properties.PolicyDocument", f, &doc)
	return doc.Statement
}

// eventsStatements is every statement of EventsPolicy, which only the apply role has too.
func eventsStatements(t *testing.T, template map[string]any, f fill) []map[string]any {
	t.Helper()
	var doc struct{ Statement []map[string]any }
	filled(t, template, "Resources.EventsPolicy.Properties.PolicyDocument", f, &doc)
	return doc.Statement
}

// deployStatements is every statement of DeployPolicy, which only the apply role has.
func deployStatements(t *testing.T, template map[string]any, f fill) []map[string]any {
	t.Helper()
	var doc struct{ Statement []map[string]any }
	filled(t, template, "Resources.DeployPolicy.Properties.PolicyDocument", f, &doc)
	return doc.Statement
}

// settingsStatements is every statement of SettingsPolicy, which both deploy roles have.
func settingsStatements(t *testing.T, template map[string]any, f fill) []map[string]any {
	t.Helper()
	var doc struct{ Statement []map[string]any }
	filled(t, template, "Resources.SettingsPolicy.Properties.PolicyDocument", f, &doc)
	return doc.Statement
}

// servicesStatements is every statement of ServicesPolicy, which only the apply role has.
func servicesStatements(t *testing.T, template map[string]any, f fill) []map[string]any {
	t.Helper()
	var doc struct{ Statement []map[string]any }
	filled(t, template, "Resources.ServicesPolicy.Properties.PolicyDocument", f, &doc)
	return doc.Statement
}

// inlinePolicy is one inline policy of a deploy role.
func inlinePolicy(t *testing.T, template map[string]any, role, name string, f fill) []map[string]any {
	t.Helper()
	var policies []struct {
		PolicyName     string
		PolicyDocument struct{ Statement []map[string]any }
	}
	filled(t, template, "Resources."+role+".Properties.Policies", f, &policies)
	for _, p := range policies {
		if p.PolicyName == name {
			return p.PolicyDocument.Statement
		}
	}
	t.Fatalf("%s has no policy %s", role, name)
	return nil
}

// inlineStatements is every statement of one deploy role's inline policies.
func inlineStatements(t *testing.T, template map[string]any, role string, f fill) []map[string]any {
	t.Helper()
	var policies []struct {
		PolicyDocument struct{ Statement []map[string]any }
	}
	filled(t, template, "Resources."+role+".Properties.Policies", f, &policies)
	var out []map[string]any
	for _, p := range policies {
		out = append(out, p.PolicyDocument.Statement...)
	}
	return out
}

// boundaryStatements is every statement of the execution roles' boundary.
func boundaryStatements(t *testing.T, f fill) []map[string]any {
	t.Helper()
	var doc struct{ Statement []map[string]any }
	filled(t, rolesDoc(t), "Resources.Boundary.Properties.PolicyDocument", f, &doc)
	return doc.Statement
}

const (
	fnARN     = "arn:aws:lambda:us-east-1:111111111111:function:"
	logARN    = "arn:aws:logs:us-east-1:111111111111:log-group:"
	roleARN   = "arn:aws:iam::111111111111:role/"
	policyARN = "arn:aws:iam::111111111111:policy/"
	stateARN  = "arn:aws:s3:::state-111111111111-us-east-1-an"
	stackARN  = "arn:aws:cloudformation:us-east-1:111111111111:stack/"
	cdnARN    = "arn:aws:cloudfront::111111111111:distribution/E1A2B3C4D5E6F7"
	edgeARN   = "arn:aws:cloudfront::111111111111:function/"
	accessARN = "arn:aws:cloudfront::111111111111:origin-access-control/E2QWRUHAPOMQZL"
	wallARN   = "arn:aws:wafv2:us-east-1:111111111111:global/webacl/"
	oidcARN   = "arn:aws:iam::111111111111:oidc-provider/token.actions.githubusercontent.com"
	bucketARN = "arn:aws:s3:::"
	// liveARN is an API of AppSync, whose ARN has only an id. What is in it has a name.
	liveARN      = "arn:aws:appsync:us-east-1:111111111111:apis/abc123def456"
	namespaceARN = liveARN + "/channelNamespace/"
	sourceARN    = liveARN + "/datasources/"
	tableARN     = "arn:aws:dynamodb:us-east-1:111111111111:table/"
	vectorARN    = "arn:aws:s3vectors:us-east-1:111111111111:bucket/"
	queueARN     = "arn:aws:sqs:us-east-1:111111111111:"
	// secretARN is a secret's, but for the end that AWS chooses, which has six characters.
	secretARN = "arn:aws:secretsmanager:us-east-1:111111111111:secret:"
	alarmARN  = "arn:aws:cloudwatch:us-east-1:111111111111:alarm:"
	// AWS's ARN of a dashboard has no Region.
	dashboardARN = "arn:aws:cloudwatch::111111111111:dashboard/"
	topicARN     = "arn:aws:sns:us-east-1:111111111111:"
	// The ARN of an event bus and of a subscriber has the name, and then an id.
	busARN        = "arn:aws:events:us-east-1:111111111111:event-busv2/"
	subscriberARN = "arn:aws:events:us-east-1:111111111111:subscriber/"
	// The ARN of a schedule has its group's name before its own. Only a group has tags.
	scheduleGroupARN = "arn:aws:scheduler:us-east-1:111111111111:schedule-group/"
	scheduleARN      = "arn:aws:scheduler:us-east-1:111111111111:schedule/"
	// The ARN of a key has only an id. Its alias has the name.
	keyARN   = "arn:aws:kms:us-east-1:111111111111:key/"
	aliasARN = "arn:aws:kms:us-east-1:111111111111:alias/"
	// machineARN is a step function's. That of a job that runs has another word, and the names of both.
	machineARN = "arn:aws:states:us-east-1:111111111111:stateMachine:"
	jobARN     = "arn:aws:states:us-east-1:111111111111:execution:"
	// onCallARN is the topic for alarms that the deployment names, here in another account.
	onCallARN = "arn:aws:sns:us-east-1:222222222222:on-call"
	// feedARN is an event source mapping, whose ARN has only an id.
	feedARN = "arn:aws:lambda:us-east-1:111111111111:event-source-mapping:x"
	// noARN is where AWS checks a call on nothing in particular, which only "*" matches.
	noARN = "nothing in particular"
	// publishedARN is what projects publish for each other in every environment (DD-43).
	publishedARN = "arn:aws:ssm:us-east-1:111111111111:parameter/published/"

	// A profile is in the model's region, and AWS makes up the end of its ARN.
	// So does an API's, and there is no account in it. callARN is how that of a call starts.
	apisARN     = "arn:aws:apigateway:us-east-1::/apis"
	apiNamesARN = "arn:aws:apigateway:us-east-1::/domainnames"
	apiARN      = apisARN + "/a1b2c3d4e5"
	apiTags     = "arn:aws:apigateway:us-east-1::/tags/arn%3Aaws%3Aapigateway%3Aus-east-1%3A%3A%2Fapis%2Fa1b2c3d4e5"
	callARN     = "arn:aws:execute-api:us-east-1:111111111111:a1b2c3d4e5"
	profileARN  = "arn:aws:bedrock:us-west-2:111111111111:application-inference-profile/abc123def456"
	modelARN    = "arn:aws:bedrock:us-west-2::foundation-model/cohere.rerank-v3-5:0"
	crossARN    = "arn:aws:bedrock:us-west-2:111111111111:inference-profile/us.example.model-v1:0"

	// A user pool's ARN has only an id too, and the account. For making one, AWS has none.
	poolARN  = "arn:aws:cognito-idp:us-east-1:111111111111:userpool/us-east-1_AbCdEfGhI"
	poolsARN = "arn:aws:cognito-idp:us-east-1:111111111111:*"
)

// ownRole is where acme's dev execution roles are, and boundary the policy that
// each must have.
const (
	ownRole  = roleARN + "rdk/acme/dev/"
	boundary = policyARN + "acme-dev-rdk-boundary"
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
// Where on is "*", a call gets something of the project's, but noARN is IAM's own "*".
func (c policyCase) requests() []request {
	resourceFor := map[string]string{"lambda": fnARN + "acme-dev-api", "logs": logARN + "/acme/dev/api", "s3": bucketARN + "acme-dev-photos", "dynamodb": tableARN + "acme-dev-main", "iam": ownRole + "acme-dev-api"}
	var out []request
	for _, a := range strings.Fields(c.actions) {
		r := request{action: a, resource: c.on, keys: c.keys}
		if c.on == "*" {
			service, _, _ := strings.Cut(a, ":")
			if r.resource = resourceFor[service]; r.resource == "" {
				r.resource = "arn:aws:" + service + ":us-east-1:111111111111:thing/acme-dev-x"
			}
		} else if c.on == noARN {
			r.resource = "*"
		}
		out = append(out, r)
	}
	return out
}

// atCreation adds what AWS does to a call that creates: the tags in the request
// are the new resource's tags too, though it does not exist yet. Live tests showed it for all of
// these but a vector bucket, for which AWS's list of condition keys says it (DD-67). The event buses and their
// subscribers (DD-64) are not here, as the trial showed only that AWS has the tags in the request.
// For the tagging that AWS checks along with them, a case gives both (made); tagging
// what exists already has only the resource's own.
func atCreation(r request) request {
	// Any other part of an API has the API's tags. A stage that is made with tags has its own
	// (measured), whoever's the API is. But a new name of an API has only the request's (measured, for DD-69).
	api := r.action == "apigateway:POST" && (r.resource == apisARN || strings.HasSuffix(r.resource, "/stages"))
	if !api && !slices.Contains([]string{"lambda:CreateFunction", "logs:CreateLogGroup", "iam:CreateRole", "bedrock:CreateInferenceProfile", "dynamodb:CreateTable", "ssm:PutParameter", "secretsmanager:CreateSecret", "s3vectors:CreateVectorBucket"}, r.action) {
		return r
	}
	k := maps.Clone(r.keys)
	for key, v := range r.keys {
		if tag, ok := strings.CutPrefix(key, "aws:RequestTag/"); ok {
			k["aws:ResourceTag/"+tag] = v
		}
	}
	r.keys = k
	return r
}

// verdict is whether some statement allows the request, and whether one denies it.
func verdict(t *testing.T, statements []map[string]any, r request) (allow, deny bool) {
	t.Helper()
	r = atCreation(r)
	for _, s := range statements {
		if applies(t, s, r) {
			allow = allow || s["Effect"] == "Allow"
			deny = deny || s["Effect"] == "Deny"
		}
	}
	return allow, deny
}

// poolChanges is what the apply role may do to a user pool that is there, but for its tags.
const poolChanges = "cognito-idp:UpdateUserPool cognito-idp:DeleteUserPool cognito-idp:SetUserPoolMfaConfig " +
	"cognito-idp:SetUserPoolSessionConfiguration cognito-idp:SetUserPoolClientSessionConfiguration " +
	"cognito-idp:CreateUserPoolDomain cognito-idp:UpdateUserPoolDomain cognito-idp:DeleteUserPoolDomain " +
	"cognito-idp:CreateResourceServer cognito-idp:UpdateResourceServer cognito-idp:DeleteResourceServer " +
	"cognito-idp:CreateUserPoolClient cognito-idp:UpdateUserPoolClient cognito-idp:DeleteUserPoolClient " +
	"cognito-idp:AddUserPoolClientSecret cognito-idp:DeleteUserPoolClientSecret cognito-idp:ListUserPoolClientSecrets " +
	"cognito-idp:CreateManagedLoginBranding cognito-idp:UpdateManagedLoginBranding cognito-idp:DeleteManagedLoginBranding"

// testSecrets is what the tests of a deployment do to log in, and the boundary allows.
const testSecrets = "cognito-idp:AddUserPoolClientSecret cognito-idp:DeleteUserPoolClientSecret cognito-idp:ListUserPoolClientSecrets"

// addressChanges is what the apply role may do to an address that the project publishes.
const addressChanges = "ssm:PutParameter ssm:DeleteParameter ssm:AddTagsToResource ssm:RemoveTagsFromResource"

// tableChanges is what the apply role may do to a table that is there, but for its tags.
const tableChanges = "dynamodb:UpdateTable dynamodb:UpdateContinuousBackups dynamodb:UpdateTimeToLive dynamodb:DeleteTable"

// indexUses is every action on an index of a vector bucket or on what is in one, and vectorUses those
// that connections grant.
const (
	vectorUses = "s3vectors:CreateIndex s3vectors:DeleteIndex s3vectors:DeleteVectors s3vectors:GetIndex s3vectors:GetVectors s3vectors:ListVectors s3vectors:PutVectors s3vectors:QueryVectors s3vectors:UpdateMetadataConfiguration"
	indexUses  = vectorUses + " s3vectors:UpdateIndexMode"
)

// edgeChanges is what the apply role may do to a CDN's function that is there, but for its tags, and
// wallChanges to its firewall.
const (
	edgeChanges = "cloudfront:UpdateFunction cloudfront:PublishFunction cloudfront:DeleteFunction"
	wallChanges = "wafv2:UpdateWebACL wafv2:DeleteWebACL"
)

// queueChanges is what the apply role may do to a queue that is there, but for its tags and for
// deleting it.
const queueChanges = "sqs:SetQueueAttributes"

// busChanges and subscriberChanges are the same for event buses and what listens to them.
const (
	busChanges        = "events:UpdateEventBus events:UntagResource"
	subscriberChanges = "events:UpdateSubscriber events:DeleteSubscriber events:UntagResource"
)

// keyChanges is what the apply role may do to an encryption key that is there, but for deleting it. keyUse is every use of
// one to encrypt or decrypt.
const (
	keyChanges = "kms:CreateAlias kms:DeleteAlias kms:UpdateAlias kms:EnableKeyRotation kms:DisableKeyRotation kms:PutKeyPolicy kms:UpdateKeyDescription kms:TagResource kms:UntagResource"
	keyUse     = "kms:Decrypt kms:Encrypt kms:GenerateDataKey kms:GenerateDataKeyWithoutPlaintext kms:ReEncryptFrom kms:ReEncryptTo"
)

// scheduleChanges is what the apply role may do to a schedule, which has no tags.
const scheduleChanges = "scheduler:CreateSchedule scheduler:UpdateSchedule scheduler:DeleteSchedule"

const (
	// machineChanges is what the apply role may do to a step function, but for tagging and deleting it.
	machineChanges = "states:UpdateStateMachine states:UntagResource"
	// jobs is every action that starts, stops or shows a job, or says what came of one of its steps.
	jobs = "states:StartExecution states:StartSyncExecution states:StopExecution states:RedriveExecution states:DescribeExecution states:DescribeStateMachineForExecution " +
		"states:GetExecutionHistory states:ListExecutions states:DescribeMapRun states:ListMapRuns states:UpdateMapRun states:TestState states:RevealSecrets " +
		"states:GetActivityTask states:SendTaskSuccess states:SendTaskFailure states:SendTaskHeartbeat states:InvokeHTTPEndpoint"
	// answers is what tells AWS what came of a step that waits.
	answers = "states:SendTaskSuccess states:SendTaskFailure states:SendTaskHeartbeat"
	// deliversLogs is what AWS has the role of a step function do so that its errors get to a log group.
	deliversLogs = "logs:CreateLogDelivery logs:GetLogDelivery logs:UpdateLogDelivery logs:DeleteLogDelivery logs:ListLogDeliveries logs:PutResourcePolicy logs:DescribeResourcePolicies logs:DescribeLogGroups"
)

// secretValues is every action that reads, sets or brings back a secret's value, or says who may.
const secretValues = "secretsmanager:GetSecretValue secretsmanager:BatchGetSecretValue secretsmanager:PutSecretValue secretsmanager:UpdateSecret " +
	"secretsmanager:UpdateSecretVersionStage secretsmanager:RotateSecret secretsmanager:ReplicateSecretToRegions secretsmanager:PutResourcePolicy secretsmanager:DeleteResourcePolicy secretsmanager:RestoreSecret"

// messages is every action that sends, shows, moves or deletes what is in a queue.
const messages = "sqs:SendMessage sqs:ReceiveMessage sqs:DeleteMessage sqs:ChangeMessageVisibility sqs:PurgeQueue sqs:StartMessageMoveTask sqs:CancelMessageMoveTask"

// changeRole is every action that changes a role, but for its tags and boundary.
const changeRole = "iam:PutRolePolicy iam:AttachRolePolicy iam:UpdateAssumeRolePolicy iam:DetachRolePolicy iam:DeleteRolePolicy iam:UpdateRole iam:UpdateRoleDescription iam:DeleteRole"

// applyCases is what the apply role's policies must allow and refuse, and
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
	made := merge(send, own)                      // tagging that is part of creating
	other := tags("ResourceTag", "acme-dev", "x") // whose names begin acme-dev- too
	sibling := tags("ResourceTag", "acme", "prod")
	theirs := tags("ResourceTag", "billing", "dev") // another project's, for an environment of the same name
	shared := keys{"aws:ResourceTag/rdk:shared": {"true"}}
	forABus := keys{"kms:EncryptionContext:aws:events:event-busv2:arn": {busARN + "billing-dev-events/a1"}}
	bounded := keys{"iam:PermissionsBoundary": {boundary}}
	wrong := keys{"iam:PermissionsBoundary": {"arn:aws:iam::aws:policy/AdministratorAccess"}}
	toLambda := keys{"iam:PassedToService": {"lambda.amazonaws.com"}}
	purpose := keys{"aws:RequestTag/Purpose": {"p"}, "aws:TagKeys": {"Purpose"}}
	opens := keys{"aws:RequestTag/rdk:test-logins-for": {"/other/"}, "aws:TagKeys": {"rdk:test-logins-for"}}
	ofBucket := keys{"s3vectors:VectorBucketTag/rdk:project": {"acme"}, "s3vectors:VectorBucketTag/rdk:environment": {"dev"}}
	deletable := keys{"aws:ResourceTag/rdk:deletable": {"true"}}
	thirtyDays := keys{"secretsmanager:RecoveryWindowInDays": {"30"}}
	toOurs, toTheirs := keys{"lambda:FunctionArn": {fnARN + "acme-dev-worker"}}, keys{"lambda:FunctionArn": {fnARN + "acme-prod-worker"}}
	none := keys{}
	via := func(service string) keys { return keys{"aws:CalledVia": {service}} }
	acting := func(actions ...string) keys { return keys{"cloudwatch:AlarmActions": actions} }
	toTopic := acting(topicARN+"alarms", onCallARN)
	checkedBy := func(types ...string) keys { return keys{"apigateway:Request/RouteAuthorizationType": types} }
	const liveChanges = "appsync:CreateChannelNamespace appsync:UpdateChannelNamespace appsync:DeleteChannelNamespace"
	const sourceChanges = "appsync:GetDataSource appsync:CreateDataSource appsync:UpdateDataSource appsync:DeleteDataSource"
	const account = "arn:aws:logs:us-east-1:111111111111:*"
	const changeRecords = "route53:ChangeResourceRecordSets"
	records := func(names, types []string) keys { return keys{recordNames: names, recordTypes: types} }
	record := func(name, sort string) keys { return records([]string{name}, []string{sort}) }
	certificate := func(method string, names ...string) keys {
		return keys{"acm:DomainNames": names, "acm:ValidationMethod": {method}}
	}
	named := keys{firstNameTag: {ownName}}
	serving := merge(named, via("cognito-idp.amazonaws.com"))
	const delivery = "logs:CreateLogDelivery logs:DeleteLogDelivery logs:GetLogDelivery logs:ListLogDeliveries logs:UpdateLogDelivery"

	applyCases = []policyCase{
		// Domain names (DD-55): records in a zone of this account, by their exact names.
		{"point its name at something", true, changeRecords, zoneID, records([]string{ownName}, []string{"A", "AAAA"})},
		{"prove its name", true, changeRecords, zoneID, record(aProof+ownName, "CNAME")},
		{"point another environment's name", false, changeRecords, zoneID, record("login.prod.example.com", "A")},
		{"point its name and another's in one request", false, changeRecords, zoneID, records([]string{ownName, "example.com"}, []string{"A"})},
		{"point the name above its own, or one below", false, changeRecords, zoneID, record("example.com", "A")},
		{"point a name below its own", false, changeRecords, zoneID, record("x."+ownName, "A")},
		{"point a name that only ends like its own", false, changeRecords, zoneID, record("my"+ownName, "A")},
		{"take the email of its name", false, changeRecords, zoneID, record(ownName, "MX")},
		{"write a text at its name", false, changeRecords, zoneID, record(ownName, "TXT")},
		{"give its name to other name servers", false, changeRecords, zoneID, record(ownName, "NS")},
		{"alias its name with a CNAME", false, changeRecords, zoneID, record(ownName, "CNAME")},
		{"an address and a text in one request", false, changeRecords, zoneID, records([]string{ownName}, []string{"A", "TXT"})},
		{"prove another name", false, changeRecords, zoneID, record(aProof+"login.prod.example.com", "CNAME")},
		{"prove the name above its own", false, changeRecords, zoneID, record(aProof+"example.com", "CNAME")},
		{"prove a name inside its own", false, changeRecords, zoneID, record(aProof+"dev."+ownName, "CNAME")},
		{"a proof with fewer characters than AWS's", false, changeRecords, zoneID, record("_0f1e2d."+ownName, "CNAME")},
		// The limit of the pattern: ? matches a dot too. No proof of AWS's looks like this.
		{"a made-up record, of just the right length, in a name inside its own", true, changeRecords, zoneID, record("_0123456789abcdef0123456789ab.dev."+ownName, "CNAME")},
		{"a CNAME below its name that proves nothing", false, changeRecords, zoneID, record("www."+ownName, "CNAME")},
		{"a text where the proof is", false, changeRecords, zoneID, record(aProof+ownName, "TXT")},
		{"an address where the proof is", false, changeRecords, zoneID, record(aProof+ownName, "A")},
		{"a request that does not show its names", false, changeRecords, zoneID, keys{recordTypes: {"A"}}},
		{"a request that does not show its types", false, changeRecords, zoneID, keys{recordNames: {ownName}}},
		{"one for a proof that does not show its names", false, changeRecords, zoneID, keys{recordTypes: {"CNAME"}}},
		{"one for a proof that does not show its types", false, changeRecords, zoneID, keys{recordNames: {aProof + ownName}}},
		{"a request that shows neither", false, changeRecords, zoneID, none},
		{"its name in another zone", false, changeRecords, "arn:aws:route53:::hostedzone/ZOTHER", record(ownName, "A")},
		{"the proof of its name in another zone", false, changeRecords, "arn:aws:route53:::hostedzone/ZOTHER", record(aProof+ownName, "CNAME")},
		{"its name elsewhere, without the role for that", false, changeRecords, zoneID, record(elsewhere, "A")},
		{"make, change or delete a zone", false, "route53:CreateHostedZone route53:DeleteHostedZone route53:UpdateHostedZoneComment route53:ChangeTagsForResource route53:AssociateVPCWithHostedZone route53:CreateKeySigningKey route53:EnableHostedZoneDNSSEC", zoneID, own},

		{"ask for a certificate of a name in a zone here", true, "acm:RequestCertificate", noARN, merge(send, certificate("DNS", ownName))},
		{"ask for a certificate of a name in a zone elsewhere", true, "acm:RequestCertificate", noARN, merge(send, certificate("DNS", elsewhere))},
		{"ask for a certificate of another name", false, "acm:RequestCertificate", noARN, merge(send, certificate("DNS", "example.com"))},
		{"ask for a certificate of every name below", false, "acm:RequestCertificate", noARN, merge(send, certificate("DNS", "*.example.com"))},
		{"add another name to a certificate", false, "acm:RequestCertificate", noARN, merge(send, certificate("DNS", ownName, "login.prod.example.com"))},
		{"ask for a certificate without saying for what", false, "acm:RequestCertificate", noARN, merge(send, keys{"acm:ValidationMethod": {"DNS"}})},
		{"ask for a certificate that an email proves", false, "acm:RequestCertificate", noARN, merge(send, certificate("EMAIL", ownName))},
		{"ask for a certificate without saying how it is proved", false, "acm:RequestCertificate", noARN, merge(send, keys{"acm:DomainNames": {ownName}})},
		{"ask for a certificate without tags", false, "acm:RequestCertificate", noARN, certificate("DNS", ownName)},
		{"ask for a certificate with only one of the tags", false, "acm:RequestCertificate", noARN, merge(certificate("DNS", ownName), keys{"aws:RequestTag/rdk:project": {"acme"}})},
		{"ask for a certificate for another environment", false, "acm:RequestCertificate", noARN, merge(certificate("DNS", ownName), tags("RequestTag", "acme", "prod"))},
		{"tag its certificate as it is made", true, "acm:AddTagsToCertificate", certARN, made},
		{"change and delete its certificate", true, "acm:AddTagsToCertificate acm:RemoveTagsFromCertificate acm:DeleteCertificate", certARN, own},
		{"delete another project's certificate", false, "acm:DeleteCertificate acm:AddTagsToCertificate", certARN, other},
		{"delete another environment's certificate", false, "acm:DeleteCertificate acm:AddTagsToCertificate", certARN, sibling},
		{"delete a certificate without tags", false, "acm:DeleteCertificate", certARN, none},
		{"take a certificate without tags", false, "acm:AddTagsToCertificate", certARN, send},
		{"take a tag off its certificate", false, "acm:RemoveTagsFromCertificate", certARN, merge(own, keys{"aws:TagKeys": {"rdk:project"}})},
		{"do more with certificates", false, "acm:ImportCertificate acm:ExportCertificate acm:PutAccountConfiguration acm:UpdateCertificateOptions acm:ResendValidationEmail", certARN, own},

		{"take on the role that writes elsewhere", true, "sts:AssumeRole", zoneWriter, none},
		{"take on the role that reads elsewhere", false, "sts:AssumeRole", zoneReader, none},
		{"take on another role there", false, "sts:AssumeRole", "arn:aws:iam::222222222222:role/dns-write-2", none},
		{"take on the same role of another account", false, "sts:AssumeRole", "arn:aws:iam::333333333333:role/dns-write", none},

		// Cognito changes a distribution of AWS's own, which has no tags of anyone's. It asks with
		// this role's credentials, and only then is it allowed.
		{"let Cognito serve its name", true, "cloudfront:UpdateDistribution", cdnARN, serving},
		{"let Cognito serve its name, whatever the distribution", true, "cloudfront:UpdateDistribution", noARN, serving},
		{"let Cognito serve its name, by way of another service", true, "cloudfront:UpdateDistribution", cdnARN, merge(named, keys{"aws:CalledVia": {"cloudformation.amazonaws.com", "cognito-idp.amazonaws.com"}})},
		{"change an untagged CDN itself because it has a name", false, "cloudfront:UpdateDistribution", cdnARN, named},
		{"let another service change an untagged CDN because it has a name", false, "cloudfront:UpdateDistribution", cdnARN, merge(named, via("cloudformation.amazonaws.com"))},
		{"let Cognito change another project's CDN", false, "cloudfront:UpdateDistribution", cdnARN, merge(serving, other)},
		{"let Cognito change another environment's CDN", false, "cloudfront:UpdateDistribution", cdnARN, merge(serving, sibling)},
		{"let Cognito change a CDN that shows only another project", false, "cloudfront:UpdateDistribution", cdnARN, merge(serving, keys{"aws:ResourceTag/rdk:project": {"other"}})},
		{"let Cognito change a CDN that shows only another environment", false, "cloudfront:UpdateDistribution", cdnARN, merge(serving, keys{"aws:ResourceTag/rdk:environment": {"prod"}})},
		{"let Cognito serve a name without having one", false, "cloudfront:UpdateDistribution", cdnARN, merge(serving, keys{firstNameTag: {noName}})},
		{"let Cognito serve a name without saying whether it has one", false, "cloudfront:UpdateDistribution", cdnARN, via("cognito-idp.amazonaws.com")},
		{"do more to a CDN because it has a name", false, "cloudfront:DeleteDistribution cloudfront:TagResource cloudfront:AssociateAlias cloudfront:CreateInvalidation", cdnARN, serving},

		// What the generated Terraform does.
		{"create a function", true, "lambda:CreateFunction lambda:TagResource", fnARN + "acme-dev-api", made},
		{"change a function", true, "lambda:UpdateFunctionCode lambda:UpdateFunctionConfiguration lambda:DeleteFunction", fnARN + "acme-dev-api", own},
		{"add another tag to a function", true, "lambda:TagResource", fnARN + "acme-dev-api", merge(own, purpose)},
		{"create a log group", true, "logs:CreateLogGroup logs:TagResource", logARN + "/acme/dev/api", made},
		{"change a log group", true, "logs:PutRetentionPolicy logs:DeleteLogGroup", logARN + "/acme/dev/api:*", own},
		{"create a bucket", true, "s3:CreateBucket s3:TagResource", bucketARN + "acme-dev-photos-111111111111-us-east-1-an", send},
		{"set up a bucket whose tags do not count yet", true, "s3:PutBucketAbac s3:PutBucketPublicAccessBlock s3:DeleteBucket", bucketARN + "acme-dev-photos", none},
		{"the same once they do", true, "s3:PutBucketAbac s3:PutBucketPublicAccessBlock s3:DeleteBucket s3:PutBucketVersioning", bucketARN + "acme-dev-photos", own},
		{"say which web pages may use a bucket", true, "s3:PutBucketCORS s3:GetBucketCORS", bucketARN + "acme-dev-photos", own},
		{"create a table", true, "dynamodb:CreateTable dynamodb:TagResource", tableARN + "acme-dev-main", made},
		{"change a table", true, tableChanges, tableARN + "acme-dev-main", own},
		{"create a vector bucket", true, "s3vectors:CreateVectorBucket s3vectors:TagResource", vectorARN + "acme-dev-search", made},
		{"delete a vector bucket, which AWS refuses while it has an index", true, "s3vectors:DeleteVectorBucket", vectorARN + "acme-dev-search", own},
		{"change a vector bucket's description tag", true, "s3vectors:TagResource", vectorARN + "acme-dev-search", merge(own, purpose)},
		{"take a tag off a vector bucket", true, "s3vectors:UntagResource", vectorARN + "acme-dev-search", merge(own, keys{"aws:TagKeys": {"Purpose"}})},
		// AWS counts the tags in the request for a new parameter (measured, in DD-26's spec).
		{"publish an address", true, "ssm:PutParameter ssm:AddTagsToResource", publishedARN + "dev/acme/api/url", made},
		{"change an address", true, "ssm:PutParameter ssm:DeleteParameter", publishedARN + "dev/acme/api/url", own},
		{"change an address's description tag", true, "ssm:AddTagsToResource", publishedARN + "dev/acme/api/url", merge(own, purpose)},
		{"take a tag off an address", true, "ssm:RemoveTagsFromResource", publishedARN + "dev/acme/api/url", merge(own, keys{"aws:TagKeys": {"Purpose"}})},
		// AWS counts the tags in the request for a new queue and a new mapping (measured, for DD-23).
		{"create a queue", true, "sqs:CreateQueue sqs:TagQueue", queueARN + "acme-dev-jobs-set-aside", made},
		{"change a queue", true, queueChanges, queueARN + "acme-dev-jobs", own},
		{"say that a queue may go", true, "sqs:TagQueue", queueARN + "acme-dev-jobs", merge(own, keys{"aws:RequestTag/rdk:deletable": {"true"}, "aws:TagKeys": {"rdk:deletable"}})},
		{"take that back", true, "sqs:UntagQueue", queueARN + "acme-dev-jobs", merge(own, deletable, keys{"aws:TagKeys": {"rdk:deletable"}})},
		{"delete a queue that may go", true, "sqs:DeleteQueue", queueARN + "acme-dev-jobs", merge(own, deletable)},
		// The trial (DD-64) showed the tags in the request. If AWS counts them as the new thing's too, that is fine.
		{"create an encryption key", true, "kms:CreateKey", noARN, send},
		{"change an encryption key", true, keyChanges, keyARN + "k", own},
		{"name an encryption key", true, "kms:CreateAlias kms:UpdateAlias kms:DeleteAlias", aliasARN + "acme-dev-mail-key", none},
		{"delete an encryption key that may go, in 30 days", true, "kms:ScheduleKeyDeletion", keyARN + "k", merge(own, deletable, keys{"kms:ScheduleKeyDeletionPendingWindowInDays": {"30"}})},
		{"use an encryption key through DynamoDB", true, keyUse, keyARN + "k", merge(own, keys{"kms:ViaService": {"dynamodb.us-east-1.amazonaws.com"}})},
		{"use an encryption key through EventBridge", true, keyUse, keyARN + "k", merge(own, keys{"kms:ViaService": {"events.us-east-1.amazonaws.com"}})},
		{"let DynamoDB keep the use of an encryption key", true, "kms:CreateGrant", keyARN + "k", merge(own, keys{"kms:ViaService": {"dynamodb.us-east-1.amazonaws.com"}, "kms:GrantIsForAWSResource": {"true"}})},
		{"create an event bus", true, "events:CreateEventBus events:TagResource", busARN + "acme-dev-events/*", send},
		{"create an event bus, if its tags count already", true, "events:CreateEventBus events:TagResource", busARN + "acme-dev-events/*", made},
		{"change an event bus", true, busChanges, busARN + "acme-dev-events/a1", own},
		{"say that an event bus may go", true, "events:TagResource", busARN + "acme-dev-events/a1", merge(own, keys{"aws:RequestTag/rdk:deletable": {"true"}, "aws:TagKeys": {"rdk:deletable"}})},
		{"take back that it may", true, "events:UntagResource", busARN + "acme-dev-events/a1", merge(own, deletable, keys{"aws:TagKeys": {"rdk:deletable"}})},
		{"delete an event bus that may go", true, "events:DeleteEventBus", busARN + "acme-dev-events/a1", merge(own, deletable)},
		// AWS checks what makes a subscriber on the bus and on the subscriber. A change of what it
		// wants is checked on both too.
		{"give the events of a bus to a queue", true, "events:CreateSubscriber events:TagResource", subscriberARN + "acme-dev-reviews-events/*", send},
		{"do so, if the tags count already", true, "events:CreateSubscriber events:TagResource", subscriberARN + "acme-dev-reviews-events/*", made},
		{"do so with its own bus", true, "events:CreateSubscriber events:UpdateSubscriber", busARN + "acme-dev-events/a1", own},
		{"say who may listen to its own bus", true, "events:PutResourcePolicy events:GetResourcePolicy events:DeleteResourcePolicy", busARN + "acme-dev-events/a1", own},
		{"listen to another project's event bus that is shared", true, "events:CreateSubscriber events:UpdateSubscriber", busARN + "billing-dev-events/a1", merge(theirs, shared, send)},
		{"use the encryption key of another project's bus through EventBridge, shared or not any more", true, "kms:Decrypt", keyARN + "k", merge(theirs, forABus, keys{"kms:ViaService": {"events.us-east-1.amazonaws.com"}})},
		// AWS does not show the policy whether a thing without tags is new, so the name holds these.
		{"take an untagged event bus or subscriber with its names", true, "events:TagResource", subscriberARN + "acme-dev-reviews-events/b2", send},
		{"listen to an untagged event bus with its names", true, "events:CreateSubscriber", busARN + "acme-dev-events/a1", send},
		{"change which events a queue gets, or end it", true, subscriberChanges, subscriberARN + "acme-dev-reviews-events/b2", own},
		{"let EventBridge use its role", true, "iam:PassRole", ownRole + "acme-dev-reviews-delivery", keys{"iam:PassedToService": {"events.amazonaws.com"}}},
		// What AWS shows a policy of a schedule is not measured yet: its reference has the tags for the actions,
		// and none for the thing itself.
		{"create a group of schedules", true, "scheduler:CreateScheduleGroup scheduler:TagResource", scheduleGroupARN + "acme-dev-sweep", send},
		{"create a group of schedules, if its tags count already", true, "scheduler:CreateScheduleGroup scheduler:TagResource", scheduleGroupARN + "acme-dev-sweep", made},
		{"change a group's tags, or delete it", true, "scheduler:TagResource scheduler:UntagResource scheduler:DeleteScheduleGroup", scheduleGroupARN + "acme-dev-sweep", own},
		{"change what is in its groups", true, scheduleChanges, scheduleARN + "acme-dev-sweep/acme-dev-sweep-jobs", none},
		{"do so, if AWS counts the group's tags", true, scheduleChanges, scheduleARN + "acme-dev-sweep/acme-dev-sweep-jobs", own},
		{"delete what is in a group with the group", true, "scheduler:DeleteSchedule", scheduleARN + "acme-dev-sweep/*", none},
		{"let EventBridge Scheduler use its role", true, "iam:PassRole", ownRole + "acme-dev-sweep", keys{"iam:PassedToService": {"scheduler.amazonaws.com"}}},
		// What AWS shows a policy of a new step function is not measured yet, so both ways have to do.
		{"create a step function", true, "states:CreateStateMachine states:TagResource", machineARN + "acme-dev-close-account", send},
		{"create a step function, if its tags count already", true, "states:CreateStateMachine states:TagResource", machineARN + "acme-dev-close-account", made},
		{"change a step function", true, machineChanges, machineARN + "acme-dev-close-account", own},
		{"say that a step function may go", true, "states:TagResource", machineARN + "acme-dev-close-account", merge(own, keys{"aws:RequestTag/rdk:deletable": {"true"}, "aws:TagKeys": {"rdk:deletable"}})},
		{"take that back, of a step function", true, "states:UntagResource", machineARN + "acme-dev-close-account", merge(own, deletable, keys{"aws:TagKeys": {"rdk:deletable"}})},
		{"delete a step function that may go", true, "states:DeleteStateMachine", machineARN + "acme-dev-close-account", merge(own, deletable)},
		{"let Step Functions use its role", true, "iam:PassRole", ownRole + "acme-dev-close-account", keys{"iam:PassedToService": {"states.amazonaws.com"}}},
		{"have a table's changes in a stream", true, "dynamodb:UpdateTable", tableARN + "acme-dev-main", own},
		{"read the settings of a secret", true, "secretsmanager:DescribeSecret secretsmanager:GetResourcePolicy", secretARN + "acme-dev-push-key-AbCdEf", own},
		{"create a secret", true, "secretsmanager:CreateSecret secretsmanager:TagResource", secretARN + "acme-dev-push-key", made},
		{"say that a secret may go", true, "secretsmanager:TagResource", secretARN + "acme-dev-push-key-AbCdEf", merge(own, keys{"aws:RequestTag/rdk:deletable": {"true"}, "aws:TagKeys": {"rdk:deletable"}})},
		{"take that back, of a secret", true, "secretsmanager:UntagResource", secretARN + "acme-dev-push-key-AbCdEf", merge(own, deletable, keys{"aws:TagKeys": {"rdk:deletable"}})},
		{"delete a secret that may go", true, "secretsmanager:DeleteSecret", secretARN + "acme-dev-push-key-AbCdEf", merge(own, deletable, thirtyDays)},
		{"give a queue to its function", true, "lambda:CreateEventSourceMapping lambda:TagResource", feedARN, merge(made, toOurs)},
		{"change how its function gets messages", true, "lambda:UpdateEventSourceMapping", feedARN, merge(own, toOurs)},
		{"take a queue from its function", true, "lambda:DeleteEventSourceMapping", feedARN, merge(own, toOurs)},
		// AWS shows IAM no tags for a new alarm, neither its own nor the request's (measured, in
		// DD-26's spec). Tagging it is a check of its own, which counts them.
		{"create an alarm", true, "cloudwatch:PutMetricAlarm", alarmARN + "acme-dev-api-errors", toTopic},
		{"tag it as it is created", true, "cloudwatch:TagResource", alarmARN + "acme-dev-api-errors", made},
		{"create one that tells nobody", true, "cloudwatch:PutMetricAlarm", alarmARN + "acme-dev-api-errors", none},
		{"change an alarm", true, "cloudwatch:PutMetricAlarm", alarmARN + "acme-dev-api-errors", merge(own, toTopic)},
		{"delete an alarm", true, "cloudwatch:DeleteAlarms", alarmARN + "acme-dev-api-errors", own},
		{"change an alarm's description tag", true, "cloudwatch:TagResource", alarmARN + "acme-dev-api-errors", merge(own, purpose)},
		{"make, change and delete a dashboard", true, "cloudwatch:PutDashboard cloudwatch:DeleteDashboards", dashboardARN + "acme-dev-health", none},
		{"change and delete a dashboard that has rdk's tags", true, "cloudwatch:PutDashboard cloudwatch:DeleteDashboards", dashboardARN + "acme-dev-health", own},
		{"take a tag off an alarm", true, "cloudwatch:UntagResource", alarmARN + "acme-dev-api-errors", merge(own, keys{"aws:TagKeys": {"Purpose"}})},
		{"count the errors in a log", true, "logs:PutMetricFilter logs:DeleteMetricFilter", logARN + "/acme/dev/api:*", own},
		{"change a table's description tag", true, "dynamodb:TagResource", tableARN + "acme-dev-main", merge(own, purpose)},
		{"create a role", true, "iam:CreateRole iam:TagRole", ownRole + "acme-dev-api", merge(made, bounded)},
		{"change a role", true, "iam:PutRolePolicy iam:AttachRolePolicy iam:UpdateAssumeRolePolicy iam:DetachRolePolicy iam:DeleteRolePolicy iam:UpdateRole iam:UpdateRoleDescription iam:DeleteRole", ownRole + "acme-dev-api", merge(own, bounded)},
		{"change a role's description tag", true, "iam:TagRole", ownRole + "acme-dev-api", merge(own, purpose)},
		{"give a role to a function", true, "iam:PassRole", ownRole + "acme-dev-api", toLambda},
		{"look for its state, which may not be there yet", true, "s3:ListBucket", stateARN, none},
		{"read and write its state, and lock it", true, "s3:GetObject s3:PutObject", stateARN + "/acme/dev/terraform.tfstate", none},
		{"look for the state of no project, as init does", true, "s3:GetObject", stateARN + "/terraform.tfstate", none},
		{"lock and unlock its state", true, "s3:GetObject s3:PutObject s3:DeleteObject", stateARN + "/acme/dev/terraform.tfstate.tflock", none},
		// Its tags do not count, and only the description changed: the provider
		// sends that tag alone, and before it turns the bucket's ABAC on again.
		{"change the description of a bucket whose tags do not count", true, "s3:TagResource", bucketARN + "acme-dev-photos", purpose},
		{"adopt a bucket that has its name and no tags that count (a stated limit)", true, "s3:TagResource", bucketARN + "acme-dev-photos", send},
		{"adopt another project's bucket whose tags do not count (a stated limit)", true, "s3:TagResource s3:PutBucketAbac", bucketARN + "acme-dev-x-photos", send},
		{"and then change it", true, "s3:PutBucketPolicy", bucketARN + "acme-dev-x-photos", own},
		{"and delete its objects", true, "s3:DeleteObject", bucketARN + "acme-dev-x-photos/a/b", own},

		// A model's profile, which only its tags hold. AWS asks about what it is for too.
		{"create a profile", true, "bedrock:CreateInferenceProfile bedrock:TagResource", profileARN, made},
		{"create one for a model", true, "bedrock:CreateInferenceProfile", modelARN, send},
		{"create one for a cross-region profile", true, "bedrock:CreateInferenceProfile", crossARN, send},
		{"delete a profile", true, "bedrock:DeleteInferenceProfile", profileARN, own},
		{"change the description of a profile", true, "bedrock:TagResource", profileARN, merge(own, purpose)},
		{"remove some other tag of a profile", true, "bedrock:UntagResource", profileARN, merge(own, keys{"aws:TagKeys": {"Purpose"}})},
		{"create a profile untagged", false, "bedrock:CreateInferenceProfile", profileARN, none},
		{"create a profile with only one tag", false, "bedrock:CreateInferenceProfile bedrock:TagResource", profileARN, keys{"aws:RequestTag/rdk:project": {"acme"}, "aws:TagKeys": {"rdk:project"}}},
		{"create a profile with only the other tag", false, "bedrock:CreateInferenceProfile bedrock:TagResource", profileARN, keys{"aws:RequestTag/rdk:environment": {"dev"}, "aws:TagKeys": {"rdk:environment"}}},
		{"create a profile for another project", false, "bedrock:CreateInferenceProfile", profileARN, tags("RequestTag", "other", "dev")},
		{"create a profile for another environment", false, "bedrock:CreateInferenceProfile", profileARN, tags("RequestTag", "acme", "prod")},
		{"change an untagged profile", false, "bedrock:DeleteInferenceProfile", profileARN, none},
		{"take an untagged profile", false, "bedrock:TagResource", profileARN, send},
		{"tag an untagged profile with something else", false, "bedrock:TagResource bedrock:UntagResource", profileARN, purpose},
		{"change another project's profile", false, "bedrock:DeleteInferenceProfile bedrock:TagResource bedrock:UntagResource", profileARN, merge(other, purpose)},
		{"take another project's profile", false, "bedrock:TagResource", profileARN, merge(other, send)},
		{"take another environment's profile", false, "bedrock:TagResource bedrock:DeleteInferenceProfile", profileARN, merge(sibling, send)},
		{"give its profile to another project", false, "bedrock:TagResource", profileARN, merge(own, tags("RequestTag", "other", "dev"))},
		{"give its profile to another environment", false, "bedrock:TagResource", profileARN, merge(own, tags("RequestTag", "acme", "prod"))},
		{"give its profile to another project, spelt otherwise", false, "bedrock:TagResource", profileARN, merge(own, keys{"aws:RequestTag/RDK:Project": {"other"}, "aws:TagKeys": {"RDK:Project"}})},
		{"take a tag off its profile", false, "bedrock:UntagResource", profileARN, merge(own, keys{"aws:TagKeys": {"rdk:environment"}})},
		{"take the project tag off its profile", false, "bedrock:UntagResource", profileARN, merge(own, keys{"aws:TagKeys": {"rdk:project"}})},
		{"change AWS's own cross-region profile", false, "bedrock:DeleteInferenceProfile bedrock:TagResource bedrock:UntagResource", crossARN, none},
		{"call a model", false, "bedrock:InvokeModel bedrock:InvokeModelWithResponseStream", profileARN, own},
		{"call the model behind it", false, "bedrock:InvokeModel bedrock:InvokeModelWithResponseStream", modelARN, keys{"bedrock:InferenceProfileArn": {profileARN}}},
		{"make other things in Bedrock", false, "bedrock:CreateGuardrail bedrock:CreateProvisionedModelThroughput bedrock:PutModelInvocationLoggingConfiguration", profileARN, merge(own, send)},

		// A user pool, which only its tags hold, and what is in it, which has none of its own.
		// The pool is made and changed by the Cloud Control API, which says nothing of the pool.
		{"ask Cloud Control for a change", true, "cloudformation:CreateResource cloudformation:UpdateResource cloudformation:DeleteResource", "*", none},
		{"make a pool", true, "cognito-idp:CreateUserPool", poolsARN, send},
		{"tag it, which AWS checks too", true, "cognito-idp:TagResource", poolARN, made},
		{"change a pool", true, poolChanges, poolARN, own},
		{"change a pool, and send its tags again", true, "cognito-idp:UpdateUserPool", poolARN, made},
		{"change the description of a pool", true, "cognito-idp:TagResource", poolARN, merge(own, purpose)},
		{"remove some other tag of a pool", true, "cognito-idp:UntagResource", poolARN, merge(own, keys{"aws:TagKeys": {"Purpose"}})},
		{"make a pool untagged", false, "cognito-idp:CreateUserPool", poolsARN, none},
		{"make a pool with only one tag", false, "cognito-idp:CreateUserPool cognito-idp:TagResource", poolsARN, keys{"aws:RequestTag/rdk:project": {"acme"}, "aws:TagKeys": {"rdk:project"}}},
		{"make a pool with only the other tag", false, "cognito-idp:CreateUserPool cognito-idp:TagResource", poolsARN, keys{"aws:RequestTag/rdk:environment": {"dev"}, "aws:TagKeys": {"rdk:environment"}}},
		{"make a pool for another project", false, "cognito-idp:CreateUserPool", poolsARN, tags("RequestTag", "other", "dev")},
		{"make a pool for another environment", false, "cognito-idp:CreateUserPool", poolsARN, tags("RequestTag", "acme", "prod")},
		{"change an untagged pool", false, poolChanges, poolARN, none},
		{"change a pool with only one of the tags", false, poolChanges, poolARN, keys{"aws:ResourceTag/rdk:project": {"acme"}}},
		{"change a pool with only the other tag", false, poolChanges, poolARN, keys{"aws:ResourceTag/rdk:environment": {"dev"}}},
		{"change another project's pool", false, poolChanges, poolARN, other},
		{"change another environment's pool", false, poolChanges, poolARN, sibling},
		// Whose tests may log in to it (DD-63), which opens the project's own pools and no other.
		{"open its pool to other projects' tests", true, "cognito-idp:TagResource cognito-idp:UpdateUserPool", poolARN, merge(own, opens)},
		{"open it to them when it makes it", true, "cognito-idp:CreateUserPool", poolsARN, merge(send, opens)},
		{"close it to them again", true, "cognito-idp:UntagResource", poolARN, merge(own, keys{"aws:TagKeys": {"rdk:test-logins-for"}})},
		{"open another project's pool", false, "cognito-idp:TagResource cognito-idp:UpdateUserPool", poolARN, merge(other, opens)},
		{"open one that lets its tests in further", false, "cognito-idp:TagResource cognito-idp:UntagResource cognito-idp:UpdateUserPool " + testSecrets, poolARN, merge(other, opens, keys{"aws:ResourceTag/rdk:test-logins-for": {"/acme/"}})},
		{"open another environment's pool", false, "cognito-idp:TagResource cognito-idp:UpdateUserPool", poolARN, merge(sibling, opens)},
		{"open an untagged pool", false, "cognito-idp:TagResource cognito-idp:UpdateUserPool", poolARN, opens},
		{"take an untagged pool", false, "cognito-idp:TagResource cognito-idp:UpdateUserPool", poolARN, send},
		{"tag an untagged pool with something else", false, "cognito-idp:TagResource cognito-idp:UntagResource", poolARN, purpose},
		{"take another project's pool", false, "cognito-idp:TagResource cognito-idp:UpdateUserPool", poolARN, merge(other, send)},
		{"take another environment's pool", false, "cognito-idp:TagResource cognito-idp:UpdateUserPool", poolARN, merge(sibling, send)},
		{"give its pool to another project", false, "cognito-idp:TagResource cognito-idp:UpdateUserPool", poolARN, merge(own, tags("RequestTag", "other", "dev"))},
		{"give its pool to another environment", false, "cognito-idp:TagResource cognito-idp:UpdateUserPool", poolARN, merge(own, tags("RequestTag", "acme", "prod"))},
		{"take the project tag off its pool", false, "cognito-idp:UntagResource", poolARN, merge(own, keys{"aws:TagKeys": {"rdk:project"}})},
		{"take the environment tag off its pool", false, "cognito-idp:UntagResource", poolARN, merge(own, keys{"aws:TagKeys": {"rdk:environment"}})},
		{"add, change or log in a user of its pool", false, "cognito-idp:AdminCreateUser cognito-idp:AdminSetUserPassword cognito-idp:AdminUpdateUserAttributes cognito-idp:AdminDeleteUser cognito-idp:AdminInitiateAuth cognito-idp:AdminAddUserToGroup cognito-idp:CreateUserImportJob", poolARN, own},
		{"let another service log people in to its pool, or run code in it", false, "cognito-idp:CreateIdentityProvider cognito-idp:DescribeIdentityProvider cognito-idp:AddCustomAttributes cognito-idp:SetRiskConfiguration cognito-idp:SetLogDeliveryConfiguration", poolARN, own},
		{"make a login for AWS itself", false, "cognito-identity:CreateIdentityPool cognito-identity:SetIdentityPoolRoles", "*", made},
		{"make other things with CloudFormation", false, "cloudformation:CreateStack cloudformation:CreateStackSet cloudformation:RegisterType cloudformation:ActivateType cloudformation:SetTypeConfiguration cloudformation:CancelResourceRequest cloudformation:ListResourceRequests cloudformation:ListResources", "*", merge(own, send)},

		// An HTTP API, which only its tags hold, and what is in it, which has none of its own.
		{"create an API", true, "apigateway:POST", apisARN, send},
		{"tag it, which AWS checks here too", true, "apigateway:POST apigateway:PUT apigateway:DELETE", apiTags, none},
		{"change an API", true, "apigateway:PATCH apigateway:DELETE", apiARN, own},
		{"say that no web page may make an API's calls any more", true, "apigateway:DELETE", apiARN + "/cors", own},
		{"say that of another project's API", false, "apigateway:DELETE", apiARN + "/cors", other},
		{"make its calls", true, "apigateway:POST", apiARN + "/routes", merge(own, checkedBy("AWS_IAM"))},
		{"make its integrations", true, "apigateway:POST", apiARN + "/integrations", own},
		{"change its calls", true, "apigateway:PATCH", apiARN + "/routes/abc", merge(own, checkedBy("AWS_IAM"))},
		{"change and delete them, with nothing of who checks", true, "apigateway:PATCH apigateway:DELETE", apiARN + "/routes/abc", own},
		{"change its integrations", true, "apigateway:PATCH apigateway:DELETE", apiARN + "/integrations/abc", own},
		// Each API has one open route, for its document (DD-48), and AWS shows IAM no path. So
		// nothing here holds the role to that one: rdk apply and the module do. For a new route
		// that does not say who checks it, AWS has a value that is not AWS_IAM, as it was refused
		// in the live test of DD-39: its default is NONE.
		{"make an open call, or one that does not say", true, "apigateway:POST", apiARN + "/routes", merge(own, checkedBy("NONE"))},
		{"open a call that is there", true, "apigateway:PATCH", apiARN + "/routes/abc", merge(own, checkedBy("NONE"))},
		{"make an open call in another project's API", false, "apigateway:POST apigateway:PATCH", apiARN + "/routes", merge(other, checkedBy("NONE"))},
		{"make an open call in another environment's API", false, "apigateway:POST apigateway:PATCH", apiARN + "/routes", merge(sibling, checkedBy("NONE"))},
		{"make an open call in an untagged API", false, "apigateway:POST apigateway:PATCH", apiARN + "/routes", checkedBy("NONE")},
		{"make a call that takes a login token", true, "apigateway:POST", apiARN + "/routes", merge(own, checkedBy("JWT"))},
		{"change a call to take a login token", true, "apigateway:PATCH", apiARN + "/routes/abc", merge(own, checkedBy("JWT"))},
		{"make, change and delete the check of login tokens", true, "apigateway:POST apigateway:PATCH apigateway:DELETE", apiARN + "/authorizers/abc", own},
		{"make the check of login tokens in another project's API", false, "apigateway:POST apigateway:PATCH apigateway:DELETE", apiARN + "/authorizers", other},
		{"make a call with a login token in another project's API", false, "apigateway:POST apigateway:PATCH", apiARN + "/routes", merge(other, checkedBy("JWT"))},
		{"make a call with a login token together with an open one", true, "apigateway:POST", apiARN + "/routes", merge(own, checkedBy("JWT", "NONE"))},
		{"make a call that a function of the user's checks", false, "apigateway:POST apigateway:PATCH", apiARN + "/routes", merge(own, checkedBy("CUSTOM"))},
		{"make an open call together with one that a function of the user's checks", false, "apigateway:POST", apiARN + "/routes", merge(own, checkedBy("NONE", "CUSTOM"))},
		{"make many calls, of which one is open", true, "apigateway:POST", apiARN + "/routes", merge(own, checkedBy("AWS_IAM", "NONE"))},
		// AWS makes such an API with an open route, and let the role do it in the live test.
		{"create an API together with an open call, which nothing here stops", true, "apigateway:POST", apisARN, send},
		{"make a checked call in another project's API", false, "apigateway:POST apigateway:PATCH", apiARN + "/routes", merge(other, checkedBy("AWS_IAM"))},
		{"make its stage, without tags", true, "apigateway:POST", apiARN + "/stages", own},
		{"change its stage", true, "apigateway:PATCH apigateway:DELETE", apiARN + "/stages/$default", own},
		{"change some other tag of an API", true, "apigateway:PATCH", apiARN, merge(own, purpose)},
		{"give its stage a log, change it and take it off", true, delivery, account, via("apigateway.amazonaws.com")},
		{"let AWS write to its own log group", true, "logs:PutResourcePolicy logs:DescribeResourcePolicies", logARN + "/acme/dev/api", own},
		{"make its stage with tags", false, "apigateway:POST", apiARN + "/stages", made},
		{"put a stage with its own tags on another project's API", false, "apigateway:POST", apiARN + "/stages", merge(other, send)},
		{"put a stage with its own tags on an untagged API", false, "apigateway:POST", apiARN + "/stages", send},
		{"put a stage on another project's API", false, "apigateway:POST", apiARN + "/stages", other},
		{"put a stage on another environment's API", false, "apigateway:POST", apiARN + "/stages", sibling},
		{"put a stage with some other tag on another project's API", false, "apigateway:POST", apiARN + "/stages", merge(other, purpose)},
		{"create an API untagged", false, "apigateway:POST", apisARN, none},
		{"create an API with only one tag", false, "apigateway:POST", apisARN, keys{"aws:RequestTag/rdk:project": {"acme"}, "aws:TagKeys": {"rdk:project"}}},
		{"create an API with only the other tag", false, "apigateway:POST", apisARN, keys{"aws:RequestTag/rdk:environment": {"dev"}, "aws:TagKeys": {"rdk:environment"}}},
		{"create an API for another project", false, "apigateway:POST", apisARN, tags("RequestTag", "other", "dev")},
		{"create an API for another environment", false, "apigateway:POST", apisARN, tags("RequestTag", "acme", "prod")},
		{"change an untagged API", false, "apigateway:POST apigateway:PATCH apigateway:DELETE", apiARN + "/routes", none},
		{"change another project's API", false, "apigateway:POST apigateway:PATCH apigateway:DELETE", apiARN + "/routes", other},
		{"change another environment's API", false, "apigateway:POST apigateway:PATCH apigateway:DELETE", apiARN + "/routes", sibling},
		{"take an untagged API", false, "apigateway:PATCH", apiARN, send},
		{"take another project's API", false, "apigateway:PATCH", apiARN, merge(other, send)},
		{"give its API to another project", false, "apigateway:PATCH", apiARN, merge(own, tags("RequestTag", "other", "dev"))},
		{"give its API to another environment", false, "apigateway:PATCH", apiARN, merge(own, tags("RequestTag", "acme", "prod"))},
		{"take a tag off its API", false, "apigateway:PATCH", apiARN, merge(own, keys{"aws:TagKeys": {"rdk:environment"}})},
		{"replace an API with a document that rdk did not read", false, "apigateway:PUT", apiARN, own},
		{"create an API from one", false, "apigateway:PUT", apisARN, send},
		{"make other things in API Gateway", false, "apigateway:POST apigateway:PUT apigateway:PATCH apigateway:DELETE", "arn:aws:apigateway:us-east-1::/restapis", made},
		// A name of an API's own (DD-69). The one that makes it has no name in its ARN.
		{"make a name for an API", true, "apigateway:POST", apiNamesARN, send},
		{"change a name, and delete it", true, "apigateway:PATCH apigateway:DELETE", apiNamesARN + "/api.example.com", own},
		{"say which API a name leads to, change that and end it", true, "apigateway:POST apigateway:PATCH apigateway:DELETE", apiNamesARN + "/api.example.com/apimappings/abc", own},
		{"make a name untagged", false, "apigateway:POST", apiNamesARN, none},
		{"make a name with only one tag", false, "apigateway:POST", apiNamesARN, keys{"aws:RequestTag/rdk:project": {"acme"}, "aws:TagKeys": {"rdk:project"}}},
		{"make a name for another project", false, "apigateway:POST", apiNamesARN, tags("RequestTag", "other", "dev")},
		{"make a name for another environment", false, "apigateway:POST", apiNamesARN, tags("RequestTag", "acme", "prod")},
		{"change another project's name", false, "apigateway:POST apigateway:PATCH apigateway:DELETE", apiNamesARN + "/api.example.com", other},
		{"change another environment's name", false, "apigateway:POST apigateway:PATCH apigateway:DELETE", apiNamesARN + "/api.example.com", sibling},
		{"change a name that nobody tagged", false, "apigateway:POST apigateway:PATCH apigateway:DELETE", apiNamesARN + "/api.example.com", none},
		{"take another project's name", false, "apigateway:PATCH", apiNamesARN + "/api.example.com", merge(other, send)},
		{"give its name to another project", false, "apigateway:PATCH", apiNamesARN + "/api.example.com", merge(own, tags("RequestTag", "other", "dev"))},
		{"lead another project's name to its API", false, "apigateway:POST", apiNamesARN + "/api.example.com/apimappings", other},
		{"let another account use a name", false, "apigateway:UpdateDomainNamePolicy apigateway:PUT", apiNamesARN + "/api.example.com", own},
		{"make the role that AWS needs for a name, which bootstrap.sh does", false, "iam:CreateServiceLinkedRole", "arn:aws:iam::111111111111:role/aws-service-role/ops.apigateway.amazonaws.com/AWSServiceRoleForAPIGateway", merge(own, send)},
		{"change the account's settings, such as the role for logs", false, "apigateway:PATCH", "arn:aws:apigateway:us-east-1::/account", own},
		{"make a key for an API", false, "apigateway:POST apigateway:GET", "arn:aws:apigateway:us-east-1::/apikeys", made},
		{"call an API", false, "execute-api:Invoke execute-api:ManageConnections", callARN + "/$default/GET/x", own},
		{"change what sends logs, itself", false, delivery, account, merge(own, send)},
		{"change it through another service", false, delivery, account, merge(own, via("cloudformation.amazonaws.com"))},
		{"let a service write to any log group", false, "logs:PutResourcePolicy logs:DeleteResourcePolicy", "arn:aws:logs:us-east-1:111111111111:*", merge(own, send, via("apigateway.amazonaws.com"))},
		{"let AWS write to another project's log group", false, "logs:PutResourcePolicy", logARN + "/other/dev/api", merge(other, via("apigateway.amazonaws.com"))},

		// Creating without both tags, or with a wrong one, or elsewhere.
		{"create untagged", false, "lambda:CreateFunction", fnARN + "acme-dev-api", none},
		{"create a bucket untagged, as the provider retries", false, "s3:CreateBucket", bucketARN + "acme-dev-photos", none},
		{"create a log group untagged", false, "logs:CreateLogGroup", logARN + "/acme/dev/api", none},
		{"create a role untagged", false, "iam:CreateRole", ownRole + "acme-dev-api", bounded},
		{"create with one tag", false, "lambda:CreateFunction", fnARN + "acme-dev-api", keys{"aws:RequestTag/rdk:project": {"acme"}}},
		// ChangeOwn asks for the tags on the resource, and these have none there but
		// what the request gives them.
		{"create with only the project tag", false, "dynamodb:CreateTable lambda:CreateFunction logs:CreateLogGroup iam:CreateRole s3:CreateBucket", "*", merge(bounded, keys{"aws:RequestTag/rdk:project": {"acme"}, "aws:TagKeys": {"rdk:project"}})},
		{"create with only the environment tag", false, "dynamodb:CreateTable lambda:CreateFunction logs:CreateLogGroup iam:CreateRole s3:CreateBucket", "*", merge(bounded, keys{"aws:RequestTag/rdk:environment": {"dev"}, "aws:TagKeys": {"rdk:environment"}})},
		{"create with only another tag", false, "dynamodb:CreateTable lambda:CreateFunction logs:CreateLogGroup iam:CreateRole s3:CreateBucket", "*", merge(bounded, purpose)},
		{"create for another project", false, "dynamodb:CreateTable lambda:CreateFunction logs:CreateLogGroup iam:CreateRole s3:CreateBucket", "*", merge(bounded, tags("RequestTag", "other", "dev"))},
		{"create for another environment, whatever is created", false, "dynamodb:CreateTable lambda:CreateFunction logs:CreateLogGroup iam:CreateRole s3:CreateBucket", "*", merge(bounded, tags("RequestTag", "acme", "prod"))},
		{"create for another environment", false, "lambda:CreateFunction lambda:TagResource", fnARN + "acme-dev-api", tags("RequestTag", "acme", "prod")},
		{"create under another name", false, "lambda:CreateFunction", fnARN + "acme-prod-api", send},

		// Execution roles: only in their path, and only with the boundary.
		{"create a role with no boundary", false, "iam:CreateRole", ownRole + "acme-dev-api", send},
		{"create a role with another boundary", false, "iam:CreateRole", ownRole + "acme-dev-api", merge(send, wrong)},
		{"create a role with another environment's boundary", false, "iam:CreateRole", ownRole + "acme-dev-api", merge(send, keys{"iam:PermissionsBoundary": {policyARN + "acme-prod-rdk-boundary"}})},
		{"create a role outside the path", false, "iam:CreateRole", roleARN + "acme-dev-api", merge(send, bounded)},
		{"create a role in another project's or environment's path", false, "iam:CreateRole", roleARN + "rdk/acme-dev/x/acme-dev-x-api", merge(send, bounded)},
		{"create a role in a path that only begins the same", false, "iam:CreateRole", roleARN + "rdk/acme/dev-x/acme-dev-x-api", merge(send, bounded)},
		// Role names are unique in the account whatever the path, so another
		// project's name could be taken, or one that a trust policy still names.
		{"create a role with another name inside the path", false, "iam:CreateRole iam:TagRole", ownRole + "payroll-prod-api", merge(made, bounded)},
		{"tag a role with another name inside the path", false, "iam:TagRole iam:UntagRole", ownRole + "payroll-prod-api", merge(own, purpose)},
		{"change a role with another name inside the path", false, changeRole, ownRole + "payroll-prod-api", merge(own, bounded)},
		{"pass a role with another name inside the path", false, "iam:PassRole", ownRole + "payroll-prod-api", toLambda},
		// Terraform changes no role that is gone: it reads first, drops it, and makes a new
		// one, for which IAM has the path from the request. So only the reads are allowed.
		{"change a role that is not there, or one with no path", false, "iam:CreateRole iam:TagRole iam:PassRole " + changeRole, gone(ownRole + "acme-dev-api"), bounded},
		{"change a role with no boundary", false, changeRole, ownRole + "acme-dev-api", own},
		{"change a role with another boundary", false, changeRole, ownRole + "acme-dev-api", merge(own, wrong)},
		{"change a role outside the path", false, changeRole + " iam:TagRole", roleARN + "acme-dev-api", merge(own, send, bounded)},
		{"change a role's boundary, even to the same one", false, "iam:PutRolePermissionsBoundary iam:DeleteRolePermissionsBoundary", ownRole + "acme-dev-api", merge(own, bounded)},
		{"change the boundary policy", false, "iam:CreatePolicyVersion iam:SetDefaultPolicyVersion iam:DeletePolicyVersion iam:DeletePolicy iam:TagPolicy iam:UntagPolicy", boundary, merge(own, send)},
		{"become another role", false, "sts:AssumeRole sts:TagSession", ownRole + "acme-dev-api", merge(own, bounded)},

		// Other projects and environments, names overlapping or not.
		{"change another project's function", false, "lambda:UpdateFunctionCode lambda:DeleteFunction", fnARN + "acme-dev-x-api", other},
		{"take another project's function", false, "lambda:TagResource", fnARN + "acme-dev-x-api", merge(other, send)},
		{"change another project's bucket", false, "s3:DeleteBucket s3:PutBucketAbac s3:PutBucketPolicy", bucketARN + "acme-dev-x-photos", other},
		{"tag another project's bucket", false, "s3:TagResource", bucketARN + "acme-dev-x-photos", merge(other, purpose)},
		// Whatever tags it has, a name that is not this environment's is refused.
		{"change a function by its tags alone", false, "lambda:UpdateFunctionCode lambda:DeleteFunction", fnARN + "photos-api", own},
		{"change a log group by its tags alone", false, "logs:DeleteLogGroup logs:PutRetentionPolicy", logARN + "/photos/dev/api", own},
		{"change a bucket by its tags alone", false, "s3:DeleteBucket s3:PutBucketPolicy", bucketARN + "photos", own},
		{"change another environment's bucket by its tags alone", false, "s3:CreateBucket s3:DeleteBucket s3:PutBucketAbac s3:PutBucketPolicy s3:PutBucketVersioning s3:TagResource", bucketARN + "acme-prod-photos", made},
		{"write another environment's object by its tags alone", false, "s3:PutObject s3:DeleteObject", bucketARN + "acme-prod-photos/key", own},
		{"read or write an object by its bucket's tags alone", false, "s3:PutObject s3:DeleteObject", bucketARN + "photos/key", own},
		{"create a log group with another name", false, "logs:CreateLogGroup logs:TagResource", logARN + "/photos/dev/api", made},
		{"tag a function with another name as if new", false, "lambda:TagResource", fnARN + "photos-api", made},
		{"create a bucket with another name", false, "s3:CreateBucket s3:TagResource", bucketARN + "photos", send},
		{"tag a bucket with another name", false, "s3:TagResource", bucketARN + "photos", purpose},
		{"change another project's role", false, "iam:PutRolePolicy iam:AttachRolePolicy iam:UpdateAssumeRolePolicy iam:DeleteRole iam:DetachRolePolicy", roleARN + "rdk/acme-dev/x/acme-dev-x-api", merge(other, bounded)},
		{"take another project's role", false, "iam:TagRole", roleARN + "rdk/acme-dev/x/acme-dev-x-api", merge(other, send)},
		{"change another environment's log group", false, "logs:DeleteLogGroup", logARN + "/acme/prod/api", sibling},

		// What something else made, with a name that fits and no tags. Its code
		// could run with a role that no boundary limits.
		{"take an untagged function", false, "lambda:TagResource", fnARN + "acme-dev-api", send},
		{"take an untagged log group", false, "logs:TagResource logs:TagLogGroup", logARN + "/acme/dev/api", send},
		{"take an untagged role", false, "iam:TagRole", ownRole + "acme-dev-api", merge(send, bounded)},
		{"take one that has only one of the tags", false, "dynamodb:TagResource lambda:TagResource logs:TagResource logs:TagLogGroup iam:TagRole", "*", merge(send, keys{"aws:ResourceTag/rdk:project": {"acme"}})},
		{"take one that has only the other tag", false, "dynamodb:TagResource lambda:TagResource logs:TagResource logs:TagLogGroup iam:TagRole", "*", merge(send, keys{"aws:ResourceTag/rdk:environment": {"dev"}})},
		{"take one with other tags", false, "dynamodb:TagResource lambda:TagResource logs:TagResource logs:TagLogGroup iam:TagRole", "*", merge(send, keys{"aws:ResourceTag/Purpose": {"payroll"}})},
		{"tag an untagged one with something else", false, "dynamodb:TagResource lambda:TagResource logs:TagResource logs:TagLogGroup iam:TagRole", "*", purpose},
		{"change an untagged function", false, "lambda:UpdateFunctionCode lambda:UpdateFunctionConfiguration lambda:InvokeFunction", fnARN + "acme-dev-api", none},
		{"change an untagged log group", false, "logs:DeleteLogGroup logs:PutRetentionPolicy", logARN + "/acme/dev/api", none},
		{"change an untagged role", false, changeRole, ownRole + "acme-dev-api", bounded},
		{"write to a bucket whose tags do not count", false, "s3:PutBucketPolicy s3:PutObject", bucketARN + "acme-dev-photos", none},

		// Its own tags are what everything rests on.
		{"change the project tag", false, "dynamodb:TagResource lambda:TagResource logs:TagResource logs:TagLogGroup s3:TagResource iam:TagRole", "*", merge(own, tags("RequestTag", "other", "dev"))},
		// IAM ignores the case of the tag's key in a condition.
		{"change the project tag, spelt otherwise", false, "dynamodb:TagResource lambda:TagResource logs:TagResource logs:TagLogGroup s3:TagResource iam:TagRole", "*", merge(own, keys{"aws:RequestTag/RDK:Project": {"other"}, "aws:TagKeys": {"RDK:Project"}})},
		{"change the environment tag, spelt otherwise", false, "dynamodb:TagResource lambda:TagResource logs:TagResource logs:TagLogGroup s3:TagResource iam:TagRole", "*", merge(own, keys{"aws:RequestTag/RDK:Environment": {"prod"}, "aws:TagKeys": {"RDK:Environment"}})},
		{"give a bucket whose tags do not count a wrong project tag", false, "s3:TagResource", bucketARN + "acme-dev-photos", tags("RequestTag", "other", "dev")},
		{"change the environment tag", false, "dynamodb:TagResource lambda:TagResource logs:TagResource logs:TagLogGroup s3:TagResource iam:TagRole", "*", merge(own, tags("RequestTag", "acme", "prod"))},
		{"give a bucket whose tags do not count a wrong environment tag", false, "s3:TagResource", bucketARN + "acme-dev-photos", tags("RequestTag", "acme", "prod")},
		{"remove a tag", false, "dynamodb:UntagResource lambda:UntagResource logs:UntagResource logs:UntagLogGroup s3:UntagResource iam:UntagRole", "*", merge(own, keys{"aws:TagKeys": {"RDK:Project"}})},
		{"remove some other tag", true, "dynamodb:UntagResource lambda:UntagResource iam:UntagRole", "*", merge(own, keys{"aws:TagKeys": {"Purpose"}})},
		{"replace a bucket's tags where they cannot be checked", false, "s3:PutBucketTagging", bucketARN + "acme-dev-photos", own},

		{"delete a locked file, or shorten its lock", false, "s3:BypassGovernanceRetention", bucketARN + "acme-dev-photos/a", own},
		{"set how long a bucket locks its files", true, "s3:PutBucketObjectLockConfiguration", bucketARN + "acme-dev-photos", own},

		// Passing roles.
		{"pass a role to another service", false, "iam:PassRole", ownRole + "acme-dev-api", keys{"iam:PassedToService": {"ec2.amazonaws.com"}}},
		{"pass a role with another name", false, "iam:PassRole", roleARN + "admin", toLambda},
		{"pass a role with its names outside the path", false, "iam:PassRole", roleARN + "acme-dev-api", toLambda},
		{"pass another project's role whose names overlap", false, "iam:PassRole", roleARN + "rdk/acme-dev/x/acme-dev-x-api", toLambda},
		{"pass its own role", false, "iam:PassRole", roleARN + "acme-dev-rdk-apply", merge(own, toLambda)},

		// rdk's own things, which carry this project's tags and name too.
		{"change its own role", false, "iam:PutRolePolicy iam:AttachRolePolicy iam:DetachRolePolicy iam:DeleteRolePolicy iam:UpdateAssumeRolePolicy iam:UpdateRole iam:TagRole iam:UntagRole iam:DeleteRole iam:PutRolePermissionsBoundary iam:DeleteRolePermissionsBoundary", roleARN + "acme-dev-rdk-apply", merge(own, send)},
		{"change the plan role", false, "iam:PutRolePolicy iam:AttachRolePolicy iam:UpdateAssumeRolePolicy iam:DeleteRole iam:TagRole", roleARN + "acme-dev-rdk-plan", merge(own, send)},
		{"change a bootstrap stack", false, "cloudformation:UpdateStack cloudformation:DeleteStack cloudformation:CreateChangeSet cloudformation:ExecuteChangeSet cloudformation:SetStackPolicy cloudformation:UpdateTerminationProtection", stackARN + "acme-dev-rdk-bootstrap/1", own},
		{"change the OIDC provider", false, "iam:DeleteOpenIDConnectProvider iam:AddClientIDToOpenIDConnectProvider iam:UpdateOpenIDConnectProviderThumbprint iam:TagOpenIDConnectProvider", oidcARN, none},
		{"change the state bucket", false, "s3:DeleteBucket s3:PutBucketPolicy s3:DeleteBucketPolicy s3:PutLifecycleConfiguration s3:PutBucketVersioning s3:PutBucketAbac s3:TagResource", stateARN, merge(own, send)},
		{"delete its state", false, "s3:DeleteObject s3:DeleteObjectVersion", stateARN + "/acme/dev/terraform.tfstate", none},
		{"use a key beside its state", false, "s3:PutObject s3:DeleteObject", stateARN + "/acme/dev/terraform.tfstate.backup", none},
		{"use a key beside its state, by the same path", false, "s3:PutObject s3:DeleteObject", stateARN + "/acme/dev/other", none},
		{"use a key beside its lock", false, "s3:PutObject s3:DeleteObject", stateARN + "/acme/dev/terraform.tfstate.tflock2", none},
		{"write the state of no project, which it may look for", false, "s3:PutObject s3:DeleteObject", stateARN + "/terraform.tfstate", none},
		{"write another environment's state", false, "s3:PutObject", stateARN + "/acme/prod/terraform.tfstate", none},

		// Tables: the settings and never the rows, by any way.
		{"write rows, which can return the old ones", false, "dynamodb:PutItem dynamodb:UpdateItem dynamodb:DeleteItem dynamodb:BatchWriteItem dynamodb:PartiQLInsert dynamodb:PartiQLUpdate dynamodb:PartiQLDelete dynamodb:BulkPutItems", "*", merge(own, send)},
		{"read rows", false, "dynamodb:GetItem dynamodb:BatchGetItem dynamodb:Query dynamodb:Scan dynamodb:ConditionCheckItem dynamodb:PartiQLSelect dynamodb:GetRecords", "*", merge(own, send)},
		{"copy rows to where it can read them", false, "dynamodb:ExportTableToPointInTime dynamodb:CreateBackup dynamodb:RestoreTableFromBackup dynamodb:RestoreTableToPointInTime dynamodb:EnableKinesisStreamingDestination dynamodb:CreateTableReplica dynamodb:CreateGlobalTable dynamodb:AssociateTableReplica dynamodb:ImportTable dynamodb:StartBulkOperation", "*", merge(own, send)},
		{"share a table with another account", false, "dynamodb:PutResourcePolicy dynamodb:DeleteResourcePolicy", "*", merge(own, send)},
		{"turn off control by tags", false, "dynamodb:UpdateAbacStatus", "*", merge(own, send)},
		{"create a table untagged", false, "dynamodb:CreateTable", tableARN + "acme-dev-main", none},
		{"create a table with another name", false, "dynamodb:CreateTable dynamodb:TagResource", tableARN + "acme-prod-main", made},
		{"change an untagged table", false, tableChanges, tableARN + "acme-dev-main", none},
		{"take an untagged table", false, "dynamodb:TagResource", tableARN + "acme-dev-main", send},
		{"change a table by its tags alone", false, tableChanges, tableARN + "payroll", own},
		{"change another project's table whose name overlaps", false, tableChanges, tableARN + "acme-dev-x-main", other},
		{"change another environment's table", false, tableChanges, tableARN + "acme-prod-main", sibling},

		// Vector buckets: never an index, whose ARN the bucket's pattern matches too, whichever tags count.
		{"use, make or delete an index", false, indexUses, vectorARN + "acme-dev-search/index/notes", merge(own, send, ofBucket)},
		{"tag an index", false, "s3vectors:TagResource s3vectors:UntagResource", vectorARN + "acme-dev-search/index/notes", merge(ofBucket, purpose)},
		{"see which indexes there are", false, "s3vectors:ListIndexes", vectorARN + "acme-dev-search", merge(own, ofBucket)},
		{"let someone into a vector bucket, or change what rdk does not", false, "s3vectors:PutVectorBucketPolicy s3vectors:DeleteVectorBucketPolicy s3vectors:PutVectorBucketLogging s3vectors:PutVectorBucketDefaultIndexMode", vectorARN + "acme-dev-search", merge(own, ofBucket)},
		{"create a vector bucket untagged", false, "s3vectors:CreateVectorBucket", vectorARN + "acme-dev-search", none},
		{"create a vector bucket with another name", false, "s3vectors:CreateVectorBucket s3vectors:TagResource", vectorARN + "acme-prod-search", made},
		{"take an untagged vector bucket", false, "s3vectors:TagResource", vectorARN + "acme-dev-search", send},
		{"delete an untagged vector bucket", false, "s3vectors:DeleteVectorBucket", vectorARN + "acme-dev-search", none},
		{"delete a vector bucket by its tags alone", false, "s3vectors:DeleteVectorBucket", vectorARN + "payroll", own},
		{"delete another project's vector bucket whose name overlaps", false, "s3vectors:DeleteVectorBucket", vectorARN + "acme-dev-x-search", other},
		{"delete another environment's vector bucket", false, "s3vectors:DeleteVectorBucket", vectorARN + "acme-prod-search", sibling},

		// Queues: the settings and never the messages. One goes only once it says that it may.
		{"touch the messages of a queue", false, messages, queueARN + "acme-dev-jobs", merge(own, deletable)},
		{"read or set a secret, or say who may", false, secretValues, secretARN + "acme-dev-push-key-AbCdEf", merge(own, deletable)},
		{"delete a secret that does not say it may go", false, "secretsmanager:DeleteSecret", secretARN + "acme-dev-push-key-AbCdEf", merge(own, thirtyDays)},
		{"delete a secret at once", false, "secretsmanager:DeleteSecret", secretARN + "acme-dev-push-key-AbCdEf", merge(own, deletable, keys{"secretsmanager:ForceDeleteWithoutRecovery": {"true"}})},
		{"delete a secret sooner", false, "secretsmanager:DeleteSecret", secretARN + "acme-dev-push-key-AbCdEf", merge(own, deletable, keys{"secretsmanager:RecoveryWindowInDays": {"7"}})},
		{"delete another project's secret that may go", false, "secretsmanager:DeleteSecret", secretARN + "acme-dev-x-key-AbCdEf", merge(other, deletable, thirtyDays)},
		{"delete another environment's secret that may go", false, "secretsmanager:DeleteSecret", secretARN + "acme-dev-push-key-AbCdEf", merge(sibling, deletable, thirtyDays)},
		{"delete a secret by its tags alone", false, "secretsmanager:DeleteSecret secretsmanager:TagResource secretsmanager:UntagResource", secretARN + "payroll-AbCdEf", merge(own, deletable, thirtyDays)},
		{"create a secret untagged", false, "secretsmanager:CreateSecret", secretARN + "acme-dev-push-key", none},
		{"create a secret with another name", false, "secretsmanager:CreateSecret secretsmanager:TagResource", secretARN + "acme-prod-push-key", made},
		{"take an untagged secret", false, "secretsmanager:TagResource", secretARN + "acme-dev-push-key-AbCdEf", send},
		{"change the tags of another project's secret", false, "secretsmanager:TagResource secretsmanager:UntagResource", secretARN + "acme-dev-x-key-AbCdEf", other},
		{"delete a queue that does not say it may go", false, "sqs:DeleteQueue", queueARN + "acme-dev-jobs", own},
		{"delete a queue that says it may not", false, "sqs:DeleteQueue", queueARN + "acme-dev-jobs", merge(own, keys{"aws:ResourceTag/rdk:deletable": {"false"}})},
		{"delete another project's queue that may go", false, "sqs:DeleteQueue", queueARN + "acme-dev-x-jobs", merge(other, deletable)},
		{"delete another environment's queue that may go", false, "sqs:DeleteQueue", queueARN + "acme-dev-jobs", merge(sibling, deletable)},
		{"delete a queue by its tags alone", false, "sqs:DeleteQueue " + queueChanges, queueARN + "payroll", merge(own, deletable)},
		// Event buses, likewise: never an event.
		{"create an encryption key untagged, or with one of the tags", false, "kms:CreateKey", noARN, keys{"aws:RequestTag/rdk:project": {"acme"}}},
		{"create an encryption key with the other tag", false, "kms:CreateKey", noARN, keys{"aws:RequestTag/rdk:environment": {"dev"}}},
		{"create an encryption key for another environment", false, "kms:CreateKey", noARN, tags("RequestTag", "acme", "prod")},
		{"create an encryption key that nobody could manage", false, "kms:CreateKey", noARN, merge(send, keys{"kms:BypassPolicyLockoutSafetyCheck": {"true"}})},
		{"make one that nobody can manage", false, "kms:PutKeyPolicy", keyARN + "k", merge(own, keys{"kms:BypassPolicyLockoutSafetyCheck": {"true"}})},
		{"take an encryption key with no tags", false, keyChanges, keyARN + "k", send},
		{"change an encryption key with only one of the tags", false, keyChanges, keyARN + "k", keys{"aws:ResourceTag/rdk:project": {"acme"}}},
		{"change an encryption key with only the other tag", false, keyChanges, keyARN + "k", keys{"aws:ResourceTag/rdk:environment": {"dev"}}},
		{"change another project's encryption key", false, keyChanges, keyARN + "k", merge(other, send)},
		{"change another environment's encryption key", false, keyChanges, keyARN + "k", sibling},
		{"give an encryption key to another project", false, "kms:TagResource", keyARN + "k", merge(own, tags("RequestTag", "other", "dev"))},
		{"use another environment's name for a key", false, "kms:CreateAlias kms:UpdateAlias kms:DeleteAlias", aliasARN + "acme-prod-mail-key", none},
		{"turn a key on or off, or bring one back", false, "kms:EnableKey kms:DisableKey kms:CancelKeyDeletion kms:ImportKeyMaterial kms:DeleteImportedKeyMaterial kms:ReplicateKey kms:UpdatePrimaryRegion", keyARN + "k", merge(own, deletable)},
		{"delete an encryption key that does not say it may go", false, "kms:ScheduleKeyDeletion", keyARN + "k", merge(own, keys{"kms:ScheduleKeyDeletionPendingWindowInDays": {"30"}})},
		{"delete an encryption key sooner", false, "kms:ScheduleKeyDeletion", keyARN + "k", merge(own, deletable, keys{"kms:ScheduleKeyDeletionPendingWindowInDays": {"7"}})},
		{"delete an encryption key and not say when", false, "kms:ScheduleKeyDeletion", keyARN + "k", merge(own, deletable)},
		{"delete another project's encryption key", false, "kms:ScheduleKeyDeletion", keyARN + "k", merge(other, deletable, keys{"kms:ScheduleKeyDeletionPendingWindowInDays": {"30"}})},
		{"use an encryption key itself", false, keyUse, keyARN + "k", own},
		{"use an encryption key through S3, SQS or Secrets Manager", false, keyUse, keyARN + "k", merge(own, keys{"kms:ViaService": {"s3.us-east-1.amazonaws.com"}})},
		{"use an encryption key in another Region", false, keyUse, keyARN + "k", merge(own, keys{"kms:ViaService": {"dynamodb.eu-west-1.amazonaws.com"}})},
		{"use another project's encryption key", false, keyUse, keyARN + "k", merge(other, keys{"kms:ViaService": {"dynamodb.us-east-1.amazonaws.com"}})},
		{"give someone the use of an encryption key", false, "kms:CreateGrant", keyARN + "k", merge(own, keys{"kms:ViaService": {"dynamodb.us-east-1.amazonaws.com"}})},
		{"do so itself", false, "kms:CreateGrant", keyARN + "k", merge(own, keys{"kms:GrantIsForAWSResource": {"true"}})},
		{"do so through EventBridge", false, "kms:CreateGrant", keyARN + "k", merge(own, keys{"kms:ViaService": {"events.us-east-1.amazonaws.com"}, "kms:GrantIsForAWSResource": {"true"}})},
		{"send an event", false, "events:PutEvents events:PutRawEvents", busARN + "acme-dev-events/a1", merge(own, deletable)},
		{"let someone into another project's event bus whose name overlaps", false, "events:PutResourcePolicy events:DeleteResourcePolicy", busARN + "acme-dev-x-events/a1", other},
		{"let someone into another project's event bus that is shared", false, "events:PutResourcePolicy events:DeleteResourcePolicy events:DeleteSubscriber events:DeleteEventBus events:TagResource " + busChanges, busARN + "billing-dev-events/a1", merge(theirs, shared)},
		{"let someone into another environment's event bus", false, "events:PutResourcePolicy events:DeleteResourcePolicy", busARN + "acme-prod-events/a1", sibling},
		{"let someone into an untagged event bus", false, "events:PutResourcePolicy events:DeleteResourcePolicy", busARN + "acme-dev-events/a1", send},
		{"let someone into a subscriber", false, "events:PutResourcePolicy events:DeleteResourcePolicy", subscriberARN + "acme-dev-reviews-events/b2", own},
		{"listen to another project's event bus that is not shared", false, "events:CreateSubscriber events:UpdateSubscriber", busARN + "billing-dev-events/a1", theirs},
		{"listen to one that says it is not", false, "events:CreateSubscriber events:UpdateSubscriber", busARN + "billing-dev-events/a1", merge(theirs, keys{"aws:ResourceTag/rdk:shared": {"false"}})},
		{"listen to a shared event bus of another environment", false, "events:CreateSubscriber events:UpdateSubscriber", busARN + "billing-prod-events/a1", merge(tags("ResourceTag", "billing", "prod"), shared)},
		{"listen to a shared event bus that has no environment", false, "events:CreateSubscriber events:UpdateSubscriber", busARN + "billing-dev-events/a1", merge(shared, send)},
		{"change another project's subscriber to a shared event bus", false, "events:CreateSubscriber events:TagResource " + subscriberChanges, subscriberARN + "billing-dev-x/b2", merge(theirs, shared)},
		{"use another project's encryption key through DynamoDB", false, keyUse, keyARN + "k", merge(theirs, forABus, keys{"kms:ViaService": {"dynamodb.us-east-1.amazonaws.com"}})},
		{"use it directly", false, keyUse, keyARN + "k", merge(theirs, forABus)},
		{"use it in another Region", false, keyUse, keyARN + "k", merge(theirs, forABus, keys{"kms:ViaService": {"events.eu-west-1.amazonaws.com"}})},
		{"use another environment's encryption key", false, keyUse, keyARN + "k", merge(tags("ResourceTag", "billing", "prod"), forABus, keys{"kms:ViaService": {"events.us-east-1.amazonaws.com"}})},
		{"use another project's encryption key for anything but a bus", false, keyUse, keyARN + "k", merge(theirs, shared, keys{"kms:ViaService": {"events.us-east-1.amazonaws.com"}})},
		{"encrypt with the key of another project's bus", false, "kms:Encrypt kms:GenerateDataKey kms:ReEncryptFrom kms:ReEncryptTo", keyARN + "k", merge(theirs, shared, forABus, keys{"kms:ViaService": {"events.us-east-1.amazonaws.com"}})},
		{"change or keep a shared encryption key", false, "kms:CreateGrant kms:PutKeyPolicy kms:TagResource kms:UntagResource kms:ScheduleKeyDeletion", keyARN + "k", merge(theirs, shared, deletable, keys{"kms:ViaService": {"events.us-east-1.amazonaws.com"}, "kms:GrantIsForAWSResource": {"true"}, "kms:ScheduleKeyDeletionPendingWindowInDays": {"30"}})},
		{"do more with EventBridge", false, "events:RevokeResource events:CreateEventSource events:PutPermission events:PutRule events:PutTargets events:StartReplay events:CreateArchive", busARN + "acme-dev-events/a1", merge(own, deletable)},
		{"delete an event bus that does not say it may go", false, "events:DeleteEventBus", busARN + "acme-dev-events/a1", own},
		{"delete an event bus that says it may not", false, "events:DeleteEventBus", busARN + "acme-dev-events/a1", merge(own, keys{"aws:ResourceTag/rdk:deletable": {"false"}})},
		{"delete another project's event bus that may go", false, "events:DeleteEventBus", busARN + "acme-dev-x-events/a1", merge(other, deletable)},
		{"delete another environment's event bus that may go", false, "events:DeleteEventBus", busARN + "acme-dev-events/a1", merge(sibling, deletable)},
		{"change an event bus by its tags alone", false, "events:DeleteEventBus events:TagResource events:CreateSubscriber " + busChanges, busARN + "payroll/a1", merge(own, deletable)},
		{"create an event bus untagged", false, "events:CreateEventBus events:TagResource", busARN + "acme-dev-events/*", none},
		{"create a subscriber untagged", false, "events:CreateSubscriber events:TagResource", subscriberARN + "acme-dev-reviews-events/*", none},
		{"create an event bus with another name", false, "events:CreateEventBus events:TagResource", busARN + "acme-prod-events/*", made},
		{"change an untagged event bus, or listen to it", false, "events:CreateSubscriber events:UpdateSubscriber " + busChanges, busARN + "acme-dev-events/a1", none},
		{"change an event bus with only one of the tags", false, "events:DeleteEventBus " + busChanges, busARN + "acme-dev-events/a1", merge(deletable, keys{"aws:ResourceTag/rdk:project": {"acme"}})},
		{"change an event bus with only the other tag", false, "events:DeleteEventBus " + busChanges, busARN + "acme-dev-events/a1", merge(deletable, keys{"aws:ResourceTag/rdk:environment": {"dev"}})},
		{"take an untagged event bus or subscriber with another name", false, "events:TagResource", subscriberARN + "payroll/b2", send},
		{"take another project's event bus whose name overlaps", false, "events:TagResource", busARN + "acme-dev-x-events/a1", merge(other, send)},
		{"take another project's subscriber whose name overlaps", false, "events:TagResource", subscriberARN + "acme-dev-x-reviews/b2", merge(other, send)},
		{"listen to another project's, with tags in the request", false, "events:CreateSubscriber", busARN + "acme-dev-x-events/a1", merge(other, send)},
		{"create an event bus with only one of the tags", false, "events:CreateEventBus events:TagResource", busARN + "acme-dev-events/*", keys{"aws:RequestTag/rdk:project": {"acme"}, "aws:TagKeys": {"rdk:project"}}},
		{"create an event bus with only the other tag", false, "events:CreateEventBus events:TagResource", busARN + "acme-dev-events/*", keys{"aws:RequestTag/rdk:environment": {"dev"}, "aws:TagKeys": {"rdk:environment"}}},
		{"create an event bus for another environment", false, "events:CreateEventBus events:TagResource", busARN + "acme-dev-events/*", tags("RequestTag", "acme", "prod")},
		{"create a subscriber for another project", false, "events:CreateSubscriber events:TagResource", subscriberARN + "acme-dev-reviews-events/*", tags("RequestTag", "other", "dev")},
		{"change another project's event bus whose name overlaps, or listen to it", false, "events:CreateSubscriber events:TagResource " + busChanges, busARN + "acme-dev-x-events/a1", other},
		{"change another project's subscriber whose name overlaps", false, "events:TagResource " + subscriberChanges, subscriberARN + "acme-dev-x-reviews/b2", other},
		{"change another environment's subscriber", false, subscriberChanges, subscriberARN + "acme-prod-reviews/b2", sibling},
		{"change a subscriber by its tags alone", false, "events:CreateSubscriber " + subscriberChanges, subscriberARN + "payroll/b2", own},
		{"create a step function untagged", false, "states:CreateStateMachine states:TagResource", machineARN + "acme-dev-close-account", none},
		{"create a step function with only one of the tags", false, "states:CreateStateMachine states:TagResource", machineARN + "acme-dev-close-account", keys{"aws:RequestTag/rdk:project": {"acme"}, "aws:TagKeys": {"rdk:project"}}},
		{"create a step function with only the other tag", false, "states:CreateStateMachine states:TagResource", machineARN + "acme-dev-close-account", keys{"aws:RequestTag/rdk:environment": {"dev"}, "aws:TagKeys": {"rdk:environment"}}},
		{"create a step function with another name", false, "states:CreateStateMachine states:TagResource", machineARN + "acme-prod-close-account", made},
		{"create a step function for another environment", false, "states:CreateStateMachine states:TagResource", machineARN + "acme-dev-close-account", tags("RequestTag", "acme", "prod")},
		{"change an untagged step function", false, machineChanges, machineARN + "acme-dev-close-account", none},
		{"change a step function with only one of the tags", false, "states:DeleteStateMachine " + machineChanges, machineARN + "acme-dev-close-account", merge(deletable, keys{"aws:ResourceTag/rdk:project": {"acme"}})},
		{"take, change or delete another project's step function whose name overlaps", false, "states:TagResource states:DeleteStateMachine " + machineChanges, machineARN + "acme-dev-x-close", merge(other, send, deletable)},
		{"change another environment's step function", false, "states:TagResource states:DeleteStateMachine " + machineChanges, machineARN + "acme-prod-close-account", merge(sibling, deletable)},
		{"change a step function by its tags alone", false, "states:TagResource states:DeleteStateMachine " + machineChanges, machineARN + "payroll", merge(own, deletable)},
		{"delete a step function that does not say it may go", false, "states:DeleteStateMachine", machineARN + "acme-dev-close-account", own},
		{"delete a step function that says it may not", false, "states:DeleteStateMachine", machineARN + "acme-dev-close-account", merge(own, keys{"aws:ResourceTag/rdk:deletable": {"false"}})},
		{"start, stop or see a job, or answer one of its steps", false, jobs, machineARN + "acme-dev-close-account", merge(own, deletable)},
		{"stop or see a job by its own name", false, jobs, jobARN + "acme-dev-close-account:a1", merge(own, deletable)},
		{"do more with Step Functions", false, "states:CreateActivity states:DeleteActivity states:PublishStateMachineVersion states:DeleteStateMachineVersion states:CreateStateMachineAlias states:UpdateStateMachineAlias states:DeleteStateMachineAlias", machineARN + "acme-dev-close-account", merge(own, deletable)},
		{"create a group of schedules untagged", false, "scheduler:CreateScheduleGroup scheduler:TagResource", scheduleGroupARN + "acme-dev-sweep", none},
		{"create a group of schedules with another name", false, "scheduler:CreateScheduleGroup scheduler:TagResource", scheduleGroupARN + "acme-prod-sweep", made},
		{"create a group of schedules for another environment", false, "scheduler:CreateScheduleGroup scheduler:TagResource", scheduleGroupARN + "acme-dev-sweep", tags("RequestTag", "acme", "prod")},
		{"delete an untagged group of schedules", false, "scheduler:DeleteScheduleGroup scheduler:UntagResource", scheduleGroupARN + "acme-dev-sweep", none},
		{"delete a group of schedules with only one of the tags", false, "scheduler:DeleteScheduleGroup", scheduleGroupARN + "acme-dev-sweep", keys{"aws:ResourceTag/rdk:project": {"acme"}}},
		{"take or delete another project's group whose name overlaps", false, "scheduler:DeleteScheduleGroup scheduler:TagResource scheduler:UntagResource", scheduleGroupARN + "acme-dev-x-sweep", merge(other, send)},
		{"delete another environment's group", false, "scheduler:DeleteScheduleGroup scheduler:TagResource scheduler:UntagResource", scheduleGroupARN + "acme-prod-sweep", sibling},
		{"change a group of schedules by its tags alone", false, "scheduler:DeleteScheduleGroup scheduler:TagResource", scheduleGroupARN + "payroll", own},
		{"change another environment's schedules", false, scheduleChanges, scheduleARN + "acme-prod-sweep/acme-prod-sweep-jobs", none},
		{"change schedules in the account's own group, whatever their name", false, scheduleChanges, scheduleARN + "default/acme-dev-sweep-jobs", none},
		{"change another project's schedules, if AWS counts the group's tags", false, scheduleChanges, scheduleARN + "acme-dev-x-sweep/acme-dev-x-sweep-jobs", other},
		{"let someone into a queue, by a call that rdk does not use", false, "sqs:AddPermission sqs:RemovePermission", queueARN + "acme-dev-jobs", own},
		{"create a queue untagged", false, "sqs:CreateQueue", queueARN + "acme-dev-jobs", none},
		{"create a queue with another name", false, "sqs:CreateQueue sqs:TagQueue", queueARN + "acme-prod-jobs", made},
		{"change an untagged queue", false, queueChanges, queueARN + "acme-dev-jobs", none},
		{"take an untagged queue", false, "sqs:TagQueue", queueARN + "acme-dev-jobs", send},
		{"change another project's queue whose name overlaps", false, queueChanges + " sqs:TagQueue sqs:UntagQueue", queueARN + "acme-dev-x-jobs", other},
		{"give a queue to another environment's function", false, "lambda:CreateEventSourceMapping", feedARN, merge(made, toTheirs)},
		{"move a queue to another environment's function", false, "lambda:UpdateEventSourceMapping", feedARN, merge(own, toTheirs)},
		{"give a queue to a function that is not named", false, "lambda:CreateEventSourceMapping", feedARN, made},
		{"feed its function untagged", false, "lambda:CreateEventSourceMapping", feedARN, toOurs},
		{"change another project's mapping", false, "lambda:UpdateEventSourceMapping lambda:DeleteEventSourceMapping", feedARN, merge(other, toOurs)},

		// Alarms. One can also restart or end a machine, run a function or start a runbook, and
		// only what tells people is allowed.
		{"make an alarm that does more than tell", false, "cloudwatch:PutMetricAlarm", alarmARN + "acme-dev-api-errors", acting(topicARN+"rdk-alarms", "arn:aws:automate:us-east-1:ec2:terminate")},
		{"make an alarm that runs a function", false, "cloudwatch:PutMetricAlarm", alarmARN + "acme-dev-api-errors", acting(fnARN + "acme-dev-api")},
		{"make its own alarm do more than tell", false, "cloudwatch:PutMetricAlarm", alarmARN + "acme-dev-api-errors", merge(own, acting("arn:aws:ssm:us-east-1:111111111111:opsitem:1"))},
		{"create an alarm with another name", false, "cloudwatch:PutMetricAlarm", alarmARN + "acme-prod-api-errors", toTopic},
		{"create an alarm in another region", false, "cloudwatch:PutMetricAlarm", "arn:aws:cloudwatch:eu-west-1:111111111111:alarm:acme-dev-api-errors", toTopic},
		{"change another project's alarm whose name overlaps", false, "cloudwatch:PutMetricAlarm cloudwatch:DeleteAlarms cloudwatch:TagResource cloudwatch:UntagResource", alarmARN + "acme-dev-x-errors", other},
		{"change another environment's alarm", false, "cloudwatch:PutMetricAlarm cloudwatch:DeleteAlarms cloudwatch:TagResource cloudwatch:UntagResource", alarmARN + "acme-dev-api-errors", sibling},
		{"change an alarm with only another project's tag", false, "cloudwatch:PutMetricAlarm", alarmARN + "acme-dev-api-errors", keys{"aws:ResourceTag/rdk:project": {"acme-dev"}}},
		{"change an alarm with only another environment's tag", false, "cloudwatch:PutMetricAlarm", alarmARN + "acme-dev-api-errors", keys{"aws:ResourceTag/rdk:environment": {"x"}}},
		{"change an alarm by its tags alone", false, "cloudwatch:PutMetricAlarm cloudwatch:DeleteAlarms cloudwatch:TagResource", alarmARN + "payroll", own},
		{"delete or take an untagged alarm", false, "cloudwatch:DeleteAlarms cloudwatch:TagResource", alarmARN + "acme-dev-api-errors", send},
		{"change another environment's dashboard", false, "cloudwatch:PutDashboard cloudwatch:DeleteDashboards", dashboardARN + "acme-prod-health", none},
		{"change another project's dashboard", false, "cloudwatch:PutDashboard cloudwatch:DeleteDashboards", dashboardARN + "payroll-dev-health", none},
		{"change a dashboard by its tags alone", false, "cloudwatch:PutDashboard cloudwatch:DeleteDashboards", dashboardARN + "payroll", own},
		{"change another project's dashboard whose name overlaps", false, "cloudwatch:PutDashboard cloudwatch:DeleteDashboards", dashboardARN + "acme-dev-x-health", other},
		{"tag or list dashboards", false, "cloudwatch:ListDashboards cloudwatch:TagResource", dashboardARN + "acme-dev-health", none},
		{"silence an alarm, or set it off", false, "cloudwatch:DisableAlarmActions cloudwatch:EnableAlarmActions cloudwatch:SetAlarmState cloudwatch:PutCompositeAlarm cloudwatch:PutAlarmMuteRule", alarmARN + "acme-dev-api-errors", own},
		{"count the errors in another's log", false, "logs:PutMetricFilter logs:DeleteMetricFilter", logARN + "/acme-dev/x/api:*", other},
		// The topic that every project's alarms go to is bootstrap.sh's to make and change.
		{"change the topic for alarms, or who gets them", false, "sns:Publish sns:Subscribe sns:Unsubscribe sns:ConfirmSubscription sns:SetTopicAttributes sns:SetSubscriptionAttributes sns:AddPermission sns:RemovePermission sns:CreateTopic sns:DeleteTopic sns:TagResource sns:UntagResource", topicARN + "rdk-alarms", merge(own, send)},

		{"publish an address untagged", false, "ssm:PutParameter", publishedARN + "dev/acme/api/url", none},
		{"change an address that is not tagged", false, addressChanges, publishedARN + "dev/acme/api/url", none},
		{"take one that is not tagged", false, "ssm:AddTagsToResource", publishedARN + "dev/acme/api/url", send},
		{"publish as another project", false, addressChanges, publishedARN + "dev/payroll/api/url", merge(own, send)},
		{"publish as a project whose name begins the same", false, addressChanges, publishedARN + "dev/acme-x/api/url", merge(own, send)},
		{"publish in another environment", false, addressChanges, publishedARN + "prod/acme/api/url", merge(own, send)},
		{"change another project's address that is in its path", false, addressChanges, publishedARN + "dev/acme/api/url", other},
		{"change a parameter that is no address", false, addressChanges, "arn:aws:ssm:us-east-1:111111111111:parameter/acme/dev/x", merge(own, send)},
		{"write parameters in other ways", false, "ssm:DeleteParameters ssm:LabelParameterVersion ssm:UnlabelParameterVersion ssm:PutResourcePolicy ssm:SendCommand", publishedARN + "dev/acme/api/url", merge(own, send)},

		// Live updates (DD-60). AWS counts the tags in the request for a new namespace (measured). That
		// it does for TagResource as an API is made (made) is not measured.
		{"make live updates", true, "appsync:CreateApi", noARN, send},
		{"tag them as they are made", true, "appsync:TagResource", liveARN, made},
		{"change live updates", true, "appsync:UpdateApi appsync:DeleteApi", liveARN, own},
		{"change their description", true, "appsync:TagResource", liveARN, merge(own, purpose)},
		{"take some other tag off them", true, "appsync:UntagResource", liveARN, merge(own, keys{"aws:TagKeys": {"Purpose"}})},
		{"make a namespace", true, "appsync:CreateChannelNamespace appsync:TagResource", namespaceARN + "acme-dev-changes", made},
		{"change a namespace", true, liveChanges, namespaceARN + "acme-dev-changes", own},
		// A data source has no tags.
		{"say which function is asked who may listen", true, sourceChanges, sourceARN + "acme_dev_changes", none},
		{"let AppSync use its role", true, "iam:PassRole", ownRole + "acme-dev-changes", keys{"iam:PassedToService": {"appsync.amazonaws.com"}}},
		{"make live updates untagged", false, "appsync:CreateApi", noARN, none},
		{"make live updates with only one tag", false, "appsync:CreateApi", noARN, keys{"aws:RequestTag/rdk:project": {"acme"}, "aws:TagKeys": {"rdk:project"}}},
		{"make live updates with only the other tag", false, "appsync:CreateApi", noARN, keys{"aws:RequestTag/rdk:environment": {"dev"}, "aws:TagKeys": {"rdk:environment"}}},
		{"make live updates for another environment", false, "appsync:CreateApi", noARN, tags("RequestTag", "acme", "prod")},
		{"change untagged live updates, or take them", false, "appsync:UpdateApi appsync:DeleteApi appsync:TagResource appsync:UntagResource", liveARN, send},
		{"change live updates with only one of the tags", false, "appsync:UpdateApi appsync:DeleteApi", liveARN, keys{"aws:ResourceTag/rdk:project": {"acme"}}},
		{"change live updates with only the other tag", false, "appsync:UpdateApi appsync:DeleteApi", liveARN, keys{"aws:ResourceTag/rdk:environment": {"dev"}}},
		{"change another project's live updates", false, "appsync:UpdateApi appsync:DeleteApi appsync:UntagResource", liveARN, other},
		{"change another environment's live updates", false, "appsync:UpdateApi appsync:DeleteApi appsync:UntagResource", liveARN, sibling},
		{"make a namespace untagged", false, "appsync:CreateChannelNamespace", namespaceARN + "acme-dev-changes", none},
		{"make or change a namespace with another name", false, liveChanges, namespaceARN + "payroll", made},
		{"change another project's namespace whose name overlaps", false, liveChanges, namespaceARN + "acme-dev-x-changes", other},
		{"change an untagged namespace", false, "appsync:UpdateChannelNamespace appsync:DeleteChannelNamespace", namespaceARN + "acme-dev-changes", none},
		{"change a namespace with only one of the tags", false, liveChanges, namespaceARN + "acme-dev-changes", keys{"aws:ResourceTag/rdk:project": {"acme"}}},
		{"change a namespace with only the other tag", false, liveChanges, namespaceARN + "acme-dev-changes", keys{"aws:ResourceTag/rdk:environment": {"dev"}}},
		{"change what asks another project's function", false, sourceChanges, sourceARN + "payroll_dev_changes", own},
		{"change what asks another environment's function", false, sourceChanges, sourceARN + "acme_prod_changes", own},
		// With a key, anyone could listen or send. What is sent is data (DD-34).
		{"make a key, listen, send, or do more with AppSync", false, "appsync:CreateApiKey appsync:UpdateApiKey appsync:DeleteApiKey appsync:ListApiKeys appsync:EventConnect appsync:EventSubscribe appsync:EventPublish appsync:GraphQL appsync:CreateGraphqlApi appsync:SetWebACL appsync:PutResourcePolicy appsync:CreateResolver appsync:CreateDomainName", liveARN, merge(own, send)},
		{"listen or send on a channel", false, "appsync:EventSubscribe appsync:EventPublish", namespaceARN + "acme-dev-changes", merge(own, send)},

		// A CDN, which only its tags hold, and what is made with it. That AWS counts the tags in the
		// request for TagResource as one is made (made) is not measured, and AWS does not say it.
		{"make a CDN and its function", true, "cloudfront:CreateDistribution cloudfront:CreateFunction", noARN, send},
		{"tag them as they are made", true, "cloudfront:TagResource", cdnARN, made},
		{"tag the function as it is made", true, "cloudfront:TagResource", edgeARN + "acme-dev-site", made},
		{"make a firewall", true, "wafv2:CreateWebACL wafv2:TagResource", wallARN + "acme-dev-site/0f", made},
		{"change a CDN", true, "cloudfront:UpdateDistribution", cdnARN, own},
		{"change and delete its function", true, edgeChanges, edgeARN + "acme-dev-site", own},
		{"change and delete its firewall", true, wallChanges, wallARN + "acme-dev-site/0f", own},
		{"change the description of a CDN", true, "cloudfront:TagResource", cdnARN, merge(own, purpose)},
		{"take some other tag off a CDN", true, "cloudfront:UntagResource", cdnARN, merge(own, keys{"aws:TagKeys": {"Purpose"}})},
		{"change the tags of a firewall", true, "wafv2:TagResource", wallARN + "acme-dev-site/0f", merge(own, purpose)},
		{"take some other tag off a firewall", true, "wafv2:UntagResource", wallARN + "acme-dev-site/0f", merge(own, keys{"aws:TagKeys": {"Purpose"}})},
		{"say that a CDN may go", true, "cloudfront:TagResource", cdnARN, merge(own, keys{"aws:RequestTag/rdk:deletable": {"true"}, "aws:TagKeys": {"rdk:deletable"}})},
		{"delete a CDN that may go", true, "cloudfront:DeleteDistribution", cdnARN, merge(own, deletable)},
		{"let a CDN sign what it asks of a bucket, and end that", true, "cloudfront:CreateOriginAccessControl cloudfront:DeleteOriginAccessControl", accessARN, none},
		{"start and end a pricing plan", true, "pricingplanmanager:CreateSubscription pricingplanmanager:CancelSubscription", noARN, none},
		{"let AWS see what a CDN has served, which it asks for before it starts a plan", true, "cloudwatch:GetMetricData", noARN, none},
		{"approve a plan that costs money, or change to one", false, "pricingplanmanager:ApprovePaidSubscription pricingplanmanager:UpdateSubscription pricingplanmanager:AssociateResourcesToSubscription pricingplanmanager:DisassociateResourcesFromSubscription pricingplanmanager:CancelSubscriptionChange", noARN, merge(own, send)},
		{"change how any CDN signs", false, "cloudfront:UpdateOriginAccessControl", accessARN, merge(own, send)},
		{"delete a CDN that does not say it may go", false, "cloudfront:DeleteDistribution", cdnARN, own},
		{"delete a CDN that says it may not", false, "cloudfront:DeleteDistribution", cdnARN, merge(own, keys{"aws:ResourceTag/rdk:deletable": {"false"}})},
		{"delete another project's CDN that may go", false, "cloudfront:DeleteDistribution", cdnARN, merge(other, deletable)},
		{"delete another environment's CDN that may go", false, "cloudfront:DeleteDistribution", cdnARN, merge(sibling, deletable)},
		{"delete a CDN that may go and says not whose it is", false, "cloudfront:DeleteDistribution", cdnARN, deletable},
		{"make a CDN or its function untagged", false, "cloudfront:CreateDistribution cloudfront:CreateFunction", noARN, none},
		{"make one with only one tag", false, "cloudfront:CreateDistribution cloudfront:CreateFunction", noARN, keys{"aws:RequestTag/rdk:project": {"acme"}, "aws:TagKeys": {"rdk:project"}}},
		{"make one with only the other tag", false, "cloudfront:CreateDistribution cloudfront:CreateFunction", noARN, keys{"aws:RequestTag/rdk:environment": {"dev"}, "aws:TagKeys": {"rdk:environment"}}},
		{"make one for another project", false, "cloudfront:CreateDistribution cloudfront:CreateFunction", noARN, tags("RequestTag", "other", "dev")},
		{"make one for another environment", false, "cloudfront:CreateDistribution cloudfront:CreateFunction", noARN, tags("RequestTag", "acme", "prod")},
		{"make a firewall untagged", false, "wafv2:CreateWebACL", wallARN + "acme-dev-site/0f", none},
		{"make a firewall with another name", false, "wafv2:CreateWebACL wafv2:TagResource", wallARN + "acme-prod-site/0f", made},
		{"make a firewall that is not for a CDN", false, "wafv2:CreateWebACL", "arn:aws:wafv2:us-east-1:111111111111:regional/webacl/acme-dev-site/0f", made},
		{"change an untagged CDN", false, "cloudfront:UpdateDistribution", cdnARN, none},
		{"take an untagged CDN", false, "cloudfront:TagResource cloudfront:UpdateDistribution", cdnARN, send},
		{"tag an untagged CDN with something else", false, "cloudfront:TagResource cloudfront:UntagResource", cdnARN, purpose},
		{"change a CDN with only one of the tags", false, "cloudfront:UpdateDistribution cloudfront:TagResource", cdnARN, keys{"aws:ResourceTag/rdk:project": {"acme"}}},
		{"change a CDN with only the other tag", false, "cloudfront:UpdateDistribution cloudfront:TagResource", cdnARN, keys{"aws:ResourceTag/rdk:environment": {"dev"}}},
		{"change another project's CDN", false, "cloudfront:UpdateDistribution cloudfront:UntagResource", cdnARN, other},
		{"change another environment's CDN", false, "cloudfront:UpdateDistribution cloudfront:UntagResource", cdnARN, sibling},
		{"take another project's CDN", false, "cloudfront:TagResource", cdnARN, merge(other, send)},
		{"take another environment's CDN", false, "cloudfront:TagResource", cdnARN, merge(sibling, send)},
		{"give its CDN to another project", false, "cloudfront:TagResource", cdnARN, merge(own, tags("RequestTag", "other", "dev"))},
		{"give its CDN to another environment", false, "cloudfront:TagResource", cdnARN, merge(own, tags("RequestTag", "acme", "prod"))},
		{"take a tag off its CDN", false, "cloudfront:UntagResource", cdnARN, merge(own, keys{"aws:TagKeys": {"rdk:project"}})},
		{"take a tag off its firewall", false, "wafv2:UntagResource", wallARN + "acme-dev-site/0f", merge(own, keys{"aws:TagKeys": {"rdk:environment"}})},
		{"give its firewall to another project", false, "wafv2:TagResource", wallARN + "acme-dev-site/0f", merge(own, tags("RequestTag", "other", "dev"))},
		{"change another project's function whose name overlaps", false, edgeChanges, edgeARN + "acme-dev-x-site", other},
		{"change another environment's function", false, edgeChanges, edgeARN + "acme-prod-site", sibling},
		{"change a function of CloudFront by its tags alone", false, edgeChanges, edgeARN + "payroll", own},
		{"change an untagged function of CloudFront", false, edgeChanges + " cloudfront:TagResource", edgeARN + "acme-dev-site", send},
		{"change another project's firewall whose name overlaps", false, wallChanges, wallARN + "acme-dev-x-site/0f", other},
		{"change another environment's firewall", false, wallChanges, wallARN + "acme-prod-site/0f", sibling},
		{"change a firewall by its tags alone", false, wallChanges, wallARN + "payroll/0f", own},
		{"change an untagged firewall", false, wallChanges + " wafv2:TagResource", wallARN + "acme-dev-site/0f", send},
		{"do more with CloudFront", false, "cloudfront:CreateInvalidation cloudfront:CopyDistribution cloudfront:CreateDistributionTenant cloudfront:CreateCachePolicy cloudfront:CreateResponseHeadersPolicy cloudfront:CreateRealtimeLogConfig cloudfront:CreatePublicKey cloudfront:CreateKeyValueStore cloudfront:AssociateDistributionWebACL cloudfront:DisassociateDistributionWebACL", cdnARN, merge(own, send)},
		{"do more with firewalls", false, "wafv2:AssociateWebACL wafv2:DisassociateWebACL wafv2:PutLoggingConfiguration wafv2:PutPermissionPolicy", wallARN + "acme-dev-site/0f", merge(own, send)},

		// Everything rdk has no kind for.
		{"use another service", false, "ssm:PutParameter kinesis:CreateStream ec2:RunInstances", "*", merge(own, send)},
		{"change a role that is not its own at all", false, "iam:PutRolePolicy iam:AttachRolePolicy iam:UpdateRole iam:DeleteRole", roleARN + "admin", merge(own, bounded)},
		{"make other identities", false, "iam:CreateUser iam:CreatePolicy iam:CreateInstanceProfile iam:CreateServiceLinkedRole iam:CreateAccessKey iam:PutUserPolicy iam:CreateGroup iam:CreateOpenIDConnectProvider", "*", merge(own, send, bounded)},
		{"change what is not one resource of its own", false, "lambda:CreateEventSourceMapping lambda:PublishLayerVersion logs:PutResourcePolicy", "arn:aws:any:us-east-1:111111111111:thing/x", merge(own, send)},
	}
	guardCases = []policyCase{
		{"feeding another environment's function, whatever allows it", false, "lambda:CreateEventSourceMapping lambda:UpdateEventSourceMapping", feedARN, merge(made, toTheirs)},
		{"feeding its own", true, "lambda:CreateEventSourceMapping lambda:UpdateEventSourceMapping", feedARN, merge(made, toOurs)},
		{"its own roles", false, changeRole + " iam:CreateRole iam:PassRole iam:PutRolePermissionsBoundary iam:TagRole", roleARN + "acme-dev-rdk-apply", merge(own, send)},
		{"the plan role", false, changeRole, roleARN + "acme-dev-rdk-plan", own},
		// No action with these verbs is on a role today.
		{"its own roles, by verbs IAM has for other things", false, "iam:AddRoleToInstanceProfile iam:SetDefaultPolicyVersion", roleARN + "acme-dev-rdk-apply", own},
		{"some other tag of its own role", false, "iam:UntagRole", roleARN + "acme-dev-rdk-apply", merge(own, keys{"aws:TagKeys": {"Purpose"}})},
		{"the boundary policy", false, "iam:CreatePolicy iam:CreatePolicyVersion iam:SetDefaultPolicyVersion iam:DeletePolicyVersion iam:DeletePolicy iam:TagPolicy iam:UntagPolicy", boundary, own},
		{"any role's or user's boundary", false, "iam:PutRolePermissionsBoundary iam:DeleteRolePermissionsBoundary iam:PutUserPermissionsBoundary iam:DeleteUserPermissionsBoundary", ownRole + "acme-dev-api", merge(own, bounded)},
		{"an execution role's policies", true, changeRole, ownRole + "acme-dev-api", merge(own, bounded)},
		{"the roles stack", false, "cloudformation:CancelUpdateStack cloudformation:ContinueUpdateRollback cloudformation:CreateStack cloudformation:CreateChangeSet cloudformation:DeleteStack cloudformation:DeleteChangeSet cloudformation:ExecuteChangeSet cloudformation:RollbackStack cloudformation:SetStackPolicy cloudformation:SignalResource cloudformation:TagResource cloudformation:UntagResource cloudformation:UpdateStack cloudformation:UpdateTerminationProtection", stackARN + "acme-dev-rdk-bootstrap/1", own},
		{"the account stack", false, "cloudformation:UpdateStack cloudformation:DeleteStack", stackARN + "state/1", none},
		{"reading a stack", true, "cloudformation:DescribeStacks cloudformation:GetTemplate cloudformation:ListStackResources", stackARN + "state/1", none},
		{"looking for a stack's drift", true, "cloudformation:DetectStackDrift", stackARN + "state/1", none},
		{"a stack, by verbs that are rare", false, "cloudformation:SetAlias cloudformation:RemoveAlias cloudformation:RecordHandlerProgress", stackARN + "state/1", none},
		{"reading its own roles", true, "iam:GetRole iam:ListRolePolicies iam:GenerateServiceLastAccessedDetails iam:SimulatePrincipalPolicy", roleARN + "acme-dev-rdk-apply", none},
		{"reading the boundary policy", true, "iam:GetPolicy iam:GetPolicyVersion", boundary, none},
		{"the policy of what it may read", false, "iam:CreatePolicy iam:CreatePolicyVersion iam:SetDefaultPolicyVersion iam:DeletePolicyVersion iam:DeletePolicy iam:TagPolicy iam:UntagPolicy", policyARN + "acme-dev-rdk-read", own},
		{"the policy of what its services need", false, "iam:CreatePolicy iam:CreatePolicyVersion iam:SetDefaultPolicyVersion iam:DeletePolicyVersion iam:DeletePolicy iam:TagPolicy iam:UntagPolicy", policyARN + "acme-dev-rdk-deploy", merge(own, send)},
		{"taking that from itself", false, "iam:DetachRolePolicy", roleARN + "acme-dev-rdk-apply", merge(own, keys{"iam:PolicyARN": {policyARN + "acme-dev-rdk-deploy"}})},
		{"giving that to the plan role", false, "iam:AttachRolePolicy", roleARN + "acme-dev-rdk-plan", merge(own, keys{"iam:PolicyARN": {policyARN + "acme-dev-rdk-deploy"}})},
		{"the policy for websites", false, "iam:CreatePolicy iam:CreatePolicyVersion iam:SetDefaultPolicyVersion iam:DeletePolicyVersion iam:DeletePolicy iam:TagPolicy iam:UntagPolicy", policyARN + "acme-dev-rdk-web", merge(own, send)},
		{"taking that one from itself", false, "iam:DetachRolePolicy", roleARN + "acme-dev-rdk-apply", merge(own, keys{"iam:PolicyARN": {policyARN + "acme-dev-rdk-web"}})},
		{"the policy for events", false, "iam:CreatePolicy iam:CreatePolicyVersion iam:SetDefaultPolicyVersion iam:DeletePolicyVersion iam:DeletePolicy iam:TagPolicy iam:UntagPolicy", policyARN + "acme-dev-rdk-events", merge(own, send)},
		{"taking the one for events from itself", false, "iam:DetachRolePolicy", roleARN + "acme-dev-rdk-apply", merge(own, keys{"iam:PolicyARN": {policyARN + "acme-dev-rdk-events"}})},
		{"the policy with the rest of what both roles read", false, "iam:CreatePolicy iam:CreatePolicyVersion iam:SetDefaultPolicyVersion iam:DeletePolicyVersion iam:DeletePolicy iam:TagPolicy iam:UntagPolicy", policyARN + "acme-dev-rdk-settings", merge(own, send)},
		{"taking the one with the rest of what both read from itself", false, "iam:DetachRolePolicy", roleARN + "acme-dev-rdk-apply", merge(own, keys{"iam:PolicyARN": {policyARN + "acme-dev-rdk-settings"}})},
		{"taking that one from the plan role", false, "iam:DetachRolePolicy", roleARN + "acme-dev-rdk-plan", merge(own, keys{"iam:PolicyARN": {policyARN + "acme-dev-rdk-settings"}})},
		{"the policy for single services", false, "iam:CreatePolicy iam:CreatePolicyVersion iam:SetDefaultPolicyVersion iam:DeletePolicyVersion iam:DeletePolicy iam:TagPolicy iam:UntagPolicy", policyARN + "acme-dev-rdk-services", merge(own, send)},
		{"taking the one for single services from itself", false, "iam:DetachRolePolicy", roleARN + "acme-dev-rdk-apply", merge(own, keys{"iam:PolicyARN": {policyARN + "acme-dev-rdk-services"}})},
		{"reading that policy", true, "iam:GetPolicy iam:GetPolicyVersion", policyARN + "acme-dev-rdk-deploy", none},
		{"taking what it may read from either role", false, "iam:DetachRolePolicy", roleARN + "acme-dev-rdk-plan", own},
		{"reading a queue", true, "sqs:GetQueueAttributes sqs:GetQueueUrl sqs:ListQueues sqs:ListQueueTags", "*", own},
		{"becoming the plan role", false, "sts:AssumeRole", roleARN + "acme-dev-rdk-plan", none},
		{"the OIDC provider", false, "iam:DeleteOpenIDConnectProvider iam:AddClientIDToOpenIDConnectProvider iam:GetOpenIDConnectProvider", oidcARN, none},
		{"another OIDC provider", false, "iam:CreateOpenIDConnectProvider iam:DeleteOpenIDConnectProvider", "arn:aws:iam::111111111111:oidc-provider/example.com", none},

		// The tags, for any service that shows them to IAM as DynamoDB does, whatever
		// else allows the call. Creating names the
		// same keys as removing does, but gives them values.
		{"a wrong project tag anywhere", false, "dynamodb:CreateTable dynamodb:TagResource", "*", merge(own, tags("RequestTag", "other", "dev"))},
		{"a wrong environment tag anywhere", false, "dynamodb:CreateTable dynamodb:TagResource", "*", merge(own, tags("RequestTag", "acme", "prod"))},
		{"removing either tag anywhere", false, "dynamodb:UntagResource", "*", merge(own, keys{"aws:TagKeys": {"Purpose", "rdk:environment"}})},
		{"removing the project tag anywhere", false, "dynamodb:UntagResource", "*", merge(own, keys{"aws:TagKeys": {"rdk:project"}})},
		{"creating with the right tags", true, "dynamodb:CreateTable lambda:CreateFunction logs:CreateLogGroup iam:CreateRole s3:CreateBucket", "*", merge(send, purpose, keys{"aws:TagKeys": {"rdk:project", "rdk:environment", "Purpose"}})},
		{"setting one of them again, to what it is", true, "dynamodb:TagResource s3:TagResource", "*", merge(own, keys{"aws:RequestTag/rdk:project": {"acme"}, "aws:TagKeys": {"rdk:project"}})},
		{"setting the other again, to what it is", true, "dynamodb:TagResource s3:TagResource", "*", merge(own, keys{"aws:RequestTag/rdk:environment": {"dev"}, "aws:TagKeys": {"rdk:environment"}})},
		// No action the role has can do this, but a new kind's could.
		{"removing one tag and setting the other in one call (a stated limit)", true, "route53:ChangeTagsForResource", "*", merge(own, keys{"aws:RequestTag/rdk:project": {"acme"}, "aws:TagKeys": {"rdk:project", "rdk:environment"}})},
		// As S3 shows it: the keys, but no aws:RequestTag.
		{"tagging an object with them", true, "s3:PutObject s3:PutObjectTagging", bucketARN + "acme-dev-photos/a", merge(own, keys{"aws:TagKeys": {"rdk:project", "rdk:environment"}})},
		{"other tags", true, "dynamodb:TagResource dynamodb:UntagResource", "*", merge(own, keys{"aws:TagKeys": {"Purpose"}})},
		{"a wrong project tag on a user pool", false, "cognito-idp:CreateUserPool cognito-idp:UpdateUserPool cognito-idp:TagResource", poolARN, merge(own, tags("RequestTag", "other", "dev"))},
		{"removing a tag of a user pool", false, "cognito-idp:UntagResource", poolARN, merge(own, keys{"aws:TagKeys": {"rdk:project"}})},
		{"becoming a role that trusts it", false, "sts:AssumeRole", ownRole + "acme-dev-api", none},
		{"becoming the role that reads a zone elsewhere", false, "sts:AssumeRole", zoneReader, none},
		{"becoming the one that writes there", true, "sts:AssumeRole", zoneWriter, none},
		{"the state bucket", false, "s3:DeleteBucket s3:PutBucketPolicy s3:PutBucketAbac s3:TagResource", stateARN, own},
		{"its state's old versions", false, "s3:DeleteObjectVersion", stateARN + "/acme/dev/terraform.tfstate", none},
		// Terraform lists the bucket to find its workspaces, and the bootstrap
		// check reads its tags.
		{"reading the state bucket", true, "s3:ListBucket s3:GetBucketTagging", stateARN, none},
		{"using the state", true, "s3:GetObject s3:PutObject s3:DeleteObject", stateARN + "/acme/dev/terraform.tfstate.tflock", none},
	}
	return applyCases, guardCases
}

func TestApplyRolePolicies(t *testing.T) {
	t.Parallel()
	statements := applyStatements(t, byDefault(t, "acme", "dev"))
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
	t.Parallel()
	f := byDefault(t, "acme", "dev")
	// But for what both roles have, which TestEveryActionOfTheReadPolicyIsTested has.
	own := append(inlinePolicy(t, rolesDoc(t), "ApplyRole", "deploy-rdk", f), inlinePolicy(t, rolesDoc(t), "ApplyRole", "guard-rdk", f)...)
	own = append(own, deployStatements(t, rolesDoc(t), f)...)
	own = append(own, webStatements(t, rolesDoc(t), f)...)
	own = append(own, eventsStatements(t, rolesDoc(t), f)...)
	own = append(own, servicesStatements(t, rolesDoc(t), f)...)
	own = slices.DeleteFunc(own, func(s map[string]any) bool { return s["Sid"] == "ReadZones" })
	statements := append(slices.Clone(own), readStatements(t, rolesDoc(t), f)...) // the same maps
	cases, guarded := applyCases()
	everyActionMatters(t, own, func() bool {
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
	})
}

// everyActionMatters drops each action of statements in turn, and wants broken to
// say that a case came out differently.
func everyActionMatters(t *testing.T, statements []map[string]any, broken func() bool) {
	t.Helper()
	if broken() {
		t.Fatal("a case fails already")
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
				id := fmt.Sprintf("%v %s", s["Sid"], action)
				if !broken() {
					t.Errorf("%s: no case needs it", id)
				}
				s[field] = was
			}
		}
	}
}

// Receiving a message hides it from its consumer. Neither deploy role may do it on
// any queue, whatever else allows it: a raw module's sqs:*, a queue's own policy, or
// a policy that is attached to the role later. A denial wins over all
// of them. Reading a queue's settings, which Terraform does, is not refused. Nor
// is anything refused to the functions' roles here: their boundary has no
// denial of it, so a kind that lets a function read a queue can allow it.
func TestDeployRolesCannotTakeMessages(t *testing.T) {
	t.Parallel()
	f := byDefault(t, "acme", "dev")
	for _, role := range []string{"PlanRole", "ApplyRole"} {
		statements := append(roleStatements(t, rolesDoc(t), role, f), map[string]any{"Effect": "Allow", "Action": []any{"*"}, "Resource": "*"})
		for _, queue := range []string{
			"arn:aws:sqs:us-east-1:111111111111:acme-dev-jobs",
			"arn:aws:sqs:eu-west-1:111111111111:payroll.fifo",
			"arn:aws:sqs:us-east-1:222222222222:acme-dev-jobs",
		} {
			for _, k := range []keys{{}, {"aws:ResourceTag/rdk:project": {"acme"}, "aws:ResourceTag/rdk:environment": {"dev"}}} {
				if _, deny := verdict(t, statements, request{action: "sqs:ReceiveMessage", resource: queue, keys: k}); !deny {
					t.Errorf("%s can take messages from %s (%v)", role, queue, k)
				}
				for _, read := range []string{"sqs:GetQueueAttributes", "sqs:GetQueueUrl", "sqs:ListQueues", "sqs:ListQueueTags"} {
					if allow, deny := verdict(t, statements, request{action: read, resource: queue, keys: k}); !allow || deny {
						t.Errorf("%s is refused %s on %s", role, read, queue)
					}
				}
			}
		}
	}
	if _, deny := verdict(t, boundaryStatements(t, f), request{action: "sqs:ReceiveMessage", resource: "arn:aws:sqs:us-east-1:111111111111:acme-dev-jobs"}); deny {
		t.Error("the execution roles' boundary denies it")
	}
}

// The apply role is held to names as well as tags, by the default policy's
// shape. A kind whose names the policy makes differently, or a policy that
// changed, would be refused by AWS; this finds it first.
func TestDefaultPolicyNamesMatchTheApplyRole(t *testing.T) {
	t.Parallel()
	statements := applyStatements(t, byDefault(t, "acme", "dev"))
	env := naming.Environment{Name: "dev", Account: "workloads-dev"}
	for _, c := range []struct {
		action, prefix string
		style          naming.Style
	}{
		{"lambda:CreateFunction", fnARN, naming.Flat}, {"s3:CreateBucket", bucketARN, naming.Flat},
		{"dynamodb:CreateTable", tableARN, naming.Flat}, {"s3vectors:CreateVectorBucket", vectorARN, naming.Flat}, {"iam:CreateRole", strings.TrimSuffix(roleARN, "/") + byDefault(t, "acme", "dev").path, naming.Flat}, {"logs:CreateLogGroup", logARN, naming.Path},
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
			"iam:PermissionsBoundary": {boundary},
		}}
		if allow, deny := verdict(t, statements, r); !allow || deny {
			t.Errorf("the apply role may not %s %s, which the naming policy chose", c.action, name)
		}
	}
}

// roleActions is IAM's actions on a role, from the service reference that AWS
// publishes, read in December 2026.
const roleActions = "AttachRolePolicy CreateRole CreateServiceLinkedRole DeleteRole DeleteRolePermissionsBoundary DeleteRolePolicy " +
	"DeleteServiceLinkedRole DetachRolePolicy GenerateServiceLastAccessedDetails GetContextKeysForPrincipalPolicy GetRole GetRolePolicy " +
	"GetServiceLinkedRoleDeletionStatus ListAttachedRolePolicies ListInstanceProfilesForRole ListPoliciesGrantingServiceAccess ListRolePolicies " +
	"ListRoleTags PassRole PutRolePermissionsBoundary PutRolePolicy SimulatePrincipalPolicy TagRole UntagRole UpdateAssumeRolePolicy UpdateRole " +
	"UpdateRoleDescription"

// The wildcards for roles are short for these actions, and no others.
// GetRolePolicy comes with them, but ReadPolicy allows it on the same roles.
func TestTheRoleWildcardsMatchOnlyWhatTheyAreFor(t *testing.T) {
	t.Parallel()
	want := append(strings.Fields(strings.ReplaceAll(changeRole, "iam:", "")), "CreateRole", "GetRolePolicy")
	slices.Sort(want)
	for _, s := range applyStatements(t, byDefault(t, "acme", "dev")) {
		if s["Sid"] != "ChangeOwnRoles" {
			continue
		}
		var got []string
		for _, a := range strings.Fields(roleActions) {
			if slices.ContainsFunc(actions(s), func(p string) bool { return glob(p, "iam:"+a) }) {
				got = append(got, a)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("ChangeOwnRoles matches %v, want %v", got, want)
		}
		return
	}
	t.Error("no statement ChangeOwnRoles")
}

// Every Allow is conditional on both tags, but for the few that cannot be. A
// new statement has to be conditional too, or be added here with its reason.
func TestEveryAllowIsHeldToTheTags(t *testing.T) {
	t.Parallel()
	exceptions := map[string]string{
		"ApiTags":       "nothing of the API is shown for these, and ChangeOwnApis asks for its tags when AWS checks each change again",
		"PassOwnRoles":  "AWS does not support tag conditions on iam:PassRole reliably; the path is this environment's alone",
		"ProfileModels": "AWS's own models have no tags, and ChangeOwn still asks for them on the profile that is made",
		"State":         "exact keys in the state bucket, which carries no project's tags",
		"LogsOfStages":  "AWS has no ARN or tags for these, and they work only through API Gateway, for a stage that ChangeOwnApis allows",
		"NoState":       "exact key in the state bucket",
		"Unlock":        "exact key in the state bucket",
		"CloudControl":  "AWS has no condition for these, and judges what each does to a pool or a subscriber by itself",

		"ChangeOwnLiveSources": "AWS has no tags for a data source of AppSync (measured); its name is this environment's alone",

		"ReadUntaggedParts":   "AWS has no tags for an origin access control or a pricing plan",
		"ChangeUntaggedParts": "the same, and TestThePlansThatCostMoneyAreNobodys has what is not allowed",
		"ReadPublished":       "any project of the environment may have published it, and it is for all of them",
		"ReadPublishedTags":   "the project's own path, in which only its apply role writes",

		"ReadZones":            "AWS has no conditions on a zone's tags; the zones are the deployment's own",
		"ChangeOwnNames":       "records have no tags; the exact names hold these",
		"ProveOwnNames":        "the same",
		"LetCognitoServeNames": "the distribution is AWS's own, without tags, and it works only through Cognito; guard-rdk denies those with another's",
		"ReadKeyNames":         "AWS has no resource for it",
		"NameOwnKeys":          "an alias has no tags, and AWS asks ChangeOwnKeys about its key too",
		"ListenToSharedBuses":  "a bus of another project, by the tags rdk:environment and rdk:shared; the subscriber itself is held to both by ChangeOwnEvents",
		"UseKeysOfOthersBuses": "the key of a bus of the same environment, by its tag and by what EventBridge says it is for, and only through EventBridge",
		"ReachZones":           "the roles that the deployment file names, each of which has to trust this one",
	}
	seen := map[string]bool{}
	var managed []map[string]any
	for _, policy := range []string{"DeployPolicy", "WebPolicy", "EventsPolicy", "ServicesPolicy"} {
		for _, s := range at(t, rolesDoc(t), "Resources."+policy+".Properties.PolicyDocument.Statement").([]any) {
			managed = append(managed, s.(map[string]any))
		}
	}
	// Both roles have this one, so its one denial is there and not in guard-rdk.
	for _, v := range at(t, rolesDoc(t), "Resources.SettingsPolicy.Properties.PolicyDocument.Statement").([]any) {
		if s := v.(map[string]any); s["Sid"] != "NeverReadUnpublished" {
			managed = append(managed, s)
		} else if s["Effect"] != "Deny" {
			t.Errorf("NeverReadUnpublished is a %v", s["Effect"])
		}
	}
	for _, s := range append(managed, statements(t, rolesDoc(t), "ApplyRole", "deploy-rdk")...) {
		sid, _ := s["Sid"].(string)
		if s["Effect"] != "Allow" {
			t.Errorf("%s is a %v; denials belong in guard-rdk", sid, s["Effect"])
		}
		for _, r := range list(s["Resource"]) {
			if r == "*" && !slices.Contains([]string{"LogsOfStages", "CloudControl", "CreatePools", "CreateLiveUpdates", "CreateCdns", "ReadUntaggedParts", "ChangeUntaggedParts", "RequestCertificates", "LetCognitoServeNames", "ReadKeyNames", "CreateKeys"}, sid) {
				t.Errorf("%s allows its actions on everything", sid)
			}
		}
		if exceptions[sid] != "" {
			seen[sid] = true
			continue
		}
		both := map[string]int{}
		conds, _ := s["Condition"].(map[string]any)
		for operator, block := range conds {
			if operator == "Null" {
				continue // that a tag is not there: this limits further, and compares nothing
			}
			for key, v := range block.(map[string]any) {
				if _, tag, ok := strings.Cut(key, "Tag/"); ok && tag != "rdk:deletable" { // DeleteOwnQueues, DeleteOwnSecrets, DeleteOwnBuses, DeleteOwnKeys and DeleteOwnCdns ask for that beside them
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
	t.Parallel()
	for _, s := range statements(t, rolesDoc(t), "ApplyRole", "guard-rdk") {
		conds, _ := s["Condition"].(map[string]any)
		if block, ok := conds["StringNotEquals"].(map[string]any); ok && len(block) != 1 {
			t.Errorf("%v compares %d keys in StringNotEquals", s["Sid"], len(block))
		}
	}
}

// longest is every parameter at its longest: a policy other than the default may
// use all that IAM allows of a path and a policy's name.
func longest() fill {
	return fill{strings.Repeat("p", 20), strings.Repeat("e", 8), "/" + strings.Repeat("r", naming.MaxRolePathLength-2) + "/", strings.Repeat("b", 128), strings.Repeat("d", 128), strings.Repeat("a", 128), strings.Repeat("w", 128), strings.Repeat("v", 128), strings.Repeat("g", 128), strings.Repeat("c", 128), strings.Repeat("s", 128), perm.Longest.ParameterPath, perm.Longest.PublishedPath, perm.Longest.PublishedPath, "arn:aws:sns:" + perm.Longest.Region + ":222222222222:" + strings.Repeat("t", 256), names{}}
}

// size is the length of statements as IAM counts it, without whitespace. The bucket's
// and the partition's longest names are longer than the ones that filled uses.
func size(t *testing.T, statements []map[string]any) int {
	t.Helper()
	b, err := json.Marshal(statements)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(b), "state-111111111111-us-east-1-an", strings.Repeat("s", 63))
	return len(strings.ReplaceAll(text, "arn:aws:", "arn:aws-us-gov:"))
}

// IAM counts a role's inline policies together, without whitespace, and takes
// no more than 10,240 characters. A managed policy has 6,144 of its own.
func TestApplyRolePoliciesFit(t *testing.T) {
	t.Parallel()
	total := size(t, inlineStatements(t, rolesDoc(t), "ApplyRole", longest()))
	plan := size(t, inlineStatements(t, rolesDoc(t), "PlanRole", longest()))
	t.Logf("apply role %d, plan role %d, read policy %d", total, plan, ReadOwn)
	// It was 4,868 before SettingsPolicy. What is left is its state, the zones of domain names, and what it may do less than the apply role.
	// Two statements of the use of keys through EventBridge (DD-84, DD-91) took it to 1,768. They are here as the apply role has its own.
	if plan > 1800 {
		t.Errorf("the plan role's inline policies are %d characters, of IAM's 10,240: what it reads of a kind goes in SettingsPolicy", plan)
	}
	// This is far below the limit so that growth is noticed: a kind should cost an
	// action and an ARN in ChangeOwn, about 110 characters at the longest. If it did,
	// raise this. (It was raised for the state that init asks for, NoState. ai-model took
	// it from 5,060 to 5,447, as AWS also asks about the model that a profile is for. Tables
	// (DD-40) took it to 5,679, with six actions and not one: dynamodb:* would let the role
	// read rows by writing them, and copy or share a table. APIs (DD-39) took it to 6,600: what
	// is in an API, its tags, and what AWS asks about logs, each has to be a statement. User
	// pools (DD-42) took it to 7,920: 20 actions, each written out so that none is about users,
	// and Cloud Control's three. Published addresses (DD-43) took it to 8,806: 213 are to write
	// them, and the rest is what both roles have, which is here to leave the read policy's room to
	// what definitions add. Queues (DD-44) took it to 9,626: a queue goes only with a tag that says
	// so, which is a statement, and so is whose function an event source mapping may feed. Then DeployPolicy
	// took it to 7,224: some of what one service alone needs is there, and allows what it did here. Login tokens (DD-46)
	// took it to 7,232, alarms (DD-47) to 7,399, and the open route (DD-48) to 7,406. The name of
	// WebPolicy, in KeepRdk, took it to 7,577, and that AppSync gets a role too (DD-60) to 7,603.
	// Domain names (DD-55) took it to 8,200: three denials, of every role but those of zones, and of
	// others' CDNs, as Cognito needs a permission that has no resource to name. Secrets (DD-61) took it to
	// 8,801: DeployPolicy had no room for DeleteOwnSecrets, so that is here.
	// Vector buckets (DD-67) took it to 9,002: an ARN, and four actions written out, as a wildcard would reach indexes.
	// The same two for events (DD-64), EventsPolicy and that EventBridge gets a role, took it to 9,196,
	// and that no locked file is deleted (DD-74) to 9,227.
	// Names for APIs (DD-69) took it to 9,542: an ARN, and a statement to make one, as AWS shows only the request's tags for that.
	// That EventBridge Scheduler gets a role (DD-70) took it to 9,568, and Step Functions (DD-80) to 9,591.
	// SettingsPolicy and ServicesPolicy (DD-81) took it to 7,655: the statements of APIs, of published addresses and
	// DeleteOwnSecrets are in managed policies now, and KeepRdk names two more.)
	if total > 7700 {
		t.Errorf("the apply role's inline policies are %d characters, of IAM's 10,240: more than a kind or two should add; see Sizes in the boundary's spec", total)
	}
	// It began at 2,611. What a new kind needs beside its lines in ChangeOwn goes there. Alarms took
	// it to 3,431: to make one is a statement, and to read them, which was here and not in the read
	// policy, to leave that one's room to what definitions add. Then the topic became the deployment's own (DD-58),
	// whose name can have 256 characters: 3,801. Live updates (DD-60) took it to 5,368: AWS holds an API, a
	// namespace and a data source in three ways, and WebPolicy's room is for domain names.
	// The dashboard (DD-62) took it to 5,824, with a statement of its own, as its ARN has no Region and it has no tags.
	// DeleteOwnSecrets (DD-61) would have taken it over the limit, so that was inline until DD-81.
	// Vector buckets (DD-67) took it to 5,975: reading them was here, in a statement that was there, as ReadPolicy's room is for what definitions add.
	// SettingsPolicy (DD-81) took it to 5,117, with DeleteOwnSecrets. A new kind's own statements go in ServicesPolicy.
	managed := size(t, deployStatements(t, rolesDoc(t), longest())) + len(`{"Version":"2012-10-17","Statement":}`)
	t.Logf("deploy policy %d", managed)
	if managed > 5200 {
		t.Errorf("the deploy policy is %d characters, of IAM's 6,144: more than a kind or two should add", managed)
	}
	// It began at 2,567. Domain names (DD-55) took it to 4,691, and reading the names of APIs (DD-69) to 4,762, without a name: records and
	// certificates have no name in their ARN, so each needs its conditions. The rest is for the
	// names themselves, about four times the length of each, and 40 characters more for its proof (DD-66): CheckZones counts them.
	// SettingsPolicy (DD-81) took it to 3,834, as what reads CDNs is there.
	web := size(t, webStatements(t, rolesDoc(t), longest())) + len(`{"Version":"2012-10-17","Statement":}`)
	t.Logf("web policy %d", web)
	if web > 3900 {
		t.Errorf("the web policy is %d characters, of IAM's 6,144, which leaves too little for domain names", web)
	}
	// It began at 1,938 (DD-64), all that the three parts of events need. What is new is held by the tags in the
	// request, which is a statement of its own. The backups of tables (DD-75) took it to 2,252, with one action: the
	// inline policies had too little room left for the kinds that were on their way.
	// Schedules (DD-70) took it to 3,238: their groups are in the same statements, and the schedules themselves,
	// which have no tags, in one more. Step functions (DD-80) took it to 3,852, all in statements that were there: what reads
	// them, makes them, changes them and deletes them is held by the same tags. That is for all three parts of the kind.
	// SettingsPolicy (DD-81) took it to 2,929, as what reads all of them is there. Events for other projects (DD-91) took it to 3,563: who
	// may listen to its own buses, and listening to another project's, are each held by something else.
	events := size(t, eventsStatements(t, rolesDoc(t), longest())) + len(`{"Version":"2012-10-17","Statement":}`)
	t.Logf("events policy %d", events)
	if events > 3600 {
		t.Errorf("the events policy is %d characters, of IAM's 6,144: more than event buses, the backups of tables, schedules and step functions should need", events)
	}
	// What both roles read beside ReadPolicy, once for both (DD-81). It began at 3,837, of which the longest topic for
	// alarms is some 300. What both roles read of a new kind goes there. Encryption keys (DD-84) took it to 4,251.
	settings := size(t, settingsStatements(t, rolesDoc(t), longest())) + len(`{"Version":"2012-10-17","Statement":}`)
	t.Logf("settings policy %d", settings)
	if settings > 4300 {
		t.Errorf("the settings policy is %d characters, of IAM's 6,144: more than a kind or two should add", settings)
	}
	// It began at 1,226 (DD-81), with the statements of APIs, which were inline. A new kind's own statements go there.
	// Encryption keys (DD-84) took it to 3,295: what makes one, changes it, names it, deletes it, uses it and lets DynamoDB keep
	// it is each held by something else, so each is a statement. The key of another project's bus (DD-91) took it to 3,641.
	services := size(t, servicesStatements(t, rolesDoc(t), longest())) + len(`{"Version":"2012-10-17","Statement":}`)
	t.Logf("services policy %d", services)
	if services > 3700 {
		t.Errorf("the services policy is %d characters, of IAM's 6,144: more than a kind or two should add", services)
	}
	// Without its comments it went from 43,288 bytes to 26,769, with queues it was 31,832, and with
	// DeployPolicy 32,138. With alarms it is 34,347, as each role has what reads them. CDNs (DD-54) took it
	// to 39,803, with WebPolicy, and an environment's own topic for alarms (DD-58) to 40,694. Live updates (DD-60) took it to 44,740, and the
	// dashboard (DD-62) to 45,523, or 41,969 with less indentation. Logging in to another project's pool (DD-63) took it to 42,494. Domain names (DD-55) would have taken that to 47,552: seven
	// parameters, and what reads them is in each role. So indentLess takes more away, and it is 44,045. Secrets (DD-61) took it to 45,415, and the alarm of a CDN (DD-65) to 45,390, as it made one statement of three. Vector
	// buckets (DD-67) took it to 46,709, and events (DD-64) to 49,847.
	// Locked files (DD-74) took it to 49,886, and names for APIs (DD-69) to 50,504.
	// The CDN's names (DD-66) and the backups of tables (DD-75) took it to 50,883, and schedules (DD-70) to 52,458.
	// Step functions (DD-80) took it to 54,064. SettingsPolicy (DD-81) took it to 50,289, as what both roles have is there once.
	// Encryption keys (DD-84) took it to 53,483, and events for other projects (DD-91) to 55,644.
	// It goes through the state bucket, where CloudFormation takes 1 MB (DD-68), so the policies are full long before it is. This stops only what makes it grow by mistake.
	if n := len(file(t, render(t, sample()), "workloads-dev/roles.yaml")); n > MaxTemplate/10 {
		t.Errorf("roles.yaml is %d bytes without what definitions add, and was some 50,000: is that meant?", n)
	} else {
		t.Logf("roles.yaml is %d bytes", n)
	}
}

// The version tells the pipeline whether deployed roles can deploy this rdk's
// Terraform. The hash pins the template: when this fails, decide whether roles
// from the previous template can still deploy the generated Terraform, and may. If
// not, raise RolesVersion here and in roles.yaml; then update the hash.
func TestRolesVersionIsPinnedToTheTemplate(t *testing.T) {
	t.Parallel()
	const version, hash = 43, "f52efb16620d3e4125a2139ead3a18680d702f5a95f89031b32017787edbfc6f"
	if RolesVersion != version {
		t.Errorf("RolesVersion = %d, and the template pinned here is version %d", RolesVersion, version)
	}
	if got, err := RolesTemplateSHA256(perm.Policy{}); err != nil || got != hash {
		t.Errorf("the roles template's hash is %s, want %s", got, hash)
	}
	if got := at(t, rolesDoc(t), "Outputs.RolesVersion.Value"); got != fmt.Sprint(version) {
		t.Errorf("the RolesVersion output is %v, want %d", got, version)
	}
}

// boundaryCases is what a role with the boundary may do at most: the cases are
// evaluated for a role whose own policies allow everything, which is the worst
// that the apply role can make.
func boundaryCases() []policyCase {
	own := keys{"aws:ResourceTag/rdk:project": {"acme"}, "aws:ResourceTag/rdk:environment": {"dev"}}
	other := keys{"aws:ResourceTag/rdk:project": {"acme-dev"}, "aws:ResourceTag/rdk:environment": {"x"}}
	sibling := keys{"aws:ResourceTag/rdk:project": {"acme"}, "aws:ResourceTag/rdk:environment": {"prod"}}
	none := keys{}
	labelled := func(k keys, label string) keys {
		out := maps.Clone(k)
		out["secretsmanager:VersionStage"] = []string{label}
		return out
	}
	// lets is the tags of another project's pool, whose test logins are for the projects in value too.
	lets := func(environment, value string) keys {
		return keys{"aws:ResourceTag/rdk:project": {"core"}, "aws:ResourceTag/rdk:environment": {environment}, "aws:ResourceTag/rdk:test-logins-for": {value}}
	}
	const objects = "s3:GetObject s3:PutObject s3:DeleteObject s3:AbortMultipartUpload"
	const handle = "sqs:ReceiveMessage sqs:DeleteMessage sqs:ChangeMessageVisibility sqs:GetQueueAttributes sqs:SendMessage"
	const rows = "dynamodb:BatchGetItem dynamodb:BatchWriteItem dynamodb:ConditionCheckItem dynamodb:DeleteItem dynamodb:GetItem dynamodb:PutItem dynamodb:Query dynamodb:UpdateItem"
	const streams = "dynamodb:GetRecords dynamodb:GetShardIterator dynamodb:DescribeStream"
	const sends = "events:PutRawEvents"
	// ofBucket is the tags of the vector bucket that a call is on or that has the index. A function's
	// index has none of its own.
	ofBucket := func(project, environment string) keys {
		return keys{"s3vectors:VectorBucketTag/rdk:project": {project}, "s3vectors:VectorBucketTag/rdk:environment": {environment}}
	}
	const index = vectorARN + "acme-dev-search/index/notes"
	return []policyCase{
		{"write its logs", true, "logs:CreateLogStream logs:PutLogEvents", logARN + "/acme/dev/api:log-stream:2026/12/25/[$LATEST]0", none},
		{"send traces", true, "xray:PutTraceSegments xray:PutTelemetryRecords xray:GetSamplingRules xray:GetSamplingTargets xray:GetSamplingStatisticSummaries", "*", none},
		{"ask for credentials that can do less", true, "sts:GetScopedCredentials", "*", none},
		{"read numbers, whose they are being no matter", true, "cloudwatch:GetMetricStatistics", "*", none},
		{"read them in the way that costs from the first, or find out which there are", false, "cloudwatch:GetMetricData cloudwatch:ListMetrics cloudwatch:GetMetricWidgetImage", "*", own},
		{"change alarms, dashboards or numbers", false, "cloudwatch:PutMetricAlarm cloudwatch:DeleteAlarms cloudwatch:DisableAlarmActions cloudwatch:SetAlarmState cloudwatch:PutDashboard cloudwatch:PutMetricData", "*", own},
		{"use its buckets' objects", true, objects, bucketARN + "acme-dev-photos/a/b", own},
		{"list its buckets", true, "s3:ListBucket", bucketARN + "acme-dev-photos", own},
		{"use a bucket whose tags do not count yet", true, objects, bucketARN + "acme-dev-photos/a", none},
		{"use the rows of its tables", true, rows, tableARN + "acme-dev-main", own},

		{"make, fill, search and delete the indexes of its vector buckets", true, vectorUses, index, ofBucket("acme", "dev")},
		{"see which indexes there are", true, "s3vectors:ListIndexes", vectorARN + "acme-dev-search", ofBucket("acme", "dev")},
		{"use an index of a bucket with no tags", false, vectorUses, index, none},
		{"use an index by tags of its own", false, vectorUses, index, own},
		{"use an index of a bucket with one of the tags", false, vectorUses, index, keys{"s3vectors:VectorBucketTag/rdk:project": {"acme"}}},
		{"use an index of a bucket with the other tag", false, vectorUses, index, keys{"s3vectors:VectorBucketTag/rdk:environment": {"dev"}}},
		{"use an index of another project's bucket whose name overlaps", false, vectorUses, vectorARN + "acme-dev-x-search/index/notes", ofBucket("acme-dev", "x")},
		{"use an index of another environment's bucket", false, vectorUses, vectorARN + "acme-prod-search/index/notes", ofBucket("acme", "prod")},
		{"use an index of a bucket with another name, by its tags alone", false, vectorUses, vectorARN + "payroll/index/notes", ofBucket("acme", "dev")},
		{"see the indexes of another environment's bucket", false, "s3vectors:ListIndexes", vectorARN + "acme-prod-search", ofBucket("acme", "prod")},
		{"tag an index", false, "s3vectors:TagResource s3vectors:UntagResource s3vectors:UpdateIndexMode", index, ofBucket("acme", "dev")},
		{"change a vector bucket, or make or delete one", false, "s3vectors:CreateVectorBucket s3vectors:DeleteVectorBucket s3vectors:TagResource s3vectors:PutVectorBucketPolicy s3vectors:PutVectorBucketLogging s3vectors:PutVectorBucketDefaultIndexMode", vectorARN + "acme-dev-search", ofBucket("acme", "dev")},
		{"see the vector buckets of the account", false, "s3vectors:ListVectorBuckets", noARN, none},

		{"handle its queues' messages, and send some", true, handle, queueARN + "acme-dev-jobs", own},
		{"use a queue with no tags", false, handle, queueARN + "acme-dev-jobs", none},
		{"use a queue with one of the tags", false, handle, queueARN + "acme-dev-jobs", keys{"aws:ResourceTag/rdk:project": {"acme"}}},
		{"use a queue with the other tag", false, handle, queueARN + "acme-dev-jobs", keys{"aws:ResourceTag/rdk:environment": {"dev"}}},
		{"use another project's queue whose name overlaps", false, handle, queueARN + "acme-dev-x-jobs", other},
		{"use another environment's queue", false, handle, queueARN + "acme-prod-jobs", sibling},
		{"use a queue with another name, by its tags alone", false, handle, queueARN + "payroll", own},
		{"change a queue, empty it, or move its messages", false, "sqs:SetQueueAttributes sqs:DeleteQueue sqs:TagQueue sqs:PurgeQueue sqs:StartMessageMoveTask sqs:AddPermission", queueARN + "acme-dev-jobs", own},

		{"read its secrets, by the label in use and the one before", true, "secretsmanager:GetSecretValue", secretARN + "acme-dev-push-key-AbCdEf", labelled(own, "AWSCURRENT")},
		{"read the value before", true, "secretsmanager:GetSecretValue", secretARN + "acme-dev-push-key-AbCdEf", labelled(own, "AWSPREVIOUS")},
		{"read a value with another label", false, "secretsmanager:GetSecretValue", secretARN + "acme-dev-push-key-AbCdEf", labelled(own, "AWSPENDING")},
		{"read a value without a label, or by its id", false, "secretsmanager:GetSecretValue", secretARN + "acme-dev-push-key-AbCdEf", own},
		{"read a secret with no tags", false, "secretsmanager:GetSecretValue", secretARN + "acme-dev-push-key-AbCdEf", labelled(none, "AWSCURRENT")},
		{"read a secret with one of the tags", false, "secretsmanager:GetSecretValue", secretARN + "acme-dev-push-key-AbCdEf", labelled(keys{"aws:ResourceTag/rdk:project": {"acme"}}, "AWSCURRENT")},
		{"read another project's secret whose name overlaps", false, "secretsmanager:GetSecretValue", secretARN + "acme-dev-x-key-AbCdEf", labelled(other, "AWSCURRENT")},
		{"read another environment's secret", false, "secretsmanager:GetSecretValue", secretARN + "acme-prod-push-key-AbCdEf", labelled(sibling, "AWSCURRENT")},
		{"read a secret with another name, by its tags alone", false, "secretsmanager:GetSecretValue", secretARN + "payroll-AbCdEf", labelled(own, "AWSCURRENT")},
		{"set a secret, or say who may read it", false, strings.TrimPrefix(secretValues, "secretsmanager:GetSecretValue ") + " secretsmanager:DeleteSecret secretsmanager:TagResource", secretARN + "acme-dev-push-key-AbCdEf", labelled(own, "AWSCURRENT")},

		// What holds it to a service is the role's own policy, as the boundary has no room for that.
		{"use its encryption keys", true, "kms:Decrypt kms:GenerateDataKey", keyARN + "k", own},
		{"use an encryption key with no tags", false, "kms:Decrypt kms:GenerateDataKey", keyARN + "k", none},
		{"use an encryption key with one of the tags", false, "kms:Decrypt kms:GenerateDataKey", keyARN + "k", keys{"aws:ResourceTag/rdk:project": {"acme"}}},
		{"use an encryption key with the other tag", false, "kms:Decrypt kms:GenerateDataKey", keyARN + "k", keys{"aws:ResourceTag/rdk:environment": {"dev"}}},
		{"use another project's encryption key", false, "kms:Decrypt kms:GenerateDataKey", keyARN + "k", other},
		{"change an encryption key, or let someone use it", false, keyChanges + " kms:CreateKey kms:CreateGrant kms:ScheduleKeyDeletion kms:DisableKey kms:EnableKey", keyARN + "k", merge(own, keys{"aws:ResourceTag/rdk:deletable": {"true"}})},

		// AWS ignores tags for this one (measured), so the name alone holds it.
		{"send live updates", true, "appsync:EventPublish", namespaceARN + "acme-dev-changes", none},
		{"send another environment's live updates", false, "appsync:EventPublish", namespaceARN + "acme-prod-changes", own},
		{"send with another name", false, "appsync:EventPublish", namespaceARN + "payroll", own},
		{"listen, or change live updates", false, "appsync:EventConnect appsync:EventSubscribe appsync:UpdateApi appsync:CreateApiKey appsync:ListApiKeys appsync:UpdateChannelNamespace appsync:GraphQL", namespaceARN + "acme-dev-changes", own},
		{"ask its functions, as AppSync does", true, "lambda:InvokeFunction", fnARN + "acme-dev-may-listen", own},
		{"ask a function with no tags", false, "lambda:InvokeFunction", fnARN + "acme-dev-may-listen", none},
		{"ask a function with one of the tags", false, "lambda:InvokeFunction", fnARN + "acme-dev-may-listen", keys{"aws:ResourceTag/rdk:project": {"acme"}}},
		{"ask a function with the other tag", false, "lambda:InvokeFunction", fnARN + "acme-dev-may-listen", keys{"aws:ResourceTag/rdk:environment": {"dev"}}},
		{"ask another project's function whose name overlaps", false, "lambda:InvokeFunction", fnARN + "acme-dev-x-may-listen", other},
		{"ask another environment's function", false, "lambda:InvokeFunction", fnARN + "acme-prod-may-listen", sibling},
		{"ask a function with another name, by its tags alone", false, "lambda:InvokeFunction", fnARN + "payroll", own},

		{"start a job of its step functions, and wait for a short one", true, "states:StartExecution states:StartSyncExecution", machineARN + "acme-dev-close-account", own},
		{"start a job of a step function with no tags", false, "states:StartExecution states:StartSyncExecution", machineARN + "acme-dev-close-account", none},
		{"start a job of a step function with one of the tags", false, "states:StartExecution states:StartSyncExecution", machineARN + "acme-dev-close-account", keys{"aws:ResourceTag/rdk:project": {"acme"}}},
		{"start another project's job whose name overlaps", false, "states:StartExecution states:StartSyncExecution", machineARN + "acme-dev-x-close", other},
		{"start another environment's job", false, "states:StartExecution states:StartSyncExecution", machineARN + "acme-prod-close-account", sibling},
		{"start a job by its tags alone", false, "states:StartExecution states:StartSyncExecution", machineARN + "payroll", own},
		// The token says which step it is, and nothing in the call says whose, so no policy can.
		{"say what came of a step that waits", true, answers, noARN, none},
		{"see jobs, stop them or do them again", false, "states:DescribeExecution states:GetExecutionHistory states:ListExecutions states:StopExecution states:RedriveExecution", jobARN + "acme-dev-close-account:a1", own},
		{"change a step function", false, "states:CreateStateMachine states:DeleteStateMachine states:TagResource " + machineChanges, machineARN + "acme-dev-close-account", own},
		{"have the errors of short jobs sent to its log", true, deliversLogs, noARN, none},

		{"scan a table, or use PartiQL, which can", false, "dynamodb:Scan dynamodb:PartiQLSelect dynamodb:PartiQLInsert dynamodb:PartiQLUpdate dynamodb:PartiQLDelete", tableARN + "acme-dev-main", own},
		// A stream does not have its table's tags, so the name alone holds it.
		{"read the streams of its tables", true, streams, tableARN + "acme-dev-main/stream/2026-12-31T00:00:00.000", none},
		{"see which streams there are", true, "dynamodb:ListStreams", noARN, none},
		{"read another environment's streams", false, streams, tableARN + "acme-prod-main/stream/2026", own},
		{"read the streams of a table with another name", false, streams, tableARN + "payroll/stream/2026", own},
		{"read a table's stream as if it were a table", false, "dynamodb:Query dynamodb:GetItem", tableARN + "acme-dev-main/stream/2026", none},

		{"send events to its buses", true, sends, busARN + "acme-dev-events/a1", own},
		{"send to a bus with no tags", false, sends, busARN + "acme-dev-events/a1", none},
		{"send to a bus with one of the tags", false, sends, busARN + "acme-dev-events/a1", keys{"aws:ResourceTag/rdk:project": {"acme"}}},
		{"send to a bus with the other tag", false, sends, busARN + "acme-dev-events/a1", keys{"aws:ResourceTag/rdk:environment": {"dev"}}},
		{"send to another project's bus whose name overlaps", false, sends, busARN + "acme-dev-x-events/a1", other},
		{"send to another environment's bus", false, sends, busARN + "acme-prod-events/a1", sibling},
		{"send to a bus with another name, by its tags alone", false, sends, busARN + "payroll/a1", own},
		{"send to the account's default bus", false, "events:PutEvents", "arn:aws:events:us-east-1:111111111111:event-bus/default", none},
		{"send to its own bus by the call for buses of the older kind", false, "events:PutEvents", busARN + "acme-dev-events/a1", own},
		{"change a bus, or listen to one", false, "events:CreateSubscriber events:UpdateSubscriber events:DeleteEventBus events:UpdateEventBus events:TagResource events:PutResourcePolicy", busARN + "acme-dev-events/a1", own},
		{"change or copy a table", false, "dynamodb:UpdateTable dynamodb:DeleteTable dynamodb:UpdateTimeToLive dynamodb:UpdateContinuousBackups dynamodb:TagResource dynamodb:ExportTableToPointInTime dynamodb:PutResourcePolicy dynamodb:CreateBackup", tableARN + "acme-dev-main", own},
		{"use a table with no tags", false, rows, tableARN + "acme-dev-main", none},
		{"use a table with one of the tags", false, rows, tableARN + "acme-dev-main", keys{"aws:ResourceTag/rdk:project": {"acme"}}},
		{"use a table with the other tag", false, rows, tableARN + "acme-dev-main", keys{"aws:ResourceTag/rdk:environment": {"dev"}}},
		{"use another project's table whose name overlaps", false, rows, tableARN + "acme-dev-x-main", other},
		{"use another environment's table", false, rows, tableARN + "acme-prod-main", sibling},
		{"use a table with another name, by its tags alone", false, rows, tableARN + "payroll", own},

		{"use its models, wherever they are", true, "bedrock:InvokeModel bedrock:InvokeModelWithResponseStream", profileARN, own},
		{"and the model behind the profile", true, "bedrock:InvokeModel bedrock:InvokeModelWithResponseStream", modelARN, keys{"bedrock:InferenceProfileArn": {profileARN}}},

		{"call an API", true, "execute-api:Invoke", callARN + "/$default/GET/threads/a", none},
		{"call an API's new code", true, "execute-api:Invoke", callARN + "/canary/GET/threads/a", none},
		{"call a stage whose name only begins so", false, "execute-api:Invoke", callARN + "/canary2/GET/threads", none},
		{"call a REST API, which has no such stage", false, "execute-api:Invoke", callARN + "/live/GET/threads", none},
		{"call an API in another account", false, "execute-api:Invoke", strings.Replace(callARN, "111111111111", "222222222222", 1) + "/$default/GET/x", none},
		{"call new code of an API in another account", false, "execute-api:Invoke", strings.Replace(callARN, "111111111111", "222222222222", 1) + "/canary/GET/x", none},
		{"talk to a WebSocket API's clients, or change an API", false, "execute-api:ManageConnections apigateway:PATCH apigateway:GET", callARN + "/$default/POST/x", own},

		{"use another project's model", false, "bedrock:InvokeModel bedrock:InvokeModelWithResponseStream", profileARN, other},
		{"use another environment's model", false, "bedrock:InvokeModel bedrock:InvokeModelWithResponseStream", profileARN, sibling},
		{"use a model by a profile with no tags", false, "bedrock:InvokeModel bedrock:InvokeModelWithResponseStream", profileARN, none},
		{"use a model by a profile with one tag", false, "bedrock:InvokeModel", profileARN, keys{"aws:ResourceTag/rdk:project": {"acme"}}},
		{"use a model with no profile", false, "bedrock:InvokeModel bedrock:InvokeModelWithResponseStream", modelARN, none},
		{"use a model by AWS's own profile", false, "bedrock:InvokeModel bedrock:InvokeModelWithResponseStream", modelARN, keys{"bedrock:InferenceProfileArn": {crossARN}}},
		{"use AWS's own profile", false, "bedrock:InvokeModel bedrock:InvokeModelWithResponseStream", crossARN, none},
		{"use a model by another account's profile", false, "bedrock:InvokeModel", modelARN, keys{"bedrock:InferenceProfileArn": {"arn:aws:bedrock:us-west-2:222222222222:application-inference-profile/x"}}},
		{"change a profile, or do more with a model", false, "bedrock:CreateInferenceProfile bedrock:DeleteInferenceProfile bedrock:TagResource bedrock:GetInferenceProfile bedrock:CreateModelInvocationJob bedrock:InvokeAgent", profileARN, own},

		// Without this, a destroyed function's late logs cannot make its group again.
		{"create a log group", false, "logs:CreateLogGroup", logARN + "/acme/dev/api", none},
		{"write another environment's logs", false, "logs:CreateLogStream logs:PutLogEvents", logARN + "/acme/prod/api:log-stream:x", none},
		{"write Lambda's default log group", false, "logs:CreateLogStream logs:PutLogEvents", logARN + "/aws/lambda/acme-dev-api:log-stream:x", none},
		{"use another project's bucket whose name overlaps", false, objects, bucketARN + "acme-dev-x-photos/a", other},
		{"use another environment's bucket", false, objects, bucketARN + "acme-prod-photos/a", sibling},
		{"use a bucket tagged for another environment", false, objects, bucketARN + "acme-dev-photos/a", sibling},
		{"use a bucket tagged for another project", false, objects, bucketARN + "acme-dev-photos/a", keys{"aws:ResourceTag/rdk:project": {"acme-dev"}, "aws:ResourceTag/rdk:environment": {"dev"}}},
		{"use a bucket with another name", false, objects, bucketARN + "payroll/a", none},
		{"use a bucket with another name, by its tags alone", false, objects, bucketARN + "payroll/a", own},
		{"list a bucket with another name", false, "s3:ListBucket", bucketARN + "payroll", none},
		{"change a bucket", false, "s3:PutBucketPolicy s3:DeleteBucket s3:PutBucketAbac s3:TagResource s3:PutObjectAcl", bucketARN + "acme-dev-photos", own},
		{"read or write any state", false, objects, stateARN + "/acme/dev/terraform.tfstate", none},
		{"change identities", false, "iam:CreateRole iam:PutRolePolicy iam:AttachRolePolicy iam:PassRole iam:DeleteRolePermissionsBoundary iam:CreatePolicyVersion iam:CreateUser iam:CreateAccessKey", "*", own},
		{"become another role", false, "sts:AssumeRole sts:TagSession sts:SetSourceIdentity", roleARN + "admin", none},
		{"change functions", false, "lambda:UpdateFunctionCode lambda:UpdateFunctionConfiguration", "*", own},
		{"log in tests with a secret of a test login", true, testSecrets, poolARN, own},
		{"do that in another project's pool", false, testSecrets, poolARN, other},
		{"do that in another environment's pool", false, testSecrets, poolARN, sibling},
		{"do that in an untagged pool", false, testSecrets, poolARN, none},
		{"do that in a pool that is for its tests too", true, testSecrets, poolARN, lets("dev", "/acme/")},
		{"in one that is for others' tests as well", true, testSecrets, poolARN, lets("dev", "/a/acme/z/")},
		{"in one that is only for others' tests", false, testSecrets, poolARN, lets("dev", "/other/more/")},
		{"in one for a project whose name overlaps", false, testSecrets, poolARN, lets("dev", "/acme-dev/my-acme/acmes/")},
		{"in one with a tag that is not as rdk writes it", false, testSecrets, poolARN, lets("dev", "acme")},
		{"in one with a pattern for a tag", false, testSecrets, poolARN, lets("dev", "/*/")},
		{"in one with no name in its tag", false, testSecrets, poolARN, lets("dev", "//")},
		{"in one for its tests in another environment", false, testSecrets, poolARN, lets("prod", "/acme/")},
		{"in one for its tests in no environment", false, testSecrets, poolARN, keys{"aws:ResourceTag/rdk:test-logins-for": {"/acme/"}}},
		{"do more in a pool that is for its tests", false, "cognito-idp:DescribeUserPoolClient cognito-idp:UpdateUserPoolClient cognito-idp:CreateUserPoolClient cognito-idp:ListUserPoolClients cognito-idp:ListUsers cognito-idp:AdminInitiateAuth cognito-idp:AdminCreateUser cognito-idp:TagResource", poolARN, lets("dev", "/acme/")},
		{"use a user pool, or change one by Cloud Control", false, "cognito-idp:DescribeUserPool cognito-idp:DescribeUserPoolClient cognito-idp:ListUsers cognito-idp:AdminInitiateAuth cognito-idp:AdminCreateUser cognito-idp:UpdateUserPool cloudformation:GetResource cloudformation:UpdateResource", poolARN, own},
		{"use anything else", false, "ssm:GetParameter secretsmanager:GetSecretValue kinesis:GetRecords kms:Decrypt cloudformation:UpdateStack ec2:RunInstances", "*", own},
	}
}

func TestBoundaryLimitsTheExecutionRoles(t *testing.T) {
	t.Parallel()
	// A role's own policies cannot matter: this one allows everything.
	admin := []map[string]any{{"Effect": "Allow", "Action": []any{"*"}, "Resource": "*"}}
	statements := boundaryStatements(t, byDefault(t, "acme", "dev"))
	wrong := func(c policyCase, r request) bool {
		allow, deny := verdict(t, admin, r)
		within, denied := verdict(t, statements, r)
		return (allow && !deny && within && !denied) != c.allowed
	}
	for _, c := range boundaryCases() {
		for _, r := range c.requests() {
			if wrong(c, r) {
				t.Errorf("%s: %s on %s: allowed %v, want %v", c.name, r.action, r.resource, !c.allowed, c.allowed)
			}
		}
	}
	if t.Failed() {
		return
	}
	everyActionMatters(t, statements, func() bool {
		// TestBoundaryKeepsTheStateWhateverItsName, for the one denial.
		if _, deny := verdict(t, statements, request{action: "s3:GetObject", resource: stateARN + "/x"}); !deny {
			return true
		}
		return slices.ContainsFunc(boundaryCases(), func(c policyCase) bool {
			return slices.ContainsFunc(c.requests(), func(r request) bool { return wrong(c, r) })
		})
	})
}

// eachWithEach calls f with every action that the statements or the cases of the boundary have, on every
// resource of its service and with every tag that a case has. AWS never asks about an action on another
// service's ARN: its list of actions has the kinds of ARN of each.
func eachWithEach(statements []map[string]any, f func(request)) {
	actions := map[string]bool{}
	type on struct {
		resource string
		keys     keys
	}
	var places []on
	for _, s := range statements {
		for _, a := range list(s["Action"]) {
			actions[a] = true
		}
	}
	seen := map[string]bool{}
	for _, c := range boundaryCases() {
		for _, r := range c.requests() {
			actions[r.action] = true
			if id := fmt.Sprint(r.resource, r.keys); !seen[id] {
				seen[id] = true
				places = append(places, on{r.resource, r.keys})
			}
		}
	}
	for a := range actions {
		service, _, _ := strings.Cut(a, ":")
		for _, p := range places {
			if arn := strings.Split(p.resource, ":"); len(arn) < 3 || arn[2] == service {
				f(request{a, p.resource, p.keys})
			}
		}
	}
}

// UseOwnTagged is one statement for the sake of its length. IAM allows each of its actions on each of
// its resources. So it may have one resource for each service, and then it allows what a statement
// for each service would.
func TestOneStatementAllowsWhatOneForEachServiceWould(t *testing.T) {
	t.Parallel()
	together := boundaryStatements(t, byDefault(t, "acme", "dev"))
	i := slices.IndexFunc(together, func(s map[string]any) bool { return s["Sid"] == "UseOwnTagged" })
	if i < 0 {
		t.Fatal("the boundary has no UseOwnTagged")
	}
	actions, resources := map[string][]any{}, map[string]string{}
	for _, a := range list(together[i]["Action"]) {
		service, _, _ := strings.Cut(a, ":")
		actions[service] = append(actions[service], a)
	}
	for _, r := range list(together[i]["Resource"]) {
		service := strings.Split(r, ":")[2]
		if resources[service] != "" || actions[service] == nil {
			t.Errorf("%s: want one resource for each service that has an action", r)
		}
		resources[service] = r
	}
	apart := slices.Delete(slices.Clone(together), i, i+1)
	for service, a := range actions {
		if resources[service] == "" {
			t.Errorf("%v has no resource", a)
		}
		apart = append(apart, map[string]any{"Effect": "Allow", "Action": a, "Resource": resources[service], "Condition": together[i]["Condition"]})
	}
	n, allowed := 0, 0
	eachWithEach(together, func(r request) {
		a, d := verdict(t, together, r)
		a2, d2 := verdict(t, apart, r)
		if a != a2 || d != d2 {
			t.Errorf("%s on %s with %v: allowed %v and denied %v, and apart %v and %v", r.action, r.resource, r.keys, a, d, a2, d2)
		}
		n++
		if a && !d {
			allowed++
		}
	})
	if t.Logf("%d of %d requests are allowed", allowed, n); allowed < 100 {
		t.Error("that is too few to say anything")
	}
}

// The state's bucket can have a name that fits a project's, as its prefix is the
// deployment's choice. No function may read it: state holds secrets.
func TestBoundaryKeepsTheStateWhateverItsName(t *testing.T) {
	t.Parallel()
	for _, on := range []string{"/state/dev/terraform.tfstate", ""} {
		r := request{action: "s3:GetObject", resource: stateARN + on}
		if on == "" {
			r.action = "s3:ListBucket"
		}
		// The state bucket is state-111111111111-...: project state, environment 111.
		if _, deny := verdict(t, boundaryStatements(t, byDefault(t, "state", "111")), r); !deny {
			t.Errorf("%s on %s is not denied", r.action, r.resource)
		}
	}
}

// A kind's connections give an execution role its permissions, and the boundary
// must allow them too, or the function is refused at run time and nowhere sooner.
// A kind that offers a new action, or on a new sort of resource, fails here until
// the boundary has it (and RolesVersion is raised).
func TestBoundaryAllowsWhatConnectionsGrant(t *testing.T) {
	t.Parallel()
	statements := boundaryStatements(t, byDefault(t, "acme", "dev"))
	arns := map[string]string{"s3-bucket": bucketARN + "acme-dev-photos", "dynamodb-table": tableARN + "acme-dev-main", "vector-bucket": vectorARN + "acme-dev-photos", "http-api": callARN, "external-api": callARN, "queue": queueARN + "acme-dev-photos", "secret": secretARN + "acme-dev-photos-AbCdEf", "user-pool": poolARN, "external-user-pool": poolARN, "event-bus": busARN + "acme-dev-photos", "stepfunction": machineARN + "acme-dev-photos"}
	// A table's, a queue's and a user pool's tags count from the start, and a new bucket's do not yet.
	own := keys{"aws:ResourceTag/rdk:project": {"acme"}, "aws:ResourceTag/rdk:environment": {"dev"}}
	tags := map[string]keys{"dynamodb-table": own, "queue": own, "secret": own, "user-pool": own, "event-bus": own, "stepfunction": own,
		"vector-bucket":      {"s3vectors:VectorBucketTag/rdk:project": {"acme"}, "s3vectors:VectorBucketTag/rdk:environment": {"dev"}}, // an index has none
		"external-user-pool": {"aws:ResourceTag/rdk:project": {"core"}, "aws:ResourceTag/rdk:environment": {"dev"}, "aws:ResourceTag/rdk:test-logins-for": {"/acme/"}}}
	// A policy that a kind's module writes names what only AWS knows, so these stand for it.
	documents := map[string][]request{"ai-model": {
		{resource: profileARN, keys: keys{"aws:ResourceTag/rdk:project": {"acme"}, "aws:ResourceTag/rdk:environment": {"dev"}}},
		{resource: modelARN, keys: keys{"bedrock:InferenceProfileArn": {profileARN}}},
		{resource: "arn:aws:bedrock:::foundation-model/cohere.rerank-v3-5:0", keys: keys{"bedrock:InferenceProfileArn": {profileARN}}},
	}, "live-updates": {{resource: namespaceARN + "acme-dev-photos"}}}
	granted := 0
	for _, k := range kind.All() {
		o, ok := k.(kind.Offerer)
		if !ok {
			continue
		}
		arn := arns[k.Name()]
		var attrs map[string]any
		if r, ok := k.(kind.DocumentReader); ok { // an API with the call of the setting's example
			var ds []diag.Diagnostic
			text := anAPI
			if k.Name() == "stepfunction" { // of the type that can do more
				attrs, text = map[string]any{"type": "express"}, "StartAt: Done\nStates: { Done: { Type: Succeed } }\n"
			}
			if attrs, ds = r.WithDocument(attrs, []byte(text)); len(ds) > 0 {
				t.Fatal(ds)
			}
		}
		if f, ok := k.(kind.Fetcher); ok { // the same, of another project
			given := map[string]any{"name": "photos", "openapi": "https://example.com/openapi.json"}
			text, fe := f.FormatFetched("the document", []byte(anAPI))
			if fe != nil {
				t.Fatal(fe)
			}
			var wrong []schema.FieldError
			if attrs, wrong = f.WithFetched(given, map[string][]byte{f.Fetches(given)[0].Name: text}); len(wrong) > 0 {
				t.Fatal(wrong)
			}
		}
		for _, settings := range everySetting(t, o.Offer().Settings) {
			if _, ok := k.(kind.KeyUser); ok {
				attrs = map[string]any{schema.EncryptionKey: "ours"}
			}
			effects, err := o.Effects("photos", attrs, settings, []string{"acme-dev-photos"}, []offer.Capability{offer.Principal, offer.KeyValue})
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range effects {
				if d, ok := e.Document(); ok {
					if len(documents[k.Name()]) == 0 {
						t.Fatalf("nothing here for the policy of a %s's module: add what it is on, and to the boundary", k.Name())
					}
					for _, action := range d.Actions {
						for _, r := range documents[k.Name()] {
							granted++
							r.action = action
							if allow, deny := verdict(t, statements, r); !allow || deny {
								t.Errorf("%s grants %s on %s, which the boundary refuses", k.Name(), r.action, r.resource)
							}
						}
					}
				}
				p, ok := e.Policy()
				if !ok || p.Effect != "Allow" {
					continue // a lambda's permission is in the function's own policy, which no boundary limits
				}
				if arn == "" {
					t.Fatalf("no ARN here for a %s: add one, and what it grants to the boundary", k.Name())
				}
				for _, action := range p.Actions {
					for _, res := range p.Resources {
						granted++
						on := res.Render(func(_, suffix string) string { return arn + suffix })
						calls := []request{{action: action, resource: on, keys: tags[k.Name()]}}
						if strings.HasPrefix(action, "kms:") { // on the store's key
							calls = []request{{action: action, resource: keyARN + "k", keys: own}}
						}
						if k.Name() == "secret" { // the boundary asks for the label that the connection's condition has
							calls = nil
							for _, label := range p.Condition[0].Keys[0].Values {
								with := maps.Clone(own)
								with[p.Condition[0].Keys[0].Name] = []string{label}
								calls = append(calls, request{action: action, resource: on, keys: with})
							}
						}
						for _, r := range calls {
							if allow, deny := verdict(t, statements, r); !allow || deny {
								t.Errorf("%s %v grants %s on %s, which the boundary refuses", k.Name(), settings, r.action, r.resource)
							}
						}
					}
				}
			}
		}
	}
	if granted == 0 {
		t.Error("no connection grants anything, so this tested nothing")
	}
}

// What a function's limits need of its role, no connection gives, so the boundary has to
// have it as well. It may let the role become no other: that would lose the limits.
func TestBoundaryAllowsWhatLimitsNeed(t *testing.T) {
	t.Parallel()
	statements := boundaryStatements(t, byDefault(t, "acme", "dev"))
	needed := 0
	for _, k := range kind.All() {
		l, ok := k.(kind.Limiter)
		if !ok {
			continue
		}
		for _, p := range l.LimitPolicies() {
			for _, action := range p.Actions {
				needed++
				resource, _ := p.Resources[0].Literal()
				if allow, deny := verdict(t, statements, request{action: action, resource: resource}); !allow || deny {
					t.Errorf("limits of a %s need %s on %s, which the boundary refuses", k.Name(), action, resource)
				}
			}
		}
	}
	if needed == 0 {
		t.Error("no limits need anything, so this tested nothing")
	}
}

// anAPI has the call that the example of a connection to an http-api names.
const anAPI = `{"openapi": "3.1.0", "info": {"title": "t", "version": "1"}, "x-rdk-function": "api", "security": [{"aws": []}],
"components": {"securitySchemes": {"aws": {"type": "http", "scheme": "aws4-hmac-sha256", "x-rdk-auth": "iam"}}},
"paths": {"/{type}/threads": {"get": {"operationId": "listThreads", "parameters": [{"name": "type", "in": "path", "required": true, "schema": {"type": "string"}}], "responses": {"200": {"description": "d"}}}}}}`

// everySetting is every combination of the values the settings may have.
func everySetting(t *testing.T, fields []schema.Field) []map[string]any {
	t.Helper()
	out := []map[string]any{{}}
	for _, f := range fields {
		var values []any
		for _, c := range f.Choices {
			values = append(values, c)
		}
		switch {
		case f.Type == schema.BoolType:
			values = []any{true, false}
		case f.Type == schema.ListType:
			values = []any{[]string{f.Item.Example}}
			if !f.Required {
				values = append(values, []string(nil))
			}
		case f.Type == schema.MapType: // left out, or with the example of an entry
			values = []any{nil, map[string]any{"type": f.Item.Example}}
		case len(values) == 0:
			values = []any{f.Example}
		}
		var next []map[string]any
		for _, m := range out {
			for _, c := range values {
				n := maps.Clone(m)
				if c != nil {
					n[f.Name] = c
				}
				next = append(next, n)
			}
		}
		out = next
	}
	return out
}

// IAM takes no more than 6,144 characters, without whitespace, in a managed policy. Vector buckets
// (DD-67) took it from 4,364 to 4,924, with ten actions written out, so that none tags an index or
// changes a bucket. Events (DD-64) would have taken it to 5,298, and so what has the same condition is
// one statement since, UseOwnTagged. That took it to 4,535. Step functions (DD-80) took it from 4,632 to 5,062: 204 is what AWS's
// guide asks of the role whose errors go to a log group, written out, as a wildcard would match more than those. The limit here
// went from 5,000 to 5,100 for that. It leaves 1,082 for the `access` of a repository.
// Encryption keys (DD-84) took it to 5,153, and the limit here to 5,200. The stage for new code (DD-86) took it to 5,223, and the
// limit here to 5,300.
func TestBoundaryFits(t *testing.T) {
	t.Parallel()
	b, err := json.Marshal(boundaryStatements(t, longest()))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(b), "state-111111111111-us-east-1-an", strings.Repeat("s", 63))
	if n := len(strings.ReplaceAll(text, "arn:aws:", "arn:aws-us-gov:")); n > 5300 {
		t.Errorf("the boundary is %d characters, close to IAM's 6,144", n)
	}
}

// The path is the naming policy's, so the permissions follow it wherever it is:
// with another path, the roles under that one can be made and passed, and the
// default's cannot.
func TestThePermissionsFollowThePathAndTheBoundary(t *testing.T) {
	t.Parallel()
	f := byDefault(t, "acme", "dev")
	f.path, f.boundary, f.deploy, f.web = "/teams/blue/dev/of.acme/", "limits-of-dev", "deploys-dev", "sites-dev"
	f.settings, f.services = "settings-dev", "services-dev"
	statements := applyStatements(t, f)
	k := keys{
		"aws:RequestTag/rdk:project": {"acme"}, "aws:RequestTag/rdk:environment": {"dev"}, "aws:TagKeys": {"rdk:project", "rdk:environment"},
		"aws:ResourceTag/rdk:project": {"acme"}, "aws:ResourceTag/rdk:environment": {"dev"},
		"iam:PermissionsBoundary": {policyARN + "limits-of-dev"}, "iam:PassedToService": {"lambda.amazonaws.com"},
	}
	const all = "iam:CreateRole iam:TagRole iam:PassRole " + changeRole
	for _, c := range []policyCase{
		{"its path", true, all, roleARN + "teams/blue/dev/of.acme/acme-dev-api", k},
		{"the default path", false, all, ownRole + "acme-dev-api", k},
		{"above its path", false, all, roleARN + "teams/blue/dev/acme-dev-api", k},
		{"no path", false, all, roleARN + "acme-dev-api", k},
		{"its boundary policy", false, "iam:CreatePolicyVersion iam:DeletePolicy", policyARN + "limits-of-dev", k},
	} {
		for _, r := range c.requests() {
			if allow, deny := verdict(t, statements, r); (allow && !deny) != c.allowed {
				t.Errorf("%s: %s: allowed %v, want %v", c.name, r.action, !c.allowed, c.allowed)
			}
		}
	}
	for _, name := range []string{"limits-of-dev", "deploys-dev", "sites-dev", "settings-dev", "services-dev"} {
		if _, deny := verdict(t, statements, request{action: "iam:CreatePolicyVersion", resource: policyARN + name}); !deny {
			t.Errorf("a new version of the policy %s is not denied", name)
		}
	}
}

// Nothing in the template builds the path or the boundary's name itself, and
// rdk's own roles and policy are not in the path.
func TestTheTemplateTakesThePathAndNeverBuildsIt(t *testing.T) {
	t.Parallel()
	if strings.Contains(string(rolesTemplate), "role/rdk/") || strings.Contains(string(rolesTemplate), "-rdk-boundary") || strings.Contains(string(rolesTemplate), "-rdk-read") || strings.Contains(string(rolesTemplate), "-rdk-deploy") || strings.Contains(string(rolesTemplate), "-rdk-web") || strings.Contains(string(rolesTemplate), "-rdk-events") || strings.Contains(string(rolesTemplate), "-rdk-settings") || strings.Contains(string(rolesTemplate), "-rdk-services") {
		t.Error("roles.yaml builds the default policy's path or a policy's name")
	}
	doc := rolesDoc(t)
	for _, res := range []string{"PlanRole", "ApplyRole", "Boundary", "ReadPolicy", "DeployPolicy", "WebPolicy", "EventsPolicy", "SettingsPolicy", "ServicesPolicy"} {
		if p, ok := at(t, doc, "Resources."+res+".Properties").(map[string]any)["Path"]; ok {
			t.Errorf("%s has the path %v; without one it cannot be inside any RolePath", res, p)
		}
	}
	if got := at(t, doc, "Resources.Boundary.Properties.ManagedPolicyName"); got != "BoundaryPolicyName" {
		t.Errorf("the boundary's name is %v, want the parameter", got)
	}
	if got := at(t, doc, "Resources.ReadPolicy.Properties.ManagedPolicyName"); got != "ReadPolicyName" {
		t.Errorf("the read policy's name is %v, want the parameter", got)
	}
	if got := at(t, doc, "Resources.DeployPolicy.Properties.ManagedPolicyName"); got != "DeployPolicyName" {
		t.Errorf("the deploy policy's name is %v, want the parameter", got)
	}
	if got := at(t, doc, "Resources.WebPolicy.Properties.ManagedPolicyName"); got != "WebPolicyName" {
		t.Errorf("the web policy's name is %v, want the parameter", got)
	}
	if got := at(t, doc, "Resources.EventsPolicy.Properties.ManagedPolicyName"); got != "EventsPolicyName" {
		t.Errorf("the events policy's name is %v, want the parameter", got)
	}
	if got := at(t, doc, "Resources.SettingsPolicy.Properties.ManagedPolicyName"); got != "SettingsPolicyName" {
		t.Errorf("the settings policy's name is %v, want the parameter", got)
	}
	if got := at(t, doc, "Resources.ServicesPolicy.Properties.ManagedPolicyName"); got != "ServicesPolicyName" {
		t.Errorf("the services policy's name is %v, want the parameter", got)
	}
}

// Someone who deploys the stack by hand can give it no path that rdk would refuse
// for its characters, and none that rdk accepts is refused by CloudFormation.
func TestThePathPatternMatchesTheCheck(t *testing.T) {
	t.Parallel()
	own := regexp.MustCompile(at(t, rolesDoc(t), "Parameters.ParameterPath.AllowedPattern").(string))
	for _, p := range []string{"/", "", "/a", "a/", "/a/", "/a//b/", "/acme/dev/", "/a*/", "/a?/", "/${x}/", "/a b/", "/A1._-/b/", "/a+/", "/a/\n"} {
		if got, want := own.MatchString(p), naming.CheckParameterPath(p) == nil; got != want {
			t.Errorf("parameters in %q: the template accepts it: %v, rdk: %v", p, got, want)
		}
	}
	for _, p := range []string{"PublishedPath", "ProjectPublishedPath"} {
		if got := at(t, rolesDoc(t), "Parameters."+p+".AllowedPattern"); got != own.String() {
			t.Errorf("the pattern of %s is %v, and rdk checks it as the other: %v", p, got, own)
		}
		if got := at(t, rolesDoc(t), "Parameters."+p+".MaxLength"); fmt.Sprint(got) != fmt.Sprint(naming.MaxPublishedPathLength) {
			t.Errorf("%s may have %v characters, and rdk takes %d", p, got, naming.MaxPublishedPathLength)
		}
	}
	re := regexp.MustCompile(at(t, rolesDoc(t), "Parameters.RolePath.AllowedPattern").(string))
	for _, p := range []string{"/", "", "/a", "a/", "/a/", "/a//b/", "/rdk/acme/dev/", "/a*/", "/a?/", "/${x}/", "/a b/", "/A1+=,.@_-/b/", "/a/\n"} {
		if got, want := re.MatchString(p), naming.CheckRolePath(p) == nil; got != want {
			t.Errorf("%q: the template accepts it: %v, rdk: %v", p, got, want)
		}
	}
}

// CloudFormation replaces a managed policy to change its description, and cannot
// replace one that has a name: an edit here would fail every update of every
// stack that is deployed. If one must change, so must that policy's name.
func TestThePoliciesDescriptionsNeverChange(t *testing.T) {
	t.Parallel()
	for resource, deployed := range map[string]string{
		"Boundary":       "The most that any role rdk deploys in this environment may do.",
		"ReadPolicy":     "What the plan and apply roles of this environment may read, and what they never may.",
		"DeployPolicy":   "The rest of what the apply role of this environment may do, beside its inline policies.",
		"WebPolicy":      "What the apply role of this environment may do for websites, beside its other policies.",
		"EventsPolicy":   "What the apply role of this environment may do for events.",
		"SettingsPolicy": "The rest of what the plan and apply roles of this environment may read, and what they may not.",
		"ServicesPolicy": "What the apply role of this environment may do with single services, beside its other policies.",
	} {
		if got := at(t, rolesDoc(t), "Resources."+resource+".Properties.Description"); got != deployed {
			t.Errorf("%s's Description is %q; it can never be anything but %q", resource, got, deployed)
		}
	}
}

// NamePrefix is what rdk apply holds the naming policy to, and these are the
// permissions that make it necessary.
func TestNamePrefixIsWhatThePermissionsAssume(t *testing.T) {
	t.Parallel()
	statements := applyStatements(t, byDefault(t, "acme", "dev"))
	flat, path := NamePrefix("acme", "dev", naming.Flat), NamePrefix("acme", "dev", naming.Path)
	k := keys{
		"aws:RequestTag/rdk:project": {"acme"}, "aws:RequestTag/rdk:environment": {"dev"}, "aws:TagKeys": {"rdk:project", "rdk:environment"},
		"iam:PermissionsBoundary": {boundary},
	}
	for action, arn := range map[string][2]string{
		"lambda:CreateFunction": {fnARN, flat}, "iam:CreateRole": {ownRole, flat}, "s3:CreateBucket": {bucketARN, flat}, "logs:CreateLogGroup": {logARN, path},
	} {
		for name, want := range map[string]bool{arn[1] + "x": true, "x" + arn[1] + "x": false, arn[1][:len(arn[1])-1]: false} {
			if allow, deny := verdict(t, statements, request{action: action, resource: arn[0] + name, keys: k}); (allow && !deny) != want {
				t.Errorf("%s of %q: allowed %v, want %v", action, name, !want, want)
			}
		}
	}
}

// CloudFormation deletes in the reverse order of dependence. A role that still
// uses the boundary stops its deletion, and this keeps the plan and apply roles
// until then, so what is left can still be seen and destroyed.
func TestTheBoundaryIsDeletedBeforeTheRoles(t *testing.T) {
	t.Parallel()
	if got := list(at(t, rolesDoc(t), "Resources.Boundary.DependsOn")); !slices.Equal(got, []string{"PlanRole", "ApplyRole"}) {
		t.Errorf("the boundary depends on %v, want PlanRole and ApplyRole", got)
	}
}

// The roles attach SettingsPolicy, and the apply role DeployPolicy, WebPolicy, EventsPolicy and ServicesPolicy too
// (TestRolesTrust), so CloudFormation makes them first and deletes them last. If one named the role too, or waited for it, each would wait for the other.
func TestTheManagedPoliciesDoNotWaitForTheRole(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"SettingsPolicy", "DeployPolicy", "WebPolicy", "EventsPolicy", "ServicesPolicy"} {
		policy := at(t, rolesDoc(t), "Resources."+name).(map[string]any)
		for _, field := range []string{"Roles", "Users", "Groups"} {
			if policy["Properties"].(map[string]any)[field] != nil {
				t.Errorf("%s attaches itself to %s", name, field)
			}
		}
		if policy["DependsOn"] != nil {
			t.Errorf("%s depends on %v", name, policy["DependsOn"])
		}
	}
}

// AWS has no way to hold pricing plans to a project, so what is not there matters most. The plan
// that rdk uses is free. No statement may let the role start, approve or change to one that is not,
// or change an origin access control, which could be another project's.
func TestThePlansThatCostMoneyAreNobodys(t *testing.T) {
	t.Parallel()
	f := byDefault(t, "acme", "dev")
	for _, role := range []string{"PlanRole", "ApplyRole"} {
		for _, s := range roleStatements(t, rolesDoc(t), role, f) {
			if s["Effect"] != "Allow" {
				continue
			}
			for _, a := range actions(s) {
				if strings.HasPrefix(a, "pricingplanmanager:") && !slices.Contains([]string{"pricingplanmanager:GetSubscription", "pricingplanmanager:CreateSubscription", "pricingplanmanager:CancelSubscription"}, a) {
					t.Errorf("%s: %v allows %s", role, s["Sid"], a)
				}
			}
		}
	}
}
