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
	"github.com/jarrod-lowe/rdk/internal/openapi/apigen/httpapi"
)

//go:embed httpapi/*.go
var runtimeFS embed.FS

//go:embed templates/*.tmpl
var templateFS embed.FS

var templates = template.Must(template.ParseFS(templateFS, "templates/*.tmpl"))

// PackageName is the name of the package that Package makes.
const PackageName = "api"

// GoRequires are the modules that the code needs, beside Go's standard library.
var GoRequires = []string{"github.com/aws/aws-lambda-go"}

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
// Handler satisfies, and New, which makes the dispatcher of a Handler. An error in the
// document is openapi.Problems.
func Package(doc *openapi.Document, function string, o Options) ([]File, error) {
	calls := callsOf(doc, function)
	if len(calls) == 0 {
		return nil, fmt.Errorf("apigen: no call of %s goes to the function %q", doc.File, function)
	}
	g := newGenerator(doc)
	for _, c := range calls {
		g.call(c)
	}
	g.checkRecursion()
	if len(g.problems) > 0 {
		return nil, g.problems.Sorted()
	}
	var out []File
	for _, f := range []struct{ name, body string }{
		{"calls.go", g.callsFile(function, calls)},
		{"dispatch.go", g.dispatchFile(calls)},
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
	return out, nil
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
		}{c, o, o.Handler, orList(answers)}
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
func SeedName(c openapi.Call) string { return snake(c.GoName) + "_call.go" }

func snake(name string) string {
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
	const head = "// Code generated by rdk. DO NOT EDIT.\n\npackage " + PackageName + "\n\n"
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
	for _, p := range []string{"context", "encoding/json", "errors", "regexp", "time"} {
		if used[path.Base(p)] {
			b.addf("%q\n", p)
		}
	}
	others := []string{"github.com/aws/aws-lambda-go/events", o.Runtime}
	slices.Sort(others)
	b.WriteString("\n")
	for _, p := range others {
		if p == o.Runtime && used["httpapi"] || p != o.Runtime && used["events"] {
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
			if unicode.IsControl(c) || c == '\u2028' || c == '\u2029' || c == unicode.ReplacementChar || c == '\ufeff' {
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
			b.addf("%s(ctx context.Context, request events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error)\n\n", c.GoName)
			continue
		}
		b.addf("%s(ctx context.Context, request %sRequest) (%sReply, error)\n\n", c.GoName, c.GoName, c.GoName)
	}
	b.WriteString("httpapi.Problems\n}\n\n")
	for _, c := range calls {
		b.WriteString(g.code[c.GoName])
	}
	return b.String()
}

func (g *generator) dispatchFile(calls []openapi.Call) string {
	var b source
	b.WriteString("// New makes the dispatcher that answers the function's requests with the methods of calls.\n")
	b.WriteString("func New(calls Calls) *httpapi.Dispatcher {\nreturn httpapi.New(calls, types, map[string]httpapi.Route{\n")
	for _, c := range calls {
		b.WriteString(g.routes[c.GoName])
	}
	b.WriteString("})\n}\n\n// types are the schemas that have a name in the API's document.\nvar types = httpapi.Types{\n")
	for _, name := range sortedKeys(g.types) {
		b.addf("%q: %s,\n", name, strings.TrimPrefix(literal(g.types[name]), "&httpapi.Schema"))
	}
	b.WriteString("}\n\n")
	for _, name := range sortedKeys(g.vars) {
		b.addf("var %s = %s\n\n", name, literal(g.vars[name]))
	}
	return b.String()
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
	route.addf("%q: {\nName: %q,\nAuth: %s,\n", c.RouteKey(), c.OperationID, authOf(c))
	if c.CatchAll {
		route.addf("Raw: calls.%s,\n},\n", c.GoName)
		g.routes[c.GoName] = route.String()
		return
	}
	var code source
	g.request(c, &code, &route)
	g.replies(c, &code)
	g.code[c.GoName], g.routes[c.GoName] = code.String(), route.String()
}

func authOf(c openapi.Call) string {
	if c.Auth.Check == openapi.AuthIAM {
		return "httpapi.IAM"
	}
	return `""` // which the dispatcher refuses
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

func (g *generator) request(c openapi.Call, code, route *source) {
	name := c.GoName + "Request"
	g.reserve(name, c.At)
	fields := g.members("Caller")
	fields.lines.WriteString("Caller httpapi.Caller `json:\"-\"`\n")
	if c.Method == openapi.AnyMethod {
		fields.add(c.At, "Method", "Method string `json:\"-\"`", "Method is the request's method, such as GET.")
	}
	if len(c.Parameters) > 0 {
		route.WriteString("Parameters: []httpapi.Parameter{\n")
	}
	for _, p := range c.Parameters {
		field := g.fieldName(p.At, p.Name)
		fields.add(p.At, field, field+" "+g.fieldType(p.Schema, p.Required, c.GoName+field), p.Description)
		route.addf("{Name: %q, In: %q, Field: %q, Separate: %v, Required: %v, Schema: %s},\n", p.Name, p.In, field, p.Separate, p.Required, literal(runtimeSchema(p.Schema)))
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
			route.addf("Body: &httpapi.Body{ContentType: %q, Required: %v},\n", kind, b.Required)
		} else {
			if !b.Required && g.defaultOf(b.Schema) != "" {
				g.problem(b.At, "a body that can be left out cannot have a default", "add required: true, or remove the default")
			}
			fields.add(b.At, "Body", "Body "+g.bodyType(b.Schema, b.Required, c.GoName+"Body"), b.Description)
			route.addf("Body: &httpapi.Body{ContentType: %q, Required: %v, Schema: %s},\n", kind, b.Required, literal(runtimeSchema(b.Schema)))
		}
	}
	if c.Method == openapi.AnyMethod {
		set.WriteString("request.Method = in.Method\n")
	}
	code.addf("// %s is a request to %s, checked against the API's document.\ntype %s struct {\n%s}\n\n", name, c.RouteKey(), name, fields.lines.String())
	route.addf(`Call: func(ctx context.Context, in *httpapi.Input) (httpapi.Reply, error) {
var request %s
if err := in.Decode(&request); err != nil {
return httpapi.Reply{}, err
}
request.Caller = in.Caller
%sreply, err := calls.%s(ctx, request)
if err != nil {
return httpapi.Reply{}, err
}
if reply == nil {
return httpapi.Reply{}, errors.New("the method returned neither a reply nor an error")
}
return reply.%s(), nil
},
},
`, name, set.String(), c.GoName, replyMethod(c))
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

func (g *generator) reply(c openapi.Call, r openapi.Reply, name string, code *source) {
	g.reserve(name, r.At)
	fields := g.members()
	var value source
	switch {
	case r.Status == "default":
		fields.add(r.At, "Status", "Status int", "Status is the status of the answer, from 200 to 599.")
		value.WriteString("Status: r.Status,\n")
	case strings.HasSuffix(r.Status, "XX"):
		fields.add(r.At, "Status", "Status int", "Status is the status of the answer, such as "+r.Status[:1]+"00.")
		value.addf("Status: r.Status, Range: %s,\n", r.Status[:1])
	default:
		value.addf("Status: %s,\n", r.Status)
	}
	if len(r.Headers) > 0 {
		value.WriteString("Headers: []httpapi.Header{\n")
	}
	for _, h := range r.Headers {
		field := g.fieldName(h.At, h.Name)
		fields.add(h.At, field, field+" "+g.bodyType(h.Schema, h.Required, name+field), h.Description)
		value.addf("{Name: %q, Value: r.%s, Schema: %s},\n", h.Name, field, g.variable(name+field, h.Schema))
	}
	if len(r.Headers) > 0 {
		value.WriteString("},\n")
	}
	if b := r.Body; b != nil && b.Schema == nil {
		fields.add(b.At, "Body", "Body []byte", "Body is of the type "+b.ContentType+".")
		value.addf("ContentType: %q, Bytes: r.Body,\n", b.ContentType)
	} else if b != nil {
		fields.add(b.At, "Body", "Body "+g.bodyType(b.Schema, true, name+"Body"), b.Description)
		value.addf("ContentType: %q, Body: r.Body, Schema: %s,\n", b.ContentType, g.variable(name+"Body", b.Schema))
	}
	code.addf("// %s is the answer %s to %s.\n", name, r.Status, c.RouteKey())
	if r.Description != "" {
		code.WriteString("//\n" + comment(r.Description))
	}
	code.addf("type %s struct {\n%s}\n\nfunc (r %s) %s() httpapi.Reply {\nreturn httpapi.Reply{\n%s}\n}\n\n", name, fields.lines.String(), name, replyMethod(c), value.String())
}

// variable keeps a schema in a variable of the package, so that its patterns are compiled once.
func (g *generator) variable(name string, s *openapi.Schema) string {
	name = "schema" + name
	g.vars[name] = runtimeSchema(s)
	return name
}

// literal is a schema as Go code.
func literal(s *httpapi.Schema) string {
	var b source
	b.WriteString("&httpapi.Schema{")
	set := func(there bool, format string, args ...any) {
		if there {
			b.addf(format+", ", args...)
		}
	}
	set(s.Ref != "", "Ref: %q", s.Ref)
	set(s.Type != "", "Type: %s", typeConstants[s.Type])
	set(s.Nullable, "Nullable: true")
	set(s.Format != "", "Format: %q", s.Format)
	set(len(s.Enum) > 0, "Enum: %#v", s.Enum)
	setPointer(&b, "MinLength", s.MinLength)
	setPointer(&b, "MaxLength", s.MaxLength)
	if s.Pattern != nil {
		set(true, "Pattern: regexp.MustCompile(%q)", s.Pattern.String())
	}
	if s.Min != nil {
		set(true, "Min: httpapi.Ptr(int64(%d))", *s.Min)
	}
	if s.Max != nil {
		set(true, "Max: httpapi.Ptr(int64(%d))", *s.Max)
	}
	set(s.Multiple != 0, "Multiple: %d", s.Multiple)
	if s.MinNumber != nil {
		set(true, "MinNumber: &httpapi.Bound{Value: %v, Exclusive: %v}", s.MinNumber.Value, s.MinNumber.Exclusive)
	}
	if s.MaxNumber != nil {
		set(true, "MaxNumber: &httpapi.Bound{Value: %v, Exclusive: %v}", s.MaxNumber.Value, s.MaxNumber.Exclusive)
	}
	setPointer(&b, "MinItems", s.MinItems)
	setPointer(&b, "MaxItems", s.MaxItems)
	set(s.Unique, "Unique: true")
	set(s.Closed, "Closed: true")
	set(s.Default != "", "Default: %q", s.Default)
	if s.Items != nil {
		set(true, "Items: %s", literal(s.Items))
	}
	if len(s.Properties) > 0 {
		b.WriteString("Properties: []httpapi.Property{\n")
		for _, p := range s.Properties {
			b.addf("{Name: %q, Required: %v, Schema: %s},\n", p.Name, p.Required, literal(p.Schema))
		}
		b.WriteString("}, ")
	}
	return strings.TrimSuffix(b.String(), ", ") + "}"
}

func setPointer(b *source, name string, n *int) {
	if n != nil {
		b.addf("%s: httpapi.Ptr(%d), ", name, *n)
	}
}

var typeConstants = map[httpapi.Type]string{
	httpapi.Any: "httpapi.Any", httpapi.String: "httpapi.String", httpapi.Integer: "httpapi.Integer", httpapi.Number: "httpapi.Number",
	httpapi.Boolean: "httpapi.Boolean", httpapi.Array: "httpapi.Array", httpapi.Object: "httpapi.Object", httpapi.Map: "httpapi.Map",
}
