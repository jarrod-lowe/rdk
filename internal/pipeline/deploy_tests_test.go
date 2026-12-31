package pipeline

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// testsRepo is a repository with these definitions of tests, whose go answers for each what
// FAKE_TESTS/<name> has, and exits with what FAKE_TESTS/<name>.status has.
func testsRepo(t *testing.T, definitions ...string) *sandbox {
	t.Helper()
	spec := sample()
	spec.DeployTests = definitions
	s := newSandbox(t, spec)
	for name, body := range map[string]string{
		"go": `#!/bin/sh
echo "go $* in $(pwd)" >> "$CALLS"
for last; do :; done
name=${last#./deploy-tests/}
name=${name%/...}
env | grep -E '^(RDK_|AWS_|ACTIONS_)' | sort > "$FAKE_TESTS/$name.env"
cat "$FAKE_TESTS/$name"
exit "$(cat "$FAKE_TESTS/$name.status" 2>/dev/null || echo 0)"
`,
		"aws": `#!/bin/sh
echo "aws $*" >> "$CALLS"
case "$*" in
*get-caller-identity*) [ -n "$FAKE_LOGIN" ] || { echo "Unable to locate credentials" >&2; exit 253; }; echo "$FAKE_LOGIN" ;;
*"s3 cp"*) [ -f "$FAKE_STATE" ] || { echo "fatal error: 404" >&2; exit 1; }; cat "$FAKE_STATE" ;;
*assume-role-with-web-identity*)
  for a in "$@"; do case "$a" in file://*) cat "${a#file://}" > "$CALLS.token" ;; esac; done
  echo x >> "$CALLS.tries"
  if [ "$(wc -l < "$CALLS.tries")" -le "${FAKE_REFUSALS:-0}" ]; then echo "An error occurred (AccessDenied) when calling the operation: Not authorized" >&2; exit 254; fi
  echo '{"Credentials": {"AccessKeyId": "ASIAFAKE", "SecretAccessKey": "fake-secret", "SessionToken": "fake-session"}}' ;;
esac
`,
		"curl": `#!/bin/sh
echo "curl $*" >> "$CALLS"
cat > "$CALLS.curl"
[ -z "$FAKE_NO_TOKEN" ] || { echo "curl: (22) 403" >&2; exit 22; }
echo '{"value": "the.jobs.token"}'
`,
		"sleep": "#!/bin/sh\necho \"sleep $*\" >> \"$CALLS\"\n",
	} {
		if err := testfile.Write(filepath.Join(s.bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s.set("FAKE_TESTS="+filepath.Join(s.repo, "fake"), "AWS_PROFILE=", "RDK_ENVIRONMENT=")
	for _, d := range definitions {
		s.write("deploy-tests/"+d+"/a_test.go", "package x\n")
		s.answers(d, 0, passes("TestA"))
	}
	return s
}

func (s *sandbox) answers(definition string, status int, events string) {
	s.write("fake/"+definition, events)
	s.write("fake/"+definition+".status", string(rune('0'+status)))
}

func event(action, test, output string) string {
	b, _ := json.Marshal(map[string]string{"Action": action, "Package": "p", "Test": test, "Output": output})
	return string(b) + "\n"
}

func passes(test string) string {
	return event("run", test, "") + event("output", test, "=== RUN "+test+"\n") + event("pass", test, "") + event("output", "", "ok p\n") + event("pass", "", "")
}

const account = "111111111111"

// addresses is what terraform says of these definitions.
func addresses(definitions ...string) string {
	out := map[string]any{}
	for _, d := range definitions {
		out[d] = map[string]any{"role_arn": "arn:aws:iam::" + account + ":role/rdk/acme/dev/acme-dev-" + d, "values": map[string]string{"RDK_API_CORE_URL": "https://" + d + ".example.com"}}
	}
	b, _ := json.Marshal(out)
	return string(b)
}

// inPipeline makes the sandbox a job of GitHub's with the file that the deployment saved.
func (s *sandbox) inPipeline(outputs string) []string {
	s.set("GITHUB_ACTIONS=true", "ACTIONS_ID_TOKEN_REQUEST_URL=https://token.example.com/?v=1", "ACTIONS_ID_TOKEN_REQUEST_TOKEN=the-request-secret")
	return []string{"--outputs", s.write("outputs.json", outputs)}
}

func TestDeployTestsInThePipeline(t *testing.T) {
	t.Parallel()
	s := testsRepo(t, "smoke", "writes")
	s.set("FAKE_REFUSALS=2")
	args := append([]string{"dev"}, s.inPipeline(addresses("smoke", "writes"))...)
	code, out := s.run("deploy-tests.sh", args...)
	if code != 0 {
		t.Fatalf("%d\n%s", code, out)
	}
	mustContain(t, "output", out, "=== RUN TestA", "the tests smoke passed in dev: TestA", "the tests writes passed in dev",
		"::add-mask::the.jobs.token\n", "::add-mask::fake-secret\n", "::add-mask::fake-session\n", "::stop-commands::")
	calls := s.log()
	mustContain(t, "calls", calls,
		"go test -json -count=1 -timeout=13m ./deploy-tests/smoke/... in "+s.repo,
		"--role-arn arn:aws:iam::111111111111:role/rdk/acme/dev/acme-dev-smoke --role-session-name rdk-deploy-tests",
		"--role-arn arn:aws:iam::111111111111:role/rdk/acme/dev/acme-dev-writes",
		"https://token.example.com/?v=1&audience=sts.amazonaws.com")
	if n := strings.Count(calls, "sleep 15"); n != 2 {
		t.Errorf("AWS refused the role twice, and it was asked again %d times", n)
	}
	// No secret is an argument, which every process of the machine can see.
	mustNotContain(t, "calls", calls, "the-request-secret", "the.jobs.token", "get-caller-identity", "s3 cp")
	mustContain(t, "curl's input", s.file(s.calls+".curl"), "Authorization: bearer the-request-secret")
	if got := s.file(s.calls + ".token"); got != "the.jobs.token" {
		t.Errorf("AWS got the token %q", got)
	}
	env := s.file(filepath.Join(s.repo, "fake", "smoke.env"))
	mustContain(t, "the tests' environment", env, "RDK_DEPLOY_TESTS=yes\n", "RDK_ENVIRONMENT=dev\n", "RDK_ENVIRONMENT_TYPE=dev\n",
		"RDK_API_CORE_URL=https://smoke.example.com\n", "AWS_ACCESS_KEY_ID=ASIAFAKE\n", "AWS_SESSION_TOKEN=fake-session\n", "AWS_REGION=ap-southeast-2\n")
	mustNotContain(t, "the tests' environment", env, "ACTIONS_ID_TOKEN")
	mustContain(t, "the other tests' environment", s.file(filepath.Join(s.repo, "fake", "writes.env")), "RDK_API_CORE_URL=https://writes.example.com\n")
	if left, _ := filepath.Glob(filepath.Join(s.tmp, "rdk-deploy-tests.*")); len(left) > 0 {
		t.Errorf("it left %v", left)
	}
}

func TestTheTestsGetTheirLogins(t *testing.T) {
	t.Parallel()
	const login = `{"client_id":"abc","login_url":"https://demo.example.com","pool_id":"ap-southeast-2_a"}`
	quoted, _ := json.Marshal(login)
	s := testsRepo(t, "smoke")
	outputs := strings.Replace(addresses("smoke"), `"RDK_API_CORE_URL"`, `"RDK_API_PEOPLE_TEST_LOGIN_TESTER":`+string(quoted)+`,"RDK_API_PEOPLE_TEST_LOGIN_OTHER":"off","RDK_API_CORE_URL"`, 1)
	if code, out := s.run("deploy-tests.sh", append([]string{"dev"}, s.inPipeline(outputs)...)...); code != 0 {
		t.Fatalf("%d\n%s", code, out)
	}
	mustContain(t, "the tests' environment", s.file(filepath.Join(s.repo, "fake", "smoke.env")), "RDK_API_PEOPLE_TEST_LOGIN_TESTER="+login+"\n", "RDK_API_PEOPLE_TEST_LOGIN_OTHER=off\n")
}

func TestWhatFailsTheTestsOfADeployment(t *testing.T) {
	t.Parallel()
	skips := event("run", "TestA", "") + event("skip", "TestA", "") + event("pass", "", "")
	fails := event("output", "TestB", "::error::from an answer\n") + event("fail", "TestB/inner", "") + event("fail", "TestB", "") + event("fail", "", "")
	for name, tt := range map[string]struct {
		environment, events string
		status, want        int
		says                string
	}{
		"a test fails":           {"dev", passes("TestA") + fails, 1, 1, "found something wrong in dev: TestB. The log"},
		"no tests":               {"dev", event("output", "", "no test files\n") + event("skip", "", ""), 0, 1, "there are no tests in deploy-tests/smoke"},
		"no tests in production": {"prod", event("skip", "", ""), 0, 1, "there are no tests"},
		"all are skipped":        {"stage", skips, 0, 1, "every test in deploy-tests/smoke was skipped"},
		"so in production":       {"prod", skips, 0, 0, "which is allowed in production: TestA"},
		"some are skipped":       {"dev", skips + passes("TestC"), 0, 0, "passed in dev: TestC. Skipped: TestA"},
		"a part is skipped":      {"dev", event("skip", "TestA/x", "") + passes("TestA"), 0, 0, "passed in dev: TestA\n"},
		"it does not compile":    {"dev", "calls_test.go:3: undefined: smoke.X\n" + event("fail", "", ""), 1, 1, "did not run to their end"},
		"go stops":               {"dev", passes("TestA") + "signal: killed\n1\n", 2, 1, "did not run to their end"},
	} {
		t.Run(name, func(t *testing.T) {
			s := testsRepo(t, "after", "smoke")
			s.answers("smoke", tt.status, tt.events)
			given := addresses("after", "smoke")
			if tt.environment == "prod" {
				given = strings.ReplaceAll(given, account, "222222222222")
			}
			code, out := s.run("deploy-tests.sh", append([]string{tt.environment}, s.inPipeline(given)...)...)
			if code != tt.want {
				t.Errorf("exit code %d, want %d", code, tt.want)
			}
			mustContain(t, "output", out, tt.says, "the tests after passed")
			if tt.want != 0 {
				mustContain(t, "output", out, "::error::", "these tests of "+tt.environment+" failed: smoke\n")
			}
			// GitHub obeys nothing of what a test prints.
			if at := strings.Index(out, "::error::from an answer"); at > 0 {
				before := out[:at]
				if strings.Count(before, "::stop-commands::") != 2 {
					t.Errorf("a test can give GitHub commands:\n%s", out)
				}
			}
		})
	}
}

func TestDeployTestsNeedWhatWasDeployed(t *testing.T) {
	t.Parallel()
	for name, outputs := range map[string]string{
		"nothing for one":    addresses("other"),
		"no address":         strings.Replace(addresses("smoke"), `"RDK_API_CORE_URL":"https://smoke.example.com"`, "", 1),
		"an empty address":   strings.Replace(addresses("smoke"), "https://smoke.example.com", "", 1),
		"another variable":   strings.Replace(addresses("smoke"), "RDK_API_CORE_URL", "AWS_ENDPOINT_URL", 1),
		"two lines":          strings.Replace(addresses("smoke"), "smoke.example.com", `x\nPATH=y`, 1),
		"no address at all":  strings.Replace(addresses("smoke"), "https://smoke.example.com", "smoke.example.com", 1),
		"a login's secret":   strings.Replace(addresses("smoke"), `"https://smoke.example.com"`, `"{\"client_id\":\"a\",\"client_secret\":\"b\",\"login_url\":\"https://l\",\"pool_id\":\"r_a\"}"`, 1),
		"half a login":       strings.Replace(addresses("smoke"), `"https://smoke.example.com"`, `"{\"client_id\":\"a\",\"login_url\":\"\",\"pool_id\":\"r_a\"}"`, 1),
		"another account":    strings.Replace(addresses("smoke"), account, "999999999999", 1),
		"not JSON":           "Warning: no outputs",
		"nothing":            "",
		"an empty line":      "\n",
		"not from terraform": "[]",
	} {
		t.Run(name, func(t *testing.T) {
			s := testsRepo(t, "smoke")
			code, out := s.run("deploy-tests.sh", append([]string{"dev"}, s.inPipeline(outputs)...)...)
			if code == 0 {
				t.Error("it passed")
			}
			mustContain(t, "output", out, "::error::")
			mustNotContain(t, "calls", s.log(), "go test", "assume-role")
			if strings.TrimSpace(outputs) == "" {
				mustContain(t, "output", out, "what Terraform gave for the tests of dev is not JSON")
			}
		})
	}
	t.Run("no directory", func(t *testing.T) {
		s := testsRepo(t, "smoke")
		s.replaceInEnvironments(`"smoke"`, `"smoke","gone"`)
		code, out := s.run("deploy-tests.sh", append([]string{"dev"}, s.inPipeline(addresses("smoke", "gone"))...)...)
		if code == 0 {
			t.Error("it passed")
		}
		mustContain(t, "output", out, "there is no directory deploy-tests/gone", "failed: gone\n")
	})
	t.Run("no role", func(t *testing.T) {
		s := testsRepo(t, "smoke")
		s.set("FAKE_REFUSALS=99")
		code, out := s.run("deploy-tests.sh", append([]string{"dev"}, s.inPipeline(addresses("smoke"))...)...)
		if code == 0 || strings.Count(s.log(), "sleep 15") != 8 {
			t.Errorf("%d\n%s", code, s.log())
		}
		mustContain(t, "output", out, "rdk-tests-dev", "AccessDenied")
		mustNotContain(t, "calls", s.log(), "go test")
	})
	t.Run("no token", func(t *testing.T) {
		s := testsRepo(t, "smoke")
		s.set("FAKE_NO_TOKEN=yes")
		code, out := s.run("deploy-tests.sh", append([]string{"dev"}, s.inPipeline(addresses("smoke"))...)...)
		if code == 0 {
			t.Error("it passed")
		}
		mustContain(t, "output", out, "could not get the job's token from GitHub")
		mustNotContain(t, "calls", s.log(), "go test", "assume-role")
	})
}

func TestDeployTestsOnALaptop(t *testing.T) {
	t.Parallel()
	laptop := func(t *testing.T) *sandbox {
		s := testsRepo(t, "smoke")
		state := s.write("state.json", `{"version": 4, "outputs": {"rdk_deploy_tests": {"value": `+addresses("smoke")+`, "type": "dynamic"}, "other": {"value": "hidden"}}}`)
		s.set("FAKE_STATE="+state, "FAKE_LOGIN="+account, "GITHUB_SERVER_URL=", "GITHUB_REPOSITORY=", "GITHUB_REPOSITORY_ID=", "GITHUB_REPOSITORY_OWNER_ID=", "RUNNER_TEMP=", "TMPDIR="+s.tmp, "AWS_REGION=us-east-1")
		return s
	}
	t.Run("it passes", func(t *testing.T) {
		s := laptop(t)
		if code, out := s.run("deploy-tests.sh", "dev"); code != 0 {
			t.Fatalf("%d\n%s", code, out)
		} else {
			mustNotContain(t, "output", out, "::")
			mustContain(t, "output", out, "the tests smoke passed in dev: TestA")
		}
		mustContain(t, "calls", s.log(), "aws s3 cp s3://"+sampleDeployment().Environments["dev"].StateBucket+"/acme/dev/terraform.tfstate - --region ap-southeast-2")
		mustNotContain(t, "calls", s.log(), "assume-role", "curl", "terraform ")
		mustNotContain(t, "the tests' environment", s.file(filepath.Join(s.repo, "fake", "smoke.env")), "ASIAFAKE", "fake-se")
		// An API's own name does not say which Region to sign for, and the person's own can be another.
		mustContain(t, "the tests' environment", s.file(filepath.Join(s.repo, "fake", "smoke.env")), "AWS_REGION=ap-southeast-2\n")
	})
	t.Run("with a file", func(t *testing.T) {
		s := laptop(t)
		if code, out := s.run("deploy-tests.sh", "dev", "--outputs", s.write("o.json", addresses("smoke"))); code != 0 {
			t.Fatalf("%d\n%s", code, out)
		}
		mustNotContain(t, "calls", s.log(), "aws")
	})
	for name, tt := range map[string]struct {
		set  string
		args []string
		says string
	}{
		"no login":            {"FAKE_LOGIN=", []string{"dev"}, "no AWS login that works"},
		"another account":     {"FAKE_LOGIN=222222222222", []string{"dev"}, "your AWS login is for another account"},
		"never deployed":      {"FAKE_STATE=/nowhere", []string{"dev"}, "could not read the state"},
		"no such environment": {"X=", []string{"qa"}, "environment qa is not in"},
		"no environment":      {"X=", nil, "usage:"},
		"two environments":    {"X=", []string{"dev", "stage"}, "usage:"},
		"an unknown option":   {"X=", []string{"dev", "--all"}, "usage:"},
		"no file":             {"X=", []string{"dev", "--outputs", "/nowhere"}, "there is no file /nowhere"},
		"no such deployment":  {"X=", []string{"dev", "--deployment", "github.com/a/b"}, "there is no deployment github.com/a/b"},
	} {
		t.Run(name, func(t *testing.T) {
			s := laptop(t)
			s.set(tt.set)
			code, out := s.run("deploy-tests.sh", tt.args...)
			if code == 0 {
				t.Error("it passed")
			}
			mustContain(t, "output", out, "error: ", tt.says)
			mustNotContain(t, "output", out, "::error")
			mustNotContain(t, "calls", s.log(), "go test")
		})
	}
	t.Run("two deployments", func(t *testing.T) {
		s := laptop(t)
		s.setDeployment("github.com/other/copy", sampleDeployment())
		code, out := s.run("deploy-tests.sh", "dev")
		if code == 0 {
			t.Error("it chose one")
		}
		mustContain(t, "output", out, "--deployment", "github.com/Acme-Org/acme, github.com/other/copy")
		if code, out := s.run("deploy-tests.sh", "dev", "--deployment", "github.com/Acme-Org/acme"); code != 0 {
			t.Errorf("%d\n%s", code, out)
		}
	})
	t.Run("no definitions", func(t *testing.T) {
		s := newSandbox(t, sample())
		if code, out := s.run("deploy-tests.sh", "dev"); code == 0 || !strings.Contains(out, "no definition of the kind deploy-tests") {
			t.Errorf("%d\n%s", code, out)
		}
	})
}

// The deployment saves what the tests need, and only if there are any.
func TestApplySavesWhatTheTestsNeed(t *testing.T) {
	t.Parallel()
	s := testsRepo(t, "smoke")
	if err := testfile.Write(filepath.Join(s.bin, "terraform"), []byte(strings.Replace(fakeTerraform, "case \"$1\" in\n", "case \"$1\" in\noutput) echo '{\"smoke\": 1}' ;;\n", 1)), 0o755); err != nil {
		t.Fatal(err)
	}
	if code, out := s.run("apply.sh", "dev"); code != 0 {
		t.Fatalf("%d\n%s", code, out)
	}
	mustContain(t, "calls", s.log(), "terraform output -no-color -json rdk_deploy_tests\n")
	file := filepath.Join(s.tmp, "rdk-deploy-tests", "outputs.json")
	mustContain(t, "step outputs", s.outputs(), "deploy_tests="+file+"\n")
	if got := s.file(file); got != "{\"smoke\": 1}\n" {
		t.Errorf("saved %q", got)
	}
	if code, out := s.run("matrices.sh"); code != 0 {
		t.Fatalf("%d\n%s", code, out)
	}
	mustContain(t, "step outputs", s.outputs(), "deploy_tests=[\"smoke\"]\n")

	s = newSandbox(t, sample())
	if code, out := s.run("apply.sh", "dev"); code != 0 {
		t.Fatalf("%d\n%s", code, out)
	}
	mustNotContain(t, "calls", s.log(), "terraform output")
	mustNotContain(t, "step outputs", s.outputs(), "deploy_tests")
}
