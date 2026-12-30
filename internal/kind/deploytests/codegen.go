package deploytests

import (
	"bytes"
	"cmp"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"go/format"
	"path"
	"slices"
	"strconv"
	"strings"
	"text/template"
	"unicode"

	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/httpapi"
	"github.com/jarrod-lowe/rdk/internal/kind/userpool"
	"github.com/jarrod-lowe/rdk/internal/openapi"
	"github.com/jarrod-lowe/rdk/internal/openapi/apigen"
	"github.com/jarrod-lowe/rdk/internal/ownmod"
)

// runtimeFS is package deploytest, which projects get as it is.
//
//go:embed deploytest/*.go
var runtimeFS embed.FS

//go:embed templates/*.tmpl
var templateFS embed.FS

var templates = template.Must(template.New("").Funcs(template.FuncMap{"comment": comment}).ParseFS(templateFS, "templates/*.tmpl"))

const (
	runtimeDir = "deploytest"
	// Dir is where the user's tests are, a directory for each definition. The code that rdk
	// makes for a definition has the same path below rdk-managed/.
	Dir = "deploy-tests"
)

var goRequires = []string{"github.com/aws/aws-sdk-go-v2", "github.com/aws/aws-sdk-go-v2/config"}

// GoRequires lists the modules that the code needs, at the versions of rdk's own go.mod.
func (Kind) GoRequires() []emit.GoRequire {
	var out []emit.GoRequire
	for _, p := range goRequires {
		out = append(out, emit.GoRequire{Path: p, Version: ownmod.Version(p)})
	}
	return out
}

// packageData is what the templates get for a definition.
type packageData struct {
	Name, Package string
	Runtime, Own  string // import paths
	APIs          []*apiData
	Logins        []*loginData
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
	Target   string
	Func     string // makes the client, such as Core
	Client   string // the client's type
	Variable string // that has the address
	Calls    []*callData
}

// TakesLogin reports whether any of the calls takes a login token.
func (a *apiData) TakesLogin() bool {
	return slices.ContainsFunc(a.Calls, func(c *callData) bool { return c.Login != "" })
}

// callData is one call that the definition names.
type callData struct {
	*apiData
	Definition  *packageData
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
	if ctx.ModulePath == "" {
		return errors.New("deploy-tests: no Go module path to generate imports from")
	}
	d, err := describe(attrs, ctx)
	if err != nil {
		return err
	}
	entries, err := runtimeFS.ReadDir(runtimeDir) // sorted by name
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), "_test.go") {
			continue // rdk's to run, and not the user's
		}
		b, err := runtimeFS.ReadFile(path.Join(runtimeDir, e.Name()))
		if err != nil {
			return err
		}
		if err := out.Shared(path.Join(runtimeDir, e.Name()), b); err != nil {
			return err
		}
	}
	if err := emitGo(out.Managed, path.Join(Dir, d.Name, "calls.go"), "calls.go.tmpl", d); err != nil {
		return err
	}
	for _, api := range d.APIs {
		for _, c := range api.Calls {
			if err := emitGo(out.Seed, path.Join(Dir, d.Name, apigen.Snake(c.Base)+"_call_test.go"), "call_test.go.tmpl", c); err != nil {
				return err
			}
		}
	}
	return nil
}

func emitGo(emit func(string, []byte) error, name, tmpl string, data any) error {
	var b bytes.Buffer
	if err := templates.ExecuteTemplate(&b, tmpl, data); err != nil {
		return fmt.Errorf("deploy-tests: %s: %w", name, err)
	}
	src, err := format.Source(b.Bytes())
	if err != nil {
		return fmt.Errorf("deploy-tests: format %s: %w", name, err)
	}
	return emit(name, src)
}

// describe gathers what the templates need.
func describe(attrs map[string]any, ctx emit.Context) (*packageData, error) {
	name, _ := attrs["name"].(string)
	d := &packageData{Name: name, Package: packageOf(name),
		Runtime: path.Join(ctx.ModulePath, "rdk-managed", runtimeDir), Own: path.Join(ctx.ModulePath, "rdk-managed", Dir, name)}
	names := taken{}
	var apis []emit.Connected
	for _, c := range ctx.Connected {
		if c.Kind == poolKind {
			continue
		}
		apis = append(apis, c)
		if slices.ContainsFunc(d.APIs, func(a *apiData) bool { return a.Target == c.Target }) {
			return nil, fmt.Errorf("deploy-tests: %q has two connections to %q", name, c.Target)
		}
		f := names.take(openapi.GoName(c.Target), "", "Client")
		d.APIs = append(d.APIs, &apiData{Target: c.Target, Func: f, Client: f + "Client", Variable: Kind{}.DeliveredKey(c.Target, httpapi.ValueURL)})
	}
	for i, api := range d.APIs {
		calls, doc, err := httpapi.NamedCalls(apis[i].Attrs, apis[i].Settings)
		if err != nil {
			return nil, fmt.Errorf("deploy-tests: %q: %w", api.Target, err)
		}
		methods := taken{"unsigned": true, "withoutretry": true, "loggedinas": true} // the client's own
		for _, call := range calls {
			c := describeCall(call, doc, httpapi.Where(ctx.Connected[i].Settings))
			c.apiData, c.Definition = api, d
			c.Method, c.Base = methods.take(call.GoName, ""), names.take(api.Func+call.GoName, "", "Request")
			api.Calls = append(api.Calls, c)
		}
	}
	// After the calls, whose names are in files that are the user's.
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
				return nil, fmt.Errorf("deploy-tests: %q has no test login for the call %q of %q", d.Name, c.Name, api.Target)
			}
			c.Login = d.Logins[i].Func
		}
	}
	return d, nil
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
// path can have some of them. HEAD is the last, as its answer has no body.
func aMethodFor(call openapi.Call, doc *openapi.Document) string {
	for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"} {
		if !slices.ContainsFunc(doc.Calls, func(c openapi.Call) bool { return c.Method == method && c.Path == call.Path }) {
			return method
		}
	}
	return "HEAD"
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
		line = strings.Map(func(c rune) rune {
			if unicode.IsControl(c) || c == '\u2028' || c == '\u2029' || c == unicode.ReplacementChar || c == '\ufeff' {
				return ' '
			}
			return c
		}, line)
		lines = append(lines, strings.TrimRight("// "+strings.TrimSpace(line), " "))
	}
	return strings.Join(lines, "\n")
}
