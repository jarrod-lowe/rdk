package pipeline

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/jarrod-lowe/rdk/internal/codecheck"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// --- the list ---

func TestEveryCheckHasOneScriptAndEveryScriptIsACheck(t *testing.T) {
	t.Parallel()
	if got, want := ImplementedChecks(), codecheck.All(); !slices.Equal(got, want) {
		t.Errorf("static/scripts/checks has %v, and internal/codecheck names %v", got, want)
	}
}

func TestChecksJSON(t *testing.T) {
	t.Parallel()
	spec := sample()
	read := func() []string {
		t.Helper()
		var doc struct {
			Checks []string `json:"checks"`
		}
		if err := json.Unmarshal(render(t, spec).managed["pipeline/checks.json"], &doc); err != nil {
			t.Fatal(err)
		}
		return doc.Checks
	}
	if got, want := read(), []string{"go-test", "hook-check"}; !slices.Equal(got, want) {
		t.Errorf("checks = %v, want %v", got, want)
	}
	// Whatever order they are asked for in, and however often.
	spec.Checks = []codecheck.Name{codecheck.Hook, codecheck.GoTest, codecheck.GoTest}
	if got, want := read(), []string{"go-test", "hook-check"}; !slices.Equal(got, want) {
		t.Errorf("checks = %v, want %v", got, want)
	}
	// The project's own check is there with no kind asking for any.
	spec.Checks = nil
	if got, want := read(), []string{"hook-check"}; !slices.Equal(got, want) {
		t.Errorf("checks = %v, want %v", got, want)
	}
}

func TestACheckWithNoScriptIsRefused(t *testing.T) {
	t.Parallel()
	spec := sample()
	spec.Checks = []codecheck.Name{"nope"}
	set := repofs.NewFileSet()
	set.AllowOutside(WorkflowPath)
	if err := Add(set, spec); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("err = %v, want it to name the check", err)
	}
}

func TestCodeChecksJobAndAction(t *testing.T) {
	t.Parallel()
	j := parseWorkflow(t).Jobs["code-checks"]
	if j.Strategy.FailFast {
		t.Error("the job fails fast: one check would hide the others")
	}
	if got := j.Strategy.Matrix["check"]; got != "${{ fromJSON(needs.setup.outputs.checks) }}" {
		t.Errorf("matrix = %v", j.Strategy.Matrix)
	}
	if len(j.Steps) != 2 || j.Steps[1].Uses != "./rdk-managed/pipeline/actions/code-checks" || j.Steps[1].With["check"] != "${{ matrix.check }}" {
		t.Errorf("steps = %+v", j.Steps)
	}
	raw := string(render(t, sample()).managed["pipeline/actions/code-checks/action.yml"])
	var action struct {
		Runs struct {
			Steps []step `yaml:"steps"`
		} `yaml:"runs"`
	}
	if err := yaml.Unmarshal([]byte(raw), &action); err != nil {
		t.Fatal(err)
	}
	for _, not := range []string{"aws", "secrets.", "github.token"} {
		if strings.Contains(strings.ToLower(raw), not) {
			t.Errorf("the action mentions %q:\n%s", not, raw)
		}
	}
	steps := action.Runs.Steps
	i := slices.IndexFunc(steps, func(s step) bool { return s.Run != "" })
	last := steps[i]
	if last.Run != `"$RDK_PIPELINE/code-checks.sh" "$RDK_CHECK"` || last.Env["RDK_CHECK"] != "${{ inputs.check }}" {
		t.Errorf("the step that runs = %+v", last)
	}
	// A module may ask for a newer Go than the one that setup-go installs, and setup-go
	// stops Go from getting it.
	if last.Env["GOTOOLCHAIN"] != "auto" {
		t.Errorf("GOTOOLCHAIN = %q, want auto", last.Env["GOTOOLCHAIN"])
	}
}

// --- the script ---

// checksRepo is a sandbox with git, and with fake checks of its own: each is a script's
// body, and together they are the repository's list.
func checksRepo(t *testing.T, checks map[string]string) *sandbox {
	t.Helper()
	s := newSandbox(t, sample())
	if checks != nil {
		b, err := json.Marshal(map[string][]string{"checks": append([]string{}, keys(checks)...)})
		if err != nil {
			t.Fatal(err)
		}
		s.write("rdk-managed/pipeline/checks.json", string(b))
	}
	for name, body := range checks {
		s.exe("rdk-managed/pipeline/checks/"+name+".sh", "#!/usr/bin/env bash\n"+body)
	}
	return s
}

func (s *sandbox) exe(rel, content string) {
	s.t.Helper()
	if err := os.Chmod(s.write(rel, content), 0o755); err != nil {
		s.t.Fatal(err)
	}
}

func TestAllChecksRunAndEachHasOneLineAtTheEnd(t *testing.T) {
	t.Parallel()
	s := checksRepo(t, map[string]string{
		"aa": "echo aa-1; sleep 0.2; echo aa-2",
		"bb": "echo bb-1; sleep 0.1; echo bb-2 >&2; exit 3",
		"cc": "echo cc-1; echo cc-2; exit 1",
		"dd": "",
	})
	code, out := s.run("code-checks.sh")
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	// The failures in full, each on its own, and not the output of what passed.
	mustContain(t, "output", out, "bb-1\nbb-2\n", "cc-1\ncc-2\n")
	mustNotContain(t, "output", out, "aa-1")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	want := []string{"passed  aa: aa-2", "FAILED  bb (exit code 3)", "FAILED  cc (exit code 1)", "passed  dd"}
	if got := lines[len(lines)-4:]; !slices.Equal(got, want) {
		t.Errorf("the last lines are %q, want %q", got, want)
	}

	s = checksRepo(t, map[string]string{"aa": "echo fine", "bb": ""})
	if code, out := s.run("code-checks.sh"); code != 0 {
		t.Errorf("all passed, and the exit code is %d:\n%s", code, out)
	}
	if left, _ := filepath.Glob(filepath.Join(s.tmp, "rdk-checks.*")); len(left) != 0 {
		t.Errorf("files are left: %v", left)
	}
}

// Each of these waits for the other, so one after the other would never end.
func TestChecksRunAtTheSameTime(t *testing.T) {
	t.Parallel()
	meet := func(me, other string) string {
		return fmt.Sprintf("touch %s\nfor _ in $(seq 100); do [ ! -e %s ] || exit 0; sleep 0.1; done\nexit 1\n", me, other)
	}
	s := checksRepo(t, map[string]string{"aa": meet("a.met", "b.met"), "bb": meet("b.met", "a.met")})
	if code, out := s.run("code-checks.sh"); code != 0 {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func TestOneCheckRunsAloneAndShowsItsOutput(t *testing.T) {
	t.Parallel()
	s := checksRepo(t, map[string]string{"aa": "echo \"aa in $PWD\"; exit 4", "bb": "echo bb"})
	code, out := s.run("code-checks.sh", "aa")
	if code != 4 || !strings.Contains(out, "aa in "+s.repo) || strings.Contains(out, "bb") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func TestSeveralChecksCanBeNamed(t *testing.T) {
	t.Parallel()
	s := checksRepo(t, map[string]string{"aa": "", "bb": "", "cc": "exit 1"})
	code, out := s.run("code-checks.sh", "aa", "bb")
	if code != 0 || !strings.Contains(out, "passed  aa\npassed  bb\n") || strings.Contains(out, "cc") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

// What cannot run is a failure, whatever stops it.
func TestAnythingThatCannotRunFails(t *testing.T) {
	t.Parallel()
	good := map[string]string{"aa": ""}
	for name, tt := range map[string]struct {
		checks  map[string]string
		prepare func(s *sandbox)
		args    []string
		want    string
	}{
		"an unknown name":            {good, nil, []string{"nope"}, `there is no check called "nope": there is aa,`},
		"an unknown name, of two":    {good, nil, []string{"aa", "nope"}, `there is no check called "nope"`},
		"a name that is a path":      {good, nil, []string{"../build"}, `there is no check called "../build"`},
		"an empty name":              {good, nil, []string{""}, `there is no check called ""`},
		"an unknown option":          {good, nil, []string{"--all"}, "usage: "},
		"--root with no directory":   {good, nil, []string{"--root"}, "usage: "},
		"--root that is not there":   {good, nil, []string{"--root", "/nowhere", "aa"}, "/nowhere"},
		"a check that is killed":     {map[string]string{"aa": "kill -KILL $$", "bb": ""}, nil, nil, "FAILED  aa (exit code 137)"},
		"a missing tool":             {map[string]string{"aa": "no-such-tool", "bb": ""}, nil, nil, "FAILED  aa (exit code 127)"},
		"a script not executable":    {map[string]string{"aa": "", "bb": ""}, func(s *sandbox) { s.write("x", ""); chmod(s, "aa", 0o644) }, nil, "FAILED  aa (exit code 126)"},
		"an unknown name in a list":  {good, func(s *sandbox) { s.write("rdk-managed/pipeline/checks.json", `{"checks": ["aa", "zz"]}`) }, nil, `there is no check called "zz"`},
		"a list that is not JSON":    {good, func(s *sandbox) { s.write("rdk-managed/pipeline/checks.json", `<<<<<<< HEAD`) }, nil, "cannot read the list of checks in rdk-managed/pipeline/checks.json"},
		"a list that is not a list":  {good, func(s *sandbox) { s.write("rdk-managed/pipeline/checks.json", `{"checks": "aa"}`) }, nil, "cannot read the list of checks"},
		"an empty list file":         {good, func(s *sandbox) { s.write("rdk-managed/pipeline/checks.json", ``) }, nil, "cannot read the list of checks"},
		"a list that is gone":        {good, func(s *sandbox) { _ = os.Remove(filepath.Join(s.repo, "rdk-managed/pipeline/checks.json")) }, nil, "cannot read the list of checks"},
		"nowhere to put the results": {map[string]string{"aa": "", "bb": ""}, func(s *sandbox) { s.set("RUNNER_TEMP=/nowhere") }, nil, "temporary directory"},
	} {
		t.Run(name, func(t *testing.T) {
			s := checksRepo(t, tt.checks)
			if tt.prepare != nil {
				tt.prepare(s)
			}
			code, out := s.run("code-checks.sh", tt.args...)
			if code == 0 || !strings.Contains(out, tt.want) {
				t.Errorf("exit %d, want a failure with %q:\n%s", code, tt.want, out)
			}
		})
	}
}

func chmod(s *sandbox, check string, mode os.FileMode) {
	if err := os.Chmod(filepath.Join(s.repo, "rdk-managed", "pipeline", "checks", check+".sh"), mode); err != nil {
		s.t.Fatal(err)
	}
}

func TestAnEmptyListSaysSo(t *testing.T) {
	t.Parallel()
	s := checksRepo(t, map[string]string{})
	if code, out := s.run("code-checks.sh"); code != 0 || !strings.Contains(out, "no checks") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	if code, out := s.run("matrices.sh"); code != 0 || !strings.Contains(s.file(filepath.Join(s.tmp, "output")), "\nchecks=[]\n") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	s.write("rdk-managed/pipeline/checks.json", `{}`)
	if code, _ := s.run("matrices.sh"); code == 0 {
		t.Error("the setup job passed with no list of checks")
	}
}

// What there is to check does not have to come from a kind, nor from before the last
// rdk apply.
func TestTheChecksFollowWhatIsInTheRepository(t *testing.T) {
	t.Parallel()
	const pass = "echo ran\n"
	all := map[string]string{"go-lint": pass, "go-test": pass, "go-vuln": pass, "terraform": pass, "secrets": pass}
	for name, tt := range map[string]struct {
		files   []string // that git tracks
		prepare func(*sandbox)
		want    string
	}{
		"only what is asked for":           {nil, nil, `["secrets"]`},
		"a go.mod":                         {[]string{"go.mod"}, nil, `["go-lint","go-test","go-vuln","secrets"]`},
		"a go.mod further down":            {[]string{"a b/c/go.mod"}, nil, `["go-lint","go-test","go-vuln","secrets"]`},
		"rdk's own":                        {[]string{"rdk-managed/x/go.mod"}, nil, `["secrets"]`},
		"names that are alike":             {[]string{"xgo.mod", "go.mod.txt", "go.mod.d/x"}, nil, `["secrets"]`},
		"a go.mod that git does not track": {nil, func(s *sandbox) { s.write("go.mod", "module x\n") }, `["secrets"]`},
		"terraform":                        {[]string{"terraform/jobs/main.tf"}, nil, `["secrets","terraform"]`},
		"a file called terraform":          {[]string{"terraform"}, nil, `["secrets"]`},
		"both, and asked for already": {[]string{"go.mod", "terraform/x"}, func(s *sandbox) {
			s.write("rdk-managed/pipeline/checks.json", `{"checks": ["go-test", "secrets", "terraform"]}`)
		}, `["go-lint","go-test","go-vuln","secrets","terraform"]`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := checksRepo(t, all)
			s.write("rdk-managed/pipeline/checks.json", `{"checks": ["secrets"]}`)
			for _, f := range tt.files {
				s.write(f, "x\n")
				gitIn(t, s.repo, "add", "-f", f)
			}
			if tt.prepare != nil {
				tt.prepare(s)
			}
			if code, out := s.run("matrices.sh"); code != 0 || !strings.Contains(s.outputs(), "\nchecks="+tt.want+"\n") {
				t.Errorf("exit %d, want %s:\n%s%s", code, tt.want, out, s.outputs())
			}
			// The same on a laptop.
			code, out := s.run("code-checks.sh")
			var ran []string
			for _, c := range keys(all) {
				if regexp.MustCompile(`(?m)^.*\b` + c + `\b.*$`).MatchString(out) {
					ran = append(ran, c)
				}
			}
			if b, err := json.Marshal(ran); err != nil || code != 0 || string(b) != tt.want {
				t.Errorf("code-checks.sh: exit %d, ran %s, want %s:\n%s", code, b, tt.want, out)
			}
		})
	}
}

// No answer from git is not the answer that there is no Go code.
func TestTheChecksNeedGitsAnswer(t *testing.T) {
	t.Parallel()
	s := checksRepo(t, map[string]string{"secrets": "true\n"})
	if err := os.RemoveAll(filepath.Join(s.repo, ".git")); err != nil {
		t.Fatal(err)
	}
	for _, script := range []string{"matrices.sh", "code-checks.sh"} {
		if code, out := s.run(script); code == 0 || !strings.Contains(out, "git cannot say whether there is Go code") {
			t.Errorf("%s: exit %d:\n%s", script, code, out)
		}
	}
}

// Ctrl-C reaches only the script: the checks are in groups of their own. Everything that
// they started has to go too, even what ignores the first signal.
func TestAnInterruptStopsTheChecksAndWhatTheyStarted(t *testing.T) {
	t.Parallel()
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			s := checksRepo(t, map[string]string{
				"aa": "sleep 300 &\necho $! >a.child\necho $$ >a.pid\nwait\n",
				"bb": "trap '' TERM INT HUP\necho $$ >b.pid\nwhile :; do sleep 1; done\n",
			})
			cmd := exec.Command("bash", filepath.Join(s.repo, "rdk-managed", "pipeline", "code-checks.sh"))
			cmd.Env = append(os.Environ(), s.env...)
			var out bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &out
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			var pids []string
			for _, f := range []string{"a.child", "a.pid", "b.pid"} {
				var pid string
				for range 100 {
					if pid = strings.TrimSpace(s.file(filepath.Join(s.repo, f))); pid != "" {
						break
					}
					time.Sleep(50 * time.Millisecond)
				}
				if pid == "" {
					t.Fatalf("%s was never written", f)
				}
				pids = append(pids, pid)
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() { _ = cmd.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(30 * time.Second):
				_ = cmd.Process.Kill()
				t.Fatal("the script did not stop")
			}
			if got, want := cmd.ProcessState.ExitCode(), 128+int(sig); got != want {
				t.Errorf("exit %d, want %d\n%s", got, want, out.String())
			}
			for _, pid := range pids {
				// A process that ended and that nobody has collected yet is a Z.
				stat, _ := exec.Command("ps", "-o", "stat=", "-p", pid).Output()
				if st := strings.TrimSpace(string(stat)); st != "" && !strings.HasPrefix(st, "Z") {
					t.Errorf("process %s still runs (%s)", pid, st)
				}
			}
			if left, _ := filepath.Glob(filepath.Join(s.tmp, "rdk-checks.*")); len(left) != 0 {
				t.Errorf("files are left: %v", left)
			}
		})
	}
}

// macOS has bash 3.2. This finds only the usual mistakes; CI has no such bash.
func TestCodeCheckScriptsUseNothingNewerThanBash32(t *testing.T) {
	t.Parallel()
	newer := regexp.MustCompile(`\b(mapfile|readarray|coproc)\b|\bwait -n|\b(declare|local|typeset) -[a-zA-Z]*[An]|\$\{[a-zA-Z_]+(\^|,)|&>>|\|&|;;?&|\bEPOCH|\$BASHPID|\$\{[^}]*@[QEPAKa]\}|\bsetsid\b|\btimeout \d|\breadlink -f|\brealpath\b|\bsha256sum\b|\bgrep -P|\bxargs -r|\bsed -i`)
	// curl's options, and the two places that have shasum for macOS beside it.
	allowed := strings.NewReplacer("--connect-timeout", "", "command -v sha256sum", "", "have=$(sha256sum <", "", "then sha256sum; else shasum -a 256;", "")
	files, _ := filepath.Glob("static/scripts/checks/*.sh")
	files = append(files, "static/scripts/code-checks.sh", "static/scripts/deploy-tests.sh", "static/scripts/browser-tests.sh", "static/scripts/tests-lib.sh", "static/scripts/packages-lib.sh", "static/scripts/typescript.sh", "static/scripts/lib.sh", "static/scripts/run-hook.sh", "static/scripts/checks-lib.sh", "static/scripts/install-tool.sh", "static/scripts/keep-issue.sh", "../../scripts/update-versions.sh")
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			if strings.HasSuffix(f, "/install-tool.sh") || strings.HasSuffix(f, "/checks/openapi.sh") || strings.HasSuffix(f, "/update-versions.sh") {
				line = allowed.Replace(line)
			}
			if m := newer.FindString(line); m != "" && !strings.HasPrefix(strings.TrimSpace(line), "#") {
				t.Errorf("%s:%d uses %q: %s", f, i+1, m, line)
			}
		}
	}
}

// rdk runs the script on itself, from where its source is, with a list of its own.
func TestTheScriptRunsOnAnyRepositoryWithAnExplicitList(t *testing.T) {
	t.Parallel()
	s := checksRepo(t, nil)
	script, err := filepath.Abs("static/scripts/code-checks.sh")
	if err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	gitIn(t, other, "init", "-q")
	if err := os.MkdirAll(filepath.Join(other, "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := testfile.Write(filepath.Join(other, "hooks", "check"), []byte("#!/bin/sh\necho \"mine in $PWD\"\nexit 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (int, string) {
		cmd := exec.Command(script, args...)
		cmd.Dir = other
		cmd.Env = append(os.Environ(), s.env...)
		out, _ := cmd.CombinedOutput()
		return cmd.ProcessState.ExitCode(), string(out)
	}
	// Relative to where it is run.
	if code, out := run("--root", ".", "go-test", "hook-check"); code != 1 ||
		!strings.Contains(out, "mine in "+other) || !strings.Contains(out, "passed  go-test: no go.mod") || !strings.Contains(out, "FAILED  hook-check (exit code 5)") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	// There is no list beside the source, so the names have to be given.
	if code, out := run("--root", "."); code == 0 || !strings.Contains(out, "name the checks") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

// --- hook-check ---

func TestTheProjectsOwnCheckIsAHook(t *testing.T) {
	t.Parallel()
	s := checksRepo(t, nil)
	if code, out := s.run("code-checks.sh", "hook-check"); code != 0 || !strings.Contains(out, "no hook hooks/check") {
		t.Errorf("missing: exit %d:\n%s", code, out)
	}
	s.write("hooks/check", "")
	if code, out := s.run("code-checks.sh", "hook-check"); code != 0 || !strings.Contains(out, "is empty, so it was skipped") {
		t.Errorf("empty: exit %d:\n%s", code, out)
	}
	s.write("hooks/check", "#!/bin/sh\nexit 0\n")
	if code, out := s.run("code-checks.sh", "hook-check"); code == 0 || !strings.Contains(out, "not executable") {
		t.Errorf("not executable: exit %d:\n%s", code, out)
	}
	s.exe("hooks/check", "#!/bin/sh\necho \"in $PWD\"\nexit 6\n")
	if code, out := s.run("code-checks.sh", "hook-check"); code != 6 || !strings.Contains(out, "in "+s.repo) || !strings.Contains(out, "hooks/check, did not pass (exit code 6)") {
		t.Errorf("failing: exit %d:\n%s", code, out)
	}
	s.set("GITHUB_ACTIONS=true")
	if code, out := s.run("code-checks.sh", "hook-check"); code != 6 || !strings.Contains(out, "::error::this repository's own check, hooks/check, did not pass") {
		t.Errorf("in the pipeline: exit %d: %s", code, out)
	}
}

// --- go-test ---

const fakeGoTest = `#!/bin/sh
echo "$(basename "$PWD"): go $*" >> "$CALLS"
case "$1:$FAKE_GO_FAIL" in
list:*) [ -e empty ] || echo example.com/x ;;
build:build) echo "x.go:1: $FAKE_GO_SAYS"; exit 1 ;;
test:test) echo "--- FAIL: TestX"; exit 1 ;;
esac
`

func goTestRepo(t *testing.T, files ...string) *sandbox {
	t.Helper()
	s := checksRepo(t, nil)
	if err := testfile.Write(filepath.Join(s.bin, "go"), []byte(fakeGoTest), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		s.write(f, "module x\n")
	}
	return s
}

func TestGoTestCoversEveryModule(t *testing.T) {
	t.Parallel()
	s := goTestRepo(t, "go.mod", "contract/go.mod", "a b/typekit/go.mod", "x/testdata/m/go.mod", "testdata/go.mod", "vendor/v/go.mod", "ignored/go.mod", "gone/go.mod")
	s.write(".gitignore", "ignored/\n")
	gitIn(t, s.repo, "add", "-A")
	s.write("untracked/go.mod", "module x\n")
	if err := os.RemoveAll(filepath.Join(s.repo, "gone")); err != nil {
		t.Fatal(err)
	}
	code, out := s.run("code-checks.sh", "go-test")
	if code != 0 || !strings.HasSuffix(out, "3 Go modules build, and their tests pass\n") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	var want string
	for _, m := range []string{"typekit", "contract", filepath.Base(s.repo)} {
		want += m + ": go list ./...\n" + m + ": go build -o /dev/null ./...\n" + m + ": go mod tidy -diff\n" + m + ": go mod verify\n" + m + ": go test -race ./...\n"
	}
	if got := s.log(); got != want {
		t.Errorf("calls:\n%swant:\n%s", got, want)
	}
}

func TestGoTestDoesNotPassOverAStrangeName(t *testing.T) {
	t.Parallel()
	s := goTestRepo(t, "a\nb/go.mod", "ok/go.mod")
	gitIn(t, s.repo, "add", "-A")
	if code, out := s.run("code-checks.sh", "go-test"); code == 0 || !strings.Contains(out, "a name that this cannot read") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func TestGoTestWithoutAModulePassesAndSaysSo(t *testing.T) {
	t.Parallel()
	s := goTestRepo(t)
	code, out := s.run("code-checks.sh", "go-test")
	if code != 0 || !strings.Contains(out, "no go.mod is tracked by git, so there are no Go tests to run") || s.log() != "" {
		t.Errorf("exit %d:\n%s%s", code, out, s.log())
	}
}

func TestGoTestFailures(t *testing.T) {
	t.Parallel()
	s := goTestRepo(t, "a/go.mod", "b/go.mod")
	gitIn(t, s.repo, "add", "-A")

	s.set("FAKE_GO_FAIL=test")
	code, out := s.run("code-checks.sh", "go-test")
	if code != 1 || strings.Count(out, "--- FAIL: TestX") != 2 || !strings.Contains(out, "error: these Go modules failed: a/go.mod b/go.mod\n") {
		t.Errorf("tests that fail, in both modules: exit %d:\n%s", code, out)
	}

	// The tests would only say the same again.
	s.set("FAKE_GO_FAIL=build", "FAKE_GO_SAYS=syntax error")
	_ = os.Remove(s.calls)
	code, out = s.run("code-checks.sh", "go-test")
	if code != 1 || !strings.Contains(out, "x.go:1: syntax error") || strings.Contains(s.log(), "go test") || strings.Contains(out, "rdk apply") {
		t.Errorf("a build that fails: exit %d:\n%s", code, out)
	}

	for _, says := range []string{"no required module provides package y; to add it:", "missing go.sum entry for module providing package y", "package x/handlers/y is not in std"} {
		s.set("FAKE_GO_SAYS=" + says)
		if code, out = s.run("code-checks.sh", "go-test"); code != 1 || !strings.Contains(out, "run rdk apply") || !strings.Contains(out, "go mod tidy") {
			t.Errorf("%s: exit %d, want advice:\n%s", says, code, out)
		}
	}
}

// go.mod is there from rdk init, before the first Lambda is.
func TestGoTestOfAModuleWithNoPackages(t *testing.T) {
	t.Parallel()
	s := goTestRepo(t, "go.mod", "empty")
	gitIn(t, s.repo, "add", "-A")
	code, out := s.run("code-checks.sh", "go-test")
	if code != 0 || !strings.Contains(out, "has no Go packages yet") || !strings.Contains(out, "run rdk apply") || strings.Contains(s.log(), "go test") || !strings.HasSuffix(out, "these Go modules have no packages yet: go.mod\n") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func TestGoTestNeedsGoAndGit(t *testing.T) {
	t.Parallel()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	for _, missing := range []string{"go", "git"} {
		s := goTestRepo(t, "go.mod")
		gitIn(t, s.repo, "add", "-A")
		// A PATH with only what the scripts use, less the one.
		bin := t.TempDir()
		for _, tool := range []string{"bash", "env", "dirname", "git", "mktemp", "rm", "cat", "sort"} {
			if p, err := exec.LookPath(tool); err == nil && tool != missing {
				if err := os.Symlink(p, filepath.Join(bin, tool)); err != nil {
					t.Fatal(err)
				}
			}
		}
		cmd := exec.Command(bash, filepath.Join(s.repo, "rdk-managed", "pipeline", "code-checks.sh"), "go-test")
		cmd.Env = append(os.Environ(), append(s.env, "PATH="+bin)...)
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), missing+" is not installed") {
			t.Errorf("without %s: %v\n%s", missing, err, out)
		}
	}
}

func TestGoTestFailsOutsideARepository(t *testing.T) {
	t.Parallel()
	s := goTestRepo(t, "go.mod")
	if err := os.RemoveAll(filepath.Join(s.repo, ".git")); err != nil {
		t.Fatal(err)
	}
	s.set("GIT_CEILING_DIRECTORIES=" + filepath.Dir(s.repo))
	if code, out := s.run("code-checks.sh", "go-test"); code == 0 || !strings.Contains(out, "git could not list") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

// With the real Go: a fake cannot show that a race is found, or that no program is left.
func TestGoTestWithTheRealGo(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the scripts are for Linux and macOS")
	}
	s := checksRepo(t, nil)
	if err := os.Remove(filepath.Join(s.bin, "go")); err != nil {
		t.Fatal(err)
	}
	s.write("go.mod", "module example.com/x\n\ngo 1.24\n")
	s.write("main.go", "package main\n\nfunc add(a, b int) int { return a + b }\n\nfunc main() {}\n")
	const test = "package main\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n%s}\n"
	s.write("main_test.go", fmt.Sprintf(test, "\tif add(1, 2) != 3 {\n\t\tt.Fatal()\n\t}\n"))
	gitIn(t, s.repo, "add", "-A")
	if code, out := s.run("code-checks.sh", "go-test"); code != 0 || !strings.Contains(out, "1 Go module builds, and its tests pass") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	if out, err := exec.Command("git", "-C", s.repo, "status", "--porcelain").Output(); err != nil || strings.Contains(string(out), "??") {
		t.Errorf("the check left files: %v\n%s", err, out)
	}
	s.write("main_test.go", fmt.Sprintf(test, "\tn, done := 0, make(chan bool)\n\tgo func() { n++; done <- true }()\n\tn++\n\t<-done\n\t_ = n\n"))
	if code, out := s.run("code-checks.sh", "go-test"); code != 1 || !strings.Contains(out, "DATA RACE") {
		t.Errorf("a race: exit %d:\n%s", code, out)
	}
	s.write("main.go", "package main\n\nfunc main() { undefined() }\n")
	if code, out := s.run("code-checks.sh", "go-test"); code != 1 || !strings.Contains(out, "undefined: undefined") {
		t.Errorf("a build that fails: exit %d:\n%s", code, out)
	}
}
