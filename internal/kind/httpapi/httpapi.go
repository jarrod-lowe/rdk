// Package httpapi is the http-api resource kind: an Amazon API Gateway HTTP API, from an
// OpenAPI document of the user's (DD-39). Each call in the document goes to the function that
// it names, and AWS checks who makes it.
package httpapi

import (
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
	"github.com/jarrod-lowe/rdk/internal/kind/alarm"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/openapi"
	"github.com/jarrod-lowe/rdk/internal/perm"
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
		"with a login token of a user pool in this project, for one scope (`x-rdk-auth: token`). `rdk apply` and the API's Terraform module both refuse any other.\n" +
		"rdk adds one call that anyone can make, GET " + openapi.PublishedPath + ". It answers with your document without its x- keys, so put no secrets in the descriptions and examples.\n" +
		"Another route that is open on purpose is made by a module of your own (kind: terraform), and needs no `permissions`. The deploy role may make open routes, as AWS\n" +
		"cannot limit that to a path, so only the review of the pull request guards those."
}

func intp(n int) *int { return &n }

// Schema returns the http-api kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: "http-api",
		Description: "An HTTP API, from an OpenAPI document in this repository that says which function answers each call. " +
			"AWS lets in only requests that are signed by a role which may make that call, or that have a login token with the call's scope, as the document says. There is always a limit on requests, and a log.",
		Validate: validate,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the names of the API and its log group from it, and it is the Terraform module label always.",
				Example:     "core"},
			{Name: "description", Type: schema.StringType, Required: true, MaxLen: 1024,
				Description: "What this API is for, at most 1024 characters (API Gateway's limit).",
				Example:     "Everything that the app asks for"},
			{Name: documentField, Type: schema.StringType, Required: true, MaxLen: 200,
				Pattern: documentPattern, PatternHint: "a path from the root of the repository to a .yaml, .yml or .json file, with letters, digits, dots, dashes and underscores",
				Description: "The OpenAPI document, 3.0 or 3.1, by its path from the root of the repository. x-rdk-function in it names the function for a call, and x-rdk-auth in a security scheme how AWS checks the caller: iam, or token with x-rdk-user-pool.",
				Example:     "api/openapi.yaml"},
			{Name: "requests_per_second", Type: schema.IntType, Min: intp(1), Max: intp(10000), RdkDefault: defaultRequestsPerSecond,
				Description: fmt.Sprintf("How many requests a second the API takes, over time. AWS answers more with 429, and does not count exactly. The default is a policy's, or %d. There is no value for no limit.", defaultRequestsPerSecond),
				Example:     "50"},
			{Name: "burst", Type: schema.IntType, Min: intp(1), Max: intp(5000), RdkDefault: defaultBurst,
				Description: fmt.Sprintf("How many requests the API takes at one moment, above requests_per_second. The default is a policy's, or %d.", defaultBurst),
				Example:     "100"},
			{Name: "log_retention_days", Type: schema.IntType, IntChoices: schema.LogRetentionDays, RdkDefault: defaultLogRetentionDays,
				Description: fmt.Sprintf("How many days the log of requests is kept. A lower number deletes the older logs. The default is a policy's, or %d.", defaultLogRetentionDays),
				Example:     "30"},
			alarm.PolicyField("the API", fmt.Sprintf("%d answer in the 500s in 5 minutes", defaultErrors), "",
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
	return nil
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

// diagnostics is what is wrong with a document, with the documented codes.
func diagnostics(file string, problems openapi.Problems) []diag.Diagnostic {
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
		out = append(out, diag.Diagnostic{Code: code, File: file, At: p.Line, Field: p.Field, Summary: summary, Hint: p.Hint})
	}
	return out
}

// WithDocument reads the OpenAPI document. It also refuses one that no Go types can be made
// of, so that Generate only fails on a mistake of rdk's.
func (k Kind) WithDocument(attrs map[string]any, raw []byte) (map[string]any, []diag.Diagnostic) {
	file, _ := k.DocumentPath(attrs)
	doc, err := openapi.Parse(raw, file)
	if err != nil {
		var problems openapi.Problems
		if !errors.As(err, &problems) || len(problems) == 0 {
			return nil, []diag.Diagnostic{{Code: diag.CodeInternal, File: file, Summary: "reading the document: " + err.Error(), Hint: "this is an rdk bug: report it"}}
		}
		return nil, diagnostics(file, problems)
	}
	if problems, err := checkTypes(doc); err != nil {
		return nil, []diag.Diagnostic{{Code: diag.CodeInternal, File: file, Summary: "making Go types of the document: " + err.Error(), Hint: "this is an rdk bug: report it"}}
	} else if len(problems) > 0 {
		return nil, diagnostics(file, problems)
	}
	out := make(map[string]any, len(attrs)+1)
	for name, v := range attrs {
		out[name] = v
	}
	out[document] = doc
	return out, nil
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
			LimitsFrom: limitsFrom[doc.CheckOf(name)], PathVariables: doc.PathVariables(name), MaxTimeoutSeconds: maxTimeoutSeconds})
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
// no scope, or that of a login token with its pool and one scope. Any other is refused, here
// and there. The scope as a token has it is the pool's to say.
func routeOf(c openapi.Call) (map[string]any, error) {
	a := c.Auth
	switch {
	case a.Check == openapi.AuthIAM && a.Pool == "" && a.Scope == "":
		return map[string]any{"function": c.Function, "authorization": "AWS_IAM"}, nil
	case a.Check == openapi.AuthToken && a.Pool != "" && a.Scope != "":
		return map[string]any{"function": c.Function, "authorization": "JWT", "pool": a.Pool, "scope": fmt.Sprintf("${module.%s.scopes[%q]}", a.Pool, a.Scope)}, nil
	}
	return nil, fmt.Errorf("http-api: the call %s has the check %q of its caller, for the pool %q and the scope %q, which rdk does not know", c.RouteKey(), a.Check, a.Pool, a.Scope)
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
	functions, routes, pools := map[string]any{}, map[string]any{}, map[string]any{}
	for _, name := range doc.Functions() {
		functions[name] = "${module." + name + ".function_arn}"
	}
	for _, c := range doc.Calls {
		route, err := routeOf(c)
		if err != nil {
			return nil, err
		}
		if _, dup := routes[c.RouteKey()]; dup {
			return nil, fmt.Errorf("http-api: two calls are %s", c.RouteKey())
		}
		routes[c.RouteKey()] = route
		if pool := c.Auth.Pool; pool != "" {
			pools[pool] = map[string]any{"issuer": "${module." + pool + ".issuer}", "client_ids": "${module." + pool + ".client_ids}", "test_client_ids": "${module." + pool + ".test_client_ids}"}
		}
	}
	inputs := map[string]any{"description": attrs["description"], "functions": functions, "routes": routes, "document_function": doc.PublishedBy}
	if len(pools) > 0 {
		inputs["pools"] = pools
	}
	for _, name := range []string{"requests_per_second", "burst", "log_retention_days"} {
		if v, ok := attrs[name]; ok { // left to the module if nobody says
			inputs[name] = v
		}
	}
	return inputs, nil
}

// NameInputs lists the inputs NameNeeds fills.
func (Kind) NameInputs() []string { return []string{"errors_alarm_name", "log_group_name", "name"} }

// MakesAlarms: every API has one, for its answers in the 500s.
func (Kind) MakesAlarms(map[string]any) bool { return true }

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
	outputARN = "execution_arn"
	outputURL = "url"
)

// Outputs lists what other definitions may refer to. Neither gives any access.
func (Kind) Outputs(map[string]any) []string { return []string{outputARN, outputURL} }

// Publishable is where the API is, and what the ARN of each call starts with, for a policy. Another
// project still needs leave to make a call (DD-43).
func (Kind) Publishable(map[string]any) offer.Publishable {
	return offer.Publishable{Values: []offer.PublishableValue{{Name: "arn", Output: outputARN}, {Name: "url", Output: outputURL}}}
}

const (
	callsSetting = "calls"
	whereSetting = "where"

	// maxValue is over any ID that is made, and keeps a policy short.
	maxValue = 128
)

// plainValue is a text that is one segment of a path, that means only itself in an IAM policy,
// and that is the same in an address: no *, ?, $ or slash, no escape, and not . or .., which a
// client takes out.
var plainValue = regexp.MustCompile(`^[A-Za-z0-9._~-]*[A-Za-z0-9_~-][A-Za-z0-9._~-]*$`)

// ValueURL is the offer's name for the API's address.
const ValueURL = "url"

// Offer is the leave to make some of the API's calls, and its address.
func (Kind) Offer() offer.Offer {
	return offer.Offer{
		Description: "Leave to make the calls that are named and no other, and the API's address. The function or the tests sign their requests with a role of their own, as for any AWS service. A call that takes a login token can be named only by tests that also connect to a test login of its user pool. With where, only the calls with one value of a variable in the path, such as one type of notification.",
		Requires:    []offer.Capability{offer.Principal},
		Settings: []schema.Field{
			{Name: callsSetting, Type: schema.ListType, Required: true, Unique: true, NotEmpty: true,
				Description: "The calls, by the operationId that each has in the API's OpenAPI document.",
				Example:     "[listThreads, modifyThreads]",
				Item:        &schema.Field{Type: schema.StringType, Description: "The operationId of one call.", Example: "listThreads"}},
			{Name: whereSetting, Type: schema.MapType,
				Description: "The one value that a variable in the calls' paths may have, by the variable's name: AWS refuses a request with another. Every call that is named must have the variable. The default is any value.",
				Example:     "{ type: email }",
				KeyPattern:  `^[A-Za-z0-9._-]+$`, KeyPatternHint: "the name of a variable in a path, without its braces",
				Item: &schema.Field{Type: schema.StringType, MaxLen: maxValue, Pattern: plainValue.String(), PatternHint: "one part of a path: letters, digits and - . _ ~ only, and not only dots",
					Description: "The value.", Example: "email"}},
		},
	}
}

// Edge says what a connection means.
func (Kind) Edge(_, _ map[string]any) offer.Edge {
	return offer.Edge{Type: "call", Description: "makes calls to", Data: offer.DataBothWays}
}

func asked(settings map[string]any) []string {
	calls, _ := settings[callsSetting].([]string)
	return calls
}

// Where is the values that a connection with these settings gives to variables of its calls'
// paths, by the variable's name.
func Where(settings map[string]any) map[string]string {
	given, _ := settings[whereSetting].(map[string]any)
	out := make(map[string]string, len(given))
	for name, v := range given {
		out[name], _ = v.(string) // "" is not a value: see misfitOf
	}
	return out
}

// misfit is a value in where that one of the calls cannot have.
type misfit struct {
	variable, call string
	rest           bool // the variable takes the rest of the path
	value          bool // it is the value that is wrong, whatever the call
	login          bool // the call takes a login token, so no policy limits it
}

// misfitOf is the first of where, by name, that does not fit every call that is asked for.
func misfitOf(calls []openapi.Call, asked []string, where map[string]string) *misfit {
	for _, name := range slices.Sorted(maps.Keys(where)) {
		if !plainValue.MatchString(where[name]) {
			return &misfit{variable: name, value: true}
		}
		for _, c := range calls {
			parts := strings.Split(c.Path, "/")
			if c.Auth.Check == openapi.AuthToken && slices.Contains(asked, c.OperationID) {
				return &misfit{variable: name, call: c.OperationID, login: true}
			}
			if !slices.Contains(asked, c.OperationID) || slices.Contains(parts, "{"+name+"}") {
				continue
			}
			return &misfit{variable: name, call: c.OperationID, rest: slices.Contains(parts, "{"+name+"+}")}
		}
	}
	return nil
}

// NamedCalls is the calls that a connection with these settings may make, in the document's
// order, and the document itself, for a kind that generates code for them.
func NamedCalls(attrs, settings map[string]any) ([]openapi.Call, *openapi.Document, error) {
	doc, err := documentOf(attrs)
	if err != nil {
		return nil, nil, err
	}
	named := asked(settings)
	calls := slices.DeleteFunc(slices.Clone(doc.Calls), func(c openapi.Call) bool { return !slices.Contains(named, c.OperationID) })
	if len(calls) != len(named) {
		return nil, nil, fmt.Errorf("http-api: the document has %d of the calls %v", len(calls), named)
	}
	return calls, doc, nil
}

// CheckConnection refuses calls that the API does not have, and those that a role cannot be
// given without others. A call that takes a login token is only for tests, as they can have a
// login: their own kind checks that they do.
func (Kind) CheckConnection(target string, attrs, settings map[string]any, consumer []offer.Capability) *schema.FieldError {
	doc, err := documentOf(attrs)
	if err != nil {
		return &schema.FieldError{Code: diag.CodeInternal, Summary: err.Error(), Hint: "this is an rdk bug: report it"}
	}
	file, _ := attrs[documentField].(string)
	var ids, logins []string
	for _, c := range doc.Calls {
		if c.Auth.Check == openapi.AuthToken && !offer.Has(consumer, offer.TestLogin) {
			logins = append(logins, c.OperationID)
		} else {
			ids = append(ids, c.OperationID)
		}
	}
	slices.Sort(ids)
	may := "the calls that a role can make are " + strings.Join(ids, ", ")
	if offer.Has(consumer, offer.TestLogin) {
		may = "the calls are " + strings.Join(ids, ", ")
	}
	if len(ids) == 0 {
		may = "every call of this API takes a login token, so a role can make none"
	}
	calls := asked(settings)
	for i, id := range calls {
		if slices.Contains(logins, id) {
			return &schema.FieldError{Code: diag.CodeConnectionCallToken, Field: fmt.Sprintf("%s[%d]", callsSetting, i),
				Summary: fmt.Sprintf("is %q, which takes a login token, and what connects here signs with a role and has none", id),
				Hint:    may + "; for the same work, add a call to " + file + " with x-rdk-auth: iam and another function, which can share Go packages"}
		}
		if !slices.Contains(ids, id) {
			return &schema.FieldError{Code: diag.CodeConnectionCallUnknown, Field: fmt.Sprintf("%s[%d]", callsSetting, i),
				Summary: fmt.Sprintf("is %q, and no call in %s has that operationId", id, file),
				Hint:    may}
		}
	}
	where := Where(settings)
	if _, given := settings[whereSetting]; given && len(where) == 0 {
		return &schema.FieldError{Code: diag.CodeEmptyField, Field: whereSetting, Summary: "is empty", Hint: "give a variable its value, such as { type: email }, or remove it: without it a variable can have any value"}
	}
	if m := misfitOf(doc.Calls, calls, where); m != nil {
		return m.problem(file)
	}
	leave, stopped := accessTo(doc.Calls, calls, where)
	if stopped != nil && stopped.never {
		other := fmt.Sprintf("the call %q", stopped.other)
		if stopped.other == "" {
			other = "GET " + openapi.PublishedPath + ", which rdk adds"
		}
		return &schema.FieldError{Code: diag.CodeConnectionCallsOverlap, Field: whereSetting,
			Summary: fmt.Sprintf("leaves nothing of the call %q, as every request with these values goes to %s", stopped.call, other),
			Hint:    "a path with that text in it comes before one with a variable; name the other call instead if a role can make it, or give another value"}
	}
	if stopped != nil && stopped.other == stopped.call {
		return &schema.FieldError{Code: diag.CodeConnectionCallsOverlap, Field: whereSetting,
			Summary: fmt.Sprintf("would also allow the call %q with other values, as AWS compares paths by pattern, and denying those would block some requests that are asked for", stopped.call),
			Hint:    fmt.Sprintf("remove %q if any value is fine; or change the path in %s, so that no other variable is before this one", whereSetting, file)}
	}
	if stopped != nil {
		return &schema.FieldError{Code: diag.CodeConnectionCallsOverlap, Field: callsSetting,
			Summary: fmt.Sprintf("would also allow the call %q of %q, as AWS compares paths by pattern, and denying it would block some requests for %q", stopped.other, target, stopped.call),
			Hint:    fmt.Sprintf("name %q too, if it may make that call; or change one of the two paths in %s, so that they differ in a part that is not a variable", stopped.other, file)}
	}
	if n := leave.size(); n > perm.MaxInline {
		return &schema.FieldError{Code: diag.CodePermissionsTooLarge, Field: callsSetting,
			Summary: fmt.Sprintf("needs a policy of about %d characters, and IAM takes %d for all of a role's own policies together", n, perm.MaxInline),
			Hint:    "name fewer calls, or give a part of them to another function; one call that takes any method counts as seven"}
	}
	return nil
}

// problem says what is wrong with the setting.
func (m misfit) problem(file string) *schema.FieldError {
	field := whereSetting + "." + m.variable
	switch {
	case m.value:
		return &schema.FieldError{Code: diag.CodeFieldBadFormat, Field: field, Summary: "is not one plain part of a path", Hint: "use letters, digits and - . _ ~ only, and not only dots"}
	case m.login:
		return &schema.FieldError{Code: diag.CodeConnectionWhereVariable, Field: field,
			Summary: fmt.Sprintf("cannot limit the call %q, which takes a login token: AWS checks the token's scope, and not the path", m.call),
			Hint:    "remove " + whereSetting + ", or name only calls that a role signs"}
	case m.rest:
		return &schema.FieldError{Code: diag.CodeConnectionWhereVariable, Field: field,
			Summary: fmt.Sprintf("is for a variable that takes the rest of the path in the call %q, and only one that takes a single part can have a fixed value", m.call),
			Hint:    "remove it, or give the API a call with a path of its own for this, in " + file}
	}
	return &schema.FieldError{Code: diag.CodeConnectionWhereVariable, Field: field,
		Summary: fmt.Sprintf("is for a variable that the path of the call %q does not have, so that call would not be limited", m.call),
		Hint:    "correct the name to one in the paths in " + file + ", or name only calls that have it"}
}

// size is about how many characters the policy has, with the longest ARN of an API.
func (a access) size() int {
	n := 200 // what is around the resources
	for _, r := range slices.Concat(a.allow, a.deny) {
		n += len(`"arn:aws-us-gov:execute-api::123456789012:abcdefghij//",`) + naming.MaxRegionLength + len(stage) + len(r)
	}
	return n
}

// Effects is what a connection gives: the calls, a denial of what those would reach besides,
// and the API's address.
func (Kind) Effects(target string, attrs, settings map[string]any, _ []string, consumer []offer.Capability) ([]offer.Effect, error) {
	doc, err := documentOf(attrs)
	if err != nil {
		return nil, err
	}
	calls := asked(settings)
	logins := 0 // the calls that a token gives leave for, and no policy
	for _, c := range doc.Calls {
		if c.Auth.Check != openapi.AuthToken || !slices.Contains(calls, c.OperationID) {
			continue
		}
		if !offer.Has(consumer, offer.TestLogin) {
			return nil, fmt.Errorf("http-api: the call %q of %q takes a login token, which no role has", c.OperationID, target)
		}
		logins++
	}
	where := Where(settings)
	if _, given := settings[whereSetting]; given && len(where) == 0 {
		return nil, fmt.Errorf("http-api: %q of the connection to %q could not be read", whereSetting, target)
	}
	if m := misfitOf(doc.Calls, calls, where); m != nil {
		return nil, fmt.Errorf("http-api: the value of %q does not fit the calls %v of %q", m.variable, calls, target)
	}
	may, stopped := accessTo(doc.Calls, calls, where)
	if stopped != nil {
		return nil, fmt.Errorf("http-api: the calls %v of %q cannot be told from %q", calls, target, stopped.other)
	}
	if len(may.allow) == 0 && logins == 0 {
		return nil, fmt.Errorf("http-api: none of the calls %v is one of %q", calls, target)
	}
	statement := func(effect string, on []string) offer.Effect {
		var resources []offer.Value
		for _, r := range on {
			resources = append(resources, offer.RefTo(outputARN, "/"+stage+"/"+r))
		}
		return offer.Policy(effect, []string{"execute-api:Invoke"}, resources)
	}
	var effects []offer.Effect
	if len(may.allow) > 0 {
		effects = append(effects, statement("Allow", may.allow))
	}
	if len(may.deny) > 0 {
		effects = append(effects, statement("Deny", may.deny))
	}
	if offer.Has(consumer, offer.KeyValue) {
		effects = append(effects, offer.Pair(ValueURL, offer.RefTo(outputURL, ""), offer.AtMost(maxURL)))
	}
	return effects, nil
}

const (
	// stage is the name of the API's one stage, whose calls have no prefix in their address.
	stage = "$default"
	// maxURL is well over https://<10 characters>.execute-api.<region>.amazonaws.com.
	maxURL = 100
)

// Catalogue is the README's list of APIs.
func (Kind) Catalogue() (title, item, text string) {
	return "APIs", "API", "Each call goes to one function, and AWS lets in only a request that is signed by a role which may\n" +
		"make that call. A person's or another project's role needs a policy that says so, with the action\n" +
		"`execute-api:Invoke`. A function gets its own by a connection. A call for a login lets in a person\n" +
		"instead, with an access token of the user pool that has the scope. Only `GET /openapi.json` is open to\n" +
		"anyone: it answers with the API's document without its `x-` keys, which `rdk-managed/openapi/<API>.json`\n" +
		"has too. The log says for each request when, which call, the answer's status, how long it took, the role\n" +
		"and its session, or the ID of the person and of the app, and the address it came from. It has no path or\n" +
		"query as sent, and no token."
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
		if c.Auth.Check == openapi.AuthToken {
			value += ", for a login to " + c.Auth.Pool + " with the scope " + c.Auth.Scope
		}
		facts = append(facts, schema.Fact{Name: "Call", Value: value, Code: true})
	}
	return facts
}
