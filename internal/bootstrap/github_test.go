package bootstrap

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// fakeGH logs every call, and the body of any --input file, to $CALLS. Its
// answers come from the test's environment:
//
//	GH_REPO        what `gh repo view` reports (default Acme-Org/acme)
//	GH_REPO_FAIL   if set, `gh repo view` fails
//	GH_REPO_ID, GH_OWNER_ID  the ids `gh api repos/<repo>` reports
//	               (default 1508062318 and 41766555, the sample's)
//	GH_POLICIES    the branch policies a list returns, as name:type pairs
//	GH_PUT_ERR     if set, every PUT of an environment fails with this text
//	GH_PUT_ERR_REVIEWERS  the same, once a body with reviewers has been seen
//	GH_POLICY_ERR  if set, every new branch policy fails with this text
//	GH_NO_USER/TEAM  that login or slug is unknown
//
// --jq filters are applied with jq, as gh does.
const fakeGH = `#!/bin/sh
echo "gh $*" >> "$CALLS"
echo "host ${GH_HOST-unset}" >> "$CALLS"
jqf=
prev=
for a in "$@"; do
  [ "$prev" = --jq ] && jqf=$a
  [ "$prev" = --input ] && { printf 'body %s\n' "$(jq -c . "$a")" >> "$CALLS"; }
  prev=$a
done
out() { if [ -n "$jqf" ]; then printf '%s' "$1" | jq -r "$jqf"; else printf '%s\n' "$1"; fi; }
case "$*" in
"repo view"*)
  if [ -n "$GH_REPO_FAIL" ]; then echo "gh: not logged in" >&2; exit 1; fi
  out "{\"nameWithOwner\": \"${GH_REPO:-Acme-Org/acme}\"}" ;;
"api repos/"*) out "{\"id\": ${GH_REPO_ID:-1508062318}, \"owner\": {\"id\": ${GH_OWNER_ID:-41766555}}}" ;;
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
*"-X POST"*"deployment-branch-policies"*)
  if [ -n "$GH_POLICY_ERR" ]; then echo "$GH_POLICY_ERR" >&2; exit 1; fi
  out '{}' ;;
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

func ghSpec() Spec { return sample() }

// ghDeployment is the sample's deployment with the reviewers a repository
// lists: alice and a team for production, and (never sent) mallory for stage.
func ghDeployment(t *testing.T, mutate func(map[string]any)) fakeDeployment {
	t.Helper()
	return theDeployment(t, func(doc map[string]any) {
		sub(doc, "environments", "prod")["reviewers"] = []any{"alice", "Acme-Org/platform"}
		sub(doc, "environments", "stage")["reviewers"] = []any{"mallory"}
		if mutate != nil {
			mutate(doc)
		}
	})
}

// runGitHub runs github.sh for spec with a fake gh, against ghDeployment as the
// only deployment. env are extra KEY=VALUE pairs for the fake.
func runGitHub(t *testing.T, spec Spec, env ...string) (code int, stderr, stdout, calls string) {
	t.Helper()
	return runGitHubWith(t, spec, []fakeDeployment{ghDeployment(t, nil)}, env...)
}

// runGitHubWith is runGitHub against the given deployments, committed under
// rdk-managed/deployments as rdk apply writes them.
func runGitHubWith(t *testing.T, spec Spec, deployments []fakeDeployment, env ...string) (code int, stderr, stdout, calls string) {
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
	root, bin := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "rdk-managed", "bootstrap"), 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(root, "rdk-managed", "bootstrap", "github.sh")
	if err := testfile.Write(script, body, 0o755); err != nil {
		t.Fatal(err)
	}
	// protect_test.go tests protect.sh, and security_test.go security.sh. These only say
	// how they were called.
	for name, stub := range map[string]string{
		"protect.sh":  "echo \"protect $*\" >>\"$CALLS\"\nexit ${PROTECT_EXIT:-0}\n",
		"security.sh": "echo \"security $*\" >>\"$CALLS\"\nexit ${SECURITY_EXIT:-0}\n",
	} {
		if err := testfile.Write(filepath.Join(root, "rdk-managed", "bootstrap", name), []byte(stub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range deployments {
		p := filepath.Join(root, "rdk-managed", "deployments", filepath.FromSlash(d.rel)+".json")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(d.json), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := testfile.Write(filepath.Join(bin, "gh"), []byte(fakeGH), 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "calls")
	cmd := exec.Command("bash", script)
	for _, kv := range env {
		if args, ok := strings.CutPrefix(kv, "ARGS="); ok {
			cmd.Args = append(cmd.Args, strings.Fields(args)...)
		}
	}
	// Run from elsewhere: the repository is whatever gh says, not where the
	// script is.
	cmd.Dir = t.TempDir()
	cmd.Env = append(append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "CALLS="+log), env...)
	for _, kv := range env {
		if dir, ok := strings.CutPrefix(kv, "BEFORE_PATH="); ok {
			cmd.Env = append(cmd.Env, "PATH="+dir+string(os.PathListSeparator)+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		}
	}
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
	t.Parallel()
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
	// main is protected last, and then the security features. Nobody has approved them yet.
	if !strings.HasSuffix(calls, "\nprotect Acme-Org/acme .github/workflows/rdk.yml rdk-checks\nsecurity Acme-Org/acme\n") ||
		len(lines(calls, "protect ")) != 1 || len(lines(calls, "security ")) != 1 {
		t.Errorf("protect.sh and security.sh were not run as they should be:\n%s", calls)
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
	t.Parallel()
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
	t.Parallel()
	_, _, _, calls := runGitHub(t, ghSpec(), "GH_POLICIES=main:tag")
	if posts := lines(calls, "gh api -X POST"); len(posts) != 3 {
		t.Errorf("POSTs = %v", posts)
	}
}

func TestGitHubResolvesUsersAndTeams(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	for _, tc := range []struct{ env, who string }{
		{"GH_NO_USER=alice", "alice"},
		{"GH_NO_TEAM=platform", "Acme-Org/platform"},
	} {
		code, stderr, _, calls := runGitHub(t, ghSpec(), tc.env)
		if code == 0 {
			t.Errorf("%s: succeeded", tc.env)
		}
		if !strings.Contains(stderr, tc.who) || !strings.Contains(stderr, "rdk/deployments/github.com/Acme-Org/acme.yaml") {
			t.Errorf("%s: stderr does not name %s and the deployment file: %s", tc.env, tc.who, stderr)
		}
		if strings.Contains(calls, "environments/prod ") {
			t.Errorf("%s: prod was written anyway:\n%s", tc.env, calls)
		}
	}
}

func noWrites(t *testing.T, label, calls string) {
	t.Helper()
	if strings.Contains(calls, "-X PUT") || strings.Contains(calls, "-X POST") {
		t.Errorf("%s: wrote something:\n%s", label, calls)
	}
}

const deploymentFile = "rdk/deployments/github.com/Acme-Org/acme.yaml"

// The deployment is the file for the repository gh reports, found by exact
// name in the listing: another repository's file is not used, and nothing is
// written when none matches.
func TestGitHubSelectsTheDeploymentOfTheRepositoryGhReports(t *testing.T) {
	t.Parallel()
	t.Run("a copy's own file is chosen over upstream's", func(t *testing.T) {
		spec := ghSpec()
		someone := theDeployment(t, func(doc map[string]any) {
			doc["repository"], doc["repository_id"], doc["owner_id"] = "someone/acme", "777", "888"
			sub(doc, "environments", "prod")["reviewers"] = []any{"bob"}
		})
		someone.rel = "github.com/someone/acme"
		code, stderr, stdout, calls := runGitHubWith(t, spec, []fakeDeployment{ghDeployment(t, nil), someone},
			"GH_REPO=someone/acme", "GH_REPO_ID=777", "GH_OWNER_ID=888")
		if code != 0 {
			t.Fatalf("exit %d: %s", code, stderr)
		}
		mustHave(t, calls, "gh repo view --json nameWithOwner", "gh api repos/someone/acme --jq", "gh api -X PUT repos/someone/acme/environments/prod ", "gh api users/bob ")
		if strings.Contains(calls, "Acme-Org") || strings.Contains(calls, "alice") {
			t.Errorf("the other deployment's data was used:\n%s", calls)
		}
		mustHave(t, stdout, "someone/acme (repository id 777, owner id 888)")
	})
	t.Run("gh is asked about github.com, and never about origin", func(t *testing.T) {
		code, stderr, _, calls := runGitHub(t, ghSpec(), "GH_HOST=ghe.example.com")
		if code != 0 {
			t.Fatalf("exit %d: %s", code, stderr)
		}
		if strings.Contains(calls, "host ghe.example.com") || !strings.Contains(calls, "host github.com") {
			t.Errorf("gh was not pinned to github.com:\n%s", calls)
		}
		if strings.Contains(calls, "origin") {
			t.Errorf("origin was consulted:\n%s", calls)
		}
	})
	t.Run("the repository and its ids are said before anything is written", func(t *testing.T) {
		code, stderr, stdout, calls := runGitHub(t, ghSpec(), "GH_PUT_ERR=gh: Forbidden (HTTP 403)")
		if code == 0 {
			t.Fatal("succeeded")
		}
		want := "Configuring the GitHub environments of Acme-Org/acme (repository id 1508062318, owner id 41766555) from rdk-managed/deployments/github.com/Acme-Org/acme.json"
		mustHave(t, stdout, want)
		if !strings.Contains(calls, "-X PUT") || stderr == "" {
			t.Errorf("the write was not tried:\n%s", calls)
		}
	})
}

func TestGitHubRefusesWithoutAMatchingDeployment(t *testing.T) {
	t.Parallel()
	someone := theDeployment(t, func(doc map[string]any) { doc["repository"] = "someone/acme" })
	someone.rel = "github.com/someone/acme"
	for name, tc := range map[string]struct {
		repo string
		deps []fakeDeployment
		want []string
	}{
		"another repository": {"other/acme", []fakeDeployment{ghDeployment(t, nil), someone},
			[]string{"error: no deployment for the repository other/acme: expected rdk-managed/deployments/github.com/other/acme.json", "the deployments that exist are github.com/Acme-Org/acme, github.com/someone/acme"}},
		"a name that differs only by case": {"acme-org/acme", []fakeDeployment{ghDeployment(t, nil)},
			[]string{"expected rdk-managed/deployments/github.com/acme-org/acme.json", "github.com/Acme-Org/acme"}},
		"no deployments at all": {"Acme-Org/acme", []fakeDeployment{},
			[]string{"expected rdk-managed/deployments/github.com/Acme-Org/acme.json", "there are no deployments"}},
		"a deployment on another host": {"Acme-Org/acme", []fakeDeployment{{"git.example.com/Acme-Org/acme", ghDeployment(t, nil).json}},
			[]string{"expected rdk-managed/deployments/github.com/Acme-Org/acme.json", "there are no deployments"}},
	} {
		t.Run(name, func(t *testing.T) {
			code, stderr, stdout, calls := runGitHubWith(t, ghSpec(), tc.deps, "GH_REPO="+tc.repo)
			if code == 0 {
				t.Fatal("succeeded")
			}
			mustHave(t, stderr, tc.want...)
			noWrites(t, name, calls)
			if strings.Contains(calls, "gh api") || strings.Contains(stdout, "Configuring") {
				t.Errorf("went on past the selection:\n%s\n%s", calls, stdout)
			}
		})
	}
	t.Run("gh cannot say which repository", func(t *testing.T) {
		code, stderr, _, calls := runGitHub(t, ghSpec(), "GH_REPO_FAIL=1")
		if code == 0 || !strings.Contains(stderr, "error: cannot tell which repository this is") {
			t.Errorf("code %d: %s", code, stderr)
		}
		noWrites(t, "no repository", calls)
	})
	t.Run("a repository name that is not owner/name is never printed", func(t *testing.T) {
		code, stderr, _, _ := runGitHub(t, ghSpec(), "GH_REPO=a/b\\nerror: forged")
		if code == 0 || strings.Contains(stderr, "forged") || !strings.Contains(stderr, "error: gh gave a repository name that is not owner/name") {
			t.Errorf("code %d: %s", code, stderr)
		}
	})
}

// The ids in the file are compared with GitHub's: both must match, so a file
// for a repository that has since been deleted and recreated, or a fork that
// copied another's ids, is refused.
func TestGitHubRefusesWhenTheIdsDiffer(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		env []string
		got string
	}{
		"repository id": {[]string{"GH_REPO_ID=1"}, "repository id 1 and owner id 41766555"},
		"owner id":      {[]string{"GH_OWNER_ID=2"}, "repository id 1508062318 and owner id 2"},
		"both":          {[]string{"GH_REPO_ID=1", "GH_OWNER_ID=2"}, "repository id 1 and owner id 2"},
	} {
		t.Run(name, func(t *testing.T) {
			code, stderr, stdout, calls := runGitHub(t, ghSpec(), tc.env...)
			if code == 0 {
				t.Fatal("succeeded")
			}
			mustHave(t, stderr, "error: GitHub gives the repository Acme-Org/acme the "+tc.got+", but rdk-managed/deployments/github.com/Acme-Org/acme.json has repository_id 1508062318 and owner_id 41766555: this deployment is not for this repository")
			noWrites(t, name, calls)
			if strings.Contains(stdout, "Configuring") || strings.Contains(calls, "users/") {
				t.Errorf("went on past the check:\n%s\n%s", calls, stdout)
			}
		})
	}
	t.Run("an answer that is not two numbers", func(t *testing.T) {
		code, stderr, _, calls := runGitHub(t, ghSpec(), "GH_REPO_ID=\"x\"")
		if code == 0 || !strings.Contains(stderr, "error: GitHub gave no numeric ids for the repository Acme-Org/acme") {
			t.Errorf("code %d: %s", code, stderr)
		}
		noWrites(t, "bad ids", calls)
	})
}

func TestGitHubRefusesAMalformedDeployment(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		mutate func(map[string]any)
		raw    string
		want   string
	}{
		"not JSON":                                       {raw: "{", want: "error: cannot read rdk-managed/deployments/github.com/Acme-Org/acme.json: it is not valid JSON, or not an object"},
		"not an object":                                  {raw: "[]", want: "it is not valid JSON, or not an object"},
		"a control character":                            {mutate: func(d map[string]any) { d["state_prefix"] = "a\u202eb\nc" }, want: "has a control character in a string or key"},
		"a control character in a key":                   {mutate: func(d map[string]any) { sub(d, "environments")["x\u0007y"] = 1 }, want: "has a control character in a string or key"},
		"another repository inside":                      {mutate: func(d map[string]any) { d["repository"] = "other/acme" }, want: "has a repository that is not the one its path names"},
		"empty ids, as a deployment with none generates": {mutate: func(d map[string]any) { d["repository_id"] = ""; d["owner_id"] = "" }, want: "has a missing or malformed repository_id"},
		"no repository id":                               {mutate: func(d map[string]any) { delete(d, "repository_id") }, want: "has a missing or malformed repository_id"},
		"a non-numeric owner id":                         {mutate: func(d map[string]any) { d["owner_id"] = "41766555x" }, want: "has a missing or malformed owner_id"},
		"a numeric repository id":                        {mutate: func(d map[string]any) { d["repository_id"] = 1508062318 }, want: "has a missing or malformed repository_id"},
		"an environment missing":                         {mutate: func(d map[string]any) { delete(sub(d, "environments"), "prod") }, want: "has no environment prod"},
		"reviewers not a list":                           {mutate: func(d map[string]any) { sub(d, "environments", "prod")["reviewers"] = "alice" }, want: "has reviewers for the environment prod that are not a list"},
		"no reviewers key":                               {mutate: func(d map[string]any) { delete(sub(d, "environments", "prod"), "reviewers") }, want: "has reviewers for the environment prod that are not a list"},
		"a reviewer that is a number":                    {mutate: func(d map[string]any) { sub(d, "environments", "prod")["reviewers"] = []any{1001} }, want: "has a reviewer for the environment prod that is not well formed"},
		"a reviewer with a space":                        {mutate: func(d map[string]any) { sub(d, "environments", "prod")["reviewers"] = []any{"al ice"} }, want: "has a reviewer for the environment prod that is not well formed"},
		"a reviewer with a newline":                      {mutate: func(d map[string]any) { sub(d, "environments", "prod")["reviewers"] = []any{"alice\n"} }, want: "has a control character"},
		"a reviewer path":                                {mutate: func(d map[string]any) { sub(d, "environments", "prod")["reviewers"] = []any{"../../etc"} }, want: "has a reviewer for the environment prod that is not well formed"},
		"a reviewer with a query":                        {mutate: func(d map[string]any) { sub(d, "environments", "prod")["reviewers"] = []any{"a?b=c"} }, want: "has a reviewer for the environment prod that is not well formed"},
		"too many reviewers": {mutate: func(d map[string]any) {
			sub(d, "environments", "prod")["reviewers"] = []any{"a", "b", "c", "d", "e", "f", "g"}
		}, want: "has more than 6 reviewers for the environment prod"},
	} {
		t.Run(name, func(t *testing.T) {
			dep := ghDeployment(t, tc.mutate)
			if tc.raw != "" {
				dep.json = tc.raw
			}
			code, stderr, stdout, calls := runGitHubWith(t, ghSpec(), []fakeDeployment{dep})
			if code == 0 {
				t.Fatal("succeeded")
			}
			mustHave(t, stderr, tc.want)
			noWrites(t, name, calls)
			if strings.Contains(stderr, "forged") || strings.Contains(stdout, "Configuring") || strings.Contains(calls, "users/") {
				t.Errorf("went on, or printed a value:\n%s\n%s\n%s", stderr, stdout, calls)
			}
		})
	}
	t.Run("a file with an unexpected name", func(t *testing.T) {
		code, stderr, _, calls := runGitHubWith(t, ghSpec(), []fakeDeployment{ghDeployment(t, nil), {"github.com/Acme-Org/we ird", "{}"}})
		if code == 0 || !strings.Contains(stderr, "rdk-managed/deployments holds a file whose name is not <host>/<owner>/<repo>.json") {
			t.Errorf("code %d: %s", code, stderr)
		}
		noWrites(t, "odd name", calls)
	})
}

// Reviewers, like the ids, come from the deployment: another repository's
// people, none at all, and only for production.
func TestGitHubReviewersComeFromTheDeployment(t *testing.T) {
	t.Parallel()
	t.Run("those the file lists", func(t *testing.T) {
		dep := ghDeployment(t, func(d map[string]any) { sub(d, "environments", "prod")["reviewers"] = []any{"bob"} })
		code, stderr, stdout, calls := runGitHubWith(t, ghSpec(), []fakeDeployment{dep})
		if code != 0 {
			t.Fatalf("exit %d: %s", code, stderr)
		}
		mustHave(t, calls, "gh api users/bob --jq .id", `body {"prevent_self_review":false,"reviewers":[{"type":"User","id":1001}],"deployment_branch_policy"`)
		if strings.Contains(calls, "alice") || strings.Contains(calls, "mallory") {
			t.Errorf("a reviewer not in the file was used:\n%s", calls)
		}
		mustHave(t, stdout, "required reviewers: bob")
	})
	t.Run("none for production sends no reviewer fields", func(t *testing.T) {
		dep := ghDeployment(t, func(d map[string]any) { sub(d, "environments", "prod")["reviewers"] = []any{} })
		code, stderr, stdout, calls := runGitHubWith(t, ghSpec(), []fakeDeployment{dep})
		if code != 0 {
			t.Fatalf("exit %d: %s", code, stderr)
		}
		want := `body {"deployment_branch_policy":{"protected_branches":false,"custom_branch_policies":true}}`
		if n := strings.Count(calls, want); n != 3 {
			t.Errorf("%d bodies without reviewers, want 3:\n%s", n, calls)
		}
		if strings.Contains(calls, "prevent_self_review") || strings.Contains(calls, "users/") {
			t.Errorf("reviewer fields or lookups with no reviewers:\n%s", calls)
		}
		mustHave(t, stdout, "required reviewers: none")
	})
}

func TestGitHubScriptHoldsNoDeploymentData(t *testing.T) {
	body := string(render(t, ghSpec()).Files()["rdk-managed/bootstrap/github.sh"])
	for _, data := range []string{"Acme-Org", "alice", "platform", "mallory", "1508062318", "41766555", "111111111111", "ap-southeast-2"} {
		if strings.Contains(body, data) {
			t.Errorf("github.sh holds %q", data)
		}
	}
	// What the definitions say is there: the environments and their types.
	mustHave(t, body, `'dev dev'`, `'prod prod'`, `'stage stage'`)
}

// An environment whose type it does not know might need reviewers, so it is not set up
// without them.
func TestGitHubStopsAtATypeItDoesNotKnow(t *testing.T) {
	spec := ghSpec()
	spec.Environments = slices.Clone(spec.Environments)
	for i, e := range spec.Environments {
		if e.Name == "prod" {
			spec.Environments[i].Type = "production"
		}
	}
	code, stderr, _, calls := runGitHub(t, spec)
	if code == 0 || !strings.Contains(stderr, "the environment prod has the type production, which this script does not know") {
		t.Errorf("exit %d:\n%s", code, stderr)
	}
	if strings.Contains(calls, "gh api -X PUT repos/Acme-Org/acme/environments/prod ") {
		t.Errorf("prod was set up:\n%s", calls)
	}
}

func TestGitHubPlanLimitHints(t *testing.T) {
	t.Parallel()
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
		for _, want := range []string{raw, "probably", "Enterprise", "public", "remove the reviewers of prod from rdk/deployments/github.com/Acme-Org/acme.yaml", "Free, Pro and Team"} {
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

// A plan can allow rulesets and not reviewers, so one does not stop the other.
func TestGitHubDoesTheRestAndSaysWhatIsMissing(t *testing.T) {
	t.Parallel()
	const limit = "GH_PUT_ERR_REVIEWERS=gh: Forbidden (HTTP 403)"
	const (
		on    = "  security features: on, except what the list above calls not available or not at work yet\n"
		notOn = "  security features: NOT all on, for the reasons above\n"
	)
	for name, tt := range map[string]struct {
		env  []string
		code int
		want string
	}{
		"all is well":       {nil, 0, "  environments set up: dev prod stage\n  main: protected\n" + on},
		"main is not":       {[]string{"PROTECT_EXIT=1"}, 1, "  environments set up: dev prod stage\n  main: NOT protected, for the reason above\n" + on},
		"security is not":   {[]string{"SECURITY_EXIT=1"}, 1, "  environments set up: dev prod stage\n  main: protected\n" + notOn},
		"reviewers are not": {[]string{limit}, 1, "  environments set up: dev\n  environments NOT set up, for the reasons above: prod stage\n  main: protected\n" + on},
		"nothing is": {[]string{"GH_PUT_ERR=gh: Forbidden (HTTP 403)", "PROTECT_EXIT=1", "SECURITY_EXIT=1"}, 1,
			"  environments set up: none\n  environments NOT set up, for the reasons above: dev prod stage\n  main: NOT protected, for the reason above\n" + notOn},
	} {
		t.Run(name, func(t *testing.T) {
			code, stderr, stdout, calls := runGitHub(t, ghSpec(), tt.env...)
			if code != tt.code || !strings.HasSuffix(stdout, "Summary for Acme-Org/acme:\n"+tt.want) {
				t.Errorf("exit %d, want %d and %q:\n%s\n%s", code, tt.code, tt.want, stdout, stderr)
			}
			if len(lines(calls, "protect ")) != 1 || len(lines(calls, "security ")) != 1 {
				t.Errorf("protect.sh or security.sh did not run:\n%s", calls)
			}
		})
	}
}

// Each approval is for what one script showed, so neither stands for the other.
func TestGitHubPassesEachApprovalToItsScript(t *testing.T) {
	const protect, security = "protect Acme-Org/acme .github/workflows/rdk.yml rdk-checks", "security Acme-Org/acme"
	for args, want := range map[string]string{
		"--allow-protection":                  protect + " --allow-protection\n" + security + "\n",
		"--allow-security":                    protect + "\n" + security + " --allow-security\n",
		"--allow-security --allow-protection": protect + " --allow-protection\n" + security + " --allow-security\n",
	} {
		if code, stderr, _, calls := runGitHub(t, ghSpec(), "ARGS="+args); code != 0 || !strings.HasSuffix(calls, "\n"+want) {
			t.Errorf("%s: exit %d: %s\n%s", args, code, stderr, calls)
		}
	}
	code, stderr, _, calls := runGitHub(t, ghSpec(), "ARGS=--allow-all")
	if code != 1 || calls != "" || !strings.Contains(stderr, "usage: ./github.sh [--allow-protection] [--allow-security]") {
		t.Errorf("exit %d: %s\n%s", code, stderr, calls)
	}
}

// These errors stop the script before protect.sh, and nothing else would say so.
func TestGitHubSaysThatItDidNotComeToMain(t *testing.T) {
	t.Parallel()
	const says = "This run stopped before it came to main, so it has not protected it."
	for name, tt := range map[string]struct{ env, want string }{
		"an environment is not found": {"GH_PUT_ERR=gh: Not Found (HTTP 404)", "cannot set up environment dev"},
		"a branch policy is refused":  {"GH_POLICY_ERR=gh: no (HTTP 500)", "cannot allow deployments from main in dev"},
		"a misspelt reviewer":         {"GH_NO_USER=alice", "reviewer alice was not found"},
		"no temporary file":           {"TMPDIR=/nowhere", "cannot create a temporary file"},
		"nowhere to write":            {"BODY=/dev/full", "cannot write a temporary file"},
	} {
		t.Run(name, func(t *testing.T) {
			env := []string{tt.env}
			if tt.env == "BODY=/dev/full" {
				if _, err := os.Stat("/dev/full"); err != nil {
					t.Skip("there is no /dev/full")
				}
				bin := t.TempDir()
				if err := testfile.Write(filepath.Join(bin, "mktemp"), []byte("#!/bin/sh\nln -s /dev/full \"$0.body\"\necho \"$0.body\"\n"), 0o755); err != nil {
					t.Fatal(err)
				}
				env = append(env, "BEFORE_PATH="+bin)
			}
			code, stderr, _, calls := runGitHub(t, ghSpec(), env...)
			if code != 1 || len(lines(calls, "protect ")) > 0 || len(lines(calls, "security ")) > 0 {
				t.Errorf("exit %d:\n%s", code, calls)
			}
			mustHave(t, stderr, tt.want, says)
		})
	}
	// Before the first environment nothing was changed, and the error says enough.
	if _, stderr, _, _ := runGitHub(t, ghSpec(), "GH_REPO=other/acme"); strings.Contains(stderr, says) {
		t.Errorf("stderr: %s", stderr)
	}
}

func TestGitHubPlanLimitHintForNonProductionHasNoReviewerAdvice(t *testing.T) {
	t.Parallel()
	spec := ghSpec()
	code, stderr, _, _ := runGitHub(t, spec, "GH_PUT_ERR=gh: Forbidden (HTTP 403)")
	if code == 0 {
		t.Fatal("succeeded")
	}
	// The first environment in name order has no reviewers.
	stderr, _, _ = strings.Cut(stderr, "error: cannot set up environment prod")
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
	t.Parallel()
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
	t.Parallel()
	code, stderr, _, _ := runGitHub(t, ghSpec(), "GH_PUT_ERR=gh: Resource not accessible (HTTP 500)")
	if code == 0 || !strings.Contains(stderr, "HTTP 500") || strings.Contains(stderr, "Enterprise") || strings.Contains(stderr, "probably") {
		t.Errorf("code %d, stderr %s", code, stderr)
	}
}

func TestShellcheckGitHub(t *testing.T) {
	t.Parallel()
	sc, err := exec.LookPath("shellcheck")
	if err != nil {
		t.Skip("shellcheck is not installed")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "github.sh")
	if err := testfile.Write(p, render(t, ghSpec()).Files()["rdk-managed/bootstrap/github.sh"], 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(sc, "--shell=bash", "--severity=style", p, "static/protect.sh", "static/security.sh", "../../scripts/setup-repo.sh").CombinedOutput(); err != nil {
		t.Errorf("shellcheck: %v\n%s", err, out)
	}
}
