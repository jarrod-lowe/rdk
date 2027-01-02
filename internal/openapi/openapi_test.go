package openapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// document is a document with one good call and the parts given. Paths and components are
// the lines under those fields, and top is lines at the top.
func document(version, top, paths, components string) string {
	if components != "" {
		components += "\n"
	}
	return "openapi: " + version + `
# A document of a test.
info: {title: Test, version: "1"}
` + top + `
paths:
` + paths + `
components:
` + components + `  securitySchemes:
    aws: {type: apiKey, name: Authorization, in: header, x-rdk-auth: iam}
    unmarked: {type: http, scheme: bearer}
    login: {type: http, scheme: bearer, x-rdk-auth: token, x-rdk-user-pool: people}
`
}

const secure = "security: [{aws: []}]\nx-rdk-function: mail"

// op is an operation's fields, on one line.
func op(id string, more ...string) string {
	out := "operationId: " + id
	if !slices.ContainsFunc(more, func(s string) bool { return strings.HasPrefix(s, "responses:") }) {
		more = append(more, "responses: {'204': {description: Done}}")
	}
	return "{" + strings.Join(append([]string{out}, more...), ", ") + "}"
}

func mustParse(t *testing.T, doc string) *Document {
	t.Helper()
	d, err := Parse([]byte(doc), "api.yaml")
	if err != nil {
		t.Fatalf("Parse: %v\n%s", err, doc)
	}
	return d
}

func problems(t *testing.T, doc, file string) Problems {
	t.Helper()
	d, err := Parse([]byte(doc), file)
	if err == nil {
		return nil
	}
	var p Problems
	if !errors.As(err, &p) || len(p) == 0 {
		t.Fatalf("the error is not Problems: %#v", err)
	}
	if d != nil {
		t.Error("there is a document beside the error")
	}
	for _, one := range p {
		if one.File != file || one.Summary == "" || one.Rule == "" {
			t.Errorf("incomplete problem: %#v", one)
		}
	}
	return p
}

func TestParseMakesTheModel(t *testing.T) {
	d := mustParse(t, `openapi: 3.1.0
info: {title: Mail, version: "1"}
x-rdk-function: mail
security:
  - aws: []
paths:
  /threads:modify:
    post:
      operationId: modifyThreads
      summary: Change threads
      requestBody:
        required: true
        content:
          application/json:
            schema: {$ref: '#/components/schemas/Change'}
      responses:
        '409': {description: Conflict}
        200:
          description: Done
          headers:
            X-Count: {required: true, schema: {type: integer}}
          content:
            application/json:
              schema: {type: array, items: {$ref: '#/components/schemas/Label'}}
  /labels/{id}:
    x-rdk-function: labels
    parameters:
      - {name: id, in: path, required: true, schema: {type: string}}
      - {name: limit, in: query, schema: {type: integer}}
    get:
      operationId: get-label
      parameters:
        - {name: limit, in: query, schema: {type: integer, maximum: 5}}
        - {name: tag, in: query, schema: {type: array, items: {type: string}}}
      responses: {default: {description: Any}}
    delete:
      operationId: drop
      x-rdk-function: dropper
      responses: {'204': {description: Gone}}
  /files/{path+}:
    x-amazon-apigateway-any-method:
      operationId: files
      responses: {'200': {description: Any}}
components:
  schemas:
    Label: {type: string, maxLength: 10}
    Change:
      type: object
      required: [add]
      properties:
        add: {type: array, items: {$ref: '#/components/schemas/Label'}}
        note: {type: [string, 'null'], description: A note}
    Unused: {type: object, not: {}}
  securitySchemes:
    aws: {type: apiKey, name: Authorization, in: header, x-rdk-auth: iam}
`)
	var got []string
	for _, c := range d.Calls {
		line := fmt.Sprintf("%s|%s|%s|%s|%s|%v|%d", c.RouteKey(), c.OperationID, c.GoName, c.Function, c.Auth.Check, c.CatchAll, c.At.Line)
		for _, p := range c.Parameters {
			line += fmt.Sprintf("|%s %s %v", p.In, p.Name, p.Required)
		}
		for _, r := range c.Replies {
			line += "|" + r.Status
		}
		got = append(got, line)
	}
	want := []string{
		"ANY /files/{path+}|files|Files|mail|iam|true|41",
		"DELETE /labels/{id}|drop|Drop|dropper|iam|false|36|path id true|query limit false|204",
		"GET /labels/{id}|get-label|GetLabel|labels|iam|false|30|path id true|query limit false|query tag false|default",
		"POST /threads:modify|modifyThreads|ModifyThreads|mail|iam|false|8|200|409",
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Error(diff)
	}
	if diff := cmp.Diff([]string{"dropper", "labels", "mail"}, d.Functions()); diff != "" {
		t.Error(diff)
	}
	if d.Calls[2].Parameters[1].Schema.Keywords["maximum"] != json.Number("5") {
		t.Error("the operation's parameter does not replace the path's")
	}
	if len(d.Schemas) != 2 || d.Schemas["Unused"] != nil {
		t.Errorf("schemas = %v, want the two that are used", d.Schemas)
	}
	change := d.Schemas["Change"]
	if change.Type != TypeObject || !change.Properties[0].Required || change.Properties[0].Schema.Items.Ref != "Label" ||
		!change.Properties[1].Schema.Nullable || change.Properties[1].Schema.Description != "A note" {
		t.Errorf("Change = %+v", change)
	}
	modify := d.Calls[3]
	if modify.Body == nil || !modify.Body.Required || modify.Body.Schema.Ref != "Change" || modify.Description != "Change threads" ||
		modify.Replies[0].Headers[0].Name != "X-Count" || modify.Replies[0].Body.Schema.Items.Ref != "Label" {
		t.Errorf("modify = %+v", modify)
	}
}

// The same document in JSON and in YAML is the same API, and an error in either has a line.
func TestParseReadsJSON(t *testing.T) {
	doc := `{
  "openapi": "3.0.3",
  "info": {"title": "T", "version": "1"},
	"x-rdk-function": "mail",
  "security": [{"aws": []}],
  "paths": {"/a": {"get": {"operationId": "a", "responses": {"200": {"description": "ok"}}}}},
  "components": {"securitySchemes": {"aws": {"type": "http", "scheme": "x", "x-rdk-auth": "iam"}}}
}`
	for _, file := range []string{"api.json", "api.yaml"} {
		d, err := Parse([]byte(doc), file)
		if err != nil || len(d.Calls) != 1 {
			t.Errorf("%s: %v", file, err)
		}
	}
	for name, c := range map[string]struct {
		doc  string
		line int
	}{
		"syntax":    {strings.Replace(doc, `"security":`, `"security"`, 1), 5},
		"twice":     {strings.Replace(doc, `"security":`, `"info":`, 1), 5},
		"semantics": {strings.Replace(doc, `[{"aws": []}]`, `[]`, 1), 5},
		"not JSON":  {"openapi: 3.0.3", 1},
		"empty":     {"", 1},
		"more":      {doc + "{}", 8},
	} {
		if p := problems(t, c.doc, "api.json"); len(p) == 0 || p[0].Line != c.line {
			t.Errorf("%s: %v, want an error in line %d", name, p, c.line)
		}
	}
}

// Nothing may be open by accident. Each of these is a way to write that a call needs no
// check, or a check that rdk would not make.
func TestEveryCallHasACheckOfItsCaller(t *testing.T) {
	const function = "x-rdk-function: mail"
	for name, c := range map[string]struct{ top, own, want, field string }{
		"none":                      {"", "", "nothing says who may make this call", `paths["/a"].get`},
		"empty at the top":          {"security: []", "", "opens the call to anyone", "security"},
		"empty in the operation":    {"security: [{aws: []}]", "security: []", "opens the call to anyone", `paths["/a"].get.security`},
		"optional":                  {"security: [{aws: []}, {}]", "", "an empty entry", "security[1]"},
		"only an empty one":         {"security: [{}]", "", "an empty entry", "security[0]"},
		"optional in the operation": {"security: [{aws: []}]", "security: [{}, {aws: []}]", "an empty entry", `paths["/a"].get.security[0]`},
		"null":                      {"security:", "", "has to be a list", "security"},
		"null in the operation":     {"security: [{aws: []}]", "security: null", "has to be a list", `paths["/a"].get.security`},
		"a mapping":                 {"security: {aws: []}", "", "has to be a list", "security"},
		"an entry of text":          {"security: [aws]", "", "has to be a mapping", "security[0]"},
		"an unknown scheme":         {"security: [{awz: []}]", "", `no security scheme "awz"`, "security[0].awz"},
		"a scheme without a check":  {"security: [{unmarked: []}]", "", "does not say how rdk checks", "components.securitySchemes.unmarked"},
		"a scheme of another check": {"security: [{wrong: []}]", "", "no such check", `components.securitySchemes.wrong["x-rdk-auth"]`},
		"two ways":                  {"security: [{aws: []}, {unmarked: []}]", "", "more than one way", "security"},
		"two of a good way":         {"security: [{aws: []}, {aws: []}]", "", "more than one way", "security"},
		"two schemes":               {"security: [{aws: [], unmarked: []}]", "", "more than one scheme", "security[0]"},
		"scopes":                    {"security: [{aws: [admin]}]", "", "no scopes", "security[0].aws"},
	} {
		for _, method := range []string{"get", "x-amazon-apigateway-any-method"} {
			for _, version := range []string{"3.0.3", "3.1.1"} {
				t.Run(name+" "+method+" "+version, func(t *testing.T) {
					own := []string{}
					if c.own != "" {
						own = append(own, c.own)
					}
					got := problems(t, document(version, c.top+"\n"+function, "  /a: {"+method+": "+op("a", own...)+"}", "")+
						"    wrong: {type: http, scheme: bearer, x-rdk-auth: tokn}\n", "api.yaml")
					field := c.field
					if method != "get" {
						field = strings.ReplaceAll(field, ".get", `["`+method+`"]`)
						field = strings.ReplaceAll(field, `["x-amazon-apigateway-any-method"]`, "."+method)
					}
					field = strings.ReplaceAll(field, `["x-rdk-auth"]`, ".x-rdk-auth")
					if !slices.ContainsFunc(got, func(p Problem) bool {
						return strings.Contains(p.Summary, c.want) && p.Field == field && p.Line > 0 && p.Hint != ""
					}) {
						t.Errorf("no problem %q at %s:\n%v", c.want, field, got)
					}
				})
			}
		}
	}
}

// A call with a login token says whose, and which one scope it needs.
func TestTheLoginTokenOfACall(t *testing.T) {
	doc := mustParse(t, document("3.1.0", "security: [{login: [api]}]\nx-rdk-function: mail",
		"  /a: {get: "+op("a")+", post: "+op("b", "security: [{login: [admin]}]")+", put: "+op("c", "security: [{aws: []}]", "x-rdk-function: jobs")+"}", ""))
	var got []string
	for _, c := range doc.Calls {
		got = append(got, fmt.Sprintf("%s %s %s %s %s %s", c.OperationID, c.Auth.Check, c.Auth.Pool, c.Auth.Scope, c.Auth.PoolAt.Field, c.Auth.ScopeAt.Field))
	}
	const at = "components.securitySchemes.login.x-rdk-user-pool"
	want := []string{"a token people api " + at + " security[0].login[0]", "b token people admin " + at + ` paths["/a"].post.security[0].login[0]`, "c iam    "}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Error(diff)
	}
	if doc.CheckOf("mail") != AuthToken || doc.CheckOf("jobs") != AuthIAM || doc.CheckOf("other") != "" {
		t.Errorf("the checks are %q, %q and %q", doc.CheckOf("mail"), doc.CheckOf("jobs"), doc.CheckOf("other"))
	}
}

func TestMistakesInACallWithALoginToken(t *testing.T) {
	const pool = "components.securitySchemes.x"
	call := func(security string) string {
		return document("3.1.0", "x-rdk-function: mail\n"+security, "  /a: {get: "+op("a")+"}", "")
	}
	scheme := func(fields string) string {
		return call("security: [{x: [api]}]") + "    x: {type: http, scheme: bearer, " + fields + "}\n"
	}
	for name, c := range map[string]struct {
		doc   string
		rule  Rule
		field string
		want  string
	}{
		"no scope":             {call("security: [{login: []}]"), RuleToken, "security[0].login", "names no scope"},
		"two scopes":           {call("security: [{login: [api, admin]}]"), RuleToken, "security[0].login", "more than one scope"},
		"one scope twice":      {call("security: [{login: [api, api]}]"), RuleToken, "security[0].login", "more than one scope"},
		"an empty scope":       {call("security: [{login: ['']}]"), RuleToken, "security[0].login[0]", "not the name of a scope"},
		"no list":              {call("security: [{login: api}]"), RuleStructure, "security[0].login", ""},
		"no scopes at all":     {call("security: [{login: }]"), RuleStructure, "security[0].login", ""},
		"or a role":            {call("security: [{login: [api]}, {aws: []}]"), RuleSecurity, "security", "more than one way"},
		"and a role":           {call("security: [{login: [api], aws: []}]"), RuleSecurity, "security[0]", "more than one scheme"},
		"no pool":              {scheme("x-rdk-auth: token"), RuleToken, pool, "does not say which user pool"},
		"no pool, not used":    {call("security: [{aws: []}]") + "    x: {type: http, scheme: bearer, x-rdk-auth: token}\n", RuleToken, pool, "does not say which user pool"},
		"no name of a pool":    {scheme("x-rdk-auth: token, x-rdk-user-pool: My Pool"), RuleToken, pool + ".x-rdk-user-pool", "not the name of a user pool"},
		"a list of pools":      {scheme("x-rdk-auth: token, x-rdk-user-pool: [people]"), RuleToken, pool + ".x-rdk-user-pool", "not the name of a user pool"},
		"a pool for a role":    {scheme("x-rdk-auth: iam, x-rdk-user-pool: people"), RuleExtension, pool + ".x-rdk-user-pool", "does nothing here"},
		"a pool and no check":  {scheme("x-rdk-user-pool: people"), RuleExtension, pool + ".x-rdk-user-pool", "does nothing here"},
		"a pool misspelt":      {scheme("x-rdk-auth: token, x-rdk-user-pol: people"), RuleExtension, pool + ".x-rdk-user-pol", "rdk has no field"},
		"a pool on a call":     {document("3.1.0", secure, "  /a: {get: "+op("a", "x-rdk-user-pool: people")+"}", ""), RuleExtension, `paths["/a"].get.x-rdk-user-pool`, "does nothing here"},
		"a pool beside a $ref": {call("security: [{x: [api]}]") + "    x: {$ref: '#/components/securitySchemes/login', x-rdk-auth: token, x-rdk-user-pool: staff}\n", RuleExtension, pool + ".x-rdk-user-pool", "does nothing here"},
		"a hidden scheme": {call("security: [{x: [api]}]") + "    x: {$ref: '#/components/x-more/s'}\n  x-more: {s: {type: http, scheme: bearer, x-rdk-auth: token}}\n",
			RuleToken, "components.x-more.s", "does not say which user pool"},
		"two pools": {document("3.1.0", "x-rdk-function: mail\nsecurity: [{login: [api]}]", "  /a: {get: "+op("a")+"}\n  /b: {get: "+op("b", "security: [{x: [api]}]", "x-rdk-function: other")+"}", "") +
			"    x: {type: http, scheme: bearer, x-rdk-auth: token, x-rdk-user-pool: staff}\n", RuleToken, pool + ".x-rdk-user-pool", `"staff", and another takes those of "people"`},
		"two kinds of caller": {document("3.1.0", secure, "  /a: {get: "+op("a")+"}\n  /b: {get: "+op("b", "security: [{login: [api]}]")+", put: "+op("c", "security: [{login: [api]}]")+"}", ""),
			RuleCallers, `paths["/b"].get`, `"mail" answers a call with the check iam already, and this call has the check token`},
	} {
		t.Run(name, func(t *testing.T) {
			got := problems(t, c.doc, "api.yaml")
			n := 0
			for _, p := range got {
				if p.Rule == c.rule && p.Field == c.field && strings.Contains(p.Summary, c.want) && p.Line > 0 && p.Hint != "" {
					n++
				}
			}
			if n != 1 || len(got) > 2 {
				t.Errorf("want one %s at %s with %q:\n%v", c.rule, c.field, c.want, got)
			}
		})
	}
}

// AWS would open a call for this, whatever security says.
func TestExtensionsOfAWSAreRefused(t *testing.T) {
	for _, ext := range []string{
		"x-amazon-apigateway-auth: {type: NONE}", "X-Amazon-Apigateway-Auth: {type: NONE}",
		"x-amazon-apigateway-integration: {uri: x}", "X-Amazon-Apigateway-Any-Method: {}",
	} {
		got := problems(t, document("3.1.0", secure, "  /a: {get: "+op("a", ext)+"}", ""), "api.yaml")
		if !slices.ContainsFunc(got, func(p Problem) bool { return p.Rule == RuleExtension }) {
			t.Errorf("%s: %v", ext, got)
		}
	}
}

// call is a document with a call with these fields, and schema one whose body has a schema.
func call(version string, fields ...string) string {
	return document(version, secure, "  /a: {post: "+op("a", fields...)+"}", "")
}

func schema(version, s string) string {
	return document(version, secure, "  /a: {post: "+op("a", "requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/S'}}}}")+"}",
		"  schemas:\n    S: "+s+"\n    Other: {type: object, properties: {o: {type: string}}}\n    Text: {type: string}")
}

func path(p string, parameters ...string) string {
	return document("3.1.0", secure, "  "+p+": {get: "+op("a", "parameters: ["+strings.Join(parameters, ", ")+"]")+"}", "")
}

func parameter(name, in, schema string, more ...string) string {
	return "{name: " + name + ", in: " + in + ", schema: " + schema + strings.Join(append([]string{""}, more...), ", ") + "}"
}

func TestProblems(t *testing.T) {
	id := parameter("id", "path", "{type: string}", "required: true")
	many := func(n int) string {
		var b strings.Builder
		for i := range n {
			fmt.Fprintf(&b, "  /p%d: {get: %s}\n", i, op(fmt.Sprintf("call%d", i)))
		}
		return b.String()
	}
	for name, c := range map[string]struct {
		doc  string
		rule Rule
		line int // 0 if it does not matter
		want string
	}{
		"not a mapping":     {"- a", RuleStructure, 1, "not an OpenAPI document"},
		"empty":             {"# nothing\n", RuleSyntax, 1, "empty"},
		"broken YAML":       {"openapi: 3.1.0\ninfo: [", RuleSyntax, 2, "not valid YAML"},
		"two documents":     {"a: 1\n---\nb: 1", RuleSyntax, 3, "more than one YAML document"},
		"an anchor":         {"a: &x 1", RuleSyntax, 1, "anchors"},
		"a key twice":       {"a: 1\nb: 1\na: 1", RuleSyntax, 3, "already defined"},
		"Swagger":           {"swagger: '2.0'", RuleStructure, 0, "no openapi field"},
		"another version":   {"openapi: 3.2.0", RuleStructure, 1, "another version"},
		"a version number":  {"openapi: 3.1", RuleStructure, 1, "another version"},
		"no info":           {strings.Replace(call("3.1.0"), "info:", "x-info:", 1), RuleStructure, 0, `no "info"`},
		"an unknown field":  {call("3.1.0", "sumary: x"), RuleStructure, 7, `no field "sumary"`},
		"the same in 3.0":   {call("3.0.3", "sumary: x"), RuleStructure, 7, `no field "sumary"`},
		"in the any-method": {document("3.0.3", secure, "  /a: {x-amazon-apigateway-any-method: "+op("a", "sumary: x")+"}", ""), RuleStructure, 7, `no field "sumary"`},
		"no description":    {call("3.1.0", "responses: {'200': {}}"), RuleStructure, 7, `no "description"`},
		"no calls":          {document("3.1.0", secure, "  /a: {}", ""), RuleOperation, 7, "no operation"},
		"no paths":          {document("3.1.0", secure, "  {}", ""), RuleOperation, 0, "no calls"},

		"another file":        {schema("3.1.0", "{$ref: 'other.yaml#/S'}"), RuleReference, 10, "out of the document"},
		"the network":         {schema("3.0.3", "{$ref: 'https://example.com/s.json'}"), RuleReference, 10, "out of the document"},
		"unused other file":   {document("3.1.0", secure, "  /a: {get: "+op("a")+"}", "  schemas:\n    U: {$ref: 'other.yaml'}"), RuleReference, 10, "out of the document"},
		"nothing there":       {schema("3.1.0", "{$ref: '#/components/schemas/None'}"), RuleReference, 10, "nothing at"},
		"a path item outside": {document("3.1.0", secure, "  /a: {$ref: 'paths.yaml'}", ""), RuleReference, 7, "out of the document"},
		"beside a ref":        {schema("3.0.3", "{type: object, properties: {a: {$ref: '#/components/schemas/Text', description: x}}}"), RuleUnsupported, 10, "beside a $ref"},
		"a limit by a ref":    {schema("3.1.0", "{type: object, properties: {a: {$ref: '#/components/schemas/Text', maxLength: 5}}}"), RuleUnsupported, 10, "beside a $ref"},
		"a ref to itself":     {schema("3.1.0", "{$ref: '#/components/schemas/S'}"), RuleReference, 10, "back to itself"},
		"an inline loop":      {schema("3.1.0", "{type: object, properties: {a: {type: array, items: {$ref: '#/components/schemas/S/properties/a'}}}}"), RuleUnsupported, 10, "contains itself"},

		"no function":          {document("3.1.0", "security: [{aws: []}]", "  /a: {get: "+op("a")+"}", ""), RuleFunction, 6, "which function"},
		"a bad function":       {document("3.1.0", "security: [{aws: []}]\nx-rdk-function: My_Function", "  /a: {get: "+op("a")+"}", ""), RuleFunction, 5, "not the name"},
		"an unknown extension": {call("3.1.0", "x-rdk-funtion: mail"), RuleExtension, 7, "x-rdk-funtion"},
		"in a schema":          {schema("3.1.0", "{type: string, x-rdk-aut: iam}"), RuleExtension, 10, "x-rdk-aut"},
		"capitals":             {call("3.1.0", "X-Rdk-Function: mail"), RuleExtension, 7, "X-Rdk-Function"},
		"the wrong place":      {document("3.1.0", secure+"\ntags: [{name: a, x-rdk-function: mail}]", "  /a: {get: "+op("a")+"}", ""), RuleExtension, 6, "does nothing here"},
		"auth on a call":       {call("3.1.0", "x-rdk-auth: iam"), RuleExtension, 7, "does nothing here"},

		"part of a segment":   {path("/labels/{id}:restore", id), RulePath, 7, "only whole segments"},
		"text before":         {path("/labels/v{id}", id), RulePath, 7, "not one whole variable"},
		"two in a segment":    {path("/{a}{b}"), RulePath, 7, "only whole segments"},
		"a catch-all inside":  {path("/{id+}/x"), RulePath, 7, "not the last segment"},
		"a slash at the end":  {path("/a/"), RulePath, 7, "empty segment"},
		"a space":             {path("'/a b'"), RulePath, 7, "character"},
		"a wildcard of IAM":   {path("/a*b"), RulePath, 7, "character"},
		"an escape":           {path("/a%2Fb"), RulePath, 7, "character"},
		"a variable twice":    {path("/{id}/{id}", id), RulePath, 7, "two variables"},
		"no parameter":        {path("/a/{id}"), RulePath, 7, "no parameter describes it"},
		"the second stage":    {path("/canary"), RuleCanary, 7, "for new code that the pipeline tests"},
		"under that stage":    {path("/canary/{id}", id), RuleCanary, 7, "for new code that the pipeline tests"},
		"no parameter beside": {path("/a/{id}/{b}", id), RulePath, 7, "{b}"},
		"no variable":         {path("/a", id), RulePath, 7, "the path has no {id}"},
		"the same shape": {document("3.1.0", secure, "  /a/{id}: {get: "+op("a", "parameters: ["+id+"]")+"}\n"+
			"  /a/{x}: {post: "+op("b", "parameters: ["+strings.Replace(id, "id", "x", 1)+"]")+"}", ""), RulePath, 8, "same path as /a/{id}"},

		"no id":              {strings.Replace(call("3.1.0"), "operationId: a, ", "", 1), RuleOperation, 7, "no operationId"},
		"the same id":        {document("3.1.0", secure, "  /a: {get: "+op("a")+"}\n  /b: {get: "+op("a")+"}", ""), RuleOperation, 8, "on line 7 too"},
		"the same name":      {document("3.1.0", secure, "  /a: {get: "+op("get-a")+"}\n  /b: {get: "+op("getA")+"}", ""), RuleName, 8, "same name in Go"},
		"the same file":      {document("3.1.0", secure, "  /a: {get: "+op("getURL")+"}\n  /b: {get: "+op("getUrl")+"}", ""), RuleName, 8, "same name in Go"},
		"no name":            {document("3.1.0", secure, "  /a: {get: "+op("'???'")+"}", ""), RuleName, 7, "no name in Go"},
		"trace":              {document("3.1.0", secure, "  /a: {trace: "+op("a")+"}", ""), RuleOperation, 7, "TRACE"},
		"too many":           {document("3.1.0", secure, many(301), ""), RuleOperation, 6, "301 calls"},
		"a shared path item": {document("3.1.0", secure, "  /a: {$ref: '#/components/pathItems/P'}\n  /b: {$ref: '#/components/pathItems/P'}", "  pathItems:\n    P: {get: "+op("a")+"}"), RuleOperation, 11, "two paths share"},

		"nothing wrong":     {path("/a"), "", 0, ""},
		"a body in a GET":   {document("3.1.0", secure, "  /a: {get: "+op("a", "requestBody: {content: {application/json: {schema: {}}}}")+"}", ""), RuleOperation, 7, "cannot have a body"},
		"two content types": {call("3.1.0", "requestBody: {content: {application/json: {schema: {}}, text/plain: {}}}"), RuleUnsupported, 7, "more than one content type"},
		"any image":         {call("3.1.0", "requestBody: {content: {image/*: {}}}"), RuleUnsupported, 7, "not one content type"},
		"no schema":         {call("3.1.0", "requestBody: {content: {application/json: {}}}"), RuleUnsupported, 7, "no schema"},
		"limits of bytes":   {call("3.1.0", "requestBody: {content: {image/png: {schema: {type: string, maxLength: 5}}}}"), RuleUnsupported, 7, "as bytes"},
		"a body with 204":   {call("3.1.0", "responses: {'204': {description: x, content: {application/json: {schema: {}}}}}"), RuleOperation, 7, "has no body"},
		"no responses":      {strings.Replace(call("3.1.0"), "responses: {'204': {description: Done}}", "summary: x", 1), RuleOperation, 7, "no responses"},
		"a status of 100":   {call("3.1.0", "responses: {'100': {description: x}}"), RuleOperation, 7, "not a status"},
		"a cookie header":   {call("3.1.0", "responses: {'200': {description: x, headers: {Set-Cookie: {schema: {type: string}}}}}"), RuleUnsupported, 7, "Set-Cookie"},
		"a list header":     {call("3.1.0", "responses: {'200': {description: x, headers: {X-A: {schema: {type: array}}}}}"), RuleUnsupported, 7, "a header of a reply"},

		"a cookie":            {path("/a", parameter("a", "cookie", "{type: string}")), RuleUnsupported, 7, "cookies"},
		"authorization":       {path("/a", parameter("Authorization", "header", "{type: string}")), RuleUnsupported, 7, "ignores"},
		"a list in one value": {path("/a", parameter("a", "query", "{type: array, items: {type: string}}", "explode: false")), RuleUnsupported, 7, "one value with commas"},
		"another style":       {path("/a", parameter("a", "query", "{type: object}", "style: deepObject")), RuleUnsupported, 7, "style form"},
		"an object":           {path("/a", parameter("a", "query", "{type: object}")), RuleUnsupported, 7, "a list of them"},
		"null in the query":   {path("/a", parameter("a", "query", "{type: [string, 'null']}")), RuleUnsupported, 7, "cannot be null"},
		"a list in the path":  {path("/{id}", parameter("id", "path", "{type: array, items: {type: string}}", "required: true")), RuleUnsupported, 7, "a list in the path"},
		"a parameter twice":   {path("/a", parameter("a", "query", "{type: string}"), parameter("a", "query", "{type: string}")), RuleOperation, 7, "there twice"},

		"null twice":           {schema("3.1.0", "{oneOf: [{type: [string, 'null']}, {type: 'null'}]}"), RuleUnsupported, 10, "null fits two"},
		"two nulls":            {schema("3.1.0", "{oneOf: [{type: 'null'}, {type: string}, {type: 'null'}]}"), RuleUnsupported, 10, "null fits two"},
		"const outside type":   {schema("3.1.0", "{anyOf: [{type: string}, {type: integer, const: null}]}"), RuleUnsupported, 10, "a choice between schemas"},
		"enum outside type":    {schema("3.1.0", "{anyOf: [{type: string}, {type: integer, enum: [null]}]}"), RuleUnsupported, 10, "a choice between schemas"},
		"null outside enum":    {schema("3.1.0", "{anyOf: [{type: string}, {type: 'null', enum: [a]}]}"), RuleUnsupported, 10, "a choice between schemas"},
		"allOf without a type": {schema("3.1.0", "{allOf: [{}, {properties: {a: {type: string}}}]}"), RuleUnsupported, 10, "no part of the allOf has a type"},
		"type without null":    {schema("3.1.0", "{type: string, oneOf: [{const: a}, {type: 'null'}]}"), RuleUnsupported, 10, "leaves null out"},
		"types of a choice":    {schema("3.1.0", "{type: [string, 'null'], oneOf: [{const: a}, {type: 'null'}]}"), RuleUnsupported, 10, "another type"},
		"allOf without null":   {schema("3.1.0", "{type: string, allOf: [{type: [string, 'null']}]}"), RuleUnsupported, 10, "leaves null out"},
		"oneOf":                {schema("3.1.0", "{oneOf: [{type: string}, {type: integer}]}"), RuleUnsupported, 10, "choice between schemas"},
		"not":                  {schema("3.1.0", "{type: string, not: {const: a}}"), RuleUnsupported, 10, `"not"`},
		"a wrong keyword":      {schema("3.1.0", "{type: string, maxLenght: 5}"), RuleUnsupported, 10, `"maxLenght"`},
		"nullable in 3.1":      {schema("3.1.0", "{type: string, nullable: true}"), RuleUnsupported, 10, `"nullable"`},
		"readOnly":             {schema("3.1.0", "{type: object, properties: {a: {type: string, readOnly: true}}}"), RuleUnsupported, 10, `"readOnly"`},
		"an unknown format":    {schema("3.1.0", "{type: string, format: hostname}"), RuleUnsupported, 10, `format "hostname"`},
		"a format of texts":    {schema("3.1.0", "{type: integer, format: uuid}"), RuleUnsupported, 10, `format "uuid"`},
		"a wrong limit":        {schema("3.1.0", "{type: integer, maxLength: 5}"), RuleUnsupported, 10, "says nothing"},
		"no type":              {schema("3.1.0", "{properties: {a: {type: string}}}"), RuleUnsupported, 10, "no type"},
		"two types":            {schema("3.1.0", "{type: [string, integer]}"), RuleUnsupported, 10, "several types"},
		"lookahead":            {schema("3.1.0", "{type: string, pattern: '(?=a)'}"), RuleUnsupported, 10, "regular expressions"},
		"required unknown":     {schema("3.1.0", "{type: object, required: [b], properties: {a: {type: string}}}"), RuleUnsupported, 10, `"b" is required`},
		"fields and others":    {schema("3.1.0", "{type: object, properties: {a: {type: string}}, additionalProperties: {type: string}}"), RuleUnsupported, 10, "others with a schema"},
		"enum without null":    {schema("3.0.3", "{type: string, nullable: true, enum: [a]}"), RuleUnsupported, 10, "null would be refused"},
		"enum of others":       {schema("3.1.0", "{type: string, enum: [a, 1]}"), RuleUnsupported, 10, "not of type string"},
		"enum twice":           {schema("3.1.0", "{type: integer, enum: [1, 1.0]}"), RuleUnsupported, 10, "there twice"},
		"allOf with a type":    {schema("3.1.0", "{allOf: [{$ref: '#/components/schemas/Other'}, {type: string}]}"), RuleUnsupported, 10, "in an allOf"},
		"a type in Go":         {schema("3.1.0", "{type: string, x-go-type: os.File}"), RuleExtension, 10, "x-go-type"},
		"a field twice":        {schema("3.1.0", "{allOf: [{$ref: '#/components/schemas/Other'}, {type: object, properties: {o: {type: integer}}}]}"), RuleUnsupported, 0, "two parts"},
		"closed in allOf":      {schema("3.1.0", "{allOf: [{$ref: '#/components/schemas/Other'}, {type: object, additionalProperties: false}]}"), RuleUnsupported, 10, "refuses the fields"},
		"allOf of itself":      {schema("3.1.0", "{allOf: [{$ref: '#/components/schemas/S'}, {type: object}]}"), RuleUnsupported, 10, "part of itself"},
		"objects compared":     {schema("3.1.0", "{type: array, uniqueItems: true, items: {type: object}}"), RuleUnsupported, 10, "compares only"},
		"enum past int32":      {schema("3.1.0", "{type: integer, format: int32, enum: [2147483648]}"), RuleUnsupported, 10, "does not fit the format int32"},
		"many integers":        {schema("3.1.0", "{type: integer, enum: ["+strings.Repeat("1, ", 50)+"1]}"), RuleUnsupported, 10, "more than 50 integers"},
		"a wrong limit's type": {schema("3.1.0", "{type: number, minimum: '1'}"), RuleStructure, 10, "minimum"},
		"true for a limit":     {schema("3.0.3", "{type: number, minimum: true}"), RuleStructure, 10, "minimum"},
		"a multiple of 0":      {schema("3.1.0", "{type: number, multipleOf: 0.0}"), RuleStructure, 10, "multipleOf"},
		"a negative one":       {schema("3.1.0", "{type: number, multipleOf: -1}"), RuleStructure, 10, "multipleOf"},
		"a wrong value":        {schema("3.1.0", "{type: string, maxLength: -1}"), RuleStructure, 10, "maxLength"},
		"false":                {schema("3.1.0", "{type: object, properties: {a: false}}"), RuleUnsupported, 10, "schema false"},
	} {
		t.Run(name, func(t *testing.T) {
			got := problems(t, c.doc, "api.yaml")
			if c.want == "" {
				if got != nil {
					t.Errorf("want no problem: %v", got)
				}
				return
			}
			if !slices.ContainsFunc(got, func(p Problem) bool {
				return p.Rule == c.rule && (c.line == 0 || p.Line == c.line) && strings.Contains(p.Summary+p.Field, c.want)
			}) {
				t.Errorf("no problem of %s in line %d with %q:\n%v\n%s", c.rule, c.line, c.want, got, c.doc)
			}
			if len(got) > 2 {
				t.Errorf("one mistake has %d problems:\n%v", len(got), got)
			}
		})
	}
}

// A person corrects a document in one go, so every mistake has to be there.
func TestAllProblemsAreReportedInTheOrderOfTheLines(t *testing.T) {
	got := problems(t, `openapi: 3.1.0
info: {title: T}
paths:
  /a/{id}:x:
    get: {sumary: x, responses: {'200': {description: x}}}
  /b:
    post:
      operationId: b
      security: []
      x-rdk-function: b
      requestBody: {content: {application/json: {schema: {type: string, not: {}, maxLen: 1}}}}
      responses: {'200': {description: x}}
`, "api.yaml")
	var lines []string
	for _, p := range got {
		lines = append(lines, fmt.Sprintf("%d %s", p.Line, p.Rule))
	}
	want := []string{"2 structure", "4 path", "5 function", "5 operation", "5 security", "5 structure", "9 security", "11 unsupported", "11 unsupported"}
	slices.Sort(lines[2:6])
	if diff := cmp.Diff(want, lines); diff != "" {
		t.Errorf("%s\n%v", diff, got)
	}
	again := problems(t, "openapi: 3.1.0\n", "api.yaml")
	if again.Error() != problems(t, "openapi: 3.1.0\n", "api.yaml").Error() {
		t.Error("the problems are not the same each time")
	}
}

func TestSchemas(t *testing.T) {
	type limits = map[string]any
	for name, c := range map[string]struct {
		version, schema string
		want            Schema
	}{
		"anything":            {"3.1.0", "{}", Schema{Type: TypeAny}},
		"true":                {"3.1.0", "true", Schema{Type: TypeAny}},
		"a map":               {"3.0.3", "{type: object, additionalProperties: {type: integer}}", Schema{Type: TypeMap, Items: &Schema{Type: TypeInteger}}},
		"a free object":       {"3.0.3", "{type: object}", Schema{Type: TypeMap, Items: &Schema{Type: TypeAny}}},
		"an empty object":     {"3.0.3", "{type: object, additionalProperties: false}", Schema{Type: TypeObject, Keywords: limits{"additionalProperties": false}}},
		"nullable":            {"3.0.3", "{type: string, nullable: true}", Schema{Type: TypeString, Nullable: true}},
		"nullable by type":    {"3.1.0", "{type: [string, 'null']}", Schema{Type: TypeString, Nullable: true}},
		"nullable by anyOf":   {"3.1.0", "{anyOf: [{$ref: '#/components/schemas/Text'}, {type: 'null'}]}", Schema{Ref: "Text", Nullable: true}},
		"nullable by allOf":   {"3.0.3", "{nullable: true, allOf: [{$ref: '#/components/schemas/Text'}]}", Schema{Ref: "Text", Nullable: true}},
		"exclusive in 3.0":    {"3.0.3", "{type: integer, minimum: 0, exclusiveMinimum: true, maximum: 5}", Schema{Type: TypeInteger, Keywords: limits{"exclusiveMinimum": json.Number("0"), "maximum": json.Number("5")}}},
		"exclusive in 3.1":    {"3.1.0", "{type: integer, exclusiveMinimum: 0, minimum: -3, exclusiveMaximum: 6}", Schema{Type: TypeInteger, Keywords: limits{"exclusiveMinimum": json.Number("0"), "minimum": json.Number("-3"), "exclusiveMaximum": json.Number("6")}}},
		"of a number":         {"3.1.0", "{type: number, exclusiveMinimum: 0.5}", Schema{Type: TypeNumber, Keywords: limits{"exclusiveMinimum": json.Number("0.5")}}},
		"an enum":             {"3.0.3", "{type: string, nullable: true, enum: [a, null]}", Schema{Type: TypeString, Nullable: true, Enum: []EnumValue{{"a", ""}}}},
		"a const":             {"3.1.0", "{const: 1.0}", Schema{Type: TypeInteger, Enum: []EnumValue{{"1", ""}}, Const: true}},
		"typed consts":        {"3.1.0", "{type: string, oneOf: [{const: a}]}", Schema{Type: TypeString, Enum: []EnumValue{{"a", ""}}}},
		"consts":              {"3.1.0", "{oneOf: [{const: a, title: The A}, {const: b}]}", Schema{Type: TypeString, Enum: []EnumValue{{"a", "The A"}, {"b", ""}}}},
		"allOf":               {"3.1.0", "{allOf: [{$ref: '#/components/schemas/Other'}], required: [o]}", Schema{Type: TypeObject, Properties: []Property{{Name: "o", Required: true, Schema: &Schema{Type: TypeString}}}}},
		"a default":           {"3.1.0", "{type: integer, default: 5}", Schema{Type: TypeInteger, Default: "5"}},
		"an inner ref":        {"3.1.0", "{$ref: '#/components/schemas/Other/properties/o'}", Schema{Type: TypeString}},
		"readOnly that isn't": {"3.0.3", "{type: string, readOnly: false}", Schema{Type: TypeString}},
	} {
		t.Run(name, func(t *testing.T) {
			got := mustParse(t, schema(c.version, c.schema)).Schemas["S"]
			if diff := cmp.Diff(&c.want, got, cmp.FilterPath(func(p cmp.Path) bool { return p.Last().String() == ".At" }, cmp.Ignore())); diff != "" {
				t.Error(diff)
			}
			if got.At.Line == 0 {
				t.Error("the schema does not know its line")
			}
		})
	}
}

// A schema may contain itself, if it has a name.
func TestARecursiveSchema(t *testing.T) {
	d := mustParse(t, schema("3.1.0", "{type: object, properties: {children: {type: array, items: {$ref: '#/components/schemas/S'}}}}"))
	if d.Schemas["S"].Properties[0].Schema.Items.Ref != "S" {
		t.Errorf("S = %+v", d.Schemas["S"])
	}
}

func TestGoName(t *testing.T) {
	for in, want := range map[string]string{
		"modifyThreads": "ModifyThreads", "get-label": "GetLabel", "thread_id": "ThreadId", "a.b/c": "ABC",
		"2fa": "N2fa", "": "", "-": "", "é": "", "URL": "URL",
	} {
		if got := GoName(in); got != want {
			t.Errorf("GoName(%q) = %q, want %q", in, got, want)
		}
	}
}

// References that stand for more than can be read stop at a limit, and in a short time.
func TestSchemasThatGrow(t *testing.T) {
	var b strings.Builder
	for i := range 40 {
		fmt.Fprintf(&b, "    A%d: {type: object, properties: {a: {$ref: '#/components/schemas/A%d/properties/a'}, b: {type: object, properties: {x: {$ref: '#/components/schemas/A%d/properties/b'}, y: {$ref: '#/components/schemas/A%d/properties/b'}}}}}\n", i, i+1, i+1, i+1)
	}
	b.WriteString("    A40: {type: object, properties: {a: {type: string}, b: {type: string}}}")
	got := problems(t, document("3.1.0", secure, "  /a: {post: "+op("a", "requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/A0'}}}}")+"}", "  schemas:\n"+b.String()), "api.yaml")
	if len(got) != 1 || !strings.Contains(got[0].Summary, "more than 20000 schemas") {
		t.Errorf("%v", got)
	}
}

func FuzzParse(f *testing.F) {
	for _, s := range []string{
		"", "a", "{", "[[[[", "- - - a", "? a", "&a *a", "a: |\n b", "openapi: 3.1.0", "openapi: 3.0.0\npaths: {/: null}", "%YAML 1.2\n---\n", "\x00", "a: !!int x",
		`{"openapi":"3.1.0","paths":{"/a":{"get":{"security":[{}]}}}}`,
		document("3.1.0", "security: [{login: [api]}]\nx-rdk-function: a", "  /a: {get: "+op("a")+"}", ""),
		call("3.0.3"), call("3.1.0", "requestBody: {content: {application/json: {schema: {}}}}"), path("/{id+}"),
		schema("3.1.0", "{oneOf: [{const: a}, {type: 'null'}]}"), schema("3.0.3", "{allOf: [{$ref: '#/components/schemas/Other'}, {type: object}]}"),
		document("3.1.0", secure, "  /a: {x-amazon-apigateway-any-method: "+op("a", "x-b: {c: 1}")+", get: "+op("b")+"}", "  x-c: 1"),
		schema("3.1.0", "{type: integer, minimum: 1e400}"), schema("3.1.0", "{$ref: '#'}"), schema("3.1.0", "{$ref: '#/%zz/~2'}"),
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		for _, file := range []string{"api.yaml", "api.json"} {
			d, err := Parse(raw, file)
			if (d == nil) == (err == nil) {
				t.Fatalf("a document %v with the error %v", d, err)
			}
			if err != nil {
				_ = err.Error()
				continue
			}
			for _, c := range d.Calls {
				if (c.Auth.Check == AuthToken) != (c.Auth.Pool != "" && c.Auth.Scope != "") {
					t.Fatalf("a token of any sort: %+v", c)
				}
				if c.Auth.Check == "" || c.Function == "" || c.GoName == "" {
					t.Fatalf("an incomplete call: %+v", c)
				}
			}
			checkRoundTrip(t, d)
		}
	})
}

// The depth is limited before the parser sees the document, as it would run out of stack.
func TestADeepDocumentIsRefusedQuickly(t *testing.T) {
	for name, doc := range map[string]string{
		"lists": strings.Repeat("[", 500000), "mappings": strings.Repeat("{a: ", 200000), "dashes": strings.Repeat("- ", 500000),
		"closed": strings.Repeat("[", 150) + strings.Repeat("]", 150), "large": strings.Repeat("a", 3<<20),
	} {
		for _, file := range []string{"a.yaml", "a.json"} {
			if got := problems(t, doc, file); len(got) != 1 || got[0].Rule != RuleSyntax {
				t.Errorf("%s: %v", name, got)
			}
		}
	}
}

// rdk's own starter tests send them.
func TestExamplesAreKept(t *testing.T) {
	d := mustParse(t, document("3.1.0", secure, `  /a/{one}/{two}/{three}/{four}:
    get:
      operationId: a
      responses: {"200": {description: d}}
      parameters:
        - {name: one, in: path, required: true, schema: {type: string, example: in schema}, example: a1}
        - {name: two, in: path, required: true, schema: {type: integer}, examples: {first: {$ref: "#/components/examples/Two"}, second: {value: 3}}}
        - {name: three, in: path, required: true, schema: {type: string, examples: [x, y]}}
        - {name: four, in: path, required: true, schema: {type: string}, examples: {away: {externalValue: "https://example.com/x"}}}`,
		`  examples: {Two: {value: 2}}`))
	p := d.Calls[0].Parameters
	got := []string{p[0].Example, p[0].Schema.Example, p[1].Example, p[2].Example, p[2].Schema.Example, p[3].Example}
	if want := []string{`"a1"`, `"in schema"`, "2", "", `"x"`, ""}; !slices.Equal(got, want) {
		t.Errorf("examples = %q, want %q", got, want)
	}
}
