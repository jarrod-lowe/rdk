package bootstrap

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeGH logs every call, and the body of any --input file, to $CALLS. Its
// answers come from the test's environment:
//
//	GH_REPO        what `gh repo view` reports (default Acme-Org/acme)
//	GH_POLICIES    the branch policies a list returns, as name:type pairs
//	GH_PUT_ERR     if set, every PUT of an environment fails with this text
//	GH_PUT_ERR_REVIEWERS  the same, once a body with reviewers has been seen
//	GH_NO_USER/TEAM  that login or slug is unknown
//
// --jq filters are applied with jq, as gh does.
const fakeGH = `#!/bin/sh
echo "gh $*" >> "$CALLS"
jqf=
prev=
for a in "$@"; do
  [ "$prev" = --jq ] && jqf=$a
  [ "$prev" = --input ] && { printf 'body %s\n' "$(jq -c . "$a")" >> "$CALLS"; }
  prev=$a
done
out() { if [ -n "$jqf" ]; then printf '%s' "$1" | jq -r "$jqf"; else printf '%s\n' "$1"; fi; }
case "$*" in
"repo view"*) out "{\"nameWithOwner\": \"${GH_REPO:-Acme-Org/acme}\"}" ;;
*"api users/"*)
  case "$*" in *"users/$GH_NO_USER "*) echo "gh: Not Found (HTTP 404)" >&2; exit 1 ;; esac
  out '{"id": 1001}' ;;
*"api orgs/"*)
  case "$*" in *"/teams/$GH_NO_TEAM "*) echo "gh: Not Found (HTTP 404)" >&2; exit 1 ;; esac
  out '{"id": 2002}' ;;
*"-X PUT"*)
  if [ -n "$GH_PUT_ERR" ]; then echo "$GH_PUT_ERR" >&2; exit 1; fi
  if [ -n "$GH_PUT_ERR_REVIEWERS" ] && grep -q '"Team"\|"User"' "$CALLS"; then echo "$GH_PUT_ERR_REVIEWERS" >&2; exit 1; fi
  out '{}' ;;
*"-X POST"*"deployment-branch-policies"*) out '{}' ;;
*"deployment-branch-policies"*)
  json='{"branch_policies": ['
  sep=
  for p in $GH_POLICIES; do
    json="$json$sep{\"name\": \"${p%%:*}\", \"type\": \"${p##*:}\"}"
    sep=,
  done
  out "$json]}" ;;
*) echo "fake gh: unexpected call: $*" >&2; exit 1 ;;
esac
`

func ghSpec() Spec {
	s := sample()
	for i := range s.Environments {
		e := &s.Environments[i]
		e.File = "rdk/" + e.Name + ".yaml"
		if e.Name == "prod" {
			e.Reviewers = []string{"alice", "Acme-Org/platform"}
		}
		if e.Name == "stage" {
			// A reviewer on a non-production environment is never sent.
			e.Reviewers = []string{"mallory"}
		}
	}
	return s
}

// runGitHub runs github.sh for spec with a fake gh. env are extra KEY=VALUE
// pairs for the fake.
func runGitHub(t *testing.T, spec Spec, env ...string) (code int, stderr, stdout, calls string) {
	t.Helper()
	for _, tool := range []string{"jq", "bash"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	mem := render(t, spec)
	body, ok := mem.Files()["rdk-managed/bootstrap/github.sh"]
	if !ok {
		t.Fatal("no rdk-managed/bootstrap/github.sh")
	}
	dir, bin := t.TempDir(), t.TempDir()
	script := filepath.Join(dir, "github.sh")
	if err := os.WriteFile(script, body, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(fakeGH), 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "calls")
	cmd := exec.Command("bash", script)
	cmd.Env = append(append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "CALLS="+log), env...)
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	if err := cmd.Run(); err != nil {
		ee, isExit := err.(*exec.ExitError)
		if !isExit {
			t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	b, _ := os.ReadFile(log)
	return code, se.String(), so.String(), string(b)
}

func lines(calls, prefix string) []string {
	var out []string
	for _, l := range strings.Split(calls, "\n") {
		if strings.HasPrefix(l, prefix) {
			out = append(out, l)
		}
	}
	return out
}

func TestGitHubScriptIsExecutableAndOnlyForEnvironments(t *testing.T) {
	mem := render(t, ghSpec())
	if _, ok := mem.Files()["rdk-managed/bootstrap/github.sh"]; !ok {
		t.Fatal("no github.sh")
	}
	none := Spec{Project: "acme", Repository: "Acme-Org/acme", StatePrefix: "rdk-terraform-state", Profile: "standard"}
	if _, ok := render(t, none).Files()["rdk-managed/bootstrap/github.sh"]; ok {
		t.Error("github.sh written with no environments")
	}
}

func TestGitHubFirstRunCreatesEnvironments(t *testing.T) {
	code, stderr, stdout, calls := runGitHub(t, ghSpec())
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	puts := lines(calls, "gh api -X PUT")
	if len(puts) != 3 {
		t.Fatalf("PUTs = %v", puts)
	}
	for _, e := range []string{"dev", "prod", "stage"} {
		if !strings.Contains(calls, "gh api -X PUT repos/Acme-Org/acme/environments/"+e+" ") {
			t.Errorf("no PUT for %s in:\n%s", e, calls)
		}
	}
	// main is added to each environment's branch policies.
	if posts := lines(calls, "gh api -X POST"); len(posts) != 3 {
		t.Errorf("POSTs = %v", posts)
	}
	for _, e := range []string{"dev", "prod", "stage"} {
		if !strings.Contains(stdout, e) {
			t.Errorf("stdout does not mention %s:\n%s", e, stdout)
		}
	}
}

func TestGitHubRerunAddsNoDuplicateBranchPolicy(t *testing.T) {
	code, stderr, stdout, calls := runGitHub(t, ghSpec(), "GH_POLICIES=main:branch release:branch")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if posts := lines(calls, "gh api -X POST"); len(posts) != 0 {
		t.Errorf("POSTs on a re-run: %v", posts)
	}
	if len(lines(calls, "gh api -X PUT")) != 3 {
		t.Errorf("the idempotent PUTs are expected:\n%s", calls)
	}
	if !strings.Contains(stdout, "release") {
		t.Errorf("extra policy not listed:\n%s", stdout)
	}
	if strings.Contains(calls, "DELETE") {
		t.Errorf("deleted something:\n%s", calls)
	}
}

func TestGitHubBranchPolicyNamedMainButATagIsNotEnough(t *testing.T) {
	_, _, _, calls := runGitHub(t, ghSpec(), "GH_POLICIES=main:tag")
	if posts := lines(calls, "gh api -X POST"); len(posts) != 3 {
		t.Errorf("POSTs = %v", posts)
	}
}

func TestGitHubResolvesUsersAndTeams(t *testing.T) {
	code, stderr, _, calls := runGitHub(t, ghSpec())
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.Contains(calls, "gh api users/alice --jq .id") || !strings.Contains(calls, "gh api orgs/Acme-Org/teams/platform --jq .id") {
		t.Errorf("lookups missing:\n%s", calls)
	}
	want := `body {"prevent_self_review":false,"reviewers":[{"type":"User","id":1001},{"type":"Team","id":2002}],"deployment_branch_policy":{"protected_branches":false,"custom_branch_policies":true}}`
	if !strings.Contains(calls, want) {
		t.Errorf("production body not as wanted (%s) in:\n%s", want, calls)
	}
}

// A plan without required reviewers refuses a request that mentions them at
// all (a probe showed even "reviewers": null is a 422 there), so an
// environment with none is sent neither reviewers nor prevent_self_review.
func TestGitHubNonProductionGetsNoReviewers(t *testing.T) {
	_, _, _, calls := runGitHub(t, ghSpec())
	want := `body {"deployment_branch_policy":{"protected_branches":false,"custom_branch_policies":true}}`
	if n := strings.Count(calls, want); n != 2 {
		t.Errorf("%d bodies without reviewers, want 2 (dev, stage):\n%s", n, calls)
	}
	for _, b := range lines(calls, "body ") {
		if !strings.Contains(b, `"Team"`) && (strings.Contains(b, "reviewers") || strings.Contains(b, "prevent_self_review")) {
			t.Errorf("a body with no reviewers mentions them: %s", b)
		}
	}
	if strings.Contains(calls, "mallory") {
		t.Errorf("a non-production reviewer was looked up:\n%s", calls)
	}
}

func TestGitHubUnknownReviewerNamesItAndTheDefinition(t *testing.T) {
	for _, tc := range []struct{ env, who string }{
		{"GH_NO_USER=alice", "alice"},
		{"GH_NO_TEAM=platform", "Acme-Org/platform"},
	} {
		code, stderr, _, calls := runGitHub(t, ghSpec(), tc.env)
		if code == 0 {
			t.Errorf("%s: succeeded", tc.env)
		}
		if !strings.Contains(stderr, tc.who) || !strings.Contains(stderr, "rdk/prod.yaml") {
			t.Errorf("%s: stderr does not name %s and rdk/prod.yaml: %s", tc.env, tc.who, stderr)
		}
		if strings.Contains(calls, "environments/prod ") {
			t.Errorf("%s: prod was written anyway:\n%s", tc.env, calls)
		}
	}
}

func TestGitHubRefusesAnotherRepository(t *testing.T) {
	for _, repo := range []string{"other/acme", "acme-org/acme"} {
		code, stderr, _, calls := runGitHub(t, ghSpec(), "GH_REPO="+repo)
		if code == 0 {
			t.Errorf("%s: succeeded", repo)
		}
		if !strings.Contains(stderr, repo) || !strings.Contains(stderr, "Acme-Org/acme") {
			t.Errorf("%s: stderr = %s", repo, stderr)
		}
		if strings.Contains(calls, "-X PUT") || strings.Contains(calls, "-X POST") {
			t.Errorf("%s: wrote something:\n%s", repo, calls)
		}
	}
}

func TestGitHubPlanLimitHints(t *testing.T) {
	const raw = "gh: Upgrade to GitHub Pro or make this repository public to enable this feature. (HTTP 403)"
	// GitHub's actual answer on a plan without required reviewers.
	const billing = "gh: Failed to create the environment protection rule. Please ensure the billing plan supports the required reviewers protection rule. (HTTP 422)"
	// Production with reviewers: the raw error, then the reviewers hint,
	// whichever of the two statuses GitHub answers with.
	for _, env := range []string{
		"GH_PUT_ERR_REVIEWERS=" + raw,
		"GH_PUT_ERR_REVIEWERS=gh: Validation Failed (HTTP 422)",
		"GH_PUT_ERR_REVIEWERS=gh: Forbidden (HTTP 403)",
		"GH_PUT_ERR_REVIEWERS=" + billing,
		"GH_PUT_ERR_REVIEWERS=gh: Failed to create the environment protection rule. Please ensure the billing plan supports the required reviewers protection rule.",
	} {
		code, stderr, _, _ := runGitHub(t, ghSpec(), env)
		if code == 0 {
			t.Fatalf("%s: succeeded", env)
		}
		raw := strings.TrimPrefix(env, "GH_PUT_ERR_REVIEWERS=")
		for _, want := range []string{raw, "probably", "Enterprise", "public", "remove the reviewers of prod from rdk/prod.yaml", "Free, Pro and Team"} {
			if !strings.Contains(stderr, want) {
				t.Errorf("%s: stderr lacks %q: %s", env, want, stderr)
			}
		}
		if strings.Contains(stderr, "no environments") {
			t.Errorf("%s: claims private Free repositories have no environments, which they do: %s", env, stderr)
		}
	}
	// A status alone is enough: no text matching needed (and none present).
	code, stderr, _, _ := runGitHub(t, ghSpec(), "GH_PUT_ERR=gh: something unexpected (HTTP 422)")
	if code == 0 || !strings.Contains(stderr, "something unexpected (HTTP 422)") || !strings.Contains(stderr, "probably a limit of the repository's GitHub plan") || strings.Contains(stderr, "no environments") {
		t.Errorf("422 on any environment: code %d, stderr %s", code, stderr)
	}
}

func TestGitHubPlanLimitHintForNonProductionHasNoReviewerAdvice(t *testing.T) {
	spec := ghSpec()
	code, stderr, _, _ := runGitHub(t, spec, "GH_PUT_ERR=gh: Forbidden (HTTP 403)")
	if code == 0 {
		t.Fatal("succeeded")
	}
	// The first environment in name order has no reviewers.
	if strings.Contains(stderr, "required reviewers on private repositories") || strings.Contains(stderr, "remove the reviewers") {
		t.Errorf("reviewer advice for an environment with none: %s", stderr)
	}
	mustHave(t, stderr, "probably a limit of the repository's GitHub plan", "make the repository public or upgrade its plan")
	if strings.Contains(stderr, "no environments") {
		t.Errorf("claims private Free repositories have no environments, which they do: %s", stderr)
	}
}

// The text GitHub gives for a plan without wait timers is also a plan limit.
func TestGitHubWaitTimerPlanLimitIsRecognised(t *testing.T) {
	code, stderr, _, _ := runGitHub(t, ghSpec(), "GH_PUT_ERR=gh: Failed to create the environment protection rule. Please ensure the billing plan supports the wait timer protection rule.")
	if code == 0 || !strings.Contains(stderr, "probably a limit of the repository's GitHub plan") {
		t.Errorf("code %d, stderr %s", code, stderr)
	}
}

func mustHave(t *testing.T, got string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("lacks %q: %s", w, got)
		}
	}
}

func TestGitHubOtherPutFailureIsReportedAsIs(t *testing.T) {
	code, stderr, _, _ := runGitHub(t, ghSpec(), "GH_PUT_ERR=gh: Resource not accessible (HTTP 500)")
	if code == 0 || !strings.Contains(stderr, "HTTP 500") || strings.Contains(stderr, "Enterprise") || strings.Contains(stderr, "probably") {
		t.Errorf("code %d, stderr %s", code, stderr)
	}
}

func TestShellcheckGitHub(t *testing.T) {
	sc, err := exec.LookPath("shellcheck")
	if err != nil {
		t.Skip("shellcheck is not installed")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "github.sh")
	if err := os.WriteFile(p, render(t, ghSpec()).Files()["rdk-managed/bootstrap/github.sh"], 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(sc, "--shell=bash", "--severity=style", p).CombinedOutput(); err != nil {
		t.Errorf("shellcheck: %v\n%s", err, out)
	}
}
