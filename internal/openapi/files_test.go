package openapi

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

const addressFile = `$schema: https://json-schema.org/draft/2020-12/schema
description: Where something is delivered
type: object
required: [country]
properties:
  country: { type: string }
  city: { type: string }
`

func readFiles(t *testing.T, files map[string]string) (*Document, Problems) {
	t.Helper()
	var in []SchemaFile
	for path, text := range files {
		in = append(in, SchemaFile{Path: "schemas/" + path, Raw: []byte(text)})
	}
	doc, err := ReadSchemas(in)
	if err == nil {
		return doc, nil
	}
	var problems Problems
	if !errors.As(err, &problems) {
		t.Fatalf("the error is not Problems: %v", err)
	}
	return nil, problems
}

func TestSchemaFiles(t *testing.T) {
	doc, problems := readFiles(t, map[string]string{
		"address.yaml": addressFile,
		"order.yaml": `$schema: https://json-schema.org/draft/2020-12/schema
description: An order
type: object
required: [type, to]
properties:
  type: { const: order }
  to: { $ref: address.yaml }
  from: { $ref: ./address.yaml, description: Who sent it }
  before: { $ref: '#' }
  total: { $ref: '#/$defs/money' }
$defs:
  money: { type: number, minimum: 0 }
`,
		"alias.json": `{"description": "Another name", "$ref": "order.yaml"}`,
	})
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	order := doc.Schemas["order"]
	if order == nil || order.At.File != "schemas/order.yaml" || order.Description != "An order" {
		t.Fatalf("order is %+v", order)
	}
	by := map[string]*Schema{}
	for _, p := range order.Properties {
		by[p.Name] = p.Schema
	}
	if !by["type"].Const || by["type"].Enum[0].Value != "order" || by["type"].Type != TypeString {
		t.Errorf("type is %+v", by["type"])
	}
	if by["to"].Ref != "address" || by["from"].Ref != "address" || by["from"].Description != "Who sent it" || by["before"].Ref != "order" {
		t.Errorf("the references are %+v, %+v and %+v", by["to"], by["from"], by["before"])
	}
	if by["total"].Ref != "" || by["total"].Type != TypeNumber {
		t.Errorf("total is %+v", by["total"])
	}
	if got := by["type"].At; got != (Place{File: "schemas/order.yaml", Line: 6, Field: "properties.type"}) {
		t.Errorf("type is at %+v", got)
	}
	if doc.Schemas["alias"].Ref != "order" {
		t.Errorf("alias is %+v", doc.Schemas["alias"])
	}
}

// A file may say its version whatever else is at its top.
func TestSchemaFilesSayTheirVersion(t *testing.T) {
	for name, rest := range map[string]string{
		"or null":   "anyOf: [{ type: string }, { type: 'null' }]",
		"choice":    "oneOf: [{ const: a }, { const: b }]",
		"one part":  "allOf: [{ $ref: address.yaml }]",
		"merged":    "allOf: [{ $ref: address.yaml }, { type: object, properties: { note: { type: string } } }]",
		"reference": "$ref: address.yaml",
		"values":    "enum: [a, b]",
	} {
		t.Run(name, func(t *testing.T) {
			_, problems := readFiles(t, map[string]string{
				"address.yaml": addressFile,
				"top.yaml":     "$schema: https://json-schema.org/draft/2020-12/schema\ndescription: The top\n" + rest + "\n",
			})
			if len(problems) > 0 {
				t.Fatal(problems)
			}
		})
	}
}

func TestSchemaFilesRefused(t *testing.T) {
	const head = "description: An order\n"
	for name, tc := range map[string]struct {
		text string
		rule Rule
		line int
		says []string
	}{
		"no description":       {"type: string\n", RuleStructure, 1, []string{"no description"}},
		"an empty description": {"description: ' '\ntype: string\n", RuleStructure, 1, []string{"no description"}},
		"another version":      {"$schema: http://json-schema.org/draft-07/schema#\n" + head, RuleStructure, 1, []string{"2020-12 only"}},
		"an id":                {head + "$id: https://example.com/order\ntype: string\n", RuleUnsupported, 2, []string{`"$id"`, "what a $ref means"}},
		"a version inside":     {head + "type: object\nproperties:\n  a:\n    $schema: https://json-schema.org/draft/2020-12/schema\n    type: string\n", RuleUnsupported, 5, []string{"top of the file"}},
		"not a schema":         {"- a\n", RuleStructure, 1, []string{"not a schema"}},
		"a wrong type":         {head + "type: text\n", RuleStructure, 2, []string{"has to be one of"}},
		"a wrong keyword":      {head + "type: object\nproperties:\n  a: { type: string, maxLenght: 3 }\n", RuleUnsupported, 4, []string{"maxLenght"}},
		"a wrong limit":        {head + "type: string\nmaxLength: -1\n", RuleStructure, 3, []string{"0"}},
		"a choice":             {head + "oneOf:\n  - { type: string }\n  - { type: integer }\n", RuleUnsupported, 2, []string{"a schema for each kind"}},
		"no such file":         {head + "type: object\nproperties:\n  to: { $ref: adress.yaml }\n", RuleReference, 4, []string{"adress.yaml", "did you mean address.yaml?"}},
		"another ending":       {head + "$ref: address.json\n", RuleReference, 2, []string{"did you mean address.yaml?"}},
		"a part of a file":     {head + "$ref: address.yaml#/properties/city\n", RuleReference, 2, []string{"part of another file"}},
		"another directory":    {head + "$ref: ../api/address.yaml\n", RuleReference, 2, []string{"not one of the schemas"}},
		"the network":          {head + "$ref: https://example.com/a.yaml\n", RuleReference, 2, []string{"not one of the schemas"}},
		"nothing there":        {head + "$ref: '#/$defs/money'\n", RuleReference, 2, []string{"there is nothing at"}},
		"itself":               {head + "$ref: '#'\n", RuleReference, 1, []string{"leads back to itself"}},
		"beside a $ref":        {head + "$ref: address.yaml\ntype: object\n", RuleUnsupported, 3, []string{"beside a $ref"}},
		"a classification":     {head + "type: object\nproperties:\n  a: { type: string, x-rdk-data-classification: internal }\n", RuleNotYet, 4, []string{"not supported yet"}},
		"a key of rdk's":       {head + "x-rdk-function: api\ntype: string\n", RuleExtension, 2, []string{"x-rdk-function"}},
		"an anchor":            {head + "type: &t string\n", RuleSyntax, 2, []string{"a file of its own"}},
		"twice":                {head + "type: string\ntype: string\n", RuleSyntax, 3, []string{"type"}},
		"a number":             {head + "const: 1.5\n", RuleUnsupported, 2, []string{"fixed values only"}},
		"its own part":         {head + "type: object\nproperties:\n  a: { $ref: '#/$defs/a' }\n$defs:\n  a: { type: array, items: { $ref: '#/$defs/a' } }\n", RuleUnsupported, 6, []string{"a file of its own"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, problems := readFiles(t, map[string]string{"address.yaml": addressFile, "order.yaml": tc.text})
			i := slices.IndexFunc(problems, func(p Problem) bool {
				return p.Rule == tc.rule && !slices.ContainsFunc(tc.says, func(s string) bool { return !strings.Contains(p.Summary+" "+p.Hint, s) })
			})
			if i < 0 {
				t.Fatalf("no such problem in:\n%v", problems)
			}
			if p := problems[i]; p.File != "schemas/order.yaml" || p.Line != tc.line {
				t.Errorf("it is at %s:%d, and should be at schemas/order.yaml:%d", p.File, p.Line, tc.line)
			}
			if all := problems.Error(); strings.Contains(all, "OpenAPI") || strings.Contains(all, "components") {
				t.Errorf("a schema's own file is no OpenAPI document:\n%s", all)
			}
		})
	}
}

// The version of JSON Schema at the top of a file says nothing about the values, so it can be beside anything.
func TestTheVersionIsBesideAChoice(t *testing.T) {
	doc, problems := readFiles(t, map[string]string{
		"address.yaml": addressFile,
		"place.yaml":   "$schema: https://json-schema.org/draft/2020-12/schema\ndescription: A place\noneOf:\n  - { $ref: address.yaml }\n  - { type: 'null' }\n",
		"home.yaml":    "$schema: https://json-schema.org/draft/2020-12/schema\ndescription: A home\nallOf:\n  - { $ref: address.yaml }\n  - { type: object, properties: { floor: { type: integer } } }\n",
		"both.yaml":    "description: Both\nallOf:\n  - { $ref: address.yaml }\n  - { type: object, properties: { floor: { type: integer } } }\n",
	})
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	if home, both := doc.Schemas["home"], doc.Schemas["both"]; len(home.Properties) != 3 || len(both.Properties) != 3 {
		t.Errorf("home is %+v, and both is %+v", home, both)
	}
}

// Other tools have keys of their own, which mean nothing to rdk.
func TestSchemaFilesTakeOtherKeys(t *testing.T) {
	if _, problems := readFiles(t, map[string]string{"a.yaml": "description: A name\ntype: string\nx-owner: us\nx-amazon-thing: 1\n"}); len(problems) > 0 {
		t.Error(problems)
	}
}
