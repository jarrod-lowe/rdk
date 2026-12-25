package parse

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func scalarKind() schema.Kind {
	return schema.Kind{Name: "fake", Fields: []schema.Field{
		{Name: "inputs", Type: schema.MapType, Description: "d", Example: "{ size: { value: 5 } }",
			KeyPattern: `^[a-z][a-z0-9_]*$`, KeyPatternHint: "lowercase letters, digits and underscores, starting with a letter",
			Item: &schema.Field{Type: schema.ObjectType, Description: "d", Example: "{ value: 5 }", Fields: []schema.Field{
				{Name: "value", Type: schema.ScalarType, Description: "d", Example: "5"},
			}}},
	}}
}

func validateScalarDoc(t *testing.T, text string) (map[string]any, *diag.Error) {
	t.Helper()
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatal(err)
	}
	attrs, err := validateFields("f.yaml", "fake", scalarKind(), doc)
	if err == nil {
		return attrs, nil
	}
	var de *diag.Error
	if !errors.As(err, &de) {
		t.Fatalf("not a diagnostic: %v", err)
	}
	return nil, de
}

func TestScalarKeepsItsType(t *testing.T) {
	attrs, de := validateScalarDoc(t, `inputs:
  a_b: { value: text }
  b: { value: 5 }
  c: { value: true }
  d: { value: "" }
  e: { value: -3 }
  f: { value: "5" }
  g: { value: "cron(0 14 * * ? *)" }
`)
	if de != nil {
		t.Fatal(de)
	}
	got := map[string]any{}
	for k, v := range attrs["inputs"].(map[string]any) {
		got[k] = v.(map[string]any)["value"]
	}
	want := map[string]any{"a_b": "text", "b": 5, "c": true, "d": "", "e": -3, "f": "5", "g": "cron(0 14 * * ? *)"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("values = %#v, want %#v", got, want)
	}
}

func TestScalarRejectsWhatIsNotOne(t *testing.T) {
	for _, c := range []struct{ value, code, says string }{
		{"null", diag.CodeFieldNotScalar, "null"},
		{"[1]", diag.CodeFieldNotScalar, "list"},
		{"{ a: 1 }", diag.CodeFieldNotScalar, "mapping"},
		{"1.5", diag.CodeFieldNotScalar, "quotes"},
		{"5.0", diag.CodeFieldNotScalar, "quotes"},
		{"18446744073709551615", diag.CodeIntOutOfRange, "too large"},
		{`"${var.x}"`, diag.CodeTemplateSyntax, "template"},
		{`"%{ if true }"`, diag.CodeTemplateSyntax, "template"},
		{`"$${x}"`, diag.CodeTemplateSyntax, "template"},
	} {
		_, de := validateScalarDoc(t, "inputs: { size: { value: "+c.value+" } }\n")
		if de == nil {
			t.Errorf("%s was accepted", c.value)
			continue
		}
		if de.Code != c.code || de.Field != "inputs.size.value" || de.File != "f.yaml" || !strings.Contains(de.Summary+de.Hint, c.says) {
			t.Errorf("%s: %+v, want code %s and %q", c.value, de.Diagnostic, c.code, c.says)
		}
	}
}

func TestMapKeysFollowTheFieldsOwnPattern(t *testing.T) {
	for _, key := range []string{"a-b", "A", "1a", "_a", `"a b"`, `"a\"b"`, `"${x}"`, `"a\n"`, `""`} {
		_, de := validateScalarDoc(t, "inputs: { "+key+": { value: 1 } }\n")
		if de == nil {
			t.Errorf("key %s was accepted", key)
			continue
		}
		if de.Code != diag.CodeFieldBadFormat || !strings.Contains(de.Summary, "lowercase letters, digits and underscores") {
			t.Errorf("key %s: %+v", key, de.Diagnostic)
		}
	}
}

func TestABadKeyPatternIsAnInternalError(t *testing.T) {
	k := scalarKind()
	k.Fields[0].KeyPattern = "("
	_, err := validateFields("f.yaml", "fake", k, map[string]any{"inputs": map[string]any{"a": map[string]any{"value": "x"}}})
	var de *diag.Error
	if !errors.As(err, &de) || de.Code != diag.CodeInternal {
		t.Errorf("err = %v", err)
	}
}
