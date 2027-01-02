package pipeline

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
)

const byHand, onMain = "GITHUB_EVENT_NAME=workflow_dispatch", "GITHUB_REF=refs/heads/main"

// What somebody writes as the reason could be a command for a shell, for GitHub or in markdown.
const nasty = "prod is down $(touch no) `touch no` \"; touch no; '\n::error::x\r\n## [a](b) <img src=x> %0A::error::y ${{ github.token }}"

func TestWhoMayBypassTheRollout(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		env           []string
		fails         bool
		says, summary string
	}{
		"a merge":                 {[]string{"GITHUB_EVENT_NAME=push", onMain, "RDK_BYPASS=true", "RDK_BYPASS_REASON=x"}, false, "", ""},
		"a pull request":          {[]string{"GITHUB_EVENT_NAME=pull_request", "GITHUB_REF=refs/pull/1/merge", "RDK_BYPASS=true"}, false, "", ""},
		"by hand":                 {[]string{byHand, onMain, "RDK_BYPASS=false", "RDK_BYPASS_REASON="}, false, "", ""},
		"by hand, with a reason":  {[]string{byHand, onMain, "RDK_BYPASS=false", "RDK_BYPASS_REASON=x"}, false, "::warning::this run has a reason for a bypass, but the bypass is not ticked", ""},
		"by hand, another branch": {[]string{byHand, "GITHUB_REF=refs/heads/mine", "RDK_BYPASS=false"}, true, "::error::a run by hand deploys main only, and this one is for refs/heads/mine", ""},
		"a tag":                   {[]string{byHand, "GITHUB_REF=refs/tags/main", "RDK_BYPASS=true", "RDK_BYPASS_REASON=x"}, true, "::error::a run by hand deploys main only", ""},
		"no reason":               {[]string{byHand, onMain, "RDK_BYPASS=true", "RDK_BYPASS_REASON="}, true, "::error::a bypass needs a reason", ""},
		"a blank reason":          {[]string{byHand, onMain, "RDK_BYPASS=true", "RDK_BYPASS_REASON= \n\t "}, true, "::error::a bypass needs a reason", ""},
		"a long reason":           {[]string{byHand, onMain, "RDK_BYPASS=true", "RDK_BYPASS_REASON=" + strings.Repeat("x", 1001)}, true, "::error::the reason for the bypass is longer than 1000", ""},
		"a bypass": {[]string{byHand, onMain, "RDK_BYPASS=true", "RDK_BYPASS_REASON=prod is down", "GITHUB_ACTOR=jo-a", "GITHUB_TRIGGERING_ACTOR=jo-a"}, false,
			"::warning::this run bypasses the rollout: new code gets every call at once, and failed tests don't keep it from production. Started by jo-a. Reason: prod is down\n", "- **Started by:** jo\\-a\n- **Reason:** prod is down\n"},
		"a bypass, run again": {[]string{byHand, onMain, "RDK_BYPASS=true", "RDK_BYPASS_REASON=x", "GITHUB_ACTOR=jo", "GITHUB_TRIGGERING_ACTOR=sam"}, false, "Started by jo, and run again by sam.", "jo\\, and run again by sam\n"},
		"a reason that bites": {[]string{byHand, onMain, "RDK_BYPASS=true", "RDK_BYPASS_REASON=" + nasty, "GITHUB_ACTOR=jo"}, false,
			"%250A::error::y", "\\<img src\\=x\\>"},
	} {
		s := newSandbox(t, sample())
		summary := filepath.Join(s.tmp, "summary")
		s.set("GITHUB_ACTIONS=true", "GITHUB_ACTOR=jo", "GITHUB_TRIGGERING_ACTOR=", "GITHUB_STEP_SUMMARY="+summary)
		s.set(tt.env...)
		code, out := s.run("bypass.sh")
		if (code != 0) != tt.fails || !strings.Contains(out, tt.says) || tt.says == "" && out != "" {
			t.Errorf("%s: %d\n%s", name, code, out)
		}
		if strings.Count(out, "\n") > 1 {
			t.Errorf("%s: more than one line, so the reason can have a command in it\n%s", name, out)
		}
		got, err := os.ReadFile(summary)
		if (err == nil) != (tt.summary != "") || !strings.Contains(string(got), tt.summary) || strings.Count(string(got), "\n") > 7 {
			t.Errorf("%s: the summary is\n%s", name, got)
		}
		if _, err := os.Stat(filepath.Join(s.repo, "no")); err == nil {
			t.Errorf("%s: the reason was run", name)
		}
	}
}

// The reason is in no script: GitHub puts an expression in a script into its text, before the shell reads it.
func TestTheReasonIsOnlyAnEnvironmentVariable(t *testing.T) {
	t.Parallel()
	var w struct {
		On struct {
			Hand struct {
				Inputs map[string]struct {
					Type     string `yaml:"type"`
					Default  any    `yaml:"default"`
					Required bool   `yaml:"required"`
				} `yaml:"inputs"`
			} `yaml:"workflow_dispatch"`
		} `yaml:"on"`
		Env map[string]string `yaml:"env"`
	}
	if err := yaml.Unmarshal(workflow, &w); err != nil {
		t.Fatal(err)
	}
	if in := w.On.Hand.Inputs; len(in) != 2 || in["bypass"].Type != "boolean" || in["bypass"].Default != false || in["reason"].Type != "string" {
		t.Errorf("inputs: %+v", in)
	}
	if len(w.Env) != 2 || w.Env["RDK_BYPASS"] != "${{ inputs.bypass }}" || w.Env["RDK_BYPASS_REASON"] != "${{ inputs.reason }}" {
		t.Errorf("env: %v", w.Env)
	}
	if n := strings.Count(string(workflow), "inputs.reason") + strings.Count(string(workflow), "event.inputs"); n != 1 {
		t.Errorf("the reason is in the workflow %d times", n)
	}
	setup := readStatic(t, "../actions/setup/action.yml")
	if first, lists := strings.Index(setup, "/bypass.sh"), strings.Index(setup, "/matrices.sh"); first < 0 || lists < first {
		t.Error("bypass.sh is not the first thing of a run")
	}
}

func TestARolloutThatIsBypassed(t *testing.T) {
	t.Parallel()
	stop := careful()
	stop.AlarmsAlreadyOn = "stop"
	bypassing := []string{byHand, onMain, "RDK_BYPASS=true", "RDK_BYPASS_REASON=" + nasty}
	s := testedRepo(t, stop)
	s.write("fn/alarms", "acme-dev-api-errors ALARM\n")
	s.set(bypassing...)
	code, out := s.run("canary.sh", "dev")
	if code != 0 || s.moves("api") != "4 {}" || s.moves("worker") != "9 {}" {
		t.Errorf("%d, %s\n%s", code, s.moves("api"), out)
	}
	mustNotContain(t, "calls", s.log(), "describe-alarms", "invoke", "sleep")
	mustNotContain(t, "output", out, "prod is down")
	mustContain(t, "output", out, "::warning::this run bypasses the rollout careful in dev: ")
	mustContain(t, "the run's summary", s.file(filepath.Join(s.tmp, "summary")), "This run bypasses it. The functions: ", "every call goes to the new versions")

	// Nothing less is a bypass.
	for name, env := range map[string][]string{
		"a merge":        {"GITHUB_EVENT_NAME=push"},
		"another branch": {"GITHUB_REF=refs/heads/mine"},
		"not ticked":     {"RDK_BYPASS=false"},
		"on a laptop":    {"GITHUB_ACTIONS=", "GITHUB_STEP_SUMMARY="},
	} {
		s := rolloutRepo(t, careful())
		s.set(bypassing...)
		s.set(env...)
		if code, out := s.run("canary.sh", "dev"); code != 0 || s.moves("api") != `3 {"4":0.10}; 3 {"4":0.50}; 4 {}` {
			t.Errorf("%s: %d, %s\n%s", name, code, s.moves("api"), out)
		}
	}
}

// After a bypass production goes on, so what failed is in the run's summary too. The names of tests in a browser are any text.
func TestTheSummaryListsTheTestsThatFailed(t *testing.T) {
	t.Parallel()
	s := testsRepo(t, "smoke")
	s.answers("smoke", 1, passes("TestA")+event("fail", "Test_B<x>", ""))
	s.set("GITHUB_STEP_SUMMARY=" + filepath.Join(s.tmp, "summary"))
	if code, out := s.run("deploy-tests.sh", append([]string{"dev"}, s.inPipeline(addresses("smoke"))...)...); code == 0 {
		t.Fatalf("it passes\n%s", out)
	}
	if got, want := s.file(filepath.Join(s.tmp, "summary")), "- the tests smoke found something wrong in dev\\: Test\\_B\\<x\\>\\. The log above says what\n"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

// The whole way, with the real rdk: the check job's report has the bypass, the job before a deployment sends it, and the
// receiver can still refuse.
func TestTheAuditSystemSeesTheBypass(t *testing.T) {
	t.Parallel()
	r := newReceiver(t)
	s := auditSandbox(t, r)
	if err := os.MkdirAll(filepath.Join(s.bin, "gopath", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "build", "-o", filepath.Join(s.bin, "gopath", "bin", "rdk"), "github.com/jarrod-lowe/rdk").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	s.fake("go", "#!/bin/sh\necho "+s.bin+"/gopath\n")
	if err := os.RemoveAll(filepath.Join(s.repo, "rdk")); err != nil {
		t.Fatal(err)
	}
	s.write("rdk/config.yaml", "kind: config\nname: demo\n")
	s.write("rdk/prod.yaml", "kind: environment\nname: prod\ndescription: Production\ntype: prod\naccount: work\n")
	s.write("rdk-managed/manifest.json", `{"rdk_version": "v1.2.3"}`)
	s.set("GITHUB_ACTIONS=true", byHand, onMain, "RDK_BYPASS=true", "RDK_BYPASS_REASON=prod is \"down\"\n$(touch no)", "GITHUB_ACTOR=jo", "GITHUB_SERVER_URL=https://github.com", "GITHUB_REPOSITORY=Acme-Org/acme")
	if code, out := s.run("audit-report.sh"); code != 0 || !strings.Contains(out, "made the audit report") {
		t.Fatalf("%d\n%s", code, out)
	}
	_, made, _ := strings.Cut(strings.TrimSpace(s.file(filepath.Join(s.tmp, "output"))), "report=")
	s.write(".rdk/audit/report.json", s.file(made))
	code, out := s.asked(r, []answer{taken}, []answer{decision(403, `{"level": "error", "text": "no bypass on a Friday"}`)}, "prod", "before_deployment")
	if code == 0 || !strings.Contains(out, "refuses the deployment to prod, so it stops here") {
		t.Errorf("%d\n%s", code, out)
	}
	var sent struct {
		Bypasses []map[string]any `json:"bypasses"`
	}
	if err := json.Unmarshal([]byte(r.requests[0].body), &sent); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"type": "rollout-bypassed", "started_by": "jo", "run": "https://github.com/Acme-Org/acme/actions/runs/77", "reason": `prod is "down" $(touch no)`}
	if len(sent.Bypasses) != 1 || !reflect.DeepEqual(sent.Bypasses[0], want) {
		t.Errorf("sent %v", sent.Bypasses)
	}
}
