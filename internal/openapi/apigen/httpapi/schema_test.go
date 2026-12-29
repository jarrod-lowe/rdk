package httpapi

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

func TestCheck(t *testing.T) {
	types := Types{
		"Label": {Type: String, MaxLength: Ptr(3)},
		"Tree":  {Type: Object, Properties: []Property{{"children", false, &Schema{Type: Array, Items: &Schema{Ref: "Tree"}}}}},
	}
	object := &Schema{Type: Object, Closed: true, Properties: []Property{
		{"id", true, &Schema{Type: Integer, Min: Ptr(int64(1))}}, {"a/b", false, &Schema{Ref: "Label", Nullable: true}},
	}}
	for name, c := range map[string]struct {
		schema *Schema
		value  string
		want   string // "" if it fits
	}{
		"text":                  {&Schema{Type: String}, `"a"`, ""},
		"a number for text":     {&Schema{Type: String}, `1`, "must be a string"},
		"null":                  {&Schema{Type: String}, `null`, "must be a string"},
		"null that can be":      {&Schema{Type: String, Nullable: true}, `null`, ""},
		"characters":            {&Schema{Type: String, MaxLength: Ptr(2)}, `"éé"`, ""},
		"too long":              {&Schema{Ref: "Label"}, `"abcd"`, "must have at most 3 characters"},
		"too short":             {&Schema{Type: String, MinLength: Ptr(1)}, `""`, "must have at least 1 character"},
		"pattern":               {&Schema{Type: String, Pattern: regexp.MustCompile("^a+$")}, `"ab"`, "must match the pattern ^a+$"},
		"enum":                  {&Schema{Type: String, Enum: []string{"a", "b"}}, `"c"`, "must be one of: a, b"},
		"integer":               {&Schema{Type: Integer}, `1.0`, ""},
		"exponent":              {&Schema{Type: Integer, Max: Ptr(int64(99))}, `1e2`, "must be at most 99"},
		"fraction":              {&Schema{Type: Integer}, `1.5`, "must be an integer that is not too large"},
		"too large":             {&Schema{Type: Integer}, `9223372036854775808`, "must be an integer that is not too large"},
		"far too large":         {&Schema{Type: Integer}, `1e999999999`, "must be an integer that is not too large"},
		"the largest":           {&Schema{Type: Integer}, `9223372036854775807`, ""},
		"32 bits":               {&Schema{Type: Integer, Format: "int32"}, `2147483648`, "must be an integer of 32 bits"},
		"multiple":              {&Schema{Type: Integer, Multiple: 5}, `7`, "must be a multiple of 5"},
		"number":                {&Schema{Type: Number, MaxNumber: &Bound{1.5, false}}, `1.5`, ""},
		"exclusive":             {&Schema{Type: Number, MaxNumber: &Bound{1.5, true}}, `1.5`, "must be less than 1.5"},
		"a large number":        {&Schema{Type: Number}, `1e400`, "must be a number that is not too large"},
		"boolean":               {&Schema{Type: Boolean}, `"true"`, "must be a boolean"},
		"items":                 {&Schema{Type: Array, Items: &Schema{Ref: "Label"}}, `["a","abcd"]`, "/1 must have at most 3 characters"},
		"count":                 {&Schema{Type: Array, MaxItems: Ptr(1), Items: &Schema{Type: Any}}, `[1,[]]`, "must have at most 1 item"},
		"unique":                {&Schema{Type: Array, Unique: true, Items: &Schema{Type: Any}}, `[{"a":1,"b":2},{"b":2.0,"a":1}]`, "must not have the same item twice"},
		"missing":               {object, `{}`, "/id is missing"},
		"a slash":               {object, `{"id":1,"a/b":"long"}`, "/a~1b must have at most 3 characters"},
		"nullable by a ref":     {object, `{"id":1,"a/b":null}`, ""},
		"another field":         {object, `{"id":1,"secret":1}`, "has a field that is not in the API's document"},
		"other capitals":        {object, `{"id":1,"ID":1}`, "has a field that is not in the API's document"},
		"a map":                 {&Schema{Type: Map, Items: &Schema{Type: String}}, `{"secret":1}`, "/* must be a string"},
		"a tree":                {&Schema{Ref: "Tree"}, `{"children":[{"children":[{"children":1}]}]}`, "/children/0/children/0/children must be an array"},
		"date-time":             {&Schema{Type: String, Format: "date-time"}, `"2026-01-02T03:04:05.5+13:00"`, ""},
		"no zone":               {&Schema{Type: String, Format: "date-time"}, `"2026-01-02T03:04:05"`, "must be a valid date-time"},
		"date":                  {&Schema{Type: String, Format: "date"}, `"2026-02-30"`, "must be a valid date"},
		"uuid":                  {&Schema{Type: String, Format: "uuid"}, `"123e4567-e89b-12d3-a456-426614174000"`, ""},
		"no uuid":               {&Schema{Type: String, Format: "uuid"}, `"123e4567"`, "must be a valid uuid"},
		"email":                 {&Schema{Type: String, Format: "email"}, `"a@example.com"`, ""},
		"email with a name":     {&Schema{Type: String, Format: "email"}, `"A <a@example.com>"`, "must be a valid email"},
		"uri":                   {&Schema{Type: String, Format: "uri"}, `"/a"`, "must be a valid uri"},
		"ipv4":                  {&Schema{Type: String, Format: "ipv4"}, `"::1"`, "must be a valid ipv4"},
		"ipv6":                  {&Schema{Type: String, Format: "ipv6"}, `"::1"`, ""},
		"byte":                  {&Schema{Type: String, Format: "byte"}, `"a"`, "must be a valid byte"},
		"a format nobody knows": {&Schema{Type: String, Format: "x"}, `"a"`, "must be a valid x"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := strings.Join(types.Check(c.schema, []byte(c.value)), "; "); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestParseJSON(t *testing.T) {
	deep := func(n int) string { return strings.Repeat(`[`, n) + strings.Repeat(`]`, n) }
	for name, c := range map[string]struct{ raw, want string }{
		"fine":           {`{"a":[1,{"b":null}],"c":"d"}`, ""},
		"empty":          {``, "is not valid JSON"},
		"two":            {`1 2`, "is not valid JSON"},
		"cut":            {`{"a":`, "is not valid JSON"},
		"bad text":       {"\"\xff\"", "is not valid JSON"},
		"a name twice":   {`{"a":1,"a":2}`, "has a name twice in one object"},
		"escaped twice":  {`{"a":1,"\u0061":2}`, "has a name twice in one object"},
		"in two objects": {`[{"a":1},{"a":2}]`, ""},
		"deep":           {deep(64), ""},
		"too deep":       {deep(65), "is nested too deeply"},
		"very deep":      {deep(5000), "is nested too deeply"},
		"extremely deep": {strings.Repeat(`[`, 1000000), "is not valid JSON"},
		"many":           {"[" + strings.Repeat("0,", 200000) + "0]", "has too many values"},
	} {
		t.Run(name, func(t *testing.T) {
			value, why := parseJSON([]byte(c.raw))
			if why != c.want {
				t.Fatalf("got %q, want %q", why, c.want)
			}
			if why != "" {
				return
			}
			got, _ := json.Marshal(value)
			var plain any
			_ = json.Unmarshal([]byte(c.raw), &plain)
			if want, _ := json.Marshal(plain); string(got) != string(want) {
				t.Errorf("got %s, want %s", got, want)
			}
		})
	}
}

// The checker is rdk's own, so that a project needs no more modules. This holds it to what
// a complete JSON Schema library says, on many schemas and values made at random.
func TestCheckAgreesWithJSONSchema(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	agreed := map[bool]int{}
	for i := range 4000 {
		s := randomSchema(r, 3)
		text, _ := json.Marshal(asJSONSchema(s))
		doc, _ := jsonschema.UnmarshalJSON(strings.NewReader(string(text)))
		c := jsonschema.NewCompiler()
		if err := c.AddResource("urn:s", doc); err != nil {
			t.Fatal(err)
		}
		other, err := c.Compile("urn:s")
		if err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		for range 10 {
			value := randomValue(r, s, 3)
			parsed, _ := jsonschema.UnmarshalJSON(strings.NewReader(value))
			found := Types{}.Check(s, []byte(value))
			err := other.Validate(parsed)
			if (len(found) == 0) != (err == nil) {
				t.Fatalf("case %d: schema %s\nvalue %s\nrdk: %v\nlibrary: %v", i, text, value, found, err)
			}
			agreed[err == nil]++
		}
	}
	if agreed[true] < 5000 || agreed[false] < 5000 {
		t.Errorf("the values are too much alike to show anything: %v", agreed)
	}
}

func randomSchema(r *rand.Rand, depth int) *Schema {
	s := &Schema{Nullable: r.IntN(4) == 0}
	maybe := func(n int) *int {
		if r.IntN(2) == 0 {
			return nil
		}
		return Ptr(r.IntN(n))
	}
	kinds := []Type{String, Integer, Number, Boolean, Array, Object, Map, Any}
	if depth == 0 {
		kinds = kinds[:4]
	}
	s.Type = kinds[r.IntN(len(kinds))]
	switch s.Type {
	case Any:
		s.Nullable = true
	case String:
		s.MinLength, s.MaxLength = maybe(3), maybe(4)
		if r.IntN(3) == 0 {
			s.Pattern = regexp.MustCompile([]string{"^a", "b$", "^[ab]*$"}[r.IntN(3)])
		}
		if r.IntN(4) == 0 {
			s.Enum = []string{"a", "ab", "é"}
		}
	case Integer:
		if r.IntN(2) == 0 {
			s.Min = Ptr(int64(r.IntN(6) - 3))
		}
		if r.IntN(2) == 0 {
			s.Max = Ptr(int64(r.IntN(6)))
		}
		s.Multiple = int64(r.IntN(3))
	case Number:
		if r.IntN(2) == 0 {
			s.MinNumber = &Bound{float64(r.IntN(6)) / 2, r.IntN(2) == 0}
		}
		if r.IntN(2) == 0 {
			s.MaxNumber = &Bound{float64(r.IntN(6)) / 2, r.IntN(2) == 0}
		}
	case Array:
		s.Items, s.MinItems, s.MaxItems, s.Unique = randomSchema(r, depth-1), maybe(3), maybe(4), r.IntN(3) == 0
	case Map:
		s.Items, s.MinItems, s.MaxItems = randomSchema(r, depth-1), maybe(3), maybe(4)
	case Object:
		s.Closed, s.MinItems = r.IntN(2) == 0, maybe(3)
		for _, name := range []string{"a", "b", "c"}[:r.IntN(4)] {
			s.Properties = append(s.Properties, Property{name, r.IntN(2) == 0, randomSchema(r, depth-1)})
		}
	}
	return s
}

// randomValue is a value that fits s more often than not.
func randomValue(r *rand.Rand, s *Schema, depth int) string {
	kind := s.Type
	if r.IntN(12) == 0 || kind == Any {
		kind = []Type{String, Integer, Number, Boolean, Array, Map, "null"}[r.IntN(7)]
	}
	inner := func(s *Schema) string {
		if s == nil {
			s = &Schema{Type: Any}
		}
		if depth == 0 {
			return "0"
		}
		return randomValue(r, s, depth-1)
	}
	switch kind {
	case String:
		return []string{`""`, `"a"`, `"ab"`, `"é"`, `"b"`, `"abab"`}[r.IntN(6)]
	case Integer:
		return []string{"0", "1", "2.0", "-1", "3", "1e1", "0.5", "-0"}[r.IntN(8)]
	case Number:
		return []string{"0", "0.5", "1.0", "1.5", "2", "2.5", "-1", "1e1"}[r.IntN(8)]
	case Boolean:
		return []string{"true", "false"}[r.IntN(2)]
	case Array:
		items := make([]string, r.IntN(4))
		for i := range items {
			items[i] = inner(s.Items)
		}
		return "[" + strings.Join(items, ",") + "]"
	case Map, Object:
		var fields []string
		for _, name := range []string{"a", "b", "c", "x"}[:r.IntN(5)] {
			of := s.Items
			for _, p := range s.Properties {
				if p.Name == name {
					of = p.Schema
				}
			}
			fields = append(fields, fmt.Sprintf("%q:%s", name, inner(of)))
		}
		return "{" + strings.Join(fields, ",") + "}"
	}
	return "null"
}

func asJSONSchema(s *Schema) map[string]any {
	out := map[string]any{}
	if s.Type == Any {
		return out
	}
	kind := string(s.Type)
	if s.Type == Map {
		kind = "object"
	}
	out["type"] = kind
	if s.Nullable {
		out["type"] = []any{kind, "null"}
	}
	set := func(key string, n *int) {
		if n != nil {
			out[key] = *n
		}
	}
	set("minLength", s.MinLength)
	set("maxLength", s.MaxLength)
	if s.Pattern != nil {
		out["pattern"] = s.Pattern.String()
	}
	if s.Enum != nil {
		values := []any{}
		for _, v := range s.Enum {
			values = append(values, v)
		}
		if s.Nullable {
			values = append(values, nil)
		}
		out["enum"] = values
	}
	if s.Min != nil {
		out["minimum"] = *s.Min
	}
	if s.Max != nil {
		out["maximum"] = *s.Max
	}
	if s.Multiple != 0 {
		out["multipleOf"] = s.Multiple
	}
	for key, b := range map[string]*Bound{"inimum": s.MinNumber, "aximum": s.MaxNumber} {
		first := map[string]string{"inimum": "m", "aximum": "m"}[key]
		if b != nil && b.Exclusive {
			out["exclusive"+strings.ToUpper(first)+key] = b.Value
		} else if b != nil {
			out[first+key] = b.Value
		}
	}
	switch s.Type {
	case Array:
		out["items"] = asJSONSchema(s.Items)
		out["uniqueItems"] = s.Unique
		set("minItems", s.MinItems)
		set("maxItems", s.MaxItems)
	case Map, Object:
		set("minProperties", s.MinItems)
		set("maxProperties", s.MaxItems)
		if s.Type == Map {
			out["additionalProperties"] = asJSONSchema(s.Items)
			break
		}
		properties, required := map[string]any{}, []any{}
		for _, p := range s.Properties {
			properties[p.Name] = asJSONSchema(p.Schema)
			if p.Required {
				required = append(required, p.Name)
			}
		}
		out["properties"], out["required"], out["additionalProperties"] = properties, required, !s.Closed
	}
	return out
}
