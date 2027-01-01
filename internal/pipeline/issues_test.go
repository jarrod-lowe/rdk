package pipeline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// issue is one of a fake GitHub, which has them in a file.
type issue struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	State  string `json:"state"`
	User   struct {
		Login string `json:"login"`
	} `json:"user"`
	PullRequest *struct{} `json:"pull_request,omitempty"`
}

func byBot(number int, title, body string) issue {
	i := issue{Number: number, Title: title, Body: body, State: "open"}
	i.User.Login = "github-actions[bot]"
	return i
}

// The fake is gh api, with the parts of it that the scripts use: -X, -f, --jq, --silent
// and --paginate, which prints a page after a page.
const fakeIssuesGH = `#!/usr/bin/env bash
set -euo pipefail
echo "gh ${*//$'\n'/ }" >>"$CALLS"
[ "$1" = api ] && shift
method=GET path= filter=. silent= paginate= title= body= state=
while [ $# -gt 0 ]; do
  case $1 in
  -X) method=$2; shift ;;
  -f) case $2 in title=*) title=${2#*=} ;; body=*) body=${2#*=} ;; state=*) state=${2#*=} ;; esac; shift ;;
  --jq) filter=$2; shift ;;
  --silent) silent=1 ;;
  --paginate) paginate=1 ;;
  *) path=$1 ;;
  esac
  shift
done
case " ${FAKE_REFUSES:-} " in *" $method "*) echo "gh: Resource not accessible by integration (HTTP 403)" >&2; exit 1 ;; esac
answer() { if [ -n "$silent" ]; then cat >/dev/null; else jq -r "$filter"; fi; }
change() { jq "$@" "$ISSUES" >"$ISSUES.new" && mv "$ISSUES.new" "$ISSUES"; }
case "$method $path" in
"GET repos/Acme-Org/acme") printf '{"has_issues": %s}' "${FAKE_HAS_ISSUES:-true}" | answer ;;
"GET repos/Acme-Org/acme/issues?state=open&per_page=100")
  [ -n "$paginate" ] || { echo "no --paginate" >&2; exit 1; }
  jq -c '[.[] | select(.state == "open")] | .[:1], .[1:]' "$ISSUES" ;;
"POST repos/Acme-Org/acme/issues")
  change --arg t "$title" --arg b "$body" '. + [{number: ((map(.number) | max // 0) + 1), title: $t, body: $b, state: "open", user: {login: "github-actions[bot]"}}]'
  jq '.[-1]' "$ISSUES" | answer ;;
"POST repos/Acme-Org/acme/issues/"*/comments) echo '{}' | answer ;;
"PATCH repos/Acme-Org/acme/issues/"*)
  change --argjson n "${path##*/}" --arg t "$title" --arg b "$body" --arg s "$state" 'map(if .number == $n then (if $t != "" then .title = $t else . end) | (if $b != "" then .body = $b else . end) | (if $s != "" then .state = $s else . end) else . end)'
  echo '{}' | answer ;;
"GET repos/jarrod-lowe/rdk/releases/latest")
  [ -n "${FAKE_LATEST-}" ] || { echo "gh: Not Found (HTTP 404)" >&2; exit 1; }
  printf '{"tag_name": "%s"}' "$FAKE_LATEST" | answer ;;
"GET repos/"*"/tags?per_page=100")
  tags=${path#repos/} tags=${tags%/tags*}
  tags=$TAGS/tags-${tags/\//_}
  if [ -n "$paginate" ]; then grep -v '^gh: ' "$tags" || true; else head -n 1 "$tags"; fi | answer
  ! grep '^gh: ' "$tags" >&2 ;;
*) echo "gh: the fake does not know $method $path" >&2; exit 1 ;;
esac
`

func issuesSandbox(t *testing.T, issues ...issue) *sandbox {
	t.Helper()
	s := newSandbox(t, sample())
	if err := testfile.Write(filepath.Join(s.bin, "gh"), []byte(fakeIssuesGH), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(append([]issue{}, issues...))
	if err != nil {
		t.Fatal(err)
	}
	s.set("ISSUES=" + filepath.Join(s.tmp, "issues.json"))
	if err := testfile.Write(filepath.Join(s.tmp, "issues.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *sandbox) issues() []issue {
	s.t.Helper()
	var out []issue
	if err := json.Unmarshal([]byte(s.file(filepath.Join(s.tmp, "issues.json"))), &out); err != nil {
		s.t.Fatal(err)
	}
	return out
}

// writes are the calls that changed something on GitHub.
func (s *sandbox) writes() int {
	return strings.Count(s.log(), " -X ")
}

func TestKeepIssue(t *testing.T) {
	t.Parallel()
	s := issuesSandbox(t)
	keep := func(says string, args ...string) {
		t.Helper()
		if code, out := s.run("keep-issue.sh", args...); code != 0 || !strings.Contains(out, says) {
			t.Fatalf("%q: exit %d, want it to say %q:\n%s", args, code, says, out)
		}
	}
	body := s.write("body", "one\n\n`two` $HOME\n")
	keep("", "a-key", "--close", "never")
	if s.writes() != 0 {
		t.Errorf("there was no issue to close:\n%s", s.log())
	}
	keep("opened issue 1: A title", "a-key", "A title", body)
	if got := s.issues(); len(got) != 1 || got[0].Title != "A title" || got[0].Body != "<!-- rdk:a-key -->\none\n\n`two` $HOME" {
		t.Fatalf("%+v", got)
	}
	// Nobody gets a message each week for what they know.
	before := s.writes()
	keep("issue 1 says it already", "a-key", "A title", body)
	if s.writes() != before {
		t.Errorf("it wrote again:\n%s", s.log())
	}
	keep("changed issue 1: Another title", "a-key", "Another title", body)
	keep("opened issue 2", "a-key-2", "Something else", body)
	s.write("body", "three\n")
	keep("changed issue 1", "a-key", "Another title", body)
	keep("closed issue 1", "a-key", "--close", "It is done.")
	mustContain(t, "calls", s.log(), "issues/1/comments -f body=It is done.")
	got := s.issues()
	if len(got) != 2 || got[0].State != "closed" || got[0].Body != "<!-- rdk:a-key -->\nthree" || got[1].State != "open" {
		t.Errorf("%+v", got)
	}
	// A closed one stays closed.
	keep("opened issue 3", "a-key", "A title", body)
}

// Anybody can write the key into an issue of theirs, and the workflow would then write
// there.
func TestKeepIssueTouchesOnlyItsOwn(t *testing.T) {
	t.Parallel()
	const marker = "<!-- rdk:a-key -->\n"
	person := byBot(1, "a person's", marker+"x")
	person.User.Login = "someone"
	pull := byBot(2, "a pull request", marker+"x")
	pull.PullRequest = &struct{}{}
	closed := byBot(3, "closed", marker+"x")
	closed.State = "closed"
	quoted := byBot(4, "quoted", "> "+marker)
	empty := byBot(5, "empty", "")
	s := issuesSandbox(t, person, pull, closed, quoted, empty)
	body := s.write("body", "new")
	if code, out := s.run("keep-issue.sh", "a-key", "T", body); code != 0 || !strings.Contains(out, "opened issue 6") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	if code, out := s.run("keep-issue.sh", "a-key", "--close", "x"); code != 0 || strings.TrimSpace(out) != "closed issue 6" {
		t.Errorf("exit %d:\n%s", code, out)
	}
	// Two of its own, such as after somebody opened one again: all are closed.
	s = issuesSandbox(t, person, byBot(2, "a", marker+"x"), byBot(3, "b", marker+"x"))
	if code, out := s.run("keep-issue.sh", "a-key", "--close", "x"); code != 0 || out != "closed issue 2\nclosed issue 3\n" {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func TestKeepIssueWithoutIssues(t *testing.T) {
	t.Parallel()
	s := issuesSandbox(t)
	body := s.write("body", "x")
	s.set("FAKE_HAS_ISSUES=false")
	for _, args := range [][]string{{"a-key", "T", body}, {"a-key", "--close", "x"}} {
		if code, out := s.run("keep-issue.sh", args...); code != 0 || !strings.HasPrefix(out, "::notice::issues are switched off in Acme-Org/acme") || s.writes() != 0 {
			t.Errorf("exit %d:\n%s", code, out)
		}
	}
	s.set("FAKE_HAS_ISSUES=true")
	for _, method := range []string{"GET", "POST"} {
		s.set("FAKE_REFUSES=" + method)
		if code, out := s.run("keep-issue.sh", "a-key", "T", body); code != 1 || !strings.Contains(out, "HTTP 403") || strings.Count(out, "::error::") != 1 {
			t.Errorf("%s: exit %d:\n%s", method, code, out)
		}
	}
	if code, _ := s.run("keep-issue.sh", "A key", "T", body); code == 0 {
		t.Error("it took a key that could end the comment that holds it")
	}
}

func rdkSandbox(t *testing.T, have, latest string, issues ...issue) *sandbox {
	t.Helper()
	s := issuesSandbox(t, issues...)
	s.write("rdk-managed/manifest.json", `{"rdk_version": "`+have+`"}`)
	s.set("FAKE_LATEST=" + latest)
	return s
}

func TestRdkRelease(t *testing.T) {
	t.Parallel()
	const marker = "<!-- rdk:rdk-release -->\n"
	old := byBot(1, "rdk v0.3.9 is out", marker+"x")
	for name, tt := range map[string]struct {
		have, latest string
		issues       []issue
		says         string
		open         string // the title of the issue that is open at the end
	}{
		"a newer one":                    {"v0.3.9", "v0.3.10", nil, "opened issue 1", "rdk v0.3.10 is out"},
		"newer than the issue says":      {"v0.3.8", "v0.3.10", []issue{old}, "changed issue 1", "rdk v0.3.10 is out"},
		"up to date":                     {"v0.3.10", "v0.3.10", nil, "is the latest release", ""},
		"brought up to date":             {"v0.3.9", "v0.3.9", []issue{old}, "closed issue 1", ""},
		"newer than the latest":          {"v0.4.0", "v0.3.10", []issue{old}, "closed issue 1", ""},
		"a development build":            {"dev", "v0.3.10", nil, "not a release, so there is nothing to compare", ""},
		"a commit's version":             {"v0.3.6-0.20261227000000-abcdef123456", "v0.3.5", nil, "not a release", ""},
		"a version before a release":     {"v1.0.0-rc.1", "v0.3.5", []issue{old}, "closed issue 1", ""},
		"a build with changes":           {"v0.3.5+dirty", "v0.3.10", nil, "not a release", ""},
		"GitHub does not answer":         {"v0.3.9", "", []issue{old}, "::warning::GitHub does not say which release", "rdk v0.3.9 is out"},
		"GitHub answers something else":  {"v0.3.9", "nightly`x`", []issue{old}, "::warning::GitHub does not say which release", "rdk v0.3.9 is out"},
		"the latest is before a release": {"v0.3.9", "v0.4.0-rc.1", nil, "::warning::GitHub does not say which release", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := rdkSandbox(t, tt.have, tt.latest, tt.issues...)
			code, out := s.run("rdk-release.sh")
			if code != 0 || !strings.Contains(out, tt.says) || strings.Contains(out, "::error::") {
				t.Errorf("exit %d, want it to say %q:\n%s", code, tt.says, out)
			}
			var open []string
			for _, i := range s.issues() {
				if i.State == "open" {
					open = append(open, i.Title)
				}
			}
			if got := strings.Join(open, ", "); got != tt.open {
				t.Errorf("open: %q, want %q", got, tt.open)
			}
		})
	}
}

// The commands are those of the README, which people read too.
func TestTheRdkIssueSaysHowToUpgrade(t *testing.T) {
	t.Parallel()
	s := rdkSandbox(t, "v0.3.5", "v0.4.0")
	if code, out := s.run("rdk-release.sh"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	body := s.issues()[0].Body
	mustContain(t, "the issue", body, "uses rdk v0.3.5", "https://github.com/jarrod-lowe/rdk/releases/tag/v0.4.0",
		"https://github.com/jarrod-lowe/rdk/blob/v0.4.0/README.md#upgrade")
	mustNotContain(t, "the issue", body, "$rdk", "$latest", `\`)
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, upgrade, _ := strings.Cut(string(readme), "\n## Upgrade\n")
	upgrade, _, _ = strings.Cut(upgrade, "\n## ")
	commands := func(what, text string) string {
		var blocks []string
		for _, m := range regexp.MustCompile("(?s)   ```sh\n(.*?)   ```\n").FindAllStringSubmatch(text, -1) {
			blocks = append(blocks, m[1])
		}
		if len(blocks) != 2 {
			t.Fatalf("%s has %d blocks of commands, want 2:\n%s", what, len(blocks), text)
		}
		return strings.Join(blocks, "\n")
	}
	if got, want := commands("the issue", body), strings.ReplaceAll(commands("the README", upgrade), "@latest", "@v0.4.0"); got != want {
		t.Errorf("the issue has\n%s\nand the README\n%s", got, want)
	}
}

// The workflow also looks for vulnerabilities. It must not be red for something else.
func TestRdkReleaseNeverFailsForGitHub(t *testing.T) {
	t.Parallel()
	for _, env := range []string{"FAKE_REFUSES=GET", "FAKE_REFUSES=POST", "FAKE_HAS_ISSUES=false"} {
		s := rdkSandbox(t, "v0.3.5", "v0.4.0")
		s.set(env)
		if code, out := s.run("rdk-release.sh"); code != 0 || strings.Contains(out, "::error::") || strings.Count(out, "::warning::")+strings.Count(out, "::notice::") != 1 {
			t.Errorf("%s: exit %d:\n%s", env, code, out)
		}
	}
	s := rdkSandbox(t, "", "v0.4.0")
	s.write("rdk-managed/manifest.json", "{}")
	if code, out := s.run("rdk-release.sh"); code == 0 || !strings.Contains(out, "::error::cannot read the version of rdk") {
		t.Errorf("a broken manifest: exit %d:\n%s", code, out)
	}
}
