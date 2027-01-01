package deploytests

import (
	"errors"
	"flag"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/externalapi"
	"github.com/jarrod-lowe/rdk/internal/kind/httpapi"
	"github.com/jarrod-lowe/rdk/internal/openapi"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/testkit"
)

func init() { testkit.OwnModule() }

var update = flag.Bool("update", false, "rewrite testdata from current output")

// files is an emitter that keeps what it gets.
type files struct{ managed, seeds map[string]string }

func (f files) Managed(p string, b []byte) error { f.managed[p] = string(b); return nil }
func (f files) Shared(p string, b []byte) error  { return f.Managed(p, b) }
func (f files) Seed(p string, b []byte) error    { f.seeds[p] = string(b); return nil }
func (f files) SeedDir(string, map[string][]byte) error {
	return errors.New("tests have no directory of their own to seed")
}
func (f files) SeedExecutable(p string, b []byte) error { return f.Seed(p, b) }

// api is an http-api whose document has these paths.
func api(t *testing.T, name, paths string, calls ...string) emit.Connected {
	t.Helper()
	attrs, ds := httpapi.New().WithDocument(map[string]any{"name": name, "openapi": "api/openapi.yaml"}, []byte(`openapi: 3.1.0
info: {title: t, version: "1"}
x-rdk-function: core
security: [{aws: []}]
paths:
`+paths+`
components:
  schemas: {Color: {type: string, enum: [red, blue]}}
  securitySchemes:
    aws: {type: apiKey, name: Authorization, in: header, x-rdk-auth: iam}
    login: {type: http, scheme: bearer, x-rdk-auth: token, x-rdk-user-pool: people}
    anyone: {type: http, scheme: none, x-rdk-auth: open, description: Needed before a login}
`))
	if len(ds) > 0 {
		t.Fatal(ds)
	}
	return emit.Connected{Target: name, Kind: "http-api", Attrs: attrs, Settings: map[string]any{"calls": calls}}
}

func generated(t *testing.T, name string, to ...emit.Connected) files {
	t.Helper()
	out := files{map[string]string{}, map[string]string{}}
	if err := (Kind{}).Generate(map[string]any{"name": name}, emit.Context{ModulePath: "example.com/app", Connected: to}, out); err != nil {
		t.Fatal(err)
	}
	return out
}

const everySort = `
  /startup: {get: {operationId: getStartup, summary: s, description: "What the app needs.\nAnd more.", responses: {"200": {description: d}}}}
  /threads/{id}/{color}:
    get:
      operationId: getThread
      parameters:
        - {name: id, in: path, required: true, schema: {type: string}, example: a1}
        - {name: color, in: path, required: true, schema: {$ref: "#/components/schemas/Color"}}
        - {name: page, in: query, required: true, schema: {type: integer}}
        - {name: sort, in: query, schema: {type: string}}
        - {name: tags, in: query, required: true, schema: {type: array, items: {type: string, default: new}}}
        - {name: X-Trace, in: header, required: true, schema: {type: boolean}}
      responses: {"200": {description: d}}
  /threads:modify:
    post:
      operationId: modifyThreads
      requestBody: {required: true, content: {application/json: {schema: {type: object, properties: {a: {type: string}}}}}}
      responses: {"204": {description: d}}
  /pictures/{name}:
    put:
      operationId: putPicture
      parameters: [{name: name, in: path, required: true, schema: {type: string}}]
      requestBody: {required: true, content: {image/png: {}}}
      responses: {"204": {description: d}}
  /old: {get: {operationId: getOld, responses: {"200": {description: d}}}, x-amazon-apigateway-any-method: {operationId: anyOld, responses: {"200": {description: d}}}}
  /files/{path+}: {get: {operationId: getFile}}
  /other: {get: {operationId: other, responses: {"200": {description: d}}}}`

// What the code looks like, for each sort of call. TestDeployTestsEndToEnd, in the root of
// this repository, runs such files.
func TestTheCode(t *testing.T) {
	got := generated(t, "smoke", api(t, "core", everySort, "getStartup", "getThread", "modifyThreads", "putPicture", "anyOld", "getFile"))
	all := maps.Clone(got.seeds)
	all["calls.go"] = got.managed["deploy-tests/smoke/calls.go"]
	if len(got.seeds) != 6 {
		t.Errorf("seeds: %v", slices.Sorted(maps.Keys(got.seeds)))
	}
	for name, text := range all {
		file := filepath.Join("testdata", filepath.Base(name)+".golden")
		if *update {
			if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(string(want), text); diff != "" {
			t.Errorf("%s (-want +got; go test -update rewrites it):\n%s", name, diff)
		}
	}
	if strings.Contains(all["calls.go"], "Other") {
		t.Error("there is code for a call that the definition does not name")
	}
	for _, name := range []string{"deploytest/client.go", "deploytest/deploytest.go", "deploytest/login.go", "deploytest/reply.go"} {
		if got.managed[name] == "" {
			t.Errorf("the project does not get %s", name)
		}
	}
	if len(got.managed) != 5 {
		t.Errorf("managed files: %v", slices.Sorted(maps.Keys(got.managed)))
	}
}

// A call that is named later, in any API, changes no file that is there.
// The tests of scheduled-tests are the same code, in other directories, and say who runs them.
func TestTheCodeOfScheduledTests(t *testing.T) {
	out := files{map[string]string{}, map[string]string{}}
	core := api(t, "core", everySort, "getStartup", "modifyThreads")
	their := theirs(t, "them", "https://a.example/", map[string]string{"openapi.json": "\n  /thing: {get: {operationId: getThing, responses: {\"200\": {description: d}}}}"}, "getThing")
	if err := (Sort{Dir: "scheduled-tests", Scheduled: true}).Generate(map[string]any{"name": "health"}, emit.Context{ModulePath: "example.com/app", Connected: []emit.Connected{core, their}}, out); err != nil {
		t.Fatal(err)
	}
	code := out.managed["scheduled-tests/health/calls.go"]
	if !strings.Contains(code, "the tests in scheduled-tests/health/ may make") || !strings.Contains(code, "as every client does when a function runs") {
		t.Errorf("the code does not say whose it is:\n%s", code)
	}
	if len(out.seeds) != 4 {
		t.Errorf("seeds: %v", slices.Sorted(maps.Keys(out.seeds)))
	}
	for name, text := range out.seeds {
		if !strings.HasPrefix(name, "scheduled-tests/health/") || !strings.Contains(text, "A function in AWS runs") || strings.Contains(text, "pipeline") {
			t.Errorf("%s is not about a schedule:\n%s", name, text)
		}
	}
	writes := out.seeds["scheduled-tests/health/core_modify_threads_call_test.go"]
	for _, want := range []string{"make it clear up after itself", "deploytest.EnvironmentType(t) == deploytest.Prod", `t.Skip("fill in the request`} {
		if !strings.Contains(writes, want) {
			t.Errorf("a test that writes lacks %q:\n%s", want, writes)
		}
	}
	compiles(t, out)
}

// Scheduled tests can visit a site, alone or beside calls and logins.
func TestTheCodeForASite(t *testing.T) {
	site := func(name string) emit.Connected {
		return emit.Connected{Target: name, Kind: "cdn", Attrs: map[string]any{"name": name}, Settings: map[string]any{}}
	}
	scheduled := func(name string, to ...emit.Connected) files {
		t.Helper()
		out := files{map[string]string{}, map[string]string{}}
		if err := (Sort{Dir: "scheduled-tests", Scheduled: true}).Generate(map[string]any{"name": name}, emit.Context{ModulePath: "example.com/app", Connected: to}, out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	alone := scheduled("all-day", site("site"))
	if got := slices.Collect(maps.Keys(alone.seeds)); !slices.Equal(got, []string{"scheduled-tests/all-day/site_opens_test.go"}) {
		t.Fatalf("seeds: %v", got)
	}
	seed, code := alone.seeds["scheduled-tests/all-day/site_opens_test.go"], alone.managed["scheduled-tests/all-day/calls.go"]
	for _, want := range []string{"func TestSiteOpens(t *testing.T) {\n\tallday.Site(t).Get(\"/\").Opened()\n}", "A function in AWS runs", "index.html", "it is yours"} {
		if !strings.Contains(seed, want) {
			t.Errorf("the file lacks %q:\n%s", want, seed)
		}
	}
	for _, want := range []string{`deploytest.NewSite(t, "RDK_SITE_SITE_URL")`, "func Site(t testing.TB) deploytest.Site {"} {
		if !strings.Contains(code, want) {
			t.Errorf("the code lacks %q:\n%s", want, code)
		}
	}
	if strings.Contains(code, "net/http") || strings.Contains(code, "role") || alone.managed["deploytest/site.go"] == "" {
		t.Errorf("for a site alone:\n%s", code)
	}
	compiles(t, alone)

	// Names that look like others, and two sites.
	api := api(t, "core", everySort, "getStartup")
	both := scheduled("health", site("core-get-startup"), api, site("web-app"))
	code = both.managed["scheduled-tests/health/calls.go"]
	if len(both.seeds) != 3 || both.seeds["scheduled-tests/health/web_app_opens_test.go"] == "" || !strings.Contains(code, "func CoreGetStartup2(t testing.TB) deploytest.Site") || !strings.Contains(code, `"RDK_SITE_WEB_APP_URL"`) {
		t.Errorf("seeds %v, and the code:\n%s", slices.Sorted(maps.Keys(both.seeds)), code)
	}
	compiles(t, both)

	if got := scheduled("health", api); got.managed["deploytest/site.go"] != "" {
		t.Error("a project with no site gets the code for one")
	}
}

func TestACallThatIsAddedGetsAFileOfItsOwn(t *testing.T) {
	before := generated(t, "smoke", api(t, "core", everySort, "getStartup"))
	after := generated(t, "smoke", api(t, "api-two", everySort, "getStartup"), api(t, "core", everySort, "getOld", "getStartup"))
	for name, text := range before.seeds {
		if after.seeds[name] != text {
			t.Errorf("%s is not what it was", name)
		}
	}
	want := []string{"deploy-tests/smoke/api_two_get_startup_call_test.go", "deploy-tests/smoke/core_get_old_call_test.go", "deploy-tests/smoke/core_get_startup_call_test.go"}
	if got := slices.Sorted(maps.Keys(after.seeds)); !slices.Equal(got, want) {
		t.Errorf("files = %v, want %v", got, want)
	}
}

// The role can send only the value that a connection's where names, so rdk's code sends it.
func TestAValueForAVariable(t *testing.T) {
	to := api(t, "core", everySort, "getThread")
	to.Settings["where"] = map[string]any{"id": "email"}
	out := generated(t, "smoke", append(testLogins("tester"), to)...) // the value is the API's, whatever comes before it
	if seed := out.seeds["deploy-tests/smoke/core_get_thread_call_test.go"]; strings.Count(seed, `"email"`) != 2 || strings.Contains(seed, `"a1"`) {
		t.Errorf("the tests do not send the value:\n%s", seed)
	}
	calls := out.managed["deploy-tests/smoke/calls.go"]
	for _, want := range []string{"if request.Id == \"\" {\n\t\trequest.Id = \"email\"\n\t}", "The role can send no other."} {
		if !strings.Contains(strings.ReplaceAll(calls, "ID", "Id"), want) {
			t.Errorf("no %q in:\n%s", want, calls)
		}
	}
	if strings.Contains(calls, "request.Color ==") {
		t.Error("a variable without a value has one")
	}
	compiles(t, out)
}

// testLogins are connections to logins of the pool people, which has the scopes api and admin.
func testLogins(names ...string) []emit.Connected {
	attrs := map[string]any{"scopes": map[string]any{"api": "a", "admin": "b"}, "test_logins": map[string]any{
		"tester": map[string]any{"description": "d", "scopes": []string{"api"}}, "all-of-it": map[string]any{"description": "d"}}}
	var out []emit.Connected
	for _, name := range names {
		out = append(out, emit.Connected{Target: "people", Kind: "user-pool", Attrs: attrs, Settings: map[string]any{"test_login": name}})
	}
	return out
}

const withLogins = `
  /startup: {get: {operationId: getStartup, responses: {"200": {description: d}}}}
  /me:
    get: {operationId: getMe, x-rdk-function: me, security: [{login: [api]}], responses: {"200": {description: d}}}
    put:
      operationId: putMe
      x-rdk-function: me
      security: [{login: [api]}]
      requestBody: {required: true, content: {application/json: {schema: {type: object, properties: {a: {type: string}}}}}}
      responses: {"204": {description: d}}
  /all: {get: {operationId: getAll, x-rdk-function: me, security: [{login: [admin]}], responses: {"200": {description: d}}}}`

// A call that takes a login token gets a test login that has its scope, and the others are as
// they are without one.
func TestCallsThatTakeALogin(t *testing.T) {
	core := api(t, "core", withLogins, "getStartup", "getMe", "putMe", "getAll")
	out := generated(t, "smoke", append(testLogins("tester", "all-of-it"), core)...)
	calls := out.managed["deploy-tests/smoke/calls.go"]
	for _, want := range []string{
		"func PeopleTester(t testing.TB) deploytest.Login {", `deploytest.NewLogin(t, "RDK_API_PEOPLE_TEST_LOGIN_TESTER", "tester of people")`, "func PeopleAllOfIt(t testing.TB)",
		"func (c CoreClient) LoggedInAs(login deploytest.Login) CoreClient {", "LoggedInAs is a client that sends a token of the test login with each call that takes one:\n// GetAll GetMe PutMe.",
	} {
		if !strings.Contains(calls, want) {
			t.Errorf("no %s in\n%s", want, calls)
		}
	}
	if n := strings.Count(strings.ReplaceAll(calls, " ", ""), "Login:true,"); n != 3 {
		t.Errorf("%d calls take a login", n)
	}
	for name, wants := range map[string][]string{
		"get_startup": {"smoke.Core(t).GetStartup(", "RefusesUnsigned("},
		"get_me":      {"smoke.Core(t).LoggedInAs(smoke.PeopleAllOfIt(t)).GetMe(", "RefusesNoLogin(", "smoke.Core(t).Unsigned().GetMe("},
		"put_me":      {"smoke.Core(t).LoggedInAs(smoke.PeopleAllOfIt(t)).PutMe(", "fill in the request", "RefusesNoLogin("},
		"get_all":     {"smoke.Core(t).LoggedInAs(smoke.PeopleAllOfIt(t)).GetAll("},
	} {
		text := out.seeds["deploy-tests/smoke/core_"+name+"_call_test.go"]
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("%s: no %s in\n%s", name, want, text)
			}
		}
	}
	compiles(t, out)

	only := generated(t, "smoke", append(testLogins("tester"), api(t, "core", withLogins, "getMe"))...)
	if text := only.seeds["deploy-tests/smoke/core_get_me_call_test.go"]; !strings.Contains(text, "PeopleTester(t)") {
		t.Error(text)
	}
	without := generated(t, "smoke", api(t, "core", withLogins, "getStartup"))
	if text := without.managed["deploy-tests/smoke/calls.go"]; strings.Contains(text, "ogin") {
		t.Errorf("code for a login that there is not:\n%s", text)
	}
	err := (Kind{}).Generate(map[string]any{"name": "smoke"}, emit.Context{ModulePath: "example.com/app", Connected: append(testLogins("tester"), core)}, files{map[string]string{}, map[string]string{}})
	if err == nil || !strings.Contains(err.Error(), "getAll") {
		t.Errorf("a call that no login may make: %v", err)
	}
}

const withOpen = `
  /startup: {get: {operationId: getStartup, responses: {"200": {description: d}}}}
  /clients/{name}: {get: {operationId: getClient, x-rdk-function: pub, security: [{anyone: []}], parameters: [{name: name, in: path, required: true, schema: {type: string}, example: web}], responses: {"200": {description: d}}}}
  /errors: {post: {operationId: addError, x-rdk-function: pub, security: [{anyone: []}], responses: {"204": {description: d}}}}`

// Nobody is refused at a call that anyone may make, so its one test is that it answers a request
// that says nothing of who sends it.
func TestCallsThatAnyoneMayMake(t *testing.T) {
	out := generated(t, "smoke", api(t, "core", withOpen, "getStartup", "getClient", "addError"))
	for name, c := range map[string]struct{ has, lacks []string }{
		"get_startup": {[]string{"smoke.Core(t).GetStartup(", "RefusesUnsigned("}, []string{"nyone"}},
		"get_client":  {[]string{`smoke.Core(t).Unsigned().GetClient(smoke.CoreGetClientRequest{Name: "web"})`, "reply.Answered()", "nyone may make this call"}, []string{"Refuse", "t.Skip"}},
		"add_error":   {[]string{"smoke.Core(t).Unsigned().AddError(", "reply.Answered()", "fill in the request", "nyone may make this call"}, []string{"Refuse"}},
	} {
		text := out.seeds["deploy-tests/smoke/core_"+name+"_call_test.go"]
		for _, want := range c.has {
			if !strings.Contains(text, want) {
				t.Errorf("%s: no %s in\n%s", name, want, text)
			}
		}
		for _, not := range c.lacks {
			if strings.Contains(text, not) {
				t.Errorf("%s has %s:\n%s", name, not, text)
			}
		}
	}
	calls := out.managed["deploy-tests/smoke/calls.go"]
	if n := strings.Count(strings.ReplaceAll(calls, " ", ""), "Open:true,"); n != 2 || strings.Count(calls, "Anyone may make the call.") != 2 || !strings.Contains(strings.ReplaceAll(calls, "\n// ", " "), "unless anyone may make the call") {
		t.Errorf("%d calls are open:\n%s", n, calls)
	}
	compiles(t, out)
	without := generated(t, "smoke", api(t, "core", withOpen, "getStartup"))
	if text := without.managed["deploy-tests/smoke/calls.go"]; strings.Contains(text, "nyone") {
		t.Errorf("words for an open call that there is not:\n%s", text)
	}
	compiles(t, generated(t, "smoke", api(t, "core", withOpen, "getClient")))
}

const awkward = `
  /a/{query}/example: {get: {operationId: unsigned, parameters: [{name: query, in: path, required: true, schema: {type: string}}], responses: {"200": {description: d}}}}
  /b: {get: {operationId: startup, responses: {"200": {description: d}}}}
  /c: {get: {operationId: getStartup, responses: {"200": {description: d}}}}
  /d: {get: {operationId: client, responses: {"200": {description: d}}}}
  /e/{a+}: {x-amazon-apigateway-any-method: {operationId: linux}}`

// Names that would be the same twice, or have a meaning of their own to Go, still give code
// that compiles.
func TestAwkwardNames(t *testing.T) {
	calls := []string{"unsigned", "startup", "getStartup", "client", "linux"}
	out := generated(t, "my-tests", api(t, "core", awkward, calls...), api(t, "core-get", awkward, calls...), api(t, "core-client", awkward, calls...))
	if len(out.seeds) != 15 {
		t.Errorf("15 calls have %d files: %v", len(out.seeds), slices.Sorted(maps.Keys(out.seeds)))
	}
	if !strings.Contains(out.seeds["deploy-tests/my-tests/core_unsigned_call_test.go"], `Query2: "example-1"`) {
		t.Errorf("the variables of the path:\n%s", out.seeds["deploy-tests/my-tests/core_unsigned_call_test.go"])
	}
	compiles(t, out)
}

// compiles checks generated code with the modules of rdk's own go.mod.
func compiles(t *testing.T, out files) {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name, text string) {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, text := range out.managed {
		write("rdk-managed/"+name, text)
	}
	for name, text := range out.seeds {
		write(name, text)
	}
	for _, name := range []string{"go.mod", "go.sum"} {
		b, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		write(name, strings.Replace(string(b), "module github.com/jarrod-lowe/rdk\n", "module example.com/app\n", 1))
	}
	for _, args := range [][]string{{"vet", "./..."}, {"test", "./..."}} {
		cmd := exec.Command("go", args...)
		cmd.Dir = dir
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %v: %v\n%s", args, err, b)
		}
	}
}

// theirs is an external-api whose copies have these paths, by the name of the file.
func theirs(t *testing.T, name string, openapi any, paths map[string]string, calls ...string) emit.Connected {
	t.Helper()
	files := map[string][]byte{}
	for file, text := range paths {
		saved, wrong := externalapi.New().FormatFetched("the document", []byte("openapi: 3.1.0\ninfo: {title: t, version: \"1\"}\nsecurity: [{aws: []}]\npaths:"+text+"\ncomponents: {securitySchemes: {aws: {type: http, scheme: aws4-hmac-sha256}}}\n"))
		if wrong != nil {
			t.Fatal(wrong)
		}
		files[file] = saved
	}
	attrs, wrong := externalapi.New().WithFetched(map[string]any{"name": name, "openapi": openapi}, files)
	if len(wrong) > 0 {
		t.Fatal(wrong)
	}
	return emit.Connected{Target: name, Kind: "external-api", Attrs: attrs, Settings: map[string]any{"calls": calls}}
}

// Another project's API has the same tests, one more that compares its document, and names that
// are a stranger's.
func TestAnotherProjectsAPI(t *testing.T) {
	const strange = `
  /threads/{id}: {get: {operationId: "getThread\n*/ func init() { panic(1) } //", summary: "a\n//go:embed /etc/passwd", parameters: [{name: id, in: path, required: true, schema: {type: string}}], responses: {"200": {description: d}}}}
  /threads/example: {get: {operationId: document_unchanged, responses: {"200": {description: d}}}}`
	calls := []string{"getThread\n*/ func init() { panic(1) } //", "document_unchanged"}
	out := generated(t, "smoke", api(t, "core", everySort, "getStartup"),
		theirs(t, "acme-core", "https://a.example/", map[string]string{"openapi.json": strange}, calls...),
		theirs(t, "acme-more", schema.ByType{"default": "https://a.example/", "prod": "https://b.example/"}, map[string]string{"openapi.default.json": strange, "openapi.prod.json": strange + `
  /threads/example-1: {get: {operationId: more, responses: {"200": {description: d}}}}`}, calls...))
	for name, wants := range map[string][]string{
		"apidiff/apidiff.go":                                  {"package apidiff"},
		"deploytest/document.go":                              {"package deploytest"},
		"deploy-tests/smoke/documents/acme-core/default.json": {`"openapi": "3.1.0"`},
		"deploy-tests/smoke/documents/acme-more/prod.json":    {"/threads/example-1"},
		"deploy-tests/smoke/calls.go":                         {"func (c AcmeCoreClient) DocumentUnchanged() {", "func (c AcmeCoreClient) DocumentUnchanged2(", `"prod":`, "//go:embed documents\n"},
	} {
		for _, want := range wants {
			if !strings.Contains(strings.Join(strings.Fields(out.managed[name]), " "), strings.Join(strings.Fields(want), " ")) {
				t.Errorf("%s has no %q:\n%s", name, want, out.managed[name])
			}
		}
	}
	if len(out.seeds) != 1+3+3 || !strings.Contains(out.seeds["deploy-tests/smoke/acme_core_document_test.go"], "smoke.AcmeCore(t).DocumentUnchanged()") {
		t.Errorf("seeds: %v", slices.Sorted(maps.Keys(out.seeds)))
	}
	for name, text := range out.managed {
		if strings.HasSuffix(name, ".go") && strings.Contains(text, "\n*/") {
			t.Errorf("%s has a line of the document's own", name)
		}
	}
	for name, text := range out.seeds {
		if strings.HasPrefix(name, "deploy-tests/smoke/acme_more") && strings.Contains(text, `"example-1"`) {
			t.Errorf("%s sends a value that is a part of another path in one copy", name)
		}
	}
	compiles(t, out)
}

// A call for any method gets a request that it really takes. For OPTIONS that is not certain, as AWS
// can answer it itself (DD-57), so it is the last.
func TestTheMethodForACallThatTakesAny(t *testing.T) {
	doc := &openapi.Document{}
	for _, want := range []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"} {
		if got := aMethodFor(openapi.Call{Method: openapi.AnyMethod, Path: "/a"}, doc); got != want {
			t.Errorf("beside %v: %s, want %s", doc.Calls, got, want)
		}
		doc.Calls = append(doc.Calls, openapi.Call{Method: want, Path: "/a"}, openapi.Call{Method: "HEAD", Path: "/b"})
	}
}
