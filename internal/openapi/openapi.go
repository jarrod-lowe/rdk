// Package openapi reads a user's OpenAPI document into a small model of rdk's own: the
// calls that an AWS HTTP API has to route, who may make each, and the schemas that their
// values have to fit. Package apigen makes Go code from it.
//
// It refuses what it cannot keep. A document is a promise to the API's clients and, in
// security, to its owner, so a part that rdk would have to skip is an error, never a
// silence. It reads no file and no network: the caller gives it the document's bytes.
package openapi

import (
	"cmp"
	"errors"
	"slices"
	"strings"
)

// Document is an OpenAPI document that rdk can serve.
type Document struct {
	File    string
	Version string // of OpenAPI, such as 3.1.0
	Calls   []Call // by path, then by method
	// Schemas are those of components/schemas that a call uses, by name. A Schema's Ref
	// leads here, so that schemas can contain each other.
	Schemas map[string]*Schema
	// Shared are the schemas among those that have files of their own, and the name of the file of each. SchemaFiles are all
	// those files that the document uses, and Lint is nil if there are none.
	Shared      map[string]string
	SchemaFiles []string
	Lint        *Lint

	// Published is the document that the API gives to anyone, at PublishedPath: standard OpenAPI,
	// as JSON, without the document's x- keys. PublishedBy is the function that answers there,
	// which is that of the first call in the file.
	Published   []byte
	PublishedBy string
}

// Functions are the names of the functions that the calls go to, sorted.
func (d *Document) Functions() []string {
	var out []string
	for _, c := range d.Calls {
		out = append(out, c.Function)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// CheckOf is how the callers of a function are checked. All of its calls have the same check.
func (d *Document) CheckOf(function string) AuthCheck {
	for _, c := range d.Calls {
		if c.Function == function {
			return c.Auth.Check
		}
	}
	return ""
}

// PathVariables are the variables in the paths of a function's calls, each once, sorted. One
// that takes the rest of the path ends in a +.
func (d *Document) PathVariables(function string) []string {
	var out []string
	for _, c := range d.Calls {
		if c.Function != function {
			continue
		}
		for part := range strings.SplitSeq(c.Path, "/") {
			if m := variable.FindStringSubmatch(part); m != nil {
				out = append(out, m[1]+m[2])
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// AnyMethod is the method of a call that takes every method.
const AnyMethod = "ANY"

// Call is one operation: one route of the API.
type Call struct {
	Method      string // such as GET, or AnyMethod
	Path        string // such as /labels/{id}
	OperationID string
	GoName      string // OperationID as an exported name in Go; no other call has it
	Function    string // the function that answers it
	Auth        Auth
	Description string
	// Data is which data the request and the answer are, if the document says so.
	Data *DataStatement

	// CatchAll is true if the path ends with a variable such as {path+}, which takes any
	// number of segments. Such a call has no parameters, body or replies here: its code
	// gets the request as it came. RequestHeaders and ReplyHeaders are the names that the document
	// gives all the same, for a browser: see PageAccess.
	CatchAll                     bool
	RequestHeaders, ReplyHeaders []HeaderName

	Parameters []Parameter // path, then query, then header; in the document's order
	Body       *Body       // nil if the call takes none
	Replies    []Reply     // in the order of Status

	At Place
}

// RouteKey is the name of the call's route in API Gateway, such as GET /labels/{id}.
func (c Call) RouteKey() string { return c.Method + " " + c.Path }

// Open reports whether anyone may make the call, and why.
func (c Call) Open() (bool, string) { return c.Auth.Check == AuthOpen, c.Auth.Reason }

// Auth is the check of the caller that a call asks for.
type Auth struct {
	Check AuthCheck
	// Pool and Scope are only of AuthToken: the definition whose login tokens the call takes,
	// and the one scope that a token needs, by its name there. Neither is empty then. All the
	// calls of a document have the same Pool.
	Pool, Scope     string
	PoolAt, ScopeAt Place
	// Reason, RequestsPerSecond and Burst are only of AuthOpen: why anyone may make the call, and
	// how many requests it takes. Reason is never empty then. The other two are 0 if the document
	// leaves them to the API's settings.
	Reason                   string
	RequestsPerSecond, Burst int
	// Unknown is only of a document that an API publishes: why there is no Check.
	Unknown Unknown
}

// DataStatement is a call's x-rdk-data-classification with its reason, and what it is lowered from.
type DataStatement struct {
	Class, Reason string
	LoweredFrom   []string
	At            Place
}

// Unknown is what a published document asks of a caller that is neither of the two checks.
type Unknown string

const (
	// UnknownOpen is for a call that asks for nothing.
	UnknownOpen Unknown = "open"
	// UnknownSeveral is for a call with several schemes, together or to choose from.
	UnknownSeveral Unknown = "several"
	// UnknownScheme is for a call with a scheme that rdk does not know.
	UnknownScheme Unknown = "scheme"
)

// AuthCheck names a way to check the caller. The empty one is none, which only a call of a
// published document has.
type AuthCheck string

// AuthIAM is AWS's own check of a request that is signed with a role's credentials.
const AuthIAM AuthCheck = "iam"

// AuthToken is AWS's own check of a login token of one of the project's user pools.
const AuthToken AuthCheck = "token"

// AuthOpen is no check: anyone may make the call. Only a call that names a scheme with it has it.
const AuthOpen AuthCheck = "open"

var authChecks = []string{string(AuthIAM), string(AuthToken), string(AuthOpen)}

// Place is where something is in the document.
type Place struct {
	// File is for a schema with a file of its own, and empty for what is in the document itself.
	File  string
	Line  int
	Field string
}

// In is the part of a request that a parameter is in.
type In string

const (
	InPath   In = "path"
	InQuery  In = "query"
	InHeader In = "header"
)

// Parameter is a value in the path, the query or a header.
type Parameter struct {
	Name        string
	In          In
	Required    bool
	Description string
	// Schema is of a text, a number, a boolean, or a list of them.
	Schema *Schema
	// Example is the document's first example of the value, in JSON, or "". The schema can have
	// one of its own. Neither is checked against the schema.
	Example string
	At      Place
}

// Body is what a request or a reply carries.
type Body struct {
	ContentType string
	// Schema is what a JSON body has to fit. It is nil for any other content type, whose
	// bytes are taken as they are.
	Schema      *Schema
	Required    bool // of a request
	Description string
	At          Place
}

// Reply is one kind of answer to a call.
type Reply struct {
	// Status is as the document has it: a code such as 200, a range such as 4XX, or default.
	Status      string
	Description string
	Headers     []Header // in the document's order
	Body        *Body    // nil if there is none
	At          Place
}

// Header is a header of a reply.
type Header struct {
	Name        string
	Required    bool
	Description string
	Schema      *Schema
	At          Place
}

// HeaderName is a header of a CatchAll call, as the document writes it.
type HeaderName struct {
	Name string
	At   Place
}

// maxCalls is how many routes AWS lets an HTTP API have, unless one asks for more, without the
// one for PublishedPath.
const maxCalls = 300 - 1

// Parse reads a document. File is its name, for the errors, and says by .json whether it
// is JSON. The error is always Problems, with everything that is wrong, and there is no
// Document then.
func Parse(raw []byte, file string) (*Document, error) { return parse(raw, file, false, nil) }

// ParsePublished reads a document that an API publishes, which has none of rdk's own keys. So a
// Call has no Function, and its Auth is what OpenAPI's own words say: see publishedAuth. Such a
// document can also be somebody else's, and nothing of it is a promise of this project's.
func ParsePublished(raw []byte, file string) (*Document, error) { return parse(raw, file, true, nil) }

// Canonical reads the document of somebody else's API, and writes it in one way: the same bytes
// for the same content, without x- keys, as an API of rdk's publishes its own. The Document is
// read from those bytes, which are its Published.
func Canonical(raw []byte, file string) (*Document, error) {
	root, err := readNodes(raw, file)
	if err != nil {
		return nil, syntaxProblem(err, file)
	}
	r := newReader(file, root, true)
	if r.read(); len(r.found) > 0 {
		return nil, r.problems()
	}
	text := r.publish()
	if len(r.found) > 0 {
		return nil, r.problems()
	}
	doc, err := ParsePublished(text, file+".json")
	if err != nil {
		return nil, err
	}
	doc.File, doc.Published = file, text
	return doc, nil
}

// JSON is a YAML or JSON document as JSON, whether rdk can use it or not.
func JSON(raw []byte, file string) ([]byte, error) {
	root, err := readNodes(raw, file)
	if err != nil {
		return nil, syntaxProblem(err, file)
	}
	return []byte(root.json()), nil
}

func syntaxProblem(err error, file string) Problems {
	p := Problem{Rule: RuleSyntax, File: file, Summary: err.Error()}
	var s *syntaxError
	if errors.As(err, &s) {
		p.Line, p.Hint = s.line, s.hint
	}
	return Problems{p}
}

func parse(raw []byte, file string, published bool, shared map[string]sharedFile) (*Document, error) {
	root, err := readNodes(raw, file)
	if err != nil {
		return nil, syntaxProblem(err, file)
	}
	r := newReader(file, root, published)
	r.shared = shared
	doc := r.read()
	if len(r.found) == 0 && !published {
		doc.Published, doc.PublishedBy = r.publish(), r.first
		if len(r.sharedFiles) > 0 {
			doc.SchemaFiles, doc.Lint = r.sharedFiles, r.lint(raw)
		}
	}
	if len(r.found) > 0 {
		return nil, r.problems()
	}
	return doc, nil
}

func newReader(file string, root *node, published bool) *reader {
	r := &reader{file: file, root: root, schemas: map[string]*Schema{}, sharedNames: map[string]string{}, budget: maxSchemas, published: published}
	if published {
		r.budget *= len(Methods) // a call with any method is there once for each
	}
	return r
}

type reader struct {
	file string
	root *node
	v31  bool
	// published is true for a document that an API publishes, which has no keys of rdk's.
	published bool

	found      []finding
	structural []*node // where the specification's own schema found something

	schemas map[string]*Schema
	ids     map[string]*node // of the operationIds, by their names in Go
	inside  []*node          // the inline $refs that are being followed
	first   string           // the function of the first call in the file
	pool    *node            // the user pool of the first call that takes a login token
	budget  int              // of schemas still to read
	spent   bool             // the budget was used up, and that has been reported

	// files are the tops of the schemas' own files, by name. They are nil for an OpenAPI document.
	files map[string]*node

	// shared are the schemas' own files that an OpenAPI document can name, by path. sharedNames and sharedFiles are those
	// that it does name: see Document.
	shared      map[string]sharedFile
	sharedNames map[string]string
	sharedFiles []string
}

type finding struct {
	Problem
	at *node
	// shape is true for a value of the wrong type. The specification's schema mostly says
	// the same of it, and once is enough.
	shape bool
}

func (r *reader) report(n *node, rule Rule, summary, hint string) {
	r.add(n, rule, summary, hint, false)
}

func (r *reader) reportShape(n *node, summary string) {
	r.add(n, RuleStructure, summary, "see "+r.specification()+" for what can be here", true)
}

func (r *reader) add(n *node, rule Rule, summary, hint string, shape bool) {
	p := Problem{Rule: rule, File: r.file, Field: n.source().path(), Summary: summary, Hint: hint}
	if n != nil {
		p.Line = n.source().line
		p.File = cmp.Or(n.source().top().file, p.File)
	}
	r.found = append(r.found, finding{p, n, shape})
}

func (r *reader) problems() Problems {
	var out Problems
	for _, f := range r.found {
		if f.shape && slices.ContainsFunc(r.structural, func(n *node) bool { return f.at.within(n) || n.within(f.at) }) {
			continue
		}
		out = append(out, f.Problem)
	}
	return out.Sorted()
}

func (r *reader) read() *Document {
	if !r.root.is(mapNode) {
		r.report(r.root, RuleStructure, "the file is not an OpenAPI document", "it starts with openapi: 3.1.0")
		return nil
	}
	version := r.root.get("openapi")
	switch {
	case version == nil:
		hint := "add openapi: 3.1.0"
		if r.root.get("swagger") != nil {
			hint = "this is Swagger 2.0: convert it to OpenAPI 3.1"
		}
		r.report(r.root, RuleStructure, "there is no openapi field, which says the version of OpenAPI", hint)
		return nil
	case version.is(stringNode) && strings.HasPrefix(version.text, "3.0."):
	case version.is(stringNode) && strings.HasPrefix(version.text, "3.1."):
		r.v31 = true
	default:
		r.report(version, RuleStructure, "rdk reads OpenAPI 3.0 and 3.1, and this document is of another version", "write openapi: 3.1.0 or 3.0.3, with all three numbers")
		return nil
	}
	r.bundle()
	r.structure()
	r.walk(r.root, objectFields)
	doc := &Document{File: r.file, Version: version.text, Schemas: r.schemas, Shared: r.sharedNames, Calls: r.calls()}
	r.checkRefCycles()
	return doc
}

// place is n for the model.
func place(n *node) Place {
	n = n.source()
	return Place{File: n.top().file, Line: n.line, Field: n.path()}
}

// text is the text of a field, or "".
func (n *node) textOf(key string) string {
	if v := n.get(key); v.is(stringNode) {
		return v.text
	}
	return ""
}

// flag is a boolean field, which is otherwise if it is not there.
func (r *reader) flag(n *node, key string, otherwise bool) bool {
	v := n.get(key)
	if v == nil {
		return otherwise
	}
	if v.kind != boolNode {
		r.reportShape(v, "this has to be true or false")
	}
	return v.truth
}
