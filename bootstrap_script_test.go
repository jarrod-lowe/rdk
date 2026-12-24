package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// TestBootstrapScriptDeploysWithTheParametersItAlwaysDid generates the
// `bootstrap` golden case and runs each account's bootstrap.sh against it, with
// a fake aws. What the script hands to `aws cloudformation deploy` (read from
// the deployment's JSON, which internal/deployment generates) must be, byte for
// byte, what the parameter files that used to be generated held for the same
// definitions and deployment: testdata/bootstrap-parameters has those files.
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
for a in "$@"; do
  case $a in
    file://*) cp "${a#file://}" "$AWS_KEPT/$(basename "${a#file://}")" ;;
  esac
done
case "$*" in
  *sts*get-caller-identity*) printf '%s\n' "$AWS_CALLER" ;;
  *list-open-id-connect-providers*)
    if [ "$AWS_OIDC" = present ]; then printf 'arn:aws:iam::1:oidc-provider/token.actions.githubusercontent.com\n'; fi ;;
  *StackStatus*) echo "An error occurred (ValidationError): Stack with id x does not exist" >&2; exit 254 ;;
esac
exit 0
`
	if err := os.WriteFile(filepath.Join(bin, "aws"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}

	for _, acct := range []string{"111111111111", "222222222222"} {
		t.Run(acct, func(t *testing.T) {
			// Once with the account's OIDC provider present, once without: the
			// two account parameters files are each used in one of them.
			kept := t.TempDir()
			for _, oidc := range []string{"present", "absent"} {
				cmd := exec.Command("bash", filepath.Join(managed, "bootstrap", acct, "bootstrap.sh"))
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

// TestBootstrapTreeHoldsOnlyAccountNames: since the bootstrap directories hold
// no deployment data, the only trace of an account's number left in them is
// the account's name, which is the number only while the temporary adapter
// stands it in as the name (Task 9 ends that). No region, repository, id or
// state prefix is in any file under rdk-managed/bootstrap/, github.sh included
// (it reads the repository, its ids and the reviewers from the deployment), and
// no file holds a number that is not the name of its own directory (github.sh,
// in none, holds none).
func TestBootstrapTreeHoldsOnlyAccountNames(t *testing.T) {
	for _, name := range []string{"pipeline", "bootstrap", "environments"} {
		t.Run(name, func(t *testing.T) {
			caseDir := filepath.Join("testdata", "golden", name)
			accounts, regions := dataIn(t, filepath.Join(caseDir, "rdk"))
			want := readTree(t, filepath.Join(caseDir, "want", "bootstrap"))
			checked := 0
			for rel, content := range want {
				dir, _, _ := strings.Cut(rel, "/")
				if rel == "github.sh" {
					dir = "" // in no account's directory: it holds no number at all
				}
				checked++
				for _, region := range regions {
					if strings.Contains(content, region) || strings.Contains(rel, region) {
						t.Errorf("%s holds the region %s", rel, region)
					}
				}
				for _, account := range accounts {
					if account != dir && (strings.Contains(content, account) || strings.Contains(rel, account)) {
						t.Errorf("%s holds the account number %s of another account", rel, account)
					}
				}
				for _, data := range []string{"1508062318", "41766555", "Acme-Org", "rdk-terraform-state"} {
					if strings.Contains(content, data) {
						t.Errorf("%s holds %s", rel, data)
					}
				}
			}
			if checked < 4 {
				t.Fatalf("only %d files checked", checked)
			}
		})
	}
}

// TestGitHubScriptReadsTheGeneratedDeployment joins the real generator to the
// real github.sh: with a fake gh that reports the case's repository and ids,
// the script sets up every environment, and production gets the reviewers of
// the deployment file.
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
  *"deployment-branch-policies"*"-f name=main"*) ;;
  *"--paginate"*) ;;
  *) ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	calls := filepath.Join(t.TempDir(), "calls")
	cmd := exec.Command("bash", filepath.Join(work, apply.ManagedDir, "bootstrap", "github.sh"))
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "GH_CALLS="+calls)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("github.sh: %v\n%s", err, out.String())
	}
	got, _ := os.ReadFile(calls)
	for _, want := range []string{"api -X PUT repos/Acme-Org/acme/environments/dev ", "api -X PUT repos/Acme-Org/acme/environments/prod ", "api orgs/Acme-Org/teams/platform --jq .id"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("no call %q in:\n%s", want, got)
		}
	}
	if !strings.Contains(out.String(), "Configuring the GitHub environments of Acme-Org/acme (repository id 1508062318, owner id 41766555)") {
		t.Errorf("output:\n%s", out.String())
	}
}
