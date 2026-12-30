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
	"github.com/jarrod-lowe/rdk/internal/kind/httpapi"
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
