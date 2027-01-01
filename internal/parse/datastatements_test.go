package parse

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

const statement = "data_classification: internal, classification_lowered_from: protected, classification_reason: Only the IDs of threads"

func TestAConnectionSaysWhichDataItCarries(t *testing.T) {
	defs, err := parseConsumer(t, "connections:\n  files:\n    - { profile: read-only, "+statement+" }\n    - &all { profile: read-write }\n  more: [ *all, { data_classification: internal, classification_lowered_from: [ protected, health ] } ]\n")
	if err != nil {
		t.Fatal(err)
	}
	c := defs[slices.IndexFunc(defs, func(d Definition) bool { return d.Name == "thumb" })].Connections
	want := &schema.DataStatement{Class: "internal", Reason: "Only the IDs of threads", LoweredFrom: []string{"protected"},
		Place: schema.Place{Line: 4, Field: "connections.files[0].data_classification"}}
	if !reflect.DeepEqual(c[0].Stated, want) || !reflect.DeepEqual(c[0].Settings, map[string]any{"profile": "read-only"}) {
		t.Errorf("%+v, %+v", c[0].Stated, c[0].Settings)
	}
	if c[1].Stated != nil || c[2].Stated != nil {
		t.Error("one that says nothing has a statement")
	}
	if got := c[3].Stated; got == nil || !reflect.DeepEqual(got.LoweredFrom, []string{"protected", "health"}) || len(c[3].Settings) != 0 {
		t.Errorf("%+v", got)
	}
}

func TestMistakesInAStatement(t *testing.T) {
	for name, tc := range map[string]struct {
		entry, code, field, says string
	}{
		"no classification":  {"classification_reason: Only the IDs of threads", diag.CodeMissingField, "data_classification", ""},
		"not a name":         {"data_classification: Not A Name", diag.CodeFieldNotIdentifier, "data_classification", ""},
		"a short reason":     {"data_classification: internal, classification_reason: because", diag.CodeFieldBadFormat, "classification_reason", "10 to 200"},
		"a place to fill in": {"data_classification: internal, classification_reason: <say why this is so>", diag.CodeFieldBadFormat, "classification_reason", "place to fill in"},
		"a hidden sign":      {`data_classification: internal, classification_reason: "Only the \u202e IDs of threads"`, diag.CodeFieldBadFormat, "classification_reason", "one line"},
		"an empty list":      {"data_classification: internal, classification_lowered_from: []", "", "classification_lowered_from", ""},
		"twice in the list":  {"data_classification: internal, classification_lowered_from: [a, a]", "", "classification_lowered_from", ""},
		"misspelt":           {"data_clasification: internal", diag.CodeUnknownField, "data_clasification", `did you mean "data_classification"?`},
		"misspelt reason":    {"data_classification: internal, clasification_reason: Only the IDs", diag.CodeUnknownField, "clasification_reason", `did you mean "classification_reason"?`},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseConsumer(t, "connections:\n  files: [ { "+tc.entry+" } ]\n")
			if err == nil {
				t.Fatal("it is accepted")
			}
			d := diagOf(t, err)
			if tc.code != "" && d.Code != tc.code || !strings.HasPrefix(d.Field, "connections.files[0]."+tc.field) || !strings.Contains(d.Summary, tc.says) || d.Hint == "" {
				t.Errorf("%+v", d.Diagnostic)
			}
		})
	}
}

func parseFunction(t *testing.T, connections string) ([]Definition, error) {
	t.Helper()
	defs, _, err := Dir(memWith(t, map[string]string{
		"config.yaml": goodConfig,
		"f.yaml":      "kind: lambda\nname: redact\ndescription: Takes the names out\n" + connections,
	}), "rdk")
	return defs, err
}

func TestAFunctionSaysWhichDataItsResultIs(t *testing.T) {
	defs, err := parseFunction(t, "connections:\n  files: [ { profile: read-only } ]\n  $output:\n    - { "+statement+" }\n")
	if err != nil {
		t.Fatal(err)
	}
	f := defs[slices.IndexFunc(defs, func(d Definition) bool { return d.Name == "redact" })]
	if len(f.Connections) != 1 || f.Connections[0].Target != "files" {
		t.Errorf("%+v", f.Connections)
	}
	if o := f.Output; o == nil || o.Class != "internal" || o.Reason != "Only the IDs of threads" || o.Line != 6 || o.Field != "connections.$output[0].data_classification" {
		t.Errorf("%+v", o)
	}
}

func TestMistakesInAnOutput(t *testing.T) {
	for name, tc := range map[string]struct{ output, code, says string }{
		"no list":      {"{ data_classification: internal }", diag.CodeBadConnections, "a list with one mapping"},
		"nothing":      {"[]", diag.CodeConnectionEmpty, "no entries"},
		"two":          {"[ { data_classification: internal }, { data_classification: public } ]", diag.CodeConnectionMultiple, "one result"},
		"an empty one": {"[ {} ]", diag.CodeMissingField, "says nothing"},
		"a text":       {"[ internal ]", diag.CodeBadConnections, "a list with one mapping"},
		"a setting":    {"[ { data_classification: internal, profile: read-only } ]", diag.CodeUnknownField, "profile"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseFunction(t, "connections: { $output: "+tc.output+" }\n")
			if err == nil {
				t.Fatal("it is accepted")
			}
			if d := diagOf(t, err); d.Code != tc.code || !strings.Contains(d.Summary, tc.says) || !strings.HasPrefix(d.Field, "connections.$output") || d.At != 4 {
				t.Errorf("%+v", d.Diagnostic)
			}
		})
	}
	_, err := parseConsumer(t, "connections: { $output: [ { data_classification: internal } ] }\n")
	if err == nil {
		t.Fatal("a kind without a result can have one")
	}
	if d := diagOf(t, err); d.Code != diag.CodeBadConnections || !strings.Contains(d.Summary, "the result of a function") {
		t.Errorf("%+v", d.Diagnostic)
	}
}
