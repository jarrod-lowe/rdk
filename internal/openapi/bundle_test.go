package openapi

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const (
	head30 = "openapi: 3.0.3\n"
	head31 = "openapi: 3.1.0\n"
)

// using is a document in api/ with what comes after its version and its one call, whose answer is the schema.
func using(version, schema, more string) string {
	return version + `info: { title: t, version: "1" }
security: [{ aws: [] }]
x-rdk-function: f
paths:
  /a: { get: { operationId: a, responses: { "200": { description: d, content: { application/json: { schema: ` + schema + ` } } } } } }
components:
  securitySchemes: { aws: { type: http, scheme: aws4-hmac-sha256, x-rdk-auth: iam } }
` + more
}

func parseWith(t *testing.T, document, file string, files map[string]string) (*Document, Problems) {
	t.Helper()
	var in []SchemaFile
	for name, text := range files {
		in = append(in, SchemaFile{Path: "schemas/" + name, Raw: []byte(text)})
	}
	if _, err := ReadSchemas(in); err != nil {
		t.Fatal(err)
	}
	doc, err := ParseWith([]byte(document), file, in)
	var problems Problems
	if err != nil && !errors.As(err, &problems) {
		t.Fatalf("the error is not Problems: %v", err)
	}
	return doc, problems
}

func schemasOf(t *testing.T, published []byte) map[string]any {
	t.Helper()
	var doc struct {
		Components struct{ Schemas map[string]any }
	}
	if err := json.Unmarshal(published, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Components.Schemas
}

// Each keyword that OpenAPI 3.0 has in other words, or not at all. In 3.1 the schema is as it is in the file.
func TestASchemasFileInADocument(t *testing.T) {
	for name, tt := range map[string]struct{ file, v31, v30 string }{
		"texts":       {"type: string\ntitle: T\ndeprecated: true\n$comment: c\nexamples: [a, b]\nx-made-by: me", `{"type":"string","title":"T","deprecated":true,"$comment":"c","examples":["a","b"]}`, `{"type":"string","title":"T","deprecated":true,"example":"a"}`},
		"or null":     {"type: [string, 'null']\nmaxLength: 3", `{"type":["string","null"],"maxLength":3}`, `{"type":"string","nullable":true,"maxLength":3}`},
		"one type":    {"type: [string]", `{"type":["string"]}`, `{"type":"string"}`},
		"const":       {"const: a", `{"const":"a"}`, `{"enum":["a"],"type":"string"}`},
		"a number":    {"const: 3", `{"const":3}`, `{"enum":[3],"type":"integer"}`},
		"enum":        {"enum: [a, null]", `{"enum":["a",null]}`, `{"enum":["a",null],"type":"string","nullable":true}`},
		"limits":      {"type: number\nexclusiveMinimum: 1\nmaximum: 5\nexclusiveMaximum: 9", `{"type":"number","exclusiveMinimum":1,"maximum":5,"exclusiveMaximum":9}`, `{"type":"number","minimum":1,"exclusiveMinimum":true,"maximum":5}`},
		"both limits": {"type: number\nminimum: 1\nexclusiveMinimum: 1", `{"type":"number","minimum":1,"exclusiveMinimum":1}`, `{"type":"number","minimum":1,"exclusiveMinimum":true}`},
		"large limits": {"type: integer\nminimum: 36028797018963970\nexclusiveMinimum: 36028797018963968\nmaximum: 36028797018963980\nexclusiveMaximum: 36028797018963982",
			`{"type":"integer","minimum":36028797018963970,"exclusiveMinimum":36028797018963968,"maximum":36028797018963980,"exclusiveMaximum":36028797018963982}`,
			`{"type":"integer","minimum":36028797018963970,"maximum":36028797018963980}`},
		"anything":   {"type: array\nitems: true", `{"type":"array","items":true}`, `{"type":"array","items":{}}`},
		"a map":      {"type: object\nadditionalProperties: { type: [integer, 'null'] }", `{"type":"object","additionalProperties":{"type":["integer","null"]}}`, `{"type":"object","additionalProperties":{"type":"integer","nullable":true}}`},
		"closed":     {"type: object\nadditionalProperties: false", `{"type":"object","additionalProperties":false}`, `{"type":"object","additionalProperties":false}`},
		"a choice":   {"oneOf: [{ const: a, description: A }, { const: b }]", `{"oneOf":[{"const":"a","description":"A"},{"const":"b"}]}`, `{"enum":["a","b"],"type":"string"}`},
		"or nothing": {"anyOf: [{ const: a }, { type: 'null' }]", `{"anyOf":[{"const":"a"},{"type":"null"}]}`, `{"enum":["a",null],"type":"string","nullable":true}`},
		"text or null": {"anyOf: [{ type: string, enum: [a] }, { type: 'null' }]",
			`{"anyOf":[{"type":"string","enum":["a"]},{"type":"null"}]}`, `{"type":"string","enum":["a",null],"nullable":true}`},
		"another or null": {"oneOf: [{ $ref: other.yaml }, { type: 'null' }]",
			`{"oneOf":[{"$ref":"#/components/schemas/Other"},{"type":"null"}]}`, `{"allOf":[{"$ref":"#/components/schemas/Other"}],"nullable":true}`},
		"several": {"allOf: [{ $ref: other.yaml }, { type: object, properties: { b: { const: x } } }]",
			`{"allOf":[{"$ref":"#/components/schemas/Other"},{"type":"object","properties":{"b":{"const":"x"}}}]}`,
			`{"allOf":[{"$ref":"#/components/schemas/Other"},{"type":"object","properties":{"b":{"enum":["x"],"type":"string"}}}]}`},
		"one part": {"allOf: [{ $ref: other.yaml }]", `{"allOf":[{"$ref":"#/components/schemas/Other"}]}`, `{"allOf":[{"$ref":"#/components/schemas/Other"}]}`},
		"another":  {"$ref: other.yaml", `{"$ref":"#/components/schemas/Other"}`, `{"allOf":[{"$ref":"#/components/schemas/Other"}]}`},
		"itself": {"type: object\nproperties: { more: { $ref: '#' }, same: { $ref: thing.yaml } }",
			`{"type":"object","properties":{"more":{"$ref":"#/components/schemas/Thing"},"same":{"$ref":"#/components/schemas/Thing"}}}`,
			`{"type":"object","properties":{"more":{"$ref":"#/components/schemas/Thing"},"same":{"$ref":"#/components/schemas/Thing"}}}`},
		"a text beside": {"type: object\nproperties: { o: { $ref: ./other.yaml, description: O } }",
			`{"type":"object","properties":{"o":{"$ref":"#/components/schemas/Other","description":"O"}}}`,
			`{"type":"object","properties":{"o":{"allOf":[{"$ref":"#/components/schemas/Other"}],"description":"O"}}}`},
		// What looks like a schema, and is only data.
		"data": {"type: object\nexamples: [{ $ref: other.yaml, const: 1 }]", `{"type":"object","examples":[{"$ref":"other.yaml","const":1}]}`, `{"type":"object","example":{"$ref":"other.yaml","const":1}}`},
	} {
		files := map[string]string{"thing.yaml": "$schema: https://json-schema.org/draft/2020-12/schema\ndescription: d\n" + tt.file + "\n",
			"other.yaml": "$schema: https://json-schema.org/draft/2020-12/schema\ndescription: o\ntype: object\nproperties: { a: { type: string } }\n"}
		for version, want := range map[string]string{head31: tt.v31, head30: tt.v30} {
			doc, problems := parseWith(t, using(version, "{ $ref: ../schemas/thing.yaml }", ""), "api/openapi.yaml", files)
			if len(problems) > 0 {
				t.Errorf("%s, %s: %v", name, version, problems)
				continue
			}
			var wants any
			if err := json.Unmarshal([]byte(strings.Replace(want, "{", `{"description":"d",`, 1)), &wants); err != nil {
				t.Fatal(name, err)
			}
			if got := schemasOf(t, doc.Published)["Thing"]; !reflect.DeepEqual(got, wants) {
				t.Errorf("%s, %s:\ngot  %v\nwant %v", name, version, got, wants)
			}
			if strings.Contains(string(doc.Lint.Copy), `"$schema"`) {
				t.Errorf("%s, %s: the copy for the check has $schema", name, version)
			}
			for _, outside := range []string{".yaml", "$schema", "x-"} {
				if name != "data" && strings.Contains(string(doc.Published), outside) {
					t.Errorf("%s, %s: the published document has %q:\n%s", name, version, outside, doc.Published)
				}
			}
			// Another project can read it (kind: external-api).
			if again, err := Canonical(doc.Published, "https://example.com/openapi.json"); err != nil || string(again.Published) != string(doc.Published) {
				t.Errorf("%s, %s: the published document is not one that rdk reads as it is: %v", name, version, err)
			}
		}
	}
}

func TestPartsOfASchemasFile(t *testing.T) {
	files := map[string]string{"thing.yaml": "description: d\ntype: object\nproperties:\n  a: { $ref: '#/$defs/size' }\n  b: { $ref: '#/$defs/size', description: B }\n  c: { $ref: '#/properties/a' }\n$defs:\n  size: { $ref: '#/$defs/plain/items' }\n  plain: { type: array, items: { const: 1 } }\n"}
	doc, problems := parseWith(t, using(head30, "{ $ref: ../schemas/thing.yaml }", ""), "api/openapi.yaml", files)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	got, _ := json.Marshal(schemasOf(t, doc.Published))
	const want = `{"Thing":{"description":"d","properties":{"a":{"$ref":"#/components/schemas/Thing.size"},"b":{"allOf":[{"$ref":"#/components/schemas/Thing.size"}],"description":"B"},"c":{"$ref":"#/components/schemas/Thing.properties.a"}},"type":"object"},` +
		`"Thing.plain.items":{"enum":[1],"type":"integer"},"Thing.properties.a":{"$ref":"#/components/schemas/Thing.size"},"Thing.size":{"$ref":"#/components/schemas/Thing.plain.items"}}`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	doc, problems = parseWith(t, using(head31, "{ $ref: ../schemas/thing.yaml }", ""), "api/openapi.yaml", files)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	if !strings.Contains(string(doc.Published), `"#/components/schemas/Thing/$defs/size"`) {
		t.Errorf("3.1 keeps $defs:\n%s", doc.Published)
	}
}

// Wherever a schema can be, and wherever the document is.
func TestWhereADocumentNamesAFile(t *testing.T) {
	files := map[string]string{"thing.yaml": "description: d\ntype: string\n", "unused.yaml": "description: u\ntype: string\n"}
	document := `openapi: 3.1.0
info: { title: t, version: "1" }
security: [{ aws: [] }]
x-rdk-function: f
paths:
  /{p}:
    parameters: [{ name: p, in: path, required: true, schema: { $ref: UP } }]
    post:
      operationId: a
      parameters: [{ $ref: "#/components/parameters/Q" }]
      requestBody: { content: { application/json: { schema: { type: object, properties: { a: { $ref: UP }, b: { type: array, items: { $ref: UP } }, c: { type: object, additionalProperties: { $ref: UP } }, d: { anyOf: [{ $ref: UP }, { type: "null" }] } } } } } }
      responses: { "200": { description: d, headers: { H: { schema: { $ref: UP } } }, content: { application/json: { schema: { $ref: "#/components/schemas/Own" } } } } }
components:
  parameters: { Q: { name: q, in: query, schema: { $ref: UP } } }
  schemas: { Own: { $ref: UP }, Thing: { $ref: UP } }
  securitySchemes: { aws: { type: http, scheme: aws4-hmac-sha256, x-rdk-auth: iam } }
`
	for file, up := range map[string]string{"api/openapi.yaml": "../schemas/", "openapi.yaml": "schemas/", "a/b/c.yaml": "../../schemas/", "api/o.yaml": "./../schemas/"} {
		doc, problems := parseWith(t, strings.ReplaceAll(document, "UP", up+"thing.yaml"), file, files)
		if len(problems) > 0 {
			t.Errorf("%s: %v", file, problems)
			continue
		}
		if got, _ := json.Marshal(schemasOf(t, doc.Published)); string(got) != `{"Own":{"$ref":"#/components/schemas/Thing"},"Thing":{"description":"d","type":"string"}}` {
			t.Errorf("%s: %s", file, got)
		}
		if !reflect.DeepEqual(doc.Shared, map[string]string{"Thing": "thing"}) || !slices.Equal(doc.SchemaFiles, []string{"schemas/thing.yaml"}) {
			t.Errorf("%s: the document uses %v, in %v", file, doc.Shared, doc.SchemaFiles)
		}
		if at := doc.Schemas["Thing"].At; at.File != "schemas/thing.yaml" || at.Line != 1 {
			t.Errorf("%s: the schema is at %+v", file, at)
		}
	}
	// One with none of them has no copy for the check.
	if doc, err := Parse([]byte(using(head31, "{ type: string }", "")), "api/openapi.yaml"); err != nil || doc.Lint != nil || len(doc.Shared) > 0 {
		t.Errorf("got %+v, %v", doc, err)
	}
}

func TestWrongUseOfAFile(t *testing.T) {
	files := map[string]string{"address.yaml": addressFile, "order.yaml": "description: d\ntype: object\nproperties:\n  to: { $ref: address.yaml }\n  size: { $ref: '#/$defs/n' }\n$defs: { n: { type: integer } }\n"}
	const from = "api/openapi.yaml"
	for name, tt := range map[string]struct {
		document, file string
		rule           Rule
		line           int
		says           string
	}{
		"no such file":       {using(head31, "{ $ref: ../schemas/adress.yaml }", ""), from, RuleReference, 6, "did you mean ../schemas/address.yaml?"},
		"another ending":     {using(head31, "{ $ref: ../schemas/address.json }", ""), from, RuleReference, 6, "did you mean ../schemas/address.yaml?"},
		"nothing like it":    {using(head31, "{ $ref: ../schemas/customer.yaml }", ""), from, RuleReference, 6, `there is no schema in a file "schemas/customer.yaml"`},
		"a part":             {using(head31, "{ $ref: '../schemas/address.yaml#/properties/city' }", ""), from, RuleReference, 6, "is a part of a schema's file"},
		"another directory":  {using(head31, "{ $ref: schemas/address.yaml }", ""), from, RuleReference, 6, "leads out of the document"},
		"out of the project": {using(head31, "{ $ref: ../../schemas/address.yaml }", ""), from, RuleReference, 6, "leads out of the document"},
		"an address":         {using(head31, "{ $ref: 'https://example.com/schemas/address.yaml' }", ""), from, RuleReference, 6, "only a schema can be in another file"},
		"from the root":      {using(head31, "{ $ref: /schemas/address.yaml }", ""), from, RuleReference, 6, "leads out of the document"},
		"no schema's place":  {using(head31, "{ type: string }", "  responses: { A: { $ref: ../schemas/address.yaml } }\n"), from, RuleReference, 9, "something else has to be here"},
		"the name is taken":  {using(head31, "{ $ref: ../schemas/address.yaml }", "  schemas:\n    Address: { type: string }\n"), from, RuleName, 10, "the document has another with that name"},
		"by what it uses":    {using(head31, "{ $ref: ../schemas/order.yaml }", "  schemas:\n    Address: { type: string }\n"), from, RuleName, 10, "schemas/address.yaml gets the name Address here"},
		"a part's name":      {using(head30, "{ $ref: ../schemas/order.yaml }", "  schemas:\n    Order.n: { type: string }\n"), from, RuleName, 10, "a part of schemas/order.yaml gets the name Order.n"},
		"a copy's name":      {using(head31, "{ type: object, properties: { a: { $ref: '#/components/schemas/Address' }, b: { $ref: ../schemas/address.yaml } } }", ""), from, RuleReference, 6, "name its file in schemas/"},
		"a lost text":        {using(head31, "{ $ref: '#/components/schemas/Address' }", "  schemas:\n    Address:\n      $ref: ../schemas/address.yaml\n      description: Mine\n"), from, RuleReference, 12, "is lost"},
		"beside it in 3.0":   {using(head30, "{ $ref: ../schemas/address.yaml, description: d }", ""), from, RuleUnsupported, 6, "beside a $ref"},
	} {
		doc, problems := parseWith(t, tt.document, from, files)
		if doc != nil || len(problems) != 1 {
			t.Errorf("%s: %d problems, want 1: %v", name, len(problems), problems)
			continue
		}
		p := problems[0]
		if p.Rule != tt.rule || p.File != tt.file || p.Line != tt.line || !strings.Contains(strings.ToLower(p.String()), strings.ToLower(tt.says)) {
			t.Errorf("%s: %+v, want %s on line %d of %s with %q", name, p, tt.rule, tt.line, tt.file, tt.says)
		}
	}
}

// What only a document's schema may not have is in the file of the schema.
func TestAMistakeInAFileIsThere(t *testing.T) {
	_, problems := parseWith(t, using(head31, "{ $ref: ../schemas/thing.yaml }", ""), "api/openapi.yaml",
		map[string]string{"thing.yaml": "description: d\ntype: object\nproperties:\n  a:\n    type: string\n    x-amazon-thing: 1\n"})
	if len(problems) != 1 || problems[0].File != "schemas/thing.yaml" || problems[0].Line != 6 || problems[0].Field != "properties.a.x-amazon-thing" {
		t.Errorf("got %+v", problems)
	}
}

func TestTheCopyForTheCheck(t *testing.T) {
	doc, problems := parseWith(t, using(head30, "{ $ref: ../schemas/thing.yaml }", ""), "api/openapi.yaml",
		map[string]string{"thing.yaml": "description: a < b\ntype: object\nx-lint-ignore: some-rule\nproperties:\n  a:\n    const: x\n  b:\n    $ref: '#'\n    description: again\n"})
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	places := strings.Split(strings.TrimSuffix(string(doc.Lint.Places), "\n"), "\n")
	lines := strings.Split(strings.TrimSuffix(string(doc.Lint.Copy), "\n"), "\n")
	if len(places) != len(lines)+2 || !strings.HasPrefix(places[0], "sha256 ") || strings.Contains(string(doc.Lint.Places), "=") || !strings.HasSuffix(places[1], " schemas/thing.yaml") {
		t.Fatalf("%d lines with %d places:\n%s", len(lines), len(places), doc.Lint.Places)
	}
	for text, want := range map[string]string{`"operationId": "a"`: "api/openapi.yaml:6", `"description": "a < b"`: "schemas/thing.yaml:1", `"x"`: "schemas/thing.yaml:6",
		`"enum": [`: "schemas/thing.yaml:6", `"some-rule"`: "schemas/thing.yaml:3", `"no-unnecessary-combinator"`: "schemas/thing.yaml:7", `"x-rdk-auth": "iam"`: "api/openapi.yaml:8"} {
		i := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, text) })
		if i < 0 || places[i+2] != want {
			t.Errorf("%s is on line %d, which is from %s, want %s\n%s", text, i+1, places[max(i, 0)+2], want, doc.Lint.Copy)
		}
	}
	if again, _ := parseWith(t, using(head30, "{ $ref: ../schemas/thing.yaml }", ""), "api/openapi.yaml",
		map[string]string{"thing.yaml": "description: a < b\ntype: object\nx-lint-ignore: some-rule\nproperties:\n  a:\n    const: x\n  b:\n    $ref: '#'\n    description: again\n"}); string(again.Lint.Copy) != string(doc.Lint.Copy) || string(again.Published) != string(doc.Published) {
		t.Error("the same files give another document")
	}
}
