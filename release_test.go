package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"

	"github.com/jarrod-lowe/rdk/internal/testfile"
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
		"docs/releases/SERIES":                        "0.2\n",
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
		if err := testfile.Write(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s.git("init", "-q", "-b", "main")
	s.git("init", "-q", "--bare", "-b", "main", s.origin)
	s.git("remote", "add", "origin", s.origin)
	s.commit()
	s.git("push", "-q", "origin", "main:refs/tags/v0.1.0")
	s.write("docs/releases/v0.2/new.md", "- What is new.\n")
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

// note commits a file of notes.
func (s *releaseSandbox) note(p, content string) {
	s.write("docs/releases/"+p, content)
	s.commit()
}

// merge merges a branch into main, as a pull request does.
func (s *releaseSandbox) merge(branch string) {
	s.git("switch", "-q", "main")
	s.git("-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "merge", "-q", "--no-ff", "-m", "x", branch)
	s.sha = s.git("rev-parse", "HEAD")
}

// pushed puts main on GitHub, for a run of its last commit.
func (s *releaseSandbox) pushed() string {
	s.git("push", "-q", "origin", "main")
	return "GITHUB_SHA=" + s.sha
}

// mergedMeanwhile changes a file on GitHub's main after the run started. The run's own
// clone does not have that commit.
func (s *releaseSandbox) mergedMeanwhile(p string) {
	s.t.Helper()
	other := *s
	other.repo = filepath.Join(s.t.TempDir(), "other")
	s.git("clone", "-q", s.origin, other.repo)
	other.write(p, "x")
	other.commit()
	other.git("push", "-q", "origin", "main")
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
		"no notes": {change: func(s *releaseSandbox) {
			s.git("push", "-q", "origin", "main:refs/tags/v0.2.6")
			s.commit()
			s.env = append(s.env, s.pushed())
		}, want: "v0.2.7", published: true},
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
		"main has moved, and has other workflows": {change: func(s *releaseSandbox) { s.mergedMeanwhile(".github/workflows/ci.yml") },
			want: "GitHub does not let a workflow release a commit whose workflows are not those of main: start it again"},
		"main does not have the commit any more": {change: func(s *releaseSandbox) { s.git("push", "-q", "-f", "origin", "main~1:refs/heads/main") },
			want: "which main does not have now"},
		"a later commit has been released": {change: func(s *releaseSandbox) {
			s.mergedMeanwhile("x")
			s.git("fetch", "-q", "origin")
			s.git("push", "-q", "origin", "origin/main:refs/tags/v0.2.6")
		}, want: "there is nothing new to release: v0.2.6 was published from"},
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

// after ends the text of each release. GitHub's list comes after it.
const after = "[What changed since {last}](https://github.com/jarrod-lowe/rdk/compare/{last}...v0.2.7). If you upgrade from an earlier version, read the notes of [each release](https://github.com/jarrod-lowe/rdk/releases) after that one."

func TestReleaseCheckShowsTheNotesAndPublishesNothing(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		change    func(*releaseSandbox)
		dry       string
		want, not []string
	}{
		"a practice run": {nil, "true",
			[]string{"# rdk v0.2.7\n", "practice run", "**The real run has a higher number**: v0.2.8", "---\n\n- What is new.\n\n" + strings.ReplaceAll(after, "{last}", "v0.1.0") + "\n", "It cannot be shown here", "/compare/v0.1.0..."}, []string{"Warning"}},
		"a real run": {nil, "false",
			[]string{"# rdk v0.2.7\n", "This run publishes v0.2.7"}, []string{"Warning", "practice"}},
		"previousRdk is old": {func(s *releaseSandbox) { s.git("push", "-q", "origin", "main~1:refs/tags/v0.2.6") }, "true",
			[]string{"raise previousRdk in upgrade_test.go", "- What is new."}, nil},
		"no notes": {func(s *releaseSandbox) { s.git("rm", "-q", "docs/releases/v0.2/new.md"); s.commit() }, "true",
			[]string{"**Warning:** no file with notes was added", strings.ReplaceAll(after, "{last}", "v0.1.0")}, []string{"What is new."}},
		"empty notes": {func(s *releaseSandbox) { s.note("v0.2/new.md", " \n\n") }, "true",
			[]string{"**Warning:** no file with notes was added"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newReleaseSandbox(t)
			if tt.change != nil {
				tt.change(s)
			}
			sha := s.pushed()
			before := s.git("ls-remote", "origin")
			summary := filepath.Join(t.TempDir(), "summary")
			ok, out, log := s.run("check", sha, "GITHUB_STEP_SUMMARY="+summary, "DRY_RUN="+tt.dry)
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

// Which notes a release has, and in which order. gh puts GitHub's list after them.
func TestReleaseNotes(t *testing.T) {
	t.Parallel()
	released := func(s *releaseSandbox) { s.git("push", "-q", "origin", "main:refs/tags/v0.2.6") }
	for name, tt := range map[string]struct {
		change     func(*releaseSandbox)
		last, want string
	}{
		"the first of a series": {func(*releaseSandbox) {}, "v0.1.0", "- What is new.\n\n"},
		"none":                  {func(s *releaseSandbox) { released(s); s.commit() }, "v0.2.6", ""},
		"only what was added": {func(s *releaseSandbox) {
			released(s)
			s.note("v0.2/b.md", "- B, `$(touch pwned)` and\n  its second line.")
		}, "v0.2.6", "- B, `$(touch pwned)` and\n  its second line.\n\n"},
		"published ones that are edited or renamed": {func(s *releaseSandbox) {
			s.note("v0.2/another.md", "- Another.\n")
			released(s)
			s.note("v0.2/another.md", "- Another one.\n")
			s.git("mv", "docs/releases/v0.2/new.md", "docs/releases/v0.2/renamed.md")
			s.commit()
		}, "v0.2.6", ""},
		"one that is edited, renamed or removed before its release": {func(s *releaseSandbox) {
			released(s)
			s.note("v0.2/a.md", "- Draft.\n")
			s.note("v0.2/gone.md", "- Not after all.\n")
			s.git("mv", "docs/releases/v0.2/a.md", "docs/releases/v0.2/z.md")
			s.git("rm", "-q", "docs/releases/v0.2/gone.md")
			s.note("v0.2/z.md", "- Final.\n")
		}, "v0.2.6", "- Final.\n\n"},
		"the series is raised before a file is released": {func(s *releaseSandbox) {
			s.note("v0.3/later.md", "- Later.\n")
		}, "v0.1.0", "- What is new.\n- Later.\n\n"},
		// However much it changes, and wherever it was: this is not left to git's guess.
		"the notes of before there was a file for each change": {func(s *releaseSandbox) {
			s.note("v0.2.md", "Old.\n")
			released(s)
			s.git("mv", "docs/releases/v0.2.md", "docs/releases/v0.2/0-until-v0.2.6.md")
			s.commit()
			s.note("v0.2/0-until-v0.2.6.md", "Another text,\nof more lines.\n")
			s.note("v0.2/b.md", "- B.\n")
			s.note("README.md", "How to release.\n")
		}, "v0.2.6", "- B.\n\n"},
		// The branch z is the older one by its commits, and is merged last. The file names
		// are not in the order either.
		"the order of the merges": {func(s *releaseSandbox) {
			released(s)
			s.git("branch", "z")
			s.git("branch", "y")
			s.git("switch", "-q", "z")
			s.note("v0.2/a-merged-last.md", "- 4.\n")
			s.git("switch", "-q", "y")
			s.note("v0.2/n.md", "- 2.\n")
			s.note("v0.2/m.md", "- 1.\n")
			s.merge("y")
			// z takes main in before it is merged, as its author does.
			s.git("switch", "-q", "z")
			s.git("-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "merge", "-q", "-m", "x", "main")
			s.git("switch", "-q", "main")
			s.note("v0.2/k.md", "- 3.\n") // a pull request that is squashed
			s.merge("z")
		}, "v0.2.6", "- 1.\n- 2.\n- 3.\n- 4.\n\n"},
		"upgrades are first": {func(s *releaseSandbox) {
			s.note("v0.2/upgrade-z.md", "- Bootstrap.\n")
			s.note("v0.2/also.md", "- Also.\n")
			s.note("v0.2/upgrade-a.md", "- Edit.\n")
		}, "v0.1.0", "## To do when you upgrade\n\n- Bootstrap.\n- Edit.\n\n## What is new\n\n- What is new.\n- Also.\n\n"},
		"only an upgrade": {func(s *releaseSandbox) {
			released(s)
			s.note("v0.2/upgrade-a.md", "- Edit.\n")
		}, "v0.2.6", "## To do when you upgrade\n\n- Edit.\n\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newReleaseSandbox(t)
			tt.change(s)
			sha := s.pushed()
			body := tt.want + strings.ReplaceAll(after, "{last}", tt.last) + "\n"
			_, shown, _ := s.run("check", sha)
			if !strings.HasSuffix(shown, "---\n\n"+body) {
				t.Errorf("the check shows\n%s\nwant at its end\n%s", shown, body)
			}
			want := " --title v0.2.7 --generate-notes --notes-start-tag " + tt.last + " --notes " + body
			if ok, out, log := s.run("publish", sha); !ok || !strings.HasSuffix(log, want) {
				t.Errorf("passed: %v, called\n%swant\n%s\n%s", ok, log, want, out)
			}
		})
	}
}

// GitHub refuses a text that is too long, which must not wait until `publish`.
func TestReleaseNotesTooLong(t *testing.T) {
	t.Parallel()
	s := newReleaseSandbox(t)
	s.note("v0.2/long.md", strings.Repeat("- A line.\n", 10000))
	sha := s.pushed()
	for _, step := range []string{"check", "publish"} {
		if ok, out, log := s.run(step, sha); ok || log != "" || !strings.Contains(out, "too long for a release on GitHub") {
			t.Errorf("%s: passed: %v, called %q", step, ok, log)
		}
	}
}

// Without the whole history, a file has no order, and may look new.
func TestReleaseNeedsTheHistory(t *testing.T) {
	t.Parallel()
	s := newReleaseSandbox(t)
	s.commit()
	sha := s.pushed()
	shallow := filepath.Join(t.TempDir(), "repo")
	s.git("clone", "-q", "--depth=1", "file://"+s.origin, shallow)
	s.repo = shallow
	for _, step := range []string{"check", "publish"} {
		if ok, out, log := s.run(step, sha); ok || log != "" || !strings.Contains(out, "fetch-depth: 0") {
			t.Errorf("%s: passed: %v, called %q:\n%s", step, ok, log, out)
		}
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
			if want := once + s.sha + " --title v0.2.7 --generate-notes --notes-start-tag v0.1.0 --notes - What is new.\n\n" + strings.ReplaceAll(after, "{last}", "v0.1.0") + "\n"; log != want {
				t.Errorf("called\n%swant\n%s", log, want)
			}
			if tt.env == "" && !strings.Contains(s.git("ls-remote", "--tags", "origin"), s.sha+"\trefs/tags/v0.2.7") {
				t.Error("the tag is not at the commit")
			}
		})
	}
}

// What is merged while a release runs is for the next one: the tag is at the commit that
// was tested, and the notes are those of that commit.
func TestReleaseGoesOnWhenMainMoves(t *testing.T) {
	t.Parallel()
	s := newReleaseSandbox(t)
	if ok, out, _ := s.run("check"); !ok {
		t.Fatalf("the check fails before main moves:\n%s", out)
	}
	s.mergedMeanwhile("docs/releases/v0.2/too-late.md")
	for _, step := range []string{"check", "rehearse", "publish"} {
		ok, out, log := s.run(step)
		if !ok || strings.Contains(out+log, "too-late") {
			t.Errorf("%s: passed: %v, called\n%s\n%s", step, ok, log, out)
		}
		if step == "publish" && !strings.Contains(log, " --target "+s.sha+" ") {
			t.Errorf("it published another commit than %s: %s", s.sha, log)
		}
	}
	if tags := s.git("ls-remote", "--tags", "origin"); !strings.Contains(tags, s.sha+"\trefs/tags/v0.2.7") {
		t.Errorf("the tag is not at %s:\n%s", s.sha, tags)
	}
	if main := s.git("ls-remote", "origin", "refs/heads/main"); strings.Contains(main, s.sha) {
		t.Error("main did not move, so this tried nothing")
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
			Steps       []struct {
				Run  string
				With map[string]any
			}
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
	// The notes are chosen by the history.
	for _, name := range []string{"check", "publish"} {
		if d := fmt.Sprint(w.Jobs[name].Steps[0].With["fetch-depth"]); d != "0" {
			t.Errorf("the job %s checks out with fetch-depth %s", name, d)
		}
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
}

// oldNotes are the notes from before each change had a file. That of v0.3.7 is as it
// was published. No release shows them again, so what is added to them would be lost.
var oldNotes = map[string]string{
	"0-until-v0.1.0.md": "1fdd21cd71a2969a2c7bf033d532189e6867669d8e060aecc2c3e094c4a1f94b",
	"0-until-v0.2.4.md": "7b4fe7f008e8f7cc6f33675fab42dab81fb7fdf880741de4d1fc3b4b4757037f",
	"0-until-v0.3.7.md": "bf3dcfd4fd91af68f841b650c609b81a91a4434e46ef51a54d7b068e9f3ba21a",
}

// noteProblem says what is wrong with a file of notes, or nothing. A mistake here would
// show only in the release, or keep the note out of it.
func noteProblem(name, text string) string {
	if strings.HasPrefix(name, "0-until-") {
		if fmt.Sprintf("%x", sha256.Sum256([]byte(text))) != oldNotes[name] {
			return "has the notes of old releases, and is not to change: add a file for the new one"
		}
		return ""
	}
	switch {
	case !regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*\.md$`).MatchString(name):
		return "is to have a name of small letters, digits and -, which ends in .md"
	case strings.HasPrefix(name, "upgrade") && !strings.HasPrefix(name, "upgrade-"):
		return "is to start with upgrade- if it says what to do in an upgrade"
	case strings.TrimSpace(text) == "":
		return "has no text"
	case strings.Count(text, "<!--") != strings.Count(text, "-->"), strings.Count(text, "```")%2 != 0:
		return "has a comment or a block of code that does not end, and would hide the notes after it"
	}
	return ""
}

func TestNoteProblem(t *testing.T) {
	for name, tt := range map[string]struct{ file, text, want string }{
		"right":                {"a-2.md", "- **A** `b`.\n\n  ```sh\n  c\n  ```\n", ""},
		"an upgrade":           {"upgrade-a.md", "- A.\n", ""},
		"a capital":            {"Upgrade-a.md", "- A.\n", "small letters"},
		"a quote":              {`a"b.md`, "- A.\n", "small letters"},
		"not Markdown":         {"a.txt", "- A.\n", "small letters"},
		"no - after upgrade":   {"upgrade.a.md", "- A.\n", "upgrade-"},
		"empty":                {"a.md", " \n", "no text"},
		"an open comment":      {"a.md", "- A. <!-- b\n", "does not end"},
		"an open block":        {"a.md", "```sh\na\n", "does not end"},
		"a line for later":     {"0-until-v0.3.7.md", "- A.\n", "not to change"},
		"another of that name": {"0-until-v0.3.9.md", "- A.\n", "not to change"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := noteProblem(tt.file, tt.text); (got == "") != (tt.want == "") || !strings.Contains(got, tt.want) {
				t.Errorf("%q, want %q", got, tt.want)
			}
		})
	}
}

// A change needs no file, but a file that is there has to come into a release.
func TestReleaseNoteFiles(t *testing.T) {
	b, err := os.ReadFile("docs/releases/SERIES")
	if err != nil {
		t.Fatal(err)
	}
	var major, minor int
	if _, err := fmt.Sscanf(string(b), "%d.%d", &major, &minor); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir("docs/releases")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range entries {
		p := filepath.Join("docs/releases", d.Name())
		if !d.IsDir() {
			if d.Name() != "README.md" && d.Name() != "SERIES" {
				t.Errorf("%s would be in no release: put notes in the directory of the series", p)
			}
			continue
		}
		var x, y int
		if _, err := fmt.Sscanf(d.Name(), "v%d.%d", &x, &y); err != nil || d.Name() != fmt.Sprintf("v%d.%d", x, y) || x > major || x == major && y > minor {
			t.Errorf("%s is not of the series v%d.%d, or of one before it", p, major, minor)
		}
		files, err := os.ReadDir(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			b, err := os.ReadFile(filepath.Join(p, f.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if problem := noteProblem(f.Name(), string(b)); problem != "" {
				t.Errorf("%s %s", filepath.Join(p, f.Name()), problem)
			}
		}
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
