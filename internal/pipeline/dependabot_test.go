package pipeline

import (
	"os"
	"os/exec"
	"path/filepath"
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
		"git fetch origin dependabot/go_modules/go-1234 && git switch --detach FETCH_HEAD && git commit --allow-empty -m 'Run the plan' && git push origin HEAD:dependabot/go_modules/go-1234. ")

	s.set("GITHUB_HEAD_REF=x;reboot")
	if _, out := s.run("dependabot.sh"); !strings.Contains(out, `git fetch origin x\;reboot &&`) {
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

// The commands in the message, as somebody would copy them, in the clones that people have.
func TestTheCommandsForDependabotsBranch(t *testing.T) {
	t.Parallel()
	const branch = "dependabot/go_modules/go-1234"
	for name, tt := range map[string]struct {
		clone []string // options
		local string   // what the clone does with the branch before Dependabot replaces it
	}{
		"only main is fetched":           {clone: []string{"--single-branch"}},
		"a normal clone":                 {},
		"an old local branch":            {local: "git switch -q " + branch + " && git switch -q main"},
		"an old local branch, in use":    {local: "git switch -q " + branch},
		"a commit that was never pushed": {local: "git switch -q " + branch + " && git commit -q --allow-empty -m mine && git switch -q main"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, sample())
			s.set("GITHUB_EVENT_NAME=pull_request", "GITHUB_ACTOR="+dependabot, "GITHUB_HEAD_REF="+branch)
			_, out := s.run("dependabot.sh")
			_, rest, _ := strings.Cut(out, "which can be empty: ")
			commands, _, found := strings.Cut(rest, ". The run is then yours")
			if !found {
				t.Fatalf("no commands in:\n%s", out)
			}

			remote, dir := filepath.Join(t.TempDir(), "remote.git"), filepath.Join(t.TempDir(), "clone")
			sh := func(in, script string) string {
				t.Helper()
				cmd := exec.Command("bash", "-ec", script)
				cmd.Dir = in
				cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
					"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("%s: %v\n%s", script, err, out)
				}
				return strings.TrimSpace(string(out))
			}
			author := t.TempDir()
			sh(author, "git init -q -b main && git commit -q --allow-empty -m main && git init -q --bare -b main "+remote+
				" && git remote add origin "+remote+" && git switch -q -c "+branch+" && git commit -q --allow-empty -m 'raise it' && git push -q origin main "+branch)
			sh(author, "git clone -q "+strings.Join(tt.clone, " ")+" file://"+remote+" "+dir)
			if tt.local != "" {
				sh(dir, tt.local)
			}
			// As Dependabot does when main moves, or a newer version comes out.
			sh(author, "git commit -q --amend --allow-empty -m 'raise it further' && git push -q --force origin "+branch)

			sh(dir, commands)
			if got, want := sh(remote, "git log --format=%s "+branch), "Run the plan\nraise it further\nmain"; got != want {
				t.Errorf("the branch has these commits:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}
