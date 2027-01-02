package pipeline

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeRollout is an aws with the names of functions in files: $FAKE_FN/<function>.<live|canary> has what the query of
// the name gives. alarms has the alarms with their states, and alarms.<n> takes its place from the nth look on. It refuses
// what has $FAKE_REFUSED in it, and after $FAKE_REFUSALS times no more. state is Terraform's, and stage.<API> an API's variables.
// answer.<function>.<n> is what its nth run of the tests gives, if that does not pass. Each run takes $FAKE_TESTS seconds.
const fakeRollout = `#!/bin/bash
echo "aws $*" >> "$CALLS"
echo "$AWS_ACCESS_KEY_ID $2" >> "$FAKE_FN/logins"
refuse() { echo "An error occurred ($1) when calling the operation: no" >&2; exit 254; }
if [ -n "$FAKE_REFUSED" ] && [[ "$*" == *"$FAKE_REFUSED"* ]]; then
  echo x >> "$FAKE_FN/refusals"
  [ "$(wc -l < "$FAKE_FN/refusals")" -gt "${FAKE_REFUSALS:-1000}" ] || refuse AccessDeniedException
fi
last= weights={}
for a in "$@"; do
  case "$last" in
  --function-name) fn=$a ;; --name) name=$a ;; --function-version) version=$a ;;
  --routing-config) weights=$(jq -c .AdditionalVersionWeights <<< "$a") ;;
  --api-id) api=$a ;; --stage-variables) variables=$a ;;
  esac
  last=$a
done
case "$2" in
get-caller-identity) echo "$FAKE_LOGIN" ;;
get-alias)
  [ -e "$FAKE_FN/$fn.$name" ] || refuse ResourceNotFoundException
  case "$*" in *"--query FunctionVersion "*) jq .version "$FAKE_FN/$fn.$name" ;; *) cat "$FAKE_FN/$fn.$name" ;; esac ;;
publish-version) jq .version "$FAKE_FN/$fn.canary" ;;
list-aliases) echo '[]' ;;
list-versions-by-function) echo '["$LATEST", "1", "2", "3", "4", "5"]' ;;
delete-function) ;;
assume-role-with-web-identity)
  n=$(grep -c assume-role-with-web-identity "$CALLS")
  printf '{"Credentials": {"AccessKeyId": "id-%s", "SecretAccessKey": "secret-%s", "SessionToken": "session-%s"}}' "$n" "$n" "$n" ;;
update-alias)
  [ "$name" = live ] || refuse NotThis
  printf '{"version": "%s", "others": %s}' "$version" "$weights" > "$FAKE_FN/$fn.live"
  echo "$fn is $version $weights" >> "$FAKE_FN/moves" ;;
get-function-configuration) echo '"2027-01-'"${#fn}"'T01:02:03.000+0000"' ;;
describe-alarms)
  [[ " $* " != *" CompositeAlarm "* ]] || refuse AccessDenied # as AWS does to a role that may read one project's alarms only
  echo x >> "$FAKE_FN/looks"
  n=$(wc -l < "$FAKE_FN/looks")
  [ ! -e "$FAKE_FN/alarms.$((n))" ] || cp "$FAKE_FN/alarms.$((n))" "$FAKE_FN/alarms"
  while read -r alarm state; do
    [[ " $* " != *" $alarm "* ]] || printf '{"name": "%s", "state": "%s"}\n' "$alarm" "$state"
  done < "$FAKE_FN/alarms" | jq -s . ;;
invoke)
  echo x >> "$FAKE_FN/runs.$fn"
  answer="$FAKE_FN/answer.$fn.$(wc -l < "$FAKE_FN/runs.$fn" | tr -d ' ')"
  [ -z "$FAKE_TESTS" ] || /bin/sleep "$FAKE_TESTS"
  if [ -e "$answer" ]; then cat "$answer" > "$last"; echo '{"failed": "Unhandled"}'; else echo null > "$last"; echo '{"failed": null}'; fi ;;
cp) cat "$FAKE_FN/state" 2>/dev/null || { echo 'fatal error: An error occurred (404) when calling the HeadObject operation: Key does not exist' >&2; exit 1; } ;;
get-stage) cat "$FAKE_FN/stage.$api" 2>/dev/null || refuse NotFoundException ;;
update-stage) printf '%s' "$variables" > "$FAKE_FN/stage.$api" ;;
*) refuse InvalidAction ;;
esac
`

const noSleep = "#!/bin/sh\necho \"sleep $*\" >> \"$CALLS\"\n"

// careful is a rollout of three steps, whose waits are 20 seconds twice, 1 minute, and 1 minute and a half.
func careful() *Rollout {
	return &Rollout{Name: "careful", Strategy: "canary", AlarmsAlreadyOn: "ignore", Steps: []RolloutStep{{0, 2, 20}, {10, 1, 60}, {50, 1, 90}}}
}

// rolloutRepo is a repository with three functions: api changed, worker did too, and quiet did not.
func rolloutRepo(t *testing.T, rollout *Rollout) *sandbox {
	t.Helper()
	spec := sample()
	spec.Functions = []string{"api", "quiet", "worker"}
	for i := range spec.Environments {
		spec.Environments[i].VersionsKept, spec.Environments[i].Rollout = 3, rollout
	}
	s := newSandbox(t, spec)
	s.fake("aws", fakeRollout)
	s.fake("sleep", noSleep)
	s.write("rdk-managed/terraform/environments/dev.tfvars.json", `{"names": {"api": {"name": "acme-dev-api", "errors_alarm_name": "acme-dev-api-errors"}, "quiet": {"name": "acme-dev-quiet"},
"worker": {"name": "acme-dev-worker", "relay_names": {"alarm": "acme-dev-worker-relay"}, "alarm_names": ["acme-dev-worker-behind"], "log_group_name": "/acme/dev/worker"}}}`)
	s.write("rdk-managed/terraform/main.tf.json", `{"module": {"api": {"source": "./modules/lambda"}}}`)
	for file, text := range map[string]string{"api.live": "3", "api.canary": "4", "worker.live": "7", "worker.canary": "9", "quiet.live": "1", "quiet.canary": "1"} {
		s.write("fn/acme-dev-"+file, `{"version": "`+text+`", "others": null}`)
	}
	s.write("fn/alarms", "acme-dev-api-errors OK\nacme-dev-worker-relay INSUFFICIENT_DATA\nacme-dev-worker-behind OK\nacme-dev-other ALARM\n")
	s.set("FAKE_FN="+filepath.Join(s.repo, "fn"), "FAKE_REFUSED=", "FAKE_LOGIN="+account, "GITHUB_ACTIONS=true", "GITHUB_REF_NAME=main", "GITHUB_STEP_SUMMARY="+filepath.Join(s.tmp, "summary"))
	return s
}

// testedRepo is that repository with two definitions of tests for new versions, and a role that may start each.
func testedRepo(t *testing.T, rollout *Rollout) *sandbox {
	t.Helper()
	s := rolloutRepo(t, rollout)
	const environments = "rdk-managed/pipeline/environments.json"
	s.write(environments, strings.Replace(s.file(filepath.Join(s.repo, environments)), `"functions": [`, `"canary_tests": ["health", "login"], "functions": [`, 1))
	const values = "rdk-managed/terraform/environments/dev.tfvars.json"
	tests := func(name string) string {
		return `"` + name + `": {"name": "acme-dev-` + name + `", "canary_name": "acme-dev-` + name + `-canary", "canary_starter_name": "acme-dev-` + name + `-starter", "canary_log_group_name": "/acme/dev/` + name + `-canary"}, `
	}
	s.write(values, strings.Replace(s.file(filepath.Join(s.repo, values)), `{"names": {`, `{"names": {`+tests("health")+tests("login"), 1))
	s.fake("curl", "#!/bin/sh\ncat >/dev/null\necho '{\"value\": \"token\"}'\n")
	s.set("AWS_ACCESS_KEY_ID=deploy", "ACTIONS_ID_TOKEN_REQUEST_URL=https://github.invalid/?a=b", "ACTIONS_ID_TOKEN_REQUEST_TOKEN=t", "GITHUB_SHA=abc123")
	return s
}

// moves is where live of a function was, one move after the other.
func (s *sandbox) moves(function string) string {
	var out []string
	for line := range strings.Lines(s.file(filepath.Join(s.repo, "fn", "moves"))) {
		if move, ok := strings.CutPrefix(strings.TrimSpace(line), "acme-dev-"+function+" is "); ok {
			out = append(out, move)
		}
	}
	return strings.Join(out, "; ")
}

func (s *sandbox) live(function string) string {
	return s.file(filepath.Join(s.repo, "fn", "acme-dev-"+function+".live"))
}

func (s *sandbox) slept() string {
	return strings.Join(regexp.MustCompile(`(?m)^sleep (\d+)$`).FindAllString(s.log(), -1), ", ")
}

// wentBack checks that callers get the old code only, that the script failed, and that it says why.
func (s *sandbox) wentBack(what string, code int, out, why string) {
	s.t.Helper()
	if code == 0 || s.live("api") != `{"version": "3", "others": {}}` || s.live("worker") != `{"version": "7", "others": {}}` {
		s.t.Errorf("%s: %d, %s, %s\n%s", what, code, s.live("api"), s.live("worker"), out)
	}
	mustContain(s.t, what, out, "::error::"+why, "acme-dev-api (old 3, new 4), acme-dev-worker (old 7, new 9)", "main is not what runs", "Web apps are not published")
}

// cancelled runs a script for dev, and sends it a signal once a rollout waits.
func (s *sandbox) cancelled(script string, signal syscall.Signal) (int, string) {
	s.t.Helper()
	cmd := exec.Command("bash", filepath.Join(s.repo, "rdk-managed", "pipeline", script), "dev")
	cmd.Env = append(os.Environ(), s.env...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	for range 400 {
		if strings.Contains(s.log(), "sleep ") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	sent := time.Now()
	_ = cmd.Process.Signal(signal)
	_ = cmd.Wait()
	if took := time.Since(sent); took > 15*time.Second {
		s.t.Errorf("%v: it took %v", signal, took)
	}
	return cmd.ProcessState.ExitCode(), out.String()
}

func TestARolloutThatGoesWell(t *testing.T) {
	t.Parallel()
	s := rolloutRepo(t, careful())
	code, out := s.run("canary.sh", "dev")
	if code != 0 {
		t.Fatalf("%d\n%s", code, out)
	}
	// 0% moves nothing, and each move leaves the old version as the one that live names, until the last.
	if got, want := s.moves("api"), `3 {"4":0.10}; 3 {"4":0.50}; 4 {}`; got != want {
		t.Errorf("api: %s, want %s", got, want)
	}
	if got, want := s.moves("worker"), `7 {"9":0.10}; 7 {"9":0.50}; 9 {}`; got != want {
		t.Errorf("worker: %s, want %s", got, want)
	}
	if s.moves("quiet") != "" {
		t.Errorf("what did not change is moved: %s", s.moves("quiet"))
	}
	if got, want := s.slept(), "sleep 20, sleep 20, sleep 60, sleep 60, sleep 30"; got != want {
		t.Errorf("waits: %s, want %s", got, want)
	}
	// Before the first step, after each wait, and in a long one. By their names, and no other project's.
	if got := strings.Count(s.log(), "describe-alarms --alarm-types MetricAlarm --alarm-names acme-dev-api-errors acme-dev-worker-behind acme-dev-worker-relay --query "); got != 6 || strings.Count(s.log(), "describe-alarms") != 6 {
		t.Errorf("%d looks at the alarms\n%s", got, s.log())
	}
	mustContain(t, "output", out, "the rollout careful begins in dev: acme-dev-api (old 3, new 4), acme-dev-worker (old 7, new 9)", "::warning::no tests call the new versions in dev, so only alarms can stop this rollout: it looks at 3.",
		"step 1: 0% of the calls", "step 2: 10% of the calls", "step 3: 50% of the calls", "every call goes to the new versions")
	if strings.Count(out, "::") != 2 {
		t.Errorf("it says something else to GitHub\n%s", out)
	}
	mustContain(t, "the run's summary", s.file(filepath.Join(s.tmp, "summary")), "### New code in `dev`", " UTC: step 2: 10% of the calls go to the new versions\n", " UTC: every call goes to the new versions\n")
	for line := range strings.Lines(s.log()) {
		if strings.Contains(line, "aws lambda") && !strings.Contains(line, "--query ") || strings.Contains(line, "invoke") {
			t.Errorf("this shows a function's variables, or calls it: %s", line)
		}
	}

	if code, out := s.run("canary.sh", "dev"); code != 0 || out != "callers of every function in dev get its newest version already\n" {
		t.Errorf("again: %d\n%s", code, out)
	}
}

// The tests run as often as each step says, before its waits, and each time with the login of their own role.
func TestARolloutWithTests(t *testing.T) {
	t.Parallel()
	s := testedRepo(t, careful())
	code, out := s.run("canary.sh", "dev")
	if code != 0 || s.live("api") != `{"version": "4", "others": {}}` || strings.Contains(out, "::warning::") {
		t.Fatalf("%d, %s\n%s", code, s.live("api"), out)
	}
	for _, name := range []string{"health", "login"} {
		if got := strings.Count(s.log(), "aws lambda invoke --function-name acme-dev-"+name+`-canary --payload {"commit":"abc123","new_versions":{"acme-dev-api":"4","acme-dev-worker":"9"}} --cli-binary-format raw-in-base64-out --cli-read-timeout 660 `); got != 4 {
			t.Errorf("%s ran %d times\n%s", name, got, s.log())
		}
		if got := strings.Count(s.log(), "assume-role-with-web-identity --role-arn arn:aws:iam::"+account+":role/rdk/acme/dev/acme-dev-"+name+"-starter --role-session-name rdk-canary-tests "); got != 4 {
			t.Errorf("%d logins for %s\n%s", got, name, s.log())
		}
	}
	// Nothing else has that login, and the tests have no other.
	for line := range strings.Lines(s.file(filepath.Join(s.repo, "fn", "logins"))) {
		if login, what, _ := strings.Cut(strings.TrimSpace(line), " "); (what == "invoke") == (login == "deploy") {
			t.Errorf("the wrong login: %s", line)
		}
	}
	mustContain(t, "output", out, "these tests run on the new versions: health, login. It looks at 3 alarms", "UTC: the tests health passed on the new versions\n")
	mustContain(t, "the run's summary", s.file(filepath.Join(s.tmp, "summary")), "of the commit `abc123`", "UTC: the tests login passed on the new versions\n")
	if left, _ := filepath.Glob(filepath.Join(s.tmp, "rdk-rollout.*")); len(left) > 0 {
		t.Errorf("it leaves %v", left)
	}

	s = testedRepo(t, &Rollout{Name: "immediate", Strategy: "all_at_once"})
	if code, out := s.run("canary.sh", "dev"); code != 0 || strings.Contains(s.log(), "invoke") {
		t.Errorf("all at once: %d\n%s", code, out)
	}
	s = testedRepo(t, careful())
	s.write("fn/alarms", "")
	if code, out := s.run("canary.sh", "dev"); code != 0 || !strings.Contains(out, "::warning::there is no alarm in dev to look at, so only the tests can stop this rollout\n") {
		t.Errorf("no alarms: %d\n%s", code, out)
	}
	s = testedRepo(t, careful())
	s.write("rdk-managed/terraform/environments/dev.tfvars.json", `{"names": {"api": {"name": "a"}, "quiet": {"name": "b"}, "worker": {"name": "c"}, "health": {"name": "d"}}}`)
	if code, out := s.run("canary.sh", "dev"); code == 0 || !strings.Contains(out, "cannot read which tests are for new versions in dev") || s.log() != "" {
		t.Errorf("no names: %d\n%s", code, out)
	}
	s = testedRepo(t, careful())
	s.set("GITHUB_ACTIONS=", "GITHUB_STEP_SUMMARY=", "ACTIONS_ID_TOKEN_REQUEST_URL=")
	if code, out := s.run("canary.sh", "dev"); code != 0 || strings.Contains(out, "::") || strings.Contains(s.log(), "assume-role") || strings.Count(s.log(), " invoke ") != 8 {
		t.Errorf("on a laptop: %d\n%s\n%s", code, out, s.log())
	}
}

// One failure is no reason to go back, and two are. What the tests say can have anything in it.
func TestNewCodeThatFailsItsTests(t *testing.T) {
	t.Parallel()
	const bad = `{"errorMessage": "TestAsk: got 50%\n::error::x ##[warning]y [a](b) <img> ` + "`$(touch /tmp/rdk-no)`" + `", "errorType": "errorString"}`
	s := testedRepo(t, careful())
	s.write("fn/answer.acme-dev-health-canary.2", bad)
	code, out := s.run("canary.sh", "dev")
	if code != 0 || s.live("api") != `{"version": "4", "others": {}}` || strings.Count(s.log(), "invoke --function-name acme-dev-health-canary") != 5 || strings.Count(s.log(), "invoke --function-name acme-dev-login-canary") != 4 {
		t.Errorf("once: %d\n%s", code, out)
	}
	mustContain(t, "once", out, "UTC: the tests health did not pass on the new versions: TestAsk: got 50% ::error::x ## [warning]y", "the tests health run again at once")
	mustNotContain(t, "once", out, "\n::error::", "##[")
	mustContain(t, "the run's summary", s.file(filepath.Join(s.tmp, "summary")), `UTC: the tests health did not pass on the new versions: TestAsk\: got 50\% \:\:error\:\:x`, `\[a\]\(b\) \<img\> \`+"`"+`\$\(touch`)

	s = testedRepo(t, careful())
	s.write("fn/answer.acme-dev-login-canary.3", bad)
	s.write("fn/answer.acme-dev-login-canary.4", "not JSON\n")
	code, out = s.run("canary.sh", "dev")
	s.wentBack("twice", code, out, "New code is not right at 10%25 of the calls: the tests login did not pass, the last time: not JSON  (the log group /acme/dev/login-canary has all of it). ")
	if s.moves("api") != `3 {"4":0.10}; 3 {}` {
		t.Errorf("twice: %s", s.moves("api"))
	}

	// With no real calls yet nothing has moved.
	for name, tt := range map[string]struct{ refused, refusals, says string }{
		"no login": {"assume-role-with-web-identity", "1000", "AWS does not let this job use their role, acme-dev-health-starter. AWS says:"},
		"no start": {"lambda invoke", "1000", "the last time: "},
	} {
		s = testedRepo(t, careful())
		s.set("FAKE_REFUSED="+tt.refused, "FAKE_REFUSALS="+tt.refusals)
		if code, out := s.run("canary.sh", "dev"); code == 0 || s.moves("api") != "" || !strings.Contains(out, "::error::New code is not right at 0%25 of the calls: the tests health did not pass, "+tt.says) || !strings.Contains(out, "AccessDeniedException") {
			t.Errorf("%s: %d, %s\n%s", name, code, s.moves("api"), out)
		}
		// AWS may not know a new role everywhere yet, and that is no result of a test.
		s = testedRepo(t, careful())
		s.set("FAKE_REFUSED="+tt.refused, "FAKE_REFUSALS=3")
		if code, out := s.run("canary.sh", "dev"); code != 0 || strings.Contains(out, "did not pass") {
			t.Errorf("%s yet: %d\n%s", name, code, out)
		}
	}
}

// Tests can take minutes. A cancelled job, and the end of the rollout's time, do not wait for them.
func TestTestsThatTakeLong(t *testing.T) {
	t.Parallel()
	s := testedRepo(t, &Rollout{Name: "x", Strategy: "canary", AlarmsAlreadyOn: "ignore", Steps: []RolloutStep{{10, 1, 60}}})
	s.set("FAKE_TESTS=60")
	s.fake("sleep", "#!/bin/sh\necho \"sleep $*\" >> \"$CALLS\"\nexec /bin/sleep \"$@\"\n")
	code, out := s.cancelled("canary.sh", syscall.SIGTERM)
	s.wentBack("cancelled", code, out, "The job was cancelled, or its time was over.")

	const at = "rdk-managed/pipeline/canary.sh"
	for old, why := range map[string]string{"\nlimit=2700\n": "The rollout took more than 0 minutes.", "\nbetween_looks=60\n": "The alarm acme-dev-api-errors went off."} {
		s = testedRepo(t, &Rollout{Name: "x", Strategy: "canary", AlarmsAlreadyOn: "ignore", Steps: []RolloutStep{{10, 1, 60}}})
		s.set("FAKE_TESTS=60")
		s.write("fn/alarms.2", "acme-dev-api-errors ALARM\n")
		name, _, _ := strings.Cut(strings.TrimSpace(old), "=")
		s.write(at, strings.Replace(s.file(filepath.Join(s.repo, at)), old, "\n"+name+"=0\n", 1))
		began := time.Now()
		code, out := s.run("canary.sh", "dev")
		s.wentBack(name, code, out, why)
		if took := time.Since(began); took > 30*time.Second {
			t.Errorf("%s: it took %v", name, took)
		}
	}
}

func TestOtherRollouts(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		rollout      *Rollout
		moves, waits string
		looks        int
	}{
		"quick":           {&Rollout{Name: "quick", Strategy: "canary", AlarmsAlreadyOn: "ignore", Steps: []RolloutStep{{0, 1, 0}}}, "4 {}", "", 2},
		"all at once":     {&Rollout{Name: "immediate", Strategy: "all_at_once"}, "4 {}", "", 0},
		"watched for all": {&Rollout{Name: "x", Strategy: "canary", AlarmsAlreadyOn: "stop", Steps: []RolloutStep{{5, 1, 1}, {100, 2, 1}}}, `3 {"4":0.05}; 3 {"4":1.00}; 4 {}`, "sleep 1, sleep 1, sleep 1", 4},
	} {
		s := rolloutRepo(t, tt.rollout)
		code, out := s.run("canary.sh", "dev")
		if looks := strings.Count(s.log(), "describe-alarms"); code != 0 || s.moves("api") != tt.moves || s.slept() != tt.waits || looks != tt.looks {
			t.Errorf("%s: %d, %s, %s, %d looks\n%s", name, code, s.moves("api"), s.slept(), looks, out)
		}
	}
}

func TestARolloutThatGoesBack(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		look    int // from which the alarm is on
		refused string
		why     string
		moves   string
	}{
		"an alarm with no real calls yet": {2, "", "The alarm acme-dev-worker-relay went off.", ""},
		"an alarm at 10%":                 {4, "", "The alarm acme-dev-worker-relay went off.", `3 {"4":0.10}; 3 {}`},
		"an alarm at the end":             {6, "", "The alarm acme-dev-worker-relay went off.", `3 {"4":0.10}; 3 {"4":0.50}; 3 {}`},
		"alarms cannot be read":           {0, "describe-alarms", "AWS could not say whether an alarm is on.", ""},
		"a split is refused":              {0, `"9": 0.50`, "AWS did not let this give the new versions 50%25 of the calls.", `3 {"4":0.10}; 3 {"4":0.50}; 3 {}`},
		"the end is refused":              {0, "acme-dev-worker --name live --function-version 9", "AWS did not let this give the new versions every call.", `3 {"4":0.10}; 3 {"4":0.50}; 4 {}; 3 {}`},
	} {
		s := rolloutRepo(t, careful())
		if tt.look > 0 {
			s.write(fmt.Sprintf("fn/alarms.%d", tt.look), "acme-dev-api-errors INSUFFICIENT_DATA\nacme-dev-worker-relay ALARM\nacme-dev-worker-behind OK\n")
		}
		s.set("FAKE_REFUSED=" + tt.refused)
		if tt.moves == "" { // live was never moved, so it still is as AWS gave it
			for fn, version := range map[string]string{"api": "3", "worker": "7"} {
				s.write("fn/acme-dev-"+fn+".live", `{"version": "`+version+`", "others": {}}`)
			}
		}
		code, out := s.run("canary.sh", "dev")
		s.wentBack(name, code, out, tt.why)
		if s.moves("api") != tt.moves {
			t.Errorf("%s: %s, want %s", name, s.moves("api"), tt.moves)
		}
		// The longest name has the newest code, so that is when the last deployment went well.
		mustContain(t, name, out, "https://github.com/Acme-Org/acme/commits/main?since=2027-01-15T01:02:03Z")
	}
}

// An alarm that is on before the rollout does not count until it has been off. Or the policy says to stop.
func TestAlarmsThatAreOnAlready(t *testing.T) {
	t.Parallel()
	const on, off = "acme-dev-api-errors ALARM\nacme-dev-worker-relay OK\nacme-dev-worker-behind OK\n", "acme-dev-api-errors OK\nacme-dev-worker-relay OK\nacme-dev-worker-behind OK\n"
	s := rolloutRepo(t, careful())
	s.write("fn/alarms", on)
	code, out := s.run("canary.sh", "dev")
	if code != 0 || s.live("api") != `{"version": "4", "others": {}}` || !strings.Contains(out, "::warning::these alarms in dev are on already, so the rollout passes over them until they have been off: acme-dev-api-errors\n") {
		t.Errorf("ignore: %d\n%s", code, out)
	}

	s = rolloutRepo(t, careful())
	s.write("fn/alarms", on)
	s.write("fn/alarms.3", off)
	s.write("fn/alarms.5", on)
	code, out = s.run("canary.sh", "dev")
	s.wentBack("off, and on again", code, out, "The alarm acme-dev-api-errors went off.")

	stop := careful()
	stop.AlarmsAlreadyOn = "stop"
	s = rolloutRepo(t, stop)
	s.write("fn/alarms", on)
	if code, out := s.run("canary.sh", "dev"); code == 0 || s.moves("api") != "" || !strings.Contains(out, "These alarms were on before the rollout, and the policy says to stop then (alarms_already_on): acme-dev-api-errors. ") {
		t.Errorf("stop: %d, %s\n%s", code, s.moves("api"), out)
	}

	s = rolloutRepo(t, careful())
	s.write("fn/alarms", "")
	if code, out := s.run("canary.sh", "dev"); code != 0 || !strings.Contains(out, "::warning::no tests call the new versions in dev, and there is no alarm to look at") {
		t.Errorf("no alarms: %d\n%s", code, out)
	}
}

// The job's time and its cancellation both end a rollout with the old code.
func TestARolloutThatIsCutShort(t *testing.T) {
	t.Parallel()
	// Steps without a wait take time too: each looks at the alarms.
	for name, rollout := range map[string]*Rollout{
		"with waits":    careful(),
		"without waits": {Name: "x", Strategy: "canary", AlarmsAlreadyOn: "ignore", Steps: []RolloutStep{{10, 1, 0}}},
	} {
		s := rolloutRepo(t, rollout)
		const at = "rdk-managed/pipeline/canary.sh"
		script := s.file(filepath.Join(s.repo, at))
		if strings.Count(script, "\nlimit=2700\n") != 1 {
			t.Fatal("the limit is not 45 minutes")
		}
		s.write(at, strings.Replace(script, "\nlimit=2700\n", "\nlimit=0\n", 1))
		for fn, version := range map[string]string{"api": "3", "worker": "7"} {
			s.write("fn/acme-dev-"+fn+".live", `{"version": "`+version+`", "others": {}}`)
		}
		code, out := s.run("canary.sh", "dev")
		s.wentBack("too long, "+name, code, out, "The rollout took more than 0 minutes.")
	}

	// Both signals that GitHub sends, and as soon as they come: the wait is long.
	for _, signal := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		s := rolloutRepo(t, &Rollout{Name: "x", Strategy: "canary", AlarmsAlreadyOn: "ignore", Steps: []RolloutStep{{10, 1, 60}}})
		s.fake("sleep", "#!/bin/sh\necho \"sleep $*\" >> \"$CALLS\"\nexec /bin/sleep \"$@\"\n")
		code, out := s.cancelled("canary.sh", signal)
		s.wentBack(signal.String(), code, out, "The job was cancelled, or its time was over.")
		if got := s.moves("api"); got != `3 {"4":0.10}; 3 {}` {
			t.Errorf("%v: %s", signal, got)
		}
	}
}

// To go back is tried again, and if it cannot be done the message does not say that it was.
func TestGoingBackThatFails(t *testing.T) {
	t.Parallel()
	for refusals, back := range map[string]bool{"2": true, "1000": false} {
		s := rolloutRepo(t, careful())
		s.write("fn/alarms.4", "acme-dev-api-errors ALARM\n")
		s.set("FAKE_REFUSED=acme-dev-api --name live --function-version 3 --routing-config {\"AdditionalVersionWeights\": {}}", "FAKE_REFUSALS="+refusals)
		code, out := s.run("canary.sh", "dev")
		if back {
			s.wentBack("the third time", code, out, "The alarm acme-dev-api-errors went off.")
			continue
		}
		if code == 0 || s.live("worker") != `{"version": "7", "others": {}}` || strings.Count(out, "::error::") != 1 || !strings.Contains(out, "AWS did not let this put every call back on the old versions") || strings.Contains(out, "every call goes to the old versions again") {
			t.Errorf("%d, %s\n%s", code, s.live("worker"), out)
		}
	}
}

// Whatever a rollout that died left is put right before the next plan, and nothing else is touched.
func TestPrepareUndoesASplit(t *testing.T) {
	t.Parallel()
	s := rolloutRepo(t, careful())
	s.write("fn/acme-dev-api.live", `{"version": "3", "others": {"4": 0.1}}`)
	if err := os.Remove(filepath.Join(s.repo, "fn", "acme-dev-quiet.live")); err != nil { // not deployed yet
		t.Fatal(err)
	}
	code, out := s.run("canary.sh", "--prepare", "dev")
	if code != 0 || s.moves("api") != "3 {}" || s.moves("worker") != "" || !strings.Contains(out, "::warning::an earlier rollout of acme-dev-api in dev stopped halfway") {
		t.Errorf("%d, %s, %s\n%s", code, s.moves("api"), s.moves("worker"), out)
	}
	mustNotContain(t, "calls", s.log(), "s3 cp", "describe-alarms", "--name canary")
	if code, out := s.run("canary.sh", "--prepare", "dev"); code != 0 || out != "" {
		t.Errorf("again: %d\n%s", code, out)
	}
	for _, refused := range []string{"get-alias", "update-alias"} {
		s := rolloutRepo(t, careful())
		s.write("fn/acme-dev-api.live", `{"version": "3", "others": {"4": 0.1}}`)
		s.set("FAKE_REFUSED=" + refused + " --function-name acme-dev-api")
		if code, out := s.run("canary.sh", "--prepare", "dev"); code == 0 || !strings.Contains(out, "or put them back on one: acme-dev-api. ") || !strings.Contains(out, "AccessDeniedException") {
			t.Errorf("%s: %d\n%s", refused, code, out)
		}
	}
}

// An API from before there were two stages gets the variable, and keeps its others. One of the project's own Terraform is its own.
func TestPrepareNamesTheStages(t *testing.T) {
	t.Parallel()
	stage := func(module, key, api, name string) string {
		return `{"module": "module.` + module + `", "type": "aws_apigatewayv2_stage", "name": "this", "instances": [{` + key + `"attributes": {"api_id": "` + api + `", "name": "` + name + `"}}]}`
	}
	s := rolloutRepo(t, careful())
	s.write("rdk-managed/terraform/main.tf.json", `{"module": {"api": {"source": "./modules/lambda"}, "core": {"source": "./modules/http-api"}, "new": {"source": "./modules/http-api"}, "gone": {"source": "./modules/http-api"}, "done": {"source": "./modules/http-api"}, "mine": {"source": "../../terraform/mine"}}}`)
	if code, out := s.run("canary.sh", "dev", "--prepare"); code != 0 || out != "" {
		t.Errorf("no state: %d\n%s", code, out)
	}
	s.write("fn/state", `{"resources": [`+strings.Join([]string{stage("core", "", "aaa", "$default"), stage("gone", "", "ggg", "$default"), stage("mine", "", "mmm", "$default"),
		stage("done", `"index_key": "$default", `, "ddd", "$default"), stage("done", `"index_key": "canary", `, "ddd", "canary")}, ",")+`, {"type": "aws_apigatewayv2_stage", "name": "x", "instances": []}]}`)
	s.write("fn/stage.aaa", `{"mine": "x"}`)
	s.write("fn/stage.mmm", `null`)
	s.write("fn/stage.ddd", `{"rdk_alias": "live"}`)
	code, out := s.run("canary.sh", "dev", "--prepare")
	got := s.file(filepath.Join(s.repo, "fn", "stage.aaa"))
	if code != 0 || got != `{"mine":"x","rdk_alias":"live"}` || strings.Count(s.log(), "update-stage") != 1 {
		t.Errorf("%d, %s\n%s\n%s", code, got, out, s.log())
	}
	mustContain(t, "calls", s.log(), "s3 cp s3://", "get-stage --api-id aaa --stage-name $default --query StageVariables ")
	s.write("fn/stage.aaa", `null`)
	if code, out := s.run("canary.sh", "dev", "--prepare"); code != 0 || s.file(filepath.Join(s.repo, "fn", "stage.aaa")) != `{"rdk_alias":"live"}` {
		t.Errorf("no variables: %d\n%s", code, out)
	}
	for refused, says := range map[string]string{"s3 cp": "could not read the state of dev", "get-stage": "could not read the stage of the API aaa", "update-stage": "could not give the stage of the API aaa"} {
		s.write("fn/stage.aaa", `null`)
		s.set("FAKE_REFUSED=" + refused)
		if code, out := s.run("canary.sh", "dev", "--prepare"); code == 0 || !strings.Contains(out, "::error::"+says) || !strings.Contains(out, "AccessDeniedException") {
			t.Errorf("%s: %d\n%s", refused, code, out)
		}
	}
}

func TestWhatStopsARollout(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ file, text, says string }{
		"no canary":        {"fn/acme-dev-worker.canary", "", "the function acme-dev-worker in dev has no name live, or no name canary"},
		"names":            {"rdk-managed/terraform/environments/dev.tfvars.json", `{"names": {}}`, "cannot read the names of the functions"},
		"not JSON":         {"rdk-managed/terraform/environments/dev.tfvars.json", "x", "cannot read the names of the functions"},
		"a strange answer": {"fn/acme-dev-worker.live", "{}", "could not see which version"},
	} {
		s := rolloutRepo(t, careful())
		if tt.text == "" {
			if err := os.Remove(filepath.Join(s.repo, tt.file)); err != nil {
				t.Fatal(err)
			}
		} else {
			s.write(tt.file, tt.text)
		}
		if code, out := s.run("canary.sh", "dev"); code == 0 || !strings.Contains(out, tt.says) || s.moves("api") != "" {
			t.Errorf("%s: %d\n%s", name, code, out)
		}
	}
	for name, rollout := range map[string]*Rollout{"none": nil, "no steps": {Name: "x", Strategy: "canary", AlarmsAlreadyOn: "ignore"}, "another strategy": {Name: "x", Strategy: "y"},
		"too much": {Name: "x", Strategy: "canary", AlarmsAlreadyOn: "ignore", Steps: []RolloutStep{{101, 1, 1}}}, "alarms": {Name: "x", Strategy: "canary", AlarmsAlreadyOn: "maybe", Steps: []RolloutStep{{10, 1, 1}}}} {
		s := rolloutRepo(t, rollout)
		if code, out := s.run("canary.sh", "dev"); code == 0 || !strings.Contains(out, "cannot read the rollout of dev") || s.log() != "" {
			t.Errorf("%s: %d\n%s", name, code, out)
		}
	}
	s := rolloutRepo(t, careful())
	s.set("FAKE_LOGIN=222222222222", "GITHUB_ACTIONS=")
	if code, out := s.run("canary.sh", "dev"); code == 0 || !strings.Contains(out, "error: your AWS login is for another account") || strings.Contains(s.log(), "aws lambda") {
		t.Errorf("on a laptop: %d\n%s", code, out)
	}
	for _, args := range [][]string{nil, {"dev", "stage"}, {"dev", "--back"}, {"dev", "--deployment"}} {
		if code, _ := s.run("canary.sh", args...); code == 0 {
			t.Errorf("it takes %v", args)
		}
	}
	s = newSandbox(t, sample())
	for _, args := range [][]string{{"dev"}, {"dev", "--prepare"}} {
		if code, out := s.run("canary.sh", args...); code != 0 || out != "" || s.log() != "" {
			t.Errorf("without functions: %d\n%s%s", code, out, s.log())
		}
	}
}

// On a laptop the messages are plain words.
func TestARolloutOnALaptop(t *testing.T) {
	t.Parallel()
	s := rolloutRepo(t, careful())
	s.set("GITHUB_ACTIONS=", "GITHUB_STEP_SUMMARY=")
	s.write("fn/alarms.4", "acme-dev-api-errors ALARM\n")
	code, out := s.run("canary.sh", "dev")
	if code == 0 || strings.Contains(out, "::") || !strings.Contains(out, "error: The alarm acme-dev-api-errors went off. ") || !strings.Contains(out, "the code that runs was made at 2027-01-15T01:02:03 UTC") {
		t.Errorf("%d\n%s", code, out)
	}
}

// Before the plan what died is put right. After Terraform callers get the new versions, each time with a new login, and only then
// does what the old code may need go.
func TestApplyRollsOut(t *testing.T) {
	t.Parallel()
	inOrder := func(what, calls string, wants ...string) {
		t.Helper()
		for _, want := range wants {
			at := strings.Index(calls, want)
			if at < 0 {
				t.Errorf("%s: there is no %q, or not in this place, in\n%s", what, want, calls)
				return
			}
			calls = calls[at+len(want):]
		}
	}
	prepared := func() *sandbox {
		s := rolloutRepo(t, careful())
		s.write("fn/acme-dev-quiet.live", `{"version": "1", "others": {"2": 0.1}}`)
		s.fake("curl", "#!/bin/sh\ncat >/dev/null\necho '{\"value\": \"token\"}'\n")
		s.set("AWS_ACCESS_KEY_ID=first", "ACTIONS_ID_TOKEN_REQUEST_URL=https://github.invalid/?a=b", "ACTIONS_ID_TOKEN_REQUEST_TOKEN=t")
		return s
	}
	s := prepared()
	code, out := s.run("apply.sh", "dev")
	if code != 0 {
		t.Fatalf("%d\n%s", code, out)
	}
	inOrder("all is well", s.log(), "update-alias --function-name acme-dev-quiet --name live --function-version 1 ", "publish-version", " plan ", " apply ",
		"assume-role-with-web-identity --role-arn arn:aws:iam::"+account+":role/acme-dev-rdk-apply --role-session-name rdk-apply ", "update-alias", "--function-version 4 ", "assume-role-with-web-identity", "delete-function")
	logins := s.file(filepath.Join(s.repo, "fn", "logins"))
	inOrder("logins", logins, "first publish-version", "id-1 describe-alarms", "id-1 update-alias", "id-2 delete-function")
	mustContain(t, "output", out, "::add-mask::secret-1", "::add-mask::session-2")

	s = prepared()
	s.write("fn/alarms.4", "acme-dev-api-errors ALARM\n")
	code, out = s.run("apply.sh", "dev")
	s.wentBack("it goes back", code, out, "The alarm acme-dev-api-errors went off.")
	mustNotContain(t, "calls after going back", s.log(), "delete-function")

	s = prepared()
	s.set("FAKE_TF_FAIL=apply", "FAKE_TF_STDERR="+s.write("errors", "Error: something\n"))
	if code, out := s.run("apply.sh", "dev"); code == 0 || s.moves("api") != "" {
		t.Errorf("terraform fails: %d, %s\n%s", code, s.moves("api"), out)
	}

	s = prepared()
	s.set("FAKE_REFUSED=assume-role-with-web-identity")
	if code, out := s.run("apply.sh", "dev"); code == 0 || s.moves("api") != "" || !strings.Contains(out, "AWS gave this job no new login, so it does not begin the rollout") {
		t.Errorf("no login: %d, %s\n%s", code, s.moves("api"), out)
	}

	// GitHub sends its signal to apply.sh alone.
	s = prepared()
	s.fake("sleep", "#!/bin/sh\necho \"sleep $*\" >> \"$CALLS\"\nexec /bin/sleep \"$@\"\n")
	code, out = s.cancelled("apply.sh", syscall.SIGINT)
	if code == 0 || !strings.Contains(out, "::error::The job was cancelled, or its time was over.") || strings.Contains(s.log(), "delete-function") {
		t.Errorf("cancelled: %d\n%s", code, out)
	}
}

// The job has time for Terraform and a rollout, a cancelled job's signal reaches the script, and what runs after it has a login.
func TestTheJobHasTimeForARollout(t *testing.T) {
	t.Parallel()
	if got := strings.Count(readStatic(t, "../workflow.yml"), "rollout of up to 45 minutes.\n    timeout-minutes: 120\n"); got != 2 {
		t.Errorf("%d jobs have the time", got)
	}
	action := readStatic(t, "../actions/apply/action.yml")
	apply, again, hook := strings.Index(action, `run: 'exec "$RDK_PIPELINE/apply.sh" `), strings.Index(action, "- if: steps.env.outputs.functions != '0'\n"), strings.Index(action, "Hook post-apply")
	if apply < 0 || again < apply || hook < again {
		t.Errorf("apply.sh at %d, the login at %d, the hook at %d", apply, again, hook)
	}
	for want, s := range map[string]*sandbox{"0": newSandbox(t, sample()), "3": rolloutRepo(t, careful())} {
		if code, out := s.run("environment.sh", "dev"); code != 0 || !strings.Contains(s.file(filepath.Join(s.tmp, "output")), "\nfunctions="+want+"\n") {
			t.Errorf("%s: %d\n%s", want, code, out)
		}
	}
}

func TestPlanSummarySaysWhatIsRolledOut(t *testing.T) {
	t.Parallel()
	alias := func(module, name, before, after string) string {
		return `{"address": "module.` + module + `.aws_lambda_alias.` + name + `", "type": "aws_lambda_alias", "change": {"actions": ["no-op"], "before": ` + before + `, "after": ` + after + `}}`
	}
	at := func(version string) string { return `{"function_version": "` + version + `"}` }
	unknown := strings.Replace(alias("api", "canary", at("3"), `{}`), `"after"`, `"after_unknown": {"function_version": true}, "after"`, 1)
	still := alias("quiet", "live", at("1"), at("1")) + "," + alias("quiet", "canary", at("1"), at("1"))
	const steps, atOnce = "New code of these functions gets its calls step by step, 0%, 10%, 50% and then all, by the rollout `careful`: ", "New code of these functions gets every call at once, by the rollout `immediate`: "
	for name, tt := range map[string]struct {
		rollout *Rollout
		changes string
		want    string
	}{
		"new code":                       {careful(), alias("api", "live", at("3"), at("3")) + "," + unknown + "," + still, steps + "`api`. Every other change reaches everyone at once.\n"},
		"all at once":                    {&Rollout{Name: "immediate", Strategy: "all_at_once"}, alias("api", "live", at("3"), at("3")) + "," + unknown, atOnce + "`api`. "},
		"after going back":               {careful(), alias("api", "live", at("3"), at("3")) + "," + alias("api", "canary", at("4"), at("4")), steps + "`api`. "},
		"the upgrade":                    {careful(), alias("api", "live", at("3"), at("3")) + "," + strings.Replace(unknown, `"before": `+at("3"), `"before": null`, 1), steps + "`api`. "},
		"a new function":                 {careful(), alias("api", "live", "null", "{}") + "," + unknown, ""},
		"a function that goes":           {careful(), alias("api", "live", at("3"), "null") + "," + alias("api", "canary", at("3"), "null"), ""},
		"nothing":                        {careful(), still, ""},
		"one of the project's Terraform": {careful(), strings.ReplaceAll(alias("api", "live", at("3"), at("3"))+","+unknown, "module.api.", "module.mine."), ""},
		"no rollout":                     {nil, alias("api", "live", at("3"), at("3")) + "," + unknown, ""},
	} {
		s := rolloutRepo(t, tt.rollout)
		s.write("rdk-managed/terraform/main.tf.json", `{"module": {"api": {"source": "./modules/lambda"}, "quiet": {"source": "./modules/lambda"}, "mine": {"source": "../../terraform/mine"}}}`)
		code, out := s.run("plan-summary.sh", "dev", "false", s.write("plan.json", `{"resource_changes": [`+tt.changes+`]}`))
		if code != 0 || tt.want != "" && !strings.Contains(out, "\n"+tt.want) || tt.want == "" && strings.Contains(out, "New code of") {
			t.Errorf("%s: %d\n%s", name, code, out)
		}
	}
}
