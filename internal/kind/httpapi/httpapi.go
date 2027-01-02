// Package httpapi is the http-api resource kind: an Amazon API Gateway HTTP API, from an
// OpenAPI document of the user's (DD-39). Each call in the document goes to the function that
// it names, and AWS checks who makes it.
package httpapi

import (
	"cmp"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/codecheck"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/alarm"
	"github.com/jarrod-lowe/rdk/internal/kind/cors"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/openapi"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

const (
	// The defaults are also in the module's variables.tf. A test compares the two.
	defaultRequestsPerSecond = 50
	defaultBurst             = 100
	defaultLogRetentionDays  = 30
	defaultErrors            = 1

	defaultOpenRequestsPerSecond = 5
	defaultOpenBurst             = 20

	openRequestsField = "open_requests_per_second"
	openBurstField    = "open_burst"

	documentField = "openapi"
	// document is where WithDocument puts what it read. No definition can have the key, as it
	// is not in the schema.
	document = "openapi document"

	// maxTimeoutSeconds is how long an HTTP API waits for a function.
	maxTimeoutSeconds = 30
)

// Kind is the http-api resource kind.
type Kind struct {
	module fs.FS
}

// New returns the http-api kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: sub}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return "http-api" }

// Policies lists the kinds of policy that an API accepts.
func (Kind) Policies() []string { return []string{"policy/http-api"} }

// CodeChecks lists the check of the document.
func (Kind) CodeChecks() []codecheck.Name { return []codecheck.Name{codecheck.OpenAPI} }

// ExplainNote says who gets in, as no setting does.
func (Kind) ExplainNote() string {
	return "Every call in your document needs a caller that AWS has checked, and no setting changes that: a role that signs the request (`x-rdk-auth: iam`), or a person\n" +
		"with a login token of a user pool in this project, for one scope (`x-rdk-auth: token`). The one exception is a call that names a security scheme with\n" +
		"`x-rdk-auth: open` itself: anyone can make it, up to a limit of its own. `rdk apply` and the API's Terraform module both refuse any other open call. rdk-managed/README.md lists the open ones.\n" +
		"rdk adds one more call that anyone can make, GET " + openapi.PublishedPath + ". It answers with your document without its x- keys, so put no secrets in the descriptions and examples.\n" +
		"A module of your own (kind: terraform) can open a route too, and needs no `permissions`. The deploy role may make open routes, as AWS\n" +
		"cannot limit that to a path, so only the review of the pull request guards those."
}

func intp(n int) *int { return &n }

// Schema returns the http-api kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: "http-api",
		Description: "An HTTP API, from an OpenAPI document in this repository that says which function answers each call. " +
			"AWS lets in only requests that are signed by a role which may make that call, or that have a login token with the call's scope, as the document says. Only a call that the document opens by name is for anyone. There is always a limit on requests, and a log. " +
			"A connection to a dns-zone gives it a domain name of its own, beside AWS's address.",
		Validate: validate,
		Data:     schema.HandlesData,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the names of the API and its log group from it, and it is the Terraform module label always.",
				Example:     "core"},
			{Name: "description", Type: schema.StringType, Required: true, MaxLen: 1024,
				Description: "What this API is for, at most 1024 characters (API Gateway's limit).",
				Example:     "Everything that the app asks for"},
			schema.DataClassificationField(),
			{Name: documentField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Required: true, MaxLen: 200,
				Pattern: documentPattern, PatternHint: "a path from the root of the repository to a .yaml, .yml or .json file, with letters, digits, dots, dashes and underscores",
				Description: "The OpenAPI document, 3.0 or 3.1, by its path from the root of the repository. A $ref in it can name a file in schemas/. x-rdk-function in it names the function for a call, and x-rdk-auth in a security scheme how AWS checks the caller: iam, or token with x-rdk-user-pool. A scheme with x-rdk-auth: open lets anyone make the calls that name it.",
				Example:     "api/openapi.yaml"},
			{Name: "requests_per_second", Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: intp(1), Max: intp(openapi.MaxRequestsPerSecond), RdkDefault: defaultRequestsPerSecond,
				Description: fmt.Sprintf("How many requests a second the API takes, over time. AWS answers more with 429, and does not count exactly. The default is a policy's, or %d. There is no value for no limit.", defaultRequestsPerSecond),
				Example:     "50"},
			{Name: "burst", Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: intp(1), Max: intp(openapi.MaxBurst), RdkDefault: defaultBurst,
				Description: fmt.Sprintf("How many requests the API takes at one moment, above requests_per_second. The default is a policy's, or %d.", defaultBurst),
				Example:     "100"},
			{Name: openRequestsField, Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: intp(1), Max: intp(openapi.MaxRequestsPerSecond), RdkDefault: defaultOpenRequestsPerSecond,
				Description: fmt.Sprintf("How many requests a second each call that is open to anyone takes, over time, if its security scheme does not say. AWS counts each such call for itself, so a flood of one leaves the others and requests_per_second alone. The default is a policy's, or %d. There is no value for no limit.", defaultOpenRequestsPerSecond),
				Example:     "5"},
			{Name: openBurstField, Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: intp(1), Max: intp(openapi.MaxBurst), RdkDefault: defaultOpenBurst,
				Description: fmt.Sprintf("How many requests each call that is open to anyone takes at one moment, above open_requests_per_second, if its security scheme does not say. The default is a policy's, or %d.", defaultOpenBurst),
				Example:     "20"},
			{Name: "log_retention_days", Type: schema.IntType, LessSafe: schema.NoneLessSafe, IntChoices: schema.LogRetentionDays, RdkDefault: defaultLogRetentionDays,
				Description: fmt.Sprintf("How many days the log of requests is kept. A lower number deletes the older logs. The default is a policy's, or %d.", defaultLogRetentionDays),
				Example:     "30"},
			cors.OriginsField("make the API's calls, which opens none: AWS checks who makes each as before"),
			alarm.PolicyField("the API", fmt.Sprintf("%d answer in the 500s in 5 minutes", defaultErrors),
				alarm.Count("errors", defaultErrors, "answers in the 500s in 5 minutes")),
		},
	}
}

const documentPattern = `^[A-Za-z0-9_.][A-Za-z0-9_.-]*(/[A-Za-z0-9_.][A-Za-z0-9_.-]*)*\.(yaml|yml|json)$`

// notADocument is where rdk's own files are: definitions, what is generated, and scratch.
var notADocument = regexp.MustCompile(`^(rdk|rdk-managed|\.rdk|\.git)/`)

func validate(attrs map[string]any) *schema.FieldError {
	file, _ := attrs[documentField].(string)
	if path.Clean(file) != file || strings.HasPrefix(file, "../") {
		return &schema.FieldError{Code: diag.CodeFieldBadFormat, Field: documentField,
			Summary: fmt.Sprintf("%q is %q, which is not a plain path inside the repository", documentField, file),
			Hint:    "write it from the root of the repository, with no . or .. in it, such as api/openapi.yaml"}
	}
	if notADocument.MatchString(file) {
		return &schema.FieldError{Code: diag.CodeFieldBadFormat, Field: documentField,
			Summary: fmt.Sprintf("%q is %q, and that directory is for rdk's own files", documentField, file),
			Hint:    "move the document, for example to api/openapi.yaml"}
	}
	return cors.Validate(attrs)
}

// CheckSettings refuses a web page on the developer's own computer for production.
func (Kind) CheckSettings(attrs map[string]any, in []schema.Settings) []schema.FieldError {
	return cors.CheckProd(attrs, in)
}

// forPages says whether the definition lists web pages that may call the API. An empty list counts,
// so that an API has the same routes in every environment.
func forPages(attrs map[string]any) bool {
	_, ok := attrs[cors.Field]
	return ok
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// CreatesUntagged marks the module as one that creates something without tags: the stage.
func (Kind) CreatesUntagged() {}

// DocumentPath is the OpenAPI document's.
func (Kind) DocumentPath(attrs map[string]any) (file, field string) {
	file, _ = attrs[documentField].(string)
	return file, documentField
}

// codes is a documented code for each group of rules that a document can break.
var codes = map[openapi.Rule]string{
	openapi.RuleSyntax:      diag.CodeAPISyntax,
	openapi.RuleStructure:   diag.CodeAPIStructure,
	openapi.RuleReference:   diag.CodeAPIReference,
	openapi.RuleExtension:   diag.CodeAPIExtension,
	openapi.RuleFunction:    diag.CodeAPICallFunction,
	openapi.RuleSecurity:    diag.CodeAPICallOpen,
	openapi.RuleToken:       diag.CodeAPICallToken,
	openapi.RuleCallers:     diag.CodeFunctionCallersMixed,
	openapi.RulePath:        diag.CodeAPIPath,
	openapi.RuleReserved:    diag.CodeAPIPathReserved,
	openapi.RuleOperation:   diag.CodeAPIOperation,
	openapi.RuleUnsupported: diag.CodeAPIUnsupported,
	openapi.RuleName:        diag.CodeAPIName,
}

// Diagnostics is what is wrong with a document, with the documented codes.
func Diagnostics(file string, problems openapi.Problems) []diag.Diagnostic {
	var out []diag.Diagnostic
	for _, p := range problems {
		code, ok := codes[p.Rule]
		if !ok {
			code = diag.CodeInternal
		}
		summary := p.Summary
		if p.Field != "" {
			summary = p.Field + ": " + summary
		}
		out = append(out, diag.Diagnostic{Code: code, File: cmp.Or(p.File, file), At: p.Line, Field: p.Field, Summary: summary, Hint: p.Hint})
	}
	return out
}

// WithDocument reads the OpenAPI document. It also refuses one that no Go types can be made
// of, so that Generate only fails on a mistake of rdk's.
func (k Kind) WithDocument(attrs map[string]any, raw []byte) (map[string]any, []diag.Diagnostic) {
	return k.WithDocumentAndSchemas(attrs, raw, nil)
}

// WithDocumentAndSchemas is WithDocument for a document that can use the project's schemas. It implements kind.SchemaUser, as
// the two methods after it do.
func (k Kind) WithDocumentAndSchemas(attrs map[string]any, raw []byte, schemas map[string][]byte) (map[string]any, []diag.Diagnostic) {
	file, _ := k.DocumentPath(attrs)
	var files []openapi.SchemaFile
	for _, name := range slices.Sorted(maps.Keys(schemas)) {
		files = append(files, openapi.SchemaFile{Path: name, Raw: schemas[name]})
	}
	doc, err := openapi.ParseWith(raw, file, files)
	if err != nil {
		var problems openapi.Problems
		if !errors.As(err, &problems) || len(problems) == 0 {
			return nil, []diag.Diagnostic{{Code: diag.CodeInternal, File: file, Summary: "reading the document: " + err.Error(), Hint: "this is an rdk bug: report it"}}
		}
		return nil, Diagnostics(file, problems)
	}
	if problems, err := checkTypes(doc); err != nil {
		return nil, []diag.Diagnostic{{Code: diag.CodeInternal, File: file, Summary: "making Go types of the document: " + err.Error(), Hint: "this is an rdk bug: report it"}}
	} else if len(problems) > 0 {
		return nil, Diagnostics(file, problems)
	}
	if forPages(attrs) {
		if problems := doc.CheckForPages(); len(problems) > 0 {
			return nil, Diagnostics(file, problems)
		}
	}
	out := make(map[string]any, len(attrs)+1)
	for name, v := range attrs {
		out[name] = v
	}
	out[document] = doc
	return out, nil
}

// SchemaFiles are the files of the schemas that the document uses.
func (Kind) SchemaFiles(attrs map[string]any) []string {
	doc, err := documentOf(attrs)
	if err != nil {
		return nil // ModuleCall fails
	}
	return doc.SchemaFiles
}

// LintCopy is the document with those schemas in it, and where each of its lines is from.
func (Kind) LintCopy(attrs map[string]any) (document, places []byte) {
	doc, err := documentOf(attrs)
	if err != nil || doc.Lint == nil {
		return nil, nil
	}
	return doc.Lint.Copy, doc.Lint.Places
}

// documentOf is the document, which rdk apply has read. Without it nothing can be made: an
// API with no calls would take the calls of the one that is there away.
func documentOf(attrs map[string]any) (*openapi.Document, error) {
	doc, ok := attrs[document].(*openapi.Document)
	if !ok || len(doc.Calls) == 0 {
		return nil, fmt.Errorf("http-api: the OpenAPI document was not read")
	}
	return doc, nil
}

// CallsFunctions lists the functions that the document names.
func (Kind) CallsFunctions(attrs map[string]any) []schema.FunctionUse {
	doc, err := documentOf(attrs)
	if err != nil {
		return nil // ModuleCall fails
	}
	file, _ := attrs[documentField].(string)
	var out []schema.FunctionUse
	for _, name := range doc.Functions() {
		i := slices.IndexFunc(doc.Calls, func(c openapi.Call) bool { return c.Function == name })
		out = append(out, schema.FunctionUse{Function: name, File: file, Line: doc.Calls[i].At.Line, Field: doc.Calls[i].At.Field,
			Unknown: diag.CodeAPIFunctionUnknown, Stated: diag.CodeAPIFunctionTypes,
			Input: "APIGatewayV2HTTPRequest", Output: "APIGatewayV2HTTPResponse", Package: packageOf(name),
			LimitsFrom: limitsFrom[doc.CheckOf(name)], Anyone: doc.CheckOf(name) == openapi.AuthOpen, PathVariables: doc.PathVariables(name), MaxTimeoutSeconds: maxTimeoutSeconds})
	}
	return out
}

// DataLinks is each call: the request goes to its function, and the function's result back (DD-78).
func (Kind) DataLinks(attrs map[string]any) []offer.DataLink {
	doc, err := documentOf(attrs)
	if err != nil {
		return nil // ModuleCall fails
	}
	file, _ := attrs[documentField].(string)
	var out []offer.DataLink
	for _, c := range doc.Calls {
		l := offer.DataLink{Other: c.Function, File: file, At: schema.Place{Line: c.At.Line, Field: c.At.Field},
			Edge: offer.Edge{Type: "answer", Description: "sends the call " + c.OperationID + " to", Data: offer.DataToTarget, Carries: offer.CarriesData, Returns: true},
			What: "the call " + c.OperationID, Open: c.Auth.Check == openapi.AuthOpen, CanState: true,
			Sent: doc.ClassesIn(c.Sent()...), Answered: doc.ClassesIn(c.Answered()...)}
		if d := c.Data; d != nil {
			l.Stated = &schema.DataStatement{Class: d.Class, Reason: d.Reason, LoweredFrom: d.LoweredFrom, Place: schema.Place{Line: d.At.Line, Field: d.At.Field}}
		}
		out = append(out, l)
	}
	return out
}

// TokensOf lists the login tokens that the document asks for.
func (Kind) TokensOf(attrs map[string]any) []schema.TokenUse {
	doc, err := documentOf(attrs)
	if err != nil {
		return nil // ModuleCall fails
	}
	file, _ := attrs[documentField].(string)
	var out []schema.TokenUse
	for _, c := range doc.Calls {
		if a := c.Auth; a.Check == openapi.AuthToken {
			use := schema.TokenUse{Pool: a.Pool, Scope: a.Scope, File: file, PoolLine: a.PoolAt.Line, PoolField: a.PoolAt.Field, ScopeLine: a.ScopeAt.Line, ScopeField: a.ScopeAt.Field}
			if !slices.Contains(out, use) { // calls can share what is at the top
				out = append(out, use)
			}
		}
	}
	return out
}

// routeOf is a call for the module, which has the same rule: a call has the check of a role and
// no scope, or that of a login token with its pool and one scope, or it is open, by name. Any other
// is refused, here and there. The scope as a token has it is the pool's to say.
func routeOf(c openapi.Call) (map[string]any, error) {
	a := c.Auth
	switch {
	case a.Check == openapi.AuthIAM && a.Pool == "" && a.Scope == "" && a.Reason == "":
		return map[string]any{"function": c.Function, "authorization": "AWS_IAM"}, nil
	case a.Check == openapi.AuthToken && a.Pool != "" && a.Scope != "" && a.Reason == "":
		return map[string]any{"function": c.Function, "authorization": "JWT", "pool": a.Pool, "scope": fmt.Sprintf("${module.%s.scopes[%q]}", a.Pool, a.Scope)}, nil
	case a.Check == openapi.AuthOpen && a.Reason != "" && a.Pool == "" && a.Scope == "" && !c.CatchAll && c.Method != openapi.AnyMethod:
		return map[string]any{"function": c.Function, "authorization": "NONE"}, nil
	}
	return nil, fmt.Errorf("http-api: the call %s has the check %q of its caller, for the pool %q and the scope %q, which rdk does not know", c.RouteKey(), a.Check, a.Pool, a.Scope)
}

// openRoute is what the module's list of open calls has for one: the limits that its scheme says. The
// module fills in the others.
func openRoute(a openapi.Auth) map[string]any {
	out := map[string]any{}
	if a.RequestsPerSecond > 0 {
		out["requests_per_second"] = a.RequestsPerSecond
	}
	if a.Burst > 0 {
		out["burst"] = a.Burst
	}
	return out
}

// routeKeys are the routes of a call. A route for any method would also take the check that a
// browser sends before a call, and AWS would refuse that, as it has no login (measured). So in an
// API for web pages elsewhere, such a call has a route for each method but OPTIONS, all with the
// same check and function (DD-57).
func routeKeys(doc *openapi.Document, c openapi.Call, attrs map[string]any) []string {
	if !forPages(attrs) {
		return []string{c.RouteKey()}
	}
	var out []string
	for _, method := range doc.PageMethods(c) {
		c.Method = method
		out = append(out, c.RouteKey())
	}
	return out
}

// ModuleCall maps definition attrs and the document to module inputs. functions are
// references to the functions' own modules.
func (Kind) ModuleCall(attrs map[string]any) (map[string]any, error) {
	doc, err := documentOf(attrs)
	if err != nil {
		return nil, err
	}
	if doc.PublishedBy == "" || len(doc.Published) == 0 {
		return nil, errors.New("http-api: there is no document to publish")
	}
	functions, routes, pools, open := map[string]any{}, map[string]any{}, map[string]any{}, map[string]any{}
	for _, name := range doc.Functions() {
		functions[name] = "${module." + name + ".function_arn}"
	}
	for _, c := range doc.Calls {
		route, err := routeOf(c)
		if err != nil {
			return nil, err
		}
		for _, key := range routeKeys(doc, c, attrs) {
			if _, dup := routes[key]; dup {
				return nil, fmt.Errorf("http-api: two calls are %s", key)
			}
			routes[key] = route
		}
		if c.Auth.Check == openapi.AuthOpen {
			open[c.RouteKey()] = openRoute(c.Auth)
		}
		if pool := c.Auth.Pool; pool != "" {
			pools[pool] = map[string]any{"issuer": "${module." + pool + ".issuer}", "client_ids": "${module." + pool + ".client_ids}", "test_client_ids": "${module." + pool + ".test_client_ids}"}
		}
	}
	inputs := map[string]any{"description": attrs["description"], "functions": functions, "routes": routes, "document_function": doc.PublishedBy}
	if len(pools) > 0 {
		inputs["pools"] = pools
	}
	if len(open) > 0 {
		inputs["open_routes"] = open
	}
	for _, name := range []string{"requests_per_second", "burst", openRequestsField, openBurstField, "log_retention_days"} {
		if v, ok := attrs[name]; ok { // left to the module if nobody says
			inputs[name] = v
		}
	}
	if forPages(attrs) {
		if err := cors.Chosen("http-api", attrs[cors.Field]); err != nil {
			return nil, err
		}
		may := doc.PageAccess()
		inputs[cors.Field], inputs["cors_methods"], inputs["cors_request_headers"] = attrs[cors.Field], may.Methods, may.RequestHeaders
		if len(may.ReplyHeaders) > 0 {
			inputs["cors_reply_headers"] = may.ReplyHeaders
		}
	}
	return inputs, nil
}

// NameInputs lists the inputs NameNeeds fills.
func (Kind) NameInputs() []string { return []string{"errors_alarm_name", "log_group_name", "name"} }

// MakesAlarms: every API has one, for its answers in the 500s.
func (Kind) MakesAlarms(map[string]any) bool { return true }

// ShownOnDashboard marks the module as one that says what the dashboard shows of an API.
func (Kind) ShownOnDashboard() {}

// NameNeeds is the API's name, its log group's and its alarm's. AWS lets two APIs have one name, and they
// could not be told apart then.
func (Kind) NameNeeds(_ map[string]any, env naming.Environment) ([]naming.Need, error) {
	api, err := naming.AWS("http-api", env.Account, env.Region)
	if err != nil {
		return nil, err
	}
	logs, err := naming.AWS("log-group", env.Account, env.Region)
	if err != nil {
		return nil, err
	}
	failures, err := alarm.Need(env, "errors_alarm_name", "alarm for errors", "errors")
	if err != nil {
		return nil, err
	}
	return []naming.Need{
		{Input: "name", Label: "API", Namespace: api, Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 128}},
		{Input: "log_group_name", Label: "log group", Namespace: logs, Shape: naming.NameShape{Style: naming.Path, MinLength: 1, MaxLength: 512}},
		failures,
	}, nil
}

const (
	outputARN = OutputARN
	outputURL = OutputURL
)

// Outputs lists what other definitions may refer to. None gives any access.
func (Kind) Outputs(map[string]any) []string { return []string{outputAWSURL, outputARN, outputURL} }

// Capabilities lists what an API can receive: a domain name (DD-69).
func (Kind) Capabilities() []offer.Capability { return []offer.Capability{offer.DomainName} }

// maxName is the longest name that a certificate can have as its first:
// https://docs.aws.amazon.com/acm/latest/APIReference/API_RequestCertificate.html
const maxName = 64

// DomainUse is what the name has to be. Its certificate is in the API's own Region, so it can be in
// any partition.
func (Kind) DomainUse() offer.DomainUse {
	return offer.DomainUse{What: "a name for an API", MaxLength: maxName, IPv6: true}
}

// CheckLinks refuses a second name: an API has one of its own.
func (Kind) CheckLinks(links []emit.Connected) *schema.FieldError {
	if len(links) < 2 {
		return nil
	}
	return &schema.FieldError{Code: diag.CodeConnectionMultiple, Field: "connections." + links[1].Target,
		Summary: fmt.Sprintf("the API asks for names in %q and in %q, and it can have one name beside AWS's own address", links[0].Target, links[1].Target),
		Hint:    "keep one; AWS's own address always works too"}
}

// CheckReceived finds nothing wrong: the deployment file has the names, and is checked by itself.
func (Kind) CheckReceived(map[string]any, []offer.Rendered, []naming.Environment) []schema.FieldError {
	return nil
}

// DeliveredKey changes nothing: an API gets no key-value data.
func (Kind) DeliveredKey(_, key string) string { return key }

// CheckKey takes every key: see DeliveredKey.
func (Kind) CheckKey(string) error { return nil }

// ConnectionInputs is the API's own name.
func (Kind) ConnectionInputs(effects []offer.Rendered) (map[string]any, error) {
	inputs := map[string]any{}
	for _, r := range effects {
		d, ok := r.Domain()
		if !ok || len(inputs) > 0 {
			return nil, fmt.Errorf("http-api: %q gives something other than one domain name", r.Source())
		}
		inputs["domain_name"], inputs["domain_proved"] = d.Name, d.Proof
	}
	return inputs, nil
}

// Publishable is where the API is, and what the ARN of each call starts with, for a policy. Another
// project still needs leave to make a call (DD-43).
func (Kind) Publishable(map[string]any) offer.Publishable {
	return offer.Publishable{Values: []offer.PublishableValue{{Name: "arn", Output: outputARN}, {Name: "url", Output: outputURL}}}
}

// API is what a connection has to know of the API.
func (Kind) API(attrs map[string]any) (API, error) {
	doc, err := documentOf(attrs)
	if err != nil {
		return API{}, err
	}
	file, _ := attrs[documentField].(string)
	return API{Copies: []Copy{{File: file, Document: doc}}, MaxURL: maxURL}, nil
}

// Offer is the leave to make some of the API's calls, and its address.
func (Kind) Offer() offer.Offer {
	return ConnectionOffer("Leave to make the calls that are named and no other, and the API's address. The function or the tests sign their requests with a role of their own, as for any AWS service. A call that takes a login token can be named only by tests that also connect to a test login of its user pool, and one that is open to anyone only by tests, as it needs no leave. With where, only the calls with one value of a variable in the path, such as one type of notification.")
}

// Edge says what a connection means.
func (Kind) Edge(_, _ map[string]any) offer.Edge { return ConnectionEdge() }

// CheckConnection refuses calls that the API does not have, and those that a role cannot be
// given without others. A call that takes a login token is only for tests, as they can have a
// login: their own kind checks that they do. So is an open call, which needs no leave.
func (k Kind) CheckConnection(target string, attrs, settings map[string]any, consumer []offer.Capability) *schema.FieldError {
	api, err := k.API(attrs)
	if err != nil {
		return &schema.FieldError{Code: diag.CodeInternal, Summary: err.Error(), Hint: "this is an rdk bug: report it"}
	}
	return api.Check(target, settings, consumer)
}

// Effects is what a connection gives: see API.Effects.
func (k Kind) Effects(target string, attrs, settings map[string]any, _ []string, consumer []offer.Capability) ([]offer.Effect, error) {
	api, err := k.API(attrs)
	if err != nil {
		return nil, err
	}
	return api.Effects(target, settings, consumer)
}

// maxURL is well over https://<10 characters>.execute-api.<region>.amazonaws.com, and over https://
// with the longest name of an API's own.
const maxURL = 100

// Catalogue is the README's list of APIs.
func (Kind) Catalogue() (title, item, text string) {
	return "APIs", "API", "Each call goes to one function, and AWS lets in only a request that is signed by a role which may\n" +
		"make that call. A person's or another project's role needs a policy that says so, with the action\n" +
		"`execute-api:Invoke`. A function gets its own by a connection. A call for a login lets in a person\n" +
		"instead, with an access token of the user pool that has the scope. **Anyone can make a call that is listed\n" +
		"as open**, up to a limit of its own, and nobody is checked. `GET /openapi.json` is open too: it\n" +
		"answers with the API's document without its `x-` keys, which `rdk-managed/openapi/<API>.json` has too.\n" +
		"The log says for each request when, which call, the answer's status, how long it took, the role\n" +
		"and its session, or the ID of the person and of the app, the address it came from and the host name\n" +
		"that it was sent to. It has no path or query as sent, and no token.\n\n" +
		"An API with a domain name answers at AWS's own address too, which its functions use."
}

// CatalogueItem is what the README says of one API.
func (Kind) CatalogueItem(attrs map[string]any) []schema.Fact {
	file, _ := attrs[documentField].(string)
	facts := []schema.Fact{{Name: "OpenAPI document", Value: file, Code: true}}
	doc, err := documentOf(attrs)
	if err != nil {
		return facts // ModuleCall fails
	}
	for _, c := range doc.Calls {
		value := c.OperationID + ", " + c.RouteKey() + ", to " + c.Function
		if c.Method == openapi.AnyMethod && forPages(attrs) { // the log has these
			value += ", as a route for each of " + strings.Join(doc.PageMethods(c), " ")
		}
		if c.Auth.Check == openapi.AuthToken {
			value += ", for a login to " + c.Auth.Pool + " with the scope " + c.Auth.Scope
		}
		if c.Auth.Check != openapi.AuthOpen {
			facts = append(facts, schema.Fact{Name: "Call", Value: value, Code: true})
			continue
		}
		facts = append(facts, schema.Fact{Name: "Call", Value: value + ", open to anyone", Code: true},
			schema.Fact{Name: "Open to anyone", Value: fmt.Sprintf("%s takes requests from anyone, at most %s a second, and %s at one moment. Why it is open: %s", c.OperationID,
				openLimit(c.Auth.RequestsPerSecond, attrs, openRequestsField, defaultOpenRequestsPerSecond), openLimit(c.Auth.Burst, attrs, openBurstField, defaultOpenBurst), c.Auth.Reason)})
	}
	return facts
}

// openLimit is a limit of an open call for a person: what its scheme says, or else the definition,
// or else the setting that has it, as a policy's can differ by type of environment.
func openLimit(scheme int, attrs map[string]any, field string, otherwise int) string {
	if scheme > 0 {
		return fmt.Sprint(scheme)
	}
	if v, ok := attrs[field]; ok {
		return fmt.Sprint(v)
	}
	return fmt.Sprintf("%s (%d if nothing sets it)", field, otherwise)
}

// DataHandled says that the API is in the environment's Region. It takes TLS 1.2, with a domain name of its own too,
// and AWS has no newer policy for an HTTP API: https://docs.aws.amazon.com/apigateway/latest/developerguide/http-api-ciphers.html
func (Kind) DataHandled(_ map[string]any, in schema.DataIn) schema.DataHandled {
	const setting = "log_retention_days"
	days, _ := in.Get(setting)
	kept, _ := days.(int)
	return schema.DataHandled{Places: []schema.DataPlace{{}}, OldestTLS: schema.TLS12, AtRest: schema.AtRestNothing,
		Logs: []schema.DataLog{{Name: "the log of requests", Days: kept, Field: setting}}}
}
