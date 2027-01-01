// Package externalapi is the external-api resource kind: an API of another project in the AWS
// account, for this project's functions, modules and tests (DD-48). What a connection to it means is in
// package httpapi, as for an API of this project's own.
package externalapi

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/addresslookup"
	"github.com/jarrod-lowe/rdk/internal/kind/httpapi"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/openapi"
	"github.com/jarrod-lowe/rdk/internal/openapi/apidiff"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

// Name is the kind's name.
const Name = "external-api"

const (
	projectField  = "project"
	addressField  = "address"
	documentField = "openapi"
	// documents is where WithFetched puts what it read. No definition can have the key, as it is
	// not in the schema.
	documents = "openapi documents"

	// maxURL is https:// and the longest name that a host can have.
	maxURL = 8 + 253
)

// types are the keys that openapi can have, in the order that the copies are compared.
var types = []string{schema.DefaultType, naming.TypeDev, naming.TypeStage, naming.TypeProd}

// Kind is the external-api resource kind.
type Kind struct {
	module fs.FS
}

// New returns the external-api kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: addresslookup.In(sub)}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return Name }

// Schema returns the external-api kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: Name,
		Description: "An API of another project in the same AWS account, for this project's functions, modules and tests. `connections:` to it name the calls, as for an http-api. " +
			"`rdk fetch` keeps a copy of the API's OpenAPI document in rdk-fetched/, and a deployment stops if the other project does not publish the API's address.",
		Validate: validate,
		Data:     schema.HandlesData,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name, which connections use. It is also the Terraform module label, the directory of the copy in rdk-fetched/, and the start of the variable that a function gets: core gives CORE_URL.",
				Example:     "core"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What the API is for here; feeds generated documentation.",
				Example:     "Where the messages are"},
			schema.DataClassificationField(),
			{Name: projectField, Type: schema.IdentifierType, Link: schema.LinkNone, Required: true,
				Description: "The other project's name, as in its rdk/config.yaml.",
				Example:     "acme-core"},
			{Name: addressField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Required: true, Pattern: naming.FlatPattern, PatternHint: "lowercase letters and digits, in words joined by single dashes",
				Description: "The name that the other project publishes the API under, in its published-addresses. rdk reads its url and arn.",
				Example:     "api"},
			{Name: documentField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Required: true, ByType: true, MaxLen: 2048,
				Description: "Where the API's OpenAPI document is: an https address, such as that of rdk-managed/openapi/<API>.json in the other project's repository, or of the API's own /openapi.json. " +
					"Or one for each type of environment: { default: <address>, prod: <address> }. `rdk fetch` reads a file on github.com as you, with gh.",
				Example: "https://github.com/acme-org/acme-core/blob/main/rdk-managed/openapi/core.json"},
		},
	}
}

func validate(attrs map[string]any) *schema.FieldError {
	for _, f := range (Kind{}).Fetches(attrs) {
		summary, hint := addressProblem(f.Address)
		if summary != "" {
			return &schema.FieldError{Code: diag.CodeFieldBadFormat, Field: f.Field, Summary: fmt.Sprintf("%q %s", f.Field, summary), Hint: hint}
		}
	}
	return nil
}

// addressProblem is what is wrong with an address, or "". It does not repeat the address, which can have a
// password in it.
func addressProblem(address string) (summary, hint string) {
	u, err := url.Parse(address)
	switch {
	case err != nil || strings.ContainsFunc(address, func(r rune) bool { return r <= ' ' || r > '~' }):
		return "is not an address", "write it as a browser has it, such as https://example.com/openapi.json"
	case u.User != nil:
		return "has a user name or a password in it", "remove it, and change the password if it was real; for a file on github.com, rdk fetch uses your login of gh"
	case u.Scheme != "https":
		return "does not start with https://", "write an https address, so that nobody on the way can change the document"
	case u.Hostname() == "":
		return "has no name of a server", "write it as a browser has it, such as https://example.com/openapi.json"
	case u.Fragment != "" || strings.Contains(address, "#"):
		return "has a # in it, which is a place in a page", "remove it and what is after it"
	case u.RawQuery != "" && strings.HasPrefix(u.Hostname(), "raw.github") || u.Query().Has("token"):
		return "has a token in it", "remove what is after the ?; for a file on github.com, rdk fetch uses your login of gh"
	}
	return "", ""
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// ModuleCall says which address of which project it is. The spine adds kind.InputReadPath and
// kind.InputReadNames.
func (Kind) ModuleCall(attrs map[string]any) (map[string]any, error) {
	return map[string]any{projectField: attrs[projectField], addressField: attrs[addressField]}, nil
}

// Wanted is the API's url and arn.
func (Kind) Wanted(attrs map[string]any) offer.Wanted {
	var out offer.Wanted
	out.Project, _ = attrs[projectField].(string)
	out.Address, _ = attrs[addressField].(string)
	out.Values = []offer.WantedValue{{Address: out.Address, Value: "arn"}, {Address: out.Address, Value: "url"}}
	return out
}

// Fetches is the API's document, or one for each type of environment that the definition names.
func (Kind) Fetches(attrs map[string]any) []schema.FetchedFile {
	switch given := attrs[documentField].(type) {
	case string:
		return []schema.FetchedFile{{Name: "openapi.json", Address: given, Field: documentField}}
	case schema.ByType:
		var out []schema.FetchedFile
		for _, typ := range types { // any other key is refused, by settings
			if address, ok := given[typ].(string); ok {
				out = append(out, schema.FetchedFile{Name: "openapi." + typ + ".json", Address: address, Field: documentField + "." + typ})
			}
		}
		return out
	}
	return nil
}

// FormatFetched reads a document as it came, and writes it in the one way that a copy has. where
// is what to call it in a message.
func (Kind) FormatFetched(where string, raw []byte) ([]byte, *schema.FieldError) {
	doc, fe := read(where, raw)
	if fe != nil {
		return nil, fe
	}
	return doc.Published, nil
}

func read(where string, raw []byte) (*openapi.Document, *schema.FieldError) {
	doc, err := openapi.Canonical(raw, where)
	if err == nil {
		return doc, nil
	}
	var problems openapi.Problems
	if !errors.As(err, &problems) || len(problems) == 0 {
		return nil, &schema.FieldError{Code: diag.CodeInternal, Summary: "reading the document: " + oneLine(err.Error()), Hint: "this is an rdk bug: report it"}
	}
	var says []string
	for _, p := range problems[:min(len(problems), 3)] {
		text := p.Summary
		if p.Field != "" {
			text = p.Field + ": " + text
		}
		says = append(says, oneLine(text))
	}
	if more := len(problems) - len(says); more > 0 {
		says = append(says, fmt.Sprintf("and %d more", more))
	}
	return nil, &schema.FieldError{Code: diag.CodeFetchedUnusable, Summary: "is not an OpenAPI document that rdk can use: " + strings.Join(says, "; "),
		Hint: "look at the address in a browser: it has to give the document itself, and not a page about it. If it does, only the API's owner can correct it"}
}

// oneLine is text of a stranger's for a message: short, and with nothing in it that a terminal or
// a log would follow.
func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r > '~' {
			return ' '
		}
		return r
	}, s)
	if len(s) > 300 {
		s = s[:300] + "..."
	}
	return s
}

// WithFetched reads the copies. It does not modify attrs.
func (k Kind) WithFetched(attrs map[string]any, files map[string][]byte) (map[string]any, []schema.FieldError) {
	name, _ := attrs["name"].(string)
	var copies []httpapi.Copy
	var wrong []schema.FieldError
	for _, f := range k.Fetches(attrs) {
		file := schema.FetchedPath(name, f.Name)
		doc, fe := read(file, files[f.Name])
		if fe != nil {
			fe.Field, fe.Summary = f.Field, file+" "+fe.Summary
			if fe.Code == diag.CodeFetchedUnusable {
				fe.Hint = "run rdk fetch " + name + ", which writes only what rdk can use"
			}
			wrong = append(wrong, *fe)
			continue
		}
		copies = append(copies, httpapi.Copy{File: file, Document: doc})
	}
	if len(wrong) > 0 {
		return nil, wrong
	}
	out := maps.Clone(attrs)
	out[documents] = copies
	return out, nil
}

// CompareFetched compares a copy with the document as it is now. uses are the settings of the
// connections to the definition.
func (Kind) CompareFetched(saved, now []byte, uses []map[string]any) (schema.FetchedChange, error) {
	var named []string
	for _, settings := range uses {
		named = append(named, httpapi.Asked(settings)...)
	}
	var unusable []string
	text, fe := Kind{}.FormatFetched("the document", now)
	if fe != nil {
		// What a call is can still be seen in a document that rdk cannot use as it is.
		raw, err := openapi.JSON(now, "the document")
		if err != nil {
			return schema.FetchedChange{}, errors.New("it " + fe.Summary)
		}
		text, unusable = raw, []string{"now it " + fe.Summary}
	}
	found, err := apidiff.Compare(saved, text, named)
	if err != nil {
		return schema.FetchedChange{}, err
	}
	return schema.FetchedChange{Breaks: found.Changed, Others: append(found.Others, unusable...), Before: found.Before, After: found.After}, nil
}

// API is what a connection has to know of the API.
func (Kind) API(attrs map[string]any) (httpapi.API, error) {
	copies, _ := attrs[documents].([]httpapi.Copy)
	if len(copies) == 0 {
		return httpapi.API{}, errors.New("external-api: the copy of the OpenAPI document was not read")
	}
	return httpapi.API{Copies: copies, Theirs: true, MaxURL: maxURL}, nil
}

// Documents is the copies, by the type of environment that each is for. One for all has the type
// default.
func (k Kind) Documents(attrs map[string]any) (map[string]httpapi.Copy, error) {
	api, err := k.API(attrs)
	if err != nil {
		return nil, err
	}
	out := map[string]httpapi.Copy{}
	for i, f := range k.Fetches(attrs) {
		_, typ, byType := strings.Cut(f.Field, ".")
		if !byType {
			typ = schema.DefaultType
		}
		out[typ] = api.Copies[i]
	}
	return out, nil
}

// Offer is the leave to make some of the API's calls, and its address.
func (Kind) Offer() offer.Offer {
	return httpapi.ConnectionOffer("Leave to make the calls that are named and no other, and the API's address. It is as for an http-api: whoever connects signs its requests with a role of its own. The document says which calls take such a request, and only those can be named.")
}

// Edge says what a connection means.
func (Kind) Edge(_, _ map[string]any) offer.Edge { return httpapi.ConnectionEdge() }

// CheckConnection refuses calls that the API does not have, those that no role can make, and those
// that a role cannot be given without others.
func (k Kind) CheckConnection(target string, attrs, settings map[string]any, consumer []offer.Capability) *schema.FieldError {
	api, err := k.API(attrs)
	if err != nil {
		return &schema.FieldError{Code: diag.CodeInternal, Summary: err.Error(), Hint: "this is an rdk bug: report it"}
	}
	return api.Check(target, settings, consumer)
}

// Effects is what a connection gives: see httpapi.API.Effects.
func (k Kind) Effects(target string, attrs, settings map[string]any, _ []string, consumer []offer.Capability) ([]offer.Effect, error) {
	api, err := k.API(attrs)
	if err != nil {
		return nil, err
	}
	return api.Effects(target, settings, consumer)
}

// ExplainNote says what no setting shows.
func (Kind) ExplainNote() string {
	return "rdk apply reads only the copy of the OpenAPI document that is in this repository, and never the network. `rdk fetch` gets it, and `rdk fetch --check` says if it is old.\n" +
		"A deployment reads the API's address and ARN from the other project's environment with the same name. It stops before it changes anything if they are not there,\n" +
		"or if they are not those of one HTTP API in the same account and Region. The other project does not have to name this one, as both are in one AWS account."
}

// Catalogue is the README's list of other projects' APIs.
func (Kind) Catalogue() (title, item, text string) {
	return "APIs of other projects", "API", "Each deployment reads where the API is from the other project's environment with the same name, in SSM\n" +
		"Parameter Store. If that is not there, the plan stops, with the names that it looked for. `rdk fetch`\n" +
		"gets the API's OpenAPI document, and `rdk-fetched/` has the copy that this project was checked with.\n" +
		"The pipeline's check of a pull request fails if a call that a connection here names has changed since."
}

// CatalogueItem is what the README says of one definition. Nothing in it is from the document,
// which is somebody else's text.
func (k Kind) CatalogueItem(attrs map[string]any) []schema.Fact {
	w := k.Wanted(attrs)
	out := []schema.Fact{{Name: "Project", Value: w.Project, Code: true}, {Name: "Address", Value: w.Values[0].Address, Code: true}}
	name, _ := attrs["name"].(string)
	for _, f := range k.Fetches(attrs) {
		out = append(out, schema.Fact{Name: "OpenAPI document", Value: f.Shown(), Code: true}, schema.Fact{Name: "Copy", Value: schema.FetchedPath(name, f.Name), Code: true})
	}
	return out
}

// DataHandled says that the other project's API is in the environment's Region, as its address is published there, and is an HTTP API
// too: see package httpapi. What that project then does with the data is in the generated README.
func (Kind) DataHandled(map[string]any, schema.DataIn) schema.DataHandled {
	return schema.DataHandled{Places: []schema.DataPlace{{}}, OldestTLS: schema.TLS12, AtRest: schema.AtRestNothing}
}
