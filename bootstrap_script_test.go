package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// TestBootstrapScriptDeploysWithTheParametersItAlwaysDid generates the
// `bootstrap` golden case and runs each account's bootstrap.sh against it, with
// a fake aws. What the script hands to `aws cloudformation` (read from
// the deployment's JSON, which internal/deployment generates) must be, byte for
// byte, what the parameter files that used to be generated held for the same
// definitions and deployment: testdata/bootstrap-parameters has those files.
// (RolePath and BoundaryPolicyName, DD-22, ReadPolicyName and ParameterPath, DD-34,
// PublishedPath and ProjectPublishedPath, DD-43, DeployPolicyName, WebPolicyName, DD-54, CertificateNames and the ones that begin with Dns, DD-55, AlarmTopic, DD-58, EventsPolicyName, DD-64, and SettingsPolicyName and ServicesPolicyName, DD-81, were added to them by hand since.)
// This is the one test that joins the real generator to the real script.
func TestBootstrapScriptDeploysWithTheParametersItAlwaysDid(t *testing.T) {
	caseDir := filepath.Join("testdata", "golden", "bootstrap")
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, "rdk"), 0o755); err != nil {
		t.Fatal(err)
	}
	copyDir(t, filepath.Join(caseDir, "rdk"), filepath.Join(work, "rdk"))
	if mod, err := os.ReadFile(filepath.Join(caseDir, "go.mod")); err == nil {
		if err := os.WriteFile(filepath.Join(work, "go.mod"), mod, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply.Run(store, "golden"); err != nil {
		t.Fatalf("apply: %v", err)
	}
	managed := filepath.Join(work, apply.ManagedDir)

	// The fake keeps a copy of every parameters file it is given, while the
	// script's temporary directory still exists.
	bin := t.TempDir()
	fake := `#!/bin/sh
sent=$0.sent
case "$*" in
  "s3api put-object"*" --body roles.yaml "*) cp roles.yaml "$sent" && echo '{"VersionId": "v1"}' ;;
esac
for a in "$@"; do
  case $a in
    file://*) cp "${a#file://}" "$AWS_KEPT/$(basename "${a#file://}")" ;;
  esac
done
case "$*" in
  *sts*get-caller-identity*) printf '%s\n' "$AWS_CALLER" ;;
  *list-open-id-connect-providers*)
    if [ "$AWS_OIDC" = present ]; then printf 'arn:aws:iam::1:oidc-provider/token.actions.githubusercontent.com\n'; fi ;;
  *create-change-set*) echo '{"Id": "arn:change", "StackId": "arn:stack"}' ;;
  *describe-change-set*) echo '["CREATE_COMPLETE", null]' ;;
  *get-template*) jq -Rs '{TemplateBody: .}' "$sent" ;;
  *get-topic-attributes*) echo "An error occurred (NotFound): Topic does not exist" >&2; exit 254 ;;
  *StackStatus*) echo "An error occurred (ValidationError): Stack with id x does not exist" >&2; exit 254 ;;
esac
exit 0
`
	if err := testfile.Write(filepath.Join(bin, "aws"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}

	// The directory is the account's name; the fixtures are by its number.
	for dir, acct := range map[string]string{"workloads-dev": "111111111111", "workloads-prod": "222222222222"} {
		t.Run(dir, func(t *testing.T) {
			// Once with the account's OIDC provider present, once without: the
			// two account parameters files are each used in one of them.
			kept := t.TempDir()
			for _, oidc := range []string{"present", "absent"} {
				cmd := exec.Command("bash", filepath.Join(managed, "bootstrap", dir, "bootstrap.sh"))
				cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "AWS_KEPT="+kept, "AWS_CALLER="+acct, "AWS_OIDC="+oidc)
				var out bytes.Buffer
				cmd.Stdout, cmd.Stderr = &out, &out
				if err := cmd.Run(); err != nil {
					t.Fatalf("bootstrap.sh (provider %s): %v\n%s", oidc, err, out.String())
				}
			}
			want := readTree(t, filepath.Join("testdata", "bootstrap-parameters", acct))
			got := readTree(t, kept)
			if len(want) == 0 {
				t.Fatal("no fixtures")
			}
			for name, content := range want {
				if got[name] != content {
					t.Errorf("%s differs from the parameters file rdk used to generate:\ngot:\n%s\nwant:\n%s", name, got[name], content)
				}
			}
			for name := range got {
				if _, ok := want[name]; !ok {
					t.Errorf("%s was deployed with, and is not among the old files", name)
				}
			}
		})
	}
}

// withoutTagsHome is a file without the Region where AWS keeps the tags of Route 53's zones, which nobody
// chooses (DD-77).
func withoutTagsHome(content string) string {
	return strings.ReplaceAll(content, "local region=us-east-1 ", "")
}

// TestBootstrapTreeHoldsNoDeploymentData: the bootstrap directories are named
// by account name and hold no deployment data at all: no account number,
// region, repository, id, reviewer or state prefix is in any file under
// rdk-managed/bootstrap/, github.sh included (it reads the repository, its ids
// and the reviewers from the deployment).
func TestBootstrapTreeHoldsNoDeploymentData(t *testing.T) {
	for _, name := range []string{"pipeline", "bootstrap", "environments"} {
		t.Run(name, func(t *testing.T) {
			caseDir := filepath.Join("testdata", "golden", name)
			accounts, regions, others := dataIn(t, caseDir)
			want := readTree(t, filepath.Join(caseDir, "want", "bootstrap"))
			if len(want) < 4 {
				t.Fatalf("only %d files checked", len(want))
			}
			for rel, content := range want {
				content = withoutTagsHome(content)
				for _, v := range slices.Concat(accounts, regions, others) {
					if strings.Contains(content, v) || strings.Contains(rel, v) {
						t.Errorf("%s holds %s", rel, v)
					}
				}
			}
		})
	}
}

// TestGitHubScriptReadsTheGeneratedDeployment joins the real generator to the
// real github.sh: with a fake gh that reports the case's repository and ids,
// the script sets up every environment, and production gets the reviewers of
// the deployment file. Then the generated protect.sh protects main, and the generated
// security.sh finds the security features on.
func TestGitHubScriptReadsTheGeneratedDeployment(t *testing.T) {
	caseDir := filepath.Join("testdata", "golden", "bootstrap")
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, "rdk"), 0o755); err != nil {
		t.Fatal(err)
	}
	copyDir(t, filepath.Join(caseDir, "rdk"), filepath.Join(work, "rdk"))
	if mod, err := os.ReadFile(filepath.Join(caseDir, "go.mod")); err == nil {
		if err := os.WriteFile(filepath.Join(work, "go.mod"), mod, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply.Run(store, "golden"); err != nil {
		t.Fatalf("apply: %v", err)
	}
	bin := t.TempDir()
	fake := `#!/bin/sh
echo "$*" >> "$GH_CALLS"
case "$*" in
  "repo view"*) echo Acme-Org/acme ;;
  "api repos/Acme-Org/acme --jq"*) printf '1508062318\n41766555\n' ;;
  *"api orgs/Acme-Org/teams/platform"*) echo 2002 ;;
  "api repos/Acme-Org/acme") echo '{"default_branch": "main", "permissions": {"admin": true}, "private": false, "security_and_analysis":
    {"secret_scanning": {"status": "enabled"}, "secret_scanning_push_protection": {"status": "enabled"}}}' ;;
  "api repos/Acme-Org/acme/automated-security-fixes") echo '{"enabled": true, "paused": false}' ;;
  "api repos/Acme-Org/acme/code-scanning/default-setup") echo '{"state": "configured", "languages": ["go"]}' ;;
  "api repos/Acme-Org/acme/private-vulnerability-reporting") echo '{"enabled": true}' ;;
  "api -X POST repos/Acme-Org/acme/rulesets --input "*) tee -a "$GH_CALLS" <"$6"; jq '[.rules[] + {ruleset_id: null}]' "$6" >"$GH_CALLS.rules" ;;
  "api --paginate repos/Acme-Org/acme/rules/branches/main?per_page=100") cat "$GH_CALLS.rules" ;;
  "api repos/Acme-Org/acme/branches/main/protection") echo "gh: Branch not protected (HTTP 404)" >&2; exit 1 ;;
  *"deployment-branch-policies"*"-f name=main"*) ;;
  *"--paginate"*) ;;
  *) ;;
esac
`
	if err := testfile.Write(filepath.Join(bin, "gh"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	calls := filepath.Join(t.TempDir(), "calls")
	cmd := exec.Command("bash", filepath.Join(work, apply.ManagedDir, "bootstrap", "github.sh"), "--allow-protection")
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "GH_CALLS="+calls)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("github.sh: %v\n%s", err, out.String())
	}
	got, _ := os.ReadFile(calls)
	for _, want := range []string{"api -X PUT repos/Acme-Org/acme/environments/dev ", "api -X PUT repos/Acme-Org/acme/environments/prod ", "api orgs/Acme-Org/teams/platform --jq .id", "api -X POST repos/Acme-Org/acme/rulesets", `"context": "rdk-checks"`} {
		if !strings.Contains(string(got), want) {
			t.Errorf("no call %q in:\n%s", want, got)
		}
	}
	if !strings.Contains(out.String(), "  main: protected\n  security features: on") {
		t.Errorf("output:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "Configuring the GitHub environments of Acme-Org/acme (repository id 1508062318, owner id 41766555)") {
		t.Errorf("output:\n%s", out.String())
	}
}
