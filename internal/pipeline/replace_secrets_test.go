package pipeline

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// fakeCognito is an aws with one user pool in files: $FAKE_POOL/<client>.secrets has the IDs of
// a client's secrets, the oldest first, and $FAKE_POOL/<client>.first is there while Cognito
// still has the value of the first. It keeps Cognito's rules of two secrets and of one.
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
  if [ -e "$FAKE_POOL/slow" ]; then rm "$FAKE_POOL/slow"; refuse InternalErrorException; fi
  [ "$id" != "$(head -n 1 "$FAKE_POOL/$client.secrets")" ] || rm -f "$FAKE_POOL/$client.first"
  grep -vx "$id" "$FAKE_POOL/$client.secrets" > "$FAKE_POOL/left"; mv "$FAKE_POOL/left" "$FAKE_POOL/$client.secrets" ;;
esac
`

// loginsRepo is a repository whose pool people has two test logins, and what AWS has of it.
// Both have the first secret only, and the pool has a client for people too.
func loginsRepo(t *testing.T) *sandbox {
	t.Helper()
	spec := sample()
	spec.TestLoginPools = []string{"people"}
	s := newSandbox(t, spec)
	for name, body := range map[string]string{"aws": fakeCognito, "sleep": "#!/bin/sh\necho \"sleep $*\" >> \"$CALLS\"\n"} {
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
	s.write("pool/c1.secrets", "first\nthrown-away\n") // between adding and deleting
	s.write("pool/slow", "")
	if code, out := s.run("replace-secrets.sh", "dev"); code != 0 || s.secrets("c1") != "thrown-away" || s.secrets("c2") != "made" {
		t.Errorf("%d, %s, %s\n%s", code, s.secrets("c1"), s.secrets("c2"), out)
	}
	mustContain(t, "calls", s.log(), "sleep 5")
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
