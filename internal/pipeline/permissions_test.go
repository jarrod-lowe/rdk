package pipeline

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/testfile"
)

var (
	idA          = "Sqs" + strings.Repeat("a", 64)
	idB          = "Sns" + strings.Repeat("b", 64)
	testBaseHash = strings.Repeat("ba5e", 16)
	idC          = "Sqs" + strings.Repeat("a", 63) + "c" // the same label as idA
)

// permitted is a checkout whose definitions ask for idA and idB, and a roles stack
// that has some ids and last changed some time ago.
func permitted(t *testing.T, have []string, ago time.Duration) *sandbox {
	t.Helper()
	spec := sample()
	spec.Permissions = []Permission{{idB, []string{"alerts", "jobs"}}, {idA, []string{"jobs"}}}
	for i := range spec.Environments {
		spec.Environments[i].RolesBaseSHA256 = testBaseHash
	}
	s := newSandbox(t, spec)
	s.write("rdk-managed/bootstrap/permissions.json", `{"grants": [
  {"id": "`+idB+`", "label": "Snsbbbbbbbb", "group": "g", "lines": ["sns:Subscribe   (NOT tried by rdk)", "on x"]},
  {"id": "`+idA+`", "label": "Sqsaaaaaaaa", "group": "g", "lines": ["sqs:*   (tried by rdk)", "on x"]}],
  "added": [], "policy": {"Version": "2012-10-17", "Statement": [{"Resource": "arn:${partition}:sqs:${region}:${account}:${prefix}-${aws:userid}${parameter_path}"}]}}`)
	s.setStack(permittedStack(t, have, time.Now().Add(-ago).UTC().Format("2006-01-02T15:04:05.000000+00:00")))
	if err := testfile.Write(filepath.Join(s.bin, "sleep"), []byte("#!/bin/sh\necho \"sleep $*\" >> \"$CALLS\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return s
}

func permittedStack(t *testing.T, have []string, changed string) string {
	t.Helper()
	var doc map[string][]map[string]any
	if err := json.Unmarshal([]byte(stackDoc("UPDATE_COMPLETE", "1508062318", testRolesHash, nil)), &doc); err != nil {
		t.Fatal(err)
	}
	stack := doc["Stacks"][0]
	for i, ids := range have {
		stack["Outputs"] = append(stack["Outputs"].([]any), map[string]any{"OutputKey": "Permissions" + string(rune('1'+i)), "OutputValue": ids})
	}
	if len(have) > 0 {
		stack["Outputs"] = append(stack["Outputs"].([]any), map[string]any{"OutputKey": "BaseSha256", "OutputValue": testBaseHash})
	}
	stack["CreationTime"] = "2020-01-01T00:00:00.000000+00:00"
	if changed != "" {
		stack["LastUpdatedTime"] = changed
	}
	b, _ := json.Marshal(doc)
	return string(b)
}

func TestBootstrapCheckPermissions(t *testing.T) {
	t.Parallel()
	const day = 24 * time.Hour
	for name, c := range map[string]struct {
		have []string
		ago  time.Duration
		job  string
		code int
		want []string
		not  []string
	}{
		"all there":                               {[]string{idA + " " + idB}, day, "apply", 0, nil, []string{"::"}},
		"all there, in two outputs":               {[]string{idA, idB}, day, "apply", 0, nil, []string{"::"}},
		"one missing stops an apply":              {[]string{idA}, day, "apply", 1, []string{"::error::", "alerts and jobs needs Snsbbbbbbbb, sns:Subscribe", "Nothing was applied", "rdk-managed/bootstrap/workloads-dev/bootstrap.sh"}, []string{"Sqsaaaaaaaa"}},
		"one missing warns a plan":                {[]string{idA}, day, "plan", 0, []string{"::warning::", "alerts and jobs needs Snsbbbbbbbb", "The apply will stop"}, []string{"::error::"}},
		"none there":                              {nil, day, "apply", 1, []string{"Snsbbbbbbbb", "Sqsaaaaaaaa"}, nil},
		"the label is not what counts":            {[]string{idC + " " + idB}, day, "apply", 1, []string{"jobs needs Sqsaaaaaaaa"}, nil},
		"more than is needed":                     {[]string{idA + " " + idB + " " + idC}, day, "apply", 0, []string{"::notice::", "allows 1 permission that", "Sqsaaaaaaaa", "once this is deployed to every environment in this account", "from the main branch", "see rdk-managed/bootstrap/workloads-dev/README.md"}, []string{"::error::", "::warning::", "merged"}},
		"two more than are needed":                {[]string{idA + " " + idB + " " + idC + " Sns" + strings.Repeat("d", 64)}, day, "plan", 0, []string{"allows 2 permissions that"}, nil},
		"more than is needed, in a plan":          {[]string{idA + " " + idB + " " + idC}, day, "plan", 0, []string{"::notice::", "once this is merged and deployed to every environment in this account", "from the main branch"}, []string{"::error::", "::warning::"}},
		"one to add and one to remove, in a plan": {[]string{idA + " " + idC}, day, "plan", 0, []string{"::warning::", "alerts and jobs needs Snsbbbbbbbb", "make this two pull requests", "add first, then remove", "only changed", "Two branches that each add one", "bootstrap.sh from this branch takes it away"}, []string{"::error::", "::notice::"}},
		"one to add and one to remove":            {[]string{idA + " " + idC}, day, "apply", 1, []string{"::error::", "Nothing was applied", "To add and remove", "Two branches that each add one", "takes away 1 permission that this commit does not ask for"}, []string{"takes them away"}},
		"a malformed list":                        {[]string{"a;b"}, day, "apply", 1, []string{"malformed list"}, nil},
		"changed just now":                        {[]string{idA + " " + idB}, time.Minute, "apply", 0, []string{"::notice::", "seconds ago: waiting"}, nil},
		"changed just now, in a plan":             {[]string{idA + " " + idB}, time.Minute, "plan", 0, nil, []string{"waiting"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := permitted(t, c.have, c.ago)
			code, out := s.run("check-bootstrap.sh", "dev", c.job)
			if code != c.code {
				t.Errorf("exit %d, want %d:\n%s", code, c.code, out)
			}
			mustContain(t, "output", out, c.want...)
			mustNotContain(t, "output", out, c.not...)
			if waits := strings.Contains(s.log(), "sleep "); waits != (c.ago < time.Hour && c.job == "apply") {
				t.Errorf("waits: %v\n%s", waits, s.log())
			}
			if asked := strings.Contains(s.log(), "accessanalyzer"); asked != (c.job == "plan") {
				t.Errorf("asks AWS about the policy: %v", asked)
			}
			mustNotContain(t, "aws calls", s.log(), "check-no-new-access", "check-access-not-granted", "check-no-public-access")
			if c.job == "plan" {
				mustContain(t, "aws calls", s.log(), `"arn:aws:sqs:ap-southeast-2:111111111111:acme-dev-${aws:userid}/acme/dev/"`)
			}
		})
	}
}

// What an upgrade of rdk has approved again is lacking, and nothing is taken away.
func TestBootstrapCheckAfterAnUpgrade(t *testing.T) {
	t.Parallel()
	s := permitted(t, []string{idC + " " + idB}, 24*time.Hour)
	list := s.file(filepath.Join(s.repo, "rdk-managed/bootstrap/permissions.json"))
	s.write("rdk-managed/bootstrap/permissions.json", strings.Replace(list, `{"id": "`+idA+`"`, `{"was": "`+idC+`", "id": "`+idA+`"`, 1))
	for job, want := range map[string]string{"plan": "The apply will stop until an administrator reviews it", "apply": "an administrator must review it"} {
		if _, out := s.run("check-bootstrap.sh", "dev", job); !strings.Contains(out, "jobs needs Sqsaaaaaaaa") || !strings.Contains(out, want) || strings.Contains(out, "take") {
			t.Errorf("%s:\n%s", job, out)
		}
	}
}

// Nothing is made with what goes from the boundary. A role may still need it.
func TestBootstrapCheckOfAccessThatIsLeft(t *testing.T) {
	t.Parallel()
	entry := " AccessSns" + strings.Repeat("d", 64)
	const role, made = "if a role still needs what goes from the boundary, AWS refuses its calls and nothing would report it", "must be destroyed first"
	for extra, want := range map[string][2]bool{entry: {true, false}, entry + " " + idC: {true, true}, " " + idC: {false, true}, " Accessanalyzer" + strings.Repeat("d", 64): {false, true}} {
		s := permitted(t, nil, 0)
		s.setStack(permittedStack(t, []string{idA + " " + idB + extra}, ""))
		none := checkBootstrap(t, nil) // whose definitions ask for nothing
		none.setStack(permittedStack(t, []string{strings.TrimSpace(extra)}, ""))
		for name, s := range map[string]*sandbox{"some": s, "none": none} {
			for _, job := range []string{"plan", "apply"} {
				_, out := s.run("check-bootstrap.sh", "dev", job)
				if !strings.Contains(out, "::notice::") || strings.Contains(out, role) != want[0] || strings.Contains(out, made) != want[1] {
					t.Errorf("%s, %s, extra%s:\n%s", name, job, extra, out)
				}
			}
		}
	}
}

// A removal is merged before the roles are deployed again, so nothing may tell an
// administrator to do that now, whatever else is out of date.
func TestBootstrapCheckOfARemoval(t *testing.T) {
	t.Parallel()
	// The script does every environment of the account, such as dev and stage here. When
	// one is deployed, another may still have to destroy what was made.
	const early = "so an administrator should update them (see"
	when := map[string]string{"plan": "once this is merged and deployed to every environment in this account", "apply": "once this is deployed to every environment in this account"}
	for name, change := range map[string]func(string) string{
		"nothing else":     func(s string) string { return s },
		"another template": func(s string) string { return strings.ReplaceAll(s, testRolesHash, strings.Repeat("0", 64)) },
		"another base":     func(s string) string { return strings.ReplaceAll(s, testBaseHash, strings.Repeat("0", 64)) },
		"no base":          func(s string) string { return strings.ReplaceAll(s, "BaseSha256", "Other") },
		"another parameter": func(s string) string {
			return strings.ReplaceAll(s, `"ParameterValue":"Acme-Org"`, `"ParameterValue":"Old-Org"`)
		},
	} {
		for _, extra := range []string{"", " " + idC} {
			s := permitted(t, nil, 0)
			before := permittedStack(t, []string{idA + " " + idB + extra}, "2020-01-01T00:00:00.000000+00:00")
			after := change(before)
			if name != "nothing else" && before == after {
				t.Fatalf("%s: nothing changed in %s", name, before)
			}
			s.setStack(after)
			for _, job := range []string{"plan", "apply"} {
				code, out := s.run("check-bootstrap.sh", "dev", job)
				if code != 0 || strings.Contains(out, early) != (extra == "" && name != "nothing else" && !strings.Contains(name, " base")) {
					t.Errorf("%s, %s, extra %q: exit %d:\n%s", name, job, extra, code, out)
				}
				if extra != "" && (!strings.Contains(out, when[job]) || strings.Contains(out, "::warning::") != (name != "nothing else" && name != "another template") ||
					strings.Contains(out, "besides the permissions") != strings.Contains(name, " base")) {
					t.Errorf("%s, %s:\n%s", name, job, out)
				}
			}
		}
	}
	// A branch without permissions has only the one hash, which is of the same thing.
	for hash, warns := range map[string]bool{testRolesHash: false, testBaseHash: true} {
		s := permitted(t, nil, 0)
		s.setStack(strings.ReplaceAll(permittedStack(t, []string{idA}, ""), testBaseHash, hash))
		env := s.file(filepath.Join(s.repo, "rdk-managed/pipeline/environments.json"))
		var doc map[string]any
		if err := json.Unmarshal([]byte(env), &doc); err != nil {
			t.Fatal(err)
		}
		delete(doc, "permissions")
		for _, e := range doc["environments"].([]any) {
			delete(e.(map[string]any), "roles_base_sha256")
		}
		b, _ := json.Marshal(doc)
		s.write("rdk-managed/pipeline/environments.json", string(b))
		if code, out := s.run("check-bootstrap.sh", "dev", "plan"); code != 0 || strings.Contains(out, "besides the permissions") != warns {
			t.Errorf("no permissions, warns %v: exit %d:\n%s", warns, code, out)
		}
	}
	// With one missing as well the roles are updated before the merge, or not at all.
	for name, old := range map[string]string{"parameter": `"ParameterValue":"Acme-Org"`, "profile": "", "base": testBaseHash} {
		s := permitted(t, nil, 0)
		doc := permittedStack(t, []string{idA + " " + idC}, "")
		if old != "" {
			doc = strings.ReplaceAll(doc, old, strings.ReplaceAll(old, "Acme", "Old"))
		}
		if name == "base" {
			// Only the parameter differs in what is told.
			doc = strings.ReplaceAll(strings.ReplaceAll(doc, testBaseHash, strings.Repeat("0", 64)), `"ParameterValue":"Acme-Org"`, `"ParameterValue":"Old-Org"`)
		}
		if name == "profile" {
			s.changeDeployment(func(d *depDoc) { d.StateProfile = "standard@2" })
		}
		s.setStack(doc)
		code, out := s.run("check-bootstrap.sh", "dev", "plan")
		if code != 0 || strings.Count(out, "::warning::") != 2 || strings.Contains(out, "once this") || strings.Contains(out, "besides the permissions") || !strings.Contains(out, "as the message about the missing permissions says") {
			t.Errorf("%s: exit %d:\n%s", name, code, out)
		}
	}
	// Roles that are too old have to be updated first, which would take them away.
	s := permitted(t, nil, 0)
	s.setStack(strings.Replace(permittedStack(t, []string{idA + " " + idB + " " + idC}, ""), `"OutputKey":"RolesVersion","OutputValue":"`, `"OutputKey":"RolesVersion","OutputValue":"1","x":"`, 1))
	if code, out := s.run("check-bootstrap.sh", "dev", "plan"); code != 0 || !strings.Contains(out, "roles version 1") || !strings.Contains(out, "remove it in a later pull request") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

// A stack that was never updated says only when it was created.
func TestBootstrapCheckWaitsAfterACreation(t *testing.T) {
	t.Parallel()
	s := permitted(t, nil, 0)
	doc := strings.Replace(permittedStack(t, []string{idA + " " + idB}, ""), "2020-01-01T00:00:00.000000+00:00", time.Now().UTC().Format("2006-01-02T15:04:05.000000+00:00"), 1)
	s.setStack(doc)
	if code, out := s.run("check-bootstrap.sh", "dev", "apply"); code != 0 || !strings.Contains(s.log(), "sleep 3") {
		t.Errorf("exit %d:\n%s\n%s", code, out, s.log())
	}
}

// A time that cannot be true or read is no reason to go on at once.
func TestBootstrapCheckWaitsWhenItCannotTell(t *testing.T) {
	t.Parallel()
	for _, changed := range []string{"yesterday", "2999-01-01T00:00:00.000000+00:00"} {
		s := permitted(t, nil, 0)
		s.setStack(permittedStack(t, []string{idA + " " + idB}, changed))
		code, out := s.run("check-bootstrap.sh", "dev", "apply")
		if code != 0 || !strings.Contains(out, "::notice::cannot tell when") || !strings.Contains(s.log(), "sleep 360") {
			t.Errorf("%s: exit %d:\n%s\n%s", changed, code, out, s.log())
		}
	}
}

// Someone who took a last permission away too early gives it back, and the deployment
// that destroys what it made must wait for IAM as well.
func TestBootstrapCheckWaitsForWhatIsToBeRemoved(t *testing.T) {
	t.Parallel()
	s := checkBootstrap(t, nil)
	if err := testfile.Write(filepath.Join(s.bin, "sleep"), []byte("#!/bin/sh\necho \"sleep $*\" >> \"$CALLS\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.setStack(permittedStack(t, []string{idA}, time.Now().UTC().Format("2006-01-02T15:04:05.000000+00:00")))
	if code, out := s.run("check-bootstrap.sh", "dev", "apply"); code != 0 || !strings.Contains(s.log(), "sleep 3") {
		t.Errorf("exit %d:\n%s\n%s", code, out, s.log())
	}
}

// Without permissions in the definitions nothing is asked, waited for or said,
// but that the stack has some.
func TestBootstrapCheckWithoutPermissions(t *testing.T) {
	t.Parallel()
	s := checkBootstrap(t, nil)
	s.setStack(permittedStack(t, nil, time.Now().UTC().Format("2006-01-02T15:04:05.000000+00:00")))
	for _, job := range []string{"plan", "apply"} {
		code, out := s.run("check-bootstrap.sh", "dev", job)
		if code != 0 || strings.Contains(out, "::") || strings.Contains(s.log(), "accessanalyzer") {
			t.Errorf("%s: exit %d:\n%s\n%s", job, code, out, s.log())
		}
	}
	// The README of a repository without permissions has no section on them, so the
	// notice has the steps itself.
	s.setStack(permittedStack(t, []string{idA}, ""))
	for job, first := range map[string]string{"plan": "merge this, and see that it is deployed to every environment in this account", "apply": "see that this is deployed to every environment in this account"} {
		code, out := s.run("check-bootstrap.sh", "dev", job)
		if code != 0 || !strings.Contains(out, "::notice::") {
			t.Errorf("%s: exit %d:\n%s", job, code, out)
		}
		mustContain(t, job, out, first, "an up-to-date main branch", "rdk-managed/bootstrap/workloads-dev/bootstrap.sh")
		note, _, _ := strings.Cut(out[strings.Index(out, "::notice::"):], "\n")
		mustNotContain(t, job, note, "README.md")
		for _, once := range []string{"every environment", "bootstrap.sh", "main branch", "administrator", "destroyed"} {
			if n := strings.Count(note, once); n != 1 {
				t.Errorf("%s: %q is there %d times:\n%s", job, once, n, note)
			}
		}
	}
}

func TestBootstrapCheckValidatesThePolicy(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		answer string
		code   int
		want   string
	}{
		"nothing found": {`printf '{"findings": []}'`, 0, ""},
		"a suggestion":  {`printf '{"findings": [{"findingType":"SUGGESTION","issueCode":"X","findingDetails":"d"}]}'`, 0, ""},
		"a warning":     {`printf '{"findings": [{"findingType":"WARNING","issueCode":"X","findingDetails":"d"}]}'`, 0, "::warning::AWS on the policy that this repository's permissions make: WARNING X: d"},
		"an error":      {`printf '{"findings": [{"findingType":"WARNING","issueCode":"X","findingDetails":"d"},{"findingType":"ERROR","issueCode":"Y","findingDetails":"e"}]}'`, 1, "::error::AWS finds an error in the policy that this repository's permissions make: Y: e"},
		"nonsense":      {`echo '<html>'`, 1, "::error::cannot read what AWS said"},
		"nothing":       {`true`, 1, "::error::cannot read what AWS said"},
		"no findings":   {`echo '{}'`, 1, "::error::cannot read what AWS said"},
		"refused":       {`echo AccessDenied >&2; exit 254`, 0, "::notice::AWS could not check the policy that this repository's permissions make: AccessDenied"},
	} {
		s := permitted(t, []string{idA + " " + idB}, 24*time.Hour)
		if err := testfile.Write(filepath.Join(s.bin, "aws"), []byte(strings.Replace(fakeAWS, "case \"$*\" in\n", "case \"$*\" in\n*accessanalyzer*) "+c.answer+" ;;\n", 1)), 0o755); err != nil {
			t.Fatal(err)
		}
		code, out := s.run("check-bootstrap.sh", "dev", "plan")
		if code != c.code || !strings.Contains(out, c.want) || c.want == "" && strings.Contains(out, "::") {
			t.Errorf("%s: exit %d:\n%s", name, code, out)
		}
	}
}

// An access error in a module of the repository's own says where to ask for it.
func TestAccessErrorsSayWhereToAsk(t *testing.T) {
	t.Parallel()
	const refused = "Error: creating SQS Queue (x): api error AccessDenied: User: u is not authorized to perform: sqs:createqueue on resource: arn:aws:sqs:r:1:x because no identity-based policy allows the sqs:createqueue action\n\n  with module.%s.aws_sqs_queue.this,\n"
	const openPath = `Give it a name that begins with var.rdk.parameter_path, and add this to permissions in the definition jobs: {Effect: Allow, Action: "ssm:GetParameter", Resource: "arn:aws:ssm:${region}:${account}:parameter${parameter_path}<the rest of its name>"}. Then have the roles deployed again with bootstrap.sh`
	const secure = "Error: reading SSM Parameter (/acme/dev/x): operation error SSM: GetParameter, https response error StatusCode: 400, api error AccessDeniedException: User: u is not authorized to perform: kms:Decrypt on resource: arn:aws:kms:r:1:key/k with an explicit deny in an identity-based policy\n"
	const stuck = "every plan and deployment reads it back and stops, also when no module has it any more. Take it out of the module, and have an administrator delete the parameter by hand (aws ssm delete-parameter)"
	const stage = "Error: creating API Gateway v2 Stage: api error AccessDeniedException: User: u is not authorized to perform: apigateway:POST on resource: arn:aws:apigateway:r::/apis/abc/stages with an explicit deny in an identity-based policy\n\n  with module.jobs.aws_apigatewayv2_stage.this,\n"
	for name, c := range map[string]struct {
		text, command string
		want, not     string
	}{
		"a raw module":            {strings.Replace(refused, "%s", "jobs", 1), "apply", "The deploy role may not do sqs:createqueue here. If the module needs it, add it to permissions in the definition jobs", " as docs/"},
		"one of rdk's":            {strings.Replace(refused, "%s", "photos", 1), "apply", "(module.photos.aws_sqs_queue.this, of the definition \"photos\")\n", "permissions in the definition"},
		"in a plan":               {strings.ReplaceAll(strings.Replace(refused, "%s", "jobs", 1), "sqs:createqueue", "codebuild:BatchGetProjects"), "plan", "The plan role may not do codebuild:BatchGetProjects here. Both deploy roles get the reads of each service that permissions name. So if the module needs it, add it to permissions in the definition jobs, for example {Effect: Allow, Action: \"codebuild:BatchGetProjects\", Resource: \"<ARN>\"}: any statement for the service is enough", "in full"},
		"another read, in a plan": {strings.ReplaceAll(strings.Replace(refused, "%s", "jobs", 1), "sqs:createqueue", "states:ValidateStateMachineDefinition"), "plan", "for example {Effect: Allow, Action: \"states:ValidateStateMachineDefinition\", Resource: \"<ARN>\"}: it must be written out in full", "is enough"},
		// Adding it would change the deploy role only, and the plan would fail again.
		"no read, in a plan":           {strings.Replace(refused, "%s", "jobs", 1), "plan", "The plan role may not do sqs:createqueue here, and no permissions change that", "for example {"},
		"a key of its own":             {strings.ReplaceAll(strings.Replace(refused, "%s", "jobs", 1), "sqs:createqueue", "kms:Decrypt"), "apply", "The deploy role may not do kms:Decrypt here. If the module needs it, add it to permissions", "rdk denies"},
		"contents, in a plan":          {strings.ReplaceAll(strings.Replace(stage, "/stages", "/x", 1), "apigateway:POST", "s3:GetObject"), "plan", "rdk denies both deploy roles s3:GetObject, whatever permissions say", "add it"},
		"a policy of AWS's, in a plan": {strings.ReplaceAll(strings.Replace(refused, "%s", "jobs", 1), "sqs:createqueue", "iam:GetPolicy"), "plan", "rdk never gives the deploy roles iam:GetPolicy for a definition, so do not add it to permissions: rdk apply would refuse it", "for example {"},
		"a parameter, in a plan":       {strings.ReplaceAll(strings.Replace(stage, "/stages", "/x", 1), "apigateway:POST", "ssm:GetParameter"), "plan", openPath, "whatever permissions say"},
		"a parameter":                  {strings.ReplaceAll(strings.Replace(stage, "/stages", "/x", 1), "apigateway:POST", "ssm:GetParameter"), "apply", openPath, "whatever permissions say"},
		"an encrypted one":             {strings.ReplaceAll(strings.Replace(stage, "/stages", "/x", 1), "apigateway:POST", "kms:Decrypt"), "apply", "cannot have or read an encrypted parameter (SecureString)", "add it"},
		// The provider reads it back once it is made, and AWS has made it: also after it is
		// taken out of the module, when Terraform gives no address, or out of the project.
		"an encrypted one, in a plan":  {secure + "\n  with module.jobs.aws_ssm_parameter.this,\n", "plan", stuck, "in the definition jobs"},
		"one that no module has":       {secure, "plan", stuck, "permissions in"},
		"the same, in an apply":        {secure, "apply", stuck, "permissions in"},
		"one of a module that is gone": {secure + "\n  with module.nightly.aws_ssm_parameter.this,\n", "plan", stuck, "permissions in"},
		"a closed stage":               {stage, "apply", `beside the one for the API: {Effect: Allow, Action: "apigateway:POST", Resource: "arn:aws:apigateway:*::/apis/*/stages", without_tags: "<why the module makes its own stage>"}`, "docs/"},
		"in the details":               {"Error: creating EventBridge Rule (x)\n\n  with module.jobs.aws_cloudwatch_event_rule.this,\n  on main.tf line 1:\n\noperation error EventBridge: PutRule, https response error StatusCode: 400,\nRequestID: 1a-2b, AccessDeniedException: User: u is not authorized to perform:\nevents:PutRule on resource: arn:aws:events:r:1:rule/x because no\nidentity-based policy allows the events:PutRule action\n", "apply", "The deploy role may not do events:PutRule here. If the module needs it, add it to permissions in the definition jobs", ""},
		"passing a role":               {strings.ReplaceAll(strings.Replace(refused, "%s", "jobs", 1), "sqs:createqueue", "iam:PassRole"), "apply", "do not add it to permissions: rdk apply would refuse it. If this is one of the project's own roles, functions, buckets or tables, see that it has the project's names and tags, and a role the boundary and the path var.rdk.role_path. A role can be given to a service other than Lambda once some definition has permissions", "for example"},
		"what rdk denies":              {strings.Replace(stage, "/stages", "/x", 1), "apply", "rdk denies the deploy role apigateway:POST", "add it"},
		"another error":                {"Error: no such thing\n\n  with module.jobs.x.y,\n", "apply", "no such thing (module.jobs.x.y, of the definition \"jobs\")\n", " -- "},
	} {
		s := newSandbox(t, sample())
		s.write("terraform/jobs/main.tf", "")
		s.set("FAKE_TF_FAIL="+c.command, "FAKE_TF_STDERR="+s.write("stderr", c.text), "FAKE_LIST=exact")
		code, out := s.run(c.command+".sh", "dev")
		if code == 0 || !strings.Contains(out, c.want) || c.not != "" && strings.Contains(out, c.not) {
			t.Errorf("%s: exit %d:\n%s", name, code, out)
		}
	}
}

// ACM goes on saying that a certificate is in use for up to an hour after a CDN let go of it, and the
// provider gives up before that. Terraform gives no address, as the certificate is in no configuration now.
func TestACertificateThatAWSStillHolds(t *testing.T) {
	t.Parallel()
	const arn, advice = "arn:aws:acm:us-east-1:123456789012:certificate/c1", " -- AWS says that this certificate is still in use."
	inUse := func(doing, code string) string {
		return "Error: " + doing + " (" + arn + "): operation error ACM: DeleteCertificate, https response error StatusCode: 400, RequestID: 1a-2b, " + code + ": Certificate " + arn + " in account 123456789012 is in use.\n"
	}
	const deleting, held = "deleting ACM Certificate", "ResourceInUseException"
	for name, c := range map[string]struct {
		text  string
		times int
	}{
		"held":                 {inUse(deleting, held), 1},
		"with an address":      {inUse(deleting, held) + "\n  with module.site.aws_acm_certificate.this[0],\n", 1},
		"two of them":          {inUse(deleting, held) + "\n" + inUse(deleting, held), 2},
		"another error":        {inUse(deleting, "ThrottlingException"), 0},
		"another thing done":   {inUse("updating ACM Certificate", held), 0},
		"another thing in use": {"Error: deleting WAFv2 WebACL (x): api error ResourceInUseException: in use\n", 0},
		"both, in two errors":  {inUse(deleting, "ThrottlingException") + "\nError: deleting SQS Queue (x): ResourceInUseException: x\n", 0},
	} {
		s := newSandbox(t, sample())
		s.set("FAKE_TF_FAIL=apply", "FAKE_TF_STDERR="+s.write("stderr", c.text), "FAKE_LIST=exact")
		code, out := s.run("apply.sh", "dev")
		if code == 0 || strings.Count(out, advice) != c.times {
			t.Errorf("%s: exit %d, want the advice %d times:\n%s", name, code, c.times, out)
		}
		if c.times > 0 {
			mustContain(t, name, out, "about an hour", "Nothing is wrong with the site", "run this job again later", "deletes the certificate", "If no CDN lost its name")
		}
	}
}

// The deployment destroys what a module made when its definition is gone. If the roles
// were deployed too early, the definition that asked for the permission is no help.
func TestAccessErrorsOfARemovedModule(t *testing.T) {
	t.Parallel()
	const refused = "Error: deleting EventBridge Target (x): AccessDeniedException: User: u is not authorized to perform: events:RemoveTargets on resource: arn:aws:events:r:1:rule/x %s\n\n  with module.nightly.aws_cloudwatch_event_target.this,\n"
	const none, gone = "because no identity-based policy allows the events:RemoveTargets action", "taken away too early"
	for name, c := range map[string]struct {
		why, command, module string
		directory            bool
		want, not            string
	}{
		"its directory is gone":     {none, "apply", "", false, gone, "add it to permissions"},
		"its directory is left":     {none, "apply", "", true, gone, "add it to permissions"},
		"without a reason":          {"", "apply", "", false, gone, "add it to permissions"},
		"it is still called":        {none, "apply", `"nightly": {"source": "../../terraform/nightly"}`, true, "add it to permissions in the definition nightly", gone},
		"one of rdk's":              {none, "apply", `"nightly": {"source": "./modules/s3-bucket"}`, false, "RemoveTargets", "is gone"},
		"in a plan":                 {none, "plan", "", false, "RemoveTargets", "is gone"},
		"an explicit deny":          {"with an explicit deny in an identity-based policy", "apply", "", false, "RemoveTargets", "is gone"},
		"the organisation's policy": {"because no service control policy allows the events:RemoveTargets action", "apply", "", false, "RemoveTargets", "is gone"},
		"the boundary":              {"because no permissions boundary allows the events:RemoveTargets action", "apply", "", false, "RemoveTargets", "is gone"},
	} {
		s := newSandbox(t, sample())
		s.write("rdk-managed/terraform/main.tf.json", `{"module": {`+c.module+`}}`)
		if c.directory {
			s.write("terraform/nightly/main.tf", "")
		}
		s.set("FAKE_TF_FAIL="+c.command, "FAKE_TF_STDERR="+s.write("stderr", strings.Replace(refused, "%s", c.why, 1)), "FAKE_LIST=exact")
		code, out := s.run(c.command+".sh", "dev")
		if code == 0 || !strings.Contains(out, c.want) || strings.Contains(out, c.not) {
			t.Errorf("%s: exit %d:\n%s", name, code, out)
		}
		if c.want == gone {
			mustContain(t, name, out, "events:RemoveTargets", "definition nightly is gone", "module.nightly.aws_cloudwatch_event_target.this", "bootstrap.sh from the last commit that had it", "run this deployment again", "$(git log", "rdk-managed/bootstrap/workloads-dev/README.md", "If something cannot be destroyed")
		}
	}
	// The last module of all: the file has no modules.
	s := newSandbox(t, sample())
	s.write("rdk-managed/terraform/main.tf.json", `{"terraform": {}}`)
	s.set("FAKE_TF_FAIL=apply", "FAKE_TF_STDERR="+s.write("stderr", strings.Replace(refused, "%s", none, 1)), "FAKE_LIST=exact")
	if _, out := s.run("apply.sh", "dev"); !strings.Contains(out, gone) {
		t.Errorf("without any module:\n%s", out)
	}
}

// What a real apply printed (with other names and account), when the roles had lost
// their permissions too early. Terraform gives no address when the resource is in no
// configuration, and breaks the details of an error at 78 columns.
const (
	queueStdout = `module.jobs.aws_sqs_queue.this: Destroying... [id=https://sqs.ap-southeast-2.amazonaws.com/111111111111/acme-dev-jobs]
module.errors.aws_cloudwatch_metric_alarm.this: Creating...
module.errors.aws_cloudwatch_metric_alarm.this: Creation complete after 1s [id=acme-dev-errors]
`
	queueStderr = `
Error: deleting SQS Queue (https://sqs.ap-southeast-2.amazonaws.com/111111111111/acme-dev-jobs): operation error SQS: DeleteQueue, https response error StatusCode: 403, RequestID: 9a66ee1a-6334-5767-a5e0-8db23c8cb00f, api error AccessDenied: User: arn:aws:sts::111111111111:assumed-role/acme-dev-rdk-apply/rdk-apply is not authorized to perform: sqs:deletequeue on resource: arn:aws:sqs:ap-southeast-2:111111111111:acme-dev-jobs because no identity-based policy allows the sqs:deletequeue action

`
	alarmStdout = `module.errors.aws_cloudwatch_metric_alarm.this: Destroying... [id=acme-dev-errors]
`
	alarmStderr = `
Error: deleting CloudWatch Metric Alarm

ID: acme-dev-errors
Cause: operation error CloudWatch: DeleteAlarms, , api error AccessDenied:
UnknownError"

`
)

// applyFails runs an apply that fails with this output, with modules in the Terraform,
// and returns only the annotations.
func applyFails(t *testing.T, modules, stdout, stderr string) string {
	t.Helper()
	s := newSandbox(t, sample())
	s.write("rdk-managed/terraform/main.tf.json", `{"module": {`+modules+`}}`)
	s.set("FAKE_TF_FAIL=apply", "FAKE_TF_STDOUT="+s.write("stdout", stdout), "FAKE_TF_STDERR="+s.write("stderr", stderr), "FAKE_LIST=exact")
	code, out := s.run("apply.sh", "dev")
	if code != 1 || !strings.Contains(out, stdout) || !strings.Contains(out, stderr) {
		t.Errorf("exit %d, or terraform's output is not whole:\n%s", code, out)
	}
	var notes []string
	for line := range strings.SplitSeq(out, "\n") {
		if strings.HasPrefix(line, "::") {
			notes = append(notes, line)
		}
	}
	return strings.Join(notes, "\n") + "\n"
}

func TestWhatIsLeftOfARemovedModule(t *testing.T) {
	t.Parallel()
	const (
		section  = `"If something cannot be destroyed" in the bootstrap README as it was then. On an up-to-date main branch with its whole history (in a shallow clone, first git fetch --unshallow): git show "$(git log -1 --first-parent -m --format=%25h -S'"jobs": {' -- :/rdk-managed/terraform/main.tf.json)~1:rdk-managed/bootstrap/workloads-dev/README.md"`
		inUse    = "Error: deleting S3 Bucket (b): operation error S3: DeleteBucket, api error BucketNotEmpty: it is not empty\n\n"
		elsewere = "Error: creating SNS Topic (x): api error AuthorizationError: User: u is not authorized to perform: SNS:CreateTopic on resource: arn:aws:sns:r:1:acme-dev-x\n\n  with module.news.aws_sns_topic.this,\n  on ../x/main.tf line 1:\n"
	)
	for name, c := range map[string]struct {
		modules, stdout, stderr string
		want, not               []string
		count                   int
	}{
		"the queue": {`"errors": {}`, queueStdout, queueStderr,
			[]string{"The definition jobs is gone, and this deployment could not destroy module.jobs.aws_sqs_queue.this.", "(sqs:deletequeue)", "bootstrap.sh from the last commit that had it", section, "::error::Terraform: deleting SQS Queue"}, []string{"module.errors", "9a66ee1a"}, 2},
		"the alarm": {``, alarmStdout, alarmStderr,
			[]string{"The definition errors is gone, and this deployment could not destroy module.errors.aws_cloudwatch_metric_alarm.this.", strings.ReplaceAll(section, "jobs", "errors"),
				"::error::Terraform: deleting CloudWatch Metric Alarm: operation error CloudWatch: DeleteAlarms, , api error AccessDenied: UnknownError\n"}, nil, 2},
		"both at once": {``, alarmStdout + queueStdout, queueStderr + alarmStderr,
			[]string{"The definitions errors and jobs are gone", "module.errors.aws_cloudwatch_metric_alarm.this, module.jobs.aws_sqs_queue.this."}, nil, 3},
		"others were destroyed": {``, "module.old.a.b: Destroying... [id=x]\n" + queueStdout + "module.old.a.b: Still destroying... [id=x, 00m10s elapsed]\nmodule.old.a.b: Destruction complete after 11s\n", queueStderr,
			[]string{"The definition jobs is gone"}, []string{"module.old"}, 2},
		"nested, and for_each": {``, "module.jobs.module.in[\"a: b\"].aws_sqs_queue.this[\"x y\"]: Destroying... [id=x]\nmodule.jobs.aws_sqs_queue.dead[0]: Destroying... [id=y]\nmodule.jobs.aws_sqs_queue.dead[1]: Destroying... [id=y]\nmodule.jobs.aws_sqs_queue.dead[1]: Destruction complete after 0s\n", queueStderr,
			[]string{`The definition jobs is gone, and this deployment could not destroy module.jobs.module.in["a: b"].aws_sqs_queue.this["x y"], module.jobs.aws_sqs_queue.dead[0].`}, []string{"dead[1]"}, 2},
		"a key like a command, and a deposed one": {``, "module.jobs.a.b[\"x%0A::set-env\"]: Destroying... [id=x]\nmodule.jobs.a.c (deposed object 1a2b3c4d): Destroying... [id=y]\n", queueStderr,
			[]string{`module.jobs.a.b["x%250A::set-env"], module.jobs.a.c (deposed object 1a2b3c4d).`}, nil, 2},
		"what a provisioner printed": {``, "module.jobs.a.b (local-exec): module.jobs.x.y: Destroying... [id=x]\nit is module.jobs.x.y: Destroying... [id=x]\n", queueStderr, nil, []string{"is gone"}, 1},
		"a very long key":            {``, "module.jobs.a.b[\"" + strings.Repeat("x", 3000) + "\"]: Destroying... [id=x]\n", queueStderr, []string{"xxx... AWS refused something"}, []string{strings.Repeat("x", 1000)}, 2},
		"many": {``, strings.Join([]string{"module.a.x.y: Destroying...", "module.b.x.y: Destroying...", "module.c.x.y: Destroying...", "module.d.x.y: Destroying...", "module.e.x.y: Destroying..."}, "\n") + "\n", queueStderr,
			[]string{"definitions a, b, c, d and e are gone", "module.c.x.y and 2 more."}, []string{"module.d"}, 2},
		"the module is still called":               {`"jobs": {}`, queueStdout, queueStderr, nil, []string{"is gone"}, 1},
		"one of rdk's own modules":                 {``, "module.rdk_invoke_a_b.x.y: Destroying... [id=x]\n", queueStderr, nil, []string{"gone"}, 1},
		"not refused":                              {``, queueStdout, inUse, nil, []string{"gone"}, 1},
		"refused elsewhere, which has its address": {`"news": {}`, queueStdout, inUse + elsewere, nil, []string{"gone"}, 2},
		"refused in both":                          {`"news": {}`, queueStdout, queueStderr + elsewere, []string{"The definition jobs is gone", "(sqs:deletequeue)"}, []string{"destroy module.news"}, 3},
		"with an address and without": {``, queueStdout + alarmStdout, queueStderr + strings.ReplaceAll(strings.ReplaceAll(elsewere, "news", "jobs"), "aws_sns_topic", "aws_sqs_queue"),
			[]string{"(sqs:deletequeue, SNS:CreateTopic)"}, nil, 3},
		"an explicit deny":   {``, queueStdout, strings.ReplaceAll(queueStderr, "because no identity-based policy allows the sqs:deletequeue action", "with an explicit deny in a service control policy"), nil, []string{"gone"}, 1},
		"a bucket's objects": {``, "module.jobs.aws_s3_bucket.this: Destroying... [id=b]\n", strings.NewReplacer("sqs:deletequeue", "s3:DeleteObjectVersion", "arn:aws:sqs:ap-southeast-2:111111111111:acme-dev-jobs", "arn:aws:s3:::b/x").Replace(queueStderr), []string{"s3:DeleteObjectVersion"}, []string{"gone", "too early"}, 1},
		"S3 names no action": {``, "module.jobs.aws_s3_bucket.this: Destroying... [id=b]\n", "\nError: deleting S3 Bucket (b): operation error S3: DeleteBucket, https response error StatusCode: 403, RequestID: A, HostID: b, api error AccessDenied: Access Denied\n\n", []string{"Access Denied"}, []string{"gone", "too early"}, 1},
		"twelve errors":      {``, queueStdout, strings.Repeat(queueStderr, 12), []string{"The definition jobs is gone"}, nil, 10},
	} {
		out := applyFails(t, c.modules, c.stdout, c.stderr)
		if n := strings.Count(out, "::error::"); n != c.count {
			t.Errorf("%s: %d annotations, want %d", name, n, c.count)
		}
		mustContain(t, name, out, c.want...)
		mustNotContain(t, name, out, c.not...)
	}
}

// What Terraform 1.14.3 printed for two local-exec provisioners: the details have the
// whole command, and then its output.
const provisionerErrors = `
Error: local-exec provisioner error

  with terraform_data.a,
  on main.tf line 2, in resource "terraform_data" "a":
   2:   provisioner "local-exec" {

Error running command 'curl -sH 'Authorization: Bearer hunter2'
https://x.example >/dev/null 2>&1; echo 'An error occurred (AccessDenied)
when calling the PutObject operation: Access Denied' >&2; exit 1': exit
status 1. Output: An error occurred (AccessDenied) when calling the PutObject
operation: Access Denied


Error: local-exec provisioner error

  with terraform_data.c,
  on main.tf line 12, in resource "terraform_data" "c":
  12:   provisioner "local-exec" {

Error running command ': hunter2
echo 'operation error S3: PutObject, api error AccessDenied: no' >&2
echo "module.jobs.x.y: Destroying... [id=x]"
echo "token hunter2"
exit 1
': exit status 1. Output: operation error S3: PutObject, api error
AccessDenied: no
module.jobs.x.y: Destroying... [id=x]
token hunter2

`

// Two errors as Terraform 1.14.3 printed them, without colour and with it. The first one's
// provisioner has a line like an error's in its command's output.
const (
	plainErrors    = "\nError: local-exec provisioner error\n\n  with terraform_data.a,\n  on main.tf line 2, in resource \"terraform_data\" \"a\":\n   2:   provisioner \"local-exec\" {\n\nError running command 'echo start; echo 'Error: Bearer hunter2'; exit 1':\nexit status 1. Output: start\nError: Bearer hunter2\n\n\nError: local-exec provisioner error\n\n  with terraform_data.b,\n  on main.tf line 7, in resource \"terraform_data\" \"b\":\n   7:   provisioner \"local-exec\" {\n\nError running command 'echo x\nexit 1': exit status 1. Output: x\n\n"
	colouredErrors = "\u001b[31m╷\u001b[0m\u001b[0m\n\u001b[31m│\u001b[0m \u001b[0m\u001b[1m\u001b[31mError: \u001b[0m\u001b[0m\u001b[1mlocal-exec provisioner error\u001b[0m\n\u001b[31m│\u001b[0m \u001b[0m\n\u001b[31m│\u001b[0m \u001b[0m\u001b[0m  with terraform_data.a,\n\u001b[31m│\u001b[0m \u001b[0m  on main.tf line 2, in resource \"terraform_data\" \"a\":\n\u001b[31m│\u001b[0m \u001b[0m   2:   provisioner \"local-exec\" \u001b[4m{\u001b[0m\u001b[0m\n\u001b[31m│\u001b[0m \u001b[0m\n\u001b[31m│\u001b[0m \u001b[0mError running command 'echo start; echo 'Error: Bearer hunter2'; exit 1':\n\u001b[31m│\u001b[0m \u001b[0mexit status 1. Output: start\n\u001b[31m│\u001b[0m \u001b[0mError: Bearer hunter2\n\u001b[31m│\u001b[0m \u001b[0m\n\u001b[31m╵\u001b[0m\u001b[0m\n\u001b[31m╷\u001b[0m\u001b[0m\n\u001b[31m│\u001b[0m \u001b[0m\u001b[1m\u001b[31mError: \u001b[0m\u001b[0m\u001b[1mlocal-exec provisioner error\u001b[0m\n\u001b[31m│\u001b[0m \u001b[0m\n\u001b[31m│\u001b[0m \u001b[0m\u001b[0m  with terraform_data.b,\n\u001b[31m│\u001b[0m \u001b[0m  on main.tf line 7, in resource \"terraform_data\" \"b\":\n\u001b[31m│\u001b[0m \u001b[0m   7:   provisioner \"local-exec\" \u001b[4m{\u001b[0m\u001b[0m\n\u001b[31m│\u001b[0m \u001b[0m\n\u001b[31m│\u001b[0m \u001b[0mError running command 'echo x\n\u001b[31m│\u001b[0m \u001b[0mexit 1': exit status 1. Output: x\n\u001b[31m│\u001b[0m \u001b[0m\n\u001b[31m╵\u001b[0m\u001b[0m\n"
)

func TestALineOfOutputIsNoError(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{"plain": plainErrors, "coloured": colouredErrors} {
		out := applyFails(t, "", "", text)
		mustContain(t, name, out, "::error::Terraform: local-exec provisioner error (terraform_data.a)\n", "::error::Terraform: local-exec provisioner error (terraform_data.b)\n")
		if strings.Contains(out, "hunter2") || strings.Count(out, "::error::") != 2 {
			t.Errorf("%s:\n%s", name, out)
		}
	}
}

// The refusal can be in an error's details, which can also quote configuration.
func TestARefusalInTheDetails(t *testing.T) {
	t.Parallel()
	const encoded = "aGVsbG8"
	for name, c := range map[string]struct{ stderr, want string }{
		"broken at a space": {"Error: making it\n\noperation error SNS: CreateTopic, https response error StatusCode: 403, api error\nAuthorizationError: User: arn:aws:sts::1:assumed-role/a/b is not authorized to\nperform: SNS:CreateTopic on resource: arn:aws:sns:r:1:x\npassword = hunter2\n",
			"::error::Terraform: making it: operation error SNS: CreateTopic, https response error StatusCode: 403, api error AuthorizationError: User: arn:aws:sts::1:assumed-role/a/b is not authorized to perform: SNS:CreateTopic on resource: arn:aws:sns:r:1:x\n"},
		"an id on its own line": {"Error: making it\n\napi error UnauthorizedOperation: No. Encoded authorization failure message:\n" + strings.Repeat(encoded, 20) + "\n",
			"::error::Terraform: making it: api error UnauthorizedOperation\n"},
		"with an id, and what EC2 says": {"Error: making it\n\noperation error EC2: RunInstances, https response error StatusCode: 403,\nRequestID: 9a66ee1a-6334-5767-a5e0-8db23c8cb00f, api error\nUnauthorizedOperation: You are not authorized to perform this operation. User:\narn:aws:sts::1:assumed-role/a/b is not authorized to perform: ec2:RunInstances\non resource: arn:aws:ec2:r:1:instance/* because no identity-based policy allows\nthe ec2:RunInstances action. Encoded authorization failure message: hunter2\n",
			"::error::Terraform: making it: operation error EC2: RunInstances, https response error StatusCode: 403, api error UnauthorizedOperation: You are not authorized to perform this operation. User: arn:aws:sts::1:assumed-role/a/b is not authorized to perform: ec2:RunInstances on resource: arn:aws:ec2:r:1:instance/* because no identity-based policy allows the ec2:RunInstances action\n"},
		"without api error, as EventBridge": {"Error: deleting EventBridge Target (x)\n\noperation error EventBridge: RemoveTargets, https response error StatusCode:\n400, RequestID: 9a66ee1a-6334-5767-a5e0-8db23c8cb00f, AccessDeniedException:\nUser: arn:aws:sts::1:assumed-role/a/b is not authorized to perform:\nevents:RemoveTargets on resource: arn:aws:events:r:1:rule/x because no\nidentity-based policy allows the events:RemoveTargets action\npassword = hunter2\n",
			"::error::Terraform: deleting EventBridge Target (x): operation error EventBridge: RemoveTargets, https response error StatusCode: 400, AccessDeniedException: User: arn:aws:sts::1:assumed-role/a/b is not authorized to perform: events:RemoveTargets on resource: arn:aws:events:r:1:rule/x because no identity-based policy allows the events:RemoveTargets action\n"},
		"without api error, and other words": {"Error: making it\n\nhunter2: operation error EventBridge: PutRule, https response error StatusCode: 400, AccessDeniedException: hunter2\n", "::error::Terraform: making it: operation error EventBridge: PutRule, https response error StatusCode: 400, AccessDeniedException\n"},
		"the code alone, in a command":       {"Error: making it\n\ncurl -H token=hunter2 AccessDeniedException: User: hunter2 is not authorized to perform: x:Y\n", "::error::Terraform: making it\n"},
		"another error between":              {"Error: making it\n\noperation error EventBridge: PutRule, hunter2 AccessDeniedException: no\n", "::error::Terraform: making it\n"},
		"words that AWS does not use":        {"Error: making it\n\nwith hunter2: operation error S3: PutObject, api error AccessDenied: hunter2\n", "::error::Terraform: making it: operation error S3: PutObject, api error AccessDenied\n"},
		"without the SDK's words":            {"Error: making it\n\nhunter2 (AccessDenied) when calling\n", "::error::Terraform: making it\n"},
		"a provisioner":                      {provisionerErrors, "::error::Terraform: local-exec provisioner error (terraform_data.a)\n::error::Terraform: local-exec provisioner error (terraform_data.c)\n"},
		"a program":                          {"Error: External Program Execution Failed\n\nProgram: /bin/x hunter2\nError Message: operation error S3: PutObject, api error AccessDenied: no\n", "::error::Terraform: External Program Execution Failed: operation error S3: PutObject, api error AccessDenied\n"},
		"no refusal":                         {"Error: making it\n\nThe value hunter2 is not valid.\n", "::error::Terraform: making it\n"},
		"in quoted configuration":            {"Error: making it\n\n  on main.tf line 3:\n   3:   note = \"hunter2 AccessDenied\"\n", "::error::Terraform: making it\n"},
	} {
		if out := applyFails(t, "", "", c.stderr); out != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", name, out, c.want)
		}
	}
}

// The advice has a statement to copy, and rdk takes it.
func TestTheExampleStatement(t *testing.T) {
	t.Parallel()
	const refused = "Error: creating it: api error AuthorizationError: User: u is not authorized to perform: %s on resource: %s because no identity-based policy allows it\n\n  with module.jobs.x.y,\n"
	for _, c := range []struct{ action, resource, want string }{
		{"SNS:CreateTopic", "arn:aws:sns:ap-southeast-2:111111111111:acme-dev-news", `{Effect: Allow, Action: "sns:CreateTopic", Resource: "arn:aws:sns:${region}:${account}:${prefix}-*"}`},
		{"events:PutRule", "arn:aws:events:ap-southeast-2:111111111111:rule/acme-dev-news-x", `{Effect: Allow, Action: "events:PutRule", Resource: "arn:aws:events:${region}:${account}:rule/${prefix}-*"}`},
		{"sqs:createqueue", "arn:aws:sqs:ap-southeast-2:111111111111:other-acme-dev-x", `{Effect: Allow, Action: "sqs:createqueue", Resource: "<ARN>"}`},
		{"events:PutRule", "arn:aws:events:eu-west-1:222222222222:rule/acme-dev-x", `Resource: "arn:aws:events:eu-west-1:222222222222:rule/${prefix}-*"}`},
		{"scheduler:CreateSchedule", "arn:aws:other:ap-southeast-2:111111111111:x/acme-dev-x", `{Effect: Allow, Action: "scheduler:CreateSchedule", Resource: "arn:aws:other:${region}:${account}:x/${prefix}-*"}`},
		{"ec2:DescribeVpcs", "*", `{Effect: Allow, Action: "ec2:DescribeVpcs", Resource: "<ARN>"}`},
	} {
		s := newSandbox(t, sample())
		s.write("terraform/jobs/main.tf", "")
		s.set("FAKE_TF_FAIL=apply", "FAKE_TF_STDERR="+s.write("stderr", fmt.Sprintf(refused, c.action, c.resource)), "FAKE_LIST=exact")
		if _, out := s.run("apply.sh", "dev"); !strings.Contains(out, c.want) {
			t.Errorf("no %s in\n%s", c.want, out)
		}
		if strings.Contains(c.want, "<ARN>") || !strings.HasPrefix(c.want, "{") {
			continue
		}
		n, _, err := perm.FromYAML([]byte("permissions:\n  - "+c.want+"\n"), "permissions")
		if err != nil {
			t.Fatal(err)
		}
		if problems := refusals(n); len(problems) != 0 {
			t.Errorf("rdk refuses %s: %+v", c.want, problems)
		}
	}
}

// refusals is what stops rdk apply from taking the statements, without its warnings.
func refusals(n perm.Node) []perm.Problem {
	_, problems := perm.Parse(n)
	return slices.DeleteFunc(problems, func(p perm.Problem) bool { return diag.IsWarning(p.Code) })
}

// The advice for a plan is right only if it knows what a statement gives both roles.
func TestTheAdviceKnowsWhatAPlanGets(t *testing.T) {
	t.Parallel()
	// ssm:GetParameter has advice of its own.
	single := slices.DeleteFunc(perm.OtherReads(), func(a string) bool { return a == "ssm:GetParameter" })
	for _, action := range append(single, "ssm:GetCommandInvocation", "ssm:ListCommands", "sqs:GetQueueUrl", "aoss:BatchGetCollection", "ec2:DescribeVpcs", "events:ListRules", "sqs:CreateQueue", "appsync:StartSchemaCreation", "states:TestState") {
		want := ""
		policy := perm.Policy{Grants: []perm.Grant{{Statement: perm.Statement{Actions: []string{action}, Resources: []string{"*"}}}}}
		for _, r := range policy.Reads() {
			for _, a := range r.Actions {
				if r.Deny {
					continue
				}
				if pre, wild := strings.CutSuffix(a, "*"); wild && strings.HasPrefix(action, pre) {
					want = "service"
				} else if a == action {
					want = "named"
				}
			}
		}
		out, err := exec.Command("bash", "-c", `. "$1" && plan_reads "$2"`, "-", filepath.Join("static", "scripts", "lib.sh"), action).CombinedOutput()
		if got := strings.TrimSpace(string(out)); err != nil || got != want {
			t.Errorf("%s: %q (%v), want %q", action, got, err, want)
		}
	}
}

// rdk refuses some actions in any definition, so no advice may say to add them, and every
// other may be asked for.
func TestNoAdviceToAddWhatRdkRefuses(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	s.write("terraform/jobs/main.tf", "")
	const text = "Error: creating it: api error AccessDenied: User: u is not authorized to perform: %s on resource: %s because no identity-based policy allows it\n\n  with module.jobs.x.y,\n"
	for _, action := range []string{
		"iam:CreateUser", "IAM:PassRole", "iam:CreatePolicyVersion", "sts:AssumeRole", "cloudformation:CreateResource", "sso:CreatePermissionSet", "sso-directory:CreateUser", "identitystore:CreateGroup",
		"iam:CreateServiceLinkedRole", "iam:CreateInstanceProfile", "iam:AddRoleToInstanceProfile", "sso-oauth:CreateToken", "lambda:RunMicrovm", "lambda:PublishLayerVersion", "s3:CreateBucket", "ecs:RunTask", "sqs:CreateQueue", "organizations:CreateAccount",
	} {
		n, _, err := perm.FromYAML([]byte(`permissions: [{Effect: Allow, Action: "`+action+`", Resource: "*", without_tags: a reason that is long enough}]`), "permissions")
		if err != nil {
			t.Fatal(err)
		}
		never := len(refusals(n)) != 0
		s.set("FAKE_TF_FAIL=apply", "FAKE_TF_STDERR="+s.write("stderr", fmt.Sprintf(text, action, "arn:aws:x:r:1:acme-dev-x")), "FAKE_LIST=exact")
		_, out := s.run("apply.sh", "dev")
		if strings.Contains(out, "rdk never gives the deploy role "+action) != never || strings.Contains(out, "for example {") == never {
			t.Errorf("%s:\n%s", action, out)
		}
	}
}

// The command in the advice finds the README of the last commit that had the definition,
// also when nothing on the main branch asks for permissions any more.
func TestTheCommandInTheAdvice(t *testing.T) {
	t.Parallel()
	out := applyFails(t, "", queueStdout, queueStderr)
	command := regexp.MustCompile(`git show "[^"]*'"jobs": \{'[^"]*"`).FindString(out)
	if command == "" {
		t.Fatalf("no command in\n%s", out)
	}
	dir := t.TempDir()
	script := `set -e
git init -q -b main; git config user.email a@example.com; git config user.name a; git config commit.gpgsign false
mkdir -p rdk-managed/terraform rdk-managed/bootstrap/workloads-dev
put() { printf '%s\n' "$1" >rdk-managed/terraform/main.tf.json; echo "$2" >rdk-managed/bootstrap/workloads-dev/README.md; git add -A; git commit -qm "$2"; }
put '    "jobs": {' "with jobs"
git checkout -qb remove; put '' "without jobs"
git checkout -q main; echo x >other; git add -A; git commit -qm other; git merge -q --no-edit remove
echo later >other; git commit -qam later
cd rdk-managed/bootstrap
` + strings.ReplaceAll(command, "%25", "%")
	cmd := exec.Command("bash", "-c", script)
	cmd.Dir = dir
	got, err := cmd.CombinedOutput()
	if err != nil || string(got) != "with jobs\n" {
		t.Errorf("%v: %s", err, got)
	}
}

func TestEnvironmentsJSONListsThePermissions(t *testing.T) {
	t.Parallel()
	if strings.Contains(string(render(t, sample()).managed["pipeline/environments.json"]), "permissions") {
		t.Error("the field is there without any")
	}
	spec := sample()
	spec.Permissions = []Permission{{idA, []string{"jobs"}}}
	var doc struct{ Permissions []Permission }
	if err := json.Unmarshal(render(t, spec).managed["pipeline/environments.json"], &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Permissions) != 1 || doc.Permissions[0].ID != idA || doc.Permissions[0].Definitions[0] != "jobs" {
		t.Errorf("permissions = %+v", doc.Permissions)
	}
}

// What the boundary gets has the same free check as the deploy role's policy, with or
// without one.
func TestBootstrapCheckOfTheBoundary(t *testing.T) {
	t.Parallel()
	idD := "AccessSns" + strings.Repeat("d", 64)
	const policy = `"policy": {"Version": "2012-10-17", "Statement": [{"Resource": "arn:${partition}:sqs:${region}:${account}:${prefix}-x"}]}, `
	for name, c := range map[string]struct {
		policy  string
		finding string
		checks  int
		code    int
		want    string
	}{
		"alone":            {"", "", 1, 0, ""},
		"with permissions": {policy, "", 2, 0, ""},
		"a mistake":        {policy, "ERROR", 2, 1, "AWS finds an error in what this repository's access puts in the permissions boundary: INVALID: no"},
		"a warning":        {"", "WARNING", 1, 0, "AWS on what this repository's access puts in the permissions boundary: WARNING INVALID: no"},
	} {
		t.Run(name, func(t *testing.T) {
			s := permitted(t, []string{idA + " " + idB}, time.Hour*24)
			s.write("rdk-managed/bootstrap/permissions.json", `{"grants": [{"id": "`+idD+`", "label": "AccessSnsdddddddd", "group": "g", "lines": ["sns:Publish   (NOT tried by rdk)"]}], `+c.policy+
				`"boundary": {"Version": "2012-10-17", "Statement": [{"Resource": "arn:${partition}:sns:${region}:${account}:${prefix}-topic"}]}}`)
			if c.finding != "" {
				if err := testfile.Write(filepath.Join(s.bin, "aws"), []byte(strings.Replace(fakeAWS, "case \"$*\" in\n",
					"case \"$*\" in\n*accessanalyzer*-topic*) echo '{\"findings\": [{\"findingType\": \""+c.finding+"\", \"issueCode\": \"INVALID\", \"findingDetails\": \"no\"}]}' ;;\n", 1)), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			code, out := s.run("check-bootstrap.sh", "dev", "plan")
			if code != c.code || !strings.Contains(out, c.want) || c.want == "" && strings.Contains(out, "::") {
				t.Errorf("exit %d, want %q:\n%s", code, c.want, out)
			}
			if n := strings.Count(s.log(), "validate-policy"); n != c.checks || !strings.Contains(s.log(), `"arn:aws:sns:ap-southeast-2:111111111111:acme-dev-topic"`) {
				t.Errorf("%d checks:\n%s", n, s.log())
			}
		})
	}
}

// An apply stops, and says which module declares what the boundary lacks.
func TestBootstrapCheckOfAccessThatIsMissing(t *testing.T) {
	t.Parallel()
	idD := "AccessSns" + strings.Repeat("d", 64)
	spec := sample()
	spec.Permissions = []Permission{{idD, []string{"news"}}}
	s := newSandbox(t, spec)
	s.write("rdk-managed/bootstrap/permissions.json", `{"grants": [{"id": "`+idD+`", "label": "AccessSnsdddddddd", "group": "g", "lines": ["sns:Publish   (NOT tried by rdk)"]}], "boundary": {}}`)
	s.setStack(permittedStack(t, nil, ""))
	if code, out := s.run("check-bootstrap.sh", "dev", "apply"); code == 0 || !strings.Contains(out, "news needs AccessSnsdddddddd, sns:Publish") || !strings.Contains(out, "Nothing was applied") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}
