package pipeline

import (
	"strings"
	"testing"
)

const dependabot = "dependabot[bot]"

// Who started the run decides, and not whose pull request it is: a person's push to
// Dependabot's branch gets credentials, and so a plan.
func TestWhichPullRequestsArePlanned(t *testing.T) {
	t.Parallel()
	w := parseWorkflow(t)
	for name, tt := range map[string]struct {
		s       scenario
		planned bool
	}{
		"an ordinary pull request":                   {scenario{}, true},
		"started by Dependabot":                      {scenario{actor: dependabot, author: dependabot}, false},
		"a person pushes to Dependabot's":            {scenario{author: dependabot}, true},
		"Dependabot pushes to a person's":            {scenario{actor: dependabot}, false},
		"a fork":                                     {scenario{fork: true}, false},
		"a person pushes to Dependabot's, in a fork": {scenario{fork: true, author: dependabot}, false},
	} {
		tt.s.event, tt.s.checks = "pull_request", oneCheck
		got := play(t, w, tt.s)
		if ran(got["plan"]) != tt.planned || ran(got["plan-skipped"]) == tt.planned {
			t.Errorf("%s: plan is %s and plan-skipped is %s, want it planned: %v", name, got["plan"], got["plan-skipped"], tt.planned)
		}
		if got["check"] != "success" || got["code-checks"] != "success" || got["rdk-checks"] != "success" {
			t.Errorf("%s: %v", name, got)
		}
		// dependabot.sh fails the check job.
		tt.s.ends = map[string]string{"check": "failure"}
		if got := play(t, w, tt.s); ran(got["plan"]) {
			t.Errorf("%s: planned after a failed check job: %v", name, got)
		}
	}
}

// Whatever it changes: go.mod and go.sum alone deploy the functions again.
func TestARunThatDependabotStartedNeverPasses(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	s.set("GITHUB_EVENT_NAME=pull_request", "GITHUB_ACTOR="+dependabot, "GITHUB_HEAD_REF=dependabot/go_modules/go-1234")
	code, out := s.run("dependabot.sh")
	if code == 0 || !strings.HasPrefix(out, "::error::") || strings.Count(out, "\n") != 1 {
		t.Errorf("exit %d:\n%s", code, out)
	}
	mustContain(t, "output", out, "there is no plan", "can be empty",
		"git fetch origin && git switch dependabot/go_modules/go-1234 && git commit --allow-empty -m 'Run the plan' && git push")

	s.set("GITHUB_HEAD_REF=x;reboot")
	if _, out := s.run("dependabot.sh"); !strings.Contains(out, `git switch x\;reboot &&`) {
		t.Errorf("a name that a shell would run:\n%s", out)
	}

	// The plan ran, or the change is merged already.
	for _, env := range [][]string{{"GITHUB_ACTOR=someone"}, {"GITHUB_ACTOR=" + dependabot, "GITHUB_EVENT_NAME=push"}} {
		s.set(env...)
		if code, out := s.run("dependabot.sh"); code != 0 || out != "" {
			t.Errorf("%v: exit %d:\n%s", env, code, out)
		}
	}
}
