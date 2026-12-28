package bootstrap

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// fakeRulesets is a gh that keeps the rulesets of one repository as files in $STATE, and
// logs each call that writes to $CALLS. Like GitHub, it adds what a ruleset was not sent
// with: ids, dates and settings. $STATE/<name>.error is what a call fails with.
const fakeRulesets = `#!/usr/bin/env bash
fail() { if [ -f "$STATE/$1.error" ]; then cat "$STATE/$1.error" >&2; exit 1; fi; }
give() { if [ -f "$STATE/$1" ]; then cat "$STATE/$1"; else echo "gh: Not Found (HTTP 404)" >&2; exit 1; fi; }
save() { # id
  jq --argjson id "$1" '. + {id: $id, source_type: "Repository", source: "acme/app", created_at: "2027-01-01"}
    | .rules |= (reverse | map(if .type == "pull_request" then .parameters = {allowed_merge_methods: ["merge", "squash"]} + .parameters
      elif .type == "required_status_checks" then .parameters = {do_not_enforce_on_create: false} + .parameters else . end))' "$body" >"$STATE/rulesets/$1.json"
  [ ! -f "$STATE/answer" ] || { jq -f "$STATE/answer" "$STATE/rulesets/$1.json" >"$STATE/x"; mv "$STATE/x" "$STATE/rulesets/$1.json"; }
  [ ! -f "$STATE/spoil" ] || { jq '.enforcement = "disabled"' "$STATE/rulesets/$1.json" >"$STATE/x"; mv "$STATE/x" "$STATE/rulesets/$1.json"; }
  cat "$STATE/rulesets/$1.json"
}
[ "$GH_HOST" = github.com ] || { echo "another host" >&2; exit 1; }
body=
prev=
for a in "$@"; do [ "$prev" != --input ] || body=$a; prev=$a; done
[ -z "$body" ] || printf '%s %s\n' "$*" "$(jq -c . "$body")" | sed 's/ --input [^ ]*//' >>"$CALLS"
case "$*" in
"repo view --json nameWithOwner --jq .nameWithOwner") echo acme/app ;;
"api repos/acme/app") fail repo; give repo ;;
"api repos/acme/app/branches/main") give branch ;;
"api repos/acme/app/branches/main/protection") fail classic; give classic ;;
"api --paginate repos/acme/app/rulesets?per_page=100")
  fail list
  for f in "$STATE"/rulesets/*.json; do [ -f "$f" ] || continue; jq '[{id, name, target, source_type, enforcement}]' "$f"; done ;;
"api --paginate repos/acme/app/rules/branches/main?per_page=100")
  fail rules
  echo x >>"$STATE/asked"
  if [ -f "$STATE/late" ] && [ "$(wc -l <"$STATE/asked")" -le "$(cat "$STATE/late")" ]; then echo '[]'; exit; fi
  for f in "$STATE"/rulesets/*.json; do [ -f "$f" ] || continue
    jq '[select(.enforcement == "active" and .target == "branch") | .id as $id | .rules[]? | . + {ruleset_id: $id}]' "$f"; done ;;
"api repos/acme/app/rulesets/"*) give "rulesets/${2##*/}.json" ;;
"api -H Accept: application/vnd.github.raw+json repos/acme/app/contents/.github/workflows/"*"?ref=main") give workflow ;;
"api -X POST repos/acme/app/rulesets --input"*) fail write; save "$((100 + $(ls "$STATE/rulesets" | wc -l)))" ;;
"api -X PUT repos/acme/app/rulesets/"*) fail write; id=${4##*/}; save "$id" ;;
*) echo "fake gh: unexpected call: $*" >&2; exit 1 ;;
esac
`

type protected struct {
	t          *testing.T
	dir, state string
}

func newProtected(t *testing.T) *protected {
	t.Helper()
	for _, tool := range []string{"jq", "bash", "diff"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	p := &protected{t: t, dir: t.TempDir()}
	p.state = filepath.Join(p.dir, "state")
	if err := os.MkdirAll(filepath.Join(p.state, "rulesets"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"protect.sh": string(protectScript), "bin/gh": fakeRulesets, "bin/sleep": "#!/bin/sh\n"} {
		f := filepath.Join(p.dir, name)
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := testfile.Write(f, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	p.set("repo", `{"default_branch": "main", "permissions": {"admin": true}}`)
	p.set("branch", `{"name": "main"}`)
	p.set("workflow", "jobs:\n  rdk-checks:\n    needs: x\n")
	return p
}

func (p *protected) set(name, content string) {
	p.t.Helper()
	if err := os.WriteFile(filepath.Join(p.state, name), []byte(content), 0o644); err != nil {
		p.t.Fatal(err)
	}
}

// edit changes a ruleset on the fake GitHub, with a jq program.
func (p *protected) edit(id, program string) {
	p.t.Helper()
	f := filepath.Join(p.state, "rulesets", id+".json")
	out, err := exec.Command("jq", program, f).Output()
	if err != nil {
		p.t.Fatal(err)
	}
	p.set("rulesets/"+id+".json", string(out))
}

// run runs protect.sh with an answer typed at a terminal, or with none if it is empty. It
// returns the exit code, all that it printed, and the calls that wrote.
func (p *protected) run(answer string, args ...string) (int, string, []string) {
	p.t.Helper()
	calls := filepath.Join(p.dir, "calls")
	os.Remove(calls)
	args = append([]string{filepath.Join(p.dir, "protect.sh"), "acme/app", ".github/workflows/rdk.yml", CheckJob}, args...)
	cmd := exec.Command("bash", args...)
	if answer != "" {
		script, err := exec.LookPath("script")
		if err != nil {
			p.t.Skip("script(1), which gives a terminal, is not installed")
		}
		cmd = exec.Command(script, "-qec", "bash "+strings.Join(args, " "), "/dev/null")
		cmd.Stdin = strings.NewReader(answer)
	}
	cmd.Env = append(os.Environ(), "PATH="+filepath.Join(p.dir, "bin")+":"+os.Getenv("PATH"), "STATE="+p.state, "CALLS="+calls, "GH_HOST=other.example.com")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	code := 0
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			p.t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	b, _ := os.ReadFile(calls)
	return code, strings.ReplaceAll(out.String(), "\r\n", "\n"), strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")[:strings.Count(string(b), "\n")]
}

func wants(t *testing.T, out string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(out, p) {
			t.Errorf("it does not say %q:\n%s", p, out)
		}
	}
}

const (
	allow = "--allow-protection"
	// What a project gets. Change these only on purpose: a mistake stops every merge.
	mainRules = `{"name":"rdk: main","target":"branch","enforcement":"active","bypass_actors":[],` +
		`"conditions":{"ref_name":{"include":["refs/heads/main"],"exclude":[]}},"rules":[{"type":"deletion"},{"type":"non_fast_forward"},` +
		`{"type":"pull_request","parameters":{"required_approving_review_count":0,"dismiss_stale_reviews_on_push":false,` +
		`"require_code_owner_review":false,"require_last_push_approval":false,"required_review_thread_resolution":false}},` +
		`{"type":"required_status_checks","parameters":{"strict_required_status_checks_policy":false,` +
		`"required_status_checks":[{"context":"rdk-checks","integration_id":15368}]}}]}`
	tagRules = `{"name":"rdk: release tags","target":"tag","enforcement":"active","bypass_actors":[],` +
		`"conditions":{"ref_name":{"include":["refs/tags/v*"],"exclude":[]}},` +
		`"rules":[{"type":"deletion"},{"type":"non_fast_forward"},{"type":"update"}]}`
)

func TestProtectMakesTheRulesetsAndThenChangesNothing(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		args []string
		want []string
	}{
		"a project":         {nil, []string{mainRules}},
		"with release tags": {[]string{"--release-tags"}, []string{mainRules, tagRules}},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProtected(t)
			code, out, calls := p.run("", append(tt.args, allow)...)
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			var want []string
			for _, w := range tt.want {
				want = append(want, "api -X POST repos/acme/app/rulesets "+w)
			}
			if diff := cmp.Diff(want, calls); diff != "" {
				t.Errorf("calls (-want +got):\n%s", diff)
			}
			wants(t, out, `+ the ruleset "rdk: main"`, "it changes only by a pull request, which needs no approval",
				`the check "rdk-checks" of GitHub Actions has to pass`, "enforcement status to Disabled", "main is protected")
			code, out, calls = p.run("", tt.args...)
			if code != 0 || len(calls) > 0 {
				t.Errorf("again: exit %d, and it wrote %q", code, calls)
			}
			wants(t, out, `= the ruleset "rdk: main" is right`, "Nothing to change: main is protected in acme/app.")
		})
	}
}

// rdk's own repository: its CI's check, the tags of releases, and the security features
// with immutable releases.
func TestSetupRepo(t *testing.T) {
	t.Parallel()
	const post = "api -X POST repos/acme/app/rulesets "
	rules := []string{post + strings.Replace(mainRules, CheckJob, "test", 1), post + tagRules}
	features := []string{putAlerts, putUpdates, patchScanning, patchPush, patchCodeQL, putReporting, putReleases}
	for name, tt := range map[string]struct {
		args  []string
		state map[string]string
		code  int
		want  []string
		says  string
	}{
		"all":                        {[]string{allow, allowSecurity}, nil, 0, append(rules[:2:2], features...), "immutable releases: on"},
		"yes to both":                {[]string{"--yes"}, nil, 0, append(rules[:2:2], features...), "immutable releases: on"},
		"only the rules are allowed": {[]string{allow}, nil, 1, rules, "not done, for the reasons above: the security features"},
		"only the features are":      {[]string{allowSecurity}, nil, 1, features, "not done, for the reasons above: protecting main"},
		"none is":                    {nil, nil, 1, nil, "not done, for the reasons above: protecting main, the security features"},
		"the rules cannot be read":   {[]string{allow, allowSecurity}, map[string]string{"list.error": "gh: no (HTTP 500)"}, 1, features, "not done, for the reasons above: protecting main"},
		"another argument":           {[]string{"--all"}, nil, 1, nil, "usage: setup-repo.sh"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newSecured(t)
			if err := testfile.Write(filepath.Join(p.dir, "bin", "gh-rulesets"), []byte(fakeRulesets), 0o755); err != nil {
				t.Fatal(err)
			}
			p.set("workflow", "jobs:\n  test:\n    needs: x\n")
			for k, v := range tt.state {
				p.set(k, v)
			}
			cmd := exec.Command("bash", append([]string{"../../scripts/setup-repo.sh"}, tt.args...)...)
			calls := filepath.Join(p.dir, "calls")
			cmd.Env = append(os.Environ(), "PATH="+filepath.Join(p.dir, "bin")+":"+os.Getenv("PATH"), "STATE="+p.state, "CALLS="+calls)
			out, _ := cmd.CombinedOutput()
			if code := cmd.ProcessState.ExitCode(); code != tt.code {
				t.Errorf("exit %d, want %d:\n%s", code, tt.code, out)
			}
			if strings.Contains(string(out), "does not have the check") {
				t.Errorf("it does not find the check:\n%s", out)
			}
			wants(t, string(out), tt.says)
			var want string
			for _, w := range tt.want {
				want += w + "\n"
			}
			got, _ := os.ReadFile(calls)
			if diff := cmp.Diff(want, string(got)); diff != "" {
				t.Errorf("calls (-want +got):\n%s", diff)
			}
		})
	}
}

func TestProtectAsks(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		answer string
		code   int
		writes int
		want   string
	}{
		"yes":         {"yes\n", 0, 1, "main is protected"},
		"no":          {"no\n", 1, 0, "the rules were not changed"},
		"just enter":  {"\n", 1, 0, "the rules were not changed"},
		"no terminal": {"", 1, 0, "There is no terminal to ask on: run this in one, or give --yes (or --allow-protection, for this alone)"},
	} {
		t.Run(name, func(t *testing.T) {
			code, out, calls := newProtected(t).run(tt.answer)
			if code != tt.code || len(calls) != tt.writes {
				t.Errorf("exit %d and %d writes, want %d and %d", code, len(calls), tt.code, tt.writes)
			}
			wants(t, out, tt.want)
		})
	}
}

// Without a question, it still shows what it will change, and says why it did not ask.
func TestProtectShowsTheListWithoutAsking(t *testing.T) {
	t.Parallel()
	for _, arg := range []string{"--yes", allow} {
		code, out, calls := newProtected(t).run("", arg)
		if code != 0 || len(calls) != 1 || strings.Contains(out, "Type yes") {
			t.Errorf("%s: exit %d, %q:\n%s", arg, code, calls, out)
		}
		list, _, _ := strings.Cut(out, "Allowed by "+arg+".")
		wants(t, list, `+ the ruleset "rdk: main"`, `the check "rdk-checks" of GitHub Actions has to pass`)
	}
}

func TestProtectPutsItsRulesetRight(t *testing.T) {
	t.Parallel()
	const put = "api -X PUT repos/acme/app/rulesets/100 "
	for name, tt := range map[string]struct {
		edit string // of what GitHub has
		want string // the body sent, or empty if it is right
		says []string
	}{
		"switched off": {`.enforcement = "disabled"`, mainRules, []string{`-  "enforcement": "disabled"`, `+  "enforcement": "active"`}},
		"another check": {`(.rules[] | select(.type == "required_status_checks") | .parameters.required_status_checks) = [{context: "plan (dev)"}]`,
			mainRules, []string{`-            "context": "plan (dev)"`}},
		"any source":  {`del(.rules[] | select(.type == "required_status_checks") | .parameters.required_status_checks[0].integration_id)`, mainRules, []string{`+            "integration_id": 15368`}},
		"a rule less": {`.rules |= map(select(.type != "deletion"))`, mainRules, nil},
		"a rule more": {`.rules += [{type: "required_signatures"}]`, mainRules, []string{`"type": "required_signatures"`}},
		// Kept.
		"approvals": {`(.rules[] | select(.type == "pull_request") | .parameters.required_approving_review_count) = 2`, "", nil},
		"bypass":    {`.bypass_actors = [{actor_id: 5, actor_type: "RepositoryRole", bypass_mode: "always"}]`, "", []string{"can bypass this ruleset, and that is kept"}},
		"approvals, and switched off": {`(.rules[] | select(.type == "pull_request") | .parameters.required_approving_review_count) = 2 | .enforcement = "disabled"`,
			`"required_approving_review_count":2`, nil},
		"a setting of the check's rule": {`(.rules[] | select(.type == "required_status_checks") | .parameters) += {do_not_enforce_on_create: true, later: false} | .enforcement = "disabled"`,
			`"parameters":{"do_not_enforce_on_create":true,"strict_required_status_checks_policy":false,"required_status_checks":[{"context":"rdk-checks","integration_id":15368}],"later":false}`, nil},
		"a setting of the check": {`(.rules[] | select(.type == "required_status_checks") | .parameters.required_status_checks[0].later) = "x" | .enforcement = "disabled"`,
			`[{"context":"rdk-checks","integration_id":15368,"later":"x"}]`, nil},
		"settings of another rule, and of the conditions": {`(.rules[] | select(.type == "deletion") | .parameters.later) = 1 | .conditions.later = {a: 1} | .enforcement = "disabled"`,
			`"conditions":{"ref_name":{"include":["refs/heads/main"],"exclude":[]},"later":{"a":1}},"rules":[{"type":"deletion","parameters":{"later":1}}`, nil},
		"no conditions":         {`del(.conditions)`, mainRules, []string{`+        "refs/heads/main"`}},
		"conditions are null":   {`.conditions = null`, mainRules, []string{`+        "refs/heads/main"`}},
		"conditions are empty":  {`.conditions = {}`, mainRules, []string{`+        "refs/heads/main"`}},
		"the condition is null": {`.conditions = {ref_name: null}`, mainRules, []string{`+        "refs/heads/main"`}},
		// Not kept, so it is shown.
		"what the script does not know": {`.later = false | .rules += [{type: "code_scanning", parameters: {tools: ["x"]}}] | .enforcement = "disabled"`,
			mainRules, []string{`-  "later": false`, `-        "tools": [`}},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProtected(t)
			if code, out, _ := p.run("", allow); code != 0 {
				t.Fatal(out)
			}
			p.edit("100", tt.edit)
			code, out, calls := p.run("", allow)
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			wants(t, out, tt.says...)
			if tt.want == "" {
				if len(calls) > 0 {
					t.Errorf("it wrote %q", calls)
				}
				return
			}
			if len(calls) != 1 || !strings.HasPrefix(calls[0], put) || !strings.Contains(calls[0], tt.want) && !sameButMergeMethods(t, strings.TrimPrefix(calls[0], put), tt.want) {
				t.Errorf("it wrote %q, want %s", calls, tt.want)
			}
			if _, out, calls := p.run(""); len(calls) > 0 || !strings.Contains(out, "Nothing to change") {
				t.Errorf("again:\n%s", out)
			}
		})
	}
}

// sameButMergeMethods: an update sends back the merge methods, and what else GitHub gave.
func sameButMergeMethods(t *testing.T, got, want string) bool {
	t.Helper()
	got = strings.Replace(got, `"allowed_merge_methods":["merge","squash"],`, "", 1)
	got = strings.Replace(got, `"do_not_enforce_on_create":false,`, "", 1)
	var g, w any
	if json.Unmarshal([]byte(got), &g) != nil || json.Unmarshal([]byte(want), &w) != nil {
		return false
	}
	return cmp.Equal(g, w)
}

// Nobody can approve a change that is not shown.
func TestProtectChangesNothingThatItCannotShow(t *testing.T) {
	t.Parallel()
	p := newProtected(t)
	if code, out, _ := p.run("", allow); code != 0 {
		t.Fatal(out)
	}
	p.edit("100", `.enforcement = "disabled"`)
	if err := testfile.Write(filepath.Join(p.dir, "bin", "diff"), []byte("#!/bin/sh\necho 'diff: no memory' >&2\nexit 2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, out, calls := p.run("", allow)
	if code != 1 || len(calls) > 0 {
		t.Errorf("exit %d, and it wrote %q", code, calls)
	}
	wants(t, out, "diff: no memory", `cannot show what would change in the ruleset "rdk: main", so nothing was changed`)
}

// GitHub may answer with defaults, in another order, and without what is off or empty.
func TestProtectTakesDefaultsForWhatWasAsked(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		answer string // what GitHub does to a ruleset that it was sent
		ok     bool
	}{
		"more settings": {`.rules |= map(.parameters += {new_setting: true}) | .conditions.new = {} | .new = 1`, true},
		"without what is off or empty": {`del(.bypass_actors, .conditions.ref_name.exclude)
			| .rules |= map(del(.parameters.strict_required_status_checks_policy, .parameters.require_code_owner_review))`, true},
		"null":                    {`.bypass_actors = null | .conditions.ref_name.exclude = null`, true},
		"another branch as well":  {`.conditions.ref_name.include += ["refs/heads/x"]`, false},
		"up to date is asked for": {`(.rules[] | select(.type == "required_status_checks") | .parameters.strict_required_status_checks_policy) = true`, false},
		"an approval":             {`(.rules[] | select(.type == "pull_request") | .parameters.required_approving_review_count) = 1`, false},
		"another rule":            {`.rules += [{type: "required_signatures"}]`, false},
		"another check":           {`(.rules[] | select(.type == "required_status_checks") | .parameters.required_status_checks) += [{context: "x"}]`, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProtected(t)
			p.set("answer", tt.answer)
			code, out, _ := p.run("", "--release-tags", allow)
			if tt.ok {
				if code != 0 {
					t.Fatalf("exit %d:\n%s", code, out)
				}
				_, out, calls := p.run("", "--release-tags")
				if len(calls) > 0 || !strings.Contains(out, "Nothing to change") {
					t.Errorf("again, it wrote %q:\n%s", calls, out)
				}
			} else if code != 1 || !strings.Contains(out, "but not as asked") {
				t.Errorf("exit %d:\n%s", code, out)
			}
		})
	}
}

func TestProtectSeesThatGitHubEnforcesTheRules(t *testing.T) {
	t.Parallel()
	t.Run("after a moment", func(t *testing.T) {
		p := newProtected(t)
		p.set("late", "3")
		if code, out, _ := p.run("", allow); code != 0 || !strings.Contains(out, "main is protected") {
			t.Errorf("exit %d:\n%s", code, out)
		}
	})
	t.Run("right, and no longer enforced", func(t *testing.T) {
		p := newProtected(t)
		p.run("", allow)
		p.set("late", "99")
		code, out, calls := p.run("", allow)
		if code != 1 || len(calls) > 0 {
			t.Errorf("exit %d, and it wrote %q", code, calls)
		}
		wants(t, out, `= the ruleset "rdk: main" is right`, "main is NOT protected")
	})
}

func TestProtectLeavesWhatOthersMade(t *testing.T) {
	t.Parallel()
	p := newProtected(t)
	p.set("rulesets/7.json", `{"id": 7, "name": "mine", "target": "branch", "source_type": "Repository", "enforcement": "active"}`)
	// An organization's ruleset can have the same name, and is not this repository's.
	p.set("rulesets/8.json", `{"id": 8, "name": "rdk: main", "target": "branch", "source_type": "Organization", "enforcement": "active"}`)
	p.set("classic", `{}`)
	code, out, calls := p.run("", allow)
	if code != 0 || len(calls) != 1 || !strings.Contains(calls[0], "-X POST") {
		t.Errorf("exit %d, and it wrote %q", code, calls)
	}
	wants(t, out, `left alone: "mine", "rdk: main"`, "a classic branch protection too, which is left alone")
}

func TestProtectSaysWhatIsWrong(t *testing.T) {
	t.Parallel()
	const upgrade = "gh: Upgrade to GitHub Pro or make this repository public to enable this feature. (HTTP 403)\n"
	for name, tt := range map[string]struct {
		state map[string]string
		code  int
		want  string
	}{
		"a plan without rulesets":           {map[string]string{"list.error": upgrade}, 1, "GitHub has no rulesets for a private repository on its Free plan"},
		"a plan that only refuses to write": {map[string]string{"write.error": upgrade}, 1, "GitHub has no rulesets for a private repository on its Free plan"},
		"not an administrator":              {map[string]string{"repo": `{"default_branch": "main", "permissions": {"admin": false}}`}, 1, "needs an administrator of acme/app"},
		"a token that may not":              {map[string]string{"write.error": "gh: Resource not accessible by personal access token (HTTP 403)\n"}, 1, "a token needs permission to administer the repository"},
		"refused":                           {map[string]string{"write.error": "gh: Validation Failed (HTTP 422)\n"}, 1, `GitHub refused the ruleset "rdk: main": gh: Validation Failed`},
		"saved, and never enforced":         {map[string]string{"late": "99"}, 1, `main is NOT protected: the ruleset "rdk: main" is saved, but GitHub is not enforcing it`},
		"no answer about what is enforced":  {map[string]string{"rules.error": "gh: Server Error (HTTP 500)\n"}, 1, "GitHub does not say whether it enforces it"},
		"saved otherwise":                   {map[string]string{"spoil": ""}, 1, "but not as asked"},
		"no repository":                     {map[string]string{"repo.error": "gh: Not Found (HTTP 404)\n"}, 1, "cannot look up the repository acme/app"},
		"the list fails":                    {map[string]string{"list.error": "gh: Server Error (HTTP 500)\n"}, 1, "cannot list the rulesets"},
		"two of the name": {map[string]string{
			"rulesets/1.json": `{"id": 1, "name": "rdk: main", "source_type": "Repository"}`,
			"rulesets/2.json": `{"id": 2, "name": "rdk: main", "source_type": "Repository"}`}, 1, "more than one ruleset called"},
		"another default branch":    {map[string]string{"repo": `{"default_branch": "develop", "permissions": {"admin": true}}`}, 0, "the default branch is not main"},
		"classic cannot be read":    {map[string]string{"classic.error": "gh: no (HTTP 500)\n"}, 0, "did not say whether main has a classic branch protection"},
		"the workflow has no check": {map[string]string{"workflow": "jobs:\n  plan:\n"}, 0, "Until the pull request that adds it is merged, only that one can merge"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProtected(t)
			for k, v := range tt.state {
				p.set(k, v)
			}
			code, out, _ := p.run("", allow)
			if code != tt.code {
				t.Errorf("exit %d, want %d", code, tt.code)
			}
			wants(t, out, tt.want)
			if tt.code != 0 && strings.Contains(out, "main is protected") {
				t.Errorf("it says that main is protected:\n%s", out)
			}
		})
	}
	t.Run("no main yet", func(t *testing.T) {
		p := newProtected(t)
		os.Remove(filepath.Join(p.state, "branch"))
		code, out, calls := p.run("", allow)
		if code != 1 || len(calls) > 0 {
			t.Errorf("exit %d, and it wrote %q", code, calls)
		}
		wants(t, out, "push a first commit to main")
	})
}

// A required check that never reports stops every merge, so the names must be those of
// real jobs, with no name of their own and no matrix.
func TestTheRequiredChecksExist(t *testing.T) {
	t.Parallel()
	setup, err := os.ReadFile("../../scripts/setup-repo.sh")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`"\$repository" \.github/workflows/ci\.yml (\S+) --release-tags`).FindSubmatch(setup)
	if m == nil {
		t.Fatal("setup-repo.sh names no check of ci.yml")
	}
	for file, check := range map[string]string{"../pipeline/static/workflow.yml": CheckJob, "../../.github/workflows/ci.yml": string(m[1])} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		_, rest, ok := strings.Cut(string(b), "\n  "+check+":\n")
		job, _, _ := strings.Cut(rest+"\n  end:", "\n  end:")
		if i := regexp.MustCompile(`(?m)^  \S`).FindStringIndex(job); i != nil {
			job = job[:i[0]]
		}
		if !ok || regexp.MustCompile(`(?m)^    (name|strategy):`).MatchString(job) || !strings.Contains(string(b), "pull_request:") {
			t.Errorf("%s has no job that always reports as %q", file, check)
		}
	}
	b, _ := os.ReadFile("../../.github/workflows/ci.yml")
	if regexp.MustCompile(`(?m)^    paths`).Match(b) {
		t.Error("ci.yml can skip a pull request, which then can never merge")
	}
	for _, m := range regexp.MustCompile(`(?m)^    if: (.*)$`).FindAllSubmatch(b, -1) {
		if string(m[1]) != "${{ always() }}" {
			t.Errorf("a job of ci.yml has if: %s: GitHub counts a required job that is skipped as passed", m[1])
		}
	}
}
