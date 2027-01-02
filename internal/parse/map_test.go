package parse

import (
	"reflect"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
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
	{Name: "locked", Type: schema.MapType, Description: "on or off", Example: "{ dev: false }",
		Item: &schema.Field{Type: schema.BoolType, Description: "l", Example: "false"}},
	{Name: "plain", Type: schema.MapType, Description: "plain values", Example: "{ size: 5 }",
		Item: &schema.Field{Type: schema.ScalarType, Description: "p", Example: "5"}},
	{Name: "typed", Type: schema.MapType, ByType: true, Description: "plain values, or by type", Example: "{ size: { default: 5 } }",
		Item: &schema.Field{Type: schema.ScalarType, Description: "p", Example: "5"}},
	{Name: "lists", Type: schema.MapType, Description: "names by name", Example: "{ api: [url] }",
		Item: &schema.Field{Type: schema.ListType, Unique: true, NotEmpty: true, Description: "l", Example: "[url]",
			Item: &schema.Field{Type: schema.StringType, Pattern: `^[a-z]+$`, PatternHint: "letters", Description: "i", Example: "url"}}},
	{Name: "tags", Type: schema.MapType, ByType: true, Description: "lists, each of which can be by type", Example: "{ a: [x] }",
		Item: &schema.Field{Type: schema.ListType, NotEmpty: true, Unique: true, Description: "l", Example: "[x]",
			Item: &schema.Field{Type: schema.StringType, MaxLen: 3, Description: "i", Example: "x"}}},
	{Name: "apps", Type: schema.MapType, Description: "lists, or by type", Example: "{ web: { back: [a] } }",
		Item: &schema.Field{Type: schema.ObjectType, Description: "a", Example: "{ back: [a] }", Fields: []schema.Field{
			{Name: "back", Type: schema.ListType, Required: true, ByType: true, Unique: true, NotEmpty: true, MaxItems: 2, Description: "b", Example: "[a]",
				Item: &schema.Field{Type: schema.StringType, MaxLen: 3, Description: "i", Example: "a"}}}}},
	{Name: "limits", Type: schema.MapType, Description: "a plain value, or by type", Example: "{ web: { over: 5 } }",
		Item: &schema.Field{Type: schema.ObjectType, Description: "l", Example: "{ over: 5 }", Fields: []schema.Field{
			{Name: "over", Type: schema.ScalarType, ByType: true, Description: "o", Example: "5"}}}},
}

func TestMapFieldParsesLists(t *testing.T) {
	attrs, err := validateFake(t, mapFields, "lists: { login: [issuer], api: [url, arn] }\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"api": []string{"url", "arn"}, "login": []string{"issuer"}}; !reflect.DeepEqual(attrs["lists"], want) {
		t.Errorf("lists = %#v, want %#v", attrs["lists"], want)
	}
	for doc, want := range map[string][2]string{
		"lists: { api: url }":        {diag.CodeFieldNotList, "lists.api"},
		"lists: { api: [] }":         {diag.CodeEmptyField, "lists.api"},
		"lists: { api: [url, url] }": {diag.CodeListDuplicate, "lists.api[1]"},
		"lists: { api: [url, U] }":   {diag.CodeFieldBadFormat, "lists.api[1]"},
	} {
		_, err := validateFake(t, mapFields, doc+"\n")
		if d := diagOf(t, err); d.Code != want[0] || d.Field != want[1] {
			t.Errorf("%s: %+v, want %v", doc, d, want)
		}
	}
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

func TestMapFieldParsesTrueAndFalse(t *testing.T) {
	attrs, err := validateFake(t, mapFields, "locked: { dev: false, prod: true }\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"dev": false, "prod": true}; !reflect.DeepEqual(attrs["locked"], want) {
		t.Errorf("locked = %#v, want %#v", attrs["locked"], want)
	}
	_, err = validateFake(t, mapFields, "locked: { dev: \"false\" }\n")
	if d := diagOf(t, err); d.Summary != `field "locked.dev" must be true or false, got string "false"` || d.Hint != "write dev: true or dev: false, without quotes" {
		t.Errorf("%+v", d)
	}
}

// A policy can give a setting that is on or off, and off is a value.
func TestAPolicyParsesTrueAndFalse(t *testing.T) {
	protected := schema.Field{Name: "protected", Type: schema.BoolType, Sized: true, RdkDefault: true, Description: "d", Example: "false"}
	about := schema.Kind{Name: "door", Fields: []schema.Field{protected,
		{Name: "safety", Type: schema.IdentifierType, Description: "d", Example: "e", Entry: []schema.Field{protected}}}}
	k := policy.New("policy/door", about).Schema()
	if problems := fieldProblems(k.Name, k.Fields); len(problems) > 0 {
		t.Fatal(problems)
	}
	parse := func(body string) (map[string]any, error) {
		var doc map[string]any
		if err := yaml.Unmarshal([]byte("name: f\ndescription: d\n"+body), &doc); err != nil {
			t.Fatal(err)
		}
		return validateFields("f.yaml", k.Name, k, doc)
	}
	off := map[string]any{"protected": map[string]any{"default": false, "prod": true}}
	for body, want := range map[string]map[string]any{
		"sizes: { open: { protected: { default: false, prod: true } } }\n":  {"sizes": map[string]any{"open": off}, "defaults": map[string]any{}},
		"safety: { open: { protected: { default: false, prod: true } } }\n": {"safety": map[string]any{"open": off}, "defaults": map[string]any{}},
		"defaults: { protected: { default: false, prod: true } }\n":         {"defaults": off},
		"defaults: { protected: { dev: false } }\n":                         {"defaults": map[string]any{"protected": map[string]any{"dev": false}}},
	} {
		attrs, err := parse(body)
		if err != nil {
			t.Errorf("%q: %v", body, err)
			continue
		}
		delete(attrs, "name")
		delete(attrs, "description")
		if !reflect.DeepEqual(attrs, want) {
			t.Errorf("%q: %#v, want %#v", body, attrs, want)
		}
	}
	for body, field := range map[string]string{
		"defaults: { protected: { prod: \"no\" } }\n":      "defaults.protected.prod",
		"sizes: { open: { protected: { default: 0 } } }\n": "sizes.open.protected.default",
	} {
		if _, err := parse(body); err == nil {
			t.Errorf("%q: accepted", body)
		} else if d := diagOf(t, err); d.Code != diag.CodeFieldNotBool || d.Field != field {
			t.Errorf("%q: %+v", body, d)
		}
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

// A list by type of environment: each is held to the field's own rules.
func TestListsByType(t *testing.T) {
	attrs, err := validateFake(t, mapFields, "apps: { cli: { back: [a, b] }, web: { back: { default: [b], prod: [c, a] } }, no: { back: {} } }\n")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"cli": map[string]any{"back": []string{"a", "b"}},
		"web": map[string]any{"back": schema.ByType{"default": []string{"b"}, "prod": []string{"c", "a"}}},
		"no":  map[string]any{"back": schema.ByType{}}, // internal/settings refuses it
	}
	if !reflect.DeepEqual(attrs["apps"], want) {
		t.Errorf("apps = %#v, want %#v", attrs["apps"], want)
	}
}

// The items of a map can be lists, and each of those by type.
func TestAMapOfListsByType(t *testing.T) {
	attrs, err := validateFake(t, mapFields, "tags: { a: [x], b: { default: [x, y], prod: [z] } }\n")
	if want := map[string]any{"a": []string{"x"}, "b": schema.ByType{"default": []string{"x", "y"}, "prod": []string{"z"}}}; err != nil || !reflect.DeepEqual(attrs["tags"], want) {
		t.Errorf("tags = %#v, %v, want %#v", attrs["tags"], err, want)
	}
	for doc, want := range map[string][2]string{
		"tags: { a: x }":                {diag.CodeFieldNotList, "tags.a"},
		"tags: { a: { prod: x } }":      {diag.CodeFieldNotList, "tags.a.prod"},
		"tags: { a: { prod: [] } }":     {diag.CodeEmptyField, "tags.a.prod"},
		"tags: { a: { prod: [x, x] } }": {diag.CodeListDuplicate, "tags.a.prod[1]"},
		"tags: { a: { prod: [xxxx] } }": {diag.CodeStringTooLong, "tags.a.prod[0]"},
	} {
		_, err := validateFake(t, mapFields, doc+"\n")
		if d := diagOf(t, err); d.Code != want[0] || d.Field != want[1] {
			t.Errorf("%s: %+v, want %v", doc, d, want)
		}
	}
}

// So is a plain value of an object in a map.
func TestPlainValuesByTypeInObjects(t *testing.T) {
	attrs, err := validateFake(t, mapFields, "limits: { a: { over: 5 }, b: { over: { default: 5, prod: \"2.5\" } }, c: { over: {} } }\n")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"a": map[string]any{"over": 5}, "b": map[string]any{"over": schema.ByType{"default": 5, "prod": "2.5"}}, "c": map[string]any{"over": schema.ByType{}}}
	if !reflect.DeepEqual(attrs["limits"], want) {
		t.Errorf("limits = %#v, want %#v", attrs["limits"], want)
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
		{"locked: { dev: 0 }\n", diag.CodeFieldNotBool, "locked.dev"},
		{"locked: { dev: null }\n", diag.CodeFieldNotBool, "locked.dev"},
		{"plain: { dev: 1.5 }\n", diag.CodeFieldNotScalar, "plain.dev"},
		{"plain: { dev: null }\n", diag.CodeFieldNotScalar, "plain.dev"},
		{"plain: { dev: [a] }\n", diag.CodeFieldNotScalar, "plain.dev"},
		{"plain: { dev: \"${x}\" }\n", diag.CodeTemplateSyntax, "plain.dev"},
		{"plain: { dev: \"%{ if x }\" }\n", diag.CodeTemplateSyntax, "plain.dev"},
		{"plain: { dev: { default: 5 } }\n", diag.CodeFieldNotScalar, "plain.dev"},
		{"limits: { a: { over: 2.5 } }\n", diag.CodeFieldNotScalar, "limits.a.over"},
		{"limits: { a: { over: { prod: 2.5 } } }\n", diag.CodeFieldNotScalar, "limits.a.over.prod"},
		{"limits: { a: { over: { prod: { dev: 5 } } } }\n", diag.CodeFieldNotScalar, "limits.a.over.prod"},
		{"typed: { a: [5] }\n", diag.CodeFieldNotScalar, "typed.a"},
		{"typed: { a: { prod: 1.5 } }\n", diag.CodeFieldNotScalar, "typed.a.prod"},
		{"typed: { a: { prod: null } }\n", diag.CodeFieldNotScalar, "typed.a.prod"},
		{"typed: { a: { prod: { default: 5 } } }\n", diag.CodeFieldNotScalar, "typed.a.prod"},
		{"typed: { a: { prod: \"${x}\" } }\n", diag.CodeTemplateSyntax, "typed.a.prod"},
		{"apps: { web: { back: a } }\n", diag.CodeFieldNotList, "apps.web.back"},
		{"apps: { web: { back: [] } }\n", diag.CodeEmptyField, "apps.web.back"},
		{"apps: { web: { back: { prod: a } } }\n", diag.CodeFieldNotList, "apps.web.back.prod"},
		{"apps: { web: { back: { prod: { dev: [a] } } } }\n", diag.CodeFieldNotList, "apps.web.back.prod"},
		{"apps: { web: { back: { prod: [] } } }\n", diag.CodeEmptyField, "apps.web.back.prod"},
		{"apps: { web: { back: { prod: [a, a] } } }\n", diag.CodeListDuplicate, "apps.web.back.prod[1]"},
		{"apps: { web: { back: { prod: [a, b, c] } } }\n", diag.CodeListTooLong, "apps.web.back.prod"},
		{"apps: { web: { back: { prod: [a, abcd] } } }\n", diag.CodeStringTooLong, "apps.web.back.prod[1]"},
		{"apps: { web: { back: { prod: [\"${x}\"] } } }\n", diag.CodeTemplateSyntax, "apps.web.back.prod[0]"},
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
