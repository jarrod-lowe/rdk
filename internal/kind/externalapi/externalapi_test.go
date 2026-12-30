package externalapi_test

import (
	"errors"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/externalapi"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

func parsed(t *testing.T, fields string) (map[string]any, error) {
	t.Helper()
	m := repofs.NewMem()
	for name, text := range map[string]string{
		"rdk/config.yaml": "kind: config\nname: demo\n",
		"rdk/core.yaml":   "kind: external-api\nname: core\ndescription: d\n" + fields,
	} {
		if err := m.Seed(name, []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	defs, _, err := parse.Dir(m, "rdk")
	for _, d := range defs {
		if d.Name == "core" {
			return d.Attrs, err
		}
	}
	return nil, err
}

const one = "project: acme-core\naddress: api\nopenapi: https://github.com/acme-org/acme-core/blob/main/rdk-managed/openapi/core.json\n"

func TestADefinition(t *testing.T) {
	attrs, err := parsed(t, one)
	if err != nil {
		t.Fatal(err)
	}
	k := externalapi.New()
	want := offer.Wanted{Project: "acme-core", Address: "api", Values: []offer.WantedValue{{Address: "api", Value: "arn"}, {Address: "api", Value: "url"}}}
	if got := k.Wanted(attrs); !reflect.DeepEqual(got, want) {
		t.Errorf("wanted = %+v", got)
	}
	inputs, err := k.ModuleCall(attrs)
	if err != nil || !reflect.DeepEqual(inputs, map[string]any{"project": "acme-core", "address": "api"}) {
		t.Errorf("%v, %v", inputs, err)
	}
	if got := k.Fetches(attrs); !reflect.DeepEqual(got, []schema.FetchedFile{{Name: "openapi.json", Address: "https://github.com/acme-org/acme-core/blob/main/rdk-managed/openapi/core.json", Field: "openapi"}}) {
		t.Errorf("%+v", got)
	}
	attrs, err = parsed(t, "project: acme-core\naddress: api\nopenapi: { prod: https://a.example/p?key=secret, default: https://a.example/d }\n")
	if err != nil {
		t.Fatal(err)
	}
	got := k.Fetches(attrs)
	if len(got) != 2 || got[0].Name != "openapi.default.json" || got[1].Name != "openapi.prod.json" || got[1].Field != "openapi.prod" || strings.Contains(got[1].Shown(), "secret") {
		t.Errorf("%+v", got)
	}
}

func TestBadDefinitionsAreRefused(t *testing.T) {
	with := func(address string) string { return "project: acme-core\naddress: api\nopenapi: " + address + "\n" }
	for name, c := range map[string]struct{ fields, code, says string }{
		"no document":            {"project: acme-core\naddress: api\n", diag.CodeMissingField, "openapi"},
		"no address":             {"project: acme-core\nopenapi: https://a.example/\n", diag.CodeMissingField, "address"},
		"a bad address":          {strings.Replace(one, "address: api", "address: The_API", 1), diag.CodeFieldBadFormat, "address"},
		"http":                   {with("http://a.example/openapi.json"), diag.CodeFieldBadFormat, "https://"},
		"a file":                 {with("file:///etc/passwd"), diag.CodeFieldBadFormat, "https://"},
		"a path here":            {with("api/openapi.yaml"), diag.CodeFieldBadFormat, "https://"},
		"no host":                {with("https:///openapi.json"), diag.CodeFieldBadFormat, "server"},
		"a user and a password":  {with("https://me:hunter2@a.example/"), diag.CodeFieldBadFormat, "password"},
		"a user":                 {with("https://hunter2@a.example/"), diag.CodeFieldBadFormat, "password"},
		"a line break":           {with(`"https://a.example/hunter2\nx"`), diag.CodeFieldBadFormat, "not an address"},
		"a token":                {with("https://raw.githubusercontent.com/a/b/main/c.json?token=hunter2"), diag.CodeFieldBadFormat, "token"},
		"one of them is http":    {with("{ default: https://a.example/, prod: http://a.example/ }"), diag.CodeFieldBadFormat, "openapi.prod"},
		"one of them is a list":  {with("{ default: [https://a.example/] }"), diag.CodeFieldNotString, "openapi.default"},
		"a field of an http-api": {one + "burst: 1\n", diag.CodeUnknownField, "burst"},
	} {
		_, err := parsed(t, c.fields)
		var de *diag.Error
		if !errors.As(err, &de) || de.Code != c.code || !strings.Contains(de.Summary, c.says) {
			t.Errorf("%s: %v, want %s about %q", name, err, c.code, c.says)
		}
		if err != nil && strings.Contains(err.Error()+de.Hint, "hunter2") {
			t.Errorf("%s: the message has the password: %v", name, err)
		}
	}
}

// document has these lines in paths. A call has the security that its document says.
func document(paths string) []byte {
	return []byte(`{"openapi": "3.1.0", "info": {"title": "t", "version": "1"}, "security": [{"aws": []}],
"components": {"securitySchemes": {"aws": {"type": "http", "scheme": "aws4-hmac-sha256"}, "login": {"type": "http", "scheme": "bearer"}, "key": {"type": "apiKey", "in": "header", "name": "k"}}},
"paths": {` + paths + "}}")
}

func get(path, id, more string) string {
	params := ""
	for _, m := range regexp.MustCompile(`\{(\w+)\}`).FindAllStringSubmatch(path, -1) {
		params += `, "parameters": [{"name": "` + m[1] + `", "in": "path", "required": true, "schema": {"type": "string"}}]`
	}
	return `"` + path + `": {"get": {"operationId": "` + id + `", "responses": {"200": {"description": "d"}}` + params + more + `}}`
}

func read(t *testing.T, fields string, files map[string][]byte) map[string]any {
	t.Helper()
	attrs, err := parsed(t, fields)
	if err != nil {
		t.Fatal(err)
	}
	out, wrong := externalapi.New().WithFetched(attrs, files)
	if len(wrong) > 0 {
		t.Fatalf("%+v", wrong)
	}
	return out
}

func calls(names ...string) map[string]any { return map[string]any{"calls": names} }

// everything is what tests can have: a test login is for a user pool of this project's, so it opens no
// call of another's.
var everything = []offer.Capability{offer.Principal, offer.KeyValue, offer.TestLogin}

// What the document says of a call decides if it can be named.
func TestWhichCallsCanBeNamed(t *testing.T) {
	k := externalapi.New()
	attrs := read(t, one, map[string][]byte{"openapi.json": document(strings.Join([]string{
		get("/a", "signed", ""), get("/b", "login", `, "security": [{"login": ["api"]}]`), get("/c", "open", `, "security": []`),
		get("/d", "key", `, "security": [{"key": []}]`), get("/e", "either", `, "security": [{"aws": []}, {"login": []}]`), get("/f", "both", `, "security": [{"aws": [], "key": []}]`),
	}, ","))})
	for call, want := range map[string]struct{ code, says string }{
		"signed": {}, "login": {diag.CodeConnectionCallToken, "login token"}, "open": {diag.CodeConnectionCallOpen, "asks nothing"},
		"key": {diag.CodeConnectionCallSecurity, "rdk does not know"}, "either": {diag.CodeConnectionCallSecurity, "several schemes"}, "both": {diag.CodeConnectionCallSecurity, "several schemes"},
		"gone": {diag.CodeConnectionCallUnknown, "rdk-fetched/core/openapi.json"},
	} {
		fe := k.CheckConnection("core", attrs, calls(call), everything)
		_, err := k.Effects("core", attrs, calls(call), nil, everything)
		if want.code == "" {
			if fe != nil || err != nil {
				t.Errorf("%s: %+v, %v", call, fe, err)
			}
			continue
		}
		if fe == nil || fe.Code != want.code || fe.Field != "calls[0]" || !strings.Contains(fe.Summary, want.says) || !strings.Contains(fe.Hint, "can make are signed") || strings.Contains(fe.Hint, "x-rdk") || err == nil {
			t.Errorf("%s: %+v, %v", call, fe, err)
		}
	}
	if fe := k.CheckConnection("core", read(t, one, map[string][]byte{"openapi.json": document(get("/c", "open", `, "security": []`))}), calls("open"), nil); fe == nil || !strings.Contains(fe.Hint, "a role can make none") {
		t.Errorf("%+v", fe)
	}
}

func resources(t *testing.T, attrs, settings map[string]any) (allow, deny []string) {
	t.Helper()
	effects, err := externalapi.New().Effects("core", attrs, settings, nil, []offer.Capability{offer.Principal})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range effects {
		r, err := e.Render(func(output, suffix string) string { return output + suffix })
		if err != nil {
			t.Fatal(err)
		}
		if p, _ := r.Policy(); p.Effect == "Deny" {
			deny = p.Resources
		} else {
			allow = p.Resources
		}
	}
	return allow, deny
}

// Every copy counts for what is denied, and an open call for where a request goes.
func TestThePolicyForSeveralCopies(t *testing.T) {
	byType := "project: acme-core\naddress: api\nopenapi: { default: https://a.example/d, prod: https://a.example/p }\n"
	thread := get("/threads/{id}", "getThread", "")
	attrs := read(t, byType, map[string][]byte{
		"openapi.default.json": document(thread + "," + get("/threads/count", "count", "")),
		"openapi.prod.json":    document(thread + "," + get("/threads/open", "open", `, "security": []`) + "," + get("/threads/key", "key", `, "security": [{"key": []}]`)),
	})
	if fe := externalapi.New().CheckConnection("core", attrs, calls("getThread"), nil); fe != nil {
		t.Fatalf("%+v", fe)
	}
	const at = "execution_arn/$default/GET/threads/"
	allow, deny := resources(t, attrs, calls("getThread"))
	if !slices.Equal(allow, []string{at + "*"}) || !slices.Equal(deny, []string{at + "*/*", at + "count", at + "key", "execution_arn/$default/*%2F*", "execution_arn/$default/*%2f*"}) {
		t.Errorf("allow %q, deny %q", allow, deny)
	}
	if fe := externalapi.New().CheckConnection("core", attrs, calls("count"), nil); fe == nil || fe.Code != diag.CodeConnectionCallUnknown || !strings.Contains(fe.Summary, "rdk-fetched/core/openapi.prod.json") {
		t.Errorf("a call that is not in prod: %+v", fe)
	}
	// Every request with this value goes to an open call in one of them.
	where := map[string]any{"calls": []string{"getThread"}, "where": map[string]any{"id": "open"}}
	if fe := externalapi.New().CheckConnection("core", attrs, where, nil); fe == nil || fe.Code != diag.CodeConnectionCallsOverlap || !strings.Contains(fe.Summary, `"open"`) {
		t.Errorf("%+v", fe)
	}
	where["where"] = map[string]any{"id": "a"}
	if allow, deny := resources(t, attrs, where); !slices.Equal(allow, []string{at + "a"}) || len(deny) > 0 {
		t.Errorf("allow %q, deny %q", allow, deny)
	}

	changed := strings.Replace(thread, `"schema": {"type": "string"}`, `"schema": {"type": "integer"}`, 1)
	attrs = read(t, byType, map[string][]byte{"openapi.default.json": document(thread), "openapi.prod.json": document(changed)})
	if fe := externalapi.New().CheckConnection("core", attrs, calls("getThread"), nil); fe == nil || fe.Code != diag.CodeConnectionCallDiffers || !strings.Contains(fe.Summary, "its parameters") {
		t.Errorf("%+v", fe)
	}
	described := strings.Replace(thread, `"description": "d"`, `"description": "e"`, 1)
	attrs = read(t, byType, map[string][]byte{"openapi.default.json": document(thread), "openapi.prod.json": document(described)})
	if fe := externalapi.New().CheckConnection("core", attrs, calls("getThread"), nil); fe != nil {
		t.Errorf("%+v", fe)
	}
}

// Such an API answers GET /openapi.json to anyone, though its document does not say so.
func TestTheDocumentsOwnAddressCounts(t *testing.T) {
	attrs := read(t, one, map[string][]byte{"openapi.json": document(get("/{name}", "file", ""))})
	settings := map[string]any{"calls": []string{"file"}, "where": map[string]any{"name": "openapi.json"}}
	if fe := externalapi.New().CheckConnection("core", attrs, settings, nil); fe == nil || fe.Code != diag.CodeConnectionCallsOverlap {
		t.Errorf("%+v", fe)
	}
	// One that has the call itself, and is not rdk's, says who can make it.
	attrs = read(t, one, map[string][]byte{"openapi.json": document(get("/openapi.json", "document", ""))})
	if fe := externalapi.New().CheckConnection("core", attrs, calls("document"), nil); fe != nil {
		t.Errorf("%+v", fe)
	}
}

func TestADocumentThatRdkCannotUse(t *testing.T) {
	k := externalapi.New()
	attrs, err := parsed(t, one)
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"nothing": "", "a page": "<!DOCTYPE html><html><body>Sign in</body></html>", "another JSON": `{"message":"Not Found"}`,
		"no id":  string(document(`"/a": {"get": {"responses": {"200": {"description": "d"}}}}`)),
		"escape": string(document(get("/a", `a\u001b[31m\n::error::x`, `, "requestBody": {"content": {}}`))),
	} {
		_, fe := k.FormatFetched("the document", []byte(text))
		if fe == nil || fe.Code != diag.CodeFetchedUnusable || fe.Hint == "" || strings.ContainsAny(fe.Summary, "\n\x1b") {
			t.Errorf("%s: %+v", name, fe)
		}
		if _, wrong := k.WithFetched(attrs, map[string][]byte{"openapi.json": []byte(text)}); len(wrong) != 1 || !strings.Contains(wrong[0].Hint, "rdk fetch core") || wrong[0].Field != "openapi" {
			t.Errorf("%s: %+v", name, wrong)
		}
	}
	if _, err := k.API(attrs); err == nil {
		t.Error("a definition without its copy has an API")
	}
}

func TestCompareFetched(t *testing.T) {
	k := externalapi.New()
	saved, fe := k.FormatFetched("the document", document(get("/a", "a", "")+","+get("/b", "b", "")))
	if fe != nil {
		t.Fatal(fe)
	}
	uses := []map[string]any{calls("a")}
	if c, err := k.CompareFetched(saved, document(get("/b", "b", "")+","+get("/a", "a", "")), uses); err != nil || !c.Same() {
		t.Errorf("%+v, %v", c, err)
	}
	if c, err := k.CompareFetched(saved, document(get("/a", "a", "")), uses); err != nil || len(c.Breaks) != 0 || len(c.Others) != 1 {
		t.Errorf("%+v, %v", c, err)
	}
	if c, err := k.CompareFetched(saved, document(get("/b", "b", "")), uses); err != nil || len(c.Breaks) != 1 {
		t.Errorf("%+v, %v", c, err)
	}
	// rdk cannot use it now, and can still see that the call is as it was, or gone.
	broken := get("/c", "c", `, "requestBody": {"content": {}}`)
	if c, err := k.CompareFetched(saved, document(get("/a", "a", "")+","+broken), uses); err != nil || len(c.Breaks) != 0 || !strings.Contains(strings.Join(c.Others, " "), "rdk can use") {
		t.Errorf("%+v, %v", c, err)
	}
	if c, err := k.CompareFetched(saved, document(broken), uses); err != nil || len(c.Breaks) != 1 {
		t.Errorf("%+v, %v", c, err)
	}
	for _, page := range []string{"", "<html></html>", `{"message":"Not Found"}`, "a: b"} {
		if c, err := k.CompareFetched(saved, []byte(page), uses); err == nil {
			t.Errorf("%q: %+v", page, c)
		}
	}
}

func TestTheReadmesPart(t *testing.T) {
	facts := externalapi.New().CatalogueItem(read(t, one, map[string][]byte{"openapi.json": document(get("/a", "strange", ""))}))
	if len(facts) != 4 || facts[0].Value != "acme-core" || facts[3].Value != "rdk-fetched/core/openapi.json" {
		t.Errorf("%+v", facts)
	}
	for _, f := range facts {
		if !f.Code || strings.Contains(f.Value, "strange") {
			t.Errorf("%+v", f)
		}
	}
}
