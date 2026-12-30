package apigen

import (
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/openapi"
	"github.com/jarrod-lowe/rdk/internal/ownmod"
	"github.com/jarrod-lowe/rdk/internal/testkit"
)

var update = flag.Bool("update", false, "rewrite the golden files from the current output")

func init() { testkit.OwnModule() }

var options = Options{Runtime: "example.com/m/rdk-managed/httpapi", API: "example.com/m/rdk-managed/api/mail", Handler: "mail"}

func parse(t *testing.T, raw string) *openapi.Document {
	t.Helper()
	doc, err := openapi.Parse([]byte(raw), "api.yaml")
	if err != nil {
		t.Fatalf("Parse: %v\n%s", err, raw)
	}
	return doc
}

func readMail(t *testing.T) *openapi.Document {
	t.Helper()
	raw, err := os.ReadFile("testdata/mail/api.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return parse(t, string(raw))
}

// generate is everything for the function mail, by path in its project.
func generate(t *testing.T, doc *openapi.Document) map[string]string {
	return generateFor(t, doc, "mail")
}

func generateFor(t *testing.T, doc *openapi.Document, function string) map[string]string {
	t.Helper()
	options := Options{Runtime: options.Runtime, API: "example.com/m/rdk-managed/api/" + function, Handler: function,
		Scope: func(_, scope string) string { return "demo/" + scope }}
	out := map[string]string{}
	for dir, f := range map[string]func() ([]File, error){
		"rdk-managed/httpapi/":              Runtime,
		"rdk-managed/api/" + function + "/": func() ([]File, error) { return Package(doc, function, options) },
		"handlers/" + function + "/":        func() ([]File, error) { return Seeds(doc, function, options) },
	} {
		files, err := f()
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			out[dir+file.Name] = string(file.Content)
		}
	}
	return out
}

// To accept a change that is meant: go test ./internal/openapi/apigen -update
func TestGolden(t *testing.T) {
	const dir = "testdata/mail/want"
	got := map[string]string{}
	for name, content := range generate(t, readMail(t)) {
		if !strings.HasPrefix(name, "rdk-managed/httpapi/") { // it is beside this file
			got[name] = content
		}
	}
	if *update {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		write(t, dir, got)
	}
	want := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		name, _ := filepath.Rel(dir, p)
		want[filepath.ToSlash(name)] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("the output changed; if that is meant, run the test with -update:\n%s", diff)
	}
}

func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTheSameDocumentGivesTheSameBytes(t *testing.T) {
	first := generate(t, readMail(t))
	for range 10 {
		if diff := cmp.Diff(first, generate(t, readMail(t))); diff != "" {
			t.Fatal(diff)
		}
	}
}

// goRun runs go in a module made by the test, without the network: the modules that
// the code needs are all rdk's own too.
func goRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// newModule writes a project with the files, and what GoRequires asks for.
func newModule(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	mod := "module example.com/m\n\ngo 1.26.0\n"
	for _, m := range GoRequires {
		mod += fmt.Sprintf("\nrequire %s %s\n", m, ownmod.Version(m))
	}
	sum, err := os.ReadFile("../../../go.sum")
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, files)
	write(t, dir, map[string]string{"go.mod": mod, "go.sum": string(sum)})
	return dir
}

// The whole way: the code for a document is put into a project of its own, beside methods
// that a user could have written, and answers requests. testdata/mail/user has those, and
// the tests that run there.
func TestTheGeneratedCodeAnswersRequests(t *testing.T) {
	files := generate(t, readMail(t))
	for _, seed := range []string{"echo", "files", "get_message", "list_threads", "modify_threads"} {
		name := "handlers/mail/" + seed + "_call.go"
		if files[name] == "" {
			t.Fatalf("there is no %s", name)
		}
		delete(files, name) // the user wrote these; put_message and problem.go stay as they are
	}
	for _, name := range []string{"handler.go", "mail_test.go"} {
		b, err := os.ReadFile("testdata/mail/user/" + name)
		if err != nil {
			t.Fatal(err)
		}
		files["handlers/mail/"+name] = string(b)
	}
	dir := newModule(t, files)
	goRun(t, dir, "vet", "./...")
	goRun(t, dir, "test", "./...")
}

// Whatever passes the check fits the types, and comes out as it went in. The test that
// makes the values, and testdata/shapes/api.yaml, have every shape that has a type.
func TestWhatPassesTheCheckFitsTheTypes(t *testing.T) {
	raw, err := os.ReadFile("testdata/shapes/api.yaml")
	if err != nil {
		t.Fatal(err)
	}
	test, err := os.ReadFile("testdata/shapes/user/shapes_test.go")
	if err != nil {
		t.Fatal(err)
	}
	files := generateFor(t, parse(t, string(raw)), "shapes")
	problem := files["handlers/shapes/problem.go"]
	files["handlers/shapes/problem_test.go"] = problem // beside Handler, which the test has
	delete(files, "handlers/shapes/problem.go")
	delete(files, "handlers/shapes/echo_call.go")
	files["handlers/shapes/shapes_test.go"] = string(test)
	dir := newModule(t, files)
	goRun(t, dir, "vet", "./...")
	goRun(t, dir, "test", "./...")
}

const awkward = `openapi: 3.1.0
info: {title: T, version: "1"}
x-rdk-function: mail
security: [{aws: []}]
paths:
  /a:
    post:
      operationId: calls-it
      parameters:
        - {name: type, in: query, schema: {type: array, items: {type: number}}}
        - {name: request, in: query, schema: {type: boolean, enum: [true]}}
      requestBody:
        content:
          application/json; charset=utf-8:
            schema: {oneOf: [{$ref: '#/components/schemas/Tree'}, {type: 'null'}]}
      responses:
        '200': {description: "x\u2028func bad() {}\n*/ time.Now()", content: {application/vnd.a+json: {schema: {$ref: '#/components/schemas/List'}}}}
        5XX: {description: x, headers: {X-Kind: {schema: {type: string, enum: [a, b]}}}}
components:
  schemas:
    Tree:
      type: object
      title: "//go:embed x"
      properties:
        func: {type: string, default: "a\"b` + "`" + `\\"}
        a-b: {$ref: '#/components/schemas/When'}
        left: {$ref: '#/components/schemas/Tree'}
        same: {$ref: '#/components/schemas/Also'}
        any: {$ref: '#/components/schemas/Any'}
        lists: {type: array, items: {type: array, items: {type: [integer, 'null'], enum: [1, 2, null]}}}
        map: {type: object, additionalProperties: {type: object, properties: {deep: {type: string, pattern: '^\S+` + "`" + `"$'}}}, default: {}}
        none: {type: object, additionalProperties: false}
        both: {type: [array, 'null'], items: {}}
        ratio: {type: number, format: float, minimum: -1.5e30}
        big: {type: integer, minimum: -9223372036854775808, maximum: 9223372036854775807}
        flags: {type: string, enum: ["\\Seen", "+1", "-1", "2fa", "a\nb"]}
    When: {type: string, format: date-time}
    Also: {$ref: '#/components/schemas/Bytes'}
    Bytes: {type: string, format: byte}
    Any: {}
    List: {type: array, items: {$ref: '#/components/schemas/Tree'}}
  securitySchemes:
    aws: {type: http, scheme: x, x-rdk-auth: iam}
`

// Names and texts that Go could trip over compile all the same, and so do the seeds alone.
func TestAwkwardDocumentsCompile(t *testing.T) {
	files := generate(t, parse(t, awkward))
	files["handlers/mail/handler.go"] = "package mail\n\ntype Handler struct{}\n"
	goRun(t, newModule(t, files), "vet", "./...")
	types := files["rdk-managed/api/mail/types.go"]
	for _, want := range []string{
		"TreeFlagsSeen ", "TreeFlagsPlus1 ", "TreeFlagsMinus1 ", "TreeFlags2fa ", "*float64 ", "httpapi.Optional[[]json.RawMessage]", "[][]*TreeListsItemItem ",
		"type When = time.Time\n", "type Also = Bytes\n", "// //go:embed x\n",
	} {
		if !strings.Contains(types, want) {
			t.Errorf("types.go has no %q:\n%s", want, types)
		}
	}
}

const logins = `openapi: 3.1.0
info: {title: T, version: "1"}
x-rdk-function: mail
security: [{login: [api]}]
paths:
  /a: {get: {operationId: getA, responses: {'204': {description: Done}}}}
  /b/{path+}: {x-amazon-apigateway-any-method: {operationId: rest, security: [{login: [admin]}]}}
  /c: {get: {operationId: getC, x-rdk-function: jobs, security: [{aws: []}], responses: {'204': {description: Done}}}}
components:
  securitySchemes:
    aws: {type: http, scheme: x, x-rdk-auth: iam}
    login: {type: http, scheme: bearer, x-rdk-auth: token, x-rdk-user-pool: people}
`

// A function with login tokens gets a caller of another type, so code that was written for a
// role does not compile there, and the other way round.
func TestTheCallerOfACallWithALoginToken(t *testing.T) {
	doc := parse(t, logins)
	files := generate(t, doc)
	dispatch := files["rdk-managed/api/mail/dispatch.go"]
	for _, want := range []string{"Auth:    httpapi.Token,\n\t\t\tScope:   \"demo/api\",\n", "Auth:  httpapi.Token,\n\t\t\tScope: \"demo/admin\",\n", "request.Caller = in.Login\n"} {
		if !strings.Contains(dispatch, want) {
			t.Errorf("dispatch.go has no %q:\n%s", want, dispatch)
		}
	}
	if seed := files["handlers/mail/rest_call.go"]; !strings.Contains(seed, "httpapi.LoginOf") || strings.Contains(seed, "role") {
		t.Errorf("the seed for any path says:\n%s", seed)
	}
	jobs := generateFor(t, doc, "jobs")
	if text := fmt.Sprint(jobs["rdk-managed/api/jobs/dispatch.go"], jobs["rdk-managed/api/jobs/calls.go"]); strings.Contains(text, "Login") || strings.Contains(text, "Scope") {
		t.Errorf("a function for roles has something of a login:\n%s", text)
	}
	method := func(field string) map[string]string {
		out := map[string]string{"handlers/mail/handler.go": "package mail\n\ntype Handler struct{}\n"}
		for name, content := range files {
			out[name] = content
		}
		out["handlers/mail/get_a_call.go"] = `package mail

import (
	"context"
	"fmt"

	api "example.com/m/rdk-managed/api/mail"
)

func (h *Handler) GetA(_ context.Context, request api.GetARequest) (api.GetAReply, error) {
	return api.GetA204{}, fmt.Errorf("%v", ` + field + `)
}
`
		return out
	}
	goRun(t, newModule(t, method("request.Caller.Issuer+request.Caller.Subject+request.Caller.Client+request.Caller.LoggedInAt.String()")), "vet", "./...")
	cmd := exec.Command("go", "vet", "./handlers/mail")
	cmd.Dir = newModule(t, method("request.Caller.Role"))
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local")
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "request.Caller.Role undefined") {
		t.Errorf("code for a role in a function for logins: %v\n%s", err, out)
	}
}

// open is a document with one call that anyone may make, in a function of its own.
const open = `openapi: 3.1.0
info: {title: t, version: "1"}
x-rdk-function: jobs
security: [{aws: []}]
paths:
  /a: {get: {operationId: getA, responses: {"204": {description: d}}}}
  /clients/{caller}:
    get:
      operationId: getClient
      description: What an app needs.
      x-rdk-function: mail
      security: [{anyone: []}]
      parameters: [{name: caller, in: path, required: true, schema: {type: string, maxLength: 5}}]
      responses: {"204": {description: d}}
components:
  securitySchemes:
    aws: {type: http, scheme: aws4-hmac-sha256, x-rdk-auth: iam}
    anyone: {type: http, scheme: none, x-rdk-auth: open, description: Before a login}
`

// A call that anyone may make has nobody in its request, so no code can take it for checked.
func TestACallThatAnyoneMayMake(t *testing.T) {
	doc := parse(t, open)
	files := generate(t, doc)
	dispatch, calls, seed := files["rdk-managed/api/mail/dispatch.go"], files["rdk-managed/api/mail/calls.go"], files["handlers/mail/get_client_call.go"]
	if !strings.Contains(dispatch, "Auth: httpapi.Open,\n") || strings.Contains(dispatch, "in.Caller") || strings.Contains(dispatch, "in.Login") || strings.Count(dispatch, "httpapi.Open") != 1 {
		t.Errorf("dispatch.go is\n%s", dispatch)
	}
	if strings.Contains(calls, "httpapi.Caller") || strings.Contains(calls, "httpapi.Login") || !strings.Contains(calls, "Anyone may make this call") || !strings.Contains(calls, "\tCaller string") {
		t.Errorf("calls.go is\n%s", calls)
	}
	if !strings.Contains(seed, "Anyone may make this call") {
		t.Errorf("the seed is\n%s", seed)
	}
	jobs := generateFor(t, doc, "jobs")
	for name, content := range jobs {
		if strings.HasPrefix(name, "rdk-managed/httpapi/") {
			continue // it is the same for every function
		}
		if strings.Contains(content, "httpapi.Open") || strings.Contains(content, "Anyone may make") {
			t.Errorf("%s of a function for roles has something of an open call:\n%s", name, content)
		}
	}
	files["handlers/mail/handler.go"] = "package mail\n\ntype Handler struct{}\n"
	goRun(t, newModule(t, files), "vet", "./...")

	// No code can hold nobody to limits.
	o := options
	o.Limits, o.LimitsRuntime = "example.com/m/limits", "example.com/m/lambdalimits"
	if got, err := Package(doc, "mail", o); err == nil {
		t.Errorf("a function with limits has an open call: %v", got)
	}
}

// One function of an API answers with its document, whoever its callers are, and has the same
// bytes as the document's reader made.
func TestOneFunctionHasThePublishedDocument(t *testing.T) {
	for name, doc := range map[string]*openapi.Document{"for logins": parse(t, logins), "for roles": parse(t, strings.Replace(logins, "  /a: {get: {", "  /a: {get: {x-rdk-function: jobs, security: [{aws: []}], ", 1))} {
		for _, function := range []string{"mail", "jobs"} {
			files := generateFor(t, doc, function)
			dir := "rdk-managed/api/" + function + "/"
			has := strings.Contains(files[dir+"dispatch.go"], "\"GET /openapi.json\": {\n\t\t\tName:     \"openapi.json\",\n\t\t\tDocument: document,\n")
			if want := function == doc.PublishedBy; has != want || (files[dir+"openapi.json"] == string(doc.Published)) != want || strings.Contains(files[dir+"dispatch.go"], "go:embed openapi.json") != want {
				t.Errorf("%s, %s: %v\n%s", name, function, has, files[dir+"dispatch.go"])
			}
		}
	}
	if a := parse(t, logins); a.PublishedBy != "mail" {
		t.Errorf("%q has the document", a.PublishedBy)
	}
}

// Without the scope as a token has it, the check would refuse everybody, or nobody.
func TestAScopeThatIsNotKnownMakesNoCode(t *testing.T) {
	for name, scope := range map[string]func(string, string) string{"no way to know": nil, "not known": func(string, string) string { return "" }} {
		o := options
		o.Scope = scope
		if files, err := Package(parse(t, logins), "mail", o); err == nil || files != nil || !strings.Contains(err.Error(), `"api"`) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := Package(parse(t, logins), "jobs", o); err != nil {
			t.Errorf("%s, for a role: %v", name, err)
		}
	}
}

func document(schemas string) string {
	return `openapi: 3.1.0
info: {title: T, version: "1"}
x-rdk-function: mail
security: [{aws: []}]
paths:
  /a:
    post:
      operationId: doIt
      requestBody: {required: true, content: {application/json: {schema: {$ref: '#/components/schemas/S'}}}}
      responses: {'204': {description: Done}}
components:
  securitySchemes: {aws: {type: http, scheme: x, x-rdk-auth: iam}}
  schemas:
    ` + schemas + "\n"
}

// Every text of a document that gets into the code, with what could end a comment, a text
// in quotes or a tag, or run in a template.
func TestTextsStayTexts(t *testing.T) {
	const evil = `*/ \\n\nfunc init() { panic(1) }\r\n//go:embed x\u2028\u0000\ufeff ` + "`" + ` {{.}} \" + \" ${x}\n//go:build ignore`
	raw := strings.ReplaceAll(`openapi: 3.1.0
info: {title: "EVIL", description: "EVIL", version: "EVIL"}
x-rdk-function: mail
x-other: "EVIL"
security: [{aws: []}]
paths:
  /a:
    post:
      operationId: doIt
      summary: "EVIL"
      description: "EVIL"
      parameters: [{name: p, in: query, description: "EVIL", schema: {type: string, title: "EVIL", default: "EVIL"}}]
      requestBody: {required: true, description: "EVIL", content: {application/json: {schema: {$ref: '#/components/schemas/S'}}}}
      responses: {'200': {description: "EVIL", headers: {X-A: {description: "EVIL", schema: {type: string}}}, content: {text/plain: {}}}, '204': {description: "EVIL"}}
components:
  securitySchemes: {aws: {type: http, scheme: x, description: "EVIL", x-rdk-auth: iam}}
  schemas:
    S:
      title: "EVIL"
      description: "EVIL"
      type: object
      properties:
        a: {description: "EVIL", type: string, default: "EVIL", examples: ["EVIL"]}
        b: {description: "EVIL", type: string, enum: ["*/ func init() {}", "{{.}}", '\"', "a\\"]}
        c: {description: "EVIL", oneOf: [{const: x, title: "EVIL", description: "EVIL"}]}
        d: {description: "EVIL", type: object, additionalProperties: {type: array, items: {description: "EVIL", type: object, properties: {'a*/{{.}}': {type: string}}}}}
        e: {description: "EVIL", $ref: '#/components/schemas/E'}
    E: {description: "EVIL", type: string}
`, "EVIL", evil)
	raw = strings.Replace(raw, `, '\"'`, "", 1)
	doc := parse(t, raw)
	files := generate(t, doc)
	for name, content := range files {
		if strings.HasPrefix(name, "rdk-managed/httpapi/") || !strings.HasSuffix(name, ".go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, content, parser.ParseComments)
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, content)
		}
		for _, d := range file.Decls {
			if f, ok := d.(*ast.FuncDecl); ok && f.Name.Name == "init" {
				t.Errorf("%s has a function of the document's", name)
			}
		}
		for line := range strings.Lines(content) {
			if directive := strings.TrimSpace(line); strings.HasPrefix(directive, "//go:") && directive != "//go:embed schemas.json" && directive != "//go:embed openapi.json" {
				t.Errorf("%s has the instruction %q", name, directive)
			}
		}
	}
	files["handlers/mail/handler.go"] = "package mail\n\ntype Handler struct{}\n"
	goRun(t, newModule(t, files), "vet", "./...")
}

func TestWhatHasNoTypeIsAnError(t *testing.T) {
	good := document("S: {type: object, properties: {a: {type: string}}}")
	for name, c := range map[string]struct {
		doc  string
		line int
		want string
	}{
		"two fields of one name":   {document("S: {type: object, properties: {a-b: {type: string}, a_b: {type: string}}}"), 14, "becomes AB in Go"},
		"no name":                  {document("S: {type: object, properties: {'?': {type: string}}}"), 14, "no name in Go"},
		"a comma in a name":        {document("S: {type: object, properties: {'a,b': {type: string}}}"), 14, "Go cannot read a field"},
		"a schema named as a type": {document("S: {type: object, properties: {a: {$ref: '#/components/schemas/DoItRequest'}}}\n    DoItRequest: {type: string}"), 15, "becomes the type DoItRequest"},
		"a schema named Calls":     {document("S: {type: object, properties: {a: {$ref: '#/components/schemas/calls'}}}\n    calls: {type: string}"), 15, "one that rdk makes"},
		"an inner type's name":     {document("S: {type: object, properties: {a: {type: object, additionalProperties: false}, b: {$ref: '#/components/schemas/SA'}}}\n    SA: {type: string}"), 15, "becomes the type SA"},
		"without end":              {document("S: {type: object, required: [s], properties: {s: {$ref: '#/components/schemas/S'}}}"), 14, "without end"},
		"without end, further on":  {document("S: {type: object, required: [t], properties: {t: {$ref: '#/components/schemas/T'}}}\n    T: {type: object, required: [s], properties: {s: {$ref: '#/components/schemas/S'}}}"), 14, "without end"},
		"a wrong default":          {document("S: {type: object, properties: {a: {type: integer, maximum: 5, default: 6}}}"), 14, "does not fit its own schema"},
		"a rounded default":        {document("S: {type: object, properties: {a: {type: number, minimum: 9007199254740993, default: 9007199254740993}}}"), 14, "does not fit its own schema"},
		"one field too many":       {document("S: {type: object, maxProperties: 1, properties: {a: {type: string, default: x}, b: {type: string}}}"), 14, "with maxProperties"},
		"a large default":          {document("S: {type: object, properties: {a: {type: object, default: {b: 1}}}}"), 14, "rdk fills in a default only"},
		"a call named Problem":     {strings.Replace(good, "doIt", "problem", 1), 7, "a method that rdk needs"},
		"a parameter named body":   {strings.Replace(good, "      requestBody:", "      parameters: [{name: body, in: query, schema: {type: string}}]\n      requestBody:", 1), 10, "becomes Body in Go"},
		"a parameter named caller": {strings.Replace(good, "      requestBody:", "      parameters: [{name: caller, in: query, schema: {type: string}}]\n      requestBody:", 1), 9, "becomes Caller in Go"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Package(parse(t, c.doc), "mail", options)
			problems, ok := err.(openapi.Problems) //nolint:errorlint // it has to be exactly this
			if !ok || !slices.ContainsFunc(problems, func(p openapi.Problem) bool {
				return p.Line == c.line && p.File == "api.yaml" && p.Hint != "" && strings.Contains(p.Summary, c.want)
			}) {
				t.Errorf("want %q in line %d, got %v", c.want, c.line, err)
			}
		})
	}
	if _, err := Package(parse(t, good), "mail", options); err != nil {
		t.Errorf("the document without a mistake: %v", err)
	}
	if _, err := Package(parse(t, good), "other", options); err == nil {
		t.Error("a function without a call gets a package")
	}
}

// A pattern can take Go far longer than a second for a body of 6 MB.
func TestALargePatternMakesTheBodySmaller(t *testing.T) {
	for pattern, want := range map[string]int{"^[a-z]+$": 0, "^(a|b)*c$": 0, "[a-z]{1000}!": 100_000_000 / 1003} {
		doc := parse(t, document("S: {type: object, properties: {s: {$ref: '#/components/schemas/S'}, a: {type: array, items: {type: string, pattern: '"+pattern+"'}}}}"))
		if got := newGenerator(doc).maxBytes(doc.Calls[0].Body.Schema); got != want {
			t.Errorf("%s: %d, want %d", pattern, got, want)
		}
	}
}

func TestSeedNamesAreNeverSpecialToGo(t *testing.T) {
	for goName, want := range map[string]string{
		"ModifyThreads": "modify_threads_call.go", "GetURLOf": "get_url_of_call.go", "Test": "test_call.go", "ListWindows": "list_windows_call.go", "N2fa": "n2fa_call.go",
	} {
		if got := SeedName(openapi.Call{GoName: goName}); got != want {
			t.Errorf("%s: %s, want %s", goName, got, want)
		}
	}
}

func TestRuntimeIsItsOwnSourceWithoutTests(t *testing.T) {
	files, err := Runtime()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		own, err := os.ReadFile("httpapi/" + f.Name)
		if err != nil || string(own) != string(f.Content) || strings.HasSuffix(f.Name, "_test.go") {
			t.Errorf("%s: %v", f.Name, err)
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), f.Name, f.Content, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		// Each module here is one more in every project.
		for _, i := range parsed.Imports {
			p := strings.Trim(i.Path.Value, `"`)
			if strings.Contains(strings.Split(p, "/")[0], ".") && !slices.ContainsFunc(GoRequires, func(m string) bool { return strings.HasPrefix(p+"/", m+"/") }) {
				t.Errorf("%s imports %s, which GoRequires does not have", f.Name, p)
			}
		}
	}
	if len(files) < 5 {
		t.Errorf("%d files", len(files))
	}
}

// A document that can be read either gets code, or problems that a person can correct.
func FuzzPackage(f *testing.F) {
	mail, err := os.ReadFile("testdata/mail/api.yaml")
	if err != nil {
		f.Fatal(err)
	}
	f.Add(string(mail))
	f.Add(awkward)
	f.Add(logins)
	f.Add(document("S: {type: object, properties: {a: {type: integer, default: 6}}}"))
	options := options
	options.Scope = func(pool, scope string) string { return pool + "/" + scope }
	f.Fuzz(func(t *testing.T, raw string) {
		doc, err := openapi.Parse([]byte(raw), "api.yaml")
		if err != nil {
			return
		}
		for _, function := range doc.Functions() {
			if _, err := Package(doc, function, options); err != nil {
				if _, ok := err.(openapi.Problems); !ok { //nolint:errorlint // it has to be exactly this
					t.Fatal(err)
				}
				continue
			}
			if _, err := Seeds(doc, function, options); err != nil {
				t.Fatal(err)
			}
		}
	})
}
