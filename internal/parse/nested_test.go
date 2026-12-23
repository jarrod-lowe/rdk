package parse

import (
	"reflect"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

var nestedFields = []schema.Field{
	fakeFields[0],
	{Name: "state", Type: schema.ObjectType, Description: "grouped settings", Example: "{ prefix: x }",
		Fields: []schema.Field{
			{Name: "prefix", Type: schema.IdentifierType, Default: "rdk-state", Description: "p", Example: "x"},
			{Name: "profile", Type: schema.StringType, Choices: []string{"standard"}, Default: "standard", Description: "q", Example: "standard"},
		}},
	{Name: "reviewers", Type: schema.ListType, Description: "people", Example: "[a]",
		Item: &schema.Field{Type: schema.StringType, Required: true, Pattern: `^[a-z]+(/[a-z]+)?$`, PatternHint: "a user or org/team", Description: "r", Example: "org/team"}},
}

func TestObjectFieldAppliesDefaultsAndValidatesRecursively(t *testing.T) {
	attrs, err := validateFake(t, nestedFields, "state: { prefix: mine }\n")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"prefix": "mine", "profile": "standard"}
	if !reflect.DeepEqual(attrs["state"], want) {
		t.Errorf("state = %#v, want %#v", attrs["state"], want)
	}
	// Absent: present anyway, as the defaults.
	attrs, err = validateFake(t, nestedFields, "")
	if err != nil {
		t.Fatal(err)
	}
	want = map[string]any{"prefix": "rdk-state", "profile": "standard"}
	if !reflect.DeepEqual(attrs["state"], want) {
		t.Errorf("absent state = %#v, want %#v", attrs["state"], want)
	}
}

func TestObjectFieldDiagnosticsUseDottedPaths(t *testing.T) {
	cases := []struct{ body, code, field string }{
		{"state: { bogus: 1 }\n", diag.CodeUnknownField, "state.bogus"},
		{"state: { profile: premium }\n", diag.CodeFieldNotInChoices, "state.profile"},
		{"state: { prefix: Bad_Name }\n", diag.CodeFieldNotIdentifier, "state.prefix"},
		{"state: nope\n", diag.CodeFieldNotObject, "state"},
		{"state: [a]\n", diag.CodeFieldNotObject, "state"},
	}
	for _, c := range cases {
		_, err := validateFake(t, nestedFields, c.body)
		d := diagOf(t, err)
		if d.Code != c.code || d.Field != c.field {
			t.Errorf("%q: code/field = %q/%q, want %q/%q", c.body, d.Code, d.Field, c.code, c.field)
		}
	}
}

func TestObjectWithARequiredNestedFieldIsNotInvented(t *testing.T) {
	f := []schema.Field{fakeFields[0], {Name: "box", Type: schema.ObjectType, Description: "b", Example: "e",
		Fields: []schema.Field{{Name: "size", Type: schema.StringType, Required: true, Description: "s", Example: "big"}}}}
	attrs, err := validateFake(t, f, "")
	if err != nil {
		t.Fatalf("absent optional object: %v", err)
	}
	if _, ok := attrs["box"]; ok {
		t.Error("an absent object with a required field was invented")
	}
	_, err = validateFake(t, f, "box: {}\n")
	if d := diagOf(t, err); d.Code != diag.CodeMissingField || d.Field != "box.size" {
		t.Errorf("diagnostic = %+v, want missing-field box.size", d)
	}
}

func TestListFieldParsesToStrings(t *testing.T) {
	attrs, err := validateFake(t, nestedFields, "reviewers: [alice, org/team]\n")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := attrs["reviewers"], []string{"alice", "org/team"}; !reflect.DeepEqual(got, want) {
		t.Errorf("reviewers = %#v, want %#v", got, want)
	}
	attrs, err = validateFake(t, nestedFields, "reviewers: []\n")
	if err != nil || !reflect.DeepEqual(attrs["reviewers"], []string{}) {
		t.Errorf("empty list = %#v, %v", attrs["reviewers"], err)
	}
}

func TestListFieldDiagnosticsNameTheItem(t *testing.T) {
	cases := []struct{ body, code, field string }{
		{"reviewers: [alice, BAD]\n", diag.CodeFieldBadFormat, "reviewers[1]"},
		{"reviewers: [alice, 3]\n", diag.CodeFieldNotString, "reviewers[1]"},
		{"reviewers: alice\n", diag.CodeFieldNotList, "reviewers"},
		{"reviewers: { a: b }\n", diag.CodeFieldNotList, "reviewers"},
	}
	for _, c := range cases {
		_, err := validateFake(t, nestedFields, c.body)
		d := diagOf(t, err)
		if d.Code != c.code || d.Field != c.field {
			t.Errorf("%q: code/field = %q/%q, want %q/%q", c.body, d.Code, d.Field, c.code, c.field)
		}
		if strings.Contains(d.Summary, "reviewers[1]") == false && strings.HasSuffix(c.field, "]") {
			t.Errorf("%q: summary %q does not name the item", c.body, d.Summary)
		}
	}
}

func TestFieldProblemsFlagsMalformedNestedFields(t *testing.T) {
	bad := []schema.Field{
		{Name: "o", Type: schema.ObjectType},
		{Name: "l", Type: schema.ListType},
		{Name: "s", Type: schema.StringType, Fields: []schema.Field{{Name: "x", Type: schema.StringType}}},
		{Name: "t", Type: schema.StringType, Item: &schema.Field{Type: schema.StringType}},
		{Name: "n", Type: schema.ListType, Item: &schema.Field{Type: schema.ListType}},
	}
	got := fieldProblems("k", bad)
	if len(got) != 5 {
		t.Fatalf("problems = %v, want 5", got)
	}
	nestedBad := []schema.Field{{Name: "o", Type: schema.ObjectType, Fields: []schema.Field{
		{Name: "p", Type: schema.IdentifierType, Pattern: "^a$", PatternHint: "a"}}}}
	if got := fieldProblems("k", nestedBad); len(got) != 1 || !strings.Contains(got[0], "field o: field p") {
		t.Errorf("nested problems = %v, want one naming field o: field p", got)
	}
}

// rdk names its own deployment roles and stacks as a pseudo-resource called
// rdk, so no definition may take the name: the names would collide in the
// namespace the naming policy shares between resources and environments.
func TestReservedNameRdk(t *testing.T) {
	files := map[string]map[string]string{
		"a resource":     {"config.yaml": goodConfig, "r.yaml": "kind: s3-bucket\nname: rdk\ndescription: d\n"},
		"an environment": {"config.yaml": goodConfig, "e.yaml": "kind: environment\nname: rdk\ndescription: d\ntype: stage\naccount: \"123456789012\"\nregion: ap-southeast-2\n"},
	}
	for label, f := range files {
		_, _, err := Dir(memWith(t, f), "rdk")
		d := diagOf(t, err)
		if d.Code != diag.CodeReservedName || d.Field != "name" || d.Hint == "" {
			t.Errorf("%s: diagnostic = %+v, want reserved-name on name", label, d)
		}
	}
	// The project may be called rdk: it is not in that namespace.
	if _, _, err := Dir(memWith(t, map[string]string{"config.yaml": "kind: config\nname: rdk\n"}), "rdk"); err != nil {
		t.Errorf("project named rdk: %v", err)
	}
}

// Terraform's default workspace keeps its state at the bare key, outside the
// bucket's per-project path guard, and the generated plan refuses it, so an
// environment cannot be called default. A resource can: it is not a workspace.
func TestReservedNameDefaultForEnvironments(t *testing.T) {
	env := "kind: environment\nname: default\ndescription: d\ntype: stage\naccount: \"123456789012\"\nregion: ap-southeast-2\n"
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "e.yaml": env}), "rdk")
	d := diagOf(t, err)
	if d.Code != diag.CodeReservedName || d.Field != "name" || d.Hint == "" || !strings.Contains(d.Summary, "workspace") {
		t.Errorf("diagnostic = %+v, want reserved-name on name, explaining the workspace", d)
	}
	res := "kind: s3-bucket\nname: default\ndescription: d\n"
	if _, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "r.yaml": res}), "rdk"); err != nil {
		t.Errorf("a resource named default: %v", err)
	}
}

func TestListUniqueAndMaxItems(t *testing.T) {
	f := []schema.Field{fakeFields[0], {Name: "tags", Type: schema.ListType, Description: "t", Example: "[a]",
		Unique: true, MaxItems: 2,
		Item: &schema.Field{Type: schema.StringType, Required: true, Description: "i", Example: "a"}}}
	if _, err := validateFake(t, f, "tags: [a, b]\n"); err != nil {
		t.Fatalf("valid list: %v", err)
	}
	_, err := validateFake(t, f, "tags: [a, a]\n")
	d := diagOf(t, err)
	if d.Code != diag.CodeListDuplicate || d.Field != "tags[1]" || !strings.Contains(d.Summary, `"a"`) {
		t.Errorf("duplicate: %+v", d)
	}
	if _, err := validateFake(t, f, "tags: [a, A]\n"); err != nil {
		t.Errorf("Unique alone is case-sensitive: %v", err)
	}
	f[1].UniqueFold = true
	_, err = validateFake(t, f, "tags: [a, A]\n")
	if d := diagOf(t, err); d.Code != diag.CodeListDuplicate || d.Field != "tags[1]" {
		t.Errorf("fold duplicate: %+v", d)
	}
	f[1].UniqueFold = false
	_, err = validateFake(t, f, "tags: [a, b, c]\n")
	if d := diagOf(t, err); d.Code != diag.CodeListTooLong || d.Field != "tags" {
		t.Errorf("too long: %+v", d)
	}
}

func TestListRejectNumberItemsGetTheQuotesHint(t *testing.T) {
	f := []schema.Field{fakeFields[0], {Name: "l", Type: schema.ListType, Description: "t", Example: "[a]",
		Item: &schema.Field{Type: schema.StringType, RejectNumber: true, Description: "i", Example: "a"}}}
	_, err := validateFake(t, f, "l: [12345]\n")
	d := diagOf(t, err)
	if d.Code != diag.CodeNumberNotString || !strings.Contains(d.Hint, "quotes") {
		t.Errorf("number item: %+v", d)
	}
}

func TestFieldProblemsFlagsARequiredObjectThatCannotFire(t *testing.T) {
	bad := []schema.Field{{Name: "o", Type: schema.ObjectType, Required: true,
		Fields: []schema.Field{{Name: "p", Type: schema.StringType}}}}
	got := fieldProblems("k", bad)
	if len(got) != 1 || !strings.Contains(got[0], "Required object") {
		t.Errorf("problems = %v", got)
	}
}
