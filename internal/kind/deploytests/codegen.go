package deploytests

import (
	"bytes"
	"cmp"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"go/format"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"text/template"
	"unicode"

	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/externalapi"
	"github.com/jarrod-lowe/rdk/internal/kind/httpapi"
	"github.com/jarrod-lowe/rdk/internal/kind/userpool"
	"github.com/jarrod-lowe/rdk/internal/openapi"
	"github.com/jarrod-lowe/rdk/internal/openapi/apidiff"
	"github.com/jarrod-lowe/rdk/internal/openapi/apigen"
	"github.com/jarrod-lowe/rdk/internal/ownmod"
)

// runtimeFS is package deploytest, which projects get as it is.
//
//go:embed deploytest/*.go
var runtimeFS embed.FS

//go:embed templates/*.tmpl
var templateFS embed.FS

var templates = template.Must(template.New("").Funcs(template.FuncMap{"comment": comment, "line": oneLine}).ParseFS(templateFS, "templates/*.tmpl"))

const (
	runtimeDir = "deploytest"
	compareDir = "apidiff"
	// documentsDir is where the copies are beside the code that has them in it.
	documentsDir = "documents"
	// Dir is where the user's tests are, a directory for each definition. The code that rdk
	// makes for a definition has the same path below rdk-managed/.
	Dir = "deploy-tests"
)

var goRequires = []string{"github.com/aws/aws-sdk-go-v2", "github.com/aws/aws-sdk-go-v2/config"}

// tokenFile gives a token to whoever asks, so only LoginFiles has it.
const tokenFile = "token.go"

// LoginFiles is what a program needs of package deploytest to log in as a test login, with Token, by
// the names of the files.
func LoginFiles() (map[string][]byte, error) {
	out := map[string][]byte{}
	for _, name := range []string{"client.go", "deploytest.go", "login.go", "reply.go", tokenFile} {
		b, err := runtimeFS.ReadFile(path.Join(runtimeDir, name))
		if err != nil {
			return nil, err
		}
		out[name] = b
	}
	return out, nil
}

// GoRequires lists the modules that the code needs, at the versions of rdk's own go.mod.
func (Kind) GoRequires() []emit.GoRequire {
	var out []emit.GoRequire
	for _, p := range goRequires {
		out = append(out, emit.GoRequire{Path: p, Version: ownmod.Version(p)})
	}
	return out
}

// Sort is the kind that the tests are for, as two kinds have tests of calls in Go: what rdk writes
// differs only in where it is and in who runs it.
type Sort struct {
	// Dir is where the user's tests are, a directory for each definition. The code that rdk makes for a
	// definition has the same path below rdk-managed/.
	Dir string
	// Scheduled says that a function in AWS runs them all the time (DD-82), and not the pipeline once after
	// a deployment.
	Scheduled bool
}

// packageData is what the templates get for a definition.
type packageData struct {
	Sort
	Name, Package string
	Runtime, Own  string // import paths
	Compare       string // the import path of what compares two documents
	APIs          []*apiData
	Sites         []*siteData
	Logins        []*loginData
}

// Fetched reports whether one of the APIs is another project's, with a copy of its document.
func (d *packageData) Fetched() bool {
	return slices.ContainsFunc(d.APIs, func(a *apiData) bool { return len(a.Documents) > 0 })
}

// siteData is one site that the definition connects to, which only scheduled tests can (DD-82).
type siteData struct {
	Definition *packageData
	Target     string
	Func       string // makes the site, such as Web
	Variable   string // that has the address
}

// loginData is one test login that the definition connects to.
type loginData struct {
	Pool, Name string
	Func       string // makes the login, such as PeopleTester
	Variable   string // that says how to log in
	scopes     []string
}

// Label names the login in a message.
func (l *loginData) Label() string { return l.Name + " of " + l.Pool }

// apiData is one API that the definition connects to.
type apiData struct {
	Definition *packageData
	Target     string
	Func       string // makes the client, such as Core
	Client     string // the client's type
	Variable   string // that has the address
	Calls      []*callData
	// Documents are the copies of another project's document. There are none for an API of this
	// project's.
	Documents []documentData
}

// documentData is the copy for one type of environment, and where the generated code has it.
type documentData struct {
	Type, Path string
	content    []byte
}

// TakesLogin reports whether any of the calls takes a login token.
func (a *apiData) TakesLogin() bool {
	return slices.ContainsFunc(a.Calls, func(c *callData) bool { return c.Login != "" })
}

// HasOpen reports whether anyone may make one of the calls.
func (a *apiData) HasOpen() bool {
	return slices.ContainsFunc(a.Calls, func(c *callData) bool { return c.Open })
}

// callData is one call that the definition names.
type callData struct {
	*apiData
	Name        string // of the call in the document
	Method      string // of the client, such as GetThread
	Base        string // begins the names of all that is made for the call, such as CoreGetThread
	Verb        string // GET, or what is used for a call that takes any method
	Any, Reads  bool
	Path, Route string
	Description string
	Variables   []variable
	Query       []valueOf
	Header      []valueOf
	ContentType string // of the body; "" if the call takes none
	Pool, Scope string // of the login token that the call takes, if it takes one
	Login       string // the Func of a test login that may make the call; "" if it takes no token
	Open        bool   // to anyone
}

// variable is one of the path's. Fixed is the one value that the connection's where lets it have,
// or "".
type variable struct{ Name, Field, Sample, Fixed string }

// valueOf is a value that a request has to have.
type valueOf struct{ Name, Sample string }

// NeedsURL reports whether the call's tests use package net/url.
func (c *callData) NeedsURL() bool { return len(c.Query) > 0 }

// NeedsHTTP reports whether they use net/http.
func (c *callData) NeedsHTTP() bool { return len(c.Header) > 0 }

// Request is the name of the type with the call's request.
func (c *callData) Request() string { return c.Base + "Request" }

// Alias is the package's name for an import, if its directory has another.
func (d *packageData) Alias() string {
	if d.Package == d.Name {
		return ""
	}
	return d.Package + " "
}

// Generate makes a client with a method for each call that the definition names, and once, a
// file with tests for each. A file's name depends only on the API's name and the call's, so a
// call that is added later gets its own file, and the others stay.
func (Kind) Generate(attrs map[string]any, ctx emit.Context, out emit.Emitter) error {
	return Sort{Dir: Dir}.Generate(attrs, ctx, out)
}

// Generate does that for a definition of either kind.
func (s Sort) Generate(attrs map[string]any, ctx emit.Context, out emit.Emitter) error {
	if err := s.generate(attrs, ctx, out); err != nil {
		return fmt.Errorf("%s: %w", s.Dir, err)
	}
	return nil
}

func (s Sort) generate(attrs map[string]any, ctx emit.Context, out emit.Emitter) error {
	if ctx.ModulePath == "" {
		return errors.New("no Go module path to generate imports from")
	}
	d, err := s.describe(attrs, ctx)
	if err != nil {
		return err
	}
	entries, err := runtimeFS.ReadDir(runtimeDir) // sorted by name
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), "_test.go") || e.Name() == tokenFile {
			continue // rdk's to run, and not the user's
		}
		if e.Name() == "document.go" && !d.Fetched() {
			continue // only for another project's API
		}
		if e.Name() == "site.go" && len(d.Sites) == 0 {
			continue
		}
		b, err := runtimeFS.ReadFile(path.Join(runtimeDir, e.Name()))
		if err != nil {
			return err
		}
		if err := out.Shared(path.Join(runtimeDir, e.Name()), b); err != nil {
			return err
		}
	}
	if err := emitGo(out.Managed, path.Join(s.Dir, d.Name, "calls.go"), "calls.go.tmpl", d); err != nil {
		return err
	}
	if d.Fetched() {
		if err := out.Shared(path.Join(compareDir, "apidiff.go"), apidiff.Source); err != nil {
			return err
		}
	}
	for _, site := range d.Sites {
		if err := emitGo(out.Seed, path.Join(s.Dir, d.Name, apigen.Snake(site.Func)+"_opens_test.go"), "opens_test.go.tmpl", site); err != nil {
			return err
		}
	}
	for _, api := range d.APIs {
		for _, doc := range api.Documents {
			if err := out.Managed(path.Join(s.Dir, d.Name, doc.Path), doc.content); err != nil {
				return err
			}
		}
		if len(api.Documents) > 0 {
			if err := emitGo(out.Seed, path.Join(s.Dir, d.Name, apigen.Snake(api.Func)+"_document_test.go"), "document_test.go.tmpl", api); err != nil {
				return err
			}
		}
		for _, c := range api.Calls {
			if err := emitGo(out.Seed, path.Join(s.Dir, d.Name, apigen.Snake(c.Base)+"_call_test.go"), "call_test.go.tmpl", c); err != nil {
				return err
			}
		}
	}
	return nil
}

func emitGo(emit func(string, []byte) error, name, tmpl string, data any) error {
	var b bytes.Buffer
	if err := templates.ExecuteTemplate(&b, tmpl, data); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	src, err := format.Source(b.Bytes())
	if err != nil {
		return fmt.Errorf("format %s: %w", name, err)
	}
	return emit(name, src)
}

// describe gathers what the templates need.
func (s Sort) describe(attrs map[string]any, ctx emit.Context) (*packageData, error) {
	name, _ := attrs["name"].(string)
	d := &packageData{Sort: s, Name: name, Package: packageOf(name),
		Runtime: path.Join(ctx.ModulePath, "rdk-managed", runtimeDir), Compare: path.Join(ctx.ModulePath, "rdk-managed", compareDir), Own: path.Join(ctx.ModulePath, "rdk-managed", s.Dir, name)}
	names := taken{}
	var apis []emit.Connected
	for _, c := range ctx.Connected {
		if c.Kind == poolKind || c.Kind == SiteKind {
			continue
		}
		apis = append(apis, c)
		if slices.ContainsFunc(d.APIs, func(a *apiData) bool { return a.Target == c.Target }) {
			return nil, fmt.Errorf("%q has two connections to %q", name, c.Target)
		}
		f := names.take(openapi.GoName(c.Target), "", "Client")
		d.APIs = append(d.APIs, &apiData{Definition: d, Target: c.Target, Func: f, Client: f + "Client", Variable: Kind{}.DeliveredKey(c.Target, httpapi.ValueURL)})
	}
	for i, api := range d.APIs {
		of, documents, err := apiOf(apis[i])
		if err != nil {
			return nil, fmt.Errorf("%q: %w", api.Target, err)
		}
		calls, err := of.Named(apis[i].Settings)
		if err != nil {
			return nil, fmt.Errorf("%q: %w", api.Target, err)
		}
		api.Documents = documents
		// A value that is made up must be in no copy's paths.
		doc := *of.Copies[0].Document
		doc.Calls = nil
		for _, c := range of.Copies {
			doc.Calls = append(doc.Calls, c.Document.Calls...)
		}
		methods := taken{"unsigned": true, "withoutretry": true, "loggedinas": true} // the client's own
		if len(documents) > 0 {
			methods["documentunchanged"] = true
		}
		for _, call := range calls {
			c := describeCall(call, &doc, httpapi.Where(apis[i].Settings))
			c.apiData = api
			c.Method, c.Base = methods.take(call.GoName, ""), names.take(api.Func+call.GoName, "", "Request")
			api.Calls = append(api.Calls, c)
		}
	}
	// After the calls, whose names are in files that are the user's.
	for _, c := range ctx.Connected {
		if c.Kind == SiteKind {
			d.Sites = append(d.Sites, &siteData{Definition: d, Target: c.Target, Func: names.take(openapi.GoName(c.Target), ""), Variable: SiteVariable(c.Target)})
		}
	}
	for _, c := range ctx.Connected {
		if c.Kind != poolKind {
			continue
		}
		name := userpool.TestLogin(c.Settings)
		d.Logins = append(d.Logins, &loginData{Pool: c.Target, Name: name, Func: names.take(openapi.GoName(c.Target)+openapi.GoName(name), ""),
			Variable: Kind{}.DeliveredKey(c.Target, userpool.LoginValue(name)), scopes: userpool.TestLoginScopes(c.Attrs, c.Settings)})
	}
	slices.SortFunc(d.Logins, func(a, b *loginData) int { return cmp.Or(cmp.Compare(a.Pool, b.Pool), cmp.Compare(a.Name, b.Name)) })
	for _, api := range d.APIs {
		for _, c := range api.Calls {
			if c.Pool == "" {
				continue
			}
			i := slices.IndexFunc(d.Logins, func(l *loginData) bool { return l.may(c.Pool, c.Scope) })
			if i < 0 {
				return nil, fmt.Errorf("%q has no test login for the call %q of %q", d.Name, c.Name, api.Target)
			}
			c.Login = d.Logins[i].Func
		}
	}
	return d, nil
}

// apiOf is the API that a connection is to, and the copies of its document if it is another
// project's.
func apiOf(c emit.Connected) (httpapi.API, []documentData, error) {
	if c.Kind != externalapi.Name {
		api, err := httpapi.Kind{}.API(c.Attrs)
		return api, nil, err
	}
	api, err := externalapi.Kind{}.API(c.Attrs)
	if err != nil {
		return api, nil, err
	}
	byType, err := externalapi.Kind{}.Documents(c.Attrs)
	var out []documentData
	for _, typ := range slices.Sorted(maps.Keys(byType)) {
		out = append(out, documentData{Type: typ, Path: path.Join(documentsDir, c.Target, typ+".json"), content: byType[typ].Document.Published})
	}
	return api, out, err
}

// may reports whether the login's tokens are good for a call that takes this pool's, with this scope.
func (l *loginData) may(pool, scope string) bool {
	return l.Pool == pool && slices.Contains(l.scopes, scope)
}

// taken is the names that are in use, in lower case, as two files whose names differ only by
// case are one on macOS.
type taken map[string]bool

// take returns the name, with a number after it if the name with one of the endings is in use
// already: the call startup of the API core-get, and getStartup of core, are both
// CoreGetStartup.
func (t taken) take(name string, endings ...string) string {
	for n := 1; ; n++ {
		out := name
		if n > 1 {
			out += strconv.Itoa(n)
		}
		if slices.ContainsFunc(endings, func(end string) bool { return t[strings.ToLower(out+end)] }) {
			continue
		}
		for _, end := range endings {
			t[strings.ToLower(out+end)] = true
		}
		return out
	}
}

func describeCall(call openapi.Call, doc *openapi.Document, where map[string]string) *callData {
	c := &callData{Name: call.OperationID, Verb: call.Method, Path: call.Path, Route: call.RouteKey(), Description: call.Description}
	if call.Auth.Check == openapi.AuthToken {
		c.Pool, c.Scope = call.Auth.Pool, call.Auth.Scope
	}
	c.Open = call.Auth.Check == openapi.AuthOpen
	c.Reads = call.Method == "GET" || call.Method == "HEAD"
	if call.Method == openapi.AnyMethod {
		c.Any, c.Verb = true, aMethodFor(call, doc)
	}
	if !c.Reads {
		c.ContentType = "application/json"
		if call.Body != nil && call.Body.ContentType != "" {
			c.ContentType = call.Body.ContentType
		}
	}
	fields := taken{"query": true, "header": true, "body": true, "method": true} // every request's
	for part := range strings.SplitSeq(call.Path, "/") {
		name, ok := strings.CutPrefix(part, "{")
		if !ok {
			continue
		}
		name = strings.TrimSuffix(strings.TrimSuffix(name, "}"), "+")
		field := openapi.GoName(name)
		if field == "" {
			field = "Variable"
		}
		v := variable{Name: name, Field: fields.take(field, ""), Sample: madeUp(doc, nil)}
		if i := slices.IndexFunc(call.Parameters, func(p openapi.Parameter) bool { return p.In == openapi.InPath && p.Name == name }); i >= 0 {
			v.Sample = sample(doc, call.Parameters[i])
		}
		if fixed, ok := where[name]; ok {
			v.Sample, v.Fixed = fixed, fixed // AWS refuses a request with another
		}
		c.Variables = append(c.Variables, v)
	}
	for _, p := range call.Parameters {
		switch {
		case !p.Required:
		case p.In == openapi.InQuery:
			c.Query = append(c.Query, valueOf{p.Name, sample(doc, p)})
		case p.In == openapi.InHeader:
			c.Header = append(c.Header, valueOf{p.Name, sample(doc, p)})
		}
	}
	return c
}

// aMethodFor is a method whose requests go to a call that takes any: another call with the same
// path can have some of them. HEAD is late, as its answer has no body. OPTIONS is the last, as AWS answers
// it itself for an API that web pages elsewhere may use (DD-57).
func aMethodFor(call openapi.Call, doc *openapi.Document) string {
	for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD"} {
		if !slices.ContainsFunc(doc.Calls, func(c openapi.Call) bool { return c.Method == method && c.Path == call.Path }) {
			return method
		}
	}
	return "OPTIONS"
}

// sample is a value for a parameter: the document's example, or its default, or the first
// that it allows, or one that is made up. A function may well refuse the last, which is an
// answer too.
func sample(doc *openapi.Document, p openapi.Parameter) string {
	schema := base(doc, p.Schema)
	given := []string{p.Example, p.Schema.Example}
	if schema != nil {
		given = append(given, schema.Example)
		if schema.Type == openapi.TypeArray {
			schema = base(doc, schema.Items) // one of the values
		}
	}
	if schema != nil {
		given = append(given, schema.Example, p.Schema.Default, schema.Default)
	}
	for _, raw := range given {
		if v := text(raw); v != "" {
			return v
		}
	}
	if schema != nil && len(schema.Enum) > 0 && schema.Enum[0].Value != "" {
		return schema.Enum[0].Value
	}
	return madeUp(doc, schema)
}

// base is the schema that a reference leads to.
func base(doc *openapi.Document, s *openapi.Schema) *openapi.Schema {
	for s != nil && s.Ref != "" { // the document has no reference that leads back to itself
		s = doc.Schemas[s.Ref]
	}
	return s
}

// text is a value in JSON as it is written in an address: a text, a number, a boolean, or the
// first of a list. It is "" for anything else.
func text(raw string) string {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	var v any
	if raw == "" || decoder.Decode(&v) != nil {
		return ""
	}
	if list, ok := v.([]any); ok && len(list) > 0 {
		v = list[0]
	}
	switch v := v.(type) {
	case string:
		return v
	case json.Number, bool:
		return fmt.Sprint(v)
	}
	return ""
}

func madeUp(doc *openapi.Document, s *openapi.Schema) string {
	if s != nil {
		switch s.Type {
		case openapi.TypeInteger, openapi.TypeNumber:
			return "1"
		case openapi.TypeBoolean:
			return "true"
		}
		switch s.Format {
		case "uuid":
			return "00000000-0000-4000-8000-000000000000"
		case "date":
			return "2026-01-01"
		case "date-time":
			return "2026-01-01T00:00:00Z"
		}
	}
	// Not a part of some path, where the request could go to another call.
	for v := "example"; ; v += "-1" {
		if !slices.ContainsFunc(doc.Calls, func(c openapi.Call) bool { return slices.Contains(strings.Split(c.Path, "/"), v) }) {
			return v
		}
	}
}

// comment is text as lines of a comment in Go. The space after // keeps a line of the
// document from being an instruction to the compiler.
func comment(text string) string {
	var lines []string
	for line := range strings.SplitSeq(strings.TrimSpace(text), "\n") {
		lines = append(lines, strings.TrimRight("// "+oneLine(line), " "))
	}
	return strings.Join(lines, "\n")
}

// oneLine is text for a comment that stays on its line. An operationId can be any text, and that
// of another project's API is a stranger's.
func oneLine(text string) string {
	return strings.TrimSpace(strings.Map(func(c rune) rune {
		if unicode.IsControl(c) || c == '\u2028' || c == '\u2029' || c == unicode.ReplacementChar || c == '\ufeff' {
			return ' '
		}
		return c
	}, text))
}
