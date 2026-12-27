package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"

	"github.com/jarrod-lowe/rdk/internal/testkit"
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
if [ "$v" = v0.1.0 ] && grep -qsx 'type: prod' rdk/env.yaml; then echo refused; exit 1; fi
if [ "$v" != v0.1.0 ] && grep -qsx 'type: production' rdk/env.yaml; then echo refused; exit 1; fi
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
		"docs/releases/SERIES":                        "0.2\n",
		"docs/releases/v0.2.md":                       "What is new.\n",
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
		if err := testkit.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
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
		"GITHUB_RUN_NUMBER=7", "DRY_RUN=", "GITHUB_REF=refs/heads/main", "GITHUB_REPOSITORY=acme/rdk", "GITHUB_SHA="+s.sha,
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

// notes writes the notes of the series, or takes the file away if there are none.
func (s *releaseSandbox) notes(content string) {
	s.t.Helper()
	s.write("docs/releases/v0.2.md", content)
	if content == "" {
		if err := os.Remove(filepath.Join(s.repo, "docs/releases/v0.2.md")); err != nil {
			s.t.Fatal(err)
		}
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
	t.Parallel()
	tag := func(v string) func(*releaseSandbox) {
		return func(s *releaseSandbox) { s.git("push", "-q", "origin", "main~1:refs/tags/"+v) }
	}
	file := func(p, content string) func(*releaseSandbox) {
		return func(s *releaseSandbox) { s.write(p, content) }
	}
	series := func(v string) func(*releaseSandbox) { return file("docs/releases/SERIES", v) }
	const run = "GITHUB_RUN_NUMBER="
	for name, tt := range map[string]struct {
		change    func(*releaseSandbox)
		env       string
		want      string // the error, or the version if it can be published
		published bool
	}{
		"the first of a series":   {want: "v0.2.7", published: true},
		"a later one":             {change: tag("v0.2.6"), want: "v0.2.7", published: true},
		"numbers, not text":       {change: tag("v0.2.9"), env: run + "10", want: "v0.2.10", published: true},
		"v1":                      {change: series("1.0\n"), want: "v1.0.7", published: true},
		"its prerelease is there": {change: tag("v0.2.7-rc.1"), want: "v0.2.7", published: true},
		"another kind of tag":     {change: tag("nightly"), want: "v0.2.7", published: true},
		"no notes":                {change: file("docs/releases/v0.2.md", ""), want: "v0.2.7", published: true},
		"previousRdk is old":      {change: tag("v0.1.1"), want: "v0.2.7", published: true},
		"no series":               {change: func(s *releaseSandbox) { os.Remove(filepath.Join(s.repo, "docs/releases/SERIES")) }, want: "docs/releases/SERIES, which has the series of the version, is missing"},
		"an empty series":         {change: series(""), want: "has '', which is not a series"},
		"a whole version":         {change: series("0.2.0\n"), want: "has 0.2.0, which is not a series: write it as X.Y"},
		"a v":                     {change: series("v0.2\n"), want: "is not a series"},
		"a leading zero":          {change: series("0.02\n"), want: "is not a series"},
		"Windows line ends":       {change: series("0.2\r\n"), want: `has $'0.2\r', which is not a series`},
		"shell text":              {change: series("0.2$(touch pwned)"), want: "is not a series"},
		"a second line":           {change: series("0.2\n::warning::x"), want: `has $'0.2\n::warning::x', which`},
		"v2":                      {change: series("2.0"), want: "Go needs the major version in the module's path"},
		"v10":                     {change: series("10.0"), want: "Go needs the major version in the module's path"},
		"not a number of a run":   {env: run + "x", want: "is not the number of a run"},
		"the series is lower":     {change: series("0.0"), want: "v0.0.7 is not higher than v0.1.0, which has a tag"},
		"the runs count from 1":   {change: tag("v0.2.30"), want: "v0.2.7 is not higher than v0.2.30, which has a tag. If a later run was published, start a new one. If the runs count from 1 again, or the series was lowered, raise the series in docs/releases/SERIES"},
		"lower than a prerelease": {change: tag("v0.3.0-rc.1"), want: "v0.2.7 is not higher than v0.3.0-rc.1, which has a tag"},
		"its tag is elsewhere":    {change: tag("v0.2.7"), want: "v0.2.7 is not higher than v0.2.7"},
		"nothing new":             {change: func(s *releaseSandbox) { s.git("push", "-q", "origin", "main:refs/tags/v0.2.6") }, want: "there is nothing new to release: v0.2.6 was published from the same commit"},
		"nothing new since a tag -a": {change: func(s *releaseSandbox) {
			s.git("-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "tag.gpgsign=false", "tag", "-a", "-m", "x", "v0.2.6")
			s.git("push", "-q", "origin", "v0.2.6")
		}, want: "there is nothing new to release"},
		"no release before it": {change: func(s *releaseSandbox) { s.git("push", "-q", "origin", ":refs/tags/v0.1.0") }, want: "no tag of a release before v0.2.7"},
		"another branch":       {env: "GITHUB_REF=refs/heads/other", want: "from main only, and this was started on refs/heads/other"},
		"a tag":                {env: "GITHUB_REF=refs/tags/main", want: "from main only"},
		"main has moved": {change: func(s *releaseSandbox) {
			s.commit()
			s.git("push", "-q", "origin", "main")
		}, want: "main has moved from"},
		"GitHub is away": {change: func(s *releaseSandbox) { s.git("remote", "set-url", "origin", "/nowhere") }, want: "from GitHub: run the job again"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newReleaseSandbox(t)
			if tt.change != nil {
				tt.change(s)
			}
			// `publish` has to refuse whatever `check` refuses, as time passes between them.
			for _, step := range []string{"check", "publish"} {
				ok, out, log := s.run(step, tt.env)
				if tt.published {
					if !ok || !strings.Contains(out, tt.want+" can be published from "+s.sha) {
						t.Errorf("%s: passed: %v, want %s:\n%s", step, ok, tt.want, out)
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
				t.Error("the series ran as shell text")
			}
		})
	}
}

func TestReleaseCheckShowsTheNotesAndPublishesNothing(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		tag, notes, dry string
		want, not       []string
	}{
		"a practice run": {"", "What is new.\n", "true",
			[]string{"# rdk v0.2.7\n", "practice run", "**The real run has a higher number**: v0.2.8", "first release of v0.2", "What is new.", "It cannot be shown here", "/compare/v0.1.0..."}, []string{"Warning"}},
		"a real run": {"", "What is new.\n", "false",
			[]string{"# rdk v0.2.7\n", "This run publishes v0.2.7"}, []string{"Warning", "practice"}},
		"a later one": {"v0.2.6", "What is new.\n", "true",
			[]string{"a link to docs/releases/v0.2.md", "raise previousRdk in upgrade_test.go"}, []string{"What is new."}},
		"no notes": {"", "", "true",
			[]string{"**Warning:** docs/releases/v0.2.md is missing or empty"}, []string{"Before the list"}},
		"empty notes": {"", " \n\n", "true",
			[]string{"**Warning:** docs/releases/v0.2.md is missing or empty"}, []string{"Before the list"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newReleaseSandbox(t)
			s.notes(tt.notes)
			if tt.tag != "" {
				s.git("push", "-q", "origin", "main~1:refs/tags/"+tt.tag)
			}
			before := s.git("ls-remote", "origin")
			summary := filepath.Join(t.TempDir(), "summary")
			ok, out, log := s.run("check", "GITHUB_STEP_SUMMARY="+summary, "DRY_RUN="+tt.dry)
			if !ok || log != "" {
				t.Errorf("passed: %v, called %q:\n%s", ok, log, out)
			}
			b, _ := os.ReadFile(summary)
			got := string(b)
			if !strings.HasPrefix(got, "# rdk v0.2.7\n") {
				t.Errorf("the version is not at the top of %q", got)
			}
			for _, want := range tt.want {
				if !strings.Contains(got, want) {
					t.Errorf("the summary does not say %q:\n%s", want, got)
				}
			}
			for _, not := range tt.not {
				if strings.Contains(got, not) {
					t.Errorf("the summary says %q:\n%s", not, got)
				}
			}
			if strings.Contains(got, "Warning") != strings.Contains(out, "::warning::") {
				t.Errorf("a warning is only in one place:\n%s", out)
			}
			if after := s.git("ls-remote", "origin"); after != before {
				t.Errorf("a check changed GitHub: %s", after)
			}
		})
	}
}

// What gh is given for the notes. It puts GitHub's list after our own text.
func TestReleaseNotes(t *testing.T) {
	t.Parallel()
	const list = " --title v0.2.7 --generate-notes --notes-start-tag "
	for name, tt := range map[string]struct{ tag, notes, want string }{
		"the first of a series": {"", "x\n", list + "v0.1.0 --notes-file docs/releases/v0.2.md\n"},
		"a later one":           {"v0.2.6", "x\n", list + "v0.2.6 --notes [The notes of v0.2](https://github.com/jarrod-lowe/rdk/blob/v0.2.7/docs/releases/v0.2.md) are for"},
		"no notes":              {"", "", list + "v0.1.0 --notes [What changed since v0.1.0](https://github.com/jarrod-lowe/rdk/compare/v0.1.0...v0.2.7)\n"},
		"empty notes":           {"", "\n", list + "v0.1.0 --notes [What changed since v0.1.0](https://github.com/jarrod-lowe/rdk/compare/v0.1.0...v0.2.7)\n"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newReleaseSandbox(t)
			s.notes(tt.notes)
			if tt.tag != "" {
				s.git("push", "-q", "origin", "main~1:refs/tags/"+tt.tag)
			}
			if ok, out, log := s.run("publish"); !ok || !strings.Contains(log, tt.want) {
				t.Errorf("passed: %v, called\n%swant\n%s\n%s", ok, log, tt.want, out)
			}
		})
	}
}

func TestReleasePublish(t *testing.T) {
	t.Parallel()
	const once = "gh release create v0.2.7 --repo acme/rdk --target "
	for name, tt := range map[string]struct {
		env  string
		want []string
	}{
		"published":                      {"", []string{"Published v0.2.7 from "}},
		"refused":                        {"FAKE_GH=refuse", []string{"HTTP 403", "nothing was published"}},
		"an error after it is published": {"FAKE_GH=timeout", []string{"v0.2.7 IS published", "Re-run failed jobs", "Do not move or delete the tag"}},
		"the tag is elsewhere":           {"FAKE_TARGET=other", []string{"v0.2.7 IS published, but its tag is at", "release a new version"}},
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
			if want := once + s.sha + " --title v0.2.7 --generate-notes --notes-start-tag v0.1.0 --notes-file docs/releases/v0.2.md\n"; log != want {
				t.Errorf("called\n%swant\n%s", log, want)
			}
			if tt.env == "" && !strings.Contains(s.git("ls-remote", "--tags", "origin"), s.sha+"\trefs/tags/v0.2.7") {
				t.Error("the tag is not at the commit")
			}
		})
	}
}

// Re-run failed jobs, after GitHub published but answered with an error.
func TestReleasePublishAgain(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		elsewhere bool // the tag is at another commit
		release   string
		ok        bool
		want      string
	}{
		"all is there":           {false, "there", true, "v0.2.7 was published already, from "},
		"the tag has no release": {false, "", false, "it has no release. Make the release by hand for that tag"},
		"GitHub is away":         {false, "away", false, "GitHub does not say whether its release is there: run this job again"},
		"the tag is elsewhere":   {true, "there", false, "v0.2.7 is not higher than v0.2.7"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newReleaseSandbox(t)
			s.git("push", "-q", "origin", "main:refs/tags/v0.2.7")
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
			// Re-run all jobs starts with these, and must come to `publish`.
			for _, step := range []string{"check", "rehearse"} {
				if ok, out, _ := s.run(step, "GITHUB_SHA="+sha, "FAKE_SAYS=v0.2.7"); !ok && !tt.elsewhere {
					t.Errorf("%s fails:\n%s", step, out)
				}
			}
		})
	}
}

func TestReleaseVerify(t *testing.T) {
	t.Parallel()
	const module = "go install github.com/jarrod-lowe/rdk@"
	for name, tt := range map[string]struct {
		step string
		env  []string
		ok   bool
		want string
		log  []string
	}{
		"verify": {"verify", nil, true, "rdk v0.2.7 installs, and upgrades 2 projects from rdk v0.1.0", []string{
			module + "v0.1.0 GOPRIVATE=\n", module + "v0.2.7 GOPRIVATE=\n",
			"v0.1.0 apply one\nv0.2.7 apply one\ncheck one\nv0.1.0 apply two\nv0.2.7 apply two\ncheck two\n"}},
		"from the last release, not previousRdk": {"rehearse", nil, true, "from rdk v0.1.4", nil},
		// The commit must not go into Go's public proxy.
		"rehearse":                      {"rehearse", nil, true, "upgrades 2 projects", []string{"@{sha} GOPRIVATE=github.com/jarrod-lowe/rdk\n", "check two"}},
		"it uses something new":         {"verify", []string{"FAKE_REFUSES=v0.1.0:one"}, true, "refuses the project one, so its upgrade is not tried", []string{"check two"}},
		"the types have new names":      {"verify", nil, true, "upgrades 2 projects", []string{"v0.1.0 apply two\nv0.1.0 apply two\nv0.2.7 apply two\ncheck two\n"}},
		"it is all new":                 {"verify", []string{"FAKE_REFUSES=v0.1.0:all"}, false, "refuses every golden project", nil},
		"not found yet":                 {"verify", []string{"FAKE_UNKNOWN=v0.2.7"}, false, "Go cannot find v0.2.7 yet. Wait 30 minutes", nil},
		"not in the list of hashes yet": {"verify", []string{"FAKE_UNKNOWN=v0.2.7", "FAKE_ERROR=verifying module: reading https://sum.golang.org/lookup/x: 404 Not Found"}, false, "Go cannot find v0.2.7 yet. Wait 30 minutes", nil},
		"cannot be installed":           {"verify", []string{"FAKE_UNKNOWN=v0.2.7", "FAKE_ERROR=build failed"}, false, "cannot install github.com/jarrod-lowe/rdk@v0.2.7, in five tries", nil},
		"the last release is not found": {"verify", []string{"FAKE_UNKNOWN=v0.1.0"}, false, "cannot install github.com/jarrod-lowe/rdk@v0.1.0, in five tries", nil},
		"says another version":          {"verify", []string{"FAKE_SAYS=v0.1.9"}, false, "calls itself v0.1.9", nil},
		"cannot be applied":             {"verify", []string{"FAKE_REFUSES=v0.2.7:two"}, false, "cannot be applied to the project two", nil},
		"the check fails":               {"verify", []string{"FAKE_CHECK=1"}, false, "fails the pipeline's check", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newReleaseSandbox(t)
			if name == "the types have new names" {
				s.write("testdata/golden/two/rdk/env.yaml", "kind: environment\ntype: prod\n")
			}
			if name == "from the last release, not previousRdk" {
				s.git("push", "-q", "origin", "main~1:refs/tags/v0.1.4", "main~1:refs/tags/v0.1.5-rc.1")
			}
			if tt.step == "verify" {
				s.git("push", "-q", "origin", "main:refs/tags/v0.2.7", "main:refs/tags/v0.2.8")
			}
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
	if in := w.On.Dispatch.Inputs; len(in) != 1 || in["dry_run"].Default != true {
		t.Errorf("the inputs are %v: dry_run is to be the only one, and on by default", in)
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

// The release runs this test too, so missing notes must not fail it: they only warn.
func TestReleaseSeries(t *testing.T) {
	b, err := os.ReadFile("docs/releases/SERIES")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[01]\.(0|[1-9][0-9]*)\n*$`).Match(b) {
		t.Fatalf("docs/releases/SERIES has %q, which is not a series such as 0.2", b)
	}
	notes := "docs/releases/v" + strings.TrimSpace(string(b)) + ".md"
	if _, err := os.Stat(notes); err != nil {
		t.Logf("the series has no notes, and a release will warn: %v", err)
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
