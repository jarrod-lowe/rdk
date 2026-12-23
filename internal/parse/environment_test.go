package parse

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

const goodEnv = `kind: environment
name: stage
description: Pre-production
type: stage
account: "123456789012"
region: ap-southeast-2
`

func envWith(t *testing.T, mutate func(string) string) error {
	t.Helper()
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "stage.yaml": mutate(goodEnv)}), "rdk")
	return err
}

func TestEnvironmentParses(t *testing.T) {
	defs, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "stage.yaml": goodEnv}), "rdk")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range defs {
		if d.Kind == "environment" {
			if d.Name != "stage" || d.Attrs["account"] != "123456789012" || d.Attrs["type"] != "stage" || d.Attrs["region"] != "ap-southeast-2" {
				t.Fatalf("attrs = %+v", d)
			}
			return
		}
	}
	t.Fatal("no environment definition parsed")
}

func TestEnvironmentFieldRules(t *testing.T) {
	tests := []struct {
		name string
		from string
		to   string
		code string
		in   string // substring of the error
	}{
		{"type unknown", "type: stage", "type: staging", diag.CodeFieldNotInChoices, "development, stage, production"},
		{"name too long", "name: stage", "name: abcdefghi", diag.CodeStringTooLong, "limit is 8"},
		{"name not identifier", "name: stage", "name: Stage", diag.CodeFieldNotIdentifier, "Stage"},
		{"account wrong length", `account: "123456789012"`, `account: "12345"`, diag.CodeFieldBadFormat, "12 digits"},
		{"account letters", `account: "123456789012"`, `account: "12345678901a"`, diag.CodeFieldBadFormat, "12 digits"},
		{"region bad", "region: ap-southeast-2", "region: Sydney", diag.CodeFieldBadFormat, "region"},
		{"region without number", "region: ap-southeast-2", "region: ap-southeast", diag.CodeFieldBadFormat, "region"},
		{"region gov ok", "region: ap-southeast-2", "region: us-gov-west-1", "", ""},
		{"account number", `account: "123456789012"`, "account: 210987654321", diag.CodeNumberNotString, `account: "210987654321"`},
		{"account number short", `account: "123456789012"`, "account: 12345", diag.CodeNumberNotString, "leading zeros"},
		// Octal digits only: YAML reads this as an octal number, so the
		// leading zero is already lost by the time rdk sees it.
		{"account octal looking", `account: "123456789012"`, "account: 012345670123", diag.CodeNumberNotString, "leading zeros"},
		// Contains 8 and 9, so YAML does not read it as a number and it
		// arrives as the string it was meant to be.
		{"account leading zero not octal", `account: "123456789012"`, "account: 012345678901", "", ""},
		{"reviewer number", `region: ap-southeast-2`, "region: ap-southeast-2\nreviewers: [12345]", diag.CodeNumberNotString, "quotes"},
		{"reviewer repeated", `region: ap-southeast-2`, "region: ap-southeast-2\nreviewers: [alice, bob, alice]", diag.CodeListDuplicate, "alice"},
		{"reviewer repeated in another case", `region: ap-southeast-2`, "region: ap-southeast-2\nreviewers: [Alice, bob, alice]", diag.CodeListDuplicate, "already given as reviewers[0]"},
		{"team repeated in another case", `region: ap-southeast-2`, "region: ap-southeast-2\nreviewers: [Acme/Platform, acme/platform]", diag.CodeListDuplicate, "acme/platform"},
		{"too many reviewers", `region: ap-southeast-2`, "region: ap-southeast-2\nreviewers: [a, b, c, d, e, f, g]", diag.CodeListTooLong, "limit is 6"},
		{"six reviewers", `region: ap-southeast-2`, "region: ap-southeast-2\nreviewers: [a, b, c, d, e, f]", "", ""},
		{"missing description", "description: Pre-production\n", "", diag.CodeMissingField, "description"},
		{"connections", "region:", "connections:\n  x: [{}]\nregion:", diag.CodeConnectionsNotAccepted, "does not accept connections"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := envWith(t, func(s string) string { return strings.Replace(s, tt.from, tt.to, 1) })
			if tt.code == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			d := diagOf(t, err)
			if d.Code != tt.code || !strings.Contains(d.Error()+" "+d.Hint, tt.in) {
				t.Fatalf("got %s: %v; want code %s containing %q", d.Code, err, tt.code, tt.in)
			}
		})
	}
}

func TestEnvironmentSharesTheNameSpaceWithResources(t *testing.T) {
	bucket := "kind: s3-bucket\nname: stage\ndescription: x\n"
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "stage.yaml": goodEnv, "bucket.yaml": bucket}), "rdk")
	if d := diagOf(t, err); d.Code != diag.CodeDuplicateName {
		t.Fatalf("code = %s, want duplicate-name: %v", d.Code, err)
	}
}

// withName adds the "name" field validateFake's preamble always writes.
func withName(f schema.Field) []schema.Field {
	return []schema.Field{{Name: "name", Type: schema.IdentifierType, Required: true, Description: "d", Example: "n"}, f}
}

func patternField() schema.Field {
	return schema.Field{Name: "x", Type: schema.StringType, Required: true, Description: "d", Example: `"123"`,
		Pattern: `^[0-9]{3}$`, PatternHint: "exactly three digits"}
}

func TestPatternField(t *testing.T) {
	f := withName(patternField())
	if _, err := validateFake(t, f, "x: \"123\"\n"); err != nil {
		t.Fatal(err)
	}
	_, err := validateFake(t, f, "x: \"12\"\n")
	d := diagOf(t, err)
	if d.Code != diag.CodeFieldBadFormat || !strings.Contains(d.Error(), "exactly three digits") || d.Field != "x" {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(d.Hint, "123") {
		t.Errorf("hint %q lacks the example", d.Hint)
	}
}

func TestPatternThatDoesNotCompileIsInternal(t *testing.T) {
	f := patternField()
	f.Pattern = "("
	_, err := validateFake(t, withName(f), "x: \"1\"\n")
	if d := diagOf(t, err); d.Code != diag.CodeInternal {
		t.Fatalf("code = %s", d.Code)
	}
}

func TestRejectNumber(t *testing.T) {
	f := patternField()
	f.RejectNumber = true
	// A whole number: the hint quotes what the author wrote, not the example.
	_, err := validateFake(t, withName(f), "x: 456\n")
	d := diagOf(t, err)
	if d.Code != diag.CodeNumberNotString || !strings.Contains(d.Hint, `x: "456"`) || strings.Contains(d.Hint, `"123"`) || !strings.Contains(d.Hint, "leading zeros") {
		t.Errorf("whole number: err = %v, hint = %q", err, d.Hint)
	}
	// (Hex and octal arrive as whole numbers already converted, so the hint
	// shows the converted value and tells the author to re-type it.)
	// Not a whole number: nothing of the author's text survives, so the hint
	// can only show the example.
	for _, body := range []string{"x: 12.5\n", "x: .inf\n"} {
		_, err := validateFake(t, withName(f), body)
		d := diagOf(t, err)
		if d.Code != diag.CodeNumberNotString || !strings.Contains(d.Hint, `e.g. x: "123"`) {
			t.Errorf("%q: err = %v, hint = %q", body, err, d.Hint)
		}
	}
	if _, err := validateFake(t, withName(f), "x: \"123\"\n"); err != nil {
		t.Fatal(err)
	}
	// Without the flag a number is the ordinary type mismatch.
	g := patternField()
	_, err = validateFake(t, withName(g), "x: 123\n")
	if d := diagOf(t, err); d.Code != diag.CodeFieldNotString {
		t.Fatalf("code = %s", d.Code)
	}
}

func TestEmptyValueOnAPatternFieldIsEmptyFieldNotBadFormat(t *testing.T) {
	_, err := validateFake(t, withName(patternField()), "x: \"\"\n")
	if d := diagOf(t, err); d.Code != diag.CodeEmptyField {
		t.Fatalf("code = %s: %v", d.Code, err)
	}
}

func TestDuplicateNameSaysNameNotResourceName(t *testing.T) {
	bucket := "kind: s3-bucket\nname: stage\ndescription: x\n"
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "stage.yaml": goodEnv, "bucket.yaml": bucket}), "rdk")
	d := diagOf(t, err)
	if !strings.Contains(d.Error(), "duplicate name") || strings.Contains(d.Error()+d.Hint, "resource name") || !strings.Contains(d.Hint, "names must be unique") {
		t.Fatalf("err = %v, hint = %q", err, d.Hint)
	}
}
