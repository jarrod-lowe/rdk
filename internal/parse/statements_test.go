package parse

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/perm"
)

const jobsYAML = "kind: terraform\nname: jobs\ndescription: d\n"

func jobs(t *testing.T, rest string) (Definition, error) {
	t.Helper()
	return parseFile(memWith(t, map[string]string{"jobs.yaml": jobsYAML + rest}), "rdk", "jobs.yaml", kind.Lookup)
}

func TestPermissionsKeepTheirText(t *testing.T) {
	def, err := jobs(t, `permissions:
  - Effect: Allow
    Action: sqs:SendMessage
    Resource: arn:aws:sqs:*:*:${prefix}-*
    Condition: { StringEquals: { "aws:PrincipalAccount": 012345678901 } }
`)
	if err != nil {
		t.Fatal(err)
	}
	s, ok := def.Attrs["permissions"].([]perm.Statement)
	if !ok || len(s) != 1 || s[0].Condition[0].Keys[0].Values[0] != "012345678901" || s[0].Resources[0] != "arn:aws:sqs:*:*:${prefix}-*" {
		t.Errorf("the statements are %#v", def.Attrs["permissions"])
	}
}

// Every mistake of a definition is told at once, and a warning reaches the caller.
func TestPermissionsProblems(t *testing.T) {
	_, err := jobs(t, "permissions:\n  - {Effect: Deny, Action: \"iam:*\", Resource: x}\n  - {}\n")
	var codes []string
	for _, e := range err.(interface{ Unwrap() []error }).Unwrap() {
		var d *diag.Error
		if !errors.As(e, &d) || d.File != "jobs.yaml" || !strings.HasPrefix(d.Field, "permissions[") {
			t.Fatalf("not a diagnostic with its place: %v", e)
		}
		codes = append(codes, d.Code)
	}
	if len(codes) != 6 || !slices.Contains(codes, diag.CodePermissionRefused) || !slices.Contains(codes, diag.CodePermissionBadResource) {
		t.Errorf("codes = %v", codes)
	}

	store := memWith(t, map[string]string{"config.yaml": "kind: config\nname: acme\n",
		"jobs.yaml": jobsYAML + "permissions:\n  - {Effect: Allow, Action: \"sns:*\", Resource: \"arn:aws:sqs:*:*:x\"}\n"})
	_, warnings, err := Dir(store, "rdk")
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 1 || warnings[0].Code != diag.CodePermissionServiceMismatch || warnings[0].File != "jobs.yaml" {
		t.Errorf("warnings = %+v", warnings)
	}
}

// What is wrong with the rest of the file is told first, as before.
func TestPermissionsDoNotHideAnotherError(t *testing.T) {
	_, err := jobs(t, "inputs: 3\npermissions: 3\n")
	var d *diag.Error
	if !errors.As(err, &d) || d.Code != diag.CodeFieldNotObject {
		t.Errorf("got %v", err)
	}
}

func TestYAMLThatNeedsQuotes(t *testing.T) {
	for _, rest := range []string{
		"permissions:\n  - Effect: Allow\n    Action: sqs:*\n    Resource: *\n",
		"permissions:\n  - Effect: Allow\n    Action: [*]\n    Resource: x\n",
		"permissions:\n  - Effect: Allow\n    Action: sqs:*\n    Resource: [arn:aws:sqs:*:*:${prefix}-*]\n",
		"permissions:\n  - {Effect: Allow, Action: sqs:*, Resource: arn:aws:sqs:*:*:${prefix}-*}\n",
	} {
		_, err := jobs(t, rest)
		if err == nil || !strings.Contains(errorText(err), "in quotes") {
			t.Errorf("%s\ngives %v", rest, errorText(err))
		}
	}
	_, err := jobs(t, "inputs: [\n")
	if strings.Contains(errorText(err), "in quotes") {
		t.Errorf("an unrelated mistake gets the hint: %s", errorText(err))
	}
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	var d *diag.Error
	text := err.Error()
	if errors.As(err, &d) {
		text += " " + d.Summary + " " + d.Hint
	}
	return text
}
