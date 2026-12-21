package parse

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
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
func (fakeConsumer) KeyValueLimit() int               { return 0 }
func (fakeConsumer) ConnectionInputs([]offer.Rendered) (map[string]any, error) {
	return nil, nil
}

var _ kind.Consumer = fakeConsumer{}

// withFakeConsumer makes "fake-consumer" a known kind for one test.
func withFakeConsumer(t *testing.T) {
	t.Helper()
	orig := lookupKind
	lookupKind = func(name string) (kind.Kind, bool) {
		if name == "fake-consumer" {
			return fakeConsumer{}, true
		}
		return orig(name)
	}
	t.Cleanup(func() { lookupKind = orig })
}

func parseConsumer(t *testing.T, body string) ([]Definition, error) {
	t.Helper()
	withFakeConsumer(t)
	defs, _, err := Dir(memWith(t, map[string]string{
		"config.yaml": goodConfig,
		"c.yaml":      "kind: fake-consumer\nname: thumb\n" + body,
	}), "rdk")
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
		{"second entry not a mapping", "connections:\n  photos: [{}, x]\n", diag.CodeConnectionMultiple, "connections.photos"},
		{"empty list", "connections:\n  photos: []\n", diag.CodeConnectionEmpty, "connections.photos"},
		{"multiple entries", "connections:\n  photos: [{}, {}]\n", diag.CodeConnectionMultiple, "connections.photos"},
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

func TestConnectionEmptyAndMultipleHints(t *testing.T) {
	_, err := parseConsumer(t, "connections:\n  photos: []\n")
	if h := diagOf(t, err).Hint; !strings.Contains(h, "- {}") {
		t.Errorf("hint %q does not mention `- {}`", h)
	}
	_, err = parseConsumer(t, "connections:\n  photos: [{}, {}]\n")
	if h := diagOf(t, err).Hint; !strings.Contains(h, "not yet supported") {
		t.Errorf("hint %q does not say several entries are not yet supported", h)
	}
}

func TestConnectionsAreTypedAndSorted(t *testing.T) {
	defs, err := parseConsumer(t, "connections:\n  photos:\n    - profile: read-only\n  archive:\n    - {}\n")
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
		{Target: "archive", Settings: map[string]any{}, Line: 6},
		{Target: "photos", Settings: map[string]any{"profile": "read-only"}, Line: 4},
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
			if c.code == diag.CodeUnknownField && !strings.Contains(d.Hint, "valid fields: profile, prefix, n") {
				t.Errorf("hint = %q", d.Hint)
			}
		})
	}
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
