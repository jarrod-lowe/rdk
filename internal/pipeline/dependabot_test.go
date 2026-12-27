package pipeline

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/testkit"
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
		// What dependabot-files.sh refuses fails the check job.
		tt.s.ends = map[string]string{"check": "failure"}
		if got := play(t, w, tt.s); ran(got["plan"]) {
			t.Errorf("%s: planned after a failed check job: %v", name, got)
		}
	}
}

func dependabotRun(t *testing.T, changes map[string]string) *sandbox {
	t.Helper()
	s := noticeSandbox(t, changes)
	s.set("GITHUB_ACTOR=" + dependabot)
	return s
}

func TestDependabotMayChangeOnlyGoModules(t *testing.T) {
	t.Parallel()
	const push = "Push a commit to this branch (an empty one is fine: git commit --allow-empty)"
	for name, tt := range map[string]struct {
		changes map[string]string
		refused []string // empty: it passes
	}{
		"the root module":           {map[string]string{"go.mod": "x", "go.sum": "x"}, nil},
		"other modules":             {map[string]string{"contract/go.mod": "x", "a b/\nc/go.sum": "x"}, nil},
		"terraform":                 {map[string]string{"terraform/jobs/main.tf": "x"}, []string{"terraform/jobs/main.tf"}},
		"a definition":              {map[string]string{"rdk/dev.yaml": "x"}, []string{"rdk/dev.yaml"}},
		"a hook":                    {map[string]string{"hooks/pre-build": "x"}, []string{"hooks/pre-build"}},
		"a workflow":                {map[string]string{".github/workflows/x.yml": "x"}, []string{".github/workflows/x.yml"}},
		"generated":                 {map[string]string{"rdk-managed/README.md": "x"}, []string{"rdk-managed/README.md"}},
		"a module in what deploys":  {map[string]string{"rdk-managed/go.mod": "x", "terraform/a/go.mod": "x", "hooks/go.sum": "x"}, []string{"rdk-managed/go.mod", "terraform/a/go.mod", "hooks/go.sum"}},
		"code":                      {map[string]string{"main.go": "x"}, []string{"main.go"}},
		"some allowed, some not":    {map[string]string{"go.mod": "x", "terraform/jobs/main.tf": "x"}, []string{"terraform/jobs/main.tf"}},
		"names that are only alike": {map[string]string{"xgo.mod": "x", "go.mod/x": "x", "GO.MOD": "x"}, []string{"xgo.mod", "go.mod/x", "GO.MOD"}},
		"removed":                   {map[string]string{"rdk/deployments/github.com/someone/old.yaml": ""}, []string{"someone/old.yaml"}},
		// git would call this one a rename, and name only the new file.
		"moved to an allowed name": {map[string]string{"rdk/deployments/github.com/someone/old.yaml": "", "go.sum": "github: {}\n"}, []string{"someone/old.yaml"}},
		"a name with a new line":   {map[string]string{"x\n::notice::fine\ngo.mod": "x"}, []string{`$'x\n::notice::fine\ngo.mod'`}},
	} {
		t.Run(name, func(t *testing.T) {
			s := dependabotRun(t, tt.changes)
			code, out := s.run("dependabot-files.sh")
			if len(tt.refused) == 0 {
				if code != 0 || strings.Contains(out, "::error::") {
					t.Errorf("exit %d:\n%s", code, out)
				}
				return
			}
			if code == 0 {
				t.Error("it passed")
			}
			mustContain(t, "output", out, append(tt.refused, "::error::", "no plan", push)...)
			mustNotContain(t, "output", out, "\n::notice")
			if strings.Contains(out, " go.mod ") && !strings.Contains(out, "more than go.mod and go.sum") {
				t.Errorf("it names an allowed file:\n%s", out)
			}
		})
	}
}

func TestDependabotFilesAreCounted(t *testing.T) {
	t.Parallel()
	changes := map[string]string{}
	for _, c := range "abcdefghijklm" {
		changes["terraform/"+string(c)] = "x"
	}
	if code, out := dependabotRun(t, changes).run("dependabot-files.sh"); code == 0 || !strings.Contains(out, "terraform/j and 3 more.") || strings.Contains(out, "terraform/k") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

// .gitmodules, which the pull request can change, can hide a submodule from git diff.
func TestASubmoduleCannotBeHidden(t *testing.T) {
	t.Parallel()
	s := dependabotRun(t, map[string]string{"go.mod": "x"})
	s.write(".gitmodules", "[submodule \"m\"]\n\tpath = m\n\turl = https://example.com/m\n\tignore = all\n")
	gitIn(t, s.repo, "add", ".gitmodules")
	gitIn(t, s.repo, "commit", "-q", "-m", "base")
	gitIn(t, s.repo, "checkout", "-q", "-b", "more")
	gitIn(t, s.repo, "update-index", "--add", "--cacheinfo", "160000,1111111111111111111111111111111111111111,m")
	gitIn(t, s.repo, "commit", "-q", "-m", "a submodule")
	gitIn(t, s.repo, "checkout", "-q", "main")
	gitIn(t, s.repo, "merge", "-q", "--no-ff", "-m", "merge", "more")
	if code, out := s.run("dependabot-files.sh"); code == 0 || !strings.Contains(out, "go.sum: m.") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func TestDependabotRunFailsWhenItCannotCompare(t *testing.T) {
	t.Parallel()
	s := dependabotRun(t, map[string]string{"go.mod": "x"})
	shallow := t.TempDir()
	if out, err := exec.Command("git", "clone", "-q", "--depth", "1", "file://"+s.repo, shallow).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v\n%s", err, out)
	}
	whole := s.repo
	s.repo = shallow
	if code, out := s.run("dependabot-files.sh"); code == 0 || !strings.Contains(out, "::error::cannot tell what") || !strings.Contains(out, "fetch-depth") {
		t.Errorf("no history: exit %d:\n%s", code, out)
	}
	s.repo = whole
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	fake := "#!/bin/sh\nif [ \"$1\" = diff ]; then printf 'go.mod\\0'; exit 128; fi\nexec " + real + " \"$@\"\n"
	if err := testkit.WriteFile(filepath.Join(s.bin, "git"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	if code, out := s.run("dependabot-files.sh"); code == 0 || !strings.Contains(out, "git could not compare") {
		t.Errorf("git fails: exit %d:\n%s", code, out)
	}
}

// The plan ran, or the change is merged already.
func TestTheFileRuleIsOnlyForRunsThatDependabotStarted(t *testing.T) {
	t.Parallel()
	for _, env := range [][]string{{"GITHUB_ACTOR=someone"}, {"GITHUB_EVENT_NAME=push"}} {
		s := dependabotRun(t, map[string]string{"terraform/jobs/main.tf": "x"})
		s.set(env...)
		if code, out := s.run("dependabot-files.sh"); code != 0 || out != "" {
			t.Errorf("%v: exit %d:\n%s", env, code, out)
		}
	}
}
