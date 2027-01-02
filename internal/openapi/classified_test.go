package openapi

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// told is the classifications in some schemas: each with its line, and the class that is around it.
func told(doc *Document, schemas ...*Schema) []string {
	var out []string
	for _, c := range doc.ClassesIn(schemas...) {
		in := "-"
		if c.In != nil {
			in = c.In.Class
		}
		out = append(out, fmt.Sprintf("%s:%d %s in %s", strings.TrimPrefix(c.At.File, "schemas/"), c.At.Line, c.Class, in))
	}
	return out
}

func TestTheClassificationsOfASchema(t *testing.T) {
	const address = "description: Where\nx-rdk-data-classification: protected\ntype: object\nproperties:\n  city: { type: string, x-rdk-data-classification: internal }\n"
	for name, tc := range map[string]struct {
		text string
		want []string
	}{
		"none":             {"type: string", nil},
		"the whole":        {"x-rdk-data-classification: secret\ntype: string", []string{"a.yaml:2 secret in -"}},
		"only a field":     {"type: object\nproperties:\n  b: { type: string, x-rdk-data-classification: secret }", []string{"a.yaml:4 secret in -"}},
		"both":             {"type: object\nx-rdk-data-classification: one\nproperties:\n  b: { type: string, x-rdk-data-classification: two }", []string{"a.yaml:3 one in -", "a.yaml:5 two in one"}},
		"another schema":   {"type: object\nproperties:\n  b: { $ref: address.yaml }", []string{"address.yaml:2 protected in -", "address.yaml:5 internal in protected"}},
		"one that says it": {"type: object\nproperties:\n  b: { $ref: address.yaml, x-rdk-data-classification: secret }", []string{"a.yaml:4 secret in -", "address.yaml:2 protected in secret", "address.yaml:5 internal in protected"}},
		"a list": {"type: array\nx-rdk-data-classification: secret\nitems:\n  type: array\n  items: { type: string, x-rdk-data-classification: internal }",
			[]string{"a.yaml:3 secret in -", "a.yaml:6 internal in secret"}},
		"a map":       {"type: object\nadditionalProperties: { type: string, x-rdk-data-classification: internal }", []string{"a.yaml:3 internal in -"}},
		"itself":      {"type: object\nx-rdk-data-classification: one\nproperties:\n  b: { type: array, x-rdk-data-classification: two, items: { $ref: a.yaml } }", []string{"a.yaml:3 one in -", "a.yaml:5 two in one", "a.yaml:3 one in two"}},
		"a part":      {"x-rdk-data-classification: one\ntype: object\nproperties:\n  b: { $ref: '#/$defs/c', x-rdk-data-classification: two }\n$defs:\n  c: { type: string, x-rdk-data-classification: three }", []string{"a.yaml:2 one in -", "a.yaml:5 two in one", "a.yaml:7 three in two"}},
		"one or null": {"anyOf: [{ $ref: address.yaml }, { type: 'null' }]\nx-rdk-data-classification: secret", []string{"a.yaml:3 secret in -", "address.yaml:2 protected in secret", "address.yaml:5 internal in protected"}},
		"put together": {"x-rdk-data-classification: one\nallOf:\n  - $ref: address.yaml\n  - type: object\n    properties: { b: { type: string } }\n  - $ref: '#/$defs/c'\n    x-rdk-data-classification: two\n$defs:\n  c: { type: object, x-rdk-data-classification: three, properties: { d: { type: string, x-rdk-data-classification: four } } }",
			[]string{"a.yaml:2 one in -", "address.yaml:2 protected in one", "a.yaml:8 two in one", "a.yaml:10 three in two", "address.yaml:5 internal in protected", "a.yaml:10 four in three"}},
	} {
		t.Run(name, func(t *testing.T) {
			doc, problems := readFiles(t, map[string]string{"address.yaml": address, "a.yaml": "description: A\n" + tc.text + "\n"})
			if len(problems) > 0 {
				t.Fatal(problems)
			}
			if got := told(doc, doc.Schemas["a"]); !slices.Equal(got, tc.want) {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

// A call says of which classification it is, and its schemas do too. What the API publishes has neither, and the copy for the
// code check has both.
func TestTheClassificationsInADocument(t *testing.T) {
	for _, version := range []string{"3.0.3", "3.1.0"} {
		t.Run(version, func(t *testing.T) {
			raw := document(version, secure, `  /a:
    post:
      operationId: a
      x-rdk-function: api
      security: [{aws: []}]
      x-rdk-data-classification: internal
      parameters:
        - { name: q, in: query, schema: { type: string, x-rdk-data-classification: one } }
      requestBody:
        content:
          application/json: { schema: { $ref: '#/components/schemas/B', x-rdk-data-classification: two } }
      responses:
        "200":
          description: Done
          headers: { X-A: { schema: { type: string, x-rdk-data-classification: three } } }
          content: { application/json: { schema: { $ref: '../schemas/address.yaml' } } }`,
				"  schemas:\n    B: { type: object, x-rdk-data-classification: four, properties: { to: { $ref: '../schemas/address.yaml', x-rdk-data-classification: five } } }")
			doc, err := ParseWith([]byte(raw), "api/a.yaml", []SchemaFile{{Path: "schemas/address.yaml",
				Raw: []byte("description: Where\nx-rdk-data-classification: protected\ntype: object\nproperties: { city: { type: string }, other: { $ref: address.yaml, x-rdk-data-classification: six } }\n")}})
			if err != nil {
				t.Fatal(err)
			}
			classes := func(schemas []*Schema) string {
				var out []string
				for _, c := range doc.ClassesIn(schemas...) {
					if c.At.Line == 0 || !strings.HasSuffix(c.At.Field, dataKey) || (c.Class == "six" || c.Class == "protected") != (c.At.File == "schemas/address.yaml") {
						t.Errorf("%+v", c)
					}
					out = append(out, c.Class)
				}
				return strings.Join(out, " ")
			}
			if got := classes(doc.Calls[0].Sent()); got != "one two four five protected six protected" {
				t.Errorf("sent: %s", got)
			}
			if got := classes(doc.Calls[0].Answered()); got != "three protected six protected" {
				t.Errorf("answered: %s", got)
			}
			if strings.Contains(string(doc.Published), "classification") {
				t.Errorf("the published document says it: %s", doc.Published)
			}
			for _, class := range []string{"one", "two", "three", "four", "five", "six", "protected"} {
				if !strings.Contains(string(doc.Lint.Copy), `"x-rdk-data-classification": "`+class+`"`) {
					t.Errorf("the copy for the code check does not say %s", class)
				}
			}
		})
	}
}

func TestMistakesInAClassificationOfADocument(t *testing.T) {
	for name, tc := range map[string]struct{ schema, says string }{
		"no name":  {"{ type: string, x-rdk-data-classification: A b }", "not the name of a data classification"},
		"a reason": {"{ type: string, x-rdk-classification-reason: Only the names of apps }", "does nothing in a schema"},
	} {
		t.Run(name, func(t *testing.T) {
			got := problems(t, document("3.1.0", secure, "  /a: {get: "+op("a")+"}", "  schemas:\n    B: "+tc.schema), "api.yaml")
			if len(got) != 1 || got[0].Rule != RuleExtension || !strings.Contains(got[0].Summary, tc.says) || got[0].Line == 0 || got[0].Hint == "" {
				t.Errorf("%+v", got)
			}
		})
	}
}
