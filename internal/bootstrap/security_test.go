package bootstrap

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// fakeSecurity is a gh that keeps the security features of one repository in $STATE, and
// logs each call that writes to $CALLS. What it does not know goes to gh-rulesets, if
// there is one. In $STATE: repo, updates, codeql, reporting and releases are GitHub's
// answers, and one that is missing is a 404, as is alerts, which has no answer.
// <name>.look and <name>.write are what a call fails with, <name>.stuck means that a
// write is accepted and does nothing, and <name>.late for how many looks it does nothing.
const fakeSecurity = `#!/usr/bin/env bash
fail() { if [ -f "$STATE/$1" ]; then cat "$STATE/$1" >&2; exit 1; fi; }
give() { # name
  if [ -s "$STATE/$1.late" ]; then
    n=$(cat "$STATE/$1.late")
    if [ "$n" -gt 0 ]; then echo $((n - 1)) >"$STATE/$1.late"; else mv "$STATE/$1.new" "$STATE/$1"; rm "$STATE/$1.late"; fi
  fi
  fail "$1.look"
  if [ -f "$STATE/$1" ]; then cat "$STATE/$1"; else echo '{"message":"Not Found"}'; echo "gh: Not Found (HTTP 404)" >&2; exit 1; fi
}
save() { # name content
  fail "$1.write"
  [ ! -f "$STATE/$1.stuck" ] || return 0
  if [ -f "$STATE/$1.late" ]; then printf '%s\n' "$2" >"$STATE/$1.new"; else printf '%s\n' "$2" >"$STATE/$1"; fi
}
[ "$GH_HOST" = github.com ] || { echo "another host" >&2; exit 1; }
r=repos/acme/app
body=
[ "$5" != --input ] || body=$(jq -c . "$6")
note() { printf '%s\n' "$3 ${4#"$r"}${body:+ $body}" >>"$CALLS"; }
case "$*" in
"api $r") give repo ;;
"api $r/vulnerability-alerts") give alerts ;;
"api $r/automated-security-fixes") give updates ;;
"api $r/code-scanning/default-setup") give codeql ;;
"api $r/code-scanning/analyses?tool_name=CodeQL&per_page=100")
  fail analyses.look
  [ -f "$STATE/analyses" ] || { echo "gh: no analysis found (HTTP 404)" >&2; exit 1; }
  cat "$STATE/analyses" ;;
"api $r/contents/.github/workflows") give workflows ;;
"api -H Accept: application/vnd.github.raw+json $r/contents/.github/workflows/"*"?ref=main") exec "$(dirname "$0")/gh-rulesets" "$@" ;;
"api -H Accept: application/vnd.github.raw+json $r/contents/.github/workflows/"*) give "file-${4##*/}" ;;
"api $r/private-vulnerability-reporting") give reporting ;;
"api $r/immutable-releases") give releases ;;
"api -X PUT $r/vulnerability-alerts") note "$@"; save alerts "" ;;
"api -X PUT $r/automated-security-fixes") note "$@"; save updates '{"enabled": true, "paused": false}' ;;
"api -X PUT $r/private-vulnerability-reporting") note "$@"; save reporting '{"enabled": true}' ;;
"api -X PUT $r/immutable-releases") note "$@"; save releases '{"enabled": true, "enforced_by_owner": false}' ;;
"api -X PATCH $r/code-scanning/default-setup --input "*) note "$@"; save codeql "$(jq -c --argjson b "$body" '. + $b' "$STATE/codeql")" ;;
"api -X PATCH $r --input "*) note "$@"
  case $body in *push_protection*) fail push.write ;; *) fail scanning.write ;; esac
  save repo "$(jq -c --argjson b "$body" '. * $b' "$STATE/repo")"; cat "$STATE/repo" ;;
*) if [ -f "$(dirname "$0")/gh-rulesets" ]; then exec "$(dirname "$0")/gh-rulesets" "$@"; fi
  echo "fake gh: unexpected call: $*" >&2; exit 1 ;;
esac
`

const (
	allowSecurity = "--allow-security"
	publicRepo    = `{"private": false, "archived": false, "default_branch": "main", "permissions": {"admin": true}, "security_and_analysis":
		{"secret_scanning": {"status": "disabled"}, "secret_scanning_push_protection": {"status": "disabled"}}}`
	forbidden = "gh: Resource not accessible by personal access token (HTTP 403)\n"

	putAlerts     = "PUT /vulnerability-alerts"
	putUpdates    = "PUT /automated-security-fixes"
	patchScanning = `PATCH  {"security_and_analysis":{"secret_scanning":{"status":"enabled"}}}`
	patchPush     = `PATCH  {"security_and_analysis":{"secret_scanning_push_protection":{"status":"enabled"}}}`
	patchCodeQL   = `PATCH /code-scanning/default-setup {"state":"configured"}`
	putReporting  = "PUT /private-vulnerability-reporting"
	putReleases   = "PUT /immutable-releases"
)

type secured struct{ *protected }

// newSecured is a public repository in which everything is off.
func newSecured(t *testing.T) *secured {
	t.Helper()
	s := &secured{newProtected(t)}
	for name, content := range map[string]string{"security.sh": string(securityScript), "bin/gh": fakeSecurity} {
		if err := testfile.Write(filepath.Join(s.dir, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s.set("repo", publicRepo)
	s.set("codeql", `{"state": "not-configured", "languages": ["actions", "go"]}`)
	s.set("reporting", `{"enabled": false}`)
	return s
}

func (s *secured) private() {
	s.set("repo", strings.Replace(publicRepo, `"private": false`, `"private": true`, 1))
	s.set("codeql.look", "gh: Code Security must be enabled for this repository to use code scanning. (HTTP 403)\n")
	s.set("reporting.look", "gh: Bad Request (HTTP 422)\n")
}

func (s *secured) run(answer string, args ...string) (int, string, []string) {
	s.t.Helper()
	calls := filepath.Join(s.dir, "calls")
	os.Remove(calls)
	args = append([]string{filepath.Join(s.dir, "security.sh"), "acme/app"}, args...)
	cmd := exec.Command("bash", args...)
	if answer != "" {
		script, err := exec.LookPath("script")
		if err != nil {
			s.t.Skip("script(1), which gives a terminal, is not installed")
		}
		cmd = exec.Command(script, "-qec", "bash "+strings.Join(args, " "), "/dev/null")
		cmd.Stdin = strings.NewReader(answer)
	}
	cmd.Env = append(os.Environ(), "PATH="+filepath.Join(s.dir, "bin")+":"+os.Getenv("PATH"), "STATE="+s.state, "CALLS="+calls, "GH_HOST=other.example.com")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	code := 0
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			s.t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	b, _ := os.ReadFile(calls)
	var got []string
	if len(b) > 0 {
		got = strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	}
	return code, strings.ReplaceAll(out.String(), "\r\n", "\n"), got
}

func TestSecuritySwitchesAllOnAndThenChangesNothing(t *testing.T) {
	t.Parallel()
	all := []string{putAlerts, putUpdates, patchScanning, patchPush, patchCodeQL, putReporting}
	for name, tt := range map[string]struct {
		args []string
		want []string
	}{
		"a project":               {nil, all},
		"with immutable releases": {[]string{"--immutable-releases"}, append(all[:len(all):len(all)], putReleases)},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSecured(t)
			code, out, calls := s.run("", append(tt.args, allowSecurity)...)
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			if diff := cmp.Diff(tt.want, calls); diff != "" {
				t.Errorf("calls (-want +got):\n%s", diff)
			}
			wants(t, out, "  + Dependabot alerts\n", "  + private vulnerability reporting\n", "  CodeQL code scanning: on\n", "  secret scanning push protection: on\n")
			if got := strings.Contains(out, "immutable releases: on\n"); got != (tt.args != nil) {
				t.Errorf("immutable releases on = %v:\n%s", got, out)
			}
			code, out, calls = s.run("", tt.args...)
			if code != 0 || len(calls) > 0 {
				t.Errorf("again: exit %d, and it wrote %q", code, calls)
			}
			wants(t, out, "  = Dependabot alerts\n", "Nothing to change.")
		})
	}
}

func TestSecurityChangesOnlyWhatIsOff(t *testing.T) {
	t.Parallel()
	s := newSecured(t)
	s.set("alerts", "")
	s.set("codeql", `{"state": "configured", "languages": ["go"], "query_suite": "extended"}`)
	s.set("repo", strings.Replace(publicRepo, `{"secret_scanning": {"status": "disabled"}`, `{"secret_scanning": {"status": "enabled"}`, 1))
	code, out, calls := s.run("", allowSecurity)
	if diff := cmp.Diff([]string{putUpdates, patchPush, putReporting}, calls); code != 0 || diff != "" {
		t.Errorf("exit %d, calls (-want +got):\n%s\n%s", code, diff, out)
	}
}

func TestSecurityAsks(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		answer string
		code   int
		writes int
		want   string
	}{
		"yes":         {"yes\n", 0, 6, "private vulnerability reporting: on"},
		"no":          {"no\n", 1, 0, "not approved, so no security feature was changed"},
		"just enter":  {"\n", 1, 0, "not approved, so no security feature was changed"},
		"no terminal": {"", 1, 0, "There is no terminal to ask on: run this in one, or give --yes (or --allow-security, for this alone)"},
	} {
		t.Run(name, func(t *testing.T) {
			code, out, calls := newSecured(t).run(tt.answer)
			if code != tt.code || len(calls) != tt.writes {
				t.Errorf("exit %d and %d writes, want %d and %d", code, len(calls), tt.code, tt.writes)
			}
			wants(t, out, tt.want)
		})
	}
}

// Without a question, it still shows what it will change, and says why it did not ask.
func TestSecurityShowsTheListWithoutAsking(t *testing.T) {
	t.Parallel()
	for _, arg := range []string{"--yes", allowSecurity} {
		code, out, calls := newSecured(t).run("", arg)
		if code != 0 || len(calls) != 6 || strings.Contains(out, "Type yes") {
			t.Errorf("%s: exit %d, %q:\n%s", arg, code, calls, out)
		}
		list, _, _ := strings.Cut(out, "Allowed by "+arg+".")
		wants(t, list, "+ Dependabot alerts", "+ private vulnerability reporting")
	}
}

// What a private repository cannot have is never tried, and always named. It does not fail
// the run, now or ever.
func TestSecurityOfAPrivateRepository(t *testing.T) {
	t.Parallel()
	s := newSecured(t)
	s.private()
	missing := []string{
		"  secret scanning: NOT AVAILABLE: on a private repository it needs GitHub Secret Protection",
		"  secret scanning push protection: NOT AVAILABLE: on a private repository it needs GitHub Secret Protection",
		"  CodeQL code scanning: NOT AVAILABLE: on a private repository it needs GitHub Code Security",
		"  private vulnerability reporting: NOT AVAILABLE: only a public repository can have it",
	}
	code, out, calls := s.run("", allowSecurity)
	if diff := cmp.Diff([]string{putAlerts, putUpdates}, calls); code != 0 || diff != "" {
		t.Errorf("exit %d, calls (-want +got):\n%s\n%s", code, diff, out)
	}
	wants(t, out, append(missing, "  Dependabot alerts: on\n")...)
	code, out, calls = s.run("")
	if code != 0 || len(calls) > 0 {
		t.Errorf("again: exit %d, and it wrote %q", code, calls)
	}
	wants(t, out, missing...)

	t.Run("one that pays for it", func(t *testing.T) {
		s := newSecured(t)
		s.private()
		os.Remove(filepath.Join(s.state, "codeql.look"))
		s.set("codeql", `{"state": "configured", "languages": ["go"]}`)
		s.set("repo", strings.ReplaceAll(strings.Replace(publicRepo, `"private": false`, `"private": true`, 1), "disabled", "enabled"))
		code, out, _ := s.run("", allowSecurity)
		if code != 0 {
			t.Errorf("exit %d", code)
		}
		wants(t, out, "  secret scanning: on\n", "  secret scanning push protection: on\n", "  CodeQL code scanning: on\n")
	})
	t.Run("a refusal of what it can have still fails", func(t *testing.T) {
		s := newSecured(t)
		s.private()
		s.set("alerts.write", forbidden)
		if code, out, _ := s.run("", allowSecurity); code != 1 || !strings.Contains(out, "Dependabot alerts: NOT ON") {
			t.Errorf("exit %d:\n%s", code, out)
		}
	})
}

// One that GitHub refuses, or takes and does not do, does not stop the others.
func TestSecurityGoesOnAfterARefusal(t *testing.T) {
	t.Parallel()
	features := map[string]string{"alerts": "Dependabot alerts", "updates": "Dependabot security updates", "scanning": "secret scanning",
		"push": "secret scanning push protection", "codeql": "CodeQL code scanning", "reporting": "private vulnerability reporting", "releases": "immutable releases"}
	for name, title := range features {
		for _, msg := range []string{"gh: Validation Failed (HTTP 422)\n", forbidden} {
			t.Run(name+" "+msg, func(t *testing.T) {
				s := newSecured(t)
				s.set(name+".write", msg)
				code, out, calls := s.run("", "--immutable-releases", allowSecurity)
				if code != 1 || len(calls) != len(features) {
					t.Errorf("exit %d, and it wrote %q", code, calls)
				}
				wants(t, out, "  "+title+": NOT ON: GitHub refused it: "+strings.TrimSpace(msg), "for the reasons above: "+title+".")
				if n := strings.Count(out, ": on\n"); n != len(features)-1 {
					t.Errorf("%d of the others are on:\n%s", n, out)
				}
				if msg == forbidden && !strings.Contains(out, "a token needs permission to administer the repository") {
					t.Errorf("no word of permissions:\n%s", out)
				}
			})
		}
	}
	for _, name := range []string{"alerts", "updates", "reporting", "releases"} {
		t.Run(name+" does nothing", func(t *testing.T) {
			s := newSecured(t)
			s.set(name+".stuck", "")
			if code, out, _ := s.run("", "--immutable-releases", allowSecurity); code != 1 || !strings.Contains(out, features[name]+": NOT ON: GitHub accepted it, but says that it is still off") {
				t.Errorf("exit %d:\n%s", code, out)
			}
			s = newSecured(t)
			s.set(name+".late", "2")
			if code, out, _ := s.run("", "--immutable-releases", allowSecurity); code != 0 {
				t.Errorf("after a moment: exit %d:\n%s", code, out)
			}
		})
	}
}

// No permission to look is not the same as off: it is not written over, and fails the run.
func TestSecurityDoesNotTakeUnseenForOff(t *testing.T) {
	t.Parallel()
	const old = "2020-01-01T00:00:00Z"
	for name, tt := range map[string]struct {
		state map[string]string
		title string
		write string
	}{
		"alerts":                           {map[string]string{"alerts.look": forbidden}, "Dependabot alerts", putAlerts},
		"updates":                          {map[string]string{"updates.look": forbidden}, "Dependabot security updates", putUpdates},
		"reporting":                        {map[string]string{"reporting.look": "gh: Not Found (HTTP 404)\n"}, "private vulnerability reporting", putReporting},
		"releases":                         {map[string]string{"releases.look": forbidden}, "immutable releases", putReleases},
		"scanning":                         {map[string]string{"repo": `{"private": false, "permissions": {"admin": true}}`}, "secret scanning", patchScanning},
		"push":                             {map[string]string{"repo": `{"private": false, "permissions": {"admin": true}}`}, "secret scanning push protection", patchPush},
		"codeql":                           {map[string]string{"codeql.look": forbidden}, "CodeQL code scanning", patchCodeQL},
		"codeql, not found":                {map[string]string{"codeql.look": "gh: Not Found (HTTP 404)\n"}, "CodeQL code scanning", patchCodeQL},
		"whether there is an own setup":    {map[string]string{"analyses.look": forbidden}, "CodeQL code scanning", patchCodeQL},
		"the same, not found":              {map[string]string{"analyses.look": "gh: Not Found (HTTP 404)\n"}, "CodeQL code scanning", patchCodeQL},
		"analyses of another form":         {map[string]string{"analyses": `[{"created_at": "yesterday"}]`}, "CodeQL code scanning", patchCodeQL},
		"the workflows":                    {map[string]string{"workflows.look": forbidden}, "CodeQL code scanning", patchCodeQL},
		"one workflow":                     {map[string]string{"workflows": `[{"type": "file", "name": "a.yml"}]`}, "CodeQL code scanning", patchCodeQL},
		"another form of answer":           {map[string]string{"updates": `{"on": true}`}, "Dependabot security updates", putUpdates},
		"another form of codeql's":         {map[string]string{"codeql": `{"state": "broken"}`}, "CodeQL code scanning", patchCodeQL},
		"old results, and then no listing": {map[string]string{"analyses": `[{"created_at": "` + old + `"}]`, "workflows.look": forbidden}, "CodeQL code scanning", patchCodeQL},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSecured(t)
			for k, v := range tt.state {
				s.set(k, v)
			}
			code, out, calls := s.run("", "--immutable-releases", allowSecurity)
			if code != 1 {
				t.Errorf("exit %d", code)
			}
			for _, c := range calls {
				if c == tt.write {
					t.Errorf("it wrote %q", c)
				}
			}
			wants(t, out, "  ! "+tt.title+": ", "  "+tt.title+": NOT KNOWN: ")
		})
	}
}

func TestSecurityLeavesACodeQLSetupAlone(t *testing.T) {
	t.Parallel()
	recent := time.Now().UTC().AddDate(0, 0, -10).Format(time.RFC3339)
	old := time.Now().UTC().AddDate(0, 0, -100).Format(time.RFC3339)
	analysis := func(key, at string) string {
		b, _ := json.Marshal([]map[string]string{{"analysis_key": key, "created_at": at}})
		return string(b)
	}
	const files = `[{"type": "file", "name": "ci.yml"}, {"type": "file", "name": "my scan.yaml"}, {"type": "dir", "name": "x.yml"}, {"type": "file", "name": "README.md"}]`
	const uses = "jobs:\n  x:\n    steps:\n      - uses: github/codeql-action/"
	for name, tt := range map[string]struct {
		state map[string]string
		kept  bool
	}{
		"results of a workflow":             {map[string]string{"analyses": analysis(".github/workflows/codeql.yml:analyze", recent)}, true},
		"results that were uploaded":        {map[string]string{"analyses": analysis("", recent)}, true},
		"results of default setup, now off": {map[string]string{"analyses": analysis("dynamic/github-code-scanning/codeql:analyze", recent)}, false},
		"old results":                       {map[string]string{"analyses": analysis(".github/workflows/codeql.yml:analyze", old)}, false},
		"a workflow that has not run":       {map[string]string{"workflows": files, "file-ci.yml": "x", "file-my%20scan.yaml": uses + "init@v4\n"}, true},
		"a workflow that uploads others'":   {map[string]string{"workflows": files, "file-ci.yml": "x", "file-my%20scan.yaml": uses + "upload-sarif@v4\n"}, false},
		"only a comment":                    {map[string]string{"workflows": files, "file-ci.yml": "x", "file-my%20scan.yaml": "# - uses: github/codeql-action/init@v4\n"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSecured(t)
			for k, v := range tt.state {
				s.set(k, v)
			}
			code, out, calls := s.run("", allowSecurity)
			if code != 0 {
				t.Errorf("exit %d:\n%s", code, out)
			}
			if got := !strings.Contains(strings.Join(calls, "\n"), patchCodeQL); got != tt.kept {
				t.Errorf("left alone = %v, want %v:\n%s", got, tt.kept, out)
			}
			if tt.kept {
				wants(t, out, "of the repository's own, which is left alone")
			}
		})
	}
}

// CodeQL that is not at work yet is a note, and not a failure.
func TestSecurityOfCodeQLThatComesLater(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		state map[string]string
		want  string
	}{
		"GitHub tries it first":  {map[string]string{"codeql.stuck": ""}, "NOT AT WORK YET: GitHub accepted it, and is still setting it up"},
		"a run is there already": {map[string]string{"codeql.write": "gh: Conflict (HTTP 409)\n"}, "NOT AT WORK YET: GitHub accepted it, and is still setting it up"},
		"no code, and refused":   {map[string]string{"codeql": `{"state": "not-configured", "languages": []}`, "codeql.write": "gh: No supported languages (HTTP 422)\n"}, "NOT AT WORK YET: GitHub found no code that it can scan yet"},
		"no code, and accepted":  {map[string]string{"codeql": `{"state": "not-configured", "languages": []}`}, "CodeQL code scanning: on: it is still starting, which takes some minutes, or there is no code yet that it can scan"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSecured(t)
			for k, v := range tt.state {
				s.set(k, v)
			}
			code, out, _ := s.run("", allowSecurity)
			if code != 0 {
				t.Errorf("exit %d", code)
			}
			wants(t, out, tt.want)
		})
	}
}

// Security updates that GitHub paused are not at work. To switch them on again counts as
// the interest that GitHub waits for.
func TestSecurityOfPausedUpdates(t *testing.T) {
	t.Parallel()
	s := newSecured(t)
	s.set("updates", `{"enabled": true, "paused": true}`)
	code, out, calls := s.run("", allowSecurity)
	if code != 0 || !strings.Contains(strings.Join(calls, "\n"), putUpdates) {
		t.Errorf("exit %d, and it wrote %q", code, calls)
	}
	wants(t, out, "  + Dependabot security updates: GitHub paused it")
	s.set("updates", `{"enabled": true, "paused": true}`)
	s.set("updates.stuck", "")
	code, out, _ = s.run("", allowSecurity)
	if code != 1 {
		t.Errorf("exit %d", code)
	}
	wants(t, out, "Dependabot security updates: NOT ON: GitHub paused it", "Merge or close one of those pull requests")
}

func TestSecurityStopsBeforeItLooks(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ file, content, want string }{
		"not an administrator":  {"repo", `{"private": false, "permissions": {"admin": false}}`, "need an administrator of acme/app"},
		"archived":              {"repo", `{"private": false, "archived": true, "permissions": {"admin": true}}`, "is archived"},
		"no repository":         {"repo.look", "gh: Not Found (HTTP 404)\n", "cannot look up the repository acme/app on GitHub"},
		"private is not stated": {"repo", `{"permissions": {"admin": true}}`, "does not say whether acme/app is private"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSecured(t)
			s.set(tt.file, tt.content)
			code, out, calls := s.run("", allowSecurity)
			if code != 1 || len(calls) > 0 {
				t.Errorf("exit %d, and it wrote %q", code, calls)
			}
			wants(t, out, tt.want)
		})
	}
	if code, out, _ := newSecured(t).run("", "--other"); code != 1 || !strings.Contains(out, "usage: security.sh") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}
