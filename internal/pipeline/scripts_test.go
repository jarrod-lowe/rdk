package pipeline

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The scripts are run for real, in a tree laid out as a checkout, with fake
// aws, terraform, gh and go first on PATH. Each fake logs its arguments to
// $CALLS and answers as the test's environment says.

const fakeAWS = `#!/bin/sh
echo "aws $*" >> "$CALLS"
case "$*" in
*list-objects-v2*)
  prefix=
  prev=
  for a in "$@"; do
    if [ "$prev" = --prefix ]; then prefix=$a; fi
    prev=$a
  done
  case "${FAKE_LIST:-exact}" in
  exact) printf '{"Contents": [{"Key": "%s"}]}\n' "$prefix" ;;
  near) printf '{"Contents": [{"Key": "%s.tflock"}]}\n' "$prefix" ;;
  none) ;;
  nobucket) echo 'An error occurred (NoSuchBucket) when calling the ListObjectsV2 operation: The specified bucket does not exist' >&2; exit 254 ;;
  *) echo 'An error occurred (AccessDenied) when calling the ListObjectsV2 operation: User is not authorized' >&2; exit 254 ;;
  esac ;;
esac
`

const fakeTerraform = `#!/bin/sh
chdir=${1#-chdir=}
shift
echo "terraform $*" >> "$CALLS"
case "$1" in
init)
  if [ -e "$chdir/backend_override.tf.json" ]; then echo "(init saw the backend override)" >> "$CALLS"; fi ;;
show) cat "$FAKE_PLAN_JSON" ;;
esac
`

const fakeGH = `#!/bin/sh
echo "gh $*" >> "$CALLS"
if [ -n "$FAKE_GH_FAIL" ]; then echo "gh: HTTP 500" >&2; exit 1; fi
for a in "$@"; do
  case "$a" in body=@*) cat "${a#body=@}" > "$CALLS.body" ;; esac
done
case "$*" in
*issues/*/comments*)
  case "$*" in
  *POST*|*PATCH*) ;;
  *--paginate*) cat "$FAKE_COMMENTS"; if [ -n "$FAKE_COMMENTS2" ]; then cat "$FAKE_COMMENTS2"; fi ;;
  *) cat "$FAKE_COMMENTS" ;;
  esac ;;
*environments/*)
  if [ -n "$FAKE_ENV_ERR" ]; then echo "$FAKE_ENV_ERR" >&2; exit 1; fi
  cat "$FAKE_ENV_RESPONSE" ;;
esac
`

const fakeGo = `#!/bin/sh
echo "go $*" >> "$CALLS"
case "$1" in
env) echo "$FAKE_GOPATH" ;;
install)
  mkdir -p "$FAKE_GOPATH/bin"
  cat > "$FAKE_GOPATH/bin/rdk" <<'EOF'
#!/bin/sh
echo "rdk $*" >> "$CALLS"
if [ -n "$FAKE_RDK_CHANGES" ]; then echo changed > rdk-managed/generated.txt; fi
EOF
  chmod +x "$FAKE_GOPATH/bin/rdk" ;;
esac
`

type sandbox struct {
	t     *testing.T
	repo  string
	bin   string
	calls string
	tmp   string
	env   []string
}

// newSandbox lays the rendered pipeline out as a checkout of a repository.
func newSandbox(t *testing.T, spec Spec) *sandbox {
	t.Helper()
	for _, tool := range []string{"jq", "bash"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	s := &sandbox{t: t, repo: t.TempDir(), bin: t.TempDir(), tmp: t.TempDir()}
	s.calls = filepath.Join(t.TempDir(), "calls")
	render(t, spec).writeTo(t, s.repo)
	if err := os.MkdirAll(filepath.Join(s.repo, "rdk-managed", "terraform"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"aws": fakeAWS, "terraform": fakeTerraform, "gh": fakeGH, "go": fakeGo} {
		if err := os.WriteFile(filepath.Join(s.bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s.env = []string{
		"PATH=" + s.bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"CALLS=" + s.calls, "RUNNER_TEMP=" + s.tmp,
		"GITHUB_OUTPUT=" + filepath.Join(s.tmp, "output"), "GITHUB_ENV=" + filepath.Join(s.tmp, "env"),
		"FAKE_GOPATH=" + filepath.Join(s.tmp, "gopath"),
	}
	return s
}

func (s *sandbox) set(kv ...string) { s.env = append(s.env, kv...) }

func (s *sandbox) write(rel, content string) string {
	s.t.Helper()
	p := filepath.Join(s.repo, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		s.t.Fatal(err)
	}
	return p
}

// run runs a pipeline script and returns its exit code and combined output.
func (s *sandbox) run(script string, args ...string) (int, string) {
	s.t.Helper()
	cmd := exec.Command("bash", append([]string{filepath.Join(s.repo, "rdk-managed", "pipeline", script)}, args...)...)
	cmd.Env = append(os.Environ(), s.env...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), out.String()
	} else if err != nil {
		s.t.Fatal(err)
	}
	return 0, out.String()
}

func (s *sandbox) log() string {
	b, _ := os.ReadFile(s.calls)
	return string(b)
}

func (s *sandbox) file(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}

func mustContain(t *testing.T, what, got string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("%s lacks %q:\n%s", what, w, got)
		}
	}
}

func mustNotContain(t *testing.T, what, got string, nots ...string) {
	t.Helper()
	for _, n := range nots {
		if strings.Contains(got, n) {
			t.Errorf("%s contains %q:\n%s", what, n, got)
		}
	}
}

func TestMatricesAndEnvironmentOutputs(t *testing.T) {
	s := newSandbox(t, sample())
	if code, out := s.run("matrices.sh"); code != 0 {
		t.Fatalf("matrices.sh: %d\n%s", code, out)
	}
	mustContain(t, "outputs", s.file(filepath.Join(s.tmp, "output")),
		`all=["dev","prod","stage"]`, `first_wave=["dev","stage"]`, `production=["prod"]`)

	if code, out := s.run("environment.sh", "prod"); code != 0 {
		t.Fatalf("environment.sh: %d\n%s", code, out)
	}
	mustContain(t, "outputs", s.file(filepath.Join(s.tmp, "output")),
		"type=production", "account=222222222222", "region=us-east-1",
		"plan_role_arn=arn:aws:iam::222222222222:role/acme-prod-rdk-plan",
		"apply_role_arn=arn:aws:iam::222222222222:role/acme-prod-rdk-apply",
		"state_key=acme/prod/terraform.tfstate")
	mustContain(t, "RDK_ variables", s.file(filepath.Join(s.tmp, "env")),
		"RDK_ENVIRONMENT=prod", "RDK_ENVIRONMENT_TYPE=production", "RDK_ACCOUNT=222222222222", "RDK_REGION=us-east-1")

	code, out := s.run("environment.sh", "qa")
	if code == 0 {
		t.Error("an unknown environment was accepted")
	}
	mustContain(t, "unknown environment", out, "environment qa is not in rdk-managed/pipeline/environments.json")
}

func TestAssumeFailureMessage(t *testing.T) {
	s := newSandbox(t, sample())
	code, out := s.run("assume-failed.sh", "prod")
	if code == 0 {
		t.Error("assume-failed.sh succeeded")
	}
	mustContain(t, "message", out, "environment `prod` (account 222222222222) is not bootstrapped, or its roles trust another repository: see rdk-managed/bootstrap/222222222222/README.md")
}

func TestHooks(t *testing.T) {
	s := newSandbox(t, sample())
	s.set("RDK_ENVIRONMENT=dev")
	if code, out := s.run("run-hook.sh", "pre-plan"); code != 0 || !strings.Contains(out, "no hook hooks/pre-plan") {
		t.Errorf("absent hook: %d\n%s", code, out)
	}
	hook := s.write("hooks/pre-plan", "#!/bin/sh\necho \"hook ran for $RDK_ENVIRONMENT in $(basename \"$PWD\")\"\n")
	code, out := s.run("run-hook.sh", "pre-plan")
	if code != 0 || !strings.Contains(out, "::warning::hooks/pre-plan exists but is not executable") || strings.Contains(out, "hook ran") {
		t.Errorf("non-executable hook: %d\n%s", code, out)
	}
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}
	code, out = s.run("run-hook.sh", "pre-plan")
	if code != 0 || !strings.Contains(out, "hook ran for dev in "+filepath.Base(s.repo)) {
		t.Errorf("executable hook (it runs at the repository root): %d\n%s", code, out)
	}
	s.write("hooks/pre-apply", "#!/bin/sh\nexit 7\n")
	if err := os.Chmod(filepath.Join(s.repo, "hooks", "pre-apply"), 0o755); err != nil {
		t.Fatal(err)
	}
	if code, _ := s.run("run-hook.sh", "pre-apply"); code != 7 {
		t.Errorf("a failing hook exited %d, want 7", code)
	}
}

const planJSON = `{
  "format_version": "1.2",
  "variables": {"db_password": {"value": "hunter2"}},
  "resource_changes": [
    {"address": "module.photos.aws_s3_bucket.this", "change": {"actions": ["create"], "before": null, "after": {"tags": {"secret": "hunter2"}}, "after_sensitive": {}}},
    {"address": "aws_db_instance.db", "change": {"actions": ["update"], "before": {"password": "hunter2"}, "after": {"password": "hunter3"}}},
    {"address": "aws_iam_role.old", "change": {"actions": ["delete"], "before": {"x": 1}, "after": null}},
    {"address": "aws_lambda_function.f", "change": {"actions": ["delete", "create"], "before": {}, "after": {}}},
    {"address": "aws_unchanged.u", "change": {"actions": ["no-op"], "before": {}, "after": {}}},
    {"address": "data.aws_caller_identity.me", "change": {"actions": ["read"], "before": null, "after": {}}}
  ],
  "output_changes": {"token": {"actions": ["create"], "after": "hunter2", "after_sensitive": true}}
}`

func TestFirstPlanUsesEmptyLocalState(t *testing.T) {
	s := newSandbox(t, sample())
	s.write("plan.json", planJSON)
	s.set("FAKE_LIST=none", "FAKE_PLAN_JSON="+filepath.Join(s.repo, "plan.json"))
	code, out := s.run("plan.sh", "dev")
	if code != 0 {
		t.Fatalf("plan.sh: %d\n%s", code, out)
	}
	log := s.log()
	mustContain(t, "calls", log,
		"aws s3api list-objects-v2 --bucket rdk-terraform-state-111111111111-ap-southeast-2-an --prefix acme/dev/terraform.tfstate --max-keys 1 --region ap-southeast-2",
		"terraform plan -input=false -no-color -lock=false",
		"(init saw the backend override)", "workspace select -or-create dev", "-var-file=environments/dev.tfvars.json")
	mustNotContain(t, "calls", log, "-backend-config")
	override := s.file(filepath.Join(s.repo, "rdk-managed", "terraform", "backend_override.tf.json"))
	mustContain(t, "override", override, `"local"`)
	mustNotContain(t, "override", override, "s3")
	mustContain(t, "summary", s.file(filepath.Join(s.tmp, "rdk-plan-dev.md")), "first plan")
}

func TestPlanWithExistingStateUsesTheBackend(t *testing.T) {
	s := newSandbox(t, sample())
	s.write("plan.json", planJSON)
	s.set("FAKE_PLAN_JSON=" + filepath.Join(s.repo, "plan.json"))
	if code, out := s.run("plan.sh", "prod"); code != 0 {
		t.Fatalf("plan.sh: %d\n%s", code, out)
	}
	log := s.log()
	mustContain(t, "calls", log, "init -input=false -no-color -reconfigure -backend-config=environments/prod.s3.tfbackend",
		"--bucket rdk-terraform-state-222222222222-us-east-1-an --prefix acme/prod/terraform.tfstate --max-keys 1 --region us-east-1",
		"-lock=false")
	mustNotContain(t, "calls", log, "(init saw the backend override)")
	if _, err := os.Stat(filepath.Join(s.repo, "rdk-managed", "terraform", "backend_override.tf.json")); err == nil {
		t.Error("an override was written although the state exists")
	}
	mustNotContain(t, "summary", s.file(filepath.Join(s.tmp, "rdk-plan-prod.md")), "first plan")
}

// A near-miss (the lock file, a backup) is not the state: the check is for the
// exact key, so the plan is a first plan.
func TestOnlyANearMissKeyCountsAsNoState(t *testing.T) {
	s := newSandbox(t, sample())
	s.write("plan.json", planJSON)
	s.set("FAKE_LIST=near", "FAKE_PLAN_JSON="+filepath.Join(s.repo, "plan.json"))
	if code, out := s.run("plan.sh", "dev"); code != 0 {
		t.Fatalf("plan.sh: %d\n%s", code, out)
	}
	mustContain(t, "calls", s.log(), "(init saw the backend override)")
	mustNotContain(t, "calls", s.log(), "-backend-config")
}

func TestListErrorsFailThePlan(t *testing.T) {
	for mode, msg := range map[string]string{"nobucket": "NoSuchBucket", "denied": "AccessDenied"} {
		t.Run(mode, func(t *testing.T) {
			s := newSandbox(t, sample())
			s.set("FAKE_LIST=" + mode)
			code, out := s.run("plan.sh", "dev")
			if code == 0 {
				t.Fatal("plan.sh carried on after an error")
			}
			mustContain(t, "message", out, "could not check for state", msg)
			mustNotContain(t, "calls", s.log(), "terraform init", "terraform plan")
			if _, err := os.Stat(filepath.Join(s.repo, "rdk-managed", "terraform", "backend_override.tf.json")); err == nil {
				t.Error("an override was written after a real error")
			}
		})
	}
}

func TestPlanSummaryHoldsChangesNeverValues(t *testing.T) {
	s := newSandbox(t, sample())
	plan := s.write("plan.json", planJSON)
	code, out := s.run("plan-summary.sh", "dev", "false", plan)
	if code != 0 {
		t.Fatalf("plan-summary.sh: %d\n%s", code, out)
	}
	mustContain(t, "summary", out,
		"<!-- rdk-plan:dev -->", "### Plan for `dev`", "Plan: 2 to add, 1 to change, 2 to destroy.",
		"- `module.photos.aws_s3_bucket.this` (create)", "- `aws_db_instance.db` (update)",
		"- `aws_iam_role.old` (destroy)", "- `aws_lambda_function.f` (replace)")
	mustNotContain(t, "summary", out, "hunter", "token", "db_password", "aws_unchanged", "data.aws_caller_identity")

	empty := s.write("empty.json", `{"resource_changes": [{"address": "a.b", "change": {"actions": ["no-op"]}}]}`)
	_, out = s.run("plan-summary.sh", "dev", "false", empty)
	mustContain(t, "summary", out, "No changes.")
}

func TestPlanSummaryTruncatesALongList(t *testing.T) {
	s := newSandbox(t, sample())
	var b strings.Builder
	b.WriteString(`{"resource_changes": [`)
	for i := range 150 {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"address": "a.r` + strings.Repeat("x", 3) + string(rune('a'+i%26)) + string(rune('a'+i/26)) + `", "change": {"actions": ["create"]}}`)
	}
	b.WriteString(`]}`)
	_, out := s.run("plan-summary.sh", "dev", "false", s.write("big.json", b.String()))
	mustContain(t, "summary", out, "Plan: 150 to add", "- and 50 more")
	if len(out) > 20000 {
		t.Errorf("summary is %d bytes, too long for a comment", len(out))
	}
}

func TestPlanSummarySanitisesAddresses(t *testing.T) {
	s := newSandbox(t, sample())
	plan := s.write("odd.json", `{"resource_changes": [{"address": "a.b[\"x`+"`"+`y\nz\"]", "change": {"actions": ["create"]}}]}`)
	_, out := s.run("plan-summary.sh", "dev", "false", plan)
	mustContain(t, "summary", out, "- `a.b[\"xyz\"]` (create)")
	mustNotContain(t, "summary", out, "y\nz")
}

func TestPlanSummaryStaysUnderTheCommentLimit(t *testing.T) {
	s := newSandbox(t, sample())
	var b strings.Builder
	b.WriteString(`{"resource_changes": [`)
	for i := range 100 {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"address": "module.m%d.%s", "change": {"actions": ["create"]}}`, i, strings.Repeat("x", 2000))
	}
	b.WriteString(`]}`)
	_, out := s.run("plan-summary.sh", "dev", "false", s.write("long.json", b.String()))
	if n := len([]rune(out)); n > 25000 {
		t.Errorf("summary is %d characters, too close to GitHub's 65536 limit", n)
	}
	mustContain(t, "summary", out, "Plan: 100 to add", "- and ", " more")
}

func TestPlanFailureUpdatesTheComment(t *testing.T) {
	s := newSandbox(t, sample())
	s.set("GH_TOKEN=x", "GITHUB_REPOSITORY=Acme-Org/acme", "PR_NUMBER=12",
		"GITHUB_SERVER_URL=https://github.com", "GITHUB_RUN_ID=777",
		"FAKE_COMMENTS="+s.write("comments.json", `[{"id": 33, "user": {"login": "github-actions[bot]"}, "body": "<!-- rdk-plan:dev -->\nold"}]`))
	code, out := s.run("plan-failed.sh", "dev")
	if code != 0 {
		t.Fatalf("plan-failed.sh: %d\n%s", code, out)
	}
	mustContain(t, "calls", s.log(), "-X PATCH repos/Acme-Org/acme/issues/comments/33")
	mustContain(t, "comment", s.file(s.calls+".body"), "<!-- rdk-plan:dev -->", "plan failed", "https://github.com/Acme-Org/acme/actions/runs/777")
}

func TestPlanFailureCommentIsBestEffort(t *testing.T) {
	s := newSandbox(t, sample())
	s.set("GH_TOKEN=x", "GITHUB_REPOSITORY=Acme-Org/acme", "PR_NUMBER=12",
		"GITHUB_SERVER_URL=https://github.com", "GITHUB_RUN_ID=777",
		"FAKE_GH_FAIL=1")
	code, out := s.run("plan-failed.sh", "dev")
	if code != 0 {
		t.Errorf("plan-failed.sh exited %d: it must not fail on top of the failed plan\n%s", code, out)
	}
	mustContain(t, "output", out, "::warning::")
}

func TestPlanCommentPostsOrUpdatesOnlyItsOwn(t *testing.T) {
	s := newSandbox(t, sample())
	body := "<!-- rdk-plan:dev -->\n### Plan for `dev`\n"
	if err := os.WriteFile(filepath.Join(s.tmp, "rdk-plan-dev.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	s.set("GH_TOKEN=x", "GITHUB_REPOSITORY=Acme-Org/acme", "PR_NUMBER=12")

	// A person typed the marker; a bot posted the real comment earlier.
	// A bot comment that merely quotes the marker is not the plan comment;
	// the real one is on the second page.
	s.set("FAKE_COMMENTS="+s.write("comments.json", `[
	  {"id": 11, "user": {"login": "mallory"}, "body": "<!-- rdk-plan:dev -->\nfake"},
	  {"id": 22, "user": {"login": "github-actions[bot]"}, "body": "<!-- rdk-plan:stage -->\nother"},
	  {"id": 44, "user": {"login": "github-actions[bot]"}, "body": "see\n<!-- rdk-plan:dev -->\nquoted"}]`),
		"FAKE_COMMENTS2="+s.write("comments2.json", `[
	  {"id": 33, "user": {"login": "github-actions[bot]"}, "body": "<!-- rdk-plan:dev -->\nold"}]`))
	if code, out := s.run("plan-comment.sh", "dev"); code != 0 {
		t.Fatalf("plan-comment.sh: %d\n%s", code, out)
	}
	log := s.log()
	mustContain(t, "calls", log, "-X PATCH repos/Acme-Org/acme/issues/comments/33")
	mustNotContain(t, "calls", log, "comments/11", "comments/22", "comments/44", "POST")
	if got := s.file(s.calls + ".body"); got != body {
		t.Errorf("comment body = %q, want the summary file", got)
	}

	// With none of its own, it posts a new one.
	if err := os.Remove(s.calls); err != nil {
		t.Fatal(err)
	}
	s.set("FAKE_COMMENTS2=")
	s.set("FAKE_COMMENTS=" + s.write("none.json", `[{"id": 11, "user": {"login": "mallory"}, "body": "<!-- rdk-plan:dev -->"}]`))
	if code, out := s.run("plan-comment.sh", "dev"); code != 0 {
		t.Fatalf("plan-comment.sh: %d\n%s", code, out)
	}
	mustContain(t, "calls", s.log(), "-X POST repos/Acme-Org/acme/issues/12/comments")
}

func TestApplyScript(t *testing.T) {
	s := newSandbox(t, sample())
	if code, out := s.run("apply.sh", "stage"); code != 0 {
		t.Fatalf("apply.sh: %d\n%s", code, out)
	}
	lines := strings.Split(strings.TrimSpace(s.log()), "\n")
	want := []string{
		"terraform init -input=false -no-color -reconfigure -backend-config=environments/stage.s3.tfbackend",
		"terraform workspace select -or-create stage",
		"terraform apply -input=false -no-color -auto-approve -lock-timeout=10m -var-file=environments/stage.tfvars.json",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}

// --- the production reviewer check ---

func TestReviewerCheck(t *testing.T) {
	const withRule = `{"name": "prod", "protection_rules": [{"type": "branch_policy"}, {"type": "required_reviewers", "reviewers": [{"type": "User"}]}]}`
	const noRules = `{"name": "prod", "protection_rules": []}`
	// prevent_self_review is not looked at: a single owner approves their own.
	const selfReview = `{"name": "prod", "protection_rules": [{"type": "required_reviewers", "prevent_self_review": false}]}`
	const selfReviewOn = `{"name": "prod", "protection_rules": [{"type": "required_reviewers", "prevent_self_review": true}]}`
	cases := []struct {
		name, env, response, err string
		spec                     func(Spec) Spec
		ok                       bool
		want                     []string
		ghCalled                 bool
	}{
		{name: "has reviewers", env: "prod", response: withRule, ok: true, ghCalled: true, want: []string{"has required reviewers"}},
		{name: "owner approves their own", env: "prod", response: selfReview, ok: true, ghCalled: true},
		{name: "self-review prevention is not our business", env: "prod", response: selfReviewOn, ok: true, ghCalled: true},
		{name: "none in GitHub", env: "prod", response: noRules, ghCalled: true,
			want: []string{"production environment prod has no required reviewers in GitHub", "rdk-managed/bootstrap/github.sh",
				"Enterprise", "make the repository public", "remove `reviewers` from the definition of prod"}},
		{name: "environment missing", env: "prod", err: "gh: Not Found (HTTP 404)", ghCalled: true,
			want: []string{"production environment prod does not exist in GitHub", "rdk-managed/bootstrap/github.sh"}},
		{name: "API failure", env: "prod", err: "gh: Resource not accessible by integration (HTTP 403)", ghCalled: true,
			want: []string{"could not read production environment prod from GitHub", "Resource not accessible"}},
		{name: "not production", env: "dev", response: noRules, ok: true},
		{name: "no reviewers listed never fails", env: "prod", response: noRules, ok: true,
			spec: func(s Spec) Spec { s.Environments[1].Reviewers = nil; return s },
			want: []string{"lists no reviewers"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			spec := sample()
			if c.spec != nil {
				spec = c.spec(spec)
			}
			s := newSandbox(t, spec)
			s.set("GITHUB_REPOSITORY=Acme-Org/acme", "FAKE_ENV_ERR="+c.err, "FAKE_ENV_RESPONSE="+s.write("env.json", c.response))
			code, out := s.run("check-reviewers.sh", c.env)
			if (code == 0) != c.ok {
				t.Errorf("exit %d, want success %v\n%s", code, c.ok, out)
			}
			mustContain(t, "output", out, c.want...)
			if called := strings.Contains(s.log(), "gh api repos/Acme-Org/acme/environments/"+c.env); called != c.ghCalled {
				t.Errorf("GitHub asked = %v, want %v", called, c.ghCalled)
			}
			if !c.ok {
				mustContain(t, "failure", out, "::error::")
			}
		})
	}
}

// --- the drift check ---

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func driftSandbox(t *testing.T, version string) *sandbox {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	s := newSandbox(t, sample())
	s.write("rdk-managed/manifest.json", `{"rdk_version": "`+version+`", "outside_files": {}}`)
	gitIn(t, s.repo, "init", "-q")
	gitIn(t, s.repo, "add", "-A")
	gitIn(t, s.repo, "commit", "-q", "-m", "x")
	return s
}

func TestDriftCheck(t *testing.T) {
	t.Run("a development build is skipped with a notice", func(t *testing.T) {
		s := driftSandbox(t, "dev")
		code, out := s.run("check.sh")
		if code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		mustContain(t, "output", out, "::notice::rdk is a development build; skipping the drift check")
		if s.log() != "" {
			t.Errorf("a tool ran: %s", s.log())
		}
	})
	t.Run("the pinned version is installed and nothing changed", func(t *testing.T) {
		s := driftSandbox(t, "v1.2.3")
		code, out := s.run("check.sh")
		if code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		mustContain(t, "calls", s.log(), "go install github.com/jarrod-lowe/rdk@v1.2.3", "rdk apply")
	})
	t.Run("a pseudo-version is installed as recorded", func(t *testing.T) {
		s := driftSandbox(t, "v0.0.0-20261201000000-abcdef123456")
		if code, out := s.run("check.sh"); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		mustContain(t, "calls", s.log(), "rdk@v0.0.0-20261201000000-abcdef123456")
	})
	t.Run("changes fail with the way to fix them", func(t *testing.T) {
		s := driftSandbox(t, "v1.2.3")
		s.set("FAKE_RDK_CHANGES=1")
		code, out := s.run("check.sh")
		if code == 0 {
			t.Fatal("drift was accepted")
		}
		mustContain(t, "output", out, "rdk-managed/generated.txt", "run rdk apply and commit the result")
	})
	t.Run("rdk's own scratch space is not drift", func(t *testing.T) {
		s := driftSandbox(t, "v1.2.3")
		s.write(".rdk/apply.lock", "x")
		if code, out := s.run("check.sh"); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
	})
}

func TestBuildScript(t *testing.T) {
	s := newSandbox(t, sample())
	if code, out := s.run("build.sh"); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if strings.Contains(s.log(), "go run") {
		t.Error("it built with no Lambdas")
	}
	if got := s.file(filepath.Join(s.repo, ".rdk", "build", "built")); got == "" {
		t.Error("no marker, so there would be nothing to upload")
	}
	s.write("rdk-managed/build/main.go", "package main")
	if code, out := s.run("build.sh"); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	mustContain(t, "calls", s.log(), "go run ./rdk-managed/build")
}
