package pipeline

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// fakeCognito is an aws with one user pool in files: $FAKE_POOL/<client>.secrets has the IDs of
// a client's secrets, the oldest first, and $FAKE_POOL/<client>.first is there while Cognito
// still has the value of the first. It keeps Cognito's rules of two secrets and of one. What a
// test run does meanwhile is in $FAKE_POOL/before-<command>, which runs once, before that one.
const fakeCognito = `#!/bin/sh
echo "aws $*" >> "$CALLS"
refuse() { echo "An error occurred ($1) when calling the operation: no" >&2; exit 254; }
# The second page is in a file of its own, if there is one.
page() {
  case "$2" in
  *"--next-token more "*) jq '{items: ., next: null}' "$FAKE_POOL/$1-2" ;;
  *) if [ -e "$FAKE_POOL/$1-2" ]; then next='"more"'; else next=null; fi
    jq --argjson next "$next" '{items: ., next: $next}' "$FAKE_POOL/$1" ;;
  esac
}
for a in "$@"; do
  case "$last" in --client-id) client=$a ;; --client-secret-id) id=$a ;; esac
  last=$a
done
case "$*" in *"$FAKE_REFUSED"*) [ -z "$FAKE_REFUSED" ] || refuse AccessDeniedException ;; esac
if [ -e "$FAKE_POOL/before-$2" ]; then mv "$FAKE_POOL/before-$2" "$FAKE_POOL/now"; . "$FAKE_POOL/now"; fi
case "$2" in
get-caller-identity) echo "$FAKE_LOGIN" ;;
list-user-pools) page pools "$*" ;;
list-user-pool-clients) page clients "$*" ;;
describe-user-pool-client) if [ -e "$FAKE_POOL/$client.first" ]; then echo true; else echo false; fi ;;
list-user-pool-client-secrets) jq -Rn '[inputs]' "$FAKE_POOL/$client.secrets" ;;
add-user-pool-client-secret)
  [ "$(wc -l < "$FAKE_POOL/$client.secrets")" -lt 2 ] || refuse LimitExceededException
  echo made >> "$FAKE_POOL/$client.secrets"
  echo '"made"' ;;
delete-user-pool-client-secret)
  [ "$(wc -l < "$FAKE_POOL/$client.secrets")" -eq 2 ] || refuse InvalidParameterException
  grep -qx "$id" "$FAKE_POOL/$client.secrets" || refuse ResourceNotFoundException
  [ "$id" != first ] || grep -qx made "$FAKE_POOL/$client.secrets" || touch "$FAKE_POOL/early"
  if [ -e "$FAKE_POOL/slow" ]; then rm "$FAKE_POOL/slow"; refuse InternalErrorException; fi
  [ "$id" != "$(head -n 1 "$FAKE_POOL/$client.secrets")" ] || rm -f "$FAKE_POOL/$client.first"
  grep -vx "$id" "$FAKE_POOL/$client.secrets" > "$FAKE_POOL/left"; mv "$FAKE_POOL/left" "$FAKE_POOL/$client.secrets" ;;
esac
`

// fakeSleep takes no time. $FAKE_POOL/after-<n> runs after the nth one.
const fakeSleep = `#!/bin/sh
echo "sleep $*" >> "$CALLS"
n=$(grep -c "^sleep" "$CALLS")
[ ! -e "$FAKE_POOL/after-$n" ] || . "$FAKE_POOL/after-$n"
`

// loginsRepo is a repository whose pool people has two test logins, and what AWS has of it.
// Both have the first secret only, and the pool has a client for people too.
func loginsRepo(t *testing.T) *sandbox {
	t.Helper()
	spec := sample()
	spec.TestLoginPools = []string{"people"}
	s := newSandbox(t, spec)
	for name, body := range map[string]string{"aws": fakeCognito, "sleep": fakeSleep} {
		if err := testfile.Write(filepath.Join(s.bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s.write("rdk-managed/terraform/environments/dev.tfvars.json", `{"names": {"people": {"name": "acme-dev-people"}, "photos": {"name": "acme-dev-photos-{account}"}}}`)
	s.write("pool/pools", `[{"id": "r_1", "name": "acme-dev-people"}, {"id": "r_2", "name": "acme-dev-people-2"}]`)
	s.write("pool/clients", `[{"id": "c1", "name": "rdk-test-login-tester"}, {"id": "c2", "name": "rdk-test-login-reader"}, {"id": "c3", "name": "web"}]`)
	for _, c := range []string{"c1", "c2"} {
		s.write("pool/"+c+".secrets", "first\n")
		s.write("pool/"+c+".first", "")
	}
	s.set("FAKE_POOL="+filepath.Join(s.repo, "pool"), "FAKE_REFUSED=", "FAKE_LOGIN="+account)
	return s
}

func (s *sandbox) secrets(client string) string {
	return strings.Join(strings.Fields(s.file(filepath.Join(s.repo, "pool", client+".secrets"))), " ")
}

func (s *sandbox) there(mark string) bool {
	_, err := os.Stat(filepath.Join(s.repo, "pool", mark))
	return err == nil
}

func TestReplaceSecrets(t *testing.T) {
	t.Parallel()
	s := loginsRepo(t)
	s.set("GITHUB_ACTIONS=true")
	code, out := s.run("replace-secrets.sh", "dev")
	if code != 0 || s.secrets("c1") != "made" || s.secrets("c2") != "made" {
		t.Fatalf("%d, %s, %s\n%s", code, s.secrets("c1"), s.secrets("c2"), out)
	}
	mustContain(t, "output", out, "replaced the first secret of the test login tester of acme-dev-people\n", "test login reader of")
	calls := s.log()
	mustContain(t, "calls", calls, "--user-pool-id r_1 --client-id c1", "--region ap-southeast-2 ", "--query ClientSecretDescriptor.ClientSecretId ", "--query UserPoolClient.ClientSecret != null ")
	mustNotContain(t, "calls", calls, "r_2", "c3", "sleep", "get-caller-identity")
	for line := range strings.Lines(calls) {
		if !strings.Contains(line, "--query ") && !strings.Contains(line, " delete-user-pool-client-secret ") {
			t.Errorf("this could show a secret: %s", line)
		}
	}

	// Again: nothing changes.
	before := strings.Count(s.log(), "\n")
	if code, out := s.run("replace-secrets.sh", "dev"); code != 0 || out != "" {
		t.Errorf("%d\n%s", code, out)
	}
	again := strings.Join(strings.Split(s.log(), "\n")[before:], "\n")
	mustContain(t, "calls", again, "describe-user-pool-client")
	mustNotContain(t, "calls", again, "add-", "delete-")
}

func TestReplaceSecretsAfterOneThatStopped(t *testing.T) {
	t.Parallel()
	s := loginsRepo(t)
	// Between adding and deleting. Nothing tells this from a secret of a test run.
	s.write("pool/c1.secrets", "first\nthrown-away\n")
	code, out := s.run("replace-secrets.sh", "dev")
	if code != 0 || s.secrets("c1") != "made" || s.secrets("c2") != "made" {
		t.Errorf("%d, %s, %s\n%s", code, s.secrets("c1"), s.secrets("c2"), out)
	}
	if n := strings.Count(s.log(), "sleep 10\n"); n != 36 {
		t.Errorf("it waits %d times, and not for 6 minutes", n)
	}
}

// Cognito can fail for a moment, or take one to know that the first secret is gone.
func TestReplaceSecretsTriesTheDeletionAgain(t *testing.T) {
	t.Parallel()
	s := loginsRepo(t)
	s.write("pool/slow", "")
	if code, out := s.run("replace-secrets.sh", "dev"); code != 0 || s.secrets("c1") != "made" || s.secrets("c2") != "made" {
		t.Errorf("%d, %s, %s\n%s", code, s.secrets("c1"), s.secrets("c2"), out)
	}
	mustContain(t, "calls", s.log(), "sleep 5\n")
	mustNotContain(t, "calls", s.log(), "sleep 10\n")
}

// A test run that logs in meanwhile has the other of the two secrets. The first may go only when
// there is one that is nobody's, or the run would delete the last, which Cognito refuses.
func TestReplaceSecretsWaitsForATestRun(t *testing.T) {
	t.Parallel()
	const begins, ends = `echo run >> "$FAKE_POOL/c1.secrets"`, `echo first > "$FAKE_POOL/c1.secrets"`
	const died, next = `echo old >> "$FAKE_POOL/c1.secrets"`, `printf 'first\nrun\n' > "$FAKE_POOL/c1.secrets"`
	for name, tt := range map[string]struct {
		files  map[string]string // what happens when
		sleeps int
	}{
		"it has a secret already":                    {map[string]string{"before-list-user-pools": begins, "after-3": ends}, 3},
		"it deletes it once the script has seen it":  {map[string]string{"before-list-user-pools": begins, "after-1": ends}, 1},
		"it makes one before the script does":        {map[string]string{"before-add-user-pool-client-secret": begins, "after-2": ends}, 2},
		"it died":                                    {map[string]string{"before-list-user-pools": died}, 36},
		"it died, and the next one deletes that":     {map[string]string{"before-list-user-pools": died, "after-20": next, "after-22": ends}, 22},
		"it died, and the next one comes at the end": {map[string]string{"before-list-user-pools": died, "after-36": next, "after-38": ends}, 38},
		"it died, and the next one comes just before the script": {map[string]string{"before-list-user-pools": died,
			"after-36": `cp "$FAKE_POOL/after-37" "$FAKE_POOL/before-delete-user-pool-client-secret"`, "after-37": next, "after-38": ends}, 38},
	} {
		s := loginsRepo(t)
		for file, body := range tt.files {
			s.write("pool/"+file, body+"\n")
		}
		code, out := s.run("replace-secrets.sh", "dev")
		if code != 0 || s.secrets("c1") != "made" || s.secrets("c2") != "made" {
			t.Errorf("%s: %d, %s, %s\n%s", name, code, s.secrets("c1"), s.secrets("c2"), out)
		}
		if n := strings.Count(s.log(), "sleep 10\n"); n != tt.sleeps {
			t.Errorf("%s: it waits %d times, not %d", name, n, tt.sleeps)
		}
		if strings.Count(out, "waiting") != 1 || !strings.Contains(out, "tester of acme-dev-people") {
			t.Errorf("%s: it does not say once why it waits:\n%s", name, out)
		}
		if strings.Contains(s.log(), "--client-secret-id run") || s.there("early") {
			t.Errorf("%s: it deletes what a run has, or the first one before its own is there\n%s", name, s.log())
		}
	}
}

// All logins wait at the same time, and one that need not is done first.
func TestReplaceSecretsWaitsOnceForAllLogins(t *testing.T) {
	t.Parallel()
	s := loginsRepo(t)
	s.write("pool/clients", `[{"id": "c1", "name": "rdk-test-login-tester"}, {"id": "c2", "name": "rdk-test-login-reader"}, {"id": "c4", "name": "rdk-test-login-writer"}]`)
	s.write("pool/c4.secrets", "first\n")
	s.write("pool/c4.first", "")
	for _, c := range []string{"c1", "c2"} {
		s.write("pool/"+c+".secrets", "first\nold\n")
	}
	s.write("pool/after-1", `[ "$(cat "$FAKE_POOL/c4.secrets")" = made ] || touch "$FAKE_POOL/late"`)
	code, out := s.run("replace-secrets.sh", "dev")
	if code != 0 || s.secrets("c1") != "made" || s.secrets("c2") != "made" || s.secrets("c4") != "made" {
		t.Errorf("%d\n%s", code, out)
	}
	if n := strings.Count(s.log(), "sleep 10\n"); n != 36 || strings.Count(out, "waiting") != 1 {
		t.Errorf("it waits %d times\n%s", n, out)
	}
	if s.there("late") {
		t.Error("a login waits for another's")
	}
}

// Runs that follow each other, or a secret that cannot be deleted, do not hold a deployment up for ever.
func TestReplaceSecretsGivesUp(t *testing.T) {
	t.Parallel()
	s := loginsRepo(t)
	s.set("GITHUB_ACTIONS=true")
	s.write("pool/c1.secrets", "first\nrun\n")
	for n := 1; n < 100; n++ { // another one each time
		s.write(fmt.Sprintf("pool/after-%d", n), fmt.Sprintf(`printf 'first\nrun%d\n' > "$FAKE_POOL/c1.secrets"`, n))
	}
	code, out := s.run("replace-secrets.sh", "dev")
	if code == 0 || s.secrets("c1") == "made" || s.secrets("c2") != "made" {
		t.Errorf("%d, %s, %s", code, s.secrets("c1"), s.secrets("c2"))
	}
	if n := strings.Count(s.log(), "sleep 10\n"); n != 90 {
		t.Errorf("it waits %d times, and not for 15 minutes", n)
	}
	mustContain(t, "output", out, "after 15 minutes", "in Terraform's state: tester of acme-dev-people. ")

	s = loginsRepo(t)
	s.write("pool/c1.secrets", "first\nold\n")
	s.set("FAKE_REFUSED=delete-user-pool-client-secret --user-pool-id r_1 --client-id c1")
	code, out = s.run("replace-secrets.sh", "dev")
	if n := strings.Count(s.log(), "sleep 10\n"); code == 0 || n != 36 || !strings.Contains(out, "AccessDeniedException") {
		t.Errorf("%d, and it waits %d times\n%s", code, n, out)
	}
}

// An account can have more pools, and a pool more clients, than Cognito lists at once.
func TestReplaceSecretsReadsEveryPage(t *testing.T) {
	t.Parallel()
	s := loginsRepo(t)
	for _, list := range []string{"pools", "clients"} {
		s.write("pool/"+list+"-2", s.file(filepath.Join(s.repo, "pool", list)))
		s.write("pool/"+list, `[{"id": "x", "name": "other"}]`)
	}
	if code, out := s.run("replace-secrets.sh", "dev"); code != 0 || s.secrets("c1") != "made" || s.secrets("c2") != "made" {
		t.Errorf("%d, %s, %s\n%s", code, s.secrets("c1"), s.secrets("c2"), out)
	}
}

func TestReplaceSecretsHasNothingToDo(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	if code, out := s.run("replace-secrets.sh", "dev"); code != 0 || out != "" || s.log() != "" {
		t.Errorf("without test logins: %d\n%s%s", code, out, s.log())
	}
	for name, text := range map[string]string{"no pool yet": `[]`, "none in AWS's words": `null`, "another one's": `[{"id": "r_9", "name": "other-dev-people"}]`} {
		s := loginsRepo(t)
		s.write("pool/pools", text)
		if code, out := s.run("replace-secrets.sh", "dev"); code != 0 || strings.Contains(s.log(), "client") {
			t.Errorf("%s: %d\n%s%s", name, code, out, s.log())
		}
	}
	// Where test logins are off, there is a pool and none of their clients.
	s = loginsRepo(t)
	s.write("pool/clients", `[{"id": "c3", "name": "web"}]`)
	if code, out := s.run("replace-secrets.sh", "dev"); code != 0 || strings.Contains(s.log(), "c3") {
		t.Errorf("%d\n%s%s", code, out, s.log())
	}
}

func TestWhatFailsTheReplacement(t *testing.T) {
	t.Parallel()
	for refused, says := range map[string]string{
		"list-user-pools":                                               "could not list the user pools",
		"list-user-pool-clients":                                        "those of acme-dev-people",
		"describe-user-pool-client":                                     "tester of acme-dev-people, reader of acme-dev-people",
		"list-user-pool-client-secrets":                                 "tester of acme-dev-people, reader of acme-dev-people",
		"add-user-pool-client-secret":                                   "in Terraform's state: tester of acme-dev-people, reader of acme-dev-people",
		"delete-user-pool-client-secret":                                "tester of acme-dev-people, reader of acme-dev-people",
		"add-user-pool-client-secret --user-pool-id r_1 --client-id c1": "in Terraform's state: tester of acme-dev-people. ",
	} {
		s := loginsRepo(t)
		s.set("GITHUB_ACTIONS=true", "FAKE_REFUSED="+refused)
		code, out := s.run("replace-secrets.sh", "dev")
		if code == 0 || !strings.Contains(out, "::error::") || !strings.Contains(out, says) || !strings.Contains(out, "AccessDeniedException") {
			t.Errorf("%s: %d\n%s", refused, code, out)
		}
		if strings.Contains(s.log(), "sleep 10\n") {
			t.Errorf("%s: it waits, as if that were a test run", refused)
		}
		if strings.HasSuffix(refused, "c1") && s.secrets("c2") != "made" {
			t.Error("a login that cannot be done keeps the next from it")
		}
	}
	for name, text := range map[string]string{"no name": `{"names": {}}`, "a strange one": `{"names": {"people": {"name": "a b"}}}`, "no JSON": "x"} {
		s := loginsRepo(t)
		s.write("rdk-managed/terraform/environments/dev.tfvars.json", text)
		if code, out := s.run("replace-secrets.sh", "dev"); code == 0 || !strings.Contains(out, "cannot read the names") {
			t.Errorf("%s: %d\n%s", name, code, out)
		}
	}
	s := loginsRepo(t)
	s.set("FAKE_LOGIN=222222222222")
	if code, out := s.run("replace-secrets.sh", "dev"); code == 0 || !strings.Contains(out, "error: your AWS login is for another account") || strings.Contains(s.log(), "cognito") {
		t.Errorf("on a laptop: %d\n%s", code, out)
	}
	if code, _ := s.run("replace-secrets.sh"); code == 0 {
		t.Error("without an environment")
	}
}

// A deployment that failed may have made a login first. Its failure is still the result.
func TestApplyReplacesTheSecretsAlsoWhenTerraformFails(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		terraform, refused string
		want               int
		secret             string
	}{
		"all is well":     {"", "", 0, "made"},
		"terraform fails": {"apply", "", 1, "made"},
		"the plan fails":  {"plan", "", 1, "first"},
		"no replacement":  {"", "add-user-pool-client-secret", 1, "first"},
		"both go wrong":   {"apply", "add-user-pool-client-secret", 1, "first"},
	} {
		s := loginsRepo(t)
		s.write("errors", "Error: something\n")
		s.set("GITHUB_ACTIONS=true", "FAKE_TF_FAIL="+tt.terraform, "FAKE_TF_STDERR="+filepath.Join(s.repo, "errors"), "FAKE_REFUSED="+tt.refused)
		code, out := s.run("apply.sh", "dev")
		if code != tt.want || s.secrets("c1") != tt.secret {
			t.Errorf("%s: %d, the secret %s\n%s", name, code, s.secrets("c1"), out)
		}
		if saved := s.file(filepath.Join(s.tmp, "output")); tt.want != 0 && saved != "" {
			t.Errorf("%s: tests would run: %s", name, saved)
		}
	}
}
