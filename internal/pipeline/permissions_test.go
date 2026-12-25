package pipeline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var (
	idA = "Sqs" + strings.Repeat("a", 64)
	idB = "Sns" + strings.Repeat("b", 64)
	idC = "Sqs" + strings.Repeat("a", 63) + "c" // the same label as idA
)

// permitted is a checkout whose definitions ask for idA and idB, and a roles stack
// that has some ids and last changed some time ago.
func permitted(t *testing.T, have []string, ago time.Duration) *sandbox {
	t.Helper()
	spec := sample()
	spec.Permissions = []Permission{{idB, []string{"alerts", "jobs"}}, {idA, []string{"jobs"}}}
	s := newSandbox(t, spec)
	s.write("rdk-managed/bootstrap/permissions.json", `{"grants": [
  {"id": "`+idB+`", "label": "Snsbbbbbbbb", "group": "g", "lines": ["sns:Subscribe   (NOT tried by rdk)", "on x"]},
  {"id": "`+idA+`", "label": "Sqsaaaaaaaa", "group": "g", "lines": ["sqs:*   (tried by rdk)", "on x"]}],
  "added": [], "policy": {"Version": "2012-10-17", "Statement": [{"Resource": "arn:${partition}:sqs:${region}:${account}:${prefix}-${aws:userid}"}]}}`)
	s.setStack(permittedStack(t, have, time.Now().Add(-ago).UTC().Format("2006-01-02T15:04:05.000000+00:00")))
	if err := os.WriteFile(filepath.Join(s.bin, "sleep"), []byte("#!/bin/sh\necho \"sleep $*\" >> \"$CALLS\"\n"), 0o755); err != nil {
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
	stack["CreationTime"] = "2020-01-01T00:00:00.000000+00:00"
	if changed != "" {
		stack["LastUpdatedTime"] = changed
	}
	b, _ := json.Marshal(doc)
	return string(b)
}

func TestBootstrapCheckPermissions(t *testing.T) {
	const day = 24 * time.Hour
	for name, c := range map[string]struct {
		have []string
		ago  time.Duration
		job  string
		code int
		want []string
		not  []string
	}{
		"all there":                    {[]string{idA + " " + idB}, day, "apply", 0, nil, []string{"::"}},
		"all there, in two outputs":    {[]string{idA, idB}, day, "apply", 0, nil, []string{"::"}},
		"one missing stops an apply":   {[]string{idA}, day, "apply", 1, []string{"::error::", "alerts and jobs needs Snsbbbbbbbb, sns:Subscribe", "Nothing was applied", "rdk-managed/bootstrap/workloads-dev/bootstrap.sh"}, []string{"Sqsaaaaaaaa"}},
		"one missing warns a plan":     {[]string{idA}, day, "plan", 0, []string{"::warning::", "alerts and jobs needs Snsbbbbbbbb", "The apply will stop"}, []string{"::error::"}},
		"none there":                   {nil, day, "apply", 1, []string{"Snsbbbbbbbb", "Sqsaaaaaaaa"}, nil},
		"the label is not what counts": {[]string{idC + " " + idB}, day, "apply", 1, []string{"jobs needs Sqsaaaaaaaa"}, nil},
		"more than is needed":          {[]string{idA + " " + idB + " " + idC}, day, "apply", 0, []string{"::notice::", "allows 1 permissions"}, []string{"::error::", "::warning::"}},
		"a malformed list":             {[]string{"a;b"}, day, "apply", 1, []string{"malformed list"}, nil},
		"changed just now":             {[]string{idA + " " + idB}, time.Minute, "apply", 0, []string{"::notice::", "seconds ago: waiting"}, nil},
		"changed just now, in a plan":  {[]string{idA + " " + idB}, time.Minute, "plan", 0, nil, []string{"waiting"}},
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
				mustContain(t, "aws calls", s.log(), `"arn:aws:sqs:ap-southeast-2:111111111111:acme-dev-${aws:userid}"`)
			}
		})
	}
}

// A stack that was never updated says only when it was created.
func TestBootstrapCheckWaitsAfterACreation(t *testing.T) {
	s := permitted(t, nil, 0)
	doc := strings.Replace(permittedStack(t, []string{idA + " " + idB}, ""), "2020-01-01T00:00:00.000000+00:00", time.Now().UTC().Format("2006-01-02T15:04:05.000000+00:00"), 1)
	s.setStack(doc)
	if code, out := s.run("check-bootstrap.sh", "dev", "apply"); code != 0 || !strings.Contains(s.log(), "sleep 3") {
		t.Errorf("exit %d:\n%s\n%s", code, out, s.log())
	}
}

// A time that cannot be true or read is no reason to go on at once.
func TestBootstrapCheckWaitsWhenItCannotTell(t *testing.T) {
	for _, changed := range []string{"yesterday", "2999-01-01T00:00:00.000000+00:00"} {
		s := permitted(t, nil, 0)
		s.setStack(permittedStack(t, []string{idA + " " + idB}, changed))
		code, out := s.run("check-bootstrap.sh", "dev", "apply")
		if code != 0 || !strings.Contains(out, "::notice::cannot tell when") || !strings.Contains(s.log(), "sleep 360") {
			t.Errorf("%s: exit %d:\n%s\n%s", changed, code, out, s.log())
		}
	}
}

// Without permissions in the definitions nothing is asked, waited for or said,
// but that the stack has some.
func TestBootstrapCheckWithoutPermissions(t *testing.T) {
	s := checkBootstrap(t, nil)
	s.setStack(permittedStack(t, nil, time.Now().UTC().Format("2006-01-02T15:04:05.000000+00:00")))
	for _, job := range []string{"plan", "apply"} {
		code, out := s.run("check-bootstrap.sh", "dev", job)
		if code != 0 || strings.Contains(out, "::") || strings.Contains(s.log(), "accessanalyzer") {
			t.Errorf("%s: exit %d:\n%s\n%s", job, code, out, s.log())
		}
	}
	s.setStack(permittedStack(t, []string{idA}, ""))
	if code, out := s.run("check-bootstrap.sh", "dev", "apply"); code != 0 || !strings.Contains(out, "::notice::") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func TestBootstrapCheckValidatesThePolicy(t *testing.T) {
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
		if err := os.WriteFile(filepath.Join(s.bin, "aws"), []byte(strings.Replace(fakeAWS, "case \"$*\" in\n", "case \"$*\" in\n*accessanalyzer*) "+c.answer+" ;;\n", 1)), 0o755); err != nil {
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
	const refused = "Error: creating SQS Queue (x): api error AccessDenied: User: u is not authorized to perform: sqs:createqueue on resource: arn:aws:sqs:r:1:x because no identity-based policy allows the sqs:createqueue action\n\n  with module.%s.aws_sqs_queue.this,\n"
	const stage = "Error: creating API Gateway v2 Stage: api error AccessDeniedException: User: u is not authorized to perform: apigateway:POST on resource: arn:aws:apigateway:r::/apis/abc/stages with an explicit deny in an identity-based policy\n\n  with module.jobs.aws_apigatewayv2_stage.this,\n"
	for name, c := range map[string]struct {
		text, command string
		want, not     string
	}{
		"a raw module":    {strings.Replace(refused, "%s", "jobs", 1), "apply", "The deploy role may not do sqs:createqueue here. If the module needs it, add it to permissions in the definition jobs", ""},
		"one of rdk's":    {strings.Replace(refused, "%s", "photos", 1), "apply", "(module.photos.aws_sqs_queue.this)\n", "permissions in the definition"},
		"in a plan":       {strings.Replace(refused, "%s", "jobs", 1), "plan", "The plan role may not do sqs:createqueue", "add it"},
		"a closed stage":  {stage, "apply", "Stages of an API are closed", "add it"},
		"what rdk denies": {strings.Replace(stage, "/stages", "/x", 1), "apply", "rdk denies the deploy role apigateway:POST", "add it"},
		"another error":   {"Error: no such thing\n\n  with module.jobs.x.y,\n", "apply", "no such thing (module.jobs.x.y)\n", " -- "},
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

func TestEnvironmentsJSONListsThePermissions(t *testing.T) {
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
