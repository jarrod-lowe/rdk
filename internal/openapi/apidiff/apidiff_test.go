package apidiff

import (
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/goccy/go-yaml"
)

const base = `
openapi: 3.1.0
info: {title: t, version: "1.0.0", description: d}
security: [{aws: []}]
paths:
  /threads/{id}:
    parameters: [{name: id, in: path, required: true, schema: {type: string}}]
    get:
      operationId: getThread
      summary: s
      parameters: [{name: X-Trace, in: header, description: d, schema: {type: string, example: a}}]
      responses:
        "200": {description: d, content: {application/json: {schema: {$ref: "#/components/schemas/Thread"}, examples: {a: {value: 1}}}}}
    put:
      operationId: putThread
      requestBody: {$ref: "#/components/requestBodies/Thread"}
      responses: {"204": {description: d}}
  /other:
    get: {operationId: getOther, responses: {"200": {description: d, content: {application/json: {schema: {$ref: "#/components/schemas/Other"}}}}}}
    post: {responses: {"204": {description: d}}}
components:
  requestBodies: {Thread: {content: {application/json: {schema: {$ref: "#/components/schemas/Thread"}}}}}
  schemas:
    Thread:
      type: object
      title: A thread
      required: [id, title]
      properties:
        id: {type: string, enum: [a, b], default: a}
        title: {type: [string, "null"], description: d}
        size: {type: number, minimum: 1}
        replies: {type: array, items: {$ref: "#/components/schemas/Thread"}}
    Other: {type: object, properties: {a: {type: string}}}
  securitySchemes:
    aws: {type: http, scheme: aws4-hmac-sha256, description: d}
    login: {type: http, scheme: bearer}
`

func jsonOf(t *testing.T, text string) []byte {
	t.Helper()
	b, err := yaml.YAMLToJSON([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// change replaces text, which has to be there once.
func change(t *testing.T, from, to string) []byte {
	t.Helper()
	if strings.Count(base, from) != 1 {
		t.Fatalf("%q is there %d times", from, strings.Count(base, from))
	}
	return jsonOf(t, strings.Replace(base, from, to, 1))
}

func compare(t *testing.T, before, after []byte, named ...string) Result {
	t.Helper()
	r, err := Compare(before, after, named)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestTheSame(t *testing.T) {
	r := compare(t, jsonOf(t, base), jsonOf(t, base), "getThread", "putThread")
	if len(r.Changed)+len(r.Others) != 0 || r.Before != `"1.0.0"` || r.After != `"1.0.0"` {
		t.Errorf("%+v", r)
	}
}

// What has to be corrected before the project can go on.
func TestChangesToANamedCall(t *testing.T) {
	for name, c := range map[string]struct{ from, to, says string }{
		"the id":                {"operationId: getThread", "operationId: readThread", `the call "getThread" is not there any more: GET /threads/{id} is now "readThread"`},
		"the path":              {"  /threads/{id}:", "  /thread/{id}:", `it was GET /threads/{id} and is GET /thread/{id}`},
		"the method":            {"    get:\n      operationId: getThread", "    post:\n      operationId: getThread", "it was GET /threads/{id} and is POST /threads/{id}"},
		"its security":          {"operationId: getThread", "operationId: getThread\n      security: [{login: []}]", "its security"},
		"everyone's security":   {"security: [{aws: []}]", "security: [{login: []}]", "its security"},
		"what a scheme means":   {"scheme: aws4-hmac-sha256", "scheme: digest", "its security"},
		"open":                  {"operationId: getThread", "operationId: getThread\n      security: []", "its security"},
		"a parameter's type":    {"schema: {type: string, example: a}", "schema: {type: integer}", `its parameters, "header x-trace", "schema", "type" (changed)`},
		"a path's parameter":    {"required: true, schema: {type: string}}", "required: true, schema: {type: integer}}", `its parameters, "path id", "schema", "type" (changed)`},
		"a new parameter":       {"parameters: [{name: X-Trace,", "parameters: [{name: a, in: query, schema: {type: string}}, {name: X-Trace,", `its parameters, "query a" (new)`},
		"a needed parameter":    {"in: header,", "in: header, required: true,", `"required" (new)`},
		"another answer":        {`"200": {description: d, content: {application/json: {schema: {$ref: "#/components/schemas/Thread"}`, `"201": {description: d, content: {application/json: {schema: {$ref: "#/components/schemas/Thread"}`, `its answers, "200" (gone)`},
		"another content type":  {`d, content: {application/json: {schema: {$ref: "#/components/schemas/Thread"}`, `d, content: {text/json: {schema: {$ref: "#/components/schemas/Thread"}`, `its answers, "200", "content"`},
		"a field of a schema":   {"size: {type: number, minimum: 1}", "size: {type: number, minimum: 2}", `"properties", "size", "minimum" (changed)`},
		"a field that is gone":  {"        size: {type: number, minimum: 1}\n", "", `"size" (gone)`},
		"a field called title":  {`title: {type: [string, "null"]`, `title: {type: [integer, "null"]`, `"properties", "title", "type" (changed)`},
		"a field that may go":   {"required: [id, title]", "required: [id]", `"required" (changed)`},
		"a value":               {"enum: [a, b]", "enum: [a, b, c]", `"enum" (changed)`},
		"a default":             {"default: a}", "default: b}", `"default" (changed)`},
		"no loop in the schema": {`replies: {type: array, items: {$ref: "#/components/schemas/Thread"}}`, `replies: {type: array, items: {$ref: "#/components/schemas/Other"}}`, `"replies", "items"`},
		"a reference to nothing": {`Thread:
      type: object`, `Gone:
      type: object`, `"schema" (changed)`},
	} {
		r := compare(t, jsonOf(t, base), change(t, c.from, c.to), "getThread")
		if len(r.Changed) != 1 || !strings.Contains(r.Changed[0], c.says) {
			t.Errorf("%s: %+v, want %q", name, r, c.says)
		}
	}
}

// What a warning is enough for.
func TestChangesThatStopNothing(t *testing.T) {
	for name, c := range map[string]struct{ from, to, says string }{
		"a summary":                 {"summary: s", "summary: t", `what only people read has changed in: "getThread"`},
		"a parameter's description": {"in: header, description: d", "in: header, description: e", `what only people read has changed in: "getThread"`},
		"an example":                {"{value: 1}", "{value: 2}", `what only people read has changed in: "getThread"`},
		"an extension":              {"summary: s", "summary: s\n      x-more: 1", `what only people read has changed in: "getThread"`},
		"a title in a schema":       {"title: A thread", "title: Threads", "in no call by itself"},
		"the title":                 {"title: t", "title: u", "in no call by itself"},
		"another call":              {"properties: {a: {type: string}}", "properties: {a: {type: integer}}", `other calls that have changed: "getOther"`},
		"a call without an id":      {`post: {responses: {"204"`, `post: {responses: {"202"`, "other calls that have changed: POST /other"},
		"a call that is gone":       {"operationId: getOther", "operationId: other", `calls that are not there any more: "getOther"`},
		"a new call":                {"operationId: getOther", "operationId: other", `new calls: "other"`},
		"the order of a list":       {"required: [id, title]", "required: [title, id]", "in no call by itself"},
		"a number":                  {"minimum: 1}", "minimum: 1.0}", ""},
		"what is so without it":     {"in: header,", "in: header, required: false,", `what only people read has changed in: "getThread"`},
	} {
		r := compare(t, jsonOf(t, base), change(t, c.from, c.to), "getThread", "putThread")
		if len(r.Changed) != 0 || !strings.Contains(strings.Join(r.Others, "; "), c.says) || c.says == "" && len(r.Others) != 0 {
			t.Errorf("%s: %+v, want %q", name, r, c.says)
		}
	}
	// A name in the document is not what the API's clients see.
	renamed := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(base, "schemas/Thread", "schemas/Post"), "    Thread:\n", "    Post:\n"), "aws:", "signed:")
	if r := compare(t, jsonOf(t, base), jsonOf(t, renamed), "getThread", "putThread"); len(r.Changed) != 0 {
		t.Errorf("%+v", r)
	}
	// Nor is where a part is written.
	inline := strings.Replace(base, `requestBody: {$ref: "#/components/requestBodies/Thread"}`, `requestBody: {content: {application/json: {schema: {$ref: "#/components/schemas/Thread"}}}}`, 1)
	if r := compare(t, jsonOf(t, base), jsonOf(t, inline), "getThread", "putThread"); len(r.Changed) != 0 {
		t.Errorf("%+v", r)
	}
}

func TestBothVersionsAreShown(t *testing.T) {
	if r := compare(t, jsonOf(t, base), change(t, `version: "1.0.0"`, `version: "2.0.0"`), "getThread"); r.Before != `"1.0.0"` || r.After != `"2.0.0"` || len(r.Changed) != 0 || len(r.Others) != 1 {
		t.Errorf("%+v", r)
	}
}

func TestWhatIsNoDocument(t *testing.T) {
	for name, text := range map[string]string{"nothing": "", "a page": "<html>", "a list": "[]", "another JSON": `{"message":"Not Found"}`, "Swagger": `{"swagger":"2.0"}`} {
		if r, err := Compare(jsonOf(t, base), []byte(text), []string{"getThread"}); err == nil {
			t.Errorf("%s: %+v", name, r)
		}
	}
	if _, err := Compare(jsonOf(t, base), jsonOf(t, base), []string{"nothing"}); err == nil {
		t.Error("a call that the first copy does not have")
	}
	// It is a document, and the call is gone.
	if r := compare(t, jsonOf(t, base), []byte(`{"openapi":"3.1.0"}`), "getThread"); len(r.Changed) != 1 {
		t.Errorf("%+v", r)
	}
}

// Text of somebody else's document cannot start a line of its own, or fill the log.
func TestTextOfTheDocumentIsQuoted(t *testing.T) {
	evil := "a\n::error::x\x1b[31m" + strings.Repeat("y", 500)
	b, err := json.Marshal(map[string]any{"openapi": "3.1.0", "info": map[string]any{"version": evil}, "paths": map[string]any{"/" + evil: map[string]any{"get": map[string]any{"operationId": evil}, "put": map[string]any{}}}})
	if err != nil {
		t.Fatal(err)
	}
	r := compare(t, jsonOf(t, base), b, "getThread")
	for _, s := range append(append(r.Changed, r.Others...), r.After) {
		if strings.ContainsAny(s, "\n\x1b") || len(s) > 400 {
			t.Errorf("%q", s)
		}
	}
	if !strings.Contains(strings.Join(r.Others, " "), "new calls") {
		t.Errorf("%+v", r)
	}
}

// Nothing in the text ends the quotes around it, also where the text is cut.
func TestTextStaysInItsQuotes(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{``, `""`},
		{`a"b\c`, `"a\"b\\c"`},
		{strings.Repeat("y", 80), `"` + strings.Repeat("y", 80) + `"`},
		{strings.Repeat("y", 81), `"` + strings.Repeat("y", 80) + `..."`},
		{strings.Repeat("y", 79) + `"z`, `"` + strings.Repeat("y", 79) + `..."`},
		{strings.Repeat(`"`, 50), `"` + strings.Repeat(`\"`, 40) + `..."`},
	} {
		if got := quote(c.in); got != c.want {
			t.Errorf("quote(%q) = %s, want %s", c.in, got, c.want)
		}
		if got := short(c.in); got != c.want[1:len(c.want)-1] {
			t.Errorf("short(%q) = %s", c.in, got)
		}
	}
}

// Schemas that use each other twice make a tree far larger than the document.
func TestALargeTreeTakesNoTime(t *testing.T) {
	doc := func(loop int) []byte {
		schemas := map[string]any{}
		for i := range 200 {
			ref := map[string]any{"$ref": fmt.Sprintf("#/components/schemas/s%d", (i+1)%loop)}
			schemas[fmt.Sprintf("s%d", i)] = map[string]any{"properties": map[string]any{"a": ref, "b": ref}}
		}
		b, err := json.Marshal(map[string]any{"openapi": "3.1.0", "components": map[string]any{"schemas": schemas}, "paths": map[string]any{"/a": map[string]any{"get": map[string]any{
			"operationId": "a", "responses": map[string]any{"200": map[string]any{"content": map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/s0"}}}}}}}}})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	start := time.Now()
	if r := compare(t, doc(200), doc(199), "a"); len(r.Changed) != 0 {
		t.Errorf("%+v", r)
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("it took %s", took)
	}
}

// The package is copied into projects, so it can need nothing that they may not have.
func TestOnlyTheStandardLibrary(t *testing.T) {
	src, err := os.ReadFile("apidiff.go")
	if err != nil {
		t.Fatal(err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), "apidiff.go", src, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range f.Imports {
		if strings.Contains(i.Path.Value, ".") {
			t.Errorf("it imports %s", i.Path.Value)
		}
	}
}

// The same number is the same however it is written, and no digit is lost.
func TestNumbers(t *testing.T) {
	for _, same := range [][]string{
		{"0", "-0", "0.0", "0e5"}, {"1", "1.0", "1e0", "10e-1", "0.1E+1"}, {"-1500", "-1.5e3", "-1500.00"}, {"0.05", "5e-2", "0.050"},
		{"9007199254740993", "9007199254740993.0", "9.007199254740993e15"}, {"9007199254740992.0"}, {"1e400"}, {"1e401"}, {"1e99999999999999999999"},
	} {
		for _, s := range same {
			if got, want := number(s), number(same[0]); got != want {
				t.Errorf("%s is %s, and %s is %s", s, got, same[0], want)
			}
			if !json.Valid([]byte(number(s))) {
				t.Errorf("%s is %s, which is not JSON", s, number(s))
			}
		}
	}
	if equal(json.Number("9007199254740992.0"), json.Number("9007199254740993.0")) || equal(json.Number("1e400"), json.Number("1e401")) {
		t.Error("two numbers are the same")
	}
}
