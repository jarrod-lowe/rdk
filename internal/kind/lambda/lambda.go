// Package lambda is the lambda resource kind: a Go function on the
// provided.al2023 arm64 runtime, with its role, log group and tracing. It owns
// its schema, its Terraform module (embedded below) and its
// definition->module-input mapping. Generating the Go code is a later step.
package lambda

import (
	"cmp"
	"embed"
	"fmt"
	"go/token"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jarrod-lowe/rdk/internal/codecheck"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/alarm"
	"github.com/jarrod-lowe/rdk/internal/kind/environment"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

const (
	defaultMemoryMB       = 128
	defaultTimeoutSeconds = 10
	defaultErrors         = 1

	// VersionsKept is how many versions of each function the pipeline leaves after a deployment (DD-83). The live
	// one is among them, so with fewer than 2 there would be none to go back to.
	VersionsKept        = "versions_kept"
	defaultVersionsKept = 10
	leastVersionsKept   = 2
)

// Kind is the lambda resource kind.
type Kind struct {
	module fs.FS
}

// New returns the lambda kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: sub}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return Name }

// CodeChecks lists the checks for the Go code that a function brings.
func (Kind) CodeChecks() []codecheck.Name {
	return []codecheck.Name{codecheck.GoTest, codecheck.GoLint, codecheck.GoVuln}
}

// Policies lists the kinds of policy that a function accepts.
func (Kind) Policies() []string { return []string{"policy/lambda"} }

func intp(n int) *int { return &n }

// Schema returns the lambda kind's field metadata.
func (Kind) Schema() schema.Kind {
	choices := AWSTypeNames()
	return schema.Kind{
		Name:        Name,
		Description: "A Go Lambda function (arm64, provided.al2023) with its IAM role, log group and tracing. It may declare `connections:` to other resources (a map of target name to a list of settings, each as that target offers); the target decides what access the Lambda gets and which names it receives as environment variables. It may also declare `limits:`, which give its code credentials that can do only what one invocation may, by who the caller is or by what the path of a role's call names, such as reach one folder of a bucket; it then has no others.",
		Validate:    validate,
		Moved:       policy.MovedLogDays,
		Data:        schema.HandlesData,
		ForAll: []schema.Field{
			{Name: VersionsKept, Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: intp(leastVersionsKept), RdkDefault: defaultVersionsKept,
				Description: fmt.Sprintf("How many versions of each function are kept: the newest, with the live one among them. The pipeline deletes the older ones after each deployment. The default is %d.", defaultVersionsKept),
				Example:     "10"},
		},
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the physical function, role and log group names from it, and it is the Terraform module label always.",
				Example:     "thumbnailer"},
			{Name: "description", Type: schema.StringType, Required: true, MaxLen: 256,
				Description: "What this function does, at most 256 characters (Lambda's limit); feeds generated documentation.",
				Example:     "Makes thumbnails of uploaded images"},
			schema.DataClassificationField(),
			{Name: "input", Type: schema.TypeRefType, Choices: choices, OrSchema: true,
				Description: "The Go type the handler receives: { aws: <Name> } for a known AWS type, { type: <Name> } for one of your own, which rdk seeds once, or { schema: <name> } for one of the project's schemas. A function that answers an http-api, handles a queue, is started by a schedule, does steps of a stepfunction or decides who may listen to live-updates has neither this nor output, as those say what it gets; any other has to have both.",
				Example:     "{ type: ResizeRequest }"},
			{Name: "output", Type: schema.TypeRefType, Choices: choices, OrSchema: true,
				Description: "The Go type the handler returns: { aws: <Name> } for a known AWS type, { type: <Name> } for one of your own, which rdk seeds once, or { schema: <name> } for one of the project's schemas. As for input, a function that answers an http-api, handles a queue, is started by a schedule, does steps of a stepfunction or decides who may listen to live-updates has none.",
				Example:     "{ aws: APIGatewayV2HTTPResponse }"},
			{Name: "size_policy", Type: schema.IdentifierType,
				Description: "How much memory the function gets, by a name that a policy of yours defines. The policy can give each type of environment its own number, where memory_mb is the same everywhere. A function has one or the other.",
				Example:     "large"},
			{Name: "memory_mb", Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: intp(128), Max: intp(10240), Sized: true, RdkDefault: defaultMemoryMB,
				Description: fmt.Sprintf("Memory in MB, which also scales CPU. The default is a policy's, or %d.", defaultMemoryMB),
				Example:     "256"},
			{Name: "timeout_seconds", Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: intp(1), Max: intp(900), RdkDefault: defaultTimeoutSeconds,
				Description: fmt.Sprintf("Longest a single invocation may run, in seconds. The default is a policy's, or %d.", defaultTimeoutSeconds),
				Example:     "30"},
			alarm.PolicyField("the function", fmt.Sprintf("%d run that crashes, runs out of time or returns an error to AWS, in 5 minutes", defaultErrors),
				alarm.Count("errors", defaultErrors, "failed runs in 5 minutes")),
			{Name: "variables", Type: schema.MapType, LessSafe: schema.NoneLessSafe,
				Description: "Environment variables of the function's own, by the names that it reads them by. Each is one value for every environment, or a mapping by type of environment: dev, stage, prod, or default for each type that is not listed. Not for secrets: the values are in this repository and in Terraform's state, and whoever can view the function in AWS sees them.",
				Example:     "{ PAGE_SIZE: { default: 50, prod: 200 }, LOG_BODIES: false }", ByType: true,
				KeyPattern: envKeyPattern.String(), KeyPatternHint: "a letter, and then one or more letters, digits or underscores",
				Item: &schema.Field{Type: schema.ScalarType,
					Description: "A string, a whole number, or true or false. The function gets it as text. Quote a number that starts with 0, or that has a fraction.",
					Example:     "50, or { default: 50, prod: 200 }"}},
		},
	}
}

// CreatesRoles marks the module as one that creates an IAM role: the execution
// role.
func (Kind) CreatesRoles() {}

// NameInputs lists the inputs NameNeeds fills.
func (Kind) NameInputs() []string {
	return []string{"errors_alarm_name", "log_group_name", "name", "role_name"}
}

// MakesAlarms: every function has one, for what AWS counts as an error.
func (Kind) MakesAlarms(map[string]any) bool { return true }

// ShownOnDashboard marks the module as one that says what the dashboard shows of a function.
func (Kind) ShownOnDashboard() {}

// NameNeeds is the function, its execution role, its log group and its alarm, in that
// order. The function and role are Flat names of at most 64 characters (AWS's
// limit for both); the log group is a path of at most 512. None is global.
func (Kind) NameNeeds(_ map[string]any, env naming.Environment) ([]naming.Need, error) {
	fn, err := naming.AWS("lambda-function", env.Account, env.Region)
	if err != nil {
		return nil, err
	}
	role, err := naming.AWS("iam-role", env.Account)
	if err != nil {
		return nil, err
	}
	logs, err := naming.AWS("log-group", env.Account, env.Region)
	if err != nil {
		return nil, err
	}
	errors, err := alarm.Need(env, "errors_alarm_name", "alarm for errors", "errors")
	if err != nil {
		return nil, err
	}
	return []naming.Need{
		{Input: "name", Label: "function", Namespace: fn, Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 64}},
		{Input: "role_name", Label: "execution role", Namespace: role, Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 64}},
		{Input: "log_group_name", Label: "log group", Namespace: logs, Shape: naming.NameShape{Style: naming.Path, MinLength: 1, MaxLength: 512}},
		errors,
	}, nil
}

// namePattern is what a lambda name may be. The name is also the function and
// IAM role name (both capped at 64), a Go package and the handlers/<name>/
// directory; 32 characters leave room for naming-policy prefixes (DD-7). It
// is the global resource-name rule (parse applies that first) with the length
// cap, so the two cannot disagree about a trailing dash.
var namePattern = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,30}[a-z0-9])?$`)

// reservedIdents are the identifiers the seeded handler.go declares; a user
// type of the same name would redeclare them in the same package.
var reservedIdents = map[string]bool{"Handler": true, "New": true}

// validate is the kind's schema.Kind.Validate hook, so parse stays
// kind-agnostic. It runs after field validation, so input and output are known
// to be TypeRefs and name is a string.
func validate(attrs map[string]any) *schema.FieldError {
	if fe := validateName(attrs); fe != nil {
		return fe
	}
	if fe := validateVariables(attrs); fe != nil {
		return fe
	}
	return validateTypes(attrs)
}

// rdkEnvPrefix starts the names of rdk's own variables, such as RDK_ENVIRONMENT in the
// module.
const rdkEnvPrefix = "RDK_"

// The variables that every function gets (DD-38). The module sets them by these names.
const (
	environmentVariable     = rdkEnvPrefix + "ENVIRONMENT"
	environmentTypeVariable = rdkEnvPrefix + "ENVIRONMENT_TYPE"
	lowestLevelVariable     = rdkEnvPrefix + "LOWEST_LEVEL"  // debug, info, warn or error (DD-90)
	recordTracesVariable    = rdkEnvPrefix + "RECORD_TRACES" // true or false
)

// validateVariables refuses the names of `variables` that the function cannot have. Their
// grammar is the field's KeyPattern. The case counts, as it does to Lambda: aws_region is
// an ordinary name.
func validateVariables(attrs map[string]any) *schema.FieldError {
	own, _ := attrs["variables"].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(own)) {
		why := ""
		if err := reservedByLambda(name); err != nil {
			why = err.Error()
		} else if strings.HasPrefix(name, rdkEnvPrefix) {
			why = fmt.Sprintf("%q is reserved by rdk (reserved %s* prefix)", name, rdkEnvPrefix)
		}
		if why != "" {
			return &schema.FieldError{
				Code:    diag.CodeReservedName,
				Field:   "variables." + name,
				Summary: "the function cannot have this variable: " + why,
				Hint:    "rename it, here and in the function's code",
			}
		}
	}
	return nil
}

func validateName(attrs map[string]any) *schema.FieldError {
	name, _ := attrs["name"].(string)
	// Dashes are dropped for the keyword test because the Go package name is
	// derived from the name that way (ran-ge would become package range).
	pkg := strings.ReplaceAll(name, "-", "")
	if namePattern.MatchString(name) && !token.IsKeyword(pkg) && pkg != "main" {
		return nil
	}
	return &schema.FieldError{
		Code:    diag.CodeBadLambdaName,
		Field:   "name",
		Summary: fmt.Sprintf("lambda name %q must be 1 to 32 lowercase letters, digits or dashes, starting with a letter, and not a Go keyword or main once dashes are removed", name),
		Hint:    "the name is the function and IAM role name, the Go package and the handlers/<name>/ directory; 32 characters leave room for naming-policy prefixes; e.g. thumbnailer or resize-images",
	}
}

// validateTypes rejects user types that would break the seeded code: one that
// is not an ASCII exported identifier (seed file names and the generated
// import must stay portable), one named like an identifier handler.go already
// declares, and an input and output that are different types sharing a seed
// file (<snake>_type.go).
func validateTypes(attrs map[string]any) *schema.FieldError {
	in, _ := attrs["input"].(schema.TypeRef)
	out, _ := attrs["output"].(schema.TypeRef)
	for _, f := range []struct {
		field string
		ref   schema.TypeRef
	}{{"input", in}, {"output", out}} {
		t := f.ref.Type
		if t == "" {
			continue
		}
		if fe := CheckOwnType(f.field, t); fe != nil {
			return fe
		}
	}
	if in.Type != "" && out.Type != "" && in.Type != out.Type && SnakeCase(in.Type) == SnakeCase(out.Type) {
		return &schema.FieldError{
			Code:    diag.CodeBadTypeRef,
			Field:   "output",
			Summary: fmt.Sprintf("input type %q and output type %q would both be seeded into %s", in.Type, out.Type, TypeFileName(in.Type)),
			Hint:    "rename one of them so the two differ in more than capitalisation",
		}
	}
	return nil
}

// SchemasNamed is the schemas of the input and the output. It implements kind.SchemaNamer.
func (Kind) SchemasNamed(attrs map[string]any) []schema.SchemaUse {
	var out []schema.SchemaUse
	for _, field := range []string{"input", "output"} {
		if ref, _ := attrs[field].(schema.TypeRef); ref.Schema != "" {
			out = append(out, schema.SchemaUse{Name: ref.Schema, Field: field, Back: field == "output"})
		}
	}
	return out
}

// SchemasNotNamed is the input and the output that are Go types of the function's own. What calls the function from elsewhere
// in the project gives it types, and is the one to name a schema.
func (Kind) SchemasNotNamed(attrs map[string]any) []schema.SchemaUse {
	var out []schema.SchemaUse
	for _, field := range []string{"input", "output"} {
		if ref, _ := attrs[field].(schema.TypeRef); ref.Type != "" {
			out = append(out, schema.SchemaUse{Type: ref.Type, Field: field, Back: field == "output"})
		}
	}
	return out
}

// CheckOwnType rejects a type of the user's that a field names, if its file would not be
// portable or the seeded handler.go already has the name.
func CheckOwnType(field, name string) *schema.FieldError {
	if !isASCII(name) {
		return &schema.FieldError{
			Code:    diag.CodeBadTypeRef,
			Field:   field,
			Summary: fmt.Sprintf("field %q names type %q, which is not plain ASCII", field, name),
			Hint:    "rename the type using only ASCII letters and digits, e.g. ResizeRequest",
		}
	}
	if reservedIdents[name] {
		return &schema.FieldError{
			Code:    diag.CodeBadTypeRef,
			Field:   field,
			Summary: fmt.Sprintf("field %q names type %q, which the seeded handler.go already declares", field, name),
			Hint:    "rename the type, e.g. ResizeRequest; Handler and New are reserved",
		}
	}
	return nil
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// TypeFileName is the seed file for a user type. The _type suffix keeps Go's
// filename build rules (_test, _<GOOS>, _<GOARCH>) from matching it, so
// MainTest becomes main_test_type.go, never a test file.
func TypeFileName(typeName string) string { return SnakeCase(typeName) + "_type.go" }

// SnakeCase turns an exported Go identifier into the snake-case file name
// rdk seeds its type under: ResizeRequest -> resize_request, HTTPRequest ->
// http_request, S3Object -> s3_object. A word boundary is a lower-case letter
// or digit followed by a capital, or the last capital of an acronym followed
// by a lower-case letter.
func SnakeCase(name string) string {
	rs := []rune(name)
	var b strings.Builder
	for i, r := range rs {
		if unicode.IsUpper(r) && i > 0 {
			prev := rs[i-1]
			nextLower := i+1 < len(rs) && unicode.IsLower(rs[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
				b.WriteByte('_')
			}
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// ModuleCall maps definition attrs to module inputs, applying the defaults for
// the optional fields. input and output are deliberately absent: they matter
// only to code generation. zip_path is an rdk-emitted Terraform expression
// (DD-12 forbids them in user strings, not in rdk's own output); the build
// step writes the zip there, two levels up from the generated terraform/
// directory. path.module, not path.root, so it still points at the same place
// when that directory is itself used as a child module. The environment is the root's
// own variable. An item of variables must be one value: what differs between environments
// is a reference by now (schema.Field.ByType). It returns a fresh map.
func (Kind) ModuleCall(attrs map[string]any) (map[string]any, error) {
	// The logical name, not the physical one: the zip is written by the build
	// step, which knows nothing of environments.
	name, _ := attrs["name"].(string)
	inputs := map[string]any{
		"description":     attrs["description"],
		"memory_mb":       defaultMemoryMB,
		"timeout_seconds": defaultTimeoutSeconds,
		"environment":     "${var.environment}",
		"zip_path":        "${path.module}/../../.rdk/build/" + name + ".zip",
	}
	if v, ok := attrs["memory_mb"]; ok {
		inputs["memory_mb"] = v
	}
	if v, ok := attrs["timeout_seconds"]; ok {
		inputs["timeout_seconds"] = v
	}
	if own, _ := attrs["variables"].(map[string]any); len(own) > 0 {
		values := make(map[string]string, len(own))
		for name, v := range own {
			if _, byType := v.(schema.ByType); byType {
				return nil, fmt.Errorf("internal error: the variable %q still has a value for each type of environment", name)
			}
			values[name] = fmt.Sprint(v) // a string, an int or a bool: see schema.ScalarType
		}
		inputs["variables"] = values
	}
	told := map[string]any{}
	for _, c := range callersOf(attrs) {
		if c.Tells != "" {
			told[c.Name] = "${module." + c.Name + "." + c.Tells + "}"
		}
	}
	if len(told) > 0 {
		inputs["callers"] = told
	}
	return inputs, nil
}

// callersOf is the definitions that call the function (schema.CalledBy).
func callersOf(attrs map[string]any) []schema.Caller {
	callers, _ := attrs[schema.CalledBy].([]schema.Caller)
	return callers
}

// Capabilities lists what a Lambda can receive from a connection: policies on
// its role, and short key-value data (delivered as environment variables).
func (Kind) Capabilities() []offer.Capability {
	return []offer.Capability{offer.Principal, offer.KeyValue, offer.Secret}
}

// CheckLinks refuses two secrets whose functions in Go would have one name.
func (Kind) CheckLinks(links []emit.Connected) *schema.FieldError {
	first := map[string]string{}
	for _, l := range links {
		if l.Kind != secretKind {
			continue
		}
		name := schema.GoName(l.Target)
		if other, clash := first[name]; clash {
			return &schema.FieldError{Code: diag.CodeSecretNameClash, Field: "connections." + l.Target,
				Summary: fmt.Sprintf("the secrets %q and %q would both be secrets.%s in Go", other, l.Target, name),
				Hint:    "rename one of the two, so that they differ in more than dashes, before it has a value: a new name is a new secret"}
		}
		first[name] = l.Target
	}
	return nil
}

// maxEnvironmentBytes is Lambda's limit on all environment variables
// together (keys plus values).
const maxEnvironmentBytes = 4096

// place is one environment that the function will be in, with all its variables there.
type place struct {
	name  string // empty if there are no environments yet
	typ   string
	pairs []offer.RenderedPair
}

// placesOf is every environment, each with the function's own variables and rdk's there.
// While there are none it is one of each type, whose name can have any length that a name
// may have, so that the first environment is not the first to fail.
func placesOf(attrs map[string]any, envs []naming.Environment) []place {
	var out []place
	told := 0 // what the function's callers tell it, at the least
	for _, c := range callersOf(attrs) {
		told += c.TellsBytes
	}
	add := func(name, typ string, length offer.Length) {
		pairs := append(ownEnvironment(attrs, typ),
			offer.RenderedPair{Key: environmentVariable, Value: name, ValueLength: length, Source: rdkVariables},
			offer.RenderedPair{Key: environmentTypeVariable, Value: typ, ValueLength: offer.Exactly(len(typ)), Source: rdkVariables},
			// Policies say which, so these are the longest that they can be.
			offer.RenderedPair{Key: lowestLevelVariable, ValueLength: offer.Exactly(len("debug")), Source: rdkVariables},
			offer.RenderedPair{Key: recordTracesVariable, ValueLength: offer.Exactly(len("false")), Source: rdkVariables})
		if told > 0 {
			pairs = append(pairs, offer.RenderedPair{Key: schema.CallersVariable, ValueLength: offer.AtLeast(told), Source: rdkVariables})
		}
		out = append(out, place{name, typ, pairs})
	}
	for _, e := range envs {
		add(e.Name, e.Type, offer.Exactly(len(e.Name)))
	}
	if len(envs) == 0 {
		for _, typ := range []string{naming.TypeDev, naming.TypeStage, naming.TypeProd} {
			add("", typ, offer.Between(1, environment.MaxNameLen))
		}
	}
	return out
}

// inPlaces says where, in words that follow a sentence: " in the environments dev and prod".
func inPlaces(places []place) string {
	var names []string
	what := " in the environment"
	for _, p := range places {
		if p.name == "" {
			what = " in an environment of the type"
			names = append(names, p.typ)
		} else {
			names = append(names, p.name)
		}
	}
	last := len(names) - 1
	if last == 0 {
		return what + " " + names[0]
	}
	if places[0].name == "" {
		return what + " " + strings.Join(names[:last], ", ") + " or " + names[last]
	}
	return what + "s " + strings.Join(names[:last], ", ") + " and " + names[last]
}

// CheckReceived checks that no connection delivers a variable that the definition sets
// itself, and Lambda's whole environment against its 4 KB quota, in each of envs.
//
// The environment is the variables the definition itself sets (ownEnvironment), the four
// that rdk always gives, and the key-value pairs connections deliver, so all draw on one quota.
// Lambda documents the limit as the total size of all environment variables
// and does not say whether the "=" between name and value counts; we count
// name bytes plus value bytes, the documented reading, with no separator.
func (Kind) CheckReceived(attrs map[string]any, effects []offer.Rendered, envs []naming.Environment) []schema.FieldError {
	own, _ := attrs["variables"].(map[string]any)
	vary := slices.ContainsFunc(slices.Collect(maps.Values(own)), func(v any) bool { _, byType := v.(schema.ByType); return byType })
	reported := map[string]bool{}
	field, hint := "variables", "shorten or remove some of the variables"
	var found []schema.FieldError
	var received []offer.RenderedPair
	for _, r := range effects {
		p, ok := r.Pair()
		if !ok {
			continue
		}
		received = append(received, p)
		field, hint = "connections", "remove connections or variables, starting with the largest"
		if _, clash := own[p.Key]; clash && !reported[p.Key] {
			reported[p.Key] = true // once, however many entries give it
			found = append(found, schema.FieldError{
				Code:    diag.CodeConnectionKeyCollision,
				Field:   "variables." + p.Key,
				Summary: fmt.Sprintf("the variable %q is also given by the connection to %q", p.Key, p.Source),
				Hint:    "rename or remove the variable; a connection's cannot be replaced",
			})
		}
	}

	places := placesOf(attrs, envs)
	var over, unchecked []place
	for i := range places {
		p := &places[i]
		p.pairs = append(p.pairs, received...)
		size := offer.EnvironmentSize(p.pairs)
		switch {
		case size.Min > maxEnvironmentBytes || size.MaxKnown && size.Max > maxEnvironmentBytes:
			over = append(over, *p)
		case !size.MaxKnown && likely(p.pairs) > maxEnvironmentBytes:
			unchecked = append(unchecked, *p)
		}
	}
	bad := over
	if len(bad) == 0 {
		bad = unchecked
	}
	if len(bad) == 0 {
		return found
	}
	// One report, with the numbers of the largest: the rest are nearly the same.
	worst := slices.MaxFunc(bad, func(a, b place) int { return cmp.Compare(likely(a.pairs), likely(b.pairs)) })
	total := offer.EnvironmentSize(worst.pairs)
	where, there := "", ""
	if vary || len(bad) < len(places) { // else it says nothing to name them all
		where = inPlaces(bad)
		if len(bad) > 1 {
			there = inPlaces([]place{worst})
		}
	}
	if len(over) == 0 {
		return append(found, schema.FieldError{
			Code:  diag.CodeEnvironmentSizeUnchecked,
			Field: "connections",
			Summary: fmt.Sprintf("the Lambda's environment is at least %d bytes%s and cannot be checked against Lambda's %d byte limit, because the longest value is unknown for: %s",
				total.Min, cmp.Or(there, where), maxEnvironmentBytes, strings.Join(total.Unknown, ", ")),
			Hint: "nothing to do unless the deployment fails for size; a connection whose target can state a maximum length lets rdk check it",
		})
	}
	verb, bytes := "will", fmt.Sprintf("it needs at least %d bytes", total.Min)
	if total.Min <= maxEnvironmentBytes {
		verb, bytes = "could", "between "+rangeText(total.Min, total.Max)+" bytes"
	}
	return append(found, schema.FieldError{
		Code:  diag.CodeEnvironmentTooLarge,
		Field: field,
		Summary: fmt.Sprintf("the Lambda's environment %s exceed Lambda's %d byte limit on all environment variables together%s (%s%s); bytes by source, largest first: %s",
			verb, maxEnvironmentBytes, where, bytes, there, contributions(worst.pairs)),
		Hint: hint,
	})
}

// roomForUnknown is what a value whose longest is not known is taken to need. An ARN,
// a URL or a name is well below it, and a warning at each of them, on every run, would
// say nothing.
const roomForUnknown = 512

// likely is the bytes that pairs need, with roomForUnknown for what is not known.
func likely(pairs []offer.RenderedPair) int {
	total := 0
	for _, p := range pairs {
		n, known := p.ValueLength.Max()
		if !known {
			least, _ := p.ValueLength.Min()
			n = max(least, roomForUnknown)
		}
		total += len(p.Key) + n
	}
	return total
}

// ownVariables names the definition's own variables in size reports.
const ownVariables = "the definition's own variables"

// rdkVariables names, in the same reports, the variables that every function gets.
const rdkVariables = "rdk's own variables"

// rangeText is "n" for equal bounds and "min–max" otherwise.
func rangeText(min, max int) string {
	if min == max {
		return fmt.Sprint(min)
	}
	return fmt.Sprintf("%d–%d", min, max)
}

// contributions lists each source's share of pairs, largest first (by its
// maximum, or its minimum where the maximum is unknown), ties by name.
func contributions(pairs []offer.RenderedPair) string {
	var sources []string
	for _, p := range pairs {
		if !slices.Contains(sources, p.Source) {
			sources = append(sources, p.Source)
		}
	}
	type line struct {
		who  string
		size offer.Size
	}
	lines := make([]line, 0, len(sources))
	for _, src := range sources {
		var mine []offer.RenderedPair
		for _, p := range pairs {
			if p.Source == src {
				mine = append(mine, p)
			}
		}
		lines = append(lines, line{src, offer.EnvironmentSize(mine)})
	}
	weight := func(l line) int {
		if l.size.MaxKnown {
			return l.size.Max
		}
		return l.size.Min
	}
	sort.Slice(lines, func(i, j int) bool {
		if wi, wj := weight(lines[i]), weight(lines[j]); wi != wj {
			return wi > wj
		}
		return lines[i].who < lines[j].who
	})
	parts := make([]string, len(lines))
	for i, l := range lines {
		text := rangeText(l.size.Min, l.size.Max) + " bytes"
		if !l.size.MaxKnown {
			text = fmt.Sprintf("at least %d bytes, maximum unknown", l.size.Min)
		}
		parts[i] = l.who + ": " + text
	}
	return strings.Join(parts, ", ")
}

// ConnectionInputs maps received effects to the module's policy_statements,
// access_policies and connection_values variables. Effects arrive in a deterministic order and
// keep it. It returns no inputs at all when there are no effects, so a Lambda
// without connections is generated exactly as before.
func (Kind) ConnectionInputs(effects []offer.Rendered) (map[string]any, error) {
	reserved := make(map[string]any, len(moduleCallInputs))
	for _, n := range moduleCallInputs {
		reserved[n] = nil
	}
	return connectionInputs(reserved, effects)
}

// connectionInputs builds the extra inputs, failing if one is already in
// reserved (the inputs ModuleCall sets): two sources must never silently
// overwrite each other.
func connectionInputs(reserved map[string]any, effects []offer.Rendered) (map[string]any, error) {
	var statements []map[string]any
	values := map[string]string{}
	policies := map[string]string{}
	for _, r := range effects {
		if _, ok := r.Access(); ok && policies[r.Source()] == "" {
			policy, err := offer.AccessPolicy(r.Source(), effects)
			if err != nil {
				return nil, fmt.Errorf("lambda: the access that %q gives: %w", r.Source(), err)
			}
			policies[r.Source()] = policy
		}
		if p, ok := r.Policy(); ok {
			statement := map[string]any{"effect": p.Effect, "actions": p.Actions, "resources": p.Resources}
			var conditions []map[string]any
			for _, op := range p.Condition {
				for _, k := range op.Keys {
					conditions = append(conditions, map[string]any{"test": op.Name, "variable": k.Name, "values": k.Values})
				}
			}
			if len(conditions) > 0 {
				statement["conditions"] = conditions
			}
			statements = append(statements, statement)
		}
		if kv, ok := r.Pair(); ok {
			values[kv.Key] = kv.Value
		}
	}
	out := map[string]any{}
	if len(statements) > 0 {
		out["policy_statements"] = statements
	}
	if len(values) > 0 {
		out["connection_values"] = values
	}
	if len(policies) > 0 {
		out["access_policies"] = policies
	}
	for k := range out {
		if _, clash := reserved[k]; clash {
			return nil, fmt.Errorf("lambda: connection input %q clashes with an input the module call already sets", k)
		}
	}
	return out, nil
}

// envKeyPattern is Lambda's grammar for environment variable names:
// [a-zA-Z]([a-zA-Z0-9_])+, so at least two characters, ASCII only, and no
// leading underscore.
var envKeyPattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]+$`)

// reservedEnvKeys and reservedEnvPrefixes are the names Lambda sets itself,
// from the "Reserved environment variables" and "Unreserved environment
// variables" tables of
// https://docs.aws.amazon.com/lambda/latest/dg/configuration-envvars.html.
// Setting a reserved one fails at deploy time. TZ is documented as
// overridable, so a definition may set it (but see CheckKey). The _-prefixed ones can
// never match the grammar and are listed for completeness.
var (
	reservedEnvKeys = map[string]bool{
		"_HANDLER": true, "_X_AMZN_TRACE_ID": true,
		"AWS_REGION": true, "AWS_DEFAULT_REGION": true, "AWS_EXECUTION_ENV": true,
		"AWS_ACCESS_KEY": true, "AWS_ACCESS_KEY_ID": true, "AWS_SECRET_ACCESS_KEY": true, "AWS_SESSION_TOKEN": true,
		"LAMBDA_TASK_ROOT": true, "LAMBDA_RUNTIME_DIR": true,
	}
	reservedEnvPrefixes = []string{"AWS_LAMBDA_", "AWS_XRAY_"}
)

// DeliveredKey names a connection's value as an environment variable. The
// environment is one flat place, so the target's name goes in front.
func (Kind) DeliveredKey(target, key string) string {
	return strings.ToUpper(strings.ReplaceAll(target, "-", "_") + "_" + key)
}

// CheckKey reports why Lambda cannot take key as an environment variable name.
// A generated key includes a target's name. Resource names are lowercase ASCII
// letters, digits and dashes, so a key is normally fine (dashes become
// underscores); what remains is the names Lambda reserves, such as a target
// called aws-lambda-x, which gives AWS_LAMBDA_X_BUCKET_NAME. TZ is refused as well: a
// connection has no business changing the function's time zone. So are the
// variables that rdk itself gives functions: the module would put rdk's in place of a connection's. The
// output `type` of a target called rdk-environment has such a key. Others that start with
// RDK_ are allowed, as a target may be called rdk-photos.
func (Kind) CheckKey(key string) error {
	if !envKeyPattern.MatchString(key) {
		return fmt.Errorf("%q is not a valid Lambda environment variable name (grammar: a letter, then at least one letter, digit or underscore, ASCII only)", key)
	}
	if key == "TZ" {
		return fmt.Errorf("%q is the function's time zone (reserved for the definition's own variables)", key)
	}
	if key == environmentVariable || key == environmentTypeVariable || key == lowestLevelVariable || key == recordTracesVariable || key == schema.CallersVariable {
		return fmt.Errorf("%q is reserved by rdk, which gives it to functions", key)
	}
	return reservedByLambda(key)
}

// reservedByLambda reports why nobody may set the variable key, or nil.
func reservedByLambda(key string) error {
	if reservedEnvKeys[key] {
		return fmt.Errorf("%q is reserved by Lambda (reserved name)", key)
	}
	for _, p := range reservedEnvPrefixes {
		if strings.HasPrefix(key, p) {
			return fmt.Errorf("%q is reserved by Lambda (reserved %s prefix)", key, p+"*")
		}
	}
	return nil
}

// moduleCallInputs lists every input ModuleCall can set, so ConnectionInputs
// can refuse to overwrite one. A test checks it against ModuleCall.
var moduleCallInputs = []string{"callers", "description", "environment", "memory_mb", "timeout_seconds", "variables", "zip_path"}

// ownEnvironment is the environment variables the definition itself sets in environments
// of one type, by name. One with no value there is left out: rdk apply refuses it.
func ownEnvironment(attrs map[string]any, typ string) []offer.RenderedPair {
	own, _ := attrs["variables"].(map[string]any)
	var out []offer.RenderedPair
	for _, name := range slices.Sorted(maps.Keys(own)) {
		v := own[name]
		if byType, ok := v.(schema.ByType); ok {
			if v, ok = byType.In(typ); !ok {
				continue
			}
		}
		value := fmt.Sprint(v) // a string, an int or a bool: see schema.ScalarType
		out = append(out, offer.RenderedPair{Key: name, Value: value, ValueLength: offer.Exactly(len(value)), Source: ownVariables})
	}
	return out
}

// Records: every function has a log, whose lines have levels, and traces.
func (Kind) Records(map[string]any) schema.Records {
	return schema.Records{Logs: true, Levels: true, Traces: true}
}

// DataHandled says that the function is in the environment's Region. What it calls is for its role: see RegionInputs.
func (Kind) DataHandled(_ map[string]any, in schema.DataIn) schema.DataHandled {
	traced, _ := in.Get(schema.InputTraces, schema.RecordField)
	return schema.DataHandled{Places: []schema.DataPlace{{}}, CallsAWS: true, OldestTLS: schema.TLS12, AtRest: schema.AtRestNothing,
		Logs: in.KeptLog("the function's log"), Traces: traced == true}
}
