package pipeline

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// The scripts are run for real, in a tree laid out as a checkout, with fake
// aws, terraform, gh and go first on PATH. Each fake logs its arguments to
// $CALLS and answers as the test's environment says.

const fakeAWS = `#!/bin/sh
echo "aws $*${AWS_SESSION_TOKEN:+ (as $AWS_SESSION_TOKEN)}" >> "$CALLS"
case "$*" in
*"sts assume-role"*)
  if [ -n "${FAKE_ASSUME:-}" ]; then echo 'An error occurred (AccessDenied) when calling the AssumeRole operation: not authorized to perform: sts:AssumeRole' >&2; exit 254; fi
  for a in "$@"; do case $a in arn:*) echo "{\"AccessKeyId\": \"id\", \"SecretAccessKey\": \"hunter2\", \"SessionToken\": \"$a\"}" ;; esac; done ;;
*"route53 get-hosted-zone "*)
  if [ -z "${FAKE_ZONE:-}" ]; then echo 'An error occurred (AccessDenied) when calling the GetHostedZone operation: no' >&2; exit 254; fi
  printf '{"HostedZone": {"Name": "%s."}, "DelegationSet": {"NameServers": ["ns-1.example.org", "NS-2.example.org."]}}\n' "$FAKE_ZONE" ;;
*list-resource-record-sets*)
  if [ -n "${FAKE_RECORDS_ERR:-}" ]; then echo 'An error occurred (AccessDenied) when calling the ListResourceRecordSets operation: no' >&2; exit 254; fi
  cat "$FAKE_RECORDS" ;;
*"--stack-name rdk-dns-"*)
  if [ -z "${FAKE_DNS_STACK:-}" ]; then echo 'An error occurred (AccessDenied) when calling the DescribeStacks operation: not authorized' >&2; exit 254; fi
  cat "$FAKE_DNS_STACK" ;;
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
*get-bucket-tagging*)
  case "${FAKE_TAGS:-ok}" in
  ok) printf '{"TagSet": [{"Key": "other", "Value": "x"}, {"Key": "rdk:state-profile", "Value": "%s"}]}\n' "${FAKE_PROFILE:-standard@1}" ;;
  untagged) printf '{"TagSet": [{"Key": "other", "Value": "x"}]}\n' ;;
  notagset) echo 'An error occurred (NoSuchTagSet) when calling the GetBucketTagging operation: The TagSet does not exist' >&2; exit 254 ;;
  nobucket) echo 'An error occurred (NoSuchBucket) when calling the GetBucketTagging operation: The specified bucket does not exist' >&2; exit 254 ;;
  *) echo 'An error occurred (AccessDenied) when calling the GetBucketTagging operation: Access Denied' >&2; exit 254 ;;
  esac ;;
*accessanalyzer*) echo '{"findings": []}' ;;
*"sns get-topic-attributes"*)
  case "${FAKE_TOPIC:-1}" in
    gone) echo "An error occurred (NotFound) when calling the GetTopicAttributes operation: Topic does not exist" >&2; exit 254 ;;
    denied) echo "An error occurred (AuthorizationError) when calling the GetTopicAttributes operation: not authorized" >&2; exit 254 ;;
    *) printf '{"Attributes": {"SubscriptionsConfirmed": "%s", "SubscriptionsPending": "1", "Owner": "111111111111"}}\n' "${FAKE_TOPIC:-1}" ;;
  esac ;;
*describe-stacks*)
  case "${FAKE_STACK_ERR:-}" in
  "") cat "$FAKE_STACK" ;;
  missing) echo 'An error occurred (ValidationError) when calling the DescribeStacks operation: Stack with id acme-dev-rdk-bootstrap does not exist' >&2; exit 254 ;;
  *) echo 'An error occurred (AccessDenied) when calling the DescribeStacks operation: not authorized' >&2; exit 254 ;;
  esac ;;
esac
`

// fakeDig knows the A records in FAKE_DNS, as "<name> <address>" on each line, and the name servers
// in FAKE_NS, as "<name> <server>". Without the file, nobody answers. A question to a server, which
// the scripts ask of the zone above, is answered as such a server does: under the authority.
const fakeDig = `#!/bin/sh
echo "dig $*" >> "$CALLS"
for type in "$@"; do name=${last:-}; last=$type; done
name=${name%.}
file=${FAKE_DNS:-}
[ "$type" = A ] || file=${FAKE_NS:-}
if [ -z "$file" ]; then echo ";; no servers could be reached"; exit 9; fi
found=$(sed -n "s/^$name //p" "$file")
if [ -n "$found" ]; then
  echo ';; ->>HEADER<<- opcode: QUERY, status: NOERROR, id: 1'
  for value in $found; do printf '%s.\t60\tIN\t%s\t%s\n' "$name" "$type" "$value"; done
else
  echo ';; ->>HEADER<<- opcode: QUERY, status: NXDOMAIN, id: 1'
fi
`

const fakeTerraform = `#!/bin/sh
chdir=${1#-chdir=}
shift
[ -z "${TF_WORKSPACE:-}" ] || echo "(TF_WORKSPACE=$TF_WORKSPACE for $1)" >> "$CALLS"
echo "terraform $*" >> "$CALLS"
# One argument per line, so a test can tell separate arguments from one
# argument that holds a space; and the files named by -var-file, as they were
# when terraform was called.
{ echo "--- terraform"; for a in "$@"; do printf '%s\n' "$a"; done; } >> "$CALLS.argv"
for a in "$@"; do
  case "$a" in -var-file=/*) { echo "--- ${a#-var-file=}"; cat "${a#-var-file=}"; } >> "$CALLS.vars" ;; esac
done
if [ "$1" = "$FAKE_TF_FAIL" ]; then
  echo "some progress"
  [ -z "${FAKE_TF_STDOUT:-}" ] || cat "$FAKE_TF_STDOUT"
  cat "$FAKE_TF_STDERR" >&2
  exit "${FAKE_TF_STATUS:-1}"
fi
case "$1" in
init)
  if [ -e "$chdir/backend_override.tf.json" ]; then echo "(init saw the backend override)" >> "$CALLS"; fi ;;
plan)
  for a in "$@"; do
    case "$a" in -out=*) echo "a saved plan" > "${a#-out=}" ;; esac
  done ;;
show) if [ $# = 2 ]; then # the state, and not a plan
    if [ -n "${FAKE_STATE_JSON:-}" ]; then cat "$FAKE_STATE_JSON"; else echo '{"format_version": "1.0"}'; fi
  elif [ -n "${FAKE_PLAN_JSON:-}" ]; then cat "$FAKE_PLAN_JSON"; else echo '{"format_version": "1.2"}'; fi ;;
apply) # only a plan that was saved
  for a in "$@"; do :; done
  [ "$(cat "$a")" = "a saved plan" ] || exit 9 ;;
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
case "$*" in *fetch*) printf '%s' "$FAKE_FETCH_SAYS"; exit "${FAKE_FETCH_STATUS:-0}" ;; esac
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
	gitIn(t, s.repo, "init", "-q", "-b", "main")
	render(t, spec).writeTo(t, s.repo)
	if err := os.MkdirAll(filepath.Join(s.repo, "rdk-managed", "terraform"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"aws": fakeAWS, "terraform": fakeTerraform, "gh": fakeGH, "go": fakeGo, "dig": fakeDig} {
		if err := testfile.Write(filepath.Join(s.bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s.env = []string{
		"PATH=" + s.bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"CALLS=" + s.calls, "RUNNER_TEMP=" + s.tmp,
		"GITHUB_ACTIONS=", // as on a laptop, also when the tests run in CI
		"GITHUB_OUTPUT=" + filepath.Join(s.tmp, "output"), "GITHUB_ENV=" + filepath.Join(s.tmp, "env"),
		"FAKE_GOPATH=" + filepath.Join(s.tmp, "gopath"),
		// What a runner sets, for the repository the sample deployment is for.
		"GITHUB_SERVER_URL=https://github.com", "GITHUB_REPOSITORY=Acme-Org/acme",
		"GITHUB_REPOSITORY_ID=1508062318", "GITHUB_REPOSITORY_OWNER_ID=41766555",
	}
	s.setDeployment("github.com/Acme-Org/acme", sampleDeployment())
	return s
}

// fake puts a stand-in for a program first on the PATH.
func (s *sandbox) fake(name, body string) {
	s.t.Helper()
	if err := testfile.Write(filepath.Join(s.bin, name), []byte(body), 0o755); err != nil {
		s.t.Fatal(err)
	}
}

func (s *sandbox) set(kv ...string) { s.env = append(s.env, kv...) }

func (s *sandbox) write(rel, content string) string {
	s.t.Helper()
	p := filepath.Join(s.repo, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := testfile.Write(p, []byte(content), 0o644); err != nil {
		s.t.Fatal(err)
	}
	return p
}

// replaceInEnvironments changes environments.json.
func (s *sandbox) replaceInEnvironments(old, now string) {
	s.t.Helper()
	const p = "rdk-managed/pipeline/environments.json"
	text := s.file(filepath.Join(s.repo, p))
	if !strings.Contains(text, old) {
		s.t.Fatalf("environments.json has no %s", old)
	}
	s.write(p, strings.ReplaceAll(text, old, now))
}

// run runs a pipeline script and returns its exit code and combined output.
func (s *sandbox) run(script string, args ...string) (int, string) {
	s.t.Helper()
	cmd := exec.Command("bash", append([]string{filepath.Join(s.repo, "rdk-managed", "pipeline", script)}, args...)...)
	cmd.Env = append(os.Environ(), s.env...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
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
	t.Parallel()
	s := newSandbox(t, sample())
	if code, out := s.run("matrices.sh"); code != 0 {
		t.Fatalf("matrices.sh: %d\n%s", code, out)
	}
	mustContain(t, "outputs", s.file(filepath.Join(s.tmp, "output")),
		`all=["dev","prod","stage"]`, `first_wave=["dev","stage"]`, `production=["prod"]`, `checks=["go-test","hook-check"]`, "deploy_tests=[]\n")

	if code, out := s.run("environment.sh", "prod"); code != 0 {
		t.Fatalf("environment.sh: %d\n%s", code, out)
	}
	mustContain(t, "outputs", s.file(filepath.Join(s.tmp, "output")),
		"type=prod", "account=222222222222", "region=us-east-1",
		"plan_role_arn=arn:aws:iam::222222222222:role/acme-prod-rdk-plan",
		"apply_role_arn=arn:aws:iam::222222222222:role/acme-prod-rdk-apply",
		"state_key=acme/prod/terraform.tfstate")
	mustContain(t, "RDK_ variables", s.file(filepath.Join(s.tmp, "env")),
		"RDK_ENVIRONMENT=prod", "RDK_ENVIRONMENT_TYPE=prod", "RDK_ACCOUNT=222222222222", "RDK_REGION=us-east-1")

	code, out := s.run("environment.sh", "qa")
	if code == 0 {
		t.Error("an unknown environment was accepted")
	}
	mustContain(t, "unknown environment", out, "environment qa is not in rdk-managed/pipeline/environments.json")
}

func TestAssumeFailureMessage(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	code, out := s.run("assume-failed.sh", "prod")
	if code == 0 {
		t.Error("assume-failed.sh succeeded")
	}
	mustContain(t, "message", out, "environment `prod` (account 222222222222) is not bootstrapped, or its roles trust another repository, or this repository's OIDC subject is not the immutable form (a repository created before GitHub made it the default must opt in): see rdk-managed/bootstrap/workloads-prod/README.md. If it was deployed before, and the project's name or the account has changed since, do not bootstrap: undo that change")
}

func TestHooks(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	s.set("RDK_ENVIRONMENT=dev")
	if code, out := s.run("run-hook.sh", "pre-plan"); code != 0 || !strings.Contains(out, "no hook hooks/pre-plan") {
		t.Errorf("absent hook: %d\n%s", code, out)
	}
	hook := s.write("hooks/pre-plan", "#!/bin/sh\necho \"hook ran for $RDK_ENVIRONMENT in $(basename \"$PWD\")\"\n")
	code, out := s.run("run-hook.sh", "pre-plan")
	if code == 0 || !strings.Contains(out, "::error::hooks/pre-plan exists but is not executable: run chmod +x hooks/pre-plan and commit it (git update-index --chmod=+x hooks/pre-plan)") || strings.Contains(out, "hook ran") {
		t.Errorf("non-executable hook must fail the job: %d\n%s", code, out)
	}
	if err := os.Chmod(hook, 0o755); err != nil {
		t.Fatal(err)
	}
	code, out = s.run("run-hook.sh", "pre-plan")
	if code != 0 || !strings.Contains(out, "hook ran for dev in "+filepath.Base(s.repo)) {
		t.Errorf("executable hook (it runs at the repository root): %d\n%s", code, out)
	}
	s.write("hooks/post-apply", "")
	if err := os.Chmod(filepath.Join(s.repo, "hooks", "post-apply"), 0o755); err != nil {
		t.Fatal(err)
	}
	if code, out := s.run("run-hook.sh", "post-apply"); code != 0 || !strings.Contains(out, "hooks/post-apply is empty, so it was skipped") || strings.Contains(out, "rror") {
		t.Errorf("empty hook: %d\n%s", code, out)
	}
	s.write("hooks/post-build", "")
	if code, out := s.run("run-hook.sh", "post-build"); code != 0 || !strings.Contains(out, "is empty, so it was skipped") {
		t.Errorf("empty hook without +x: %d\n%s", code, out)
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

// What terraform 1.17 prints with -no-color: two errors, the second about a
// value and with text meant to look like a workflow command.
const tfErrors = `╷
│ Warning: Something old
│ 
│   with module.old.aws_x.y,
╵
╷
│ Error: creating IAM Role (acme-dev-api): operation error IAM: CreateRole, https response error StatusCode: 403, RequestID: 49bea9e5-5c5f-4c12-b441-d59a83702b6e, HostID: rhwJ+/9=, api error AccessDenied: 100% not allowed. Encoded authorization failure message: aGVsbG8_d29y-bGQ
│ 
│   with module.api.aws_iam_role.this,
│   on modules/lambda/main.tf line 44, in resource "aws_iam_role" "this":
│   44: resource "aws_iam_role" "this" {
│ 
│ the detail says hunter2
╵
╷
` + "\x1b[31m│\x1b[0m \x1b[0m\x1b[1m\x1b[31mError: \x1b[0m\x1b[0m\x1b[1m" + `::error::bad` + "\r" + `::set-env name=X::y
│ 
╵
╷
│ Error: deleting IAM Role (acme-dev-api): api error AccessDenied: no identity-based policy allows the iam:DeleteRole action. Go to https://us-east-1.console.aws.amazon.com/iam/home?region=us-east-1#/authorization-details/adxm5p05vlwkf2glbwl2bvasn for complete details, or call the GetRequestAuthorizationDetails API with the following authorization id: adxm5p05vlwkf2glbwl2bvasn
│ 
│   with module.api.aws_iam_role.this,
╵
╷
│ Error: in other words, see https://console.amazonaws-us-gov.com/iam/home#/authorization-details/75jqvhl30jwn3ms2e4fhb00xp. Authorization ID: 75jqvhl30jwn3ms2e4fhb00xp, then more
╵
╷
│ Error: one wrapped. Go to https://us-east-1.console.aws.amazon.com/iam/home?region=us-east-1#/authorization-details/w4apped_id for complete details, or call
│ the GetRequestAuthorizationDetails API with the following authorization id: w4apped_id
╵
╷
│ Error: an id with more in it. Go to https://x.example/iam/home#/authorization-details/a.b_c/d+e= for complete details, or call the GetRequestAuthorizationDetails API with the following authorization id: a.b_c/d+e= and then some
╵
`

// A failed job says what terraform said, and not only its exit code: but only the
// first line of each error, and never as anything but the annotation's text.
func TestTerraformErrorsBecomeAnnotations(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ script, step, status string }{
		{"apply.sh", "init", "1"}, {"apply.sh", "workspace", "1"}, {"apply.sh", "plan", "2"}, {"apply.sh", "apply", "3"}, {"plan.sh", "init", "1"}, {"plan.sh", "plan", "2"},
	} {
		t.Run(c.script+" "+c.step, func(t *testing.T) {
			s := newSandbox(t, sample())
			s.set("FAKE_TF_FAIL="+c.step, "FAKE_TF_STATUS="+c.status, "FAKE_TF_STDERR="+s.write("stderr.txt", tfErrors))
			code, out := s.run(c.script, "dev")
			if strconv.Itoa(code) != c.status {
				t.Errorf("exit %d, want terraform's %s", code, c.status)
			}
			mustContain(t, "log", out, "some progress\n", tfErrors)
			rest := strings.Replace(out, tfErrors, "", 1)
			mustContain(t, "annotations", rest,
				"::error::Terraform: creating IAM Role (acme-dev-api): operation error IAM: CreateRole, https response error StatusCode: 403, api error AccessDenied: 100%25 not allowed. Encoded authorization failure message: (in the log) (module.api.aws_iam_role.this, of the definition \"api\")\n",
				"::error::Terraform: ::error::bad%0D::set-env name=X::y\n",
				"::error::Terraform: deleting IAM Role (acme-dev-api): api error AccessDenied: no identity-based policy allows the iam:DeleteRole action. (module.api.aws_iam_role.this, of the definition \"api\")\n",
				"::error::Terraform: in other words, see (link in the log) Authorization ID: (in the log), then more\n",
				"::error::Terraform: one wrapped., or call\n",
				"::error::Terraform: an id with more in it. and then some\n")
			if n := strings.Count(rest, "\n::"); n != 6 {
				t.Errorf("%d annotations, want 6:\n%s", n, rest)
			}
			mustNotContain(t, "annotations", rest, "hunter2", "49bea9e5", "rhwJ", "aGVsbG8", "adxm5p05", "75jqvhl3", "w4apped", "a.b_c", "d+e", "Go to", "Something old", "module.old", "\r")
		})
	}
	t.Run("many and long", func(t *testing.T) {
		s := newSandbox(t, sample())
		text := strings.Repeat("\nError: "+strings.Repeat("x", 3000)+"\n\n", 12)
		s.set("FAKE_TF_FAIL=apply", "FAKE_TF_STDERR="+s.write("stderr.txt", text))
		_, out := s.run("apply.sh", "dev")
		if n := strings.Count(out, "::error::"); n != 10 {
			t.Errorf("%d annotations, want 10", n)
		}
		for line := range strings.SplitSeq(out, "\n") {
			if strings.HasPrefix(line, "::error::") && len(line) > 1050 {
				t.Errorf("an annotation of %d characters", len(line))
			}
		}
	})
	t.Run("none when it works", func(t *testing.T) {
		s := newSandbox(t, sample())
		if code, out := s.run("apply.sh", "dev"); code != 0 || strings.Contains(out, "::") {
			t.Errorf("exit %d:\n%s", code, out)
		}
	})
}

func TestFirstPlanUsesEmptyLocalState(t *testing.T) {
	t.Parallel()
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
		"terraform init -input=false -no-color -lockfile=readonly\n",
		"terraform plan -input=false -no-color -lock=false",
		"(init saw the backend override)", "workspace select -or-create dev",
		"-var-file=environments/dev.tfvars.json -var-file="+s.tmp+"/rdk-deployment-dev.tfvars.json")
	mustNotContain(t, "calls", log, "-backend-config")
	override := s.file(filepath.Join(s.repo, "rdk-managed", "terraform", "backend_override.tf.json"))
	mustContain(t, "override", override, `"local"`)
	mustNotContain(t, "override", override, "s3")
	mustContain(t, "summary", s.file(filepath.Join(s.tmp, "rdk-plan-dev.md")), "first plan")
}

func TestPlanWithExistingStateUsesTheBackend(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	s.write("plan.json", planJSON)
	s.set("FAKE_PLAN_JSON=" + filepath.Join(s.repo, "plan.json"))
	if code, out := s.run("plan.sh", "prod"); code != 0 {
		t.Fatalf("plan.sh: %d\n%s", code, out)
	}
	log := s.log()
	mustContain(t, "calls", log, "init -input=false -no-color -lockfile=readonly -reconfigure -backend-config=backend.s3.tfbackend -backend-config=bucket=rdk-terraform-state-222222222222-us-east-1-an -backend-config=region=us-east-1",
		"--bucket rdk-terraform-state-222222222222-us-east-1-an --prefix acme/prod/terraform.tfstate --max-keys 1 --region us-east-1",
		"-lock=false", "(TF_WORKSPACE=prod for init)")
	// Set for another command, it would stop "workspace select".
	mustNotContain(t, "calls", log, "(init saw the backend override)", " for workspace)", " for plan)")
	if _, err := os.Stat(filepath.Join(s.repo, "rdk-managed", "terraform", "backend_override.tf.json")); err == nil {
		t.Error("an override was written although the state exists")
	}
	mustNotContain(t, "summary", s.file(filepath.Join(s.tmp, "rdk-plan-prod.md")), "first plan")
}

// A near-miss (the lock file, a backup) is not the state: the check is for the
// exact key, so the plan is a first plan.
func TestOnlyANearMissKeyCountsAsNoState(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

// Replacing or destroying a bucket is the one change a reader must not skim
// past, so it gets a line of its own, and nothing else does.
func TestPlanSummaryWarnsWhenABucketIsDeleted(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	change := func(typ, actions string) string {
		return `{"resource_changes": [{"address": "module.photos.` + typ + `.this", "type": "` + typ + `", "change": {"actions": [` + actions + `], "before": {"bucket": "hunter2"}}}]}`
	}
	for _, c := range []struct {
		name, typ, actions string
		warns              bool
	}{
		{"replaced bucket", "aws_s3_bucket", `"delete", "create"`, true},
		{"replaced bucket, new first", "aws_s3_bucket", `"create", "delete"`, true},
		{"destroyed bucket", "aws_s3_bucket", `"delete"`, true},
		{"new bucket", "aws_s3_bucket", `"create"`, false},
		{"updated bucket", "aws_s3_bucket", `"update"`, false},
		{"unchanged bucket", "aws_s3_bucket", `"no-op"`, false},
		{"forgotten bucket", "aws_s3_bucket", `"forget"`, false},
		{"forgotten and recreated bucket", "aws_s3_bucket", `"create", "forget"`, false},
		{"replaced access block", "aws_s3_bucket_public_access_block", `"delete", "create"`, false},
		{"destroyed role", "aws_iam_role", `"delete"`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			code, out := s.run("plan-summary.sh", "dev", "false", s.write("bucket.json", change(c.typ, c.actions)))
			if code != 0 {
				t.Fatalf("plan-summary.sh: %d\n%s", code, out)
			}
			if got := strings.Contains(out, "**Warning:** this deletes an S3 bucket."); got != c.warns {
				t.Errorf("warned = %v, want %v:\n%s", got, c.warns, out)
			}
			if c.warns {
				mustContain(t, "warning", out, "objects, old versions included, normally makes the deployment fail until it is emptied")
			}
			mustNotContain(t, "summary", out, "hunter2")
		})
	}
}

func TestPlanSummaryHoldsChangesNeverValues(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	s := newSandbox(t, sample())
	plan := s.write("odd.json", `{"resource_changes": [{"address": "a.b[\"x`+"`"+`y\nz\"]", "change": {"actions": ["create"]}}]}`)
	_, out := s.run("plan-summary.sh", "dev", "false", plan)
	mustContain(t, "summary", out, "- `a.b[\"xyz\"]` (create)")
	mustNotContain(t, "summary", out, "y\nz")
}

func TestPlanSummaryStaysUnderTheCommentLimit(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

// A GITHUB_REPOSITORY that is not an owner/name is refused before any gh
// call: the comment API path is built from it.
func TestPlanCommentChecksTheRepositoryBeforeAnyCall(t *testing.T) {
	t.Parallel()
	for _, repo := range []string{"../../orgs/x", "Acme-Org/acme/extra", "acme", "Acme-Org/..", "Acme Org/acme", "Acme-Org/acme?x=1"} {
		s := newSandbox(t, sample())
		if err := os.WriteFile(filepath.Join(s.tmp, "rdk-plan-dev.md"), []byte("body"), 0o644); err != nil {
			t.Fatal(err)
		}
		s.set("GH_TOKEN=x", "GITHUB_REPOSITORY="+repo, "PR_NUMBER=12")
		code, out := s.run("plan-comment.sh", "dev")
		if code == 0 {
			t.Errorf("%q: plan-comment.sh succeeded\n%s", repo, out)
		}
		mustContain(t, repo, out, "GITHUB_REPOSITORY is not an owner/name")
		if log := s.log(); strings.Contains(log, "gh") || strings.Contains(log, "repos/") {
			t.Errorf("%q: gh was called:\n%s", repo, log)
		}
	}
}

func TestPlanCommentPostsOrUpdatesOnlyItsOwn(t *testing.T) {
	t.Parallel()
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

// Backend and guard values reach terraform as separate arguments (never one
// string that is split, or evaluated) and come from the selected deployment's
// JSON; the variables file that feeds the provider's account guard is written
// from the same environment of the same deployment.
func TestBackendAndGuardValuesComeFromTheDeploymentAsSeparateArguments(t *testing.T) {
	t.Parallel()
	for _, script := range []string{"plan.sh", "apply.sh"} {
		t.Run(script, func(t *testing.T) {
			s := newSandbox(t, sample())
			s.changeDeployment(func(d *depDoc) {
				e := d.Environments["prod"]
				e.Account, e.Region, e.StateBucket = "333333333333", "eu-west-1", "bucket-from-deployment"
				e.AlarmTopic = "arn:aws:sns:eu-west-1:444444444444:on-call"
				e.PlanRoleARN, e.ApplyRoleARN = "arn:aws:iam::333333333333:role/acme-prod-rdk-plan", "arn:aws:iam::333333333333:role/acme-prod-rdk-apply"
				d.Environments["prod"] = e
			})
			s.write("plan.json", planJSON)
			s.set("FAKE_PLAN_JSON=" + filepath.Join(s.repo, "plan.json"))
			if code, out := s.run(script, "prod"); code != 0 {
				t.Fatalf("%s: %d\n%s", script, code, out)
			}
			argv := strings.Split(s.file(s.calls+".argv"), "\n")
			for _, want := range []string{"-backend-config=backend.s3.tfbackend", "-backend-config=bucket=bucket-from-deployment", "-backend-config=region=eu-west-1",
				"-var-file=environments/prod.tfvars.json", "-var-file=" + s.tmp + "/rdk-deployment-prod.tfvars.json"} {
				if !slices.Contains(argv, want) {
					t.Errorf("no argument %q in:\n%s", want, strings.Join(argv, "\n"))
				}
			}
			// The deployment's variables come after the environment's, so
			// nothing in the environment's file can override the account.
			if slices.Index(argv, "-var-file=environments/prod.tfvars.json") > slices.Index(argv, "-var-file="+s.tmp+"/rdk-deployment-prod.tfvars.json") {
				t.Errorf("the deployment's variables file comes before the environment's:\n%s", strings.Join(argv, "\n"))
			}
			vars := s.file(s.calls + ".vars")
			mustContain(t, "variables file", vars, `"account": "333333333333"`, `"region": "eu-west-1"`)
			mustNotContain(t, "variables file", vars, "222222222222", "us-east-1", "bucket-from-deployment")
			var doc map[string]map[string]any
			if err := json.Unmarshal([]byte(s.file(filepath.Join(s.tmp, "rdk-deployment-prod.tfvars.json"))), &doc); err != nil {
				t.Fatal(err)
			}
			want := map[string]map[string]any{"deployment": {"account": "333333333333", "region": "eu-west-1", "alarm_topic": "arn:aws:sns:eu-west-1:444444444444:on-call",
				"repository": map[string]any{"owner": "Acme-Org", "owner_id": "41766555", "name": "acme", "id": "1508062318"}}}
			if diff := cmp.Diff(want, doc); diff != "" {
				t.Errorf("variables file (-want +got):\n%s", diff)
			}
		})
	}
}

// An account or region that is missing or malformed never reaches terraform:
// the script stops first, so there is no variables file for the guard to read.
func TestNoTerraformRunsWithoutAGuardAccount(t *testing.T) {
	t.Parallel()
	for _, script := range []string{"plan.sh", "apply.sh"} {
		for name, mutate := range map[string]func(*depEnv){
			"empty account":   func(e *depEnv) { e.Account = "" },
			"short account":   func(e *depEnv) { e.Account = "12345" },
			"newline account": func(e *depEnv) { e.Account = "111111111111\n" },
			"empty region":    func(e *depEnv) { e.Region = "" },
			"no ARN as topic": func(e *depEnv) { e.AlarmTopic = "on-call" },
			"FIFO topic":      func(e *depEnv) { e.AlarmTopic += ".fifo" },
		} {
			t.Run(script+" "+name, func(t *testing.T) {
				s := newSandbox(t, sample())
				s.changeDeployment(func(d *depDoc) {
					e := d.Environments["dev"]
					mutate(&e)
					d.Environments["dev"] = e
				})
				code, out := s.run(script, "dev")
				if code == 0 {
					t.Fatalf("%s succeeded:\n%s", script, out)
				}
				mustContain(t, "message", out, "::error::")
				mustNotContain(t, "calls", s.log(), "terraform")
			})
		}
	}
}

// A first plan has no backend (an empty local state), but the guard still
// applies: the deployment's variables are passed.
func TestFirstPlanStillPassesTheGuardVariables(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	s.write("plan.json", planJSON)
	s.set("FAKE_LIST=none", "FAKE_PLAN_JSON="+filepath.Join(s.repo, "plan.json"))
	if code, out := s.run("plan.sh", "dev"); code != 0 {
		t.Fatalf("plan.sh: %d\n%s", code, out)
	}
	mustContain(t, "variables file", s.file(s.calls+".vars"), `"account": "111111111111"`, `"region": "ap-southeast-2"`)
}

func TestApplyScript(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	if code, out := s.run("apply.sh", "stage"); code != 0 {
		t.Fatalf("apply.sh: %d\n%s", code, out)
	}
	lines := strings.Split(strings.TrimSpace(s.log()), "\n")
	want := []string{
		"terraform init -input=false -no-color -lockfile=readonly -reconfigure -backend-config=backend.s3.tfbackend -backend-config=bucket=rdk-terraform-state-111111111111-ap-southeast-2-an -backend-config=region=ap-southeast-2",
		"terraform workspace select -or-create stage",
		"terraform plan -input=false -no-color -lock-timeout=10m -var-file=environments/stage.tfvars.json -var-file=" + s.tmp + "/rdk-deployment-stage.tfvars.json -out=" + s.tmp + "/rdk-apply-stage.tfplan",
		"terraform show -json " + s.tmp + "/rdk-apply-stage.tfplan",
		// The plan holds the variables, and Terraform refuses to be given them again.
		"terraform apply -input=false -no-color -auto-approve -lock-timeout=10m " + s.tmp + "/rdk-apply-stage.tfplan",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}

// --- the production reviewer check ---

func TestReviewerCheck(t *testing.T) {
	t.Parallel()
	const withRule = `{"name": "prod", "protection_rules": [{"type": "branch_policy"}, {"type": "required_reviewers", "reviewers": [{"type": "User"}]}]}`
	const noRules = `{"name": "prod", "protection_rules": []}`
	// prevent_self_review is not looked at: a single owner approves their own.
	const selfReview = `{"name": "prod", "protection_rules": [{"type": "required_reviewers", "prevent_self_review": false}]}`
	const selfReviewOn = `{"name": "prod", "protection_rules": [{"type": "required_reviewers", "prevent_self_review": true}]}`
	cases := []struct {
		name, env, response, err string
		typ                      string // in place of what environments.json says
		spec                     func(*depDoc)
		ok                       bool
		want                     []string
		ghCalled                 bool
	}{
		{name: "has reviewers", env: "prod", response: withRule, ok: true, ghCalled: true, want: []string{"has required reviewers"}},
		{name: "owner approves their own", env: "prod", response: selfReview, ok: true, ghCalled: true},
		{name: "self-review prevention is not our business", env: "prod", response: selfReviewOn, ok: true, ghCalled: true},
		{name: "none in GitHub", env: "prod", response: noRules, ghCalled: true,
			want: []string{"production environment prod has no required reviewers in GitHub", "rdk-managed/bootstrap/github.sh",
				"Enterprise", "make the repository public", "remove `reviewers` from environments.prod in rdk/deployments/github.com/"}},
		{name: "environment missing", env: "prod", err: "gh: Not Found (HTTP 404)", ghCalled: true,
			want: []string{"production environment prod does not exist in GitHub", "rdk-managed/bootstrap/github.sh"}},
		{name: "API failure", env: "prod", err: "gh: Resource not accessible by integration (HTTP 403)", ghCalled: true,
			want: []string{"could not read production environment prod from GitHub", "Resource not accessible"}},
		{name: "not production", env: "dev", response: noRules, ok: true},
		{name: "an old name for the type", env: "prod", response: withRule, typ: "production", want: []string{"the type production, which this pipeline does not know"}},
		{name: "no reviewers listed never fails", env: "prod", response: noRules, ok: true,
			spec: func(d *depDoc) { e := d.Environments["prod"]; e.Reviewers = []string{}; d.Environments["prod"] = e },
			want: []string{"lists no reviewers"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newSandbox(t, sample())
			if c.spec != nil {
				s.changeDeployment(c.spec)
			}
			if c.typ != "" {
				s.replaceInEnvironments(`"type": "prod"`, `"type": "`+c.typ+`"`)
			}
			s.set("GITHUB_REPOSITORY=Acme-Org/acme", "FAKE_ENV_ERR="+c.err, "FAKE_ENV_RESPONSE="+s.write("env.json", c.response))
			code, out := s.run("check-reviewers.sh", c.env, "apply")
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

// --- installing Terraform ---

// terraformSandbox has a curl that writes a small archive, whose "terraform" would
// leave a file if it were run, and the hash of that archive.
func terraformSandbox(t *testing.T) (s *sandbox, sum string) {
	t.Helper()
	for _, tool := range []string{"unzip", "sha256sum"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	s = newSandbox(t, sample())
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	h := &zip.FileHeader{Name: "terraform"}
	h.SetMode(0o755)
	f, err := w.CreateHeader(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("#!/bin/sh\necho the real terraform\n")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	served := filepath.Join(t.TempDir(), "served.zip")
	if err := os.WriteFile(served, archive.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"uname": "#!/bin/sh\necho \"${FAKE_PLATFORM:-Linux x86_64}\"\n",
		"curl": `#!/bin/sh
echo "curl $*" >> "$CALLS"
[ -z "${FAKE_CURL_FAIL:-}" ] || exit 22
while [ "$1" != --output ]; do shift; done
cp "$FAKE_ARCHIVE" "$2"
`,
	} {
		if err := testfile.Write(filepath.Join(s.bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s.set("FAKE_ARCHIVE="+served, "GITHUB_PATH="+filepath.Join(s.tmp, "path"))
	return s, fmt.Sprintf("%x", sha256.Sum256(archive.Bytes()))
}

func TestInstallTerraform(t *testing.T) {
	t.Parallel()
	// nothingInstalled is what every failure must leave.
	nothingInstalled := func(t *testing.T, s *sandbox) {
		t.Helper()
		if got := s.file(filepath.Join(s.tmp, "path")); got != "" {
			t.Errorf("PATH was given %q", got)
		}
		if _, err := os.Stat(filepath.Join(s.tmp, "rdk-terraform", "terraform")); err == nil {
			t.Error("the archive was unpacked")
		}
	}
	t.Run("the expected archive is installed", func(t *testing.T) {
		s, sum := terraformSandbox(t)
		if code, out := s.run("install-terraform.sh", "1.2.3", sum); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		mustContain(t, "calls", s.log(), "https://releases.hashicorp.com/terraform/1.2.3/terraform_1.2.3_linux_amd64.zip", "--retry 4 --retry-all-errors")
		dir := strings.TrimSuffix(s.file(filepath.Join(s.tmp, "path")), "\n")
		out, err := exec.Command(filepath.Join(dir, "terraform")).CombinedOutput()
		if err != nil || string(out) != "the real terraform\n" {
			t.Errorf("the terraform in %s: %v\n%s", dir, err, out)
		}
	})
	t.Run("another archive is not unpacked", func(t *testing.T) {
		s, sum := terraformSandbox(t)
		code, out := s.run("install-terraform.sh", "1.2.3", TerraformSHA256)
		if code == 0 {
			t.Error("an archive with another hash was accepted")
		}
		mustContain(t, "output", out, "::error::the download of Terraform 1.2.3 is not the release", sum, TerraformSHA256)
		nothingInstalled(t, s)
	})
	t.Run("a failed download", func(t *testing.T) {
		s, sum := terraformSandbox(t)
		s.set("FAKE_CURL_FAIL=1")
		code, out := s.run("install-terraform.sh", "1.2.3", sum)
		if code == 0 {
			t.Error("a failed download was accepted")
		}
		mustContain(t, "output", out, "::error::could not download Terraform 1.2.3")
		nothingInstalled(t, s)
	})
	t.Run("another platform", func(t *testing.T) {
		s, sum := terraformSandbox(t)
		s.set("FAKE_PLATFORM=Linux aarch64")
		code, out := s.run("install-terraform.sh", "1.2.3", sum)
		if code == 0 {
			t.Error("a platform without a hash was accepted")
		}
		mustContain(t, "output", out, "this runner is Linux aarch64")
		mustNotContain(t, "calls", s.log(), "curl")
		nothingInstalled(t, s)
	})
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
	gitIn(t, s.repo, "init", "-q", "-b", "main")
	gitIn(t, s.repo, "add", "-A")
	gitIn(t, s.repo, "commit", "-q", "-m", "x")
	return s
}

func TestDriftCheck(t *testing.T) {
	t.Parallel()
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

// Whether another project's API is still as this one uses it is looked at for a pull request, and
// only if a definition wants it. What rdk says of it has a stranger's text in it.
func TestCheckOfWhatWasFetched(t *testing.T) {
	t.Parallel()
	const (
		check   = "rdk --log-format=jsonl fetch --check"
		warning = `{"level":"WARN","msg":"a.json was not compared\n::error::100%","code":"fetch-unchecked","file":"core.yaml","hint":"look"}` + "\n"
		failure = `{"level":"ERROR","msg":"the call \"getA\" is not there any more","code":"fetch-changed","file":"core.yaml","hint":"run rdk fetch core"}` + "\n"
	)
	for name, c := range map[string]struct {
		event, version, says, status string
		fetched                      []string
		ran                          bool
		want                         []string
	}{
		"a pull request": {event: "pull_request", fetched: []string{"core"}, ran: true, says: `{"level":"INFO","msg":"of 1 copy, 1 the same"}`, want: []string{"rdk: of 1 copy, 1 the same\n"}},
		"a warning passes": {event: "pull_request", fetched: []string{"core"}, ran: true, says: warning,
			want: []string{"::warning::core.yaml: a.json was not compared ::error::100%25 (look)\n"}},
		"a named call": {event: "pull_request", fetched: []string{"core"}, ran: true, says: warning + failure, status: "1",
			want: []string{"::warning::core.yaml: a.json", "::error::core.yaml: the call \"getA\" is not there any more (run rdk fetch core)\n"}},
		"rdk breaks":             {event: "pull_request", fetched: []string{"core"}, ran: true, says: "::panic", status: "2", want: []string{"rdk: ::panic\n"}},
		"nothing wanted":         {event: "pull_request"},
		"a push to main":         {event: "push", fetched: []string{"core"}},
		"a development build":    {event: "pull_request", fetched: []string{"core"}, version: "dev"},
		"on somebody's computer": {fetched: []string{"core"}},
	} {
		t.Run(name, func(t *testing.T) {
			if c.version == "" {
				c.version = "v1.2.3"
			}
			if c.status == "" {
				c.status = "0"
			}
			spec := sample()
			spec.Fetched = c.fetched
			s := newSandbox(t, spec)
			s.write("rdk-managed/manifest.json", `{"rdk_version": "`+c.version+`", "outside_files": {}}`)
			gitIn(t, s.repo, "init", "-q", "-b", "main")
			gitIn(t, s.repo, "add", "-A")
			gitIn(t, s.repo, "commit", "-q", "-m", "x")
			s.set("GITHUB_EVENT_NAME=" + c.event)
			s.set("FAKE_FETCH_SAYS=" + c.says)
			s.set("FAKE_FETCH_STATUS=" + c.status)
			code, out := s.run("check.sh")
			if fmt.Sprint(code) != c.status {
				t.Errorf("exit %d\n%s", code, out)
			}
			if strings.Contains(s.log(), check) != c.ran {
				t.Errorf("calls: %s", s.log())
			}
			mustContain(t, "output", out, c.want...)
			for line := range strings.Lines(out) {
				if c.status == "0" && strings.HasPrefix(line, "::error::") || strings.HasPrefix(line, "::panic") {
					t.Errorf("a stranger's text is a command: %s", out)
				}
			}
		})
	}
}

// A module of the user's that was never committed is not in the generated files, so
// the drift check cannot see it, and Terraform only says that it cannot read a
// directory. A development build is not compared at all.
func TestCheckNamesModulesThatAreNotCommitted(t *testing.T) {
	t.Parallel()
	const calls = `{"module": {
		"jobs": {"source": "../../terraform/jobs"}, "exporter": {"source": "../../terraform/exporter"}, "site": {"source": "../../terraform/site"},
		"photos": {"source": "./modules/s3-bucket"}}}`
	for _, version := range []string{"dev", "v1.2.3"} {
		t.Run(version, func(t *testing.T) {
			s := driftSandbox(t, version)
			s.write("rdk-managed/terraform/main.tf.json", calls)
			s.write("terraform/site/main.tf", "")
			code, out := s.run("check.sh")
			if code == 0 {
				t.Fatalf("it passed:\n%s", out)
			}
			mustContain(t, "output", out, "::error::", "terraform/exporter/ terraform/jobs/", "commit", "git restore", "remove the definition")
			if strings.Contains(out, "terraform/site") || strings.Contains(out, "s3-bucket") {
				t.Errorf("it names a module that is there, or rdk's own:\n%s", out)
			}
			if s.log() != "" {
				t.Errorf("a tool ran: %s", s.log())
			}
			s.write("terraform/jobs/main.tf", "")
			s.write("terraform/exporter/main.tf", "")
			gitIn(t, s.repo, "add", "-A")
			gitIn(t, s.repo, "commit", "-q", "-m", "x")
			if code, out := s.run("check.sh"); code != 0 {
				t.Errorf("with every module there: exit %d\n%s", code, out)
			}
		})
	}
	t.Run("no definition is left, so no module is called", func(t *testing.T) {
		s := driftSandbox(t, "dev")
		s.write("rdk-managed/terraform/main.tf.json", `{"terraform": {}}`)
		if code, out := s.run("check.sh"); code != 0 {
			t.Errorf("exit %d\n%s", code, out)
		}
	})
	t.Run("a file it cannot read", func(t *testing.T) {
		s := driftSandbox(t, "dev")
		s.write("rdk-managed/terraform/main.tf.json", "<<<<<<< HEAD\n")
		code, out := s.run("check.sh")
		if code == 0 {
			t.Fatal("it passed")
		}
		mustContain(t, "output", out, "::error::", "rdk-managed/terraform/main.tf.json")
	})
	t.Run("no modules", func(t *testing.T) {
		s := driftSandbox(t, "dev")
		s.write("rdk-managed/terraform/main.tf.json", `{"terraform": {}}`)
		if code, out := s.run("check.sh"); code != 0 {
			t.Errorf("exit %d\n%s", code, out)
		}
	})
}

func TestBuildScript(t *testing.T) {
	t.Parallel()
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
	mustContain(t, "calls", s.log(), "go run rdk-managed/build/main.go")
}

// checkBootstrap sets up dev for check-bootstrap.sh: a good bootstrapped
// account, which each test then spoils in one way.
func checkBootstrap(t *testing.T, mutate func(*depDoc)) *sandbox {
	t.Helper()
	s := newSandbox(t, sample())
	if mutate != nil {
		s.changeDeployment(mutate)
	}
	s.setStack(stackDoc("CREATE_COMPLETE", "1508062318", testRolesHash, nil))
	return s
}

// stackDoc is describe-stacks output; params, when set, replaces the
// parameters wholesale (as key=value pairs).
func stackDoc(status, repositoryID, hash string, params map[string]string) string {
	p := map[string]string{
		"AlarmTopic": "arn:aws:sns:ap-southeast-2:111111111111:on-call", "ApplyRoleName": "acme-dev-rdk-apply", "Environment": "dev", "PlanRoleName": "acme-dev-rdk-plan",
		"RolePath": "/rdk/acme/dev/", "BoundaryPolicyName": "acme-dev-rdk-boundary", "ReadPolicyName": "acme-dev-rdk-read", "DeployPolicyName": "acme-dev-rdk-deploy", "WebPolicyName": "acme-dev-rdk-web", "EventsPolicyName": "acme-dev-rdk-events", "SettingsPolicyName": "acme-dev-rdk-settings", "ServicesPolicyName": "acme-dev-rdk-services", "ParameterPath": "/acme/dev/",
		"PublishedPath": "/published/dev/", "ProjectPublishedPath": "/published/dev/acme/",
		"Project": "acme", "RepositoryId": repositoryID, "RepositoryName": "acme", "RepositoryOwner": "Acme-Org", "RepositoryOwnerId": "41766555", "StateBucket": "rdk-terraform-state-111111111111-ap-southeast-2-an",
	}
	for k, v := range params {
		p[k] = v
	}
	var list []map[string]string
	for k, v := range p {
		if v != "" || k == "AlarmTopic" { // which can be empty
			list = append(list, map[string]string{"ParameterKey": k, "ParameterValue": v})
		}
	}
	outputs := []map[string]string{{"OutputKey": "PlanRoleArn", "OutputValue": "arn:x"}}
	if hash != "" {
		outputs = append(outputs, map[string]string{"OutputKey": "TemplateSha256", "OutputValue": hash})
	}
	outputs = append(outputs, map[string]string{"OutputKey": "RolesVersion", "OutputValue": strconv.Itoa(testRolesVersion)})
	b, _ := json.Marshal(map[string]any{"Stacks": []any{map[string]any{"StackStatus": status, "Parameters": list, "Outputs": outputs}}})
	return string(b)
}

func (s *sandbox) setStack(doc string) {
	s.t.Helper()
	s.set("FAKE_STACK=" + s.write("fake-stack.json", doc))
}

func TestBootstrapCheck(t *testing.T) {
	t.Parallel()
	stackFor := func(status, repo, hash string, params map[string]string) func(*sandbox) {
		return func(s *sandbox) { s.setStack(stackDoc(status, repo, hash, params)) }
	}
	env := func(kv ...string) func(*sandbox) { return func(s *sandbox) { s.set(kv...) } }
	const readme = "rdk-managed/bootstrap/workloads-dev/README.md"
	cases := []struct {
		name   string
		mutate func(*depDoc)
		setup  func(*sandbox)
		code   int
		want   []string // in the output
		not    []string
	}{
		{name: "all good", not: []string{"::error::", "::warning::", "::notice::"}},
		{name: "bucket missing", setup: env("FAKE_TAGS=nobucket"), code: 1, want: []string{
			"::error::the state bucket rdk-terraform-state-111111111111-ap-southeast-2-an does not exist: the account is not bootstrapped, see " + readme}},
		{name: "no profile tag", setup: env("FAKE_TAGS=untagged"), code: 1, want: []string{
			"::error::the state bucket rdk-terraform-state-111111111111-ap-southeast-2-an has no rdk:state-profile tag, so its profile is unknown: see " + readme}},
		{name: "no tag set", setup: env("FAKE_TAGS=notagset"), code: 1, want: []string{"::error::the state bucket rdk-terraform-state-111111111111-ap-southeast-2-an has no rdk:state-profile tag"}},
		{name: "another profile", setup: env("FAKE_PROFILE=custom@1"), code: 1, want: []string{
			"::error::the state bucket rdk-terraform-state-111111111111-ap-southeast-2-an uses the state profile custom, but this repository asks for standard: see " + readme}},
		{name: "malformed tag", setup: env("FAKE_PROFILE=standard@x"), code: 1, want: []string{"::error::the state bucket rdk-terraform-state-111111111111-ap-southeast-2-an has the malformed profile tag standard@x"}},
		{name: "tag without version", setup: env("FAKE_PROFILE=standard"), code: 1, want: []string{"malformed profile tag standard"}},
		{name: "bucket error", setup: env("FAKE_TAGS=denied"), code: 1, want: []string{"::error::cannot read the tags of the state bucket rdk-terraform-state-111111111111-ap-southeast-2-an: ", "AccessDenied"}},
		{name: "stack missing", setup: env("FAKE_STACK_ERR=missing"), code: 1, want: []string{
			"::error::the roles stack acme-dev-rdk-bootstrap does not exist in ap-southeast-2: the environment is not bootstrapped, see " + readme}},
		{name: "stack error", setup: env("FAKE_STACK_ERR=denied"), code: 1, want: []string{"::error::cannot look up the roles stack acme-dev-rdk-bootstrap in ap-southeast-2: ", "AccessDenied"}},
		{name: "stack failed to create", setup: stackFor("ROLLBACK_COMPLETE", "1508062318", testRolesHash, nil), code: 1, want: []string{
			"::error::the roles stack acme-dev-rdk-bootstrap is in the state ROLLBACK_COMPLETE: it failed to create, see " + readme}},
		{name: "stack update failed", setup: stackFor("UPDATE_FAILED", "1508062318", testRolesHash, nil), code: 1, want: []string{"is in the state UPDATE_FAILED"}},
		{name: "stack in progress", setup: stackFor("UPDATE_IN_PROGRESS", "1508062318", testRolesHash, nil), code: 1, want: []string{"is in the state UPDATE_IN_PROGRESS"}},
		{name: "stack rolled back an update is usable", setup: stackFor("UPDATE_ROLLBACK_COMPLETE", "1508062318", testRolesHash, nil), not: []string{"::error::"}},
		{name: "another repository", setup: stackFor("UPDATE_COMPLETE", "999", testRolesHash, nil), code: 1, want: []string{
			"::error::the roles stack acme-dev-rdk-bootstrap in ap-southeast-2 is deployed for the repository with id 999, not Acme-Org/acme (id 1508062318): another repository with project acme may use this account: see " + readme}},
		{name: "no repository parameter", setup: stackFor("UPDATE_COMPLETE", "", testRolesHash, nil), code: 1, want: []string{"has no RepositoryId parameter, so it is not known to be for Acme-Org/acme (id 1508062318)"}},
		{name: "renamed repository warns about parameters", setup: stackFor("UPDATE_COMPLETE", "1508062318", testRolesHash, map[string]string{"RepositoryName": "old-name"}), want: []string{"::warning::the roles stack acme-dev-rdk-bootstrap was deployed with different parameters"}, not: []string{"::error::"}},
		{name: "profile behind", mutate: func(sp *depDoc) { sp.StateProfile = "standard@2" }, want: []string{
			"::warning::the state bucket rdk-terraform-state-111111111111-ap-southeast-2-an has the profile standard@1, behind this rdk's standard@2: the bootstrap stacks are out of date, so an administrator should update them (see " + readme + ")"}, not: []string{"::error::"}},
		{name: "profile behind, multi-digit", mutate: func(sp *depDoc) { sp.StateProfile = "standard@10" }, setup: env("FAKE_PROFILE=standard@9"), want: []string{
			"::warning::the state bucket rdk-terraform-state-111111111111-ap-southeast-2-an has the profile standard@9, behind this rdk's standard@10"}, not: []string{"::error::", "::notice::"}},
		{name: "profile newer, multi-digit", mutate: func(sp *depDoc) { sp.StateProfile = "standard@9" }, setup: env("FAKE_PROFILE=standard@10"), want: []string{
			"::notice::the state bucket rdk-terraform-state-111111111111-ap-southeast-2-an has the profile standard@10, newer than this rdk's standard@9"}, not: []string{"::warning::", "::error::"}},
		{name: "stack never deployed", setup: stackFor("REVIEW_IN_PROGRESS", "1508062318", testRolesHash, nil), code: 1, want: []string{
			"::error::the roles stack acme-dev-rdk-bootstrap in ap-southeast-2 was never deployed (a change set is pending): deploy it, see " + readme}},
		{name: "profile newer", setup: env("FAKE_PROFILE=standard@2"), want: []string{
			"::notice::the state bucket rdk-terraform-state-111111111111-ap-southeast-2-an has the profile standard@2, newer than this rdk's standard@1"}, not: []string{"::warning::", "::error::"}},
		{name: "template differs", setup: stackFor("UPDATE_COMPLETE", "1508062318", "deadbeef", nil), want: []string{
			"::warning::the roles stack acme-dev-rdk-bootstrap was deployed from a different roles template than this rdk generates: the bootstrap stacks are out of date, so an administrator should update them (see " + readme + ")"}, not: []string{"::error::"}},
		{name: "template from before the hash", setup: stackFor("UPDATE_COMPLETE", "1508062318", "", nil), want: []string{"::warning::the roles stack acme-dev-rdk-bootstrap was deployed from a different roles template"}},
		{name: "parameters differ", setup: stackFor("UPDATE_COMPLETE", "1508062318", testRolesHash, map[string]string{"PlanRoleName": "old-plan"}), want: []string{
			"::warning::the roles stack acme-dev-rdk-bootstrap was deployed with different parameters than environments.dev.stack_parameters in rdk-managed/deployments/github.com/Acme-Org/acme.json: the bootstrap stacks are out of date, so an administrator should update them (see " + readme + ")"}, not: []string{"::error::"}},
		{name: "the deployment has no parameters to compare", mutate: func(sp *depDoc) {
			e := sp.Environments["dev"]
			e.StackParameters = nil
			sp.Environments["dev"] = e
		}, code: 1, want: []string{"::error::the deployment github.com/Acme-Org/acme has no stack_parameters for environment dev: run rdk apply and commit the result"}},
		{name: "the deployment's parameters are not all strings", mutate: func(sp *depDoc) {
			e := sp.Environments["dev"]
			e.StackParameters = map[string]string{}
			sp.Environments["dev"] = e
		}, setup: func(s *sandbox) {
			s.write("rdk-managed/deployments/github.com/Acme-Org/acme.json", strings.Replace(s.file(filepath.Join(s.repo, "rdk-managed/deployments/github.com/Acme-Org/acme.json")), `"stack_parameters": {}`, `"stack_parameters": {"Project": 1}`, 1))
		}, code: 1, want: []string{"::error::the deployment github.com/Acme-Org/acme has no stack_parameters for environment dev"}},
		{name: "extra parameter differs", setup: stackFor("UPDATE_COMPLETE", "1508062318", testRolesHash, map[string]string{"Extra": "1"}), want: []string{"::warning::the roles stack acme-dev-rdk-bootstrap was deployed with different parameters"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := checkBootstrap(t, c.mutate)
			if c.setup != nil {
				c.setup(s)
			}
			code, out := s.run("check-bootstrap.sh", "dev", "apply")
			if code != c.code {
				t.Errorf("exit %d, want %d:\n%s", code, c.code, out)
			}
			mustContain(t, "output", out, c.want...)
			mustNotContain(t, "output", out, c.not...)
			mustContain(t, "aws calls", s.log(), "--region ap-southeast-2")
		})
	}
}

func TestBootstrapCheckReportsEveryProblemItCanFindWarnings(t *testing.T) {
	t.Parallel()
	s := checkBootstrap(t, func(sp *depDoc) { sp.StateProfile = "standard@2" })
	s.setStack(stackDoc("UPDATE_COMPLETE", "1508062318", "deadbeef", map[string]string{"PlanRoleName": "old"}))
	code, out := s.run("check-bootstrap.sh", "dev", "apply")
	if code != 0 {
		t.Fatalf("warnings failed the job (%d):\n%s", code, out)
	}
	if n := strings.Count(out, "::warning::"); n != 3 {
		t.Errorf("%d warnings, want 3 (profile, template, parameters):\n%s", n, out)
	}
}

// The path is the naming policy's, and may change with it. Roles deployed for
// another path cannot make this one's roles, so it is not a warning only.
func TestBootstrapCheckRolePath(t *testing.T) {
	t.Parallel()
	const readme = "rdk-managed/bootstrap/workloads-dev/README.md"
	const role = "an apply that creates or changes an IAM role will fail until"
	for param, c := range map[string]struct{ was, want, plan string }{
		"RolePath":             {"/old/dev/", "/rdk/acme/dev/", role},
		"BoundaryPolicyName":   {"old-boundary", "acme-dev-rdk-boundary", role},
		"ParameterPath":        {"/old/dev/", "/acme/dev/", "a module's parameters may be refused, and an apply will stop, until"},
		"PublishedPath":        {"/old/dev/", "/published/dev/", "published addresses may be refused, and an apply will stop, until"},
		"ProjectPublishedPath": {"/old/dev/acme/", "/published/dev/acme/", "published addresses may be refused, and an apply will stop, until"},
	} {
		for _, was := range []string{c.was, ""} { // "": the stack has no such parameter
			s := checkBootstrap(t, nil)
			s.setStack(stackDoc("UPDATE_COMPLETE", "1508062318", testRolesHash, map[string]string{param: was}))
			msg := "the roles stack acme-dev-rdk-bootstrap in ap-southeast-2 has " + param + ` "` + was + `", and this repository's Terraform uses "` + c.want + `": `
			code, out := s.run("check-bootstrap.sh", "dev", "apply")
			if code != 1 {
				t.Errorf("%s %q: an apply went on (%d):\n%s", param, was, code, out)
			}
			mustContain(t, "apply", out, "::error::"+msg+"nothing was applied; an administrator must update the bootstrap stacks first (see "+readme+")")
			code, out = s.run("check-bootstrap.sh", "dev", "plan")
			if code != 0 {
				t.Errorf("%s %q: a plan failed (%d):\n%s", param, was, code, out)
			}
			mustContain(t, "plan", out, "::warning::"+msg+c.plan)
			mustNotContain(t, "plan", out, "::error::")
		}
	}
}

// Terraform that the deployed roles cannot deploy fails part of the way
// through, so an apply stops before it; a plan, which changes nothing, says that
// the apply would.
func TestBootstrapCheckRolesVersion(t *testing.T) {
	t.Parallel()
	const readme = "rdk-managed/bootstrap/workloads-dev/README.md"
	const old = "the roles stack acme-dev-rdk-bootstrap in ap-southeast-2 has roles version "
	version := func(v string) func(string) string {
		return func(doc string) string {
			return strings.Replace(doc, `"OutputValue":"7"`, `"OutputValue":"`+v+`"`, 1)
		}
	}
	missing := func(doc string) string { return strings.Replace(doc, `"RolesVersion"`, `"Other"`, 1) }
	for _, c := range []struct {
		name, job string
		change    func(string) string
		hash      string
		code      int
		want, not []string
	}{
		{name: "older, plan", job: "plan", change: version("6"), hash: "deadbeef",
			want: []string{"::warning::" + old + "6, and this repository needs 7: the apply will fail until an administrator updates the bootstrap stacks (see " + readme + ")"},
			not:  []string{"::error::", "different roles template"}},
		{name: "older, apply", job: "apply", change: version("6"), hash: "deadbeef", code: 1,
			want: []string{"::error::" + old + "6, and this repository needs 7: nothing was applied; an administrator must update the bootstrap stacks first (see " + readme + ")"}},
		{name: "missing is 1, plan", job: "plan", change: missing, hash: "deadbeef", want: []string{"::warning::" + old + "1, and"}, not: []string{"::error::"}},
		{name: "missing is 1, apply", job: "apply", change: missing, hash: "deadbeef", code: 1, want: []string{"::error::" + old + "1, and"}},
		{name: "same version, other template, plan", job: "plan", change: version("7"), hash: "deadbeef",
			want: []string{"::warning::the roles stack acme-dev-rdk-bootstrap was deployed from a different roles template"}, not: []string{"::error::"}},
		{name: "same version, other template, apply", job: "apply", change: version("7"), hash: "deadbeef",
			want: []string{"::warning::the roles stack acme-dev-rdk-bootstrap was deployed from a different roles template"}, not: []string{"::error::"}},
		{name: "newer, plan", job: "plan", change: version("10"), hash: "deadbeef", want: []string{"::notice::" + old + "10, newer than this rdk's 7; nothing to do"}, not: []string{"::error::", "::warning::"}},
		{name: "newer, apply", job: "apply", change: version("10"), hash: "deadbeef", want: []string{"::notice::" + old + "10, newer"}, not: []string{"::error::", "::warning::"}},
		{name: "malformed", job: "plan", change: version("x"), hash: testRolesHash, code: 1, want: []string{"::error::the roles stack acme-dev-rdk-bootstrap has the malformed roles version x: see " + readme}},
		{name: "a leading zero", job: "apply", change: version("08"), hash: testRolesHash, code: 1, want: []string{"malformed roles version 08"}},
		{name: "an unknown job", job: "destroy", change: version("7"), hash: testRolesHash, code: 1, want: []string{"::error::check-bootstrap.sh: the job must be plan or apply"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := checkBootstrap(t, nil)
			doc := stackDoc("CREATE_COMPLETE", "1508062318", c.hash, nil)
			s.setStack(c.change(doc))
			code, out := s.run("check-bootstrap.sh", "dev", c.job)
			if code != c.code {
				t.Errorf("exit %d, want %d:\n%s", code, c.code, out)
			}
			mustContain(t, "output", out, c.want...)
			mustNotContain(t, "output", out, c.not...)
		})
	}
	// A number bash cannot compare must not read as "new enough". (Some releases
	// of jq print 7.0 as 7, which is as good.)
	for _, v := range []string{"7.0", "7e0", "99999999999999999999", "1e1000"} {
		t.Run("needs "+v, func(t *testing.T) {
			s := checkBootstrap(t, nil)
			s.setStack(version("3")(stackDoc("CREATE_COMPLETE", "1508062318", testRolesHash, nil)))
			rel := "rdk-managed/pipeline/environments.json"
			was := s.file(filepath.Join(s.repo, rel))
			now := strings.ReplaceAll(was, `"roles_version": 7`, `"roles_version": `+v)
			if now == was {
				t.Fatal("the version in environments.json is not the one that this replaces")
			}
			s.write(rel, now)
			if code, out := s.run("check-bootstrap.sh", "dev", "apply"); code == 0 || !strings.Contains(out, "::error::") {
				t.Errorf("exit %d, and older roles were accepted:\n%s", code, out)
			}
		})
	}
	t.Run("no job", func(t *testing.T) {
		if code, out := checkBootstrap(t, nil).run("check-bootstrap.sh", "dev"); code == 0 {
			t.Errorf("ran without knowing which job it is in:\n%s", out)
		}
	})
}

// The topic is the user's own, so nothing about it stops a job (DD-58).
func TestBootstrapCheckTopicForAlarms(t *testing.T) {
	t.Parallel()
	const (
		ours  = "arn:aws:sns:ap-southeast-2:111111111111:on-call"
		own   = "arn:aws:sns:ap-southeast-2:333333333333:on-call"
		old   = "arn:aws:sns:ap-southeast-2:111111111111:rdk-alarms" // one that an older rdk made, and someone names now
		quiet = "::"
		read  = "rdk-managed/bootstrap/workloads-dev/README.md"
	)
	gone := func(name string) string {
		return "::warning::the topic for alarms, " + name + ", does not exist in ap-southeast-2, so nobody gets the alarms of environment dev: correct alarm_topic in rdk/deployments/github.com/Acme-Org/acme.yaml, or the place in the policy/alarms that names it, or make the topic (\"Who gets the alarms\" in " + read + ")"
	}
	nobody := func(name string) string {
		return "::warning::nobody gets the alarms of environment dev: the topic " + name + " in ap-southeast-2 has no confirmed subscriber. \"Who gets the alarms\" in " + read + " says how to add one"
	}
	const unsure = "::notice::could not check whether anyone gets the alarms of environment dev: "
	const denied = unsure + "AWS does not let this job read the topic on-call in ap-southeast-2, which the deployment file or a policy/alarms names. See for yourself that someone does. If it is new there, or the roles stack is behind, an administrator can let the job read it by deploying the bootstrap stacks again (see " + read + ")"
	for _, c := range []struct{ name, topic, answer, want string }{
		{"someone gets them", ours, "1", quiet},
		{"it is not there", ours, "gone", gone("on-call")},
		{"nobody gets them", ours, "0", nobody("on-call")},
		{"AWS does not let it", ours, "denied", denied},
		{"AWS says something else", ours, "x", unsure + "unexpected output"},
		{"in another account, and someone gets them", own, "2", quiet},
		{"in another account, which this may not read", own, "denied", denied},
		{"in another account, and nobody gets them", own, "0", nobody("on-call")},
		{"in another account, and not there", own, "gone", gone("on-call")},
		{"rdk's old one is like any other", old, "gone", gone("rdk-alarms")},
		{"no topic, as the alarms send nothing", "", "denied", quiet},
	} {
		for _, job := range []string{"plan", "apply"} {
			t.Run(c.name+", "+job, func(t *testing.T) {
				t.Parallel()
				s := checkBootstrap(t, func(d *depDoc) {
					e := d.Environments["dev"]
					e.AlarmTopic = c.topic
					e.StackParameters["AlarmTopic"] = c.topic
					d.Environments["dev"] = e
				})
				s.setStack(stackDoc("CREATE_COMPLETE", "1508062318", testRolesHash, map[string]string{"AlarmTopic": c.topic}))
				s.set("FAKE_TOPIC=" + c.answer)
				code, out := s.run("check-bootstrap.sh", "dev", job)
				if code != 0 {
					t.Errorf("exit %d:\n%s", code, out)
				}
				if c.want == quiet {
					mustNotContain(t, "output", out, "::")
				} else {
					mustContain(t, "output", out, c.want)
					if n := strings.Count(out, "::"); n != 2 {
						t.Errorf("more than one annotation:\n%s", out)
					}
				}
				if c.topic == "" {
					mustNotContain(t, "calls", s.log(), "sns")
				} else {
					mustContain(t, "calls", s.log(), "sns get-topic-attributes --region ap-southeast-2 --topic-arn "+c.topic)
				}
				mustNotContain(t, "calls", s.log(), "list-subscriptions")
				// Another account's number is not for a public log.
				mustNotContain(t, "output", out, "333333333333")
			})
		}
	}

	// A topic that the roles were not deployed with is reported, and its account's number is not.
	other := checkBootstrap(t, func(d *depDoc) {
		e := d.Environments["dev"]
		e.AlarmTopic = own
		e.StackParameters["AlarmTopic"] = own
		d.Environments["dev"] = e
	})
	if code, out := other.run("check-bootstrap.sh", "dev", "apply"); code != 0 || !strings.Contains(out, "deployed with different parameters") || strings.Contains(out, "333333333333") {
		t.Errorf("exit %d:\n%s", code, out)
	}

	// Roles from before a topic could be named (DD-58) deploy the same Terraform, so nothing
	// stops: a warning says that they are behind, and a notice that they cannot read it.
	for _, job := range []string{"plan", "apply"} {
		s := checkBootstrap(t, nil)
		s.setStack(strings.Replace(stackDoc("CREATE_COMPLETE", "1508062318", strings.Repeat("0", 64), nil), `"ParameterKey":"AlarmTopic"`, `"ParameterKey":"Earlier"`, 1))
		s.set("FAKE_TOPIC=denied")
		code, out := s.run("check-bootstrap.sh", "dev", job)
		if code != 0 || !strings.Contains(out, "::warning::the roles stack") || !strings.Contains(out, denied) {
			t.Errorf("exit %d in %s with roles from an older template:\n%s", code, job, out)
		}
	}

	// Roles of an older version may not read it, and what is wrong with them is said already.
	s := checkBootstrap(t, nil)
	s.setStack(strings.Replace(stackDoc("CREATE_COMPLETE", "1508062318", testRolesHash, nil), `"OutputValue":"7"`, `"OutputValue":"6"`, 1))
	s.set("FAKE_TOPIC=denied")
	if code, out := s.run("check-bootstrap.sh", "dev", "plan"); code != 0 || strings.Contains(out, "alarms") || strings.Contains(s.log(), "sns") {
		t.Errorf("exit %d with older roles:\n%s", code, out)
	}
}

func TestBootstrapCheckUnknownEnvironment(t *testing.T) {
	t.Parallel()
	s := checkBootstrap(t, nil)
	code, out := s.run("check-bootstrap.sh", "qa", "plan")
	if code == 0 {
		t.Error("an unknown environment passed")
	}
	mustContain(t, "message", out, "environment qa is not in rdk-managed/pipeline/environments.json")
}

func TestEnvironmentsJSONCarriesTheBootstrapCheckFacts(t *testing.T) {
	t.Parallel()
	r := render(t, sample())
	var doc struct {
		Environments []struct {
			Name, Stack string
			Hash        string `json:"roles_template_sha256"`
		} `json:"environments"`
	}
	if err := json.Unmarshal(r.managed["pipeline/environments.json"], &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Environments) != 3 {
		t.Fatalf("%d environments", len(doc.Environments))
	}
	for _, e := range doc.Environments {
		if e.Stack != "acme-"+e.Name+"-rdk-bootstrap" || e.Hash != testRolesHash {
			t.Errorf("%s: stack %q, hash %q", e.Name, e.Stack, e.Hash)
		}
	}
}

// --- the notice for other repositories' deployments ---

// noticeSandbox is a checkout of a pull request's merge commit, as the runner
// makes one: a base commit that holds this repository's own deployment file, a
// pull request branch that makes the changes ("" deletes a file), and the merge
// of the two, with history to compare.
func noticeSandbox(t *testing.T, changes map[string]string) *sandbox {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	s := newSandbox(t, sample())
	s.write("rdk/deployments/github.com/Acme-Org/acme.yaml", "github: {}\n")
	s.write("rdk/deployments/github.com/someone/old.yaml", "github: {}\n")
	gitIn(t, s.repo, "init", "-q", "-b", "main")
	gitIn(t, s.repo, "add", "-A")
	gitIn(t, s.repo, "commit", "-q", "-m", "base")
	gitIn(t, s.repo, "checkout", "-q", "-b", "pr")
	for rel, body := range changes {
		if body == "" {
			if err := os.Remove(filepath.Join(s.repo, filepath.FromSlash(rel))); err != nil {
				t.Fatal(err)
			}
			continue
		}
		s.write(rel, body)
	}
	gitIn(t, s.repo, "add", "-A")
	gitIn(t, s.repo, "commit", "-q", "-m", "change")
	gitIn(t, s.repo, "checkout", "-q", "main")
	s.write("unrelated.txt", "main moved on\n")
	gitIn(t, s.repo, "add", "-A")
	gitIn(t, s.repo, "commit", "-q", "-m", "main")
	gitIn(t, s.repo, "merge", "-q", "--no-ff", "-m", "merge", "pr")
	s.set("GITHUB_EVENT_NAME=pull_request")
	return s
}

func TestDeploymentNotice(t *testing.T) {
	t.Parallel()
	const other = "rdk/deployments/github.com/someone/acme.yaml"
	t.Run("another repository's file added", func(t *testing.T) {
		s := noticeSandbox(t, map[string]string{other: "github: {}\n"})
		code, out := s.run("deployment-notice.sh")
		if code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if strings.Count(out, "::notice::") != 1 {
			t.Errorf("want one notice:\n%s", out)
		}
		mustContain(t, "output", out, "::notice::this pull request adds a deployment for github.com/someone/acme")
	})
	t.Run("another repository's file changed", func(t *testing.T) {
		s := noticeSandbox(t, map[string]string{"rdk/deployments/github.com/someone/old.yaml": "github: {a: b}\n"})
		_, out := s.run("deployment-notice.sh")
		mustContain(t, "output", out, "this pull request changes a deployment for github.com/someone/old")
	})
	t.Run("another repository's file removed", func(t *testing.T) {
		s := noticeSandbox(t, map[string]string{"rdk/deployments/github.com/someone/old.yaml": ""})
		_, out := s.run("deployment-notice.sh")
		mustContain(t, "output", out, "this pull request removes a deployment for github.com/someone/old")
	})
	t.Run("a rename is a removal and an addition", func(t *testing.T) {
		s := noticeSandbox(t, map[string]string{
			"rdk/deployments/github.com/someone/old.yaml": "",
			"rdk/deployments/github.com/someone/new.yaml": "github: {}\n",
		})
		_, out := s.run("deployment-notice.sh")
		mustContain(t, "output", out,
			"removes a deployment for github.com/someone/old", "adds a deployment for github.com/someone/new")
	})
	t.Run("this repository's own file gets its own notice", func(t *testing.T) {
		s := noticeSandbox(t, map[string]string{"rdk/deployments/github.com/Acme-Org/acme.yaml": "github: {a: b}\n"})
		code, out := s.run("deployment-notice.sh")
		if code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if strings.Count(out, "::notice::") != 1 {
			t.Errorf("want one notice:\n%s", out)
		}
		mustContain(t, "output", out, "this pull request changes this repository's own deployment file rdk/deployments/github.com/Acme-Org/acme.yaml; review account numbers, regions and reviewers carefully")
		mustNotContain(t, "output", out, "which is not this repository's own")
	})
	t.Run("this repository's own file is noticed even past the cap", func(t *testing.T) {
		ch := map[string]string{"rdk/deployments/github.com/Acme-Org/acme.yaml": "github: {a: b}\n"}
		for i := 0; i < 25; i++ {
			ch[fmt.Sprintf("rdk/deployments/github.com/someone/r%02d.yaml", i)] = "github: {}\n"
		}
		s := noticeSandbox(t, ch)
		_, out := s.run("deployment-notice.sh")
		mustContain(t, "output", out, "this repository's own deployment file", "5 more")
	})
	t.Run("another repository of the same owner is another repository", func(t *testing.T) {
		s := noticeSandbox(t, map[string]string{"rdk/deployments/github.com/Acme-Org/acme2.yaml": "github: {}\n"})
		_, out := s.run("deployment-notice.sh")
		mustContain(t, "output", out, "adds a deployment for github.com/Acme-Org/acme2")
	})
	t.Run("files that are not deployments, and other paths, are not mentioned", func(t *testing.T) {
		s := noticeSandbox(t, map[string]string{
			"rdk/deployments/.DS_Store":                  "x",
			"rdk/deployments/github.com/someone/x.yaml~": "x",
			"rdk/deployments/github.com/a b/x.yaml":      "x",
			"rdk/dev.yaml":                               "x",
			"deployments/github.com/someone/acme.yaml":   "x",
		})
		code, out := s.run("deployment-notice.sh")
		if code != 0 || strings.Contains(out, "::notice::") {
			t.Errorf("exit %d\n%s", code, out)
		}
	})
	t.Run("many files are capped", func(t *testing.T) {
		ch := map[string]string{}
		for i := 0; i < 27; i++ {
			ch[fmt.Sprintf("rdk/deployments/github.com/someone/r%02d.yaml", i)] = "github: {}\n"
		}
		s := noticeSandbox(t, ch)
		code, out := s.run("deployment-notice.sh")
		if code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if n := strings.Count(out, "::notice::"); n != 21 {
			t.Errorf("%d notices, want 20 and one for the rest:\n%s", n, out)
		}
		mustContain(t, "output", out, "7 more", "r00", "r19")
		mustNotContain(t, "output", out, "r20", "r26")
	})
	t.Run("a push, or any other event, prints nothing", func(t *testing.T) {
		for _, ev := range []string{"push", "workflow_dispatch", ""} {
			s := noticeSandbox(t, map[string]string{other: "github: {}\n"})
			s.set("GITHUB_EVENT_NAME=" + ev)
			code, out := s.run("deployment-notice.sh")
			if code != 0 || out != "" {
				t.Errorf("event %q: exit %d\n%s", ev, code, out)
			}
		}
	})
	t.Run("a checkout with no history says so and does not fail", func(t *testing.T) {
		s := noticeSandbox(t, map[string]string{other: "github: {}\n"})
		shallow := t.TempDir()
		cmd := exec.Command("git", "clone", "-q", "--depth", "1", "file://"+s.repo, shallow)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("clone: %v\n%s", err, out)
		}
		// The pipeline's files are in the clone; run its own copy.
		s.repo = shallow
		code, out := s.run("deployment-notice.sh")
		if code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		mustContain(t, "output", out, "::notice::", "no history", "fetch-depth")
	})
	t.Run("a repository name that cannot be a path fails closed", func(t *testing.T) {
		s := noticeSandbox(t, map[string]string{other: "github: {}\n"})
		s.set("GITHUB_REPOSITORY=acme/../x")
		code, out := s.run("deployment-notice.sh")
		if code == 0 {
			t.Fatal("accepted")
		}
		mustContain(t, "output", out, "::error::GITHUB_REPOSITORY is not an owner/name")
	})
}
