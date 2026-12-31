package bootstrap

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// rule makes the fake aws answer any call whose arguments contain match.
type rule struct {
	match, out, err string
	rc              int
	do              string // shell that runs first; $DIR is the script's directory
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// fakeDeployment is a deployment JSON file to put under
// rdk-managed/deployments/<rel>.json.
type fakeDeployment struct{ rel, json string }

// docFor is the deployment JSON that internal/deployment generates for spec,
// as a generic document a test can spoil one value of (that package imports
// this one, so it cannot be used here; the root package's test runs the
// script against the real generated file).
func docFor(spec Spec) map[string]any {
	envs := map[string]any{}
	accounts := map[string]any{}
	stacks := map[string]any{}
	for _, e := range spec.Environments {
		accounts[e.AccountName] = e.Account
		envs[e.Name] = map[string]any{
			"account": e.Account, "account_name": e.AccountName, "region": e.Region,
			"plan_role_arn":    "arn:aws:iam::" + e.Account + ":role/" + e.PlanRole,
			"apply_role_arn":   "arn:aws:iam::" + e.Account + ":role/" + e.ApplyRole,
			"stack_parameters": stringMap(RolesParametersMap(spec, e)),
			"state_bucket":     StateBucketName(spec.StatePrefix, e.Account, e.Region),
			"reviewers":        []any{},
			"alarm_topic":      e.AlarmTopic,
		}
		byName, _ := stacks[e.AccountName].(map[string]any)
		if byName == nil {
			byName = map[string]any{}
			stacks[e.AccountName] = byName
		}
		byName[e.Region] = map[string]any{
			"with_oidc_provider":    stringMap(AccountParametersMap(spec, true)),
			"without_oidc_provider": stringMap(AccountParametersMap(spec, false)),
		}
	}
	return map[string]any{
		"account_stacks": stacks, "accounts": accounts, "environments": envs,
		"owner_id": spec.RepositoryOwnerID, "repository": spec.Repository, "repository_id": spec.RepositoryID,
		"state_prefix": spec.StatePrefix, "state_profile": "standard@1",
	}
}

func stringMap(m map[string]string) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

// sub digs into a generic document: sub(doc, "environments", "dev").
func sub(doc map[string]any, path ...string) map[string]any {
	for _, k := range path {
		doc = doc[k].(map[string]any)
	}
	return doc
}

func jsonOf(t *testing.T, doc map[string]any) string {
	t.Helper()
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// theDeployment is the sample's own deployment, committed where the script
// looks.
func theDeployment(t *testing.T, mutate func(map[string]any)) fakeDeployment {
	t.Helper()
	doc := docFor(sample())
	if mutate != nil {
		mutate(doc)
	}
	return fakeDeployment{"github.com/Acme-Org/acme", jsonOf(t, doc)}
}

// aCopy is a second repository's deployment of the same definitions, as
// someone running their own copy would have: other ids, owner and numbers for
// the same account names.
func aCopy(t *testing.T) fakeDeployment {
	t.Helper()
	spec := sample()
	spec.Repository, spec.RepositoryID, spec.RepositoryOwnerID = "someone/acme", "777", "888"
	spec.Environments = slices.Clone(spec.Environments)
	for i := range spec.Environments {
		spec.Environments[i].Region, spec.Environments[i].AlarmTopic = "eu-west-1", ""
		if spec.Environments[i].AccountName == "workloads-dev" {
			spec.Environments[i].Account = "333333333333"
		} else {
			spec.Environments[i].Account = "444444444444"
		}
	}
	return fakeDeployment{"github.com/someone/acme", jsonOf(t, docFor(spec))}
}

// result is what running bootstrap.sh did.
type result struct {
	code           int
	stdout, stderr string
	calls          string            // every aws call, one per line
	params         map[string]string // each parameters file aws was given, by base name
	modes          string            // ls -l of each, and of the directory they were in
	paramDirs      []string
}

type options struct {
	account     string // the directory to run, default workloads-dev
	args        []string
	deployments []fakeDeployment // default: the sample's own
	noDeploys   bool
	caller      string // what sts returns, default the account's number
	permissions perm.Policy
	kinds       map[string]map[string]string // what has each name; nil is a pool for all
	answers     string                       // typed at a terminal; "" is no terminal
	spoil       func(dir string) error       // changes the files before the run
	dns         map[string]string            // what dig answers, by "<name> <type>"; nil is no dig
}

// runScript runs account workloads-dev's bootstrap.sh with a fake aws first on
// PATH, against the sample's own deployment. The first rule that matches a
// call answers it; with none, the call succeeds and prints nothing. It returns
// the exit status, stderr, and every call aws received, one per line.
func runScript(t *testing.T, rules ...rule) (code int, stderr, calls string) {
	t.Helper()
	r := runWith(t, options{}, rules...)
	return r.code, r.stderr, r.calls
}

func runWith(t *testing.T, o options, rules ...rule) result {
	t.Helper()
	if o.account == "" {
		o.account = "workloads-dev"
	}
	if o.caller == "" {
		o.caller = map[string]string{"workloads-dev": "111111111111", "workloads-prod": "222222222222"}[o.account]
	}
	if o.deployments == nil && !o.noDeploys {
		o.deployments = []fakeDeployment{theDeployment(t, nil)}
	}
	spec := sample()
	spec.Permissions, spec.NameKinds = o.permissions, o.kinds
	if o.kinds == nil {
		pools := map[string]string{"n": "user-pool", "nn": "user-pool"} // as putZones has them
		spec.NameKinds = map[string]map[string]string{"main": pools, "far": pools}
	}
	dir := writeAccountOf(t, spec, o.account, o.deployments...)
	if o.spoil != nil {
		if err := o.spoil(dir); err != nil {
			t.Fatal(err)
		}
	}
	bin := t.TempDir()
	work := t.TempDir()
	log := filepath.Join(work, "calls")
	modes := filepath.Join(work, "modes")
	dirs := filepath.Join(work, "dirs")
	kept := filepath.Join(work, "params")
	if err := os.Mkdir(kept, 0o755); err != nil {
		t.Fatal(err)
	}
	var fake strings.Builder
	// A parameters file is read while aws runs, as the real CLI does: the
	// fake keeps a copy, and its mode and its directory's, for the test.
	fake.WriteString(`#!/bin/sh
echo "$*" >> "$AWS_CALLS"
# option NAME ARGUMENTS: what follows the name.
option() {
  name=$1
  while [ $# -gt 1 ]; do
    shift
    [ "$1" != "$name" ] || { printf '%s' "$2"; return; }
  done
}
for a in "$@"; do
  case $a in
    roles.yaml | account.yaml | */roles.yaml | */account.yaml) cat "$a" >> "$AWS_KEPT/$(basename "$a")" ;;
    file://*)
      f=${a#file://}
      dirname "$f" >> "$AWS_DIRS"
      ls -ld "$(dirname "$f")" >> "$AWS_MODES"
      ls -l "$f" >> "$AWS_MODES"
      cp "$f" "$AWS_KEPT/$(basename "$f")"
      ;;
  esac
done
case "$*" in
`)
	rules = append(rules, rule{match: "accessanalyzer validate-policy", out: `{"findings":[]}`},
		rule{match: "sts get-caller-identity", out: o.caller},
		rule{match: "Stacks[0].Parameters[?ParameterKey=='RepositoryId']", out: "1508062318"},
		rule{match: "--query Stacks[0].Parameters --output json", out: "[]"},
		// The bucket keeps the last template that it got, whose version is v and a number and a "+", and CloudFormation holds that in every change
		// set, each of which is ready at once and has the stack's name in its ARN.
		rule{match: "s3api put-object", do: `cat "$(option --body "$@")" > "$AWS_SENT"
printf '{"ETag": "x", "VersionId": "v%s+"}\n' "$(grep -c put-object "$AWS_CALLS")"`},
		rule{match: "cloudformation create-change-set", do: `at=arn:aws:cloudformation:$(option --region "$@"):111111111111 stack=$(option --stack-name "$@")
printf '{"Id": "%s:changeSet/%s/1", "StackId": "%s:stack/%s/1"}\n' "$at" "$stack" "$at" "$stack"`},
		rule{match: "cloudformation describe-change-set", out: `["CREATE_COMPLETE", null]`},
		rule{match: "cloudformation get-template", do: `jq -Rs '{TemplateBody: .}' "$AWS_SENT"`},
		rule{match: "resourcegroupstaggingapi get-resources", out: `{"ResourceTagMappingList":[]}`},
		// Unless a test says otherwise, no stack exists yet. Nor does the topic for alarms that
		// older versions of rdk made.
		rule{match: oldStack, err: missing, rc: 254},
		rule{match: "sns get-topic-attributes", err: noTopic, rc: 255},
		rule{match: "Stacks[0].StackStatus", err: missing, rc: 254})
	fake.WriteString(arms(rules))
	fake.WriteString("esac\nexit 0\n")
	if err := testfile.Write(filepath.Join(bin, "aws"), []byte(fake.String()), 0o755); err != nil {
		t.Fatal(err)
	}
	writeDig(t, bin, o.dns)
	cmd := exec.Command("bash", append([]string{filepath.Join(dir, "bootstrap.sh")}, o.args...)...)
	if o.answers != "" {
		script, err := exec.LookPath("script")
		if err != nil {
			t.Skip("script(1), which gives a terminal, is not installed")
		}
		cmd = exec.Command(script, "-qec", "bash "+filepath.Join(dir, "bootstrap.sh")+" "+strings.Join(o.args, " "), "/dev/null")
		cmd.Stdin = strings.NewReader(o.answers)
	}
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"AWS_CALLS="+log, "AWS_MODES="+modes, "AWS_DIRS="+dirs, "AWS_KEPT="+kept, "AWS_SENT="+filepath.Join(work, "sent"), "DIR="+dir)
	var stderrBuf, stdoutBuf bytes.Buffer
	cmd.Stderr, cmd.Stdout = &stderrBuf, &stdoutBuf
	res := result{params: map[string]string{}}
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		res.code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	res.stdout, res.stderr = stdoutBuf.String(), stderrBuf.String()
	b, _ := os.ReadFile(log)
	res.calls = string(b)
	b, _ = os.ReadFile(modes)
	res.modes = string(b)
	b, _ = os.ReadFile(dirs)
	res.paramDirs = strings.Fields(string(b))
	entries, _ := os.ReadDir(kept)
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(kept, e.Name()))
		res.params[e.Name()] = string(b)
	}
	return res
}

// arms is the rules as the arms of a shell's case.
func arms(rules []rule) string {
	var fake strings.Builder
	for _, r := range rules {
		fmt.Fprintf(&fake, "*%s*) ", shq(r.match))
		if r.do != "" {
			fake.WriteString(r.do + "; ")
		}
		if r.out != "" {
			fmt.Fprintf(&fake, "printf '%%s\\n' %s; ", shq(r.out))
		}
		if r.err != "" {
			fmt.Fprintf(&fake, "printf '%%s\\n' %s >&2; ", shq(r.err))
		}
		fmt.Fprintf(&fake, "exit %d ;;\n", r.rc)
	}
	return fake.String()
}

// writeDig writes a fake dig into bin that knows these answers, one value a line, and says
// NXDOMAIN to the rest. An answer that is a status, such as SERVFAIL, is given as that. With
// none, there is one that fails, so that a test never asks the internet.
func writeDig(t *testing.T, bin string, dns map[string]string) {
	t.Helper()
	fake := "#!/bin/sh\n# dig ... NAME. TYPE\nfor a in \"$@\"; do name=${type:-}; type=$a; done\ncase \"$name $type\" in\n"
	for _, q := range slices.Sorted(maps.Keys(dns)) {
		name, kind, _ := strings.Cut(q, " ")
		status, lines := "NOERROR", ""
		if regexp.MustCompile("^[A-Z]+$").MatchString(dns[q]) {
			status = dns[q]
		} else {
			for _, v := range strings.Fields(dns[q]) {
				lines += name + ".\t300\tIN\t" + kind + "\t" + v + "\n"
			}
		}
		fake += shq(name+". "+kind) + ") printf '%s\\n' " + shq(";; Got answer:\n;; ->>HEADER<<- opcode: QUERY, status: "+status+", id: 1\n"+lines) + " ;;\n"
	}
	fake += "*) echo ';; ->>HEADER<<- opcode: QUERY, status: NXDOMAIN, id: 1' ;;\nesac\n"
	if dns == nil {
		fake = "#!/bin/sh\necho ';; connection timed out; no servers could be reached'\nexit 9\n"
	}
	if err := testfile.Write(filepath.Join(bin, "dig"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
}

// How the calls begin that change a stack: the account's with one call, and a roles stack by a
// change set.
const (
	accountDeploy = "cloudformation deploy"
	rolesDeploy   = "cloudformation execute-change-set"
)

// deployed is how many stacks were deployed.
func deployed(calls string) int {
	return strings.Count(calls, accountDeploy) + strings.Count(calls, rolesDeploy)
}

// somethingChanged says whether a call changes anything in the account.
func somethingChanged(calls string) bool {
	return deployed(calls) > 0 || strings.Contains(calls, "s3api put-object") || strings.Contains(calls, "create-change-set") || strings.Contains(calls, "termination-protection")
}

const (
	statusCall = "describe-stacks --region ap-southeast-2 --stack-name rdk-terraform-state --query Stacks[0].StackStatus"
	outputCall = "Outputs"
	tagCall    = "get-bucket-tagging"
	noTopic    = "An error occurred (NotFound) when calling the GetTopicAttributes operation: Topic does not exist"
	missing    = "An error occurred (ValidationError) when calling the DescribeStacks operation: Stack with id rdk-terraform-state does not exist"
)

func TestScriptFailsLoudly(t *testing.T) {
	t.Parallel()
	deny := "An error occurred (AccessDenied) when calling the operation: not allowed"
	for _, tc := range []struct {
		name     string
		rules    []rule
		wantErr  string // text stderr must contain
		notErr   string // text stderr must not contain
		deployed bool   // whether the account stack may be deployed
	}{
		{"oidc listing fails", []rule{
			{match: statusCall, err: missing, rc: 254},
			{match: "list-open-id-connect-providers", err: deny, rc: 254},
		}, "AccessDenied", "", false},
		{"stack outputs unreadable", []rule{
			{match: statusCall, out: "CREATE_COMPLETE"},
			{match: tagCall, out: "standard@1"},
			{match: outputCall, err: "Throttling: rate exceeded", rc: 254},
		}, "Throttling", "", false},
		{"stack failed to create", []rule{
			{match: statusCall, out: "ROLLBACK_COMPLETE"},
		}, "failed to create. Its events say why (aws cloudformation describe-stack-events --region ap-southeast-2 --stack-name rdk-terraform-state)", "", false},
		{"stack update rollback failed", []rule{
			{match: statusCall, out: "UPDATE_ROLLBACK_FAILED"},
		}, "UPDATE_ROLLBACK_FAILED", "", false},
		{"stack busy", []rule{
			{match: statusCall, out: "UPDATE_IN_PROGRESS"},
		}, "UPDATE_IN_PROGRESS", "", false},
		{"stack unreadable", []rule{
			{match: statusCall, err: deny, rc: 254},
		}, "AccessDenied", "", false},
		{"no tag set", []rule{
			{match: statusCall, out: "CREATE_COMPLETE"},
			{match: tagCall, err: "An error occurred (NoSuchTagSet) when calling the GetBucketTagging operation: The TagSet does not exist", rc: 254},
		}, "restore the tag", "", false},
		{"tag set without the profile", []rule{
			{match: statusCall, out: "CREATE_COMPLETE"},
			{match: tagCall, out: "None"},
		}, "restore the tag", "", false},
		{"tags unreadable", []rule{
			{match: statusCall, out: "CREATE_COMPLETE"},
			{match: tagCall, err: deny, rc: 254},
		}, "AccessDenied", "restore the tag", false},
		{"bucket missing", []rule{
			{match: statusCall, out: "CREATE_COMPLETE"},
			{match: tagCall, err: "An error occurred (NoSuchBucket) when calling the GetBucketTagging operation: The specified bucket does not exist", rc: 254},
		}, "NoSuchBucket", "restore the tag", false},
		{"roles stack failed to create", []rule{
			{match: statusCall, out: "CREATE_COMPLETE"},
			{match: tagCall, out: "standard@1"},
			{match: "stack-name acme-dev-rdk-bootstrap --query Stacks[0].StackStatus", out: "ROLLBACK_COMPLETE"},
		}, "acme-dev-rdk-bootstrap in ap-southeast-2 failed to create", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stderr, calls := runScript(t, tc.rules...)
			if code == 0 {
				t.Fatalf("the script succeeded; stderr:\n%s", stderr)
			}
			if !strings.Contains(stderr, tc.wantErr) {
				t.Errorf("stderr lacks %q:\n%s", tc.wantErr, stderr)
			}
			if tc.notErr != "" && strings.Contains(stderr, tc.notErr) {
				t.Errorf("stderr has %q:\n%s", tc.notErr, stderr)
			}
			if !tc.deployed && somethingChanged(calls) {
				t.Errorf("deployed after a failure:\n%s", calls)
			}
		})
	}
}

func TestScriptCarriesOn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		rules      []rule
		wantParams string // the account stack's parameters file, or "" for none
	}{
		{"review in progress is a missing stack", []rule{
			{match: statusCall, out: "REVIEW_IN_PROGRESS"},
		}, "account-ap-southeast-2-oidc"},
		{"missing stack, provider present", []rule{
			{match: statusCall, err: missing, rc: 254},
			{match: "list-open-id-connect-providers", out: "arn:aws:iam::111111111111:oidc-provider/token.actions.githubusercontent.com"},
		}, "account-ap-southeast-2"},
		{"present stack, equal version", []rule{
			{match: statusCall, out: "UPDATE_ROLLBACK_COMPLETE"},
			{match: tagCall, out: "standard@1"},
			{match: outputCall, out: "None"},
		}, "account-ap-southeast-2"},
		{"present stack, newer bucket", []rule{
			{match: statusCall, out: "CREATE_COMPLETE"},
			{match: tagCall, out: "standard@9"},
			{match: outputCall, out: "None"},
		}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := runWith(t, options{}, tc.rules...)
			code, stderr, calls := r.code, r.stderr, r.calls
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, stderr)
			}
			made := strings.Contains(calls, "--template-file account.yaml")
			if made != (tc.wantParams != "") || (made && !strings.Contains(calls, "/"+tc.wantParams+".json")) {
				t.Errorf("want account parameters %q; calls:\n%s", tc.wantParams, calls)
			}
			if _, ok := r.params[tc.wantParams+".json"]; made && !ok {
				t.Errorf("the parameters file %s.json was not there when aws read it: %v", tc.wantParams, r.params)
			}
			if !strings.Contains(calls, rolesDeploy) {
				t.Errorf("roles stacks not deployed:\n%s", calls)
			}
		})
	}
}

const (
	rolesStatus = "stack-name acme-dev-rdk-bootstrap --query Stacks[0].StackStatus"
	rolesRepo   = "stack-name acme-dev-rdk-bootstrap --query Stacks[0].Parameters[?ParameterKey=='RepositoryId']"
)

// An existing roles stack is another repository's when its RepositoryId
// parameter differs; the script must refuse before deploying it.
func TestScriptChecksTheRepositoryOfAnExistingRolesStack(t *testing.T) {
	t.Parallel()
	ok := []rule{
		{match: statusCall, out: "CREATE_COMPLETE"},
		{match: tagCall, out: "standard@1"},
		{match: outputCall, out: "None"},
		{match: rolesStatus, out: "CREATE_COMPLETE"},
	}
	t.Run("same repository deploys", func(t *testing.T) {
		code, stderr, calls := runScript(t, append([]rule{{match: rolesRepo, out: "1508062318"}}, ok...)...)
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, stderr)
		}
		if !strings.Contains(calls, rolesDeploy) {
			t.Errorf("roles stack not deployed:\n%s", calls)
		}
	})
	t.Run("missing stack is created without a lookup", func(t *testing.T) {
		code, stderr, calls := runScript(t,
			rule{match: rolesStatus, err: "An error occurred (ValidationError) when calling the DescribeStacks operation: Stack with id acme-dev-rdk-bootstrap does not exist", rc: 254},
			rule{match: statusCall, out: "CREATE_COMPLETE"}, rule{match: tagCall, out: "standard@1"}, rule{match: outputCall, out: "None"})
		if code != 0 || !strings.Contains(calls, rolesDeploy) || strings.Contains(calls, "acme-dev-rdk-bootstrap --query Stacks[0].Parameters") {
			t.Errorf("exit %d:\n%s\n%s", code, stderr, calls)
		}
	})
	for name, id := range map[string]string{"different repository": "999", "no parameter": "None"} {
		t.Run(name+" refuses", func(t *testing.T) {
			code, stderr, calls := runScript(t, append([]rule{{match: rolesRepo, out: id}}, ok...)...)
			if code == 0 {
				t.Fatalf("the script succeeded:\n%s", calls)
			}
			want := "acme-dev-rdk-bootstrap in ap-southeast-2 is deployed for the repository with id " + id + ", not Acme-Org/acme (id 1508062318): another repository with project acme may use this account (project names must be unique within an account; they share state paths) - if you are sure this stack is for Acme-Org/acme, update it deliberately (see README: With the CloudFormation console / With the AWS CLI)"
			if id == "None" {
				want = "acme-dev-rdk-bootstrap in ap-southeast-2 has no RepositoryId parameter, so it is not known to be for Acme-Org/acme (id 1508062318)"
			}
			if !strings.Contains(stderr, want) {
				t.Errorf("stderr lacks %q:\n%s", want, stderr)
			}
			if strings.Contains(calls, rolesDeploy) {
				t.Errorf("deployed the roles stack:\n%s", calls)
			}
		})
	}
	t.Run("lookup failure dies", func(t *testing.T) {
		code, stderr, calls := runScript(t, append([]rule{{match: rolesRepo, err: "Throttling: rate exceeded", rc: 254}}, ok...)...)
		if code == 0 || !strings.Contains(stderr, "cannot read the RepositoryId parameter of stack acme-dev-rdk-bootstrap in ap-southeast-2") || strings.Contains(calls, rolesDeploy) {
			t.Errorf("exit %d:\n%s\n%s", code, stderr, calls)
		}
	})
}
