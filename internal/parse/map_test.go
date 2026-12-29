package parse

import (
	"reflect"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

var mapFields = []schema.Field{
	fakeFields[0],
	{Name: "accounts", Type: schema.MapType, Description: "numbers by name", Example: `{ dev: "111111111111" }`,
		Item: &schema.Field{Type: schema.StringType, RejectNumber: true, Pattern: `^[0-9]{12}$`, PatternHint: "12 digits in quotes", Description: "n", Example: `"111111111111"`}},
	{Name: "envs", Type: schema.MapType, Description: "settings by name", Example: "{ dev: { region: x } }",
		Item: &schema.Field{Type: schema.ObjectType, Description: "e", Example: "{ region: x }", Fields: []schema.Field{
			{Name: "region", Type: schema.StringType, Required: true, Description: "r", Example: "x"},
			{Name: "tier", Type: schema.StringType, Default: "std", Description: "t", Example: "std"},
		}}},
	{Name: "memory", Type: schema.MapType, Description: "numbers", Example: "{ dev: 128 }",
		Item: &schema.Field{Type: schema.IntType, Min: intp(128), Description: "m", Example: "128"}},
	{Name: "plain", Type: schema.MapType, Description: "plain values", Example: "{ size: 5 }",
		Item: &schema.Field{Type: schema.ScalarType, Description: "p", Example: "5"}},
	{Name: "typed", Type: schema.MapType, ByType: true, Description: "plain values, or by type", Example: "{ size: { default: 5 } }",
		Item: &schema.Field{Type: schema.ScalarType, Description: "p", Example: "5"}},
}

func TestMapFieldParsesStringsAndObjects(t *testing.T) {
	attrs, err := validateFake(t, mapFields, "accounts: { dev: \"111111111111\", prod: \"222222222222\" }\nenvs: { dev: { region: a }, prod: { region: b, tier: big } }\n")
	if err != nil {
		t.Fatal(err)
	}
	wantAccounts := map[string]any{"dev": "111111111111", "prod": "222222222222"}
	if !reflect.DeepEqual(attrs["accounts"], wantAccounts) {
		t.Errorf("accounts = %#v, want %#v", attrs["accounts"], wantAccounts)
	}
	wantEnvs := map[string]any{
		"dev":  map[string]any{"region": "a", "tier": "std"},
		"prod": map[string]any{"region": "b", "tier": "big"},
	}
	if !reflect.DeepEqual(attrs["envs"], wantEnvs) {
		t.Errorf("envs = %#v, want %#v", attrs["envs"], wantEnvs)
	}
}

func TestMapFieldParsesWholeNumbers(t *testing.T) {
	attrs, err := validateFake(t, mapFields, "memory: { dev: 128, prod: 512.0 }\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"dev": 128, "prod": 512}; !reflect.DeepEqual(attrs["memory"], want) {
		t.Errorf("memory = %#v, want %#v", attrs["memory"], want)
	}
}

func TestMapFieldParsesPlainValues(t *testing.T) {
	attrs, err := validateFake(t, mapFields, "plain: { a: text, b: 5, c: false, d: \"5\", e: \"\", f: \"1.5\" }\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"a": "text", "b": 5, "c": false, "d": "5", "e": "", "f": "1.5"}; !reflect.DeepEqual(attrs["plain"], want) {
		t.Errorf("plain = %#v, want %#v", attrs["plain"], want)
	}
}

// The keys are for internal/settings to check, as it knows the environments.
func TestMapFieldParsesValuesByType(t *testing.T) {
	attrs, err := validateFake(t, mapFields, "typed: { a: 5, b: { default: 5, prod: \"\", other: false }, c: {} }\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"a": 5, "b": schema.ByType{"default": 5, "prod": "", "other": false}, "c": schema.ByType{}}; !reflect.DeepEqual(attrs["typed"], want) {
		t.Errorf("typed = %#v, want %#v", attrs["typed"], want)
	}
}

func TestMapFieldAbsentStaysAbsent(t *testing.T) {
	attrs, err := validateFake(t, mapFields, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := attrs["accounts"]; ok {
		t.Error("an absent map was invented")
	}
}

func TestMapFieldDiagnosticsUseDottedPaths(t *testing.T) {
	cases := []struct{ body, code, field string }{
		{"accounts: nope\n", diag.CodeFieldNotObject, "accounts"},
		{"accounts: [a]\n", diag.CodeFieldNotObject, "accounts"},
		{"accounts: { Bad_Key: \"111111111111\" }\n", diag.CodeFieldNotIdentifier, "accounts.Bad_Key"},
		{"accounts: { dev: \"1\" }\n", diag.CodeFieldBadFormat, "accounts.dev"},
		{"accounts: { dev: 111111111111 }\n", diag.CodeNumberNotString, "accounts.dev"},
		{"accounts: { dev: [a] }\n", diag.CodeFieldNotString, "accounts.dev"},
		{"memory: { dev: a }\n", diag.CodeFieldNotInt, "memory.dev"},
		{"memory: { dev: 64 }\n", diag.CodeIntOutOfRange, "memory.dev"},
		{"plain: { dev: 1.5 }\n", diag.CodeFieldNotScalar, "plain.dev"},
		{"plain: { dev: null }\n", diag.CodeFieldNotScalar, "plain.dev"},
		{"plain: { dev: [a] }\n", diag.CodeFieldNotScalar, "plain.dev"},
		{"plain: { dev: \"${x}\" }\n", diag.CodeTemplateSyntax, "plain.dev"},
		{"plain: { dev: \"%{ if x }\" }\n", diag.CodeTemplateSyntax, "plain.dev"},
		{"plain: { dev: { default: 5 } }\n", diag.CodeFieldNotScalar, "plain.dev"},
		{"typed: { a: [5] }\n", diag.CodeFieldNotScalar, "typed.a"},
		{"typed: { a: { prod: 1.5 } }\n", diag.CodeFieldNotScalar, "typed.a.prod"},
		{"typed: { a: { prod: null } }\n", diag.CodeFieldNotScalar, "typed.a.prod"},
		{"typed: { a: { prod: { default: 5 } } }\n", diag.CodeFieldNotScalar, "typed.a.prod"},
		{"typed: { a: { prod: \"${x}\" } }\n", diag.CodeTemplateSyntax, "typed.a.prod"},
		{"envs: { dev: nope }\n", diag.CodeFieldNotObject, "envs.dev"},
		{"envs: { dev: {} }\n", diag.CodeMissingField, "envs.dev.region"},
		{"envs: { dev: { region: a, bogus: 1 } }\n", diag.CodeUnknownField, "envs.dev.bogus"},
	}
	for _, c := range cases {
		_, err := validateFake(t, mapFields, c.body)
		if err == nil {
			t.Errorf("%q: accepted", c.body)
			continue
		}
		d := diagOf(t, err)
		if d.Code != c.code || d.Field != c.field {
			t.Errorf("%q: code/field = %q/%q, want %q/%q", c.body, d.Code, d.Field, c.code, c.field)
		}
	}
}

func TestMapFieldWithoutAnItemIsInternal(t *testing.T) {
	f := []schema.Field{fakeFields[0], {Name: "m", Type: schema.MapType, Description: "m", Example: "{}"}}
	_, err := validateFake(t, f, "m: { a: b }\n")
	if d := diagOf(t, err); d.Code != diag.CodeInternal {
		t.Errorf("code = %q, want internal", d.Code)
	}
}

func TestValidateDocumentNamesItsSubject(t *testing.T) {
	_, err := ValidateDocument("d.yaml", "a deployment file", mapFields, map[string]any{"name": "f", "bogus": 1})
	d := diagOf(t, err)
	if d.Code != diag.CodeUnknownField || d.File != "d.yaml" {
		t.Fatalf("diagnostic = %+v", d)
	}
	if !strings.Contains(d.Summary, "a deployment file") {
		t.Errorf("summary %q does not name its subject", d.Summary)
	}
}

func TestFieldProblemsChecksMapItems(t *testing.T) {
	if got := fieldProblems("k", mapFields); len(got) != 0 {
		t.Errorf("a coherent map is flagged: %v", got)
	}
	bad := []schema.Field{
		{Name: "m", Type: schema.MapType},
		{Name: "n", Type: schema.MapType, Item: &schema.Field{Type: schema.ListType}},
		{Name: "o", Type: schema.MapType, Item: &schema.Field{Type: schema.ObjectType}},
		{Name: "p", Type: schema.MapType, ByType: true, Item: &schema.Field{Type: schema.IntType}},
		{Name: "q", Type: schema.IntType, ByType: true},
	}
	if got := fieldProblems("k", bad); len(got) != 5 {
		t.Errorf("problems = %v, want 5", got)
	}
}
