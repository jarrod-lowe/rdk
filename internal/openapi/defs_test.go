package openapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func schemaFiles(files map[string]string) []SchemaFile {
	var in []SchemaFile
	for _, name := range slices.Sorted(maps.Keys(files)) {
		in = append(in, SchemaFile{Path: "schemas/" + name, Raw: []byte(files[name])})
	}
	return in
}

// toShare has every way in which a schema's file can refer to something.
var toShare = map[string]string{
	"address.yaml": addressFile,
	"order.yaml": `$schema: https://json-schema.org/draft/2020-12/schema
description: An order
type: object
required: [type, to]
additionalProperties: false
properties:
  type: { const: order }
  to: { $ref: address.yaml }
  from: { $ref: ./address.yaml, description: Who sent it }
  note: { type: [string, 'null'], maxLength: 20, examples: [{ $ref: address.yaml }] }
  state: { oneOf: [{ const: new, description: Just placed }, { const: done }] }
`,
	"moved.json": `{"description": "A <customer> & their address", "type": "object", "properties": {"zip": {"type": "string", "pattern": "^[0-9]{4}$"}, "after": {"$ref": "address.yaml"}}}`,
	"bill.yaml": `description: A bill
type: object
properties:
  total: { $ref: '#/$defs/money' }
  lines: { type: array, items: { $ref: '#/$defs/a~1line' } }
  first: { $ref: '#/properties/total' }
$defs:
  money: { type: number, minimum: 0.10 }
  a/line: { type: object, properties: { price: { $ref: '#/$defs/money' }, to: { $ref: address.yaml } } }
`,
	"part.yaml":   "description: A part\ntype: object\nproperties:\n  parts: { type: array, items: { $ref: part.yaml } }\n  whole: { $ref: '#' }\n",
	"alias.yaml":  "$schema: https://json-schema.org/draft/2020-12/schema\ndescription: Another name\n$ref: order.yaml\n",
	"secret.yaml": "description: What only this project sends\ntype: object\nproperties:\n  who: { $ref: person.yaml }\n",
	"person.yaml": "description: A person\ntype: object\nproperties:\n  name: { type: string }\n",
}

func TestBundle(t *testing.T) {
	const (
		address = `{"description":"Where something is delivered","type":"object","required":["country"],"properties":{"country":{"type":"string"},"city":{"type":"string"}}}`
		order   = `{"description":"An order","type":"object","required":["type","to"],"additionalProperties":false,"properties":{"type":{"const":"order"},"to":{"$ref":"#/$defs/address"},` +
			`"from":{"$ref":"#/$defs/address","description":"Who sent it"},"note":{"type":["string","null"],"maxLength":20,"examples":[{"$ref":"address.yaml"}]},` +
			`"state":{"oneOf":[{"const":"new","description":"Just placed"},{"const":"done"}]}}}`
		moved = `{"description":"A <customer> & their address","type":"object","properties":{"zip":{"type":"string","pattern":"^[0-9]{4}$"},"after":{"$ref":"#/$defs/address"}}}`
		bill  = `{"description":"A bill","type":"object","properties":{"total":{"$ref":"#/$defs/bill/$defs/money"},"lines":{"type":"array","items":{"$ref":"#/$defs/bill/$defs/a~1line"}},"first":{"$ref":"#/$defs/bill/properties/total"}},` +
			`"$defs":{"money":{"type":"number","minimum":0.1},"a/line":{"type":"object","properties":{"price":{"$ref":"#/$defs/bill/$defs/money"},"to":{"$ref":"#/$defs/address"}}}}}`
		part = `{"description":"A part","type":"object","properties":{"parts":{"type":"array","items":{"$ref":"#/$defs/part"}},"whole":{"$ref":"#/$defs/part"}}}`
	)
	for name, c := range map[string]struct {
		names []string
		want  map[string]string
	}{
		"nothing":                  {nil, map[string]string{}},
		"alone":                    {[]string{"address"}, map[string]string{"address": address}},
		"two share one":            {[]string{"order", "moved"}, map[string]string{"order": order, "moved": moved, "address": address}},
		"one that is a part too":   {[]string{"moved", "address"}, map[string]string{"moved": moved, "address": address}},
		"named twice":              {[]string{"moved", "moved"}, map[string]string{"moved": moved, "address": address}},
		"parts of a file":          {[]string{"bill"}, map[string]string{"bill": bill, "address": address}},
		"one that contains itself": {[]string{"part"}, map[string]string{"part": part}},
		"another name":             {[]string{"alias"}, map[string]string{"alias": `{"$ref":"#/$defs/order","description":"Another name"}`, "order": order, "address": address}},
	} {
		t.Run(name, func(t *testing.T) {
			defs, err := Bundle(schemaFiles(toShare), c.names, "")
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]string{}
			for name, raw := range defs {
				got[name] = string(raw)
			}
			if !maps.Equal(got, c.want) {
				t.Errorf("got\n%v\nwant\n%v", got, c.want)
			}
		})
	}
}

// Whoever reads the file makes files of it again, one for each schema, and ReadSchemas finds the same in them.
func TestBundledSchemasCanBeReadAgain(t *testing.T) {
	defs, err := Bundle(schemaFiles(toShare), []string{"order", "moved", "bill", "part", "alias"}, "")
	if err != nil {
		t.Fatal(err)
	}
	written, err := json.MarshalIndent(map[string]any{"$defs": defs}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Defs map[string]json.RawMessage `json:"$defs"`
	}
	if err := json.Unmarshal(written, &file); err != nil {
		t.Fatal(err)
	}
	again := map[string]string{}
	for name, raw := range file.Defs {
		again[name+".json"] = regexp.MustCompile(`"#/\$defs/([^/"]+)([^"]*)"`).ReplaceAllStringFunc(string(raw), func(ref string) string {
			to, place, inside := strings.Cut(strings.Trim(strings.TrimPrefix(ref, `"#/$defs/`), `"`), "/")
			if !inside {
				return `"` + to + `.json"`
			}
			if to != name {
				t.Errorf("%s refers to a part of %s", name, to)
			}
			return `"#/` + place + `"`
		})
	}
	got, problems := readFiles(t, again)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	want, problems := readFiles(t, toShare)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	delete(want.Schemas, "secret") // nothing named reaches these two
	delete(want.Schemas, "person")
	if g, w := slices.Sorted(maps.Keys(got.Schemas)), slices.Sorted(maps.Keys(want.Schemas)); !slices.Equal(g, w) {
		t.Fatalf("there are %v, want %v", g, w)
	}
	for name := range want.Schemas {
		withoutPlaces(got.Schemas[name])
		withoutPlaces(want.Schemas[name])
		if !reflect.DeepEqual(got.Schemas[name], want.Schemas[name]) {
			g, _ := json.Marshal(got.Schemas[name])
			w, _ := json.Marshal(want.Schemas[name])
			t.Errorf("%s is\n%s\nwant\n%s", name, g, w)
		}
	}
}

func withoutPlaces(s *Schema) {
	if s == nil {
		return
	}
	s.At = Place{}
	withoutPlaces(s.Items)
	for _, p := range s.Properties {
		withoutPlaces(p.Schema)
	}
}

// A $ref can lead to any place in its file, and only what is a schema there is copied as one.
func TestBundleRefusesAPartInNoPlaceForASchema(t *testing.T) {
	in := schemaFiles(map[string]string{"address.yaml": addressFile,
		"order.yaml": "description: d\ntype: object\nproperties:\n  to: { $ref: '#/x-parts/to' }\nx-parts:\n  to: { $ref: address.yaml }\n"})
	if _, err := ReadSchemas(in); err != nil {
		t.Fatal(err)
	}
	_, err := Bundle(in, []string{"order"}, "")
	var problems Problems
	if !errors.As(err, &problems) || len(problems) != 1 || problems[0].Line != 4 || problems[0].File != "schemas/order.yaml" {
		t.Errorf("got %v", err)
	}
	if _, err := Bundle(in, []string{"address"}, ""); err != nil {
		t.Errorf("a schema that is not asked for matters: %v", err)
	}
	if _, err := Bundle(in, []string{"other"}, ""); fmt.Sprint(err) != `there is no schema "other"` {
		t.Errorf("got %v", err)
	}
}
