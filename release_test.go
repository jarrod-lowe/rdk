package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
)

// scripts/release.sh runs for real here, in a clone of a bare repository that stands
// for GitHub. Only gh, go and sleep are fakes, first on PATH: gh makes the tag as
// GitHub does, and go installs a fake rdk. So these tests show what the script asks
// for, and never that GitHub or Go's proxy agrees.
const fakeReleaseGH = `#!/usr/bin/env bash
printf 'gh %s\n' "$*" >>"$FAKE_LOG"
if [ "$1" = api ]; then
  case "${FAKE_RELEASE:-}" in
  there) exit ;;
  away) echo "gh: Bad Gateway (HTTP 502)" >&2; exit 1 ;;
  *) echo "gh: Not Found (HTTP 404)" >&2; exit 1 ;;
  esac
fi
[ "${FAKE_GH:-}" != refuse ] || { echo "HTTP 403" >&2; exit 1; }
git --git-dir="$FAKE_ORIGIN" tag "$3" "${FAKE_TARGET:-$GITHUB_SHA}"
[ "${FAKE_GH:-}" != timeout ] || { echo "HTTP 502" >&2; exit 1; }
`

const fakeReleaseGo = `#!/usr/bin/env bash
printf 'go %s GOPRIVATE=%s\n' "$*" "${GOPRIVATE:-}" >>"$FAKE_LOG"
v=${2##*@}
[ "$v" != "${FAKE_UNKNOWN:-}" ] || { echo "${FAKE_ERROR:-unknown revision $v}" >&2; exit 1; }
[ "$v" != "$GITHUB_SHA" ] || v=v0.1.1-0.20270101000000-${v:0:12}
mkdir -p "$GOBIN"
cat >"$GOBIN/rdk" <<EOF
#!/usr/bin/env bash
[ "\$1" != version ] || { echo "rdk version ${FAKE_SAYS:-$v}"; exit; }
echo "$v apply \${PWD##*/}" >>"$FAKE_LOG"
case " ${FAKE_REFUSES:-} " in *" $v:\${PWD##*/} "* | *" $v:all "*) echo refused; exit 1 ;; esac
mkdir -p rdk-managed/pipeline
printf 'echo "check \${PWD##*/}" >>"\$FAKE_LOG"; exit \${FAKE_CHECK:-0}\n' >rdk-managed/pipeline/check.sh
EOF
chmod +x "$GOBIN/rdk"
`

type releaseSandbox struct {
	t                         *testing.T
	repo, origin, sha, logged string
	env                       []string
}

func newReleaseSandbox(t *testing.T) *releaseSandbox {
	t.Helper()
	dir := t.TempDir()
	s := &releaseSandbox{t: t, repo: filepath.Join(dir, "repo"), origin: filepath.Join(dir, "origin.git"), logged: filepath.Join(dir, "log")}
	script, err := os.ReadFile("scripts/release.sh")
	if err != nil {
		t.Fatal(err)
	}
	for p, content := range map[string]string{
		"scripts/release.sh":                          string(script),
		"docs/releases/v0.2.0.md":                     "What is new.\n",
		"upgrade_test.go":                             "package main\n\nconst previousRdk = \"v0.1.0\"\n",
		"testdata/golden/one/rdk/config.yaml":         "a",
		"testdata/golden/one/want/pipeline/check.sh":  "",
		"testdata/golden/two/rdk/config.yaml":         "a",
		"testdata/golden/two/filled/terraform/x.tf":   "",
		"testdata/golden/two/go.mod":                  "module x\n",
		"testdata/golden/two/want/pipeline/check.sh":  "",
		"testdata/golden/no-pipeline/rdk/config.yaml": "a",
	} {
		s.write(p, content)
	}
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"gh": fakeReleaseGH, "go": fakeReleaseGo, "sleep": "#!/bin/sh\n"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s.git("init", "-q", "-b", "main")
	s.git("init", "-q", "--bare", "-b", "main", s.origin)
	s.git("remote", "add", "origin", s.origin)
	s.commit()
	s.git("push", "-q", "origin", "main:refs/tags/v0.1.0")
	s.commit()
	s.git("push", "-q", "origin", "main")
	s.env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "GOPRIVATE=", "GITHUB_STEP_SUMMARY=",
		"VERSION=v0.2.0", "GITHUB_REF=refs/heads/main", "GITHUB_REPOSITORY=acme/rdk", "GITHUB_SHA="+s.sha,
		"FAKE_LOG="+s.logged, "FAKE_ORIGIN="+s.origin)
	return s
}

func (s *releaseSandbox) write(p, content string) {
	s.t.Helper()
	p = filepath.Join(s.repo, p)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

func (s *releaseSandbox) git(args ...string) string {
	s.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = s.repo
	out, err := cmd.CombinedOutput()
	if err != nil {
		s.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (s *releaseSandbox) commit() {
	s.git("add", "-A")
	s.git("-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "x")
	s.sha = s.git("rev-parse", "HEAD")
}

// run runs a step and returns whether it passed, what it printed and what it called.
func (s *releaseSandbox) run(step string, env ...string) (bool, string, string) {
	s.t.Helper()
	os.Remove(s.logged)
	cmd := exec.Command("bash", filepath.Join(s.repo, "scripts", "release.sh"), step)
	cmd.Env = append(s.env, env...)
	out, err := cmd.CombinedOutput()
	log, _ := os.ReadFile(s.logged)
	return err == nil, string(out), string(log)
}

func TestReleaseChecks(t *testing.T) {
	previous := func(v string) func(*releaseSandbox) {
		return func(s *releaseSandbox) { s.write("upgrade_test.go", "const previousRdk = \""+v+"\"\n") }
	}
	tag := func(v string) func(*releaseSandbox) {
		return func(s *releaseSandbox) { s.git("push", "-q", "origin", "main:refs/tags/"+v) }
	}
	notes := func(v string) func(*releaseSandbox) {
		return func(s *releaseSandbox) { s.write("docs/releases/"+v+".md", "x\n") }
	}
	for name, tt := range map[string]struct {
		version string
		change  func(*releaseSandbox)
		env     string
		want    string // empty: it can be published
	}{
		"a minor version":         {},
		"a patch":                 {version: "v0.1.1", change: notes("v0.1.1")},
		"numbers, not text":       {version: "v0.10.0", change: func(s *releaseSandbox) { notes("v0.10.0")(s); tag("v0.9.0")(s); previous("v0.9.0")(s) }},
		"v1":                      {version: "v1.0.0", change: notes("v1.0.0")},
		"its prerelease is there": {change: tag("v0.2.0-rc.1")},
		"another kind of tag":     {change: tag("nightly")},
		"no v":                    {version: "0.2.0", want: "is not a version to release"},
		"two numbers":             {version: "v0.2", want: "is not a version to release"},
		"a leading zero":          {version: "v0.02.0", want: "is not a version to release"},
		"a prerelease":            {version: "v0.2.0-rc.1", want: "is not a version to release"},
		"shell text":              {version: "v0.2.0$(touch pwned)", want: "is not a version to release"},
		"a second line":           {version: "v0.2.0\n::warning::x", want: `$'v0.2.0\n::warning::x' is not`},
		"v2":                      {version: "v2.0.0", want: "Go needs the major version in the module's path"},
		"v10":                     {version: "v10.0.0", want: "Go needs the major version in the module's path"},
		"published already":       {version: "v0.1.0", want: "v0.1.0 is published already"},
		"lower":                   {version: "v0.0.9", want: "v0.0.9 is lower than v0.1.0"},
		"lower than a prerelease": {change: tag("v0.3.0-rc.1"), want: "v0.2.0 is lower than v0.3.0"},
		"another branch":          {env: "GITHUB_REF=refs/heads/other", want: "from main only, and this was started on refs/heads/other"},
		"a tag":                   {env: "GITHUB_REF=refs/tags/main", want: "from main only"},
		"main has moved": {change: func(s *releaseSandbox) {
			s.commit()
			s.git("push", "-q", "origin", "main")
		}, want: "main has moved from"},
		"no notes":                {version: "v0.3.0", want: "docs/releases/v0.3.0.md is missing or empty"},
		"empty notes":             {change: func(s *releaseSandbox) { s.write("docs/releases/v0.2.0.md", " \n\n") }, want: "is missing or empty"},
		"previousRdk is old":      {change: tag("v0.1.1"), want: "previousRdk in upgrade_test.go is v0.1.0, and the last release is v0.1.1: raise it"},
		"previousRdk is a commit": {change: previous("v0.0.0-20261226103424-0c89a2035333"), want: "the last release is v0.1.0"},
		"no previousRdk":          {change: func(s *releaseSandbox) { s.write("upgrade_test.go", "") }, want: "is not found"},
		"GitHub is away":          {change: func(s *releaseSandbox) { s.git("remote", "set-url", "origin", "/nowhere") }, want: "from GitHub: run the job again"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newReleaseSandbox(t)
			if tt.change != nil {
				tt.change(s)
			}
			env := []string{tt.env}
			if tt.version != "" {
				env = append(env, "VERSION="+tt.version)
			}
			// `publish` has to refuse whatever `check` refuses, as time passes between them.
			for _, step := range []string{"check", "publish"} {
				ok, out, log := s.run(step, env...)
				if tt.want == "" {
					if !ok {
						t.Errorf("%s fails:\n%s", step, out)
					}
					continue
				}
				if ok || !strings.Contains(out, "::error::") || !strings.Contains(out, tt.want) {
					t.Errorf("%s: passed: %v, want %q:\n%s", step, ok, tt.want, out)
				}
				if log != "" {
					t.Errorf("%s went on after the error: %s", step, log)
				}
			}
			if _, err := os.Stat(filepath.Join(s.repo, "pwned")); err == nil {
				t.Error("the version ran as shell text")
			}
		})
	}
}

func TestReleaseCheckShowsTheNotesAndPublishesNothing(t *testing.T) {
	s := newReleaseSandbox(t)
	summary := filepath.Join(t.TempDir(), "summary")
	ok, out, log := s.run("check", "GITHUB_STEP_SUMMARY="+summary)
	if !ok || log != "" {
		t.Errorf("passed: %v, called %q:\n%s", ok, log, out)
	}
	if got, _ := os.ReadFile(summary); !strings.Contains(string(got), "Ready: v0.2.0, from "+s.sha) || !strings.Contains(string(got), "What is new.") {
		t.Errorf("the summary is %q", got)
	}
	if tags := s.git("ls-remote", "--tags", "origin"); strings.Contains(tags, "v0.2.0") {
		t.Errorf("a check made a tag: %s", tags)
	}
}

func TestReleasePublish(t *testing.T) {
	const once = "gh release create v0.2.0 --repo acme/rdk --target "
	for name, tt := range map[string]struct {
		env  string
		want []string
	}{
		"published":                      {"", []string{"Published v0.2.0 from "}},
		"refused":                        {"FAKE_GH=refuse", []string{"HTTP 403", "nothing was published"}},
		"an error after it is published": {"FAKE_GH=timeout", []string{"v0.2.0 IS published", "Re-run failed jobs", "Do not move or delete the tag"}},
		"the tag is elsewhere":           {"FAKE_TARGET=other", []string{"v0.2.0 IS published, but its tag is at", "release a new version"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newReleaseSandbox(t)
			first := s.sha
			s.commit()
			s.git("push", "-q", "origin", "main")
			env := []string{"GITHUB_SHA=" + s.sha, strings.Replace(tt.env, "other", first, 1)}
			ok, out, log := s.run("publish", env...)
			if ok != (tt.env == "") {
				t.Errorf("passed: %v", ok)
			}
			for _, want := range tt.want {
				if !strings.Contains(out, want) {
					t.Errorf("it does not say %q:\n%s", want, out)
				}
			}
			if want := once + s.sha + " --title v0.2.0 --notes-file docs/releases/v0.2.0.md\n"; log != want {
				t.Errorf("called\n%swant\n%s", log, want)
			}
			if tt.env == "" && !strings.Contains(s.git("ls-remote", "--tags", "origin"), s.sha+"\trefs/tags/v0.2.0") {
				t.Error("the tag is not at the commit")
			}
		})
	}
}

// Re-run failed jobs, after GitHub published but answered with an error.
func TestReleasePublishAgain(t *testing.T) {
	for name, tt := range map[string]struct {
		elsewhere bool // the tag is at another commit
		release   string
		ok        bool
		want      string
	}{
		"all is there":           {false, "there", true, "v0.2.0 was published already, from "},
		"the tag has no release": {false, "", false, "it has no release. Make the release by hand for that tag"},
		"GitHub is away":         {false, "away", false, "GitHub does not say whether its release is there: run this job again"},
		"the tag is elsewhere":   {true, "there", false, "v0.2.0 is published already, and a version is never changed"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newReleaseSandbox(t)
			s.git("push", "-q", "origin", "main:refs/tags/v0.2.0")
			// main moves on meanwhile, which must not stop it.
			first := s.sha
			s.commit()
			s.git("push", "-q", "origin", "main")
			sha := first
			if tt.elsewhere {
				sha = s.sha
			}
			ok, out, log := s.run("publish", "GITHUB_SHA="+sha, "FAKE_RELEASE="+tt.release)
			if ok != tt.ok || !strings.Contains(out, tt.want) {
				t.Errorf("passed: %v, want %q:\n%s", ok, tt.want, out)
			}
			if strings.Contains(log, "gh release create") {
				t.Errorf("it published again: %s", log)
			}
		})
	}
}

func TestReleaseVerify(t *testing.T) {
	const module = "go install github.com/jarrod-lowe/rdk@"
	for name, tt := range map[string]struct {
		step string
		env  []string
		ok   bool
		want string
		log  []string
	}{
		"verify": {"verify", nil, true, "rdk v0.2.0 installs, and upgrades 2 projects from rdk v0.1.0", []string{
			module + "v0.1.0 GOPRIVATE=\n", module + "v0.2.0 GOPRIVATE=\n",
			"v0.1.0 apply one\nv0.2.0 apply one\ncheck one\nv0.1.0 apply two\nv0.2.0 apply two\ncheck two\n"}},
		// The commit must not go into Go's public proxy.
		"rehearse":                      {"rehearse", nil, true, "upgrades 2 projects", []string{"@{sha} GOPRIVATE=github.com/jarrod-lowe/rdk\n", "check two"}},
		"it uses something new":         {"verify", []string{"FAKE_REFUSES=v0.1.0:one"}, true, "refuses the project one, so its upgrade is not tried", []string{"check two"}},
		"it is all new":                 {"verify", []string{"FAKE_REFUSES=v0.1.0:all"}, false, "refuses every golden project", nil},
		"not found yet":                 {"verify", []string{"FAKE_UNKNOWN=v0.2.0"}, false, "Go cannot find v0.2.0 yet. Wait 30 minutes", nil},
		"not in the list of hashes yet": {"verify", []string{"FAKE_UNKNOWN=v0.2.0", "FAKE_ERROR=verifying module: reading https://sum.golang.org/lookup/x: 404 Not Found"}, false, "Go cannot find v0.2.0 yet. Wait 30 minutes", nil},
		"cannot be installed":           {"verify", []string{"FAKE_UNKNOWN=v0.2.0", "FAKE_ERROR=build failed"}, false, "cannot install github.com/jarrod-lowe/rdk@v0.2.0, in five tries", nil},
		"the last release is not found": {"verify", []string{"FAKE_UNKNOWN=v0.1.0"}, false, "cannot install github.com/jarrod-lowe/rdk@v0.1.0, in five tries", nil},
		"says another version":          {"verify", []string{"FAKE_SAYS=v0.1.9"}, false, "calls itself v0.1.9", nil},
		"cannot be applied":             {"verify", []string{"FAKE_REFUSES=v0.2.0:two"}, false, "cannot be applied to the project two", nil},
		"the check fails":               {"verify", []string{"FAKE_CHECK=1"}, false, "fails the pipeline's check", nil},
	} {
		t.Run(name, func(t *testing.T) {
			s := newReleaseSandbox(t)
			ok, out, log := s.run(tt.step, tt.env...)
			if ok != tt.ok || !strings.Contains(out, tt.want) {
				t.Errorf("passed: %v, want %q:\n%s", ok, tt.want, out)
			}
			for _, want := range tt.log {
				if !strings.Contains(log, strings.Replace(want, "{sha}", s.sha, 1)) {
					t.Errorf("it did not do %q:\n%s", want, log)
				}
			}
		})
	}
}

// The parts of the workflow that must not be lost in an edit.
func TestReleaseWorkflow(t *testing.T) {
	b, err := os.ReadFile(".github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	type permissions map[string]string
	var w struct {
		On struct {
			Dispatch struct {
				Inputs map[string]struct{ Default any }
			} `yaml:"workflow_dispatch"`
		}
		Permissions permissions
		Jobs        map[string]struct {
			Needs       any
			If          string
			Uses        string
			Permissions permissions
			Steps       []struct{ Run string }
		}
	}
	if err := yaml.Unmarshal(b, &w); err != nil {
		t.Fatal(err)
	}
	if w.On.Dispatch.Inputs["dry_run"].Default != true {
		t.Error("dry_run is not on by default")
	}
	if len(w.Permissions) != 1 || w.Permissions["contents"] != "read" {
		t.Errorf("the workflow's permissions are %v", w.Permissions)
	}
	for name, j := range w.Jobs {
		if (len(j.Permissions) > 0) != (name == "publish") {
			t.Errorf("the job %s has the permissions %v", name, j.Permissions)
		}
		for _, s := range j.Steps {
			if strings.Contains(s.Run, "${{") {
				t.Errorf("the job %s puts an expression into shell text: %s", name, s.Run)
			}
		}
	}
	p := w.Jobs["publish"]
	if p.If != "${{ !inputs.dry_run }}" || len(p.Permissions) != 1 || p.Permissions["contents"] != "write" {
		t.Errorf("publish has if %q and permissions %v", p.If, p.Permissions)
	}
	if needs, _ := p.Needs.([]any); len(needs) != 2 || needs[0] != "check" || needs[1] != "test" {
		t.Errorf("publish needs %v", p.Needs)
	}
	if w.Jobs["test"].Uses != "./.github/workflows/ci.yml" || w.Jobs["verify"].Needs != "publish" {
		t.Errorf("test uses %q, and verify needs %v", w.Jobs["test"].Uses, w.Jobs["verify"].Needs)
	}
}

func TestLintTheReleaseWorkflow(t *testing.T) {
	workflows, err := filepath.Glob(".github/workflows/*.yml")
	if err != nil || len(workflows) < 2 {
		t.Fatalf("found the workflows %v (%v)", workflows, err)
	}
	for tool, args := range map[string][]string{"actionlint": append([]string{"-no-color"}, workflows...), "shellcheck": {"scripts/release.sh"}} {
		path, err := exec.LookPath(tool)
		if err != nil {
			t.Logf("%s is not installed; CI has it", tool)
			continue
		}
		if out, err := exec.Command(path, args...).CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", tool, err, out)
		}
	}
}
