package lambda

import (
	"io/fs"
	"regexp"
	"slices"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/schema"
)

func moduleFile(t *testing.T, name string) string {
	t.Helper()
	b, err := fs.ReadFile(New().ModuleFS(), name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Who a function is: what the policy of a key inside a module must name, and what a
// module needs to attach a policy itself.
func TestTheFunctionsRoleIsPublished(t *testing.T) {
	want := []string{"function_arn", "function_name", "log_group_name", "role_arn", "role_name"}
	if got := New().Outputs(nil); !slices.Equal(got, want) {
		t.Errorf("Outputs = %v, want %v", got, want)
	}
	outputs := moduleFile(t, "outputs.tf")
	for output, value := range map[string]string{"role_arn": "aws_iam_role.this.arn", "role_name": "aws_iam_role.this.name"} {
		if !regexp.MustCompile(`output "` + output + `" \{\n\s+value\s+= ` + regexp.QuoteMeta(value) + `\n`).MatchString(outputs) {
			t.Errorf("%s is not %s: a module that waits for more than the role can be a cycle", output, value)
		}
	}
}

// The profile poll and the setting access were planned, and dropped: a module's own
// `access` says both.
func TestNothingOfTheOfferIsPlanned(t *testing.T) {
	for _, f := range New().Offer().Settings {
		if f.Planned || len(f.PlannedChoices) > 0 || f.Type == schema.MapType {
			t.Errorf("%+v", f)
		}
	}
}

// The function must wait for what its connections give it, and so must whoever takes
// its ARN, as an event source mapping does.
func TestTheFunctionWaitsForItsAccess(t *testing.T) {
	main := moduleFile(t, "main.tf")
	if !regexp.MustCompile(`(?s)resource "aws_lambda_function" "this" \{.*depends_on = \[[^\]]*aws_iam_role_policy\.access,`).MatchString(main) {
		t.Error("the function does not wait for aws_iam_role_policy.access")
	}
}

// Each policy of a module's `access` is attached as rdk wrote it.
func TestTheFunctionGetsThePoliciesOfAccess(t *testing.T) {
	want := `(?s)resource "aws_iam_role_policy" "access" \{\n\s+for_each = var\.access_policies\n\s+name\s+= "access-\$\{each\.key\}"\n\s+role\s+= aws_iam_role\.this\.name\n\s+policy\s+= each\.value\n\}`
	if !regexp.MustCompile(want).MatchString(moduleFile(t, "main.tf")) {
		t.Error("aws_iam_role_policy.access does not have var.access_policies")
	}
}
