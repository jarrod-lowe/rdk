package parse

import (
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// fakeConsumer is a kind that implements kind.Consumer, so these tests do not
// depend on any real kind accepting connections.
type fakeConsumer struct{}

func (fakeConsumer) Name() string { return "fake-consumer" }
func (fakeConsumer) Schema() schema.Kind {
	return schema.Kind{Name: "fake-consumer", Fields: []schema.Field{
		{Name: "name", Type: schema.IdentifierType, Required: true, Description: "n", Example: "x"},
	}}
}
func (fakeConsumer) Capabilities() []offer.Capability { return nil }
func (fakeConsumer) CheckReceived(map[string]any, []offer.Rendered, []naming.Environment) []schema.FieldError {
	return nil
}
func (fakeConsumer) DeliveredKey(_, key string) string { return key }
func (fakeConsumer) CheckKey(string) error             { return nil }
func (fakeConsumer) ConnectionInputs([]offer.Rendered) (map[string]any, error) {
	return nil, nil
}

var _ kind.Consumer = fakeConsumer{}

// fakeLookup knows the fake kinds and falls back to the real registry, so a
// test passes it to dir without any global being touched.
func fakeLookup(name string) (kind.Kind, bool) {
	if name == "fake-consumer" {
		return fakeConsumer{}, true
	}
	return kind.Lookup(name)
}

func parseConsumer(t *testing.T, body string) ([]Definition, error) {
	t.Helper()
	defs, _, err := parseDir(memWith(t, map[string]string{
		"config.yaml": goodConfig,
		"c.yaml":      "kind: fake-consumer\nname: thumb\n" + body,
	}), "rdk", fakeLookup)
	return defs, err
}

func diagOf(t *testing.T, err error) *diag.Error {
	t.Helper()
	var d *diag.Error
	if !errors.As(err, &d) {
		t.Fatalf("error is not a diagnostic: %v", err)
	}
	return d
}

func TestConnectionsNotAcceptedByNonConsumer(t *testing.T) {
	_, _, err := Dir(memWith(t, map[string]string{
		"config.yaml": goodConfig,
		"a.yaml":      goodBucket + "connections:\n  other: [{}]\n",
	}), "rdk")
	d := diagOf(t, err)
	if d.Code != diag.CodeConnectionsNotAccepted || d.Field != "connections" {
		t.Errorf("code/field = %q/%q", d.Code, d.Field)
	}
	errContains(t, err, "a.yaml", "s3-bucket")
}

func TestConnectionsShapeErrors(t *testing.T) {
	cases := []struct {
		name, body, code, field string
	}{
		{"not a mapping", "connections: [a]\n", diag.CodeBadConnections, "connections"},
		{"null", "connections:\n", diag.CodeBadConnections, "connections"},
		{"bad target name", "connections:\n  \"1x\": [{}]\n", diag.CodeBadConnections, "connections.1x"},
		{"value not a list", "connections:\n  photos: {profile: read-only}\n", diag.CodeBadConnections, "connections.photos"},
		{"entry not a mapping", "connections:\n  photos: [read-only]\n", diag.CodeBadConnections, "connections.photos[0]"},
		{"second entry not a mapping", "connections:\n  photos: [{}, x]\n", diag.CodeBadConnections, "connections.photos[1]"},
		{"empty list", "connections:\n  photos: []\n", diag.CodeConnectionEmpty, "connections.photos"},
		{"self", "connections:\n  thumb: [{}]\n", diag.CodeConnectionSelf, "connections.thumb"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := parseConsumer(t, c.body)
			d := diagOf(t, err)
			if d.Code != c.code || d.Field != c.field {
				t.Errorf("code/field = %q/%q, want %q/%q (%v)", d.Code, d.Field, c.code, c.field, err)
			}
			if d.File != "c.yaml" {
				t.Errorf("file = %q", d.File)
			}
		})
	}
}

func TestConnectionEmptyHint(t *testing.T) {
	_, err := parseConsumer(t, "connections:\n  photos: []\n")
	if h := diagOf(t, err).Hint; !strings.Contains(h, "- {}") {
		t.Errorf("hint %q does not mention `- {}`", h)
	}
}

func TestConnectionsAreTypedAndSorted(t *testing.T) {
	defs, err := parseConsumer(t, "connections:\n  photos:\n    - profile: read-only\n    - profile: write-only\n  archive:\n    - {}\n")
	if err != nil {
		t.Fatal(err)
	}
	var c Definition
	for _, d := range defs {
		if d.Name == "thumb" {
			c = d
		}
	}
	want := []Connection{
		{Target: "archive", Settings: map[string]any{}, Line: 7},
		{Target: "photos", Settings: map[string]any{"profile": "read-only"}, Line: 4},
		{Target: "photos", Entry: 1, Settings: map[string]any{"profile": "write-only"}, Line: 4},
	}
	if !reflect.DeepEqual(c.Connections, want) {
		t.Errorf("Connections = %#v, want %#v", c.Connections, want)
	}
	if _, present := c.Attrs["connections"]; present {
		t.Error("connections leaked into Attrs")
	}
}

func TestNoConnectionsIsNil(t *testing.T) {
	defs, err := parseConsumer(t, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range defs {
		if d.Connections != nil {
			t.Errorf("%s: Connections = %#v, want nil", d.Name, d.Connections)
		}
	}
}

func TestEmptyConnectionsMappingIsAccepted(t *testing.T) {
	if _, err := parseConsumer(t, "connections: {}\n"); err != nil {
		t.Fatal(err)
	}
}

var settingsFields = []schema.Field{
	{Name: "profile", Type: schema.StringType, Description: "d", Example: "read-only",
		Choices: []string{"read-only", "write-only", "read-write"}, Default: "read-write"},
	{Name: "prefix", Type: schema.StringType, Required: true, Description: "d", Example: "/foo"},
	{Name: "n", Type: schema.IntType, Description: "d", Example: "3"},
}

func TestValidateSettingsAppliesDefaultsAndNormalises(t *testing.T) {
	got, err := ValidateSettings("c.yaml", "connections.photos[0]", settingsFields,
		map[string]any{"prefix": "/a", "n": uint64(3)})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"profile": "read-write", "prefix": "/a", "n": 3}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}

func TestValidateSettingsDoesNotMutateInput(t *testing.T) {
	in := map[string]any{"prefix": "/a"}
	if _, err := ValidateSettings("c.yaml", "p", settingsFields, in); err != nil {
		t.Fatal(err)
	}
	if len(in) != 1 {
		t.Errorf("input mutated: %#v", in)
	}
}

func TestValidateSettingsErrors(t *testing.T) {
	cases := []struct {
		name  string
		doc   map[string]any
		code  string
		field string
		text  []string
	}{
		{"not in choices", map[string]any{"prefix": "/a", "profile": "read-onyl"}, diag.CodeFieldNotInChoices,
			"connections.photos[0].profile", []string{"read-only", "read-write", "did you mean"}},
		{"choice not a string", map[string]any{"prefix": "/a", "profile": uint64(1)}, diag.CodeFieldNotString,
			"connections.photos[0].profile", nil},
		{"unknown key", map[string]any{"prefix": "/a", "profil": "x"}, diag.CodeUnknownField,
			"connections.photos[0].profil", []string{"profile"}},
		{"required missing", map[string]any{}, diag.CodeMissingField,
			"connections.photos[0].prefix", nil},
		{"bad int", map[string]any{"prefix": "/a", "n": "x"}, diag.CodeFieldNotInt,
			"connections.photos[0].n", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ValidateSettings("c.yaml", "connections.photos[0]", settingsFields, c.doc)
			d := diagOf(t, err)
			if d.Code != c.code || d.Field != c.field || d.File != "c.yaml" {
				t.Errorf("code/field/file = %q/%q/%q, want %q/%q/c.yaml", d.Code, d.Field, d.File, c.code, c.field)
			}
			errContains(t, err, c.text...)
			if c.code == diag.CodeUnknownField && !strings.Contains(d.Hint, "valid fields: profile (read-only, write-only, read-write), prefix, n") {
				t.Errorf("hint = %q", d.Hint)
			}
		})
	}
}

// Only a kind that takes connections says so, whichever of its fields was wrong.
func TestUnknownFieldListsConnections(t *testing.T) {
	fn := "kind: lambda\nname: x\ndescription: d\ninput: { type: In }\noutput: { type: Out }\n"
	for text, want := range map[string]bool{fn + "colour: red\n": true, fn + "connections: {}\ncolour: red\n": true, "kind: s3-bucket\nname: x\ndescription: d\ncolour: red\n": false} {
		_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "x.yaml": text}), "rdk")
		if d := diagOf(t, err); d.Code != diag.CodeUnknownField || strings.HasSuffix(d.Hint, ", connections, limits") != want {
			t.Errorf("%s\n%v, hint %q", text, err, d.Hint)
		}
	}
	_, _, err := Dir(memWith(t, map[string]string{"config.yaml": goodConfig, "x.yaml": fn + "conections: { photos: [{}] }\n"}), "rdk")
	errContains(t, err, `did you mean "connections"?`)
}

func TestValidateSettingsEmptyPrefixUsesBareNames(t *testing.T) {
	_, err := ValidateSettings("c.yaml", "", settingsFields, map[string]any{"prefix": "/a", "profile": "nope"})
	if d := diagOf(t, err); d.Field != "profile" {
		t.Errorf("field = %q, want profile", d.Field)
	}
}

// Existing kinds are unchanged: a StringType field without Choices accepts any
// string, and a field without a Default is simply absent.
func TestStringWithoutChoicesAcceptsAnything(t *testing.T) {
	got, err := ValidateSettings("f", "", []schema.Field{{Name: "s", Type: schema.StringType, Description: "d", Example: "e"}},
		map[string]any{"s": "anything"})
	if err != nil || got["s"] != "anything" {
		t.Fatalf("got %#v, %v", got, err)
	}
	got, err = ValidateSettings("f", "", []schema.Field{{Name: "s", Type: schema.StringType, Description: "d", Example: "e"}}, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if _, present := got["s"]; present {
		t.Error("absent field without default was added")
	}
}

func TestChoicesAlsoBindIdentifierFields(t *testing.T) {
	f := []schema.Field{{Name: "id", Type: schema.IdentifierType, Description: "d", Example: "a", Choices: []string{"a", "b"}}}
	if _, err := ValidateSettings("f", "", f, map[string]any{"id": "a"}); err != nil {
		t.Fatal(err)
	}
	_, err := ValidateSettings("f", "", f, map[string]any{"id": "c"})
	if d := diagOf(t, err); d.Code != diag.CodeFieldNotInChoices {
		t.Errorf("code = %q, want field-not-in-choices", d.Code)
	}
}

func intp2(n int) *int { return &n }

func TestFieldProblemsDetectsIncoherence(t *testing.T) {
	ok := schema.Field{Name: "a", Type: schema.StringType, Description: "d", Example: "e"}
	bad := map[string]schema.Field{
		"required and default": {Name: "a", Type: schema.StringType, Description: "d", Example: "e", Required: true, Default: "x"},
		"default not in choices": {Name: "a", Type: schema.StringType, Description: "d", Example: "e",
			Choices: []string{"x", "y"}, Default: "z"},
		"default wrong type": {Name: "a", Type: schema.IntType, Description: "d", Example: "1", Default: "x"},
		"default out of range": {Name: "a", Type: schema.IntType, Description: "d", Example: "1",
			Max: intp2(5), Default: 9},
		"bool default that is a string": {Name: "a", Type: schema.BoolType, Description: "d", Example: "true", Default: "true"},
		"choices on bool":               {Name: "a", Type: schema.BoolType, Description: "d", Example: "true", Choices: []string{"true"}},
		"choices on int":                {Name: "a", Type: schema.IntType, Description: "d", Example: "1", Choices: []string{"1"}},
		"words on a string":             {Name: "a", Type: schema.StringType, Description: "d", Example: "e", Words: []string{"never"}},
		"words for a list of numbers":   {Name: "a", Type: schema.ListType, Description: "d", Example: "e", Words: []string{"all"}, Item: &schema.Field{Type: schema.IntType, Description: "d", Example: "1"}},
		"entry on a string": {Name: "a", Type: schema.StringType, Description: "d", Example: "e",
			Entry: []schema.Field{{Name: "b", Type: schema.IntType, RdkDefault: 1}}},
		"entry without rdk's own value": {Name: "a", Type: schema.IdentifierType, Description: "d", Example: "e",
			Entry: []schema.Field{{Name: "b", Type: schema.IntType}}},
		"a setting that counts for nothing": {Name: "a", Type: schema.IdentifierType, Description: "d", Example: "e",
			Entry: []schema.Field{{Name: "b", Type: schema.IntType, RdkDefault: 1, When: &schema.When{Setting: "c", Is: "d"}}}},
		"a required setting in an entry": {Name: "a", Type: schema.IdentifierType, Description: "d", Example: "e",
			Entry: []schema.Field{{Name: "b", Type: schema.IntType, Required: true}}},
		"named connections": {Name: "connections", Type: schema.StringType, Description: "d", Example: "e"},
	}
	for name, f := range bad {
		if got := fieldProblems("fake", []schema.Field{f}); len(got) != 1 {
			t.Errorf("%s: problems = %v, want exactly one", name, got)
		}
	}
	good := schema.Field{Name: "p", Type: schema.StringType, Description: "d", Example: "e", Choices: []string{"x"}, Default: "x"}
	if got := fieldProblems("fake", []schema.Field{ok, good}); len(got) != 0 {
		t.Errorf("good fields: problems = %v", got)
	}
}

// Every real kind's fields, and every real offer's settings, must be coherent:
// a bad Default would otherwise surface as an error blaming the user.
func TestRegisteredFieldsAreCoherent(t *testing.T) {
	for _, k := range kind.All() {
		for _, p := range fieldProblems(k.Name(), k.Schema().Fields) {
			t.Error(p)
		}
		for _, p := range fieldProblems(k.Name()+" connection", k.Schema().ConnectionFields) {
			t.Error(p)
		}
		for _, f := range k.Schema().ConnectionFields {
			if _, own := k.Schema().Field(f.Name); own || len(f.Entry) == 0 {
				t.Errorf("%s: the connection's field %s names no entry of a policy, or is a definition's field too", k.Name(), f.Name)
			}
		}
		for _, p := range fieldProblems(k.Name()+" connection to a function", k.Schema().CallFields) {
			t.Error(p)
		}
		for _, f := range k.Schema().CallFields {
			_, connected := k.(kind.FunctionConnector)
			if _, own := k.Schema().Field(f.Name); own || f.Needs != "" || !connected {
				t.Errorf("%s: %s of the connection to a function is a definition's field too, or needs one, or the kind connects to no function", k.Name(), f.Name)
			}
		}
		if o, ok := k.(kind.Offerer); ok {
			for _, offers := range kind.OffersOf(o) {
				for _, p := range fieldProblems(k.Name()+" offer", offers.Settings) {
					t.Error(p)
				}
			}
		}
	}
}

func TestConnectionLineSurvivesAnchor(t *testing.T) {
	defs, err := parseConsumer(t, "connections: &c\n  photos: [{}]\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range defs {
		if d.Name == "thumb" && (len(d.Connections) != 1 || d.Connections[0].Line != 4) {
			t.Errorf("Connections = %#v, want line 4", d.Connections)
		}
	}
}

// fieldProblems lists the ways a field list is incoherent. It is shared by the
// registry test and its own negative test.
func fieldProblems(owner string, fields []schema.Field) []string {
	var out []string
	for _, f := range fields {
		bad := func(format string, args ...any) {
			out = append(out, owner+": field "+f.Name+": "+fmt.Sprintf(format, args...))
		}
		if f.Planned {
			// Refused whatever its value, so the rest says nothing yet.
			if f.Required || f.Default != nil {
				bad("is Planned, so it can be neither Required nor have a Default")
			}
			continue
		}
		if f.Name == connectionsField {
			bad("the name %q is reserved and would be silently stripped", connectionsField)
		}
		if f.Required && f.Type == schema.ObjectType && !hasRequired(f.Fields) {
			bad("is a Required object whose nested fields are all optional, so an absent object is made present and Required can never fire")
		}
		if f.Required && f.Default != nil {
			bad("is Required and has a Default, which can never apply")
		}
		if len(f.Choices) > 0 && f.Type != schema.StringType && f.Type != schema.IdentifierType && f.Type != schema.TypeRefType {
			bad("has Choices but type %q does not use them", f.Type)
		}
		if len(f.IntChoices) > 0 && f.Type != schema.IntType {
			bad("has IntChoices but type %q does not use them", f.Type)
		}
		if len(f.Words) > 0 && f.Type != schema.IntType && (f.Type != schema.ListType || f.Item == nil || f.Item.Type != schema.StringType) {
			bad("has Words but type %q does not use them", f.Type)
		}
		if len(f.Entry) > 0 && f.Type != schema.IdentifierType {
			bad("has an Entry, whose name is an identifier, and not of type %q", f.Type)
		}
		for _, e := range f.Entry {
			if w := e.When; w != nil && !slices.ContainsFunc(f.Entry, func(o schema.Field) bool {
				return o.Name == w.Setting && slices.Contains(o.Choices, w.Is+w.Not) && (w.Is == "") != (w.Not == "") && o.RdkDefault != nil && o.When == nil
			}) {
				bad("its entry's %s counts only where %s, which cannot be", e.Name, w)
			}
			if e.Required && (e.When == nil || e.RdkDefault != nil) {
				bad("its entry's %s is Required, which is only for a setting with When and no RdkDefault", e.Name)
			}
			if e.RdkDefault == nil && !e.Required {
				bad("its entry's %s has no RdkDefault, for where no entry says anything", e.Name)
			}
		}
		out = append(out, fieldProblems(owner+": field "+f.Name, f.Entry)...)
		if f.Pattern != "" {
			if _, err := regexp.Compile(f.Pattern); err != nil {
				bad("pattern does not compile: %v", err)
			}
			if f.PatternHint == "" {
				bad("has a Pattern but no PatternHint")
			}
			if f.Type != schema.StringType {
				bad("Pattern applies only to StringType, not %q", f.Type)
			}
		} else if f.PatternHint != "" {
			bad("has a PatternHint but no Pattern")
		}
		if f.ByType && f.Type != schema.ListType && f.Type != schema.StringType && f.Type != schema.BoolType && (f.Type != schema.MapType || f.Item == nil || f.Item.Type != schema.ScalarType && f.Item.Type != schema.ListType) {
			bad("ByType applies only to a list, true or false, a map of scalars or lists, a string that only rdk uses, the settings of a list's objects, and the scalars of a map's, not %q", f.Type)
		}
		if f.EntriesIn != "" && len(f.Entry) == 0 {
			bad("has EntriesIn and no Entry")
		}
		if f.Needs != "" && (f.Required || f.Default != nil || !slices.ContainsFunc(fields, func(o schema.Field) bool { return o.Name == f.Needs })) {
			bad("needs %q, so it can be neither Required nor have a Default, and that has to be another field", f.Needs)
		}
		if f.RejectNumber && f.Type != schema.StringType {
			bad("RejectNumber applies only to StringType, not %q", f.Type)
		}
		switch {
		case f.Type == schema.ObjectType && len(f.Fields) == 0:
			bad("is an object with no Fields")
		case f.Type != schema.ObjectType && len(f.Fields) > 0:
			bad("has Fields but type %q is not an object", f.Type)
		case f.Type == schema.ObjectType:
			out = append(out, fieldProblems(owner+": field "+f.Name, f.Fields)...)
		}
		switch {
		case f.Type == schema.ListType && (f.Item == nil || !slices.Contains([]schema.FieldType{schema.StringType, schema.IdentifierType, schema.IntType, schema.ObjectType}, f.Item.Type)):
			bad("is a list whose Item is missing or not a string, number or object type")
		case f.Type == schema.ListType && f.Unique && f.Item.Type != schema.StringType && f.Item.Type != schema.IdentifierType:
			bad("is Unique, which is only for a list of strings")
		case f.Type == schema.ListType && f.ByType && f.Item.Type != schema.StringType && f.Item.Type != schema.IdentifierType:
			bad("is ByType, which is only for a list of strings")
		case f.Type == schema.MapType && f.Item != nil && f.Item.Type == schema.ListType:
			out = append(out, fieldProblems(owner+": field "+f.Name, []schema.Field{*f.Item})...)
		case f.Type == schema.MapType && (f.Item == nil || (f.Item.Type != schema.StringType && f.Item.Type != schema.IdentifierType && f.Item.Type != schema.IntType && f.Item.Type != schema.BoolType && f.Item.Type != schema.ScalarType && f.Item.Type != schema.ObjectType)):
			bad("is a map whose Item is missing or not a string, number, bool, scalar, list or object type")
		case f.Type != schema.ListType && f.Type != schema.MapType && f.Item != nil:
			bad("has an Item but type %q is neither a list nor a map", f.Type)
		case f.Type == schema.MapType:
			if f.Item.Type == schema.ObjectType { // a setting of its objects can be a plain value by type
				item := *f.Item
				item.Fields = slices.Clone(item.Fields)
				for i := range item.Fields {
					item.Fields[i].ByType = item.Fields[i].ByType && item.Fields[i].Type != schema.ScalarType
				}
				f.Item = &item
			}
			out = append(out, fieldProblems(owner+": field "+f.Name, []schema.Field{*f.Item})...)
		case f.Type == schema.ListType:
			if f.Item.Type == schema.ObjectType {
				// settings.readVariables finds the items by such a field, and ModuleCall gets
				// only what is one.
				item := *f.Item
				item.Fields = slices.Clone(item.Fields)
				byType := 0
				for i := range item.Fields {
					if item.Fields[i].ByType && item.Fields[i].Type == schema.StringType {
						item.Fields[i].ByType = false
						byType++
					}
				}
				if byType > 0 && byType < len(item.Fields) {
					bad("is a list of objects with some settings that are ByType and others that are not")
				}
				f.Item = &item
			}
			out = append(out, fieldProblems(owner+": field "+f.Name, []schema.Field{*f.Item})...)
		}
		if f.Default != nil {
			probe := f
			probe.Required = false
			if _, err := ValidateSettings("probe", "", []schema.Field{probe}, map[string]any{}); err != nil {
				bad("its Default is invalid: %v", err)
			}
		}
	}
	return out
}

func TestFieldProblemsFlagsPatternOnANonString(t *testing.T) {
	bad := []schema.Field{{Name: "n", Type: schema.IdentifierType, Pattern: "^a$", PatternHint: "a"}}
	if got := fieldProblems("k", bad); len(got) != 1 || !strings.Contains(got[0], "Pattern applies only to StringType") {
		t.Fatalf("problems = %v", got)
	}
	ok := []schema.Field{{Name: "s", Type: schema.StringType, Pattern: "^a$", PatternHint: "a"}}
	if got := fieldProblems("k", ok); len(got) != 0 {
		t.Fatalf("problems = %v", got)
	}
}
