package httpapi

import (
	"fmt"
	"io/fs"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/cors"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/openapi"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

const file = "api/openapi.yaml"

// What a function and tests can have through a connection.
var (
	function = []offer.Capability{offer.Principal, offer.KeyValue}
	theTests = []offer.Capability{offer.Principal, offer.KeyValue, offer.TestLogin}
)

func read(t *testing.T, text string) map[string]any {
	t.Helper()
	attrs, ds := New().WithDocument(map[string]any{"name": "core", "description": "d", "openapi": file}, []byte(text))
	if len(ds) > 0 {
		t.Fatal(ds)
	}
	return attrs
}

func TestWhereADocumentCanBe(t *testing.T) {
	f, _ := New().Schema().Field(documentField)
	pattern := regexp.MustCompile(f.Pattern)
	for path, want := range map[string]bool{
		"api/openapi.yaml": true, "openapi.yml": true, "a/b-c/d_e.f.json": true, ".github/x.yaml": true,
		"": false, "/etc/x.yaml": false, "../x.yaml": false, "a/../../x.yaml": false, "a/./x.yaml": false, "a//x.yaml": false,
		"rdk/core.yaml": false, "rdk-managed/x.json": false, ".rdk/x.yaml": false, ".git/x.yaml": false,
		"api/openapi.txt": false, "api": false, "a b.yaml": false, "a\\b.yaml": false, "${x}.yaml": false, "https://x.example/a.yaml": false, "x.yaml\n": false,
	} {
		fe := validate(map[string]any{documentField: path})
		if got := pattern.MatchString(path) && fe == nil; got != want {
			t.Errorf("%q: %v, %+v", path, got, fe)
		}
		if fe != nil && (fe.Code != diag.CodeFieldBadFormat || fe.Hint == "") {
			t.Errorf("%q: %+v", path, fe)
		}
	}
}

// Each group of rules has a code of its own, with the document's file and line.
func TestAMistakeInTheDocument(t *testing.T) {
	good := documentText("list GET /a", "one POST /b")
	body := func(s string) string {
		return "      requestBody: { content: { application/json: { schema: " + s + " } } }\n"
	}
	logins := documentText("list GET /a", "one POST /b login")
	seen := map[string]bool{}
	for name, tt := range map[string]struct {
		text, code string
		line       int
	}{
		"not YAML":        {"openapi: [", diag.CodeAPISyntax, 1},
		"another version": {strings.Replace(good, "3.1.0", "3.2.0", 1), diag.CodeAPIStructure, 1},
		"a reference":     {good + "      requestBody: { $ref: \"other.yaml#/x\" }\n", diag.CodeAPIReference, 15},
		"an extension":    {good + "      x-rdk-oops: 1\n", diag.CodeAPIExtension, 15},
		"no function":     {strings.Replace(good, "x-rdk-function: fn\n", "", 1), diag.CodeAPICallFunction, 7},
		"open to all":     {good + "      security: []\n", diag.CodeAPICallOpen, 15},
		"or nobody":       {strings.Replace(good, "security: [{ aws: [] }]", "security: [{ aws: [] }, {}]", 1), diag.CodeAPICallOpen, 4},
		"no security":     {strings.Replace(good, "security: [{ aws: [] }]\n", "", 1), diag.CodeAPICallOpen, 7},
		"an API key":      {strings.Replace(good, "type: http, scheme: aws4-hmac-sha256, x-rdk-auth: iam", "type: apiKey, in: header, name: x", 1), diag.CodeAPICallOpen, 5},
		"a path":          {strings.Replace(good, "/b:", "/b/:", 1), diag.CodeAPIPath, 11},
		"a reserved path": {strings.Replace(good, "/b:", "/openapi.json:\n    get: { operationId: own, responses: { \"200\": { description: d } } }", 1), diag.CodeAPIPathReserved, 12},
		"the other stage": {strings.Replace(good, "/b:", "/canary/b:", 1), diag.CodeAPIPathCanary, 11},
		"an operation":    {strings.Replace(good, "operationId: one", "operationId: list", 1), diag.CodeAPIOperation, 13},
		"unsupported":     {good + body("{ not: { type: string } }"), diag.CodeAPIUnsupported, 15},
		"open at the top": {strings.Replace(documentText("list GET /a", "one POST /b open"), "security: [{ aws: [] }]", "security: [{ anyone: [] }]", 1), diag.CodeAPICallOpen, 4},
		"no scope":        {strings.Replace(logins, "login: [api]", "login: []", 1), diag.CodeAPICallToken, 16},
		"two callers":     {strings.Replace(logins, "x-rdk-function: me", "x-rdk-function: fn", 1), diag.CodeFunctionCallersMixed, 12},
		"a name":          {strings.Replace(good, "operationId: one", "operationId: List", 1), diag.CodeAPIName, 13},
	} {
		attrs, ds := New().WithDocument(map[string]any{documentField: file}, []byte(tt.text))
		if attrs != nil || len(ds) == 0 {
			t.Errorf("%s: %v", name, ds)
			continue
		}
		i := slices.IndexFunc(ds, func(d diag.Diagnostic) bool { return d.Code == tt.code })
		if i < 0 || ds[i].File != file || ds[i].At != tt.line || ds[i].Summary == "" || ds[i].Hint == "" {
			t.Errorf("%s: %+v", name, ds)
		}
		seen[tt.code] = true
	}
	for rule, code := range codes {
		if !seen[code] {
			t.Errorf("no document here breaks a rule of %q, which is %s", rule, code)
		}
	}
}

// Whatever a document says, a call either has AWS's check or there is no API.
func TestNoCallIsOpen(t *testing.T) {
	base := documentText("list GET /a", "rest ANY /{path+}")
	inCall := func(s string) string {
		return strings.Replace(base, "      operationId: list\n", "      operationId: list\n      "+s+"\n", 1)
	}
	inTop := func(s string) string { return strings.Replace(base, "security: [{ aws: [] }]", s, 1) }
	scheme := func(s string) string {
		return strings.Replace(base, "{ type: http, scheme: aws4-hmac-sha256, x-rdk-auth: iam }", s, 1)
	}
	for _, text := range []string{
		base, inCall("security: []"), inCall("security: [{}]"), inCall("security: [{ aws: [] }, {}]"), inCall("security: null"), inCall("security: none"),
		inCall("security: [{ aws: [] }]"), inCall("security: [{ other: [] }]"), inCall("x-amazon-apigateway-auth: { type: NONE }"), inCall("x-rdk-auth: none"),
		inTop(""), inTop("security: []"), inTop("security: [{}]"), inTop("security: null"), inTop("x-security: [{ aws: [] }]"),
		scheme("{ type: http, scheme: aws4-hmac-sha256 }"), scheme("{ type: http, scheme: aws4-hmac-sha256, x-rdk-auth: none }"),
		scheme("{ type: http, scheme: aws4-hmac-sha256, x-rdk-auth: IAM }"), scheme("{ type: http, scheme: none, x-rdk-auth: open, description: d }"),
		scheme("{ type: http, scheme: none }"), inCall("security: [{ aws: [] }, { aws: [] }]"), scheme("{ type: http, scheme: bearer, x-rdk-auth: iam }"), scheme("{ type: http, scheme: basic }"),
	} {
		attrs, ds := New().WithDocument(map[string]any{documentField: file}, []byte(text))
		if len(ds) > 0 {
			if attrs != nil {
				t.Error("a document with a mistake was used")
			}
			continue
		}
		checkRoutes(t, attrs, 2)
		// With web pages, the call for any method is six routes, each with the same check.
		attrs[cors.Field] = []string{"https://app.example.com"}
		checkRoutes(t, attrs, 7)
	}
	for _, f := range New().Schema().Fields {
		if f.Name == cors.Field {
			continue // which pages a browser lets make the calls (DD-57). It opens none, as is seen above
		}
		if regexp.MustCompile(`(?i)auth|secur|open$|public|cors|iam`).MatchString(f.Name) {
			t.Errorf("a definition has %q: nothing in it may say who gets in", f.Name)
		}
	}
}

// The one call that names an open scheme is open, and the module is told of it twice: in its route,
// and in the list of open calls. Any other stays closed.
func TestAnOpenCall(t *testing.T) {
	text := documentText("list GET /a", "one GET /b/{id} open", "two POST /c open")
	attrs := read(t, text)
	attrs["open_requests_per_second"], attrs["open_burst"] = 3, "${var.x}"
	got, err := New().ModuleCall(attrs)
	open := map[string]any{"function": "pub", "authorization": "NONE"}
	want := map[string]any{"description": "d", "document_function": "fn", "open_requests_per_second": 3, "open_burst": "${var.x}",
		"functions":   map[string]any{"fn": "${module.fn.function_arn}", "pub": "${module.pub.function_arn}"},
		"routes":      map[string]any{"GET /a": map[string]any{"function": "fn", "authorization": "AWS_IAM"}, "GET /b/{id}": open, "POST /c": open},
		"open_routes": map[string]any{"GET /b/{id}": map[string]any{}, "POST /c": map[string]any{}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
	limited := read(t, strings.Replace(text, "x-rdk-auth: open", "x-rdk-auth: open, x-rdk-requests-per-second: 7, x-rdk-burst: 9", 1))
	got, err = New().ModuleCall(limited)
	each := map[string]any{"requests_per_second": 7, "burst": 9}
	if err != nil || !reflect.DeepEqual(got["open_routes"], map[string]any{"GET /b/{id}": each, "POST /c": each}) {
		t.Errorf("%v, %v", got, err)
	}
	for name, change := range map[string]func(*openapi.Call){
		"any path":     func(c *openapi.Call) { c.CatchAll = true },
		"any method":   func(c *openapi.Call) { c.Method = openapi.AnyMethod },
		"a pool":       func(c *openapi.Call) { c.Auth.Pool = "people" },
		"a scope":      func(c *openapi.Call) { c.Auth.Scope = "api" },
		"no reason":    func(c *openapi.Call) { c.Auth.Reason = "" },
		"not by name":  func(c *openapi.Call) { c.Auth = openapi.Auth{Unknown: openapi.UnknownOpen} },
		"a role's own": func(c *openapi.Call) { c.Auth.Check = openapi.AuthIAM },
	} {
		d := *attrs[document].(*openapi.Document)
		d.Calls = slices.Clone(d.Calls)
		change(&d.Calls[1])
		if in, err := New().ModuleCall(map[string]any{document: &d}); err == nil {
			t.Errorf("%s: %v", name, in)
		}
	}
	for _, u := range New().CallsFunctions(attrs) {
		if u.Anyone != (u.Function == "pub") || (len(u.LimitsFrom) == 0) != u.Anyone {
			t.Errorf("%+v", u)
		}
	}
}

// With web pages, a call for any method is a route for each method but OPTIONS, which would take a
// browser's check, and nothing else of it differs. What pages may send and read is in the
// document.
func TestAnAPIForWebPages(t *testing.T) {
	text := documentText("list GET /a", "rest ANY /{path+}", "get GET /{path+}", "mine ANY /b login", "one POST /c open")
	text = strings.Replace(text, "      operationId: list\n      responses: { \"200\": { description: d } }\n",
		"      operationId: list\n      parameters: [{ name: If-Match, in: header, schema: { type: string } }]\n      responses: { \"200\": { description: d, headers: { ETag: { schema: { type: string } } } } }\n", 1)
	attrs := read(t, text)
	before, err := New().ModuleCall(attrs)
	if err != nil || len(before["routes"].(map[string]any)) != 5 || before["cors_origins"] != nil || before["cors_methods"] != nil {
		t.Errorf("without web pages: %v, %v", before, err)
	}
	iam := map[string]any{"function": "fn", "authorization": "AWS_IAM"}
	login := map[string]any{"function": "me", "authorization": "JWT", "pool": "people", "scope": `${module.people.scopes["api"]}`}
	open := map[string]any{"function": "pub", "authorization": "NONE"}
	routes := map[string]any{"GET /a": iam, "GET /{path+}": iam, "POST /c": open}
	for _, method := range []string{"DELETE", "GET", "HEAD", "PATCH", "POST", "PUT"} {
		routes[method+" /b"], routes[method+" /{path+}"] = login, iam
	}
	for name, v := range map[string]any{"a list": []string{"https://app.example.com"}, "none in this environment": []string{}, "by type": "${var.x}"} {
		attrs[cors.Field] = v
		got, err := New().ModuleCall(attrs)
		want := map[string]any{"cors_origins": v, "cors_methods": []string{"DELETE", "GET", "HEAD", "PATCH", "POST", "PUT"},
			"cors_request_headers": []string{"authorization", "content-type", "if-match"}, "cors_reply_headers": []string{"etag"}, "routes": routes}
		for key, value := range before { // nothing else is another
			if want[key] == nil {
				want[key] = value
			}
		}
		if diff := cmp.Diff(want, got); err != nil || diff != "" {
			t.Errorf("%s: %v\n%s", name, err, diff)
		}
	}
	attrs[cors.Field] = schema.ByType{"default": []string{}}
	if _, err := New().ModuleCall(attrs); err == nil {
		t.Error("lists by type of environment got to the module")
	}

	// An open call for any method is refused as it is, and not made six open routes.
	d := *attrs[document].(*openapi.Document)
	d.Calls = slices.Clone(d.Calls)
	i := slices.IndexFunc(d.Calls, func(c openapi.Call) bool { return c.OperationID == "one" })
	d.Calls[i].Method = openapi.AnyMethod
	if in, err := New().ModuleCall(map[string]any{document: &d, cors.Field: []string{}}); err == nil {
		t.Error(in["routes"])
	}

	facts := New().CatalogueItem(attrs)
	if !slices.ContainsFunc(facts, func(f schema.Fact) bool {
		return f.Value == "rest, ANY /{path+}, to fn, as a route for each of DELETE HEAD PATCH POST PUT"
	}) {
		t.Errorf("%+v", facts)
	}
}

// The call for a browser's check is a mistake only with web pages, and has its line in the document.
func TestADocumentThatWebPagesCannotUse(t *testing.T) {
	text := []byte(documentText("list GET /a", "check OPTIONS /a"))
	for name, tt := range map[string]struct {
		pages any
		wrong bool
	}{"no field": {nil, false}, "pages": {[]string{"https://app.example.com"}, true}, "none": {[]string{}, true}, "by type": {schema.ByType{"default": []string{}}, true}} {
		attrs := map[string]any{documentField: file}
		if tt.pages != nil {
			attrs[cors.Field] = tt.pages
		}
		_, ds := New().WithDocument(attrs, text)
		if !tt.wrong {
			if len(ds) > 0 {
				t.Errorf("%s: %v", name, ds)
			}
			continue
		}
		if len(ds) != 1 || ds[0].Code != diag.CodeAPIOperation || ds[0].File != file || ds[0].At != 11 || ds[0].Hint == "" {
			t.Errorf("%s: %+v", name, ds)
		}
	}
}

func TestWhichWebPages(t *testing.T) {
	f, _ := New().Schema().Field(cors.Field)
	if !f.ByType || !strings.Contains(f.Description, "opens none") {
		t.Errorf("%+v", f)
	}
	if fe := validate(map[string]any{documentField: file, cors.Field: []string{"https://app.example.com/"}}); fe == nil || fe.Code != diag.CodeCORSOrigin {
		t.Errorf("%+v", fe)
	}
	own := map[string]any{cors.Field: []string{"http://localhost:5173"}}
	if got := New().CheckSettings(own, []schema.Settings{{Where: "live", Type: "prod"}}); len(got) != 1 || got[0].Code != diag.CodeCORSOrigin {
		t.Errorf("%+v", got)
	}
	if got := New().CheckSettings(own, []schema.Settings{{Where: "test", Type: "dev"}}); len(got) > 0 {
		t.Errorf("%+v", got)
	}
	b, err := fs.ReadFile(New().ModuleFS(), "main.tf")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(fmt.Sprintf(`max_age += %d\n`, cors.MaxAgeSeconds)).Match(b) || strings.Contains(string(b), "allow_credentials") {
		t.Error("the module does not say how long a browser remembers, or lets cookies through")
	}
}

func checkRoutes(t *testing.T, attrs map[string]any, n int) {
	t.Helper()
	inputs, err := New().ModuleCall(attrs)
	if err != nil {
		t.Fatal(err)
	}
	routes := inputs["routes"].(map[string]any)
	if len(routes) != n {
		t.Errorf("there are %d routes and not %d", len(routes), n)
	}
	for key, r := range routes {
		if r.(map[string]any)["authorization"] != "AWS_IAM" {
			t.Errorf("%s: %v", key, r)
		}
	}
}

func TestModuleCall(t *testing.T) {
	attrs := read(t, strings.Replace(documentText("list GET /a", "one GET /a/{id}", "rest ANY /{path+}"), "      operationId: rest\n", "      operationId: rest\n      x-rdk-function: old\n", 1))
	attrs["burst"], attrs["limits_policy"] = 7, "x"
	got, err := New().ModuleCall(attrs)
	route := func(f string) map[string]any { return map[string]any{"function": f, "authorization": "AWS_IAM"} }
	want := map[string]any{"description": "d", "burst": 7, "document_function": "fn",
		"functions": map[string]any{"fn": "${module.fn.function_arn}", "old": "${module.old.function_arn}"},
		"routes":    map[string]any{"GET /a": route("fn"), "GET /a/{id}": route("fn"), "ANY /{path+}": route("old")}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
	// The pool's module says who its tokens are from, for which apps, and what a scope is there.
	logins := read(t, documentText("list GET /a", "one GET /b login", "two GET /c login"))
	got, err = New().ModuleCall(logins)
	login := map[string]any{"function": "me", "authorization": "JWT", "pool": "people", "scope": `${module.people.scopes["api"]}`}
	want = map[string]any{"description": "d", "document_function": "fn",
		"functions": map[string]any{"fn": "${module.fn.function_arn}", "me": "${module.me.function_arn}"},
		"routes":    map[string]any{"GET /a": route("fn"), "GET /b": login, "GET /c": login},
		"pools":     map[string]any{"people": map[string]any{"issuer": "${module.people.issuer}", "client_ids": "${module.people.client_ids}", "test_client_ids": "${module.people.test_client_ids}"}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v, %v", got, err)
	}
	for name, a := range map[string]openapi.Auth{
		"no pool": {Check: openapi.AuthToken, Scope: "api"}, "no scope": {Check: openapi.AuthToken, Pool: "people"},
		"a role with a scope": {Check: openapi.AuthIAM, Scope: "api"}, "a role with a pool": {Check: openapi.AuthIAM, Pool: "people"},
	} {
		d := *logins[document].(*openapi.Document)
		d.Calls = slices.Clone(d.Calls)
		d.Calls[1].Auth = a
		if in, err := New().ModuleCall(map[string]any{document: &d}); err == nil {
			t.Errorf("%s: %v", name, in)
		}
	}
	// What did not come from a document that was read makes nothing.
	doc := attrs[document].(*openapi.Document)
	unknown := *doc
	unknown.Calls = slices.Clone(doc.Calls)
	unknown.Calls[1].Auth.Check = ""
	unpublished, nobody := *doc, *doc
	unpublished.Published, nobody.PublishedBy = nil, ""
	twice := *doc
	twice.Calls = append(slices.Clone(doc.Calls), doc.Calls[0])
	for name, d := range map[string]any{"none": nil, "no calls": &openapi.Document{}, "no check": &unknown, "a call twice": &twice,
		"nothing to publish": &unpublished, "nobody to publish it": &nobody} {
		if in, err := New().ModuleCall(map[string]any{document: d}); err == nil {
			t.Errorf("%s: %v", name, in)
		}
	}
}

func TestTheFunctionsOfADocument(t *testing.T) {
	uses := New().CallsFunctions(read(t, documentText("list GET /a", "one GET /b")))
	if len(uses) != 1 || uses[0].Function != "fn" || uses[0].File != file || uses[0].Line != 8 || uses[0].MaxTimeoutSeconds != 30 {
		t.Errorf("%+v", uses)
	}
	if got := New().CallsFunctions(map[string]any{}); got != nil {
		t.Error(got)
	}
	from := map[string]string{}
	for _, u := range New().CallsFunctions(read(t, documentText("list GET /a", "one GET /b login"))) {
		from[u.Function] = strings.Join(u.LimitsFrom, " ")
	}
	if want := map[string]string{"fn": "caller path", "me": "token"}; !reflect.DeepEqual(from, want) {
		t.Errorf("limits can be from %v, want %v", from, want)
	}
}

// Calls can share what is at the top of the document, and each such token is there once.
func TestTheTokensOfADocument(t *testing.T) {
	text := documentText("list GET /a", "one GET /b login")
	got := New().TokensOf(read(t, text))
	if len(got) != 1 || got[0].Pool != "people" || got[0].Scope != "api" || got[0].File != file || got[0].PoolLine != 5 || got[0].ScopeLine != 16 || got[0].PoolField == "" || got[0].ScopeField == "" {
		t.Errorf("%+v", got)
	}
	shared := strings.NewReplacer("security: [{ aws: [] }]", "security: [{ login: [api] }]", "      security: [{ login: [api] }]\n", "", "x-rdk-function: me", "x-rdk-function: fn").Replace(text)
	if got := New().TokensOf(read(t, shared)); len(got) != 1 {
		t.Errorf("%+v", got)
	}
	if got := New().TokensOf(read(t, documentText("list GET /a"))); got != nil {
		t.Errorf("%+v", got)
	}
	if got := New().TokensOf(map[string]any{}); got != nil {
		t.Errorf("%+v", got)
	}
}

// rdk's own values are in the module and in the schema, and must be the same.
func TestTheModuleHasRdksOwnValues(t *testing.T) {
	b, err := fs.ReadFile(New().ModuleFS(), "variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"requests_per_second", "burst", "log_retention_days", "open_requests_per_second", "open_burst"} {
		f, _ := New().Schema().Field(name)
		_, block, _ := strings.Cut(string(b), `variable "`+name+`" {`)
		block, _, _ = strings.Cut(block, "\n}")
		if !regexp.MustCompile(`default +=\s`+fmt.Sprint(f.RdkDefault)+`\n`).MatchString(block) || !regexp.MustCompile(`nullable +=\sfalse`).MatchString(block) {
			t.Errorf("%s is not %v in the module, or can be null", name, f.RdkDefault)
		}
		if f.Min != nil && *f.Min < 1 {
			t.Errorf("%s can be %d", name, *f.Min)
		}
	}
}

func TestNameNeeds(t *testing.T) {
	needs, err := New().NameNeeds(nil, naming.Environment{Name: "dev", Account: "123456789012", Region: "ap-southeast-2"})
	if err != nil || len(needs) != 3 || needs[0].Input != "name" || needs[1].Input != "log_group_name" || needs[2].Input != "errors_alarm_name" || needs[2].Qualifier != "errors" {
		t.Errorf("%+v, %v", needs, err)
	}
}

func TestAConnection(t *testing.T) {
	attrs := read(t, documentText(mail...))
	set := func(calls ...string) map[string]any { return map[string]any{callsSetting: calls} }
	for name, tt := range map[string]struct {
		calls                []string
		code, field, summary string
	}{
		"good":               {[]string{"getThread"}, "", "", ""},
		"unknown":            {[]string{"listThreads", "getThreads"}, diag.CodeConnectionCallUnknown, "calls[1]", "getThreads"},
		"cannot be told off": {[]string{"getThread", "messages"}, diag.CodeConnectionCallsOverlap, "calls", `"other" of "core"`},
	} {
		fe := New().CheckConnection("core", attrs, set(tt.calls...), function)
		if tt.code == "" {
			if fe != nil {
				t.Errorf("%s: %+v", name, fe)
			}
			continue
		}
		if fe == nil || fe.Code != tt.code || fe.Field != tt.field || !strings.Contains(fe.Summary, tt.summary) || fe.Hint == "" {
			t.Errorf("%s: %+v", name, fe)
		}
	}
	if fe := New().CheckConnection("core", map[string]any{}, set("a"), function); fe == nil || fe.Code != diag.CodeInternal {
		t.Errorf("%+v", fe)
	}
	if _, err := New().Effects("core", attrs, set("nothing"), nil, nil); err == nil {
		t.Error("a connection to no call has effects")
	}

	// A function has no login token, so it is offered the other calls, if there are any.
	logins := read(t, documentText("list GET /a", "one GET /b login"))
	if fe := New().CheckConnection("core", logins, set("list"), function); fe != nil {
		t.Errorf("%+v", fe)
	}
	if fe := New().CheckConnection("core", logins, set("list", "one"), function); fe == nil || fe.Code != diag.CodeConnectionCallToken || fe.Field != "calls[1]" || !strings.Contains(fe.Hint, "make are list;") {
		t.Errorf("%+v", fe)
	}
	if fe := New().CheckConnection("core", logins, set("oen"), function); fe == nil || fe.Code != diag.CodeConnectionCallUnknown || strings.Contains(fe.Hint, "one") {
		t.Errorf("%+v", fe)
	}
	if fe := New().CheckConnection("core", read(t, documentText("one GET /b login")), set("one"), function); fe == nil || !strings.Contains(fe.Hint, "a role can make none") {
		t.Errorf("%+v", fe)
	}
	if _, err := New().Effects("core", logins, set("one"), nil, nil); err == nil {
		t.Error("a connection to a call with a login token has effects")
	}

	// Tests can have a login. No policy is needed for such a call: the token is the leave.
	if fe := New().CheckConnection("core", logins, set("list", "one"), theTests); fe != nil {
		t.Errorf("%+v", fe)
	}
	if fe := New().CheckConnection("core", logins, set("oen"), theTests); fe == nil || fe.Code != diag.CodeConnectionCallUnknown || !strings.Contains(fe.Hint, "list, one") {
		t.Errorf("%+v", fe)
	}
	for calls, want := range map[string]string{"list": "policy url", "one": "url", "list one": "policy url"} {
		effects, err := New().Effects("core", logins, set(strings.Fields(calls)...), nil, theTests)
		var got []string
		for _, e := range effects {
			if p, ok := e.Policy(); ok {
				got = append(got, "policy")
				if output, suffix, _ := p.Resources[0].Ref(); len(p.Resources) != 1 || output != outputARN || !strings.HasSuffix(suffix, "/GET/a") {
					t.Errorf("%s: %+v", calls, p)
				}
			}
			if p, ok := e.Pair(); ok {
				got = append(got, p.Key)
			}
		}
		if err != nil || strings.Join(got, " ") != want {
			t.Errorf("%s: %v, %v", calls, got, err)
		}
	}
	if _, err := New().Effects("core", logins, set("nothing"), nil, theTests); err == nil {
		t.Error("a connection to no call has effects")
	}

	var many, ids []string
	for i := range 120 {
		many, ids = append(many, fmt.Sprintf("call%d GET /a-rather-long-name-for-a-part-of-a-path/%d", i, i)), append(ids, fmt.Sprintf("call%d", i))
	}
	if fe := New().CheckConnection("core", read(t, documentText(many...)), set(ids...), function); fe == nil || fe.Code != diag.CodePermissionsTooLarge {
		t.Errorf("%+v", fe)
	}
}

// Nobody needs leave for an open call, so a function cannot connect to one. Tests can name it, and
// get the address and no permission for it.
func TestAConnectionToAnOpenCall(t *testing.T) {
	attrs := read(t, documentText("list GET /a", "one GET /b/{type} open"))
	settings := func(calls string, where bool) map[string]any {
		out := map[string]any{callsSetting: strings.Fields(calls)}
		if where {
			out[whereSetting] = map[string]any{"type": "email"}
		}
		return out
	}
	fe := New().CheckConnection("core", attrs, settings("list one", false), function)
	if fe == nil || fe.Code != diag.CodeConnectionCallOpen || fe.Field != "calls[1]" || !strings.Contains(fe.Summary, `"one"`) || !strings.Contains(fe.Hint, "needs only the API's address") || !strings.Contains(fe.Hint, "make are list;") {
		t.Errorf("%+v", fe)
	}
	if _, err := New().Effects("core", attrs, settings("one", false), nil, function); err == nil {
		t.Error("a function's connection to an open call has effects")
	}
	if fe := New().CheckConnection("core", read(t, documentText("one GET /b open")), settings("one", false), function); fe == nil || !strings.Contains(fe.Hint, "a role can make none") {
		t.Errorf("%+v", fe)
	}
	for calls, want := range map[string]string{"list": "policy url", "one": "url", "list one": "policy url"} {
		if fe := New().CheckConnection("core", attrs, settings(calls, false), theTests); fe != nil {
			t.Errorf("%s: %+v", calls, fe)
		}
		effects, err := New().Effects("core", attrs, settings(calls, false), nil, theTests)
		var got []string
		for _, e := range effects {
			if p, ok := e.Policy(); ok {
				got = append(got, "policy")
				if _, suffix, _ := p.Resources[0].Ref(); len(p.Resources) != 1 || !strings.HasSuffix(suffix, "/GET/a") {
					t.Errorf("%s: %+v", calls, p)
				}
			}
			if p, ok := e.Pair(); ok {
				got = append(got, p.Key)
			}
		}
		if err != nil || strings.Join(got, " ") != want {
			t.Errorf("%s: %v, %v", calls, got, err)
		}
	}
	// AWS asks no policy about it, so it cannot hold it to one value.
	fe = New().CheckConnection("core", attrs, settings("one", true), theTests)
	if fe == nil || fe.Code != diag.CodeConnectionWhereVariable || fe.Field != "where.type" || !strings.Contains(fe.Summary, `"one", which anyone may make`) || fe.Hint == "" {
		t.Errorf("%+v", fe)
	}
	if _, err := New().Effects("core", attrs, settings("one", true), nil, theTests); err == nil {
		t.Error("a value for an open call has effects")
	}
}

// A value for a variable has to fit every call that is named, so that none is left without a
// limit that somebody thinks is there.
func TestAConnectionWithAValue(t *testing.T) {
	attrs := read(t, documentText("prepare POST /messages/{type}", "one GET /messages/{type}/{id}", "list GET /messages", "file GET /files/{path+}", "sms GET /kinds/sms", "kind GET /kinds/{type}"))
	for name, tt := range map[string]struct {
		calls                []string
		where                map[string]any
		code, field, summary string
	}{
		"good":                  {[]string{"prepare", "one"}, map[string]any{"type": "email"}, "", "", ""},
		"two values":            {[]string{"one"}, map[string]any{"type": "email", "id": "a-1._~B"}, "", "", ""},
		"not in the path":       {[]string{"prepare"}, map[string]any{"kind": "email"}, diag.CodeConnectionWhereVariable, "where.kind", `"prepare" does not have`},
		"only in one path":      {[]string{"prepare", "list"}, map[string]any{"type": "email"}, diag.CodeConnectionWhereVariable, "where.type", `"list" does not have`},
		"the rest of a path":    {[]string{"file"}, map[string]any{"path": "a"}, diag.CodeConnectionWhereVariable, "where.path", `the rest of the path in the call "file"`},
		"nothing":               {[]string{"prepare"}, map[string]any{}, diag.CodeEmptyField, "where", "is empty"},
		"goes to another call":  {[]string{"kind"}, map[string]any{"type": "sms"}, diag.CodeConnectionCallsOverlap, "where", `goes to the call "sms"`},
		"a wildcard":            {[]string{"prepare"}, map[string]any{"type": "e*"}, diag.CodeFieldBadFormat, "where.type", "not one plain part"},
		"what cannot be a text": {[]string{"prepare"}, map[string]any{"type": 1}, diag.CodeFieldBadFormat, "where.type", "not one plain part"},
	} {
		settings := map[string]any{callsSetting: tt.calls, whereSetting: tt.where}
		fe := New().CheckConnection("core", attrs, settings, function)
		_, err := New().Effects("core", attrs, settings, nil, nil)
		if (err == nil) != (tt.code == "") {
			t.Errorf("%s: the effects have the error %v", name, err)
		}
		if tt.code == "" {
			if fe != nil {
				t.Errorf("%s: %+v", name, fe)
			}
			continue
		}
		if fe == nil || fe.Code != tt.code || fe.Field != tt.field || !strings.Contains(fe.Summary, tt.summary) || fe.Hint == "" {
			t.Errorf("%s: %+v", name, fe)
		}
	}
	for calls, tt := range map[string]struct{ value, summary string }{
		"a GET /{type}":              {"openapi.json", "GET /openapi.json, which rdk adds"},
		"a GET /{id}/{type}/{rest+}": {"email", `the call "a" with other values`},
	} {
		fe := New().CheckConnection("core", read(t, documentText(calls)), map[string]any{callsSetting: []string{"a"}, whereSetting: map[string]any{"type": tt.value}}, function)
		if fe == nil || fe.Code != diag.CodeConnectionCallsOverlap || fe.Field != "where" || !strings.Contains(fe.Summary, tt.summary) || fe.Hint == "" {
			t.Errorf("%s: %+v", calls, fe)
		}
	}
	effects, err := New().Effects("core", attrs, map[string]any{callsSetting: []string{"prepare"}, whereSetting: map[string]any{"type": "email"}}, nil, nil)
	if err != nil || len(effects) != 1 {
		t.Fatalf("%+v, %v", effects, err)
	}
	r, err := effects[0].Render(func(_, suffix string) string { return "arn" + suffix })
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := r.Policy(); !ok || p.Effect != "Allow" || !slices.Equal(p.Resources, []string{"arn/$default/POST/messages/email"}) {
		t.Errorf("%+v", p)
	}
}

// AWS checks the scope of a login token and not the path, so no value can be promised.
func TestAValueDoesNotLimitALogin(t *testing.T) {
	attrs := read(t, documentText("signed GET /{type}/a", "login GET /{type}/b login"))
	for _, tt := range []struct {
		calls []string
		ok    bool
	}{{[]string{"signed"}, true}, {[]string{"login"}, false}, {[]string{"signed", "login"}, false}} {
		settings := map[string]any{callsSetting: tt.calls, whereSetting: map[string]any{"type": "email"}}
		fe := New().CheckConnection("core", attrs, settings, theTests)
		_, err := New().Effects("core", attrs, settings, nil, theTests)
		if (fe == nil) != tt.ok || (err == nil) != tt.ok {
			t.Errorf("%v: %+v, %v", tt.calls, fe, err)
		}
		if fe != nil && (fe.Code != diag.CodeConnectionWhereVariable || fe.Field != "where.type" || !strings.Contains(fe.Summary, `"login"`)) {
			t.Errorf("%v: %+v", tt.calls, fe)
		}
	}
}

func TestWhatAValueCanBe(t *testing.T) {
	var where schema.Field
	for _, f := range New().Offer().Settings {
		if f.Name == whereSetting {
			where = f
		}
	}
	pattern := regexp.MustCompile(where.Item.Pattern)
	for value, want := range map[string]bool{
		"email": true, "Email-2": true, "a.b": true, "a_b~c": true, "...": false, "..a": true, "-": true, "123": true,
		"": false, ".": false, "..": false, "a/b": false, "*": false, "e?": false, "${aws:x}": false, "a b": false, "a%2Fb": false, "a+b": false, "a:b": false, "é": false, "email\n": false, "{type}": false, "a\"b": false,
	} {
		if pattern.MatchString(value) != want {
			t.Errorf("%q: %v", value, !want)
		}
	}
}

// What a function is given, as IAM reads it: the calls it names and no others, of this API
// and no other, by no other action.
func TestThePolicyOfAConnection(t *testing.T) {
	attrs := read(t, documentText(mail...))
	effects, err := New().Effects("core", attrs, map[string]any{callsSetting: []string{"getThread", "modify"}}, nil, []offer.Capability{offer.Principal, offer.KeyValue})
	if err != nil {
		t.Fatal(err)
	}
	var statements []perm.Out
	address := ""
	for _, e := range effects {
		r, err := e.Render(func(ref, suffix string) string {
			if ref == outputARN {
				return "arn:aws:execute-api:ap-southeast-2:123456789012:abcdefghij" + suffix
			}
			return "https://abcdefghij.example"
		})
		if err != nil {
			t.Fatal(err)
		}
		if p, ok := r.Policy(); ok {
			statements = append(statements, perm.Out{Deny: p.Effect == "Deny", Actions: p.Actions, Resources: p.Resources})
			if !slices.Equal(p.Actions, []string{"execute-api:Invoke"}) || len(p.Condition) > 0 {
				t.Errorf("%+v", p)
			}
		}
		if kv, ok := r.Pair(); ok {
			address = kv.Key + "=" + kv.Value
		}
	}
	if address != "url=https://abcdefghij.example" {
		t.Error(address)
	}
	allows := func(resource string) bool {
		yes := false
		for _, s := range statements {
			if slices.ContainsFunc(s.Resources, func(p string) bool { return like(p, resource) }) {
				if s.Deny {
					return false
				}
				yes = true
			}
		}
		return yes
	}
	api := "arn:aws:execute-api:ap-southeast-2:123456789012:abcdefghij"
	for resource, want := range map[string]bool{
		api + "/$default/GET/threads/a":                                                 true,
		api + "/$default/POST/threads:modify":                                           true,
		api + "/$default/GET/threads":                                                   false,
		api + "/$default/GET/threads/count":                                             false,
		api + "/$default/GET/threads/a/messages":                                        false,
		api + "/$default/DELETE/threads/a":                                              false,
		api + "/$default/PUT/hooks/a":                                                   false,
		api + "/other/GET/threads/a":                                                    false,
		strings.Replace(api, "abcdefghij", "klmnopqrst", 1) + "/$default/GET/threads/a": false,
	} {
		if allows(resource) != want {
			t.Errorf("%s: %v", resource, !want)
		}
	}
}

func TestTheReadmesPart(t *testing.T) {
	facts := New().CatalogueItem(read(t, documentText("list GET /a")))
	if want := []schema.Fact{{Name: "OpenAPI document", Value: file, Code: true}, {Name: "Call", Value: "list, GET /a, to fn", Code: true}}; !reflect.DeepEqual(facts, want) {
		t.Errorf("%+v", facts)
	}
	facts = New().CatalogueItem(read(t, documentText("one GET /b login")))
	if want := "one, GET /b, to me, for a login to people with the scope api"; len(facts) != 2 || facts[1].Value != want {
		t.Errorf("%+v", facts)
	}
	// An open call says so, with its limit and the reason, so that a change of any of them shows.
	open := documentText("one GET /b open")
	for name, tt := range map[string]struct {
		text   string
		change map[string]any
		want   string
	}{
		"nothing said":      {open, nil, "one takes requests from anyone, at most `open_requests_per_second` (5 if nothing sets it) a second, and `open_burst` (20 if nothing sets it) at one moment. Why it is open: Before a login"},
		"by the definition": {open, map[string]any{"open_burst": 8}, "one takes requests from anyone, at most `open_requests_per_second` (5 if nothing sets it) a second, and 8 at one moment. Why it is open: Before a login"},
		"by the scheme":     {strings.Replace(open, "x-rdk-auth: open", "x-rdk-auth: open, x-rdk-requests-per-second: 7, x-rdk-burst: 9", 1), map[string]any{"open_burst": 8}, "one takes requests from anyone, at most 7 a second, and 9 at one moment. Why it is open: Before a login"},
	} {
		attrs := read(t, tt.text)
		for k, v := range tt.change {
			attrs[k] = v
		}
		facts := New().CatalogueItem(attrs)
		want := []schema.Fact{{Name: "OpenAPI document", Value: file, Code: true}, {Name: "Call", Value: "one, GET /b, to pub, open to anyone", Code: true}, {Name: "Open to anyone", Value: strings.ReplaceAll(tt.want, "`", "")}}
		if !reflect.DeepEqual(facts, want) {
			t.Errorf("%s: %+v", name, facts)
		}
	}
}

// Functions keep AWS's own address, as one that answers the API cannot wait for its name. Whatever
// has a login for tests gets the name, so that a deployment shows that it works.
func TestWhichAddressAConnectionGives(t *testing.T) {
	attrs := read(t, documentText("list GET /a"))
	settings := map[string]any{callsSetting: []string{"list"}}
	for name, tt := range map[string]struct {
		consumer []offer.Capability
		want     string
	}{
		"a function":       {function, "aws_url"},
		"tests":            {theTests, "url"},
		"tests in browser": {[]offer.Capability{offer.KeyValue, offer.VisitsSite, offer.Principal, offer.TestLogin}, "url"},
		"a custom module":  {[]offer.Capability{offer.Principal, offer.KeyValue, offer.Service}, "aws_url"},
	} {
		effects, err := New().Effects("core", attrs, settings, nil, tt.consumer)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, e := range effects {
			if p, ok := e.Pair(); ok {
				output, _, _ := p.Value.Ref()
				got = append(got, p.Key+"="+output)
				if most, _ := p.ValueLength.Max(); most < len("https://")+maxName {
					t.Errorf("%s: a name can be longer than the %d characters that count", name, most)
				}
			}
		}
		if !slices.Equal(got, []string{"url=" + tt.want}) {
			t.Errorf("%s: gets %v, want %s", name, got, tt.want)
		}
	}
	// Another project's API publishes one address, which is all that is known of it here.
	api, _ := New().API(attrs)
	api.Theirs = true
	effects, err := api.Effects("core", settings, function)
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := effects[len(effects)-1].Pair(); !ok {
		t.Error("no address")
	} else if output, _, _ := p.Value.Ref(); output != "url" {
		t.Errorf("another project's API gives %s", output)
	}
	if got := New().Publishable(attrs).Values[1]; got != (offer.PublishableValue{Name: "url", Output: "url"}) {
		t.Errorf("%+v is published", got)
	}
	if got := New().Outputs(attrs); !slices.Equal(got, []string{"aws_url", "execution_arn", "url"}) {
		t.Errorf("%q", got)
	}
}

func TestAnAPITakesOneDomainName(t *testing.T) {
	if got := New().Capabilities(); !slices.Equal(got, []offer.Capability{offer.DomainName}) {
		t.Errorf("%v", got)
	}
	// Any partition has a certificate for it, as it is in the API's own Region.
	if got := New().DomainUse(); got != (offer.DomainUse{What: "a name for an API", MaxLength: 64, IPv6: true}) {
		t.Errorf("%+v", got)
	}
	render := func(target string) offer.Rendered {
		r, err := offer.DomainEffect(offer.Domain{Name: offer.RefTo("names", ""), Proof: offer.RefTo("proved", ""), Sites: offer.RefTo("sites", "")}).Render(func(output, _ string) string { return target + "." + output })
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	got, err := New().ConnectionInputs([]offer.Rendered{render("main")})
	if err != nil || !reflect.DeepEqual(got, map[string]any{"domain_name": "main.names", "domain_proved": "main.proved"}) {
		t.Errorf("%v, %v", got, err)
	}
	if got, err := New().ConnectionInputs(nil); err != nil || len(got) != 0 {
		t.Errorf("without a name: %v, %v", got, err)
	}
	pair, _ := offer.Pair("K", offer.Literal("v"), offer.Exactly(1)).Render(nil)
	for name, effects := range map[string][]offer.Rendered{"two names": {render("main"), render("other")}, "a pair": {pair}} {
		if _, err := New().ConnectionInputs(effects); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	main, other := emit.Connected{Target: "main"}, emit.Connected{Target: "other"}
	if fe := New().CheckLinks([]emit.Connected{main}); fe != nil {
		t.Errorf("one name: %+v", fe)
	}
	if fe := New().CheckLinks([]emit.Connected{main, other}); fe == nil || fe.Code != diag.CodeConnectionMultiple || fe.Field != "connections.other" || !strings.Contains(fe.Summary, `in "main" and in "other"`) {
		t.Errorf("two names: %+v", fe)
	}
}
