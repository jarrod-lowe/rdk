package bootstrap

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// rule makes the fake aws answer any call whose arguments contain match.
type rule struct {
	match, out, err string
	rc              int
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// runScript runs account 111111111111's bootstrap.sh with a fake aws first on
// PATH. The first rule that matches a call answers it; with none, the call
// succeeds and prints nothing. It returns the exit status, stderr, and every
// call aws received, one per line.
func runScript(t *testing.T, rules ...rule) (code int, stderr, calls string) {
	t.Helper()
	dir := writeAccount(t, "111111111111")
	bin := t.TempDir()
	log := filepath.Join(t.TempDir(), "calls")
	var fake strings.Builder
	fake.WriteString("#!/bin/sh\necho \"$*\" >> \"$AWS_CALLS\"\ncase \"$*\" in\n")
	rules = append(rules, rule{match: "sts get-caller-identity", out: "111111111111"},
		rule{match: "Stacks[0].Parameters[?ParameterKey=='RepositoryId']", out: "1508062318"})
	for _, r := range rules {
		fmt.Fprintf(&fake, "*%s*) ", shq(r.match))
		if r.out != "" {
			fmt.Fprintf(&fake, "printf '%%s\\n' %s; ", shq(r.out))
		}
		if r.err != "" {
			fmt.Fprintf(&fake, "printf '%%s\\n' %s >&2; ", shq(r.err))
		}
		fmt.Fprintf(&fake, "exit %d ;;\n", r.rc)
	}
	fake.WriteString("esac\nexit 0\n")
	if err := os.WriteFile(filepath.Join(bin, "aws"), []byte(fake.String()), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", filepath.Join(dir, "bootstrap.sh"))
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "AWS_CALLS="+log)
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(log)
	return code, stderrBuf.String(), string(b)
}

const (
	statusCall = "describe-stacks --region ap-southeast-2 --stack-name rdk-terraform-state --query Stacks[0].StackStatus"
	outputCall = "Outputs"
	tagCall    = "get-bucket-tagging"
	missing    = "An error occurred (ValidationError) when calling the DescribeStacks operation: Stack with id rdk-terraform-state does not exist"
)

func TestScriptFailsLoudly(t *testing.T) {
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
		}, "failed to create; delete it (aws cloudformation delete-stack --region ap-southeast-2 --stack-name rdk-terraform-state) and run again", "", false},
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
			if !tc.deployed && strings.Contains(calls, "cloudformation deploy") {
				t.Errorf("deployed after a failure:\n%s", calls)
			}
		})
	}
}

func TestScriptCarriesOn(t *testing.T) {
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
			code, stderr, calls := runScript(t, tc.rules...)
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, stderr)
			}
			deployed := strings.Contains(calls, "--template-file account.yaml")
			if deployed != (tc.wantParams != "") || (deployed && !strings.Contains(calls, "file://parameters/"+tc.wantParams+".json")) {
				t.Errorf("want account parameters %q; calls:\n%s", tc.wantParams, calls)
			}
			if !strings.Contains(calls, "--template-file roles.yaml") {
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
		if !strings.Contains(calls, "--template-file roles.yaml") {
			t.Errorf("roles stack not deployed:\n%s", calls)
		}
	})
	t.Run("missing stack is created without a lookup", func(t *testing.T) {
		code, stderr, calls := runScript(t,
			rule{match: rolesStatus, err: "An error occurred (ValidationError) when calling the DescribeStacks operation: Stack with id acme-dev-rdk-bootstrap does not exist", rc: 254},
			rule{match: statusCall, out: "CREATE_COMPLETE"}, rule{match: tagCall, out: "standard@1"}, rule{match: outputCall, out: "None"})
		if code != 0 || !strings.Contains(calls, "--template-file roles.yaml") || strings.Contains(calls, "acme-dev-rdk-bootstrap --query Stacks[0].Parameters") {
			t.Errorf("exit %d:\n%s\n%s", code, stderr, calls)
		}
	})
	for name, deployed := range map[string]string{"different repository": "999", "no parameter": "None"} {
		t.Run(name+" refuses", func(t *testing.T) {
			code, stderr, calls := runScript(t, append([]rule{{match: rolesRepo, out: deployed}}, ok...)...)
			if code == 0 {
				t.Fatalf("the script succeeded:\n%s", calls)
			}
			want := "acme-dev-rdk-bootstrap in ap-southeast-2 is deployed for the repository with id " + deployed + ", not Acme-Org/acme (id 1508062318): another repository with project acme may use this account (project names must be unique within an account; they share state paths) - if you are sure this stack is for Acme-Org/acme, update it deliberately (see README: With the CloudFormation console / With the AWS CLI)"
			if deployed == "None" {
				want = "acme-dev-rdk-bootstrap in ap-southeast-2 has no RepositoryId parameter, so it is not known to be for Acme-Org/acme (id 1508062318)"
			}
			if !strings.Contains(stderr, want) {
				t.Errorf("stderr lacks %q:\n%s", want, stderr)
			}
			if strings.Contains(calls, "--template-file roles.yaml") {
				t.Errorf("deployed the roles stack:\n%s", calls)
			}
		})
	}
	t.Run("lookup failure dies", func(t *testing.T) {
		code, stderr, calls := runScript(t, append([]rule{{match: rolesRepo, err: "Throttling: rate exceeded", rc: 254}}, ok...)...)
		if code == 0 || !strings.Contains(stderr, "cannot read the RepositoryId parameter of stack acme-dev-rdk-bootstrap in ap-southeast-2") || strings.Contains(calls, "--template-file roles.yaml") {
			t.Errorf("exit %d:\n%s\n%s", code, stderr, calls)
		}
	})
}
