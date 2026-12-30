package openapi

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const anyCall = "x-amazon-apigateway-any-method"

// What a browser is told is what the calls use, by name, each once.
func TestWhatPagesMayUse(t *testing.T) {
	header := func(name string) string { return "{name: " + name + ", in: header, schema: {type: string}}" }
	reply := func(names ...string) string {
		var headers []string
		for _, n := range names {
			headers = append(headers, n+": {schema: {type: string}}")
		}
		return "responses: {'204': {description: d, headers: {" + strings.Join(headers, ", ") + "}}}"
	}
	for name, tt := range map[string]struct {
		paths, components string
		want              PageAccess
	}{
		"nothing but a call": {"  /a: {post: " + op("a") + "}", "",
			PageAccess{[]string{"GET", "POST"}, []string{"authorization", "content-type"}, nil}},
		"headers, in any letters": {
			"  /a: {parameters: [" + header("X-Shared") + "], get: " + op("a", "parameters: ["+header("If-Match")+", {name: q, in: query, schema: {type: string}}]", reply("ETag", "X-Count")) +
				"}\n  /b: {delete: " + op("b", "parameters: ["+header("if-match")+"]", reply("etag")) + "}", "",
			PageAccess{[]string{"DELETE", "GET"}, []string{"authorization", "content-type", "if-match", "x-shared"}, []string{"etag", "x-count"}}},
		"any method, beside a call of its own": {"  /a: {get: " + op("a") + ", " + anyCall + ": " + op("rest") + "}", "",
			PageAccess{[]string{"DELETE", "GET", "HEAD", "PATCH", "POST", "PUT"}, []string{"authorization", "content-type"}, nil}},
		// Its code gets the request as it came, and what the document says of headers still counts.
		"any path": {"  /a/{path+}: {parameters: [{$ref: '#/components/parameters/Trace'}], put: " + op("a", "parameters: [{name: path, in: path, required: true, schema: {type: string}}, {name: Accept, in: header, schema: {type: string}}, "+header("X-B")+"]",
			"responses: {default: {$ref: '#/components/responses/Any'}}") + "}",
			"  parameters: {Trace: " + header("X-Trace") + "}\n  responses: {Any: {description: d, headers: {X-Left: {schema: {type: integer}}}}}",
			PageAccess{[]string{"GET", "PUT"}, []string{"accept", "authorization", "content-type", "x-b", "x-trace"}, []string{"x-left"}}},
	} {
		d := mustParse(t, document("3.1.0", secure, tt.paths, tt.components))
		if diff := cmp.Diff(tt.want, d.PageAccess()); diff != "" {
			t.Errorf("%s:\n%s", name, diff)
		}
		if p := d.CheckForPages(); len(p) > 0 {
			t.Errorf("%s: %v", name, p)
		}
	}
}

func TestTheMethodsOfACallForPages(t *testing.T) {
	d := mustParse(t, document("3.1.0", secure, "  /a: {post: "+op("a")+", get: "+op("g")+", "+anyCall+": "+op("rest")+"}\n  /b/{path+}: {"+anyCall+": "+op("b")+"}\n  /b/{path}: {get: "+op("c", "parameters: [{name: path, in: path, required: true, schema: {type: string}}]")+"}", ""))
	got := map[string]string{}
	for _, c := range d.Calls {
		got[c.OperationID] = strings.Join(d.PageMethods(c), " ")
	}
	want := map[string]string{"a": "POST", "g": "GET", "rest": "DELETE HEAD PATCH PUT", "b": "DELETE GET HEAD PATCH POST PUT", "c": "GET"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Error(diff)
	}
}

// Each of these is right in an API without web pages, or rdk says so elsewhere.
func TestDocumentsThatPagesCannotUse(t *testing.T) {
	six := ""
	for _, m := range []string{"delete", "get", "head", "patch", "post", "put"} {
		six += m + ": " + op(m+"It") + ", "
	}
	many := func(calls int) string { // with one more, for any method
		out := "  /last/{path+}: {" + anyCall + ": " + op("last") + "}"
		for i := range calls {
			out += fmt.Sprintf("\n  /a%d: {get: %s}", i, op(fmt.Sprintf("a%d", i)))
		}
		return out
	}
	for name, tt := range map[string]struct {
		paths, summary, field string
		rule                  Rule
	}{
		"a call for OPTIONS":           {"  /a: {get: " + op("a") + ", options: " + op("b") + "}", "a browser makes", `paths["/a"].options`, RuleOperation},
		"one with any path":            {"  /a/{path+}: {options: " + op("b") + "}", "a browser makes", `paths["/a/{path+}"].options`, RuleOperation},
		"any method, with no other":    {"  /a: {" + six + anyCall + ": " + op("rest") + "}", "only OPTIONS", `paths["/a"].` + anyCall, RuleOperation},
		"a * in a parameter":           {"  /a: {get: " + op("a", "parameters: [{name: '*', in: header, schema: {type: string}}]") + "}", `"*" cannot`, `paths["/a"].get.parameters[0]`, RuleUnsupported},
		"a * in a header of a reply":   {"  /a: {get: " + op("a", "responses: {'204': {description: d, headers: {'X-*': {schema: {type: string}}}}}") + "}", `"X-*" cannot`, `paths["/a"].get.responses["204"].headers["X-*"]`, RuleUnsupported},
		"a wrong name, with any path":  {"  /a/{path+}: {get: " + op("a", "parameters: [{name: 'a b', in: header, schema: {type: string}}]") + "}", `"a b" cannot`, `paths["/a/{path+}"].get.parameters[0]`, RuleUnsupported},
		"a * in a reply, for any path": {"  /a/{path+}: {get: " + op("a", "responses: {'204': {description: d, headers: {'*': {schema: {type: string}}}}}") + "}", `"*" cannot`, `paths["/a/{path+}"].get.responses["204"].headers["*"]`, RuleUnsupported},
		"300 routes":                   {many(294), "300 routes, and rdk makes at most 299", `paths["/last/{path+}"].` + anyCall, RuleOperation},
	} {
		d := mustParse(t, document("3.1.0", secure, tt.paths, ""))
		got := d.CheckForPages()
		if len(got) != 1 || got[0].Rule != tt.rule || got[0].Field != tt.field || got[0].Line < 6 || got[0].File != "api.yaml" || got[0].Hint == "" || !strings.Contains(got[0].Summary, tt.summary) {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if got := mustParse(t, document("3.1.0", secure, many(293), "")).CheckForPages(); len(got) > 0 {
		t.Errorf("299 routes: %v", got)
	}
}
