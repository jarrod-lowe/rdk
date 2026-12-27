package bootstrap

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/perm"
)

const (
	devBoundary   = "arn:aws:iam::111111111111:policy/acme-dev-rdk-boundary"
	stageBoundary = "arn:aws:iam::111111111111:policy/acme-stage-rdk-boundary"
	readRoles     = "iam get-account-authorization-details"
	basicPolicy   = "arn:aws:iam::aws:policy/service-role/AWSLambdaBasicExecutionRole"
)

type obj = map[string]any

func allows(sid string, action any) obj {
	s := obj{"Effect": "Allow", "Action": action, "Resource": "*"}
	if sid != "" {
		s["Sid"] = sid
	}
	return s
}

func policyDoc(statements ...obj) obj { return obj{"Version": "2012-10-17", "Statement": statements} }

// aRole has the boundary, an inline policy with the statements, and the attached ones.
func aRole(name, boundary string, inline any, attached ...string) obj {
	r := obj{"RoleName": name, "Path": "/x/", "PermissionsBoundary": obj{"PermissionsBoundaryType": "Policy", "PermissionsBoundaryArn": boundary}, "RolePolicyList": []obj{}, "AttachedManagedPolicies": []obj{}}
	if inline != nil {
		r["RolePolicyList"] = []obj{{"PolicyName": "own", "PolicyDocument": inline}}
	}
	var list []obj
	for _, a := range attached {
		list = append(list, obj{"PolicyName": a[strings.LastIndex(a, "/")+1:], "PolicyArn": a})
	}
	if list != nil {
		r["AttachedManagedPolicies"] = list
	}
	return r
}

func managed(arn string, doc any) obj {
	return obj{"Arn": arn, "DefaultVersionId": "v2", "PolicyVersionList": []obj{
		{"VersionId": "v2", "IsDefaultVersion": true, "Document": doc},
		{"VersionId": "v1", "IsDefaultVersion": false, "Document": policyDoc(allows("Old", "*"))},
	}}
}

// deployedWith is both environments' stacks with the access, and the account's roles.
func deployedWith(t *testing.T, access perm.Access, roles []obj, policies ...obj) []rule {
	t.Helper()
	ids := strings.Join(access.IDs(), " ")
	for arn, env := range map[string]string{devBoundary: "dev", stageBoundary: "stage"} {
		v := inDev
		v.Environment, v.Region = env, "ap-southeast-2"
		b, err := perm.Document(append([]perm.Out{{Sid: "WriteOwnLogs", Actions: []string{"logs:PutLogEvents"}, Resources: []string{"*"}}}, access.Statements()...), v.Fill)
		if err != nil {
			t.Fatal(err)
		}
		policies = append(policies, managed(arn, json.RawMessage(b)))
	}
	if roles == nil {
		roles = []obj{}
	}
	b, err := json.Marshal(obj{"UserDetailList": []obj{}, "GroupDetailList": []obj{}, "RoleDetailList": roles, "Policies": policies})
	if err != nil {
		t.Fatal(err)
	}
	return []rule{
		{match: devStatus, out: "CREATE_COMPLETE"}, {match: stagStatus, out: "CREATE_COMPLETE"}, {match: devIDs, out: ids}, {match: stagIDs, out: ids},
		{match: "--stack-name acme-dev-rdk-bootstrap --logical-resource-id Boundary", out: devBoundary},
		{match: "--stack-name acme-stage-rdk-bootstrap --logical-resource-id Boundary", out: stageBoundary},
		{match: readRoles, out: string(b)},
		{match: "iam get-policy --region ap-southeast-2 --policy-arn " + basicPolicy, out: "v9"},
		{match: "iam get-policy-version --region ap-southeast-2 --policy-arn " + basicPolicy + " --version-id v9", out: `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["logs:PutLogEvents"],"Resource":"*"}]}`},
	}
}

func TestApprovingAccess(t *testing.T) {
	t.Parallel()
	news := withAccess(t, perm.Policy{}, publish)
	for name, c := range map[string]struct {
		o        options
		rules    []rule
		code     int
		says     []string
		silent   []string
		deployed int
	}{
		"new, and no one to ask": {options{permissions: news}, nil, 1,
			[]string{"WHAT ANY ROLE DEPLOYED IN THIS ENVIRONMENT MAY BE GIVEN, FROM NOW ON", "without asking you", "outside this account may use", "+ AccessSns", "sns:Publish   (tried by rdk)", "on anything with this project's and environment's tags", `for news, publish: "Announce something"`, "There is no terminal", "--allow-new"},
			[]string{"RDK ADDS", "${", "null", "THIS PROJECT'S TAGS\n"}, 0},
		"new, allowed":           {options{permissions: news, args: []string{"--allow-new"}}, nil, 0, nil, nil, 2},
		"with permissions":       {options{permissions: withAccess(t, policyOf(t, queueGrant), publish), args: []string{"--allow-new"}}, nil, 0, []string{"+ Sqs25df322b", "+ AccessSns", "RDK ADDS"}, nil, 2},
		"as deployed":            {options{permissions: news}, deployedWith(t, news.Access, nil), 0, []string{"are as deployed"}, []string{"Type yes", "+ "}, 2},
		"a statement made wider": {options{permissions: news, args: []string{"--allow-new"}, spoil: change("roles.yaml", `Action: "sns:Publish"`, `Action: "*"`)}, nil, 1, []string{"roles.yaml is not as rdk wrote it"}, nil, 0},
		"AWS finds an error":     {options{permissions: news, args: []string{"--allow-new"}}, []rule{{match: validator, out: `{"findings":[{"findingType":"ERROR","issueCode":"INVALID_ACTION","findingDetails":"no such action"}]}`}}, 1, []string{"AWS: ERROR INVALID_ACTION"}, nil, 0},
	} {
		t.Run(name, func(t *testing.T) {
			r := runWith(t, c.o, c.rules...)
			out := r.stdout + r.stderr
			flat := strings.ReplaceAll(out, "\n"+foldMark, " ")
			if r.code != c.code || strings.Count(r.calls, "--template-file roles.yaml") != c.deployed {
				t.Errorf("exit %d, want %d:\n%s", r.code, c.code, out)
			}
			for _, want := range c.says {
				if !strings.Contains(flat, want) {
					t.Errorf("no %q in:\n%s", want, out)
				}
			}
			for _, not := range c.silent {
				if strings.Contains(out, not) {
					t.Errorf("%q in:\n%s", not, out)
				}
			}
			// Nothing goes, so no role needs to be read.
			if strings.Contains(r.calls, readRoles) {
				t.Errorf("it reads the roles:\n%s", r.calls)
			}
		})
	}
	r := runWith(t, options{permissions: withAccess(t, policyOf(t, queueGrant), publish), args: []string{"--allow-new"}})
	if n := strings.Count(r.calls, "validate-policy"); n != 4 || !strings.Contains(r.params["boundary-dev.json"], `"aws:ResourceTag/rdk:environment": "dev"`) || !strings.Contains(r.params["permissions-stage.json"], "acme-stage-*") {
		t.Errorf("AWS checks %d policies: %v", n, r.params)
	}
}

// If the boundary loses what a function uses, nothing reports it. So that is looked for
// first, in both environments, as one run does them all.
func TestAccessThatIsStillInUse(t *testing.T) {
	t.Parallel()
	news := withAccess(t, perm.Policy{}, publish)
	both := withAccess(t, perm.Policy{}, publish, startAny)
	label := func(p perm.Policy, service string) string {
		for _, id := range p.IDs() {
			if strings.HasPrefix(id, "Access"+service) {
				return perm.Short(id)
			}
		}
		t.Fatal("no " + service)
		return ""
	}
	start, topic := label(both, "States"), label(both, "Sns")
	const custom = "arn:aws:iam::111111111111:policy/modules-own"
	const none, may = "No deployed role has a policy that may need it.", "may still need it"
	removal := []string{"--allow-new", "--allow-removal"}
	for name, c := range map[string]struct {
		now      perm.Policy
		roles    []obj
		policies []obj
		rules    []rule
		stops    bool
		says     []string
		silent   []string
	}{
		"no role": {news, nil, nil, nil, false, []string{"- " + start, "NO LONGER", "states:Start*", none, "nothing would report it"}, []string{may}},
		"a function": {news, []obj{aRole("fn-role", devBoundary, policyDoc(allows(start, "states:StartExecution")))}, nil, nil, true,
			[]string{"fn-role has " + start, "nothing was changed", "no option passes this", "main branch"}, nil},
		"in the other environment": {news, []obj{aRole("fn-role", stageBoundary, policyDoc(allows(start, "states:StartExecution")))}, nil, nil, true, []string{"fn-role has " + start, "environment stage"}, nil},
		"in an attached policy":    {news, []obj{aRole("fn-role", devBoundary, nil, custom)}, []obj{managed(custom, policyDoc(allows(start, "states:StartExecution")))}, nil, true, []string{"fn-role has " + start}, nil},
		"one statement, no list":   {news, []obj{aRole("fn-role", devBoundary, obj{"Statement": allows(start, "states:StartExecution")})}, nil, nil, true, []string{"fn-role has " + start}, nil},
		"the last access goes":     {perm.Policy{}, []obj{aRole("fn-role", devBoundary, policyDoc(allows(topic, "sns:Publish")))}, nil, nil, true, []string{"fn-role has " + topic}, nil},
		"another project's role":   {news, []obj{aRole("fn-role", "arn:aws:iam::111111111111:policy/other", policyDoc(allows(start, "states:StartExecution")))}, nil, nil, false, []string{none}, []string{"fn-role"}},
		"an entry that stays":      {news, []obj{aRole("fn-role", devBoundary, policyDoc(allows(topic, "sns:Publish")))}, nil, nil, false, []string{none}, []string{"fn-role"}},
		"a module's own policy":    {news, []obj{aRole("own-role", devBoundary, policyDoc(allows("Mine", []string{"s3:GetObject", "states:startexecution"})))}, nil, nil, false, []string{may, "own-role: own"}, nil},
		"a wildcard":               {news, []obj{aRole("own-role", devBoundary, policyDoc(allows("", "*")))}, nil, nil, false, []string{may, "own-role: own"}, nil},
		"another wildcard":         {news, []obj{aRole("own-role", devBoundary, policyDoc(allows("", "states:Des*"), allows("", "sts:*")))}, nil, nil, false, []string{none}, []string{"own-role"}},
		"NotAction":                {news, []obj{aRole("own-role", devBoundary, policyDoc(obj{"Effect": "Allow", "NotAction": "s3:*", "Resource": "*"}))}, nil, nil, false, []string{may, "own-role: own"}, nil},
		"a denial":                 {news, []obj{aRole("own-role", devBoundary, policyDoc(obj{"Effect": "Deny", "Action": "*", "Resource": "*"}))}, nil, nil, false, []string{none}, []string{"own-role"}},
		"an old version":           {news, []obj{aRole("own-role", devBoundary, nil, custom)}, []obj{managed(custom, policyDoc(allows("", "s3:GetObject")))}, nil, false, []string{none}, []string{"own-role"}},
		"no document":              {news, []obj{aRole("own-role", devBoundary, nil, custom)}, []obj{managed(custom, nil)}, nil, false, []string{may, "own-role: modules-own (cannot be read)"}, nil},
		"one of AWS's":             {news, []obj{aRole("own-role", devBoundary, nil, basicPolicy), aRole("two", stageBoundary, nil, basicPolicy)}, nil, nil, false, []string{none}, []string{"own-role"}},
		"one of AWS's that cannot be read": {news, []obj{aRole("own-role", devBoundary, nil, basicPolicy)}, nil, []rule{{match: "iam get-policy ", err: "AccessDenied", rc: 254}}, false,
			[]string{may, "own-role: AWSLambdaBasicExecutionRole (cannot be read)"}, nil},
		"the roles cannot be read": {news, nil, nil, []rule{{match: readRoles, err: "AccessDenied\x1b[2J", rc: 254}}, true, []string{"AccessDenied", "cannot read the account's roles"}, []string{"\x1b"}},
		"nonsense":                 {news, nil, nil, []rule{{match: readRoles, out: "<html>"}}, true, []string{"cannot read the account's roles"}, nil},
		"a part of the roles":      {news, nil, nil, []rule{{match: readRoles, out: `{"RoleDetailList": [], "Policies": [], "IsTruncated": true}`}}, true, []string{"cannot read the account's roles"}, nil},
		"no boundary":              {news, nil, nil, []rule{{match: "--logical-resource-id Boundary", err: "gone", rc: 254}}, true, []string{"cannot find the permissions boundary"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			r := runWith(t, options{permissions: c.now, args: removal}, append(c.rules, deployedWith(t, both.Access, c.roles, c.policies...)...)...)
			out := r.stdout + r.stderr
			flat := strings.ReplaceAll(out, "\n"+foldMark, " ")
			want := 2
			if c.stops {
				want = 0
			}
			if (r.code != 0) != c.stops || strings.Count(r.calls, "--template-file roles.yaml") != want || c.stops && strings.Contains(r.calls, "deploy --region") {
				t.Errorf("exit %d:\n%s", r.code, out)
			}
			for _, s := range c.says {
				if !strings.Contains(flat, s) {
					t.Errorf("no %q in:\n%s", s, out)
				}
			}
			for _, not := range c.silent {
				if strings.Contains(out, not) {
					t.Errorf("%q in:\n%s", not, out)
				}
			}
			if name == "one of AWS's" && strings.Count(r.calls, "get-policy-version") != 1 {
				t.Errorf("AWS's policy is not read once:\n%s", r.calls)
			}
			// Twice for both environments together: before the question, and after it.
			if !c.stops && strings.Count(r.calls, readRoles) != 2 {
				t.Errorf("the roles are not read twice:\n%s", r.calls)
			}
		})
	}
}

// The question can be open for long, and a deployment can use the entry meanwhile.
func TestAccessThatIsUsedWhileTheQuestionIsOpen(t *testing.T) {
	t.Parallel()
	both, news := withAccess(t, perm.Policy{}, publish, startAny), withAccess(t, perm.Policy{}, publish)
	var start string
	for _, id := range both.IDs() {
		if strings.HasPrefix(id, "AccessStates") {
			start = perm.Short(id)
		}
	}
	later := deployedWith(t, both.Access, []obj{aRole("fn-role", devBoundary, policyDoc(allows(start, "states:StartExecution")))})
	for i := range later {
		if later[i].match == readRoles {
			first := deployedWith(t, both.Access, nil)[i]
			later[i].do = `[ "$(grep -c -- '` + readRoles + `' "$AWS_CALLS")" = 2 ] || { printf '%s\n' ` + shq(first.out) + `; exit 0; }`
		}
	}
	for name, c := range map[string]struct {
		now  perm.Policy
		says string
	}{"it only removes": {news, "merge this branch and see it deployed"}, "it adds too": {withAccess(t, perm.Policy{}, publish, model), "beside the new one"}} {
		r := runWith(t, options{permissions: c.now, args: []string{"--allow-new", "--allow-removal"}}, later...)
		if r.code == 0 || strings.Contains(r.calls, "deploy --region") || !strings.Contains(r.stdout, "fn-role has "+start) || !strings.Contains(r.stderr, c.says) {
			t.Errorf("%s: exit %d:\n%s%s", name, r.code, r.stdout, r.stderr)
		}
	}
}

// A service whose name begins with "access" is the deploy role's, and not the boundary's.
func TestAPermissionThatIsNamedLikeAccess(t *testing.T) {
	t.Parallel()
	analyzer := policyOf(t, "  - {Effect: Allow, Action: \"access-analyzer:*\", Resource: \"*\"}\n")
	ids := strings.Join(analyzer.IDs(), " ")
	r := runWith(t, options{args: []string{"--allow-removal"}}, rule{match: devStatus, out: "CREATE_COMPLETE"}, rule{match: stagStatus, out: "CREATE_COMPLETE"}, rule{match: devIDs, out: ids}, rule{match: stagIDs, out: ids})
	if r.code != 0 || strings.Contains(r.calls, readRoles) || !strings.Contains(r.stdout, "- Accessanalyzer") {
		t.Errorf("exit %d:\n%s%s", r.code, r.stdout, r.stderr)
	}
}

func labelOf(t *testing.T, p perm.Policy, prefix string) string {
	t.Helper()
	for _, id := range p.IDs() {
		if strings.HasPrefix(id, prefix) {
			return perm.Short(id)
		}
	}
	t.Fatal("no " + prefix)
	return ""
}

// The first look comes before any question, so that nobody approves what cannot be done.
func TestTheRolesAreLookedAtBeforeTheQuestion(t *testing.T) {
	t.Parallel()
	both, news := withAccess(t, perm.Policy{}, publish, startAny), withAccess(t, perm.Policy{}, publish)
	roles := []obj{aRole("fn-role", devBoundary, policyDoc(allows(labelOf(t, both, "AccessStates"), "states:StartExecution")))}
	r := runWith(t, options{permissions: news, args: []string{"--allow-removal"}}, deployedWith(t, both.Access, roles)...)
	out := r.stdout + r.stderr
	if r.code == 0 || !strings.Contains(out, "still use what would go") || strings.Contains(out, "Take away what is marked -") || strings.Count(r.calls, readRoles) != 1 {
		t.Errorf("exit %d:\n%s\n%s", r.code, out, r.calls)
	}
	if !strings.Contains(out, "reading the account's roles") {
		t.Errorf("it does not say what it reads:\n%s", out)
	}
}

func TestWhatTheBoundaryLoses(t *testing.T) {
	t.Parallel()
	const startOne = "  - Effect: Allow\n    Action: \"states:StartExecution\"\n    Resource: \"${outputs.machine_arn}\"\n"
	const email = "  - Effect: Allow\n    Action: \"ses:SendEmail\"\n    Resource: \"*\"\n    without_tags: \"An address has no tags\"\n    Condition: { StringEquals: { \"ses:FromAddress\": [a@example.com, b@example.com] } }\n"
	const lost, may = "THE BOUNDARY WOULD NO LONGER ALLOW", "may still need it"
	all, some := withAccess(t, perm.Policy{}, publish, startAny, startOne, getAndPut, email), withAccess(t, perm.Policy{}, publish, startOne)
	kept := ""
	for _, g := range some.Access.Grants {
		if g.Statement.Actions[0] == "states:StartExecution" {
			kept = perm.Short(g.ID)
		}
	}
	for name, c := range map[string]struct {
		now   perm.Policy
		role  obj
		says  []string
		quiet string
	}{
		"all of it goes":         {perm.Policy{}, nil, []string{lost, "- sns:Publish on *", "- states:Start* on *", "with the tags of this project and environment"}, ""},
		"conditions":             {perm.Policy{}, nil, []string{"- ssm:PutParameter on *, with the tags of this project and environment\n      only if ArnLike \"lambda:SourceFunctionArn\" = \"arn:aws:lambda:ap-southeast-2:111111111111:function:acme-dev-*\"\n"}, "with conditions"},
		"several values":         {perm.Policy{}, nil, []string{"- ses:SendEmail on *\n      only if StringEquals \"ses:FromAddress\" = \"a@example.com\" or \"b@example.com\"\n"}, "\"aws:ResourceTag"},
		"an entry that stays":    {some, policyDoc(allows(kept, "states:StartExecution")), []string{lost, "- states:Start* on *", "No deployed role has a policy that may need it."}, may},
		"the same, by hand":      {some, policyDoc(allows("Mine", "states:StartExecution")), []string{may, "fn-role: own"}, ""},
		"a wider wildcard":       {some, policyDoc(allows("Mine", "states:*Execution")), []string{may, "fn-role: own"}, ""},
		"a narrower wildcard":    {some, policyDoc(allows("Mine", "states:StartS*")), []string{may, "fn-role: own"}, ""},
		"wildcards that differ":  {some, policyDoc(allows("Mine", "states:Stop*")), []string{lost}, may},
		"a wildcard, other case": {some, policyDoc(allows("Mine", "STATES:start?*")), []string{may, "fn-role: own"}, ""},
	} {
		var roles []obj
		if c.role != nil {
			roles = []obj{aRole("fn-role", devBoundary, c.role)}
		}
		r := runWith(t, options{permissions: c.now, args: []string{"--allow-removal"}}, deployedWith(t, all.Access, roles)...)
		out := strings.ReplaceAll(r.stdout+r.stderr, "\n"+foldMark, " ")
		if r.code != 0 || c.quiet != "" && strings.Contains(out, c.quiet) {
			t.Errorf("%s: exit %d:\n%s", name, r.code, out)
		}
		for _, want := range c.says {
			if !strings.Contains(out, want) {
				t.Errorf("%s: no %q in:\n%s", name, want, out)
			}
		}
	}
}

// When something is new too, the removal cannot be deployed first: every apply stops for
// lack of the new entry, so the roles would keep the old one for ever.
func TestTheWayOutWhenAccessIsStillInUse(t *testing.T) {
	t.Parallel()
	old, changed := withAccess(t, perm.Policy{}, startAny), withAccess(t, perm.Policy{}, publish)
	role := []obj{aRole("fn-role", devBoundary, policyDoc(allows(labelOf(t, old, "AccessStates"), "states:StartExecution")))}
	const back, wait = "Put the old statement back beside the new one", "merge this branch and see it deployed"
	const orphan = "an administrator must delete it"
	// Merging the main branch helps a branch that is behind it, and no other.
	const behind, own = "If this branch is behind the main branch, and only lacks what that has, merge the main branch into this one.", "If this branch removes or changes the statement, merging the main branch does not help: "
	for name, c := range map[string]struct {
		now       perm.Policy
		says, not string
	}{
		"it only removes": {perm.Policy{}, wait, back},
		"it adds too":     {changed, back, wait},
		"a permission":    {policyOf(t, queueGrant), back, wait},
	} {
		r := runWith(t, options{permissions: c.now, args: []string{"--allow-new", "--allow-removal"}}, deployedWith(t, old.Access, role)...)
		if r.code == 0 || !strings.Contains(r.stderr, c.says) || strings.Contains(r.stderr, c.not) || !strings.Contains(r.stderr, orphan) || !strings.Contains(r.stderr, behind+" "+own) || strings.Contains(r.calls, "deploy --region") {
			t.Errorf("%s: exit %d:\n%s", name, r.code, r.stderr)
		}
	}
	// What the advice says to write is the entry that was there.
	star := withAccess(t, perm.Policy{}, strings.Replace(startAny, "${outputs.machine_arn}", "*", 1))
	if strings.Join(star.IDs(), " ") != strings.Join(old.IDs(), " ") {
		t.Errorf("%v is not %v", star.IDs(), old.IDs())
	}
	text := file(t, render(t, func() Spec { s := sample(); s.Permissions = changed; return s }()), "workloads-dev/README.md")
	for _, want := range []string{"put it in the `access` of one that remains", "`Resource: \"*\"`", "must delete it"} {
		if !strings.Contains(strings.Join(strings.Fields(text), " "), want) {
			t.Errorf("the README has no %q", want)
		}
	}
}
