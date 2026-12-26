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
account: workloads-dev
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
			if d.Name != "stage" || d.Attrs["account"] != "workloads-dev" || d.Attrs["type"] != "stage" {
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
		{"type unknown", "type: stage", "type: staging", diag.CodeFieldNotInChoices, "dev, stage, prod"},
		{"type of before v0.3", "type: stage", "type: production", diag.CodeFieldNotInChoices, "dev, stage, prod"},
		{"name too long", "name: stage", "name: abcdefghi", diag.CodeStringTooLong, "limit is 8"},
		{"name not identifier", "name: stage", "name: Stage", diag.CodeFieldNotIdentifier, "Stage"},
		{"account upper case", "account: workloads-dev", "account: Workloads", diag.CodeFieldNotIdentifier, "Workloads"},
		{"account underscore", "account: workloads-dev", "account: workloads_dev", diag.CodeFieldNotIdentifier, "workloads_dev"},
		{"account ends in a dash", "account: workloads-dev", "account: workloads-", diag.CodeFieldNotIdentifier, "workloads-"},
		{"account digits only", "account: workloads-dev", `account: "12345"`, diag.CodeFieldNotIdentifier, "12345"},
		{"account a name of digits and letters", "account: workloads-dev", "account: w123456789012", "", ""},
		{"account blank", "account: workloads-dev", `account: ""`, diag.CodeFieldNotIdentifier, "account"},
		{"missing description", "description: Pre-production\n", "", diag.CodeMissingField, "description"},
		{"connections", "account:", "connections:\n  x: [{}]\naccount:", diag.CodeConnectionsNotAccepted, "does not accept connections"},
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

// A reader who copied an example would make production an environment that needs no
// approval.
func TestAnUnknownTypeSuggestsNoOther(t *testing.T) {
	env := "kind: environment\nname: prod\ndescription: d\ntype: production\naccount: a\n"
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "prod.yaml": env}), "rdk")
	if d := diagOf(t, err); d.Code != diag.CodeFieldNotInChoices || d.Hint != "" || !strings.Contains(d.Summary, "dev, stage, prod") {
		t.Errorf("%+v", d)
	}
}
