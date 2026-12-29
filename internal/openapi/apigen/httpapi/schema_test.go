package httpapi

import (
	"encoding/json"
	"math/big"
	"os"
	"os/exec"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

func compile(t testing.TB, schemas string) Schemas {
	t.Helper()
	out, err := Compile(defs(schemas))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// found is what is wrong with a value, each with its place.
func found(t testing.TB, s *jsonschema.Schema, value string) string {
	t.Helper()
	v, why := parseJSON([]byte(value))
	if why != "" {
		return why
	}
	err := s.Validate(map[string]any{"Body": v})
	if err == nil {
		return ""
	}
	var out []string
	for _, f := range explain(s, err, nil) {
		out = append(out, strings.TrimSpace(f.Name+" "+f.Detail))
	}
	return strings.Join(out, "; ")
}

func TestWhatIsWrong(t *testing.T) {
	const others = `"label": {"type":"string","maxLength":3}, "tree": {"type":"object","properties":{"children":{"type":"array","items":{"$ref":"#/$defs/tree"}}}}, "big": {"minimum":-5,"maximum":5}`
	const object = `{"type":"object","additionalProperties":false,"required":["id"],"properties":{"id":{"type":"integer"},"a/b":{"anyOf":[{"$ref":"#/$defs/label"},{"type":"null"}]}}}`
	for name, c := range map[string]struct {
		schema, value string
		want          string // "" if it fits
	}{
		"text":                 {`{"type":"string"}`, `"a"`, ""},
		"a number for text":    {`{"type":"string"}`, `1`, "must be of the type string"},
		"null that can be":     {`{"type":["string","null"]}`, `null`, ""},
		"neither":              {`{"type":["string","null"]}`, `1`, "must be of the type null or string"},
		"characters":           {`{"type":"string","maxLength":2}`, `"éé"`, ""},
		"by a reference":       {`{"$ref":"#/$defs/label"}`, `"abcd"`, "must have at most 3 characters"},
		"pattern":              {`{"type":"string","pattern":"^a+$"}`, `"ab"`, "must match the pattern ^a+$"},
		"enum":                 {`{"enum":["a",null]}`, `"c"`, "must be one of: a, null"},
		"too large":            {`{"type":"integer","$ref":"#/$defs/big"}`, `6`, "must be at most 5"},
		"far too large":        {`{"type":"integer"}`, `1e999999999`, "has a number that is too large, too small or too long"},
		"multiple":             {`{"type":"number","multipleOf":0.1}`, `0.25`, "must be a multiple of 0.1"},
		"an exact multiple":    {`{"type":"number","multipleOf":0.1}`, `0.3`, ""},
		"items":                {`{"type":"array","items":{"$ref":"#/$defs/label"}}`, `["a","abcd"]`, "/1 must have at most 3 characters"},
		"unique":               {`{"type":"array","uniqueItems":true}`, `[1,1.0]`, "must not have the same item twice"},
		"missing":              {object, `{}`, "/id is missing"},
		"a slash":              {object, `{"id":1,"a/b":"long"}`, "/a~1b must have at most 3 characters"},
		"nullable by a ref":    {object, `{"id":1,"a/b":null}`, ""},
		"another field":        {object, `{"id":1,"secret":1}`, "has a field that is not in the API's document"},
		"other capitals":       {object, `{"id":1,"ID":1}`, "has a field that is not in the API's document"},
		"a map":                {`{"type":"object","additionalProperties":{"type":"array","items":{"type":"string"}}}`, `{"secret":[1],"0":[2]}`, "/*/0 must be of the type string; /*/0 must be of the type string"},
		"a tree":               {`{"$ref":"#/$defs/tree"}`, `{"children":[{"children":[{"children":1}]}]}`, "/children/0/children/0/children must be of the type array"},
		"date-time":            {`{"type":"string","format":"date-time"}`, `"2026-01-02T03:04:05.5+13:00"`, ""},
		"a leap second":        {`{"type":"string","format":"date-time"}`, `"2016-12-31T23:59:60Z"`, "must be a valid date-time"},
		"small letters":        {`{"type":"string","format":"date-time"}`, `"2026-01-02t03:04:05z"`, "must be a valid date-time"},
		"date":                 {`{"type":"string","format":"date"}`, `"2026-02-30"`, "must be a valid date"},
		"uuid":                 {`{"type":"string","format":"uuid"}`, `"123e4567-e89b-12d3-a456-426614174000"`, ""},
		"no uuid":              {`{"type":"string","format":"uuid"}`, `"123e4567"`, "must be a valid uuid"},
		"email with a name":    {`{"type":"string","format":"email"}`, `"A <a@example.com>"`, "must be a valid email"},
		"uri":                  {`{"type":"string","format":"uri"}`, `"/a"`, "must be a valid uri"},
		"ipv4":                 {`{"type":"string","format":"ipv4"}`, `"::1"`, "must be a valid ipv4"},
		"ipv6":                 {`{"type":"string","format":"ipv6"}`, `"127.0.0.1"`, "must be a valid ipv6"},
		"base64":               {`{"type":"string","contentEncoding":"base64"}`, `"a"`, "must be valid base64"},
		"two things, in order": {`{"type":"object","properties":{"b":{"type":"string"},"a":{"type":"string"}}}`, `{"b":1,"a":1}`, "/a must be of the type string; /b must be of the type string"},
	} {
		t.Run(name, func(t *testing.T) {
			s := compile(t, others+`, "it": {"type":"object","properties":{"Body":`+c.schema+`}}`)["it"]
			if got := found(t, s, c.value); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// The library has the caller's values and names in its errors. Each kind of error that it
// has is made here with nothing but those, so that one of them in the answer shows.
func TestNoKindOfErrorShowsAValue(t *testing.T) {
	const secret = "secret"
	rat := big.NewRat(987654321, 1)
	all := []jsonschema.ErrorKind{
		&kind.InvalidJsonValue{Value: secret}, &kind.Schema{Location: secret}, &kind.Group{}, &kind.Not{}, &kind.AllOf{}, &kind.AnyOf{},
		&kind.OneOf{Subschemas: []int{987654321}}, &kind.FalseSchema{}, &kind.RefCycle{URL: secret, KeywordLocation1: secret, KeywordLocation2: secret},
		&kind.Type{Got: secret, Want: []string{"string"}}, &kind.Enum{Got: secret, Want: []any{"a"}}, &kind.Const{Got: secret, Want: "a"},
		&kind.Format{Got: secret, Want: "date", Err: os.ErrInvalid}, &kind.Reference{Keyword: secret, URL: secret},
		&kind.MinProperties{Got: 987654321}, &kind.MaxProperties{Got: 987654321}, &kind.MinItems{Got: 987654321}, &kind.MaxItems{Got: 987654321},
		&kind.AdditionalItems{Count: 987654321}, &kind.Required{Missing: []string{"known"}}, &kind.Dependency{Prop: secret, Missing: []string{secret}},
		&kind.DependentRequired{Prop: secret, Missing: []string{secret}}, &kind.AdditionalProperties{Properties: []string{secret}},
		&kind.PropertyNames{Property: secret}, &kind.UniqueItems{Duplicates: [2]int{987654321, 987654321}}, &kind.Contains{},
		&kind.MinContains{Got: []int{987654321}}, &kind.MaxContains{Got: []int{987654321}}, &kind.MinLength{Got: 987654321}, &kind.MaxLength{Got: 987654321},
		&kind.Pattern{Got: secret, Want: "^a$"}, &kind.ContentEncoding{Want: "base64", Err: os.ErrInvalid}, &kind.ContentMediaType{Got: []byte(secret), Want: "a/b", Err: os.ErrInvalid},
		&kind.ContentSchema{}, &kind.Minimum{Got: rat, Want: big.NewRat(1, 2)}, &kind.Maximum{Got: rat, Want: big.NewRat(1, 2)},
		&kind.ExclusiveMinimum{Got: rat, Want: big.NewRat(1, 2)}, &kind.ExclusiveMaximum{Got: rat, Want: big.NewRat(1, 2)}, &kind.MultipleOf{Got: rat, Want: big.NewRat(1, 2)},
	}
	s := compile(t, `"it": {"type":"object","properties":{"Body":{"type":"object","additionalProperties":{"type":"object","properties":{"known":{}}}}}}`)["it"]
	places := map[string]FieldDetail{"Body": {In: "body"}}
	have := map[string]bool{}
	for _, k := range all {
		name := reflect.TypeOf(k).Elem().Name()
		have[name] = true
		leaf := &jsonschema.ValidationError{InstanceLocation: []string{"Body", secret, secret}, ErrorKind: k}
		inside := &jsonschema.ValidationError{ErrorKind: &kind.Group{}, Causes: []*jsonschema.ValidationError{leaf}}
		for _, err := range []error{leaf, inside} {
			got := explain(s, err, places)
			b, _ := json.Marshal(got)
			if strings.Contains(string(b), secret) || strings.Contains(string(b), "987654321") {
				t.Errorf("%s: %s", name, b)
			}
		}
	}
	// A kind that a later version of the library adds has to be looked at, and added here.
	dir, err := exec.Command("go", "list", "-f", "{{.Dir}}", "github.com/santhosh-tekuri/jsonschema/v6/kind").Output()
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(strings.TrimSpace(string(dir)) + "/kind.go")
	if err != nil {
		t.Fatal(err)
	}
	kinds := regexp.MustCompile(`(?m)^type (\w+) struct`).FindAllStringSubmatch(string(src), -1)
	if len(kinds) < 30 {
		t.Fatalf("only %d kinds were found in the library", len(kinds))
	}
	for _, k := range kinds {
		if !have[k[1]] {
			t.Errorf("the library has the kind %s, which is not in this test", k[1])
		}
	}
}

func TestOnlySomeOfManyMistakesAreReported(t *testing.T) {
	s := compile(t, `"it": {"type":"object","properties":{"Body":{"type":"array","items":{"type":"string"}}}}`)["it"]
	if n := strings.Count(found(t, s, "["+strings.Repeat("1,", 1000)+"1]"), ";"); n != maxFound-1 {
		t.Errorf("%d separators", n)
	}
}

func TestCompileRefuses(t *testing.T) {
	for name, schema := range map[string]string{
		"a file":             `{"$ref":"file:///etc/passwd"}`,
		"the network":        `{"$ref":"https://example.com/schema.json"}`,
		"no such schema":     `{"$ref":"#/$defs/none"}`,
		"a broken pattern":   `{"pattern":"(?=a)"}`,
		"a wrong keyword":    `{"multipleOf":0}`,
		"another metaschema": `{"$schema":"https://example.com/x","type":"string"}`,
	} {
		if _, err := Compile(defs(`"a": ` + schema)); err == nil {
			t.Errorf("%s: compiled", name)
		}
	}
	if _, err := Compile([]byte("{")); err == nil {
		t.Error("broken JSON compiled")
	}
}

func TestParseJSON(t *testing.T) {
	deep := func(n int) string { return strings.Repeat(`[`, n) + strings.Repeat(`]`, n) }
	const sane = "has a number that is too large, too small or too long"
	for name, c := range map[string]struct{ raw, want string }{
		"fine":           {`{"a":[1,{"b":null}],"c":"[[\"1e999,"}`, ""},
		"empty":          {``, "is not valid JSON"},
		"two":            {`1 2`, "is not valid JSON"},
		"cut":            {`{"a":`, "is not valid JSON"},
		"cut in a text":  {`{"a\`, "is not valid JSON"},
		"bad text":       {"\"\xff\"", "is not valid JSON"},
		"deep":           {deep(maxDepth), ""},
		"too deep":       {deep(maxDepth + 1), "is nested too deeply"},
		"extremely deep": {strings.Repeat(`[`, 1000000), "is nested too deeply"},
		"many":           {"[" + strings.Repeat("0,", maxValues) + "0]", "has too many values"},
		"huge":           {`[1e999999999]`, sane},
		"tiny":           {`[1e-999999999]`, sane},
		"long":           {strings.Repeat("1", maxDigits+1), sane},
		"zero":           {`[0e9999]`, ""},
		"an odd zero":    {`[-0.0e-99999999999999999999]`, sane},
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
			d := json.NewDecoder(strings.NewReader(c.raw))
			d.UseNumber()
			_ = d.Decode(&plain)
			if want, _ := json.Marshal(plain); string(got) != string(want) {
				t.Errorf("got %s, want %s", got, want)
			}
		})
	}
}
