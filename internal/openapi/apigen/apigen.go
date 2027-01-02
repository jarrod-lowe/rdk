// Package apigen makes Go code from an OpenAPI document that package openapi has read: for
// each function, a package with the types of its calls and a dispatcher that checks each
// request; and the files that a project gets once, with a method for each call.
//
// It writes nothing: it returns the files, the same bytes for the same document (DD-1).
// What does the work in the project is package httpapi, which is copied there as it is.
package apigen

import (
	"bytes"
	"cmp"
	"embed"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"mime"
	"path"
	"slices"
	"strings"
	"text/template"
	"unicode"

	"github.com/jarrod-lowe/rdk/internal/openapi"
)

//go:embed httpapi/*.go
var runtimeFS embed.FS

//go:embed templates/*.tmpl
var templateFS embed.FS

var templates = template.Must(template.ParseFS(templateFS, "templates/*.tmpl"))

// PackageName is the name of the package that Package makes.
const PackageName = "api"

// DocumentName is the name of the API's published document beside the code of the function that
// answers with it.
const DocumentName = "openapi.json"

// GoRequires are the modules that the code needs, beside Go's standard library.
//
// The third is what the second needs for its messages, which are not used.
var GoRequires = []string{"github.com/aws/aws-lambda-go", "github.com/santhosh-tekuri/jsonschema/v6", "golang.org/x/text"}

// File is a file to write. Name has no directory: the caller chooses that.
type File struct {
	Name    string
	Content []byte
}

// Options say where the code will be.
type Options struct {
	// Runtime is the import path of the copy of httpapi in the project.
	Runtime string
	// API is the import path of the package that Package makes for the function.
	API string
	// Handler is the name of the package with the user's Handler.
	Handler string
	// Limits is the import path of the package with the function's own limits (DD-37), and
	// LimitsRuntime that of the package it uses. Both are empty for a function without.
	Limits, LimitsRuntime string
	// Schemas is the import path of the package that Schemas makes, for a document that uses the schemas in it.
	Schemas string
	// Scope is a user pool's scope as a login token has it, such as demo/api for api, or "" if
	// there is none. It is needed for a document with calls that take login tokens.
	Scope func(pool, scope string) string
}

// limitsType is what a method takes besides, if the function has limits.
const limitsType = "limits.Limits"

func (o Options) limitsParameter() string {
	if o.Limits == "" {
		return ""
	}
	return ", caller " + limitsType
}

func (o Options) limitsArgument() string {
	if o.Limits == "" {
		return ""
	}
	return ", in.Limits.(" + limitsType + ")"
}

// Runtime is the source of package httpapi, for the project.
func Runtime() ([]File, error) {
	entries, err := runtimeFS.ReadDir("httpapi") // sorted by name
	if err != nil {
		return nil, err
	}
	var out []File
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), "_test.go") {
			continue // they need modules that the project does not
		}
		b, err := runtimeFS.ReadFile(path.Join("httpapi", e.Name()))
		if err != nil {
			return nil, err
		}
		out = append(out, File{e.Name(), b})
	}
	return out, nil
}

// Package makes the package for the calls of one function. It has the types of the
// schemas, a request and the replies of each call, the interface Calls that the user's
// Handler satisfies, New, which makes the dispatcher of a Handler, and the schemas. One function
// of each API also has the document that the API publishes. An error in the document is
// openapi.Problems.
func Package(doc *openapi.Document, function string, o Options) ([]File, error) {
	calls := callsOf(doc, function)
	if len(calls) == 0 {
		return nil, fmt.Errorf("apigen: no call of %s goes to the function %q", doc.File, function)
	}
	g := newGenerator(doc)
	g.options = o
	for _, c := range calls {
		if c.Auth.Check == openapi.AuthToken && (o.Scope == nil || o.Scope(c.Auth.Pool, c.Auth.Scope) == "") {
			return nil, fmt.Errorf("apigen: the scope %q of the call %s is not known", c.Auth.Scope, c.RouteKey())
		}
		if c.Auth.Check == openapi.AuthOpen && (c.CatchAll || o.Limits != "") {
			return nil, fmt.Errorf("apigen: anyone may make the call %s, so it cannot take any path, and its function cannot have limits", c.RouteKey())
		}
		g.call(c)
	}
	g.checkRecursion()
	if len(g.problems) == 0 {
		if err := g.checkDefaults(); err != nil {
			return nil, err
		}
	}
	if len(g.problems) > 0 {
		return nil, g.problems.Sorted()
	}
	var out []File
	for _, f := range []struct{ name, body string }{
		{"calls.go", g.callsFile(function, calls)},
		{"dispatch.go", g.dispatchFile(calls, function == doc.PublishedBy)},
		{"types.go", g.typesFile()},
	} {
		if f.body == "" {
			continue
		}
		b, err := goFile(f.name, f.body, o)
		if err != nil {
			return nil, err
		}
		out = append(out, File{f.name, b})
	}
	raw, err := g.defs.file()
	if err != nil {
		return nil, err
	}
	if function == doc.PublishedBy {
		out = append(out, File{DocumentName, doc.Published})
	}
	return append(out, File{SchemasName, raw}), nil
}

// Seeds makes the files that a project gets once, for the package with the user's
// Handler: one for each call, whose method answers 501, and one with the method Problem.
// Handler itself is not in them. A name depends only on the call's operationId, so a call
// that is added later gets its file, and the others stay.
func Seeds(doc *openapi.Document, function string, o Options) ([]File, error) {
	var out []File
	add := func(name, tmpl string, data any) error {
		var b bytes.Buffer
		if err := templates.ExecuteTemplate(&b, tmpl, data); err != nil {
			return fmt.Errorf("apigen: %s: %w", name, err)
		}
		src, err := format.Source(b.Bytes())
		if err != nil {
			return fmt.Errorf("apigen: format %s: %w", name, err)
		}
		out = append(out, File{name, src})
		return nil
	}
	for _, c := range callsOf(doc, function) {
		var answers []string
		for _, r := range c.Replies {
			answers = append(answers, PackageName+"."+c.GoName+statusName(r.Status))
		}
		data := struct {
			openapi.Call
			Options
			Package, Answers string
			Login, Open      bool
		}{c, o, o.Handler, orList(answers), c.Auth.Check == openapi.AuthToken, c.Auth.Check == openapi.AuthOpen}
		if err := add(SeedName(c), "call.go.tmpl", data); err != nil {
			return nil, err
		}
	}
	data := struct {
		Options
		Package string
	}{o, o.Handler}
	if err := add("problem.go", "problem.go.tmpl", data); err != nil {
		return nil, err
	}
	return out, nil
}

// SeedName is the name of the file that a call's method starts in. Its fixed end keeps Go
// from taking it for a test, or for a file of another system, by its name (DD-3).
func SeedName(c openapi.Call) string { return Snake(c.GoName) + "_call.go" }

// Snake is an exported name of Go's as a part of a file's name, such as list_threads.
func Snake(name string) string {
	var b source
	letters := []rune(name)
	for i, c := range letters {
		if unicode.IsUpper(c) && i > 0 && (!unicode.IsUpper(letters[i-1]) || i+1 < len(letters) && unicode.IsLower(letters[i+1])) {
			b.WriteByte('_')
		}
		b.WriteRune(unicode.ToLower(c))
	}
	return b.String()
}

func orList(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " or " + items[len(items)-1]
}

func callsOf(doc *openapi.Document, function string) []openapi.Call {
	return slices.DeleteFunc(slices.Clone(doc.Calls), func(c openapi.Call) bool { return c.Function != function })
}

// goFile puts the head on a file, with the imports that it uses, and formats it. Code that
// cannot be read or formatted is a mistake in rdk, and must not reach a project.
func goFile(name, body string, o Options) ([]byte, error) {
	return packageFile(PackageName, "", name, body, o)
}

// packageFile is goFile for a package with any name, and about for what its comment says.
func packageFile(pkg, about, name, body string, o Options) ([]byte, error) {
	head := "// Code generated by rdk. DO NOT EDIT.\n\n" + about + "package " + pkg + "\n\n"
	file, err := parser.ParseFile(token.NewFileSet(), name, head+body, parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("apigen: read %s: %w", name, err)
	}
	// From the code, and not the text, as a comment can have any word of the document's.
	used := map[string]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		if s, ok := n.(*ast.SelectorExpr); ok {
			if x, ok := s.X.(*ast.Ident); ok {
				used[x.Name] = true
			}
		}
		return true
	})
	var b source
	b.WriteString(head + "import (\n")
	for _, p := range []string{"context", "encoding/json", "errors", "fmt", "maps", "slices", "strconv", "time"} {
		if used[path.Base(p)] {
			b.addf("%q\n", p)
		}
	}
	if strings.Contains(body, "\n//go:embed "+SchemasName+"\n") {
		b.WriteString("_ \"embed\"\n")
	}
	b.WriteString("\n")
	others := map[string]string{"github.com/aws/aws-lambda-go/events": "events", o.Runtime: "httpapi", o.Limits: "limits", o.LimitsRuntime: "lambdalimits", o.Schemas: SharedPackage}
	for _, p := range sortedKeys(others) {
		if p != "" && used[others[p]] {
			b.addf("%q\n", p)
		}
	}
	src, err := format.Source([]byte(b.String() + ")\n\n" + body))
	if err != nil {
		return nil, fmt.Errorf("apigen: format %s: %w", name, err)
	}
	return src, nil
}

// source is a piece of Go code that is being written.
type source struct{ strings.Builder }

func (s *source) addf(format string, args ...any) { s.WriteString(fmt.Sprintf(format, args...)) }

// comment is text as a comment of Go. The space after // keeps a line of the document from
// being an instruction to the compiler.
func comment(text string) string {
	var b source
	for line := range strings.SplitSeq(strings.TrimSpace(text), "\n") {
		line = strings.Map(func(c rune) rune {
			if unicode.IsControl(c) || unicode.Is(unicode.Bidi_Control, c) || c == '\u2028' || c == '\u2029' || c == unicode.ReplacementChar || c == '\ufeff' {
				return ' '
			}
			return c
		}, line)
		b.WriteString(strings.TrimRight("// "+strings.TrimSpace(line), " ") + "\n")
	}
	return b.String()
}

func (g *generator) callsFile(function string, calls []openapi.Call) string {
	var b source
	b.addf("// Calls is what the Handler of the function %s has to have: a method for each call that\n", function)
	b.WriteString("// the API's document sends to it, and Problem.\ntype Calls interface {\n")
	for _, c := range calls {
		b.addf("// %s answers %s.\n", c.GoName, c.RouteKey())
		if c.Description != "" {
			b.WriteString("//\n" + comment(c.Description))
		}
		if c.CatchAll {
			b.addf("%s(ctx context.Context, request events.APIGatewayV2HTTPRequest%s) (events.APIGatewayV2HTTPResponse, error)\n\n", c.GoName, g.options.limitsParameter())
			continue
		}
		b.addf("%s(ctx context.Context, request %sRequest%s) (%sReply, error)\n\n", c.GoName, c.GoName, g.options.limitsParameter(), c.GoName)
	}
	b.WriteString("httpapi.Problems\n}\n\n")
	for _, c := range calls {
		b.WriteString(g.code[c.GoName])
	}
	return b.String()
}

func (g *generator) dispatchFile(calls []openapi.Call, publishes bool) string {
	var b source
	b.WriteString("// New makes the dispatcher that answers the function's requests with the methods of calls.\n")
	b.WriteString("// An error is a mistake in rdk, as rdk has compiled the same schemas.\n")
	reader, limiter := "", "nil"
	if g.options.Limits != "" {
		reader, limiter = ", reader *limits.Reader[events.APIGatewayV2HTTPRequest]", "limiter(reader)"
	}
	b.addf("func New(calls Calls%s) (*httpapi.Dispatcher, error) {\nreturn httpapi.New(calls, %s, map[string]httpapi.Route{\n", reader, g.checksName())
	for _, c := range calls {
		b.WriteString(g.routes[c.GoName])
	}
	if publishes {
		b.addf("// Anyone can read this, before any check and any method.\n%q: {\nName: %q,\nDocument: document,\n},\n", "GET "+openapi.PublishedPath, DocumentName)
	}
	b.addf("}, %s)\n}\n\n", limiter)
	if reader != "" {
		b.WriteString(`// limiter finds out what the caller of each request may do.
func limiter(reader *limits.Reader[events.APIGatewayV2HTTPRequest]) httpapi.Limiter {
return func(ctx context.Context, request events.APIGatewayV2HTTPRequest) (any, error) {
caller, err := reader.Read(ctx, request)
if errors.Is(err, lambdalimits.ErrRefused) {
return nil, fmt.Errorf("%w: %w", httpapi.ErrRefused, err)
}
return caller, err
}
}

`)
	}
	b.addf("// "+g.checksName()+" are what the requests and replies have to fit.\n//\n//go:embed %s\nvar %s []byte\n", SchemasName, g.checksName())
	if publishes {
		b.addf("\n// document is what the API publishes: its calls, and nothing of how rdk makes them.\n//\n//go:embed %s\nvar document []byte\n", DocumentName)
	}
	return b.String()
}

// checksName is the variable with the schemas that the code embeds. Its usual name is that of the package with the types of the
// schemas that have files of their own, and a package that imports that can't have it.
func (g *generator) checksName() string {
	if g.importsShared {
		return "checks"
	}
	return "schemas"
}

func (g *generator) typesFile() string {
	var b source
	for _, name := range sortedKeys(g.decls) {
		b.WriteString(g.decls[name] + g.constants(name) + "\n")
	}
	return b.String()
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// statusName is a reply's status in a name, such as 200, 4XX or Default.
func statusName(status string) string {
	if status == "default" {
		return "Default"
	}
	return status
}

// call makes the code for one call.
func (g *generator) call(c openapi.Call) {
	if c.GoName == "Problem" {
		g.problem(c.At, fmt.Sprintf("the operationId %q is the name of a method that rdk needs", c.OperationID), "give the call another operationId")
	}
	var route source
	route.addf("%q: {\nName: %q,\n%s", c.RouteKey(), c.OperationID, g.authOf(c))
	if c.CatchAll {
		route.addf("Raw: func(ctx context.Context, in *httpapi.Input) (events.APIGatewayV2HTTPResponse, error) {\nreturn calls.%s(ctx, in.Event%s)\n},\n},\n", c.GoName, g.options.limitsArgument())
		g.routes[c.GoName] = route.String()
		return
	}
	var code source
	g.request(c, &code, &route)
	g.replies(c, &code)
	g.code[c.GoName], g.routes[c.GoName] = code.String(), route.String()
}

// authOf is the fields of a call's route with the check of its caller.
func (g *generator) authOf(c openapi.Call) string {
	switch c.Auth.Check {
	case openapi.AuthIAM:
		return "Auth: httpapi.IAM,\n"
	case openapi.AuthToken:
		return fmt.Sprintf("Auth: httpapi.Token,\nScope: %q,\n", g.options.Scope(c.Auth.Pool, c.Auth.Scope))
	case openapi.AuthOpen:
		return "Auth: httpapi.Open,\n"
	}
	return "Auth: \"\",\n" // which the dispatcher refuses
}

// members collects the fields of a struct, and finds two with the same name.
type members struct {
	g     *generator
	seen  map[string]bool
	lines source
}

func (g *generator) members(taken ...string) *members {
	m := &members{g: g, seen: map[string]bool{}}
	for _, t := range taken {
		m.seen[t] = true
	}
	return m
}

func (m *members) add(at openapi.Place, name, line, description string) {
	if m.seen[name] {
		m.g.problem(at, fmt.Sprintf("the name becomes %s in Go, and something beside it does too", name), "change one by more than its punctuation")
		return
	}
	m.seen[name] = true
	if description != "" {
		m.lines.WriteString(comment(description))
	}
	m.lines.WriteString(line + "\n")
}

// openNote says of a call that is open that its caller can be anyone.
const openNote = "Anyone may make this call, and nothing says who does: AWS and rdk check nobody."

func (g *generator) request(c openapi.Call, code, route *source) {
	name := c.GoName + "Request"
	g.reserve(name, c.At)
	var checked fieldsSchema
	fields := g.members()
	caller, who, note := "Caller", "", ""
	if c.Auth.Check == openapi.AuthToken {
		caller = "Login" // a type of its own, so that code for a role does not compile
	}
	if c.Auth.Check == openapi.AuthOpen {
		note = "//\n// " + openNote + "\n" // and no Caller, for the same reason
	} else {
		fields = g.members("Caller")
		fields.lines.WriteString("Caller httpapi." + caller + " `json:\"-\"`\n")
		who = "request.Caller = in." + caller + "\n"
	}
	if c.Method == openapi.AnyMethod {
		fields.add(c.At, "Method", "Method string `json:\"-\"`", "Method is the request's method, such as GET.")
	}
	if len(c.Parameters) > 0 {
		route.WriteString("Parameters: []httpapi.Parameter{\n")
	}
	for _, p := range c.Parameters {
		field := g.fieldName(p.At, p.Name)
		fields.add(p.At, field, g.alsoTagged(field+" "+g.fieldType(p.Schema, p.Required, c.GoName+field), p.Schema), p.Description)
		checked.add(field, p.Schema, p.Required)
		route.addf("{Name: %q, In: %q, Field: %q},\n", p.Name, p.In, field)
	}
	if len(c.Parameters) > 0 {
		route.WriteString("},\n")
	}
	var set source
	if b := c.Body; b != nil {
		kind, _, _ := mime.ParseMediaType(b.ContentType)
		if b.Schema == nil {
			fields.add(b.At, "Body", "Body []byte `json:\"-\"`", cmp.Or(b.Description, "Body is the body as it came, or nil if there is none."))
			set.WriteString("request.Body = in.Bytes\n")
			route.addf("Body: &httpapi.Body{ContentType: %q, Bytes: true, Required: %v},\n", kind, b.Required)
		} else {
			if !b.Required && g.defaultOf(b.Schema) != "" {
				g.problem(b.At, "a body that can be left out cannot have a default", "add required: true, or remove the default")
			}
			fields.add(b.At, "Body", g.alsoTagged("Body "+g.bodyType(b.Schema, b.Required, c.GoName+"Body"), b.Schema), b.Description)
			checked.add("Body", b.Schema, b.Required)
			limit := ""
			if n := g.maxBytes(b.Schema); n > 0 {
				limit = fmt.Sprintf(", MaxBytes: %d", n)
			}
			route.addf("Body: &httpapi.Body{ContentType: %q%s},\n", kind, limit)
		}
	}
	g.defs["request."+c.GoName] = checked.schema()
	route.addf("Request: %q,\n", "request."+c.GoName)
	if c.Method == openapi.AnyMethod {
		set.WriteString("request.Method = in.Method\n")
	}
	code.addf("// %s is a request to %s, checked against the API's document.\n%stype %s struct {\n%s}\n\n", name, c.RouteKey(), note, name, fields.lines.String())
	route.addf(`Call: func(ctx context.Context, in *httpapi.Input) (httpapi.Reply, error) {
var request %s
if err := in.Decode(&request); err != nil {
return httpapi.Reply{}, err
}
%s%sreply, err := calls.%s(ctx, request%s)
if err != nil {
return httpapi.Reply{}, err
}
if reply == nil {
return httpapi.Reply{}, errors.New("the method returned neither a reply nor an error")
}
return reply.%s(), nil
},
},
`, name, who, set.String(), c.GoName, g.options.limitsArgument(), replyMethod(c))
}

// replyMethod is not exported, so only the replies of the document are a call's reply.
func replyMethod(c openapi.Call) string { return "reply" + c.GoName }

func (g *generator) replies(c openapi.Call, code *source) {
	name := c.GoName + "Reply"
	g.reserve(name, c.At)
	var types []string
	for _, r := range c.Replies {
		types = append(types, c.GoName+statusName(r.Status))
	}
	code.addf("// %s is an answer to %s: %s.\ntype %s interface {\n%s() httpapi.Reply\n}\n\n", name, c.RouteKey(), orList(types), name, replyMethod(c))
	for i, r := range c.Replies {
		g.reply(c, r, types[i], code)
	}
}

// moreSpecific is what a reply for several statuses must leave to the call's other replies,
// as the document's text for its status and as the code that has it checked. A code goes
// before a range, and a range before default.
func moreSpecific(c openapi.Call, r openapi.Reply) (except, others string) {
	var names, values []string
	for _, other := range c.Replies {
		first, isRange := strings.CutSuffix(other.Status, "XX")
		if other.Status == "default" || r.Status != "default" && (isRange || first[:1] != r.Status[:1]) {
			continue
		}
		names, values = append(names, other.Status), append(values, first)
	}
	if len(names) == 0 {
		return "", ""
	}
	return ", but not " + orList(names), ", Others: []int{" + strings.Join(values, ", ") + "}"
}

func (g *generator) reply(c openapi.Call, r openapi.Reply, name string, code *source) {
	g.reserve(name, r.At)
	fields := g.members()
	def := "reply." + c.GoName + statusName(r.Status)
	var checked fieldsSchema
	var value source
	value.addf("Schema: %q,\n", def)
	except, others := moreSpecific(c, r)
	switch {
	case r.Status == "default":
		fields.add(r.At, "Status", "Status int", "Status is the status of the answer, from 200 to 599"+except+".")
		value.addf("Status: r.Status%s,\n", others)
	case strings.HasSuffix(r.Status, "XX"):
		fields.add(r.At, "Status", "Status int", "Status is the status of the answer, in the range "+r.Status+except+".")
		value.addf("Status: r.Status, Range: %s%s,\n", r.Status[:1], others)
	default:
		value.addf("Status: %s,\n", r.Status)
	}
	if len(r.Headers) > 0 {
		value.WriteString("Headers: []httpapi.Header{\n")
	}
	for _, h := range r.Headers {
		field := g.fieldName(h.At, h.Name)
		fields.add(h.At, field, g.alsoTagged(field+" "+g.bodyType(h.Schema, h.Required, name+field), h.Schema), h.Description)
		checked.add(field, h.Schema, h.Required)
		value.addf("{Name: %q, Field: %q, Value: r.%s},\n", h.Name, field, field)
	}
	if len(r.Headers) > 0 {
		value.WriteString("},\n")
	}
	if b := r.Body; b != nil && b.Schema == nil {
		fields.add(b.At, "Body", "Body []byte", "Body is of the type "+b.ContentType+".")
		value.addf("ContentType: %q, Bytes: r.Body,\n", b.ContentType)
	} else if b != nil {
		fields.add(b.At, "Body", g.alsoTagged("Body "+g.bodyType(b.Schema, true, name+"Body"), b.Schema), b.Description)
		checked.add("Body", b.Schema, true)
		value.addf("ContentType: %q, Body: r.Body,\n", b.ContentType)
	}
	g.defs[def] = checked.schema()
	code.addf("// %s is the answer %s to %s.\n", name, r.Status, c.RouteKey())
	if r.Description != "" {
		code.WriteString("//\n" + comment(r.Description))
	}
	code.addf("type %s struct {\n%s}\n\nfunc (r %s) %s() httpapi.Reply {\nreturn httpapi.Reply{\n%s}\n}\n\n", name, fields.lines.String(), name, replyMethod(c), value.String())
}
