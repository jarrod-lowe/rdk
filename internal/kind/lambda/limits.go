package lambda

import (
	"embed"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda/lambdalimits"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/ownmod"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// limitsFS holds the source of the runtime for `limits:` (DD-37), shipped as lambdaruntime
// is, but only to projects that have a function with limits.
//
//go:embed lambdalimits/*.go lambdalimits/launch/*.go lambdalimits/launch/variables.txt
var limitsFS embed.FS

const (
	limitsDir = "lambdalimits"
	launchDir = "lambdalimits/launch"
	// rowsFile is the file of limitsDir that needs the client of DynamoDB. It is shipped only to
	// projects that have a value from the rows of a table.
	rowsFile = "rows.go"
	// queuesFile needs the client of SQS, and is only for a function that handles queues. The
	// queue kind asks for the module.
	queuesFile = "queues.go"
	// secretsFile needs the client of Secrets Manager, and is only for a function that connects to a
	// secret. That kind asks for the module.
	secretsFile = "secrets.go"
	secretKind  = "secret"
	// sendingFile needs the client of SQS, and is only for a function whose connection to a queue names schemas. The queue
	// kind asks for the module.
	sendingFile = "sending.go"
	queueKind   = "queue"
	// launcherOut is where the launcher's main lands. It is not in lambda/, as the build
	// program takes every directory there for a function.
	launcherOut = "launcher"
	// limitsPackage is the package of one function's limits, below its main. By it the build
	// program knows that the function has limits.
	limitsPackage = "limits"

	httpRequest  = "APIGatewayV2HTTPRequest"
	httpResponse = "APIGatewayV2HTTPResponse"
)

// limitGoRequires are the modules that the code for limits imports, besides goRequires.
var limitGoRequires = []string{
	"github.com/aws/aws-sdk-go-v2",
	"github.com/aws/aws-sdk-go-v2/service/sts",
	"github.com/aws/smithy-go",
	"go.opentelemetry.io/contrib/instrumentation/github.com/aws/aws-sdk-go-v2/otelaws",
}

// rowGoRequires are those that rowsFile imports, besides limitGoRequires.
var rowGoRequires = []string{"github.com/aws/aws-sdk-go-v2/service/dynamodb"}

// LimitGoRequires lists those modules at the versions in rdk's go.mod, as GoRequires does.
func (Kind) LimitGoRequires(rows bool) []emit.GoRequire {
	paths := limitGoRequires
	if rows {
		paths = slices.Concat(paths, rowGoRequires)
	}
	var out []emit.GoRequire
	for _, p := range paths {
		out = append(out, emit.GoRequire{Path: p, Version: ownmod.Version(p)})
	}
	return out
}

// LimitPolicies lets the function ask STS for limited credentials. The call names no resource,
// and can only narrow what the role may do already.
func (Kind) LimitPolicies() []offer.IdentityPolicy {
	return []offer.IdentityPolicy{{Effect: "Allow", Actions: []string{"sts:GetScopedCredentials"}, Resources: []offer.Value{offer.Literal("*")}}}
}

// listName is what it calls the list of a caller's ids for a value: Accounts for account.
func listName(value string) string { return schema.GoName(value) + "s" }

// sameRows says whether two values from rows are read by one query.
func sameRows(a, b *offer.LimitRows) bool {
	return a.In == b.In && a.Partition == b.Partition && a.Sort == b.Sort
}

// runtimeRows is where a caller's ids are, as the runtime has it. The generated code has the
// same: see limits.go.tmpl.
func runtimeRows(r *offer.LimitRows) lambdalimits.Rows {
	return lambdalimits.Rows{Table: r.Variable, PartitionKey: r.Table.PartitionKey, SortKey: r.Table.SortKey, Expiry: r.Table.Expiry,
		Partition: r.Partition, Values: runtimeValues(r.Values), Sort: r.Sort}
}

// runtimeValues is a limit's values as the runtime has them. The generated code makes the
// same calls: see limits.go.tmpl.
func runtimeValues(values []offer.LimitValue) []lambdalimits.Value {
	var out []lambdalimits.Value
	for _, v := range values {
		switch v.Source {
		case offer.FromToken:
			out = append(out, lambdalimits.JWTClaim(v.Name, v.Detail))
		case offer.FromCaller:
			out = append(out, lambdalimits.IAMRole(v.Name))
		case offer.FromInput:
			out = append(out, lambdalimits.InputField(v.Name, v.Detail))
		case offer.FromPath:
			out = append(out, lambdalimits.PathVariable(v.Name, v.Detail))
		case offer.FromRows:
			out = append(out, lambdalimits.RowID(v.Name))
		}
	}
	return out
}

// CheckLimits checks what the limits need of the function, and their policies by the rules of
// the runtime itself, so that what is wrong stops rdk apply and not the function.
func (Kind) CheckLimits(attrs map[string]any, limits []offer.Limit) []schema.FieldError {
	if len(limits) == 0 {
		return nil
	}
	out := slices.Concat(checkCallers(attrs, limits), checkNames(limits))
	for _, l := range limits {
		field := "limits." + l.Name
		for _, v := range l.Values {
			if v.Source != offer.FromRows {
				continue
			}
			if err := runtimeRows(v.Rows).Valid(); err != nil {
				out = append(out, schema.FieldError{Code: diag.CodeLimitValueUnsafe, Field: field + ".values." + v.Name,
					Summary: fmt.Sprintf("the rows of %q could be another caller's, or cannot be read: %v", field+".values."+v.Name, err),
					Hint:    "put a character such as # on both sides of ${...}, that is not a letter, a digit or a wildcard"})
			}
		}
		if l.Policy != "" {
			out = append(out, checkPolicy(field+".allow", l)...)
		}
	}

	own, _ := attrs["variables"].(map[string]any)
	list, err := limitsFS.ReadFile(path.Join(launchDir, "variables.txt"))
	if err != nil {
		panic("lambda: the launcher's list of variables: " + err.Error()) // unreachable: it is embedded
	}
	removed := append(strings.Fields(string(list)), "AWS_EC2_METADATA_DISABLED")
	for _, name := range slices.Sorted(maps.Keys(own)) {
		if slices.Contains(removed, name) {
			out = append(out, schema.FieldError{Code: diag.CodeLimitVariableRemoved, Field: "variables." + name,
				Summary: fmt.Sprintf("a function with limits cannot have the variable %q: AWS's libraries get credentials by it, so rdk takes it out before the function starts", name),
				Hint:    "remove or rename the variable"})
		}
	}
	return out
}

// checkNames checks that each limit, and each list of ids, has a name of its own in Go.
func checkNames(limits []offer.Limit) []schema.FieldError {
	var out []schema.FieldError
	limitOf := map[string]string{}
	for _, l := range limits {
		if first, clash := limitOf[schema.GoName(l.Name)]; clash {
			out = append(out, schema.FieldError{Code: diag.CodeLimitNameClash, Field: "limits." + l.Name,
				Summary: fmt.Sprintf("the limits %q and %q would both be %s in Go", first, l.Name, schema.GoName(l.Name)), Hint: "rename one of them"})
		} else {
			limitOf[schema.GoName(l.Name)] = l.Name
		}
	}
	type list struct {
		field string
		value offer.LimitValue
	}
	lists := map[string]list{}
	for _, l := range limits {
		for _, v := range l.Values {
			if v.Source != offer.FromRows {
				continue
			}
			name, field := listName(v.Name), "limits."+l.Name+".values."+v.Name
			if limit, clash := limitOf[name]; clash {
				out = append(out, schema.FieldError{Code: diag.CodeLimitNameClash, Field: field,
					Summary: fmt.Sprintf("the list of %q and the limit %q would both be %s in Go", field, limit, name), Hint: "rename one of them"})
			}
			first, clash := lists[name]
			if !clash {
				lists[name] = list{field, v}
			} else if first.value.Name != v.Name || !sameRows(first.value.Rows, v.Rows) {
				out = append(out, schema.FieldError{Code: diag.CodeLimitNameClash, Field: field,
					Summary: fmt.Sprintf("the lists of %q and %q would both be %s in Go, and they are not the same", first.field, field, name),
					Hint:    "rename one of the values, or give both the same name, in, partition and sort"})
			}
		}
	}
	return out
}

// callerValue is a value that says who the caller is, and the field with its source.
type callerValue struct {
	offer.LimitValue
	field string
}

// callerValues are those of a limit, with the ones by which the caller's rows are found.
func callerValues(l offer.Limit) []callerValue {
	var out []callerValue
	for _, v := range l.Values {
		at := "limits." + l.Name + ".values." + v.Name
		if v.Source != offer.FromRows {
			out = append(out, callerValue{v, at + ".from"})
			continue
		}
		for _, r := range v.Rows.Values {
			out = append(out, callerValue{r, at + ".partition"})
		}
	}
	return out
}

// checkCallers checks that the function's input can have the values, and that they are all of
// one kind of caller.
func checkCallers(attrs map[string]any, limits []offer.Limit) []schema.FieldError {
	input, _ := attrs["input"].(schema.TypeRef)
	if input == (schema.TypeRef{}) {
		return nil // rdk apply reports it
	}
	if len(messagesOf(callersOf(attrs))) > 0 {
		return nil // a value can be from a message, and rdk apply reports any other
	}
	var out []schema.FieldError
	called := len(callersOf(attrs)) > 0
	var first offer.LimitSource // of an HTTP caller
	for _, l := range limits {
		for _, v := range callerValues(l) {
			field := v.field
			if v.Source == offer.FromInput {
				if input.AWS == "" {
					continue
				}
				hint := "use an input type of your own, whose fields the function's caller vouches for"
				switch input.AWS {
				case ListenRequest:
					hint = "whoever asks to listen chooses what is in the request, but for the login token: use token.<claim>, as in token.sub, or rows"
				case httpRequest:
					hint = "whoever sends a request chooses what is in it: use caller.role, or token.<claim> if a token is checked before the function gets the request"
				}
				out = append(out, schema.FieldError{Code: diag.CodeLimitInputMismatch, Field: field,
					Summary: fmt.Sprintf("%q cannot be %q, as the function's input is AWS's %s", field, v.From(), input.AWS), Hint: hint})
				continue
			}
			if v.Source == offer.FromPath && !called {
				out = append(out, schema.FieldError{Code: diag.CodeLimitInputMismatch, Field: field,
					Summary: fmt.Sprintf("%q is %q, and no http-api of the project calls the function: rdk cannot tell what its paths are, or that roles sign its calls", field, v.From()),
					Hint:    "name the function in the OpenAPI document of an http-api, for calls with x-rdk-auth: iam; or take the value from somewhere else"})
				continue
			}
			if input.AWS == ListenRequest {
				continue // there is a token, and rdk apply reports any other source
			}
			if input.AWS != httpRequest {
				out = append(out, schema.FieldError{Code: diag.CodeLimitInputMismatch, Field: field,
					Summary: fmt.Sprintf("%q is %q, which only an HTTP API can say, and the function's input is not { aws: %s }", field, v.From(), httpRequest),
					Hint:    "use that input, or a value from input.<field>"})
				continue
			}
			who := v.Source
			if who == offer.FromPath {
				who = offer.FromCaller // only roles can give one
			}
			if first == "" {
				first = who
			}
			if who != first {
				out = append(out, schema.FieldError{Code: diag.CodeLimitCallersMixed, Field: field,
					Summary: fmt.Sprintf("%q is %q, and another value is from %s: a function has one kind of caller", field, v.From(), first),
					Hint:    "define two functions, one for each kind of caller, that share code"})
			}
		}
	}
	return out
}

// checkPolicy checks one limit's policy, and that no caller's can be too long.
func checkPolicy(field string, l offer.Limit) []schema.FieldError {
	lengths := map[string]int{}
	var unknown []string
	for _, name := range slices.Sorted(maps.Keys(l.Variables)) {
		n, known := l.Variables[name].Max()
		if !known {
			unknown = append(unknown, name)
			n, _ = l.Variables[name].Min()
		}
		lengths[name] = n
	}
	n, err := lambdalimits.Limit{Name: l.Name, Policy: l.Policy, Values: runtimeValues(l.Values)}.Longest(lengths)
	switch {
	case err != nil:
		return []schema.FieldError{{Code: diag.CodeLimitValueUnsafe, Field: field,
			Summary: fmt.Sprintf("the policy of %q could let one caller reach what is another's, or cannot be used: %v", field, err),
			Hint:    "put a character such as / on both sides of ${...}, that is not a letter, a digit or a wildcard"}}
	case n > lambdalimits.MaxPolicy:
		return []schema.FieldError{{Code: diag.CodeLimitPolicyTooLarge, Field: field,
			Summary: fmt.Sprintf("the policy of %q could be %d characters for a caller with long values, and AWS takes %d", field, n, lambdalimits.MaxPolicy),
			Hint:    "make two limits of it, or use each value in fewer places"}}
	case len(unknown) > 0:
		return []schema.FieldError{{Code: diag.CodeLimitPolicyUnchecked, Field: field,
			Summary: fmt.Sprintf("the policy of %q cannot be checked against AWS's limit of %d characters, because the longest value is unknown for: %s", field, lambdalimits.MaxPolicy, strings.Join(unknown, ", ")),
			Hint:    "nothing to do unless the function's credentials are refused for size; then make two limits of it"}}
	}
	return nil
}

// limitData is one limit for the templates.
type limitData struct {
	offer.Limit
	GoName string
}

// ByRow says that the limit takes one of the caller's ids.
func (l limitData) ByRow() bool { return offer.HasRows(l.Values) }

// FromPath are the values that are variables of the call's path.
func (l limitData) FromPath() []offer.LimitValue {
	return slices.DeleteFunc(slices.Clone(l.Values), func(v offer.LimitValue) bool { return v.Source != offer.FromPath })
}

// RowsName is the rowsData with the ids of such a limit, by its GoName.
func (l limitData) RowsName(all []rowsData) string {
	for _, v := range l.Values {
		if v.Source != offer.FromRows {
			continue
		}
		for _, r := range all {
			if sameRows(r.LimitRows, v.Rows) {
				return r.GoName
			}
		}
	}
	return ""
}

// rowsData is one query for a caller's ids. Several limits can use one, and so can values with
// different names.
type rowsData struct {
	*offer.LimitRows
	GoName string // the first of Lists
	Lists  []listData
}

// listData is a method that lists a caller's ids.
type listData struct{ GoName, Value string }

// rowsOf are the queries of the limits.
func rowsOf(limits []offer.Limit) []rowsData {
	var out []rowsData
	for _, l := range limits {
		for _, v := range l.Values {
			if v.Source != offer.FromRows {
				continue
			}
			list := listData{listName(v.Name), v.Name}
			i := slices.IndexFunc(out, func(r rowsData) bool { return sameRows(r.LimitRows, v.Rows) })
			if i < 0 {
				out = append(out, rowsData{v.Rows, list.GoName, []listData{list}})
			} else if !slices.Contains(out[i].Lists, list) {
				out[i].Lists = append(out[i].Lists, list)
			}
		}
	}
	return out
}

// Comment is the limit in one line, as a line end would end the comment.
func (l limitData) Comment() string { return strings.Join(strings.Fields(l.Description), " ") }

// PolicyText is the policy as Go source.
func (l limitData) PolicyText() string {
	if strconv.CanBackquote(l.Policy) {
		return "`" + l.Policy + "`"
	}
	return strconv.Quote(l.Policy)
}

// limitedData is what the templates of a function with limits are given.
type limitedData struct {
	codeData
	Limits []limitData
	Rows   []rowsData
	// HTTP says that the function answers an HTTP API, so that a refused caller gets a 403.
	HTTP bool
	// Messages are the types that the function's callers hand it one at a time, if they do, and
	// Inputs what the limits take the caller's values from: those, or else the input.
	Messages []schema.TypeRef
	Inputs   []string
	// Methods is what the Handler of a function that other definitions call has a method for
	// each of, such as queues.
	Methods string
}

// messagesOf is each type of message once, in the order of the callers.
func messagesOf(callers []schema.Caller) []schema.TypeRef {
	var out []schema.TypeRef
	for _, c := range callers {
		if !c.Message.IsZero() && !slices.Contains(out, c.Message) {
			out = append(out, c.Message)
		}
	}
	return out
}

// generateLimits emits what is there only for a function with limits, instead of the usual
// main and handler. events is the import for AWS's types, quoted, or "" if the function has none.
func generateLimits(d codeData, input, output schema.TypeRef, events string, ctx emit.Context, out emit.Emitter) error {
	rows := rowsOf(ctx.Limits)
	var except []string
	if len(rows) == 0 {
		except = append(except, rowsFile)
	}
	if len(messagesOf(ctx.Callers)) == 0 {
		except = append(except, queuesFile)
	}
	if !slices.ContainsFunc(ctx.Connected, func(c emit.Connected) bool { return c.Kind == secretKind }) {
		except = append(except, secretsFile)
	}
	if !slices.ContainsFunc(ctx.Connected, func(c emit.Connected) bool {
		named, _ := c.Settings[schema.SchemasField].([]string)
		return c.Kind == queueKind && len(named) > 0
	}) {
		except = append(except, sendingFile)
	}
	for _, dir := range []string{limitsDir, launchDir} {
		if err := emitSource(out, limitsFS, dir, dir, except...); err != nil {
			return err
		}
	}
	managed := func(dir ...string) string {
		return strconv.Quote(path.Join(append([]string{d.ModulePath, "rdk-managed"}, dir...)...))
	}
	launcher := codeData{Imports: []string{managed(launchDir)}}
	if err := emitGo(out.Shared, path.Join(launcherOut, "main.go"), "launcher.go.tmpl", launcher); err != nil {
		return err
	}

	data := limitedData{codeData: d, Rows: rows, HTTP: output.AWS == httpResponse}
	for _, l := range ctx.Limits {
		data.Limits = append(data.Limits, limitData{l, schema.GoName(l.Name)})
	}
	dir := path.Join("lambda", d.Name)
	own := managed(dir, limitsPackage)
	handler := handlerAlias + " " + strconv.Quote(path.Join(d.ModulePath, "handlers", d.Name))
	inputImports := []string{handler}
	data.Inputs = []string{d.In.Qualified}
	if data.Messages = messagesOf(ctx.Callers); len(data.Messages) > 0 {
		data.Inputs = nil
		for _, m := range data.Messages {
			data.Inputs = append(data.Inputs, m.Go(handlerAlias))
		}
		ofSchema := func(m schema.TypeRef) bool { return m.Schema != "" }
		if slices.ContainsFunc(data.Messages, ofSchema) {
			inputImports = append(inputImports, schemasImport(ctx))
		}
		if !slices.ContainsFunc(data.Messages, func(m schema.TypeRef) bool { return !ofSchema(m) }) {
			inputImports = inputImports[1:]
		}
	} else if input.AWS != "" {
		inputImports = []string{events}
	} else if input.Schema != "" {
		inputImports = []string{schemasImport(ctx)}
	}
	var ofBoth string // the import of the schemas if the input or the output is one
	if d.In.Schema || d.Out.Schema {
		ofBoth = schemasImport(ctx)
	}
	type file struct {
		emit       func(string, []byte) error
		path, tmpl string
		imports    []string
	}
	files := []file{
		{out.Managed, path.Join(dir, "main_test.go"), "limited_main_test.go.tmpl", append([]string{own}, inputImports...)},
		{out.Managed, path.Join(dir, limitsPackage, "limits.go"), "limits.go.tmpl", []string{managed(limitsDir)}},
	}
	mainImports := []string{managed(runtimeDir), managed(limitsDir), own, handler, events, ofBoth}
	if len(ctx.Callers) > 0 {
		called := data
		called.Methods = methodsFor(ctx.Callers)
		if len(data.Messages) > 0 { // the readers are the calling kind's
			mainImports = slices.DeleteFunc(mainImports, func(i string) bool { return i == own })
		}
		called.Imports = sorted(append(mainImports, callerImport(ctx)))
		if err := generateCalled(called, out); err != nil {
			return err
		}
	} else {
		files = append(files,
			file{out.Managed, path.Join(dir, "main.go"), "limited_main.go.tmpl", mainImports},
			file{out.Seed, path.Join("handlers", d.Name, "handler.go"), "limited_handler.go.tmpl", []string{own, events, ofBoth}})
	}
	for _, f := range files {
		data.Imports = sorted(slices.DeleteFunc(f.imports, func(i string) bool { return i == "" }))
		if err := emitGo(f.emit, f.path, f.tmpl, data); err != nil {
			return err
		}
	}
	return nil
}
