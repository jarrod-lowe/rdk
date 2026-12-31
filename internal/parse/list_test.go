package parse

import (
	"reflect"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

var listFields = []schema.Field{
	fakeFields[0],
	{Name: "pages", Type: schema.ListType, ByType: true, Unique: true, MaxItems: 2, Description: "p", Example: "[a]",
		Item: &schema.Field{Type: schema.StringType, MaxLen: 3, Description: "p", Example: "a"}},
	{Name: "waits", Type: schema.ListType, MaxItems: 3, Description: "w", Example: "[60, 300]",
		Item: &schema.Field{Type: schema.IntType, Min: intp(1), Max: intp(100), Description: "w", Example: "60"}},
	{Name: "by-name", Type: schema.MapType, Description: "w", Example: "{ dev: [60] }",
		Item: &schema.Field{Type: schema.ListType, Description: "w", Example: "[60]",
			Item: &schema.Field{Type: schema.IntType, Min: intp(1), Description: "w", Example: "60"}}},
	{Name: "senders", Type: schema.ListType, Needs: "waits", Description: "s", Example: "[{ rule: x }]",
		Item: &schema.Field{Type: schema.ObjectType, Description: "s", Example: "{ rule: x }", Fields: []schema.Field{
			{Name: "rule", Type: schema.StringType, ByType: true, Pattern: "^[a-z]+$", PatternHint: "small letters", Description: "r", Example: "x"},
		}}},
}

func TestListsOfNumbersAndObjects(t *testing.T) {
	attrs, err := validateFake(t, listFields, "waits: [60, 100.0]\nby-name: { dev: [], prod: [1, 1] }\nsenders: [{ rule: a }, { rule: { default: b, prod: c } }]\n")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]any{
		"waits":   []int{60, 100},
		"by-name": map[string]any{"dev": []int{}, "prod": []int{1, 1}},
		"senders": []map[string]any{{"rule": "a"}, {"rule": schema.ByType{"default": "b", "prod": "c"}}},
	} {
		if !reflect.DeepEqual(attrs[name], want) {
			t.Errorf("%s = %#v, want %#v", name, attrs[name], want)
		}
	}
}

func TestListsOfNumbersAndObjectsNameWhatIsWrong(t *testing.T) {
	for doc, want := range map[string]struct{ code, field string }{
		"waits: [60, x]\n":                                 {diag.CodeFieldNotInt, "waits[1]"},
		"waits: [60, 101]\n":                               {diag.CodeIntOutOfRange, "waits[1]"},
		"waits: [1, 2, 3, 4]\n":                            {diag.CodeListTooLong, "waits"},
		"waits: 60\n":                                      {diag.CodeFieldNotList, "waits"},
		"by-name: { dev: [0] }\n":                          {diag.CodeIntOutOfRange, "by-name.dev[0]"},
		"by-name: { dev: 1 }\n":                            {diag.CodeFieldNotList, "by-name.dev"},
		"waits: [1]\nsenders: [x]\n":                       {diag.CodeFieldNotObject, "senders[0]"},
		"waits: [1]\nsenders: [{ rule: a }, { rul: a }]\n": {diag.CodeUnknownField, "senders[1].rul"},
		"waits: [1]\nsenders: [{ rule: A }]\n":             {diag.CodeFieldBadFormat, "senders[0].rule"},
		"waits: [1]\nsenders: [{ rule: { prod: A } }]\n":   {diag.CodeFieldBadFormat, "senders[0].rule.prod"},
		"waits: [1]\nsenders: [{ rule: { prod: 1 } }]\n":   {diag.CodeFieldNotString, "senders[0].rule.prod"},
		"senders: [{ rule: a }]\n":                         {diag.CodeFieldNeedsAnother, "senders"},
	} {
		_, err := validateFake(t, listFields, doc)
		if d := diagOf(t, err); d.Code != want.code || d.Field != want.field || d.Hint == "" {
			t.Errorf("%s: %+v, want %+v", doc, d, want)
		}
	}
}

// A kind's own list can be by type of environment too. An empty one is a value.
func TestAListOfAKindsOwnByType(t *testing.T) {
	for doc, want := range map[string]any{
		"pages: [b, a]\n":                     []string{"b", "a"},
		"pages: []\n":                         []string{},
		"pages: { default: [a], prod: [] }\n": schema.ByType{"default": []string{"a"}, "prod": []string{}},
		"pages: {}\n":                         schema.ByType{}, // internal/settings refuses it
	} {
		if attrs, err := validateFake(t, listFields, doc); err != nil || !reflect.DeepEqual(attrs["pages"], want) {
			t.Errorf("%s: %#v, %v", doc, attrs["pages"], err)
		}
	}
	for doc, want := range map[string]struct{ code, field string }{
		"pages: { prod: a }\n":            {diag.CodeFieldNotList, "pages.prod"},
		"pages: { prod: [a, a] }\n":       {diag.CodeListDuplicate, "pages.prod[1]"},
		"pages: { prod: [a, b, c] }\n":    {diag.CodeListTooLong, "pages.prod"},
		"pages: { prod: [a, 1] }\n":       {diag.CodeFieldNotString, "pages.prod[1]"},
		"pages: { dev: [a], prod: }\n":    {diag.CodeFieldNotList, "pages.prod"},
		"pages: { prod: [abcd] }\n":       {diag.CodeStringTooLong, "pages.prod[0]"},
		"pages: { prod: { dev: [a] } }\n": {diag.CodeFieldNotList, "pages.prod"},
	} {
		_, err := validateFake(t, listFields, doc)
		if d := diagOf(t, err); d.Code != want.code || d.Field != want.field || d.Hint == "" {
			t.Errorf("%s: %+v, want %+v", doc, d, want)
		}
	}
}

// The YAML library splits an address at its port in a list inside braces, and only there.
func TestAnAddressWithAPortInBraces(t *testing.T) {
	fields := []schema.Field{fakeFields[0], {Name: "pages", Type: schema.ListType, ByType: true, Description: "p", Example: "[a]",
		Item: &schema.Field{Type: schema.StringType, Description: "p", Example: "a"}}}
	want := schema.ByType{"dev": []string{"http://localhost:5173"}}
	for _, doc := range []string{"pages: { dev: [\"http://localhost:5173\"] }\n", "pages:\n  dev: [http://localhost:5173]\n"} {
		if attrs, err := validateFake(t, fields, doc); err != nil || !reflect.DeepEqual(attrs["pages"], want) {
			t.Errorf("%s: %#v, %v", doc, attrs["pages"], err)
		}
	}
	_, err := validateFake(t, fields, "pages: { dev: [http://localhost:5173] }\n")
	if d := diagOf(t, err); d.Code != diag.CodeFieldNotString || d.Field != "pages.dev[0]" || !strings.Contains(d.Hint, `in quotes, as "http://localhost:5173"`) {
		t.Errorf("%+v", d)
	}
	_, err = validateFake(t, fields, "pages: { dev: [{ a: 1 }] }\n")
	if d := diagOf(t, err); d.Hint != "example: a" {
		t.Errorf("%+v", d)
	}
}

func TestFieldProblemsOfLists(t *testing.T) {
	if got := fieldProblems("k", listFields); len(got) != 0 {
		t.Errorf("the lists are right: %v", got)
	}
	object := func(fields ...schema.Field) schema.Field {
		return schema.Field{Name: "l", Type: schema.ListType, Item: &schema.Field{Type: schema.ObjectType, Fields: fields}}
	}
	for want, f := range map[string]schema.Field{
		"not a string, number or object":              {Name: "l", Type: schema.ListType, Item: &schema.Field{Type: schema.BoolType}},
		"is Unique":                                   {Name: "l", Type: schema.ListType, Unique: true, Item: &schema.Field{Type: schema.IntType}},
		"ByType, which is only for a list of strings": {Name: "l", Type: schema.ListType, ByType: true, Item: &schema.Field{Type: schema.IntType}},
		"ByType and others":                           object(schema.Field{Name: "a", Type: schema.StringType, ByType: true}, schema.Field{Name: "b", Type: schema.StringType}),
		"ByType applies only":                         object(schema.Field{Name: "a", Type: schema.IntType, ByType: true}),
		`needs "x"`:                                   {Name: "l", Type: schema.IntType, Needs: "x"},
		"has EntriesIn":                               {Name: "l", Type: schema.IntType, EntriesIn: "x"},
	} {
		if got := fieldProblems("k", []schema.Field{f}); len(got) != 1 || !strings.Contains(got[0], want) {
			t.Errorf("problems = %v, want one with %q", got, want)
		}
	}
}

// A list of numbers can have words among them, if its item does. It is then a list of both.
func TestAListOfNumbersWithWords(t *testing.T) {
	item := schema.Field{Type: schema.IntType, Min: intp(1), Max: intp(28), Words: []string{"last"}, Description: "d", Example: "1"}
	fields := []schema.Field{fakeFields[0], {Name: "days", Type: schema.ListType, NotEmpty: true, Description: "d", Example: "[1]", Item: &item}}
	attrs, err := validateFake(t, fields, "days: [15, last]\n")
	if err != nil || !reflect.DeepEqual(attrs["days"], []any{15, "last"}) {
		t.Errorf("%#v, %v", attrs["days"], err)
	}
	for doc, want := range map[string]struct{ code, field, says string }{
		"days: [29]\n":     {diag.CodeIntOutOfRange, "days[0]", "or last"},
		"days: [1, end]\n": {diag.CodeFieldNotInt, "days[1]", "or last"},
		"days: last\n":     {diag.CodeFieldNotList, "days", "list"},
		"days: []\n":       {diag.CodeEmptyField, "days", "empty"},
	} {
		_, err := validateFake(t, fields, doc)
		if d := diagOf(t, err); d.Code != want.code || d.Field != want.field || !strings.Contains(d.Summary, want.says) {
			t.Errorf("%s: %+v", doc, d)
		}
	}
}

// A kind's own true or false can be by type of environment.
func TestTrueOrFalseByType(t *testing.T) {
	fields := []schema.Field{fakeFields[0], {Name: "enabled", Type: schema.BoolType, ByType: true, Description: "d", Example: "{ default: true, dev: false }"}}
	if got := fieldProblems("k", fields); len(got) != 0 {
		t.Errorf("%v", got)
	}
	for doc, want := range map[string]any{
		"enabled: false\n": false, "enabled: { default: true, dev: false }\n": schema.ByType{"default": true, "dev": false}, "enabled: {}\n": schema.ByType{},
	} {
		if attrs, err := validateFake(t, fields, doc); err != nil || !reflect.DeepEqual(attrs["enabled"], want) {
			t.Errorf("%s: %#v, %v", doc, attrs["enabled"], err)
		}
	}
	for doc, field := range map[string]string{"enabled: \"no\"\n": "enabled", "enabled: { dev: 1 }\n": "enabled.dev", "enabled: { dev: { a: true } }\n": "enabled.dev"} {
		_, err := validateFake(t, fields, doc)
		if d := diagOf(t, err); d.Code != diag.CodeFieldNotBool || d.Field != field || !strings.Contains(d.Hint, field[strings.LastIndex(field, ".")+1:]+": true") {
			t.Errorf("%s: %+v", doc, d)
		}
	}
}
