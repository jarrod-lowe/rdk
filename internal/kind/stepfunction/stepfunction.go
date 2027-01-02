// Package stepfunction is the stepfunction resource kind: a job in steps, which AWS Step Functions runs, and which
// a file of the user's describes in AWS's own language (DD-80). Its steps call functions of the project.
package stepfunction

import (
	"cmp"
	"embed"
	"fmt"
	"go/token"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/asl"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/alarm"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/kind/listening"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

// Name is the kind's name as written in a definition file's `kind:` field.
const Name = "stepfunction"

const (
	stepsField      = "steps"
	typeField       = "type"
	protectionField = "deletion_protection"
	retryField      = "retry_policy"
	retriesBlock    = "retries"

	// The two types.
	standard = "standard"
	express  = "express"

	// The settings of retry_policy.
	firstWait   = "first_wait_seconds"
	timesLonger = "times_longer"
	longestWait = "longest_wait_seconds"
	moreTries   = "more_tries"

	// The defaults are also in the module. A test compares the two.
	defaultProtection = true
	defaultFailed     = 1

	// expressSeconds is how long an express job can run:
	// https://docs.aws.amazon.com/step-functions/latest/dg/choosing-workflow-type.html
	expressSeconds = 300
	// maxWait keeps a slip from holding up a job for weeks. AWS's own limit is about a year.
	maxWait = 24 * 60 * 60
)

// Kind is the stepfunction resource kind.
type Kind struct {
	module fs.FS
}

// New returns the stepfunction kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: listening.Module(sub)}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return Name }

// Policies lists the kinds of policy that a step function accepts.
func (Kind) Policies() []string { return []string{"policy/" + Name} }

func intp(n int) *int { return &n }

// waits are the settings of retry_policy, with rdk's own values for one of the types.
func waits(typ string) []schema.Field {
	first, times, longest, more := 60, 4, 3600, 4
	if typ == express {
		first, times, longest, more = 1, 2, 60, 3
	}
	return []schema.Field{
		{Name: firstWait, Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: intp(1), Max: intp(maxWait), RdkDefault: first,
			Description: "How long to wait after the first failed try, in seconds. An express job starts with 1.", Example: "300"},
		{Name: timesLonger, Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: intp(1), Max: intp(10), RdkDefault: times,
			Description: "How many times longer each wait is than the one before. For an express job it is 2.", Example: "2"},
		{Name: longestWait, Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: intp(1), Max: intp(maxWait), RdkDefault: longest,
			Description: "What no wait is longer than, in seconds. For an express job it is 60.", Example: "3600"},
		{Name: moreTries, Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: intp(0), Max: intp(100), RdkDefault: more,
			Description: "How many tries there are after the first one. For an express job it is 3.", Example: "8"},
	}
}

func retryPolicy(typ string) schema.Field {
	return schema.Field{Name: retryField, Type: schema.IdentifierType, EntriesIn: retriesBlock, Entry: waits(typ),
		Description: "How the steps that call the function try again after an error, by a name that a policy of yours defines. The default is a policy's. " +
			"The default policy waits for 1, 4, 16 and 60 minutes, and in an express job for 1, 2 and 4 seconds. A step with a Retry of its own has that and no other.",
		Example: "patient"}
}

const stepsPattern = `^[A-Za-z0-9_.][A-Za-z0-9_.-]*(/[A-Za-z0-9_.][A-Za-z0-9_.-]*)*\.(yaml|yml|json)$`

// notSteps is where rdk's own files are: definitions, what is generated, and scratch.
var notSteps = regexp.MustCompile(`^(rdk|rdk-managed|\.rdk|\.git)/`)

// Schema returns the kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: Name,
		Description: "Runs a job in steps, with AWS Step Functions. A file of yours has the steps, in AWS's own language, and x-rdk-function in a step names the function that it calls, or x-rdk-connection the table, queue or other thing that it uses without one. " +
			"It connects to each of them. Functions and schedules start jobs, by connecting to it, and so do the events of an event bus that it connects to, and its starters. AWS keeps what each step got and gave, so pass IDs, not content.",
		Data:       schema.HandlesData,
		Validate:   validate,
		CallFields: []schema.Field{retryPolicy(standard)},
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the names in AWS from it. It is also the Go package with which functions start jobs and answer steps.",
				Example:     "close-account"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What the job is. It is also the Purpose tag, where a character that AWS does not take in a tag, such as a comma, is a space, and the end is cut at 256 characters.",
				Example:     "Erases an account after a week"},
			schema.DataClassificationField(),
			{Name: stepsField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Required: true, Pattern: stepsPattern,
				PatternHint: "a path from the root of the repository to a .yaml, .yml or .json file, with letters, digits, dots, dashes and underscores",
				Description: "The file with the steps, in the Amazon States Language, by its path from the root of the repository. x-rdk-function in a step names the function that it calls, and x-rdk-input and x-rdk-output your Go types for what goes in and comes out, or x-rdk-input-schema and x-rdk-output-schema schemas of the project. x-rdk-connection names anything else that the definition connects to, and x-rdk-event the event that the step sends to an event bus. Expressions are in JSONata unless the file says otherwise.",
				Example:     "workflows/close-account.yaml"},
			{Name: typeField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Choices: []string{standard, express}, Default: standard,
				Description: "standard, whose jobs run for up to a year, or express, whose jobs run for up to 5 minutes, cannot wait for an answer, and have no history. Changing it replaces the step function, so stop its jobs first. Default standard.",
				Example:     standard},
			startersSchema(),
			{Name: extraField, Type: schema.AccessType, LessSafe: schema.LessSafeIfGiven("own-permissions"),
				Description: "What the steps may do with things that rdk does not manage, as IAM policy statements: what AWS asks for the Resource of each step without an x-rdk-connection. An administrator approves them when the roles are deployed. " +
					"rdk holds each to resources with this project's and environment's tags, unless without_tags says why it cannot. iam, and what reads secrets, is refused.",
				Example: `[{ Effect: Allow, Action: "sns:Publish", Resource: "arn:${partition}:sns:${region}:${account}:on-call", without_tags: Another team's topic }]`},
			alarm.PolicyField("a step function", fmt.Sprintf("%d job that failed or ran out of time", defaultFailed),
				alarm.Count("failed", defaultFailed, "jobs that failed or ran out of time, in 5 minutes,")),
			{Name: protectionField, Type: schema.BoolType, LessSafe: schema.LessSafeIf("deletion-protection-off", false), RdkDefault: defaultProtection,
				Description: "Whether a deployment that would delete the step function is refused. Default true. To delete it, set this to false and deploy, and then remove the definition and deploy again. Stop its jobs first, as AWS waits for them.",
				Example:     "false"},
		},
	}
}

func textOf(attrs map[string]any, field string) string {
	s, _ := attrs[field].(string)
	return s
}

func isExpress(attrs map[string]any) bool { return textOf(attrs, typeField) == express }

// packageName is the Go package with which functions start jobs, and that of the answers' types.
func packageName(definition string) string { return strings.ReplaceAll(definition, "-", "") }

func validate(attrs map[string]any) *schema.FieldError {
	name, file := textOf(attrs, "name"), textOf(attrs, stepsField)
	if pkg := packageName(name); token.IsKeyword(pkg) || pkg == "main" {
		return &schema.FieldError{Code: diag.CodeStepsName, Field: "name",
			Summary: fmt.Sprintf("a step function cannot be called %q: it is also the name of a Go package, and Go does not take %s for one", name, pkg),
			Hint:    "rename it, for example to close-account"}
	}
	if path.Clean(file) != file || strings.HasPrefix(file, "../") {
		return &schema.FieldError{Code: diag.CodeFieldBadFormat, Field: stepsField,
			Summary: fmt.Sprintf("%q is %q, which is not a plain path inside the repository", stepsField, file),
			Hint:    "write it from the root of the repository, with no . or .. in it, such as workflows/close-account.yaml"}
	}
	if notSteps.MatchString(file) {
		return &schema.FieldError{Code: diag.CodeFieldBadFormat, Field: stepsField,
			Summary: fmt.Sprintf("%q is %q, and that directory is for rdk's own files", stepsField, file),
			Hint:    "move the file, for example to workflows/close-account.yaml"}
	}
	if err := checkStarters(attrs); err != nil {
		return err
	}
	return checkExtra(attrs)
}

// machineAttr is where WithDocument puts what it read. No definition can have the key, as it is not in the schema.
const machineAttr = "steps read"

// DocumentPath is the steps file's.
func (Kind) DocumentPath(attrs map[string]any) (file, field string) {
	return textOf(attrs, stepsField), stepsField
}

// codes is a documented code for each group of rules that a file can break.
var codes = map[asl.Rule]string{
	asl.RuleSyntax:     diag.CodeStepsSyntax,
	asl.RuleStructure:  diag.CodeStepsStructure,
	asl.RuleFlow:       diag.CodeStepsFlow,
	asl.RuleFunction:   diag.CodeStepsFunction,
	asl.RuleWait:       diag.CodeStepsWait,
	asl.RuleNotYet:     diag.CodeStepsNotYet,
	asl.RuleConnection: diag.CodeStepsConnection,
	asl.RuleAction:     diag.CodeStepsAction,
	asl.RuleSecret:     diag.CodeStepsSecret,
}

// WithDocument reads the steps.
func (Kind) WithDocument(attrs map[string]any, raw []byte) (map[string]any, []diag.Diagnostic) {
	file, name := textOf(attrs, stepsField), textOf(attrs, "name")
	m, problems := asl.Parse(raw, file, name, isExpress(attrs))
	problems = append(problems, checkCode(m)...)
	if len(problems) > 0 {
		var out []diag.Diagnostic
		for _, p := range problems {
			summary := p.Summary
			if p.Field != "" {
				summary = p.Field + ": " + summary
			}
			code, ok := codes[p.Rule]
			if !ok {
				code = diag.CodeInternal
			}
			out = append(out, diag.Diagnostic{Code: code, File: file, At: p.Line, Summary: summary, Hint: p.Hint})
		}
		return nil, out
	}
	out := make(map[string]any, len(attrs)+1)
	maps.Copy(out, attrs)
	out[machineAttr] = m
	return out, nil
}

// clientTypes are what the generated client declares, beside the types of the answers.
var clientTypes = []string{"Answers", "Starter"}

// checkCode refuses steps for which there cannot be Go code. What several step functions ask of one function
// is for rdk apply to compare.
func checkCode(m asl.Machine) []asl.Problem {
	var out []asl.Problem
	add := func(c asl.Call, summary, hint string) {
		out = append(out, asl.Problem{Rule: asl.RuleFunction, Line: c.Line, Field: c.Field, Summary: summary, Hint: hint})
	}
	var answers []asl.Call
	for _, c := range inOrder(slices.Concat(m.Calls, asked(m.Directs))) {
		for _, typ := range []string{c.Input.Type, c.Output.Type} {
			if typ == "" { // no function gets anything, or it is a schema
				continue
			}
			if fe := lambda.CheckOwnType("", typ); fe != nil {
				add(c, fmt.Sprintf("the Go type cannot be called %q", typ), fe.Hint)
			}
		}
		if !c.Waits {
			continue
		}
		if slices.Contains(clientTypes, c.Output.Type) {
			add(c, fmt.Sprintf("the answer's Go type cannot be called %s, which rdk's code for answers has already", c.Output.Type), "rename it, for example to OwnersAnswer")
		}
		for _, b := range answers {
			if b.Method == c.Method {
				add(c, fmt.Sprintf("the steps %q and %q would both be %s in Go", b.Step, c.Step, c.Method), "rename one of them")
			}
			if b.Output != c.Output && b.Output.Type != "" && c.Output.Type != "" && lambda.TypeFileName(b.Output.Type) == lambda.TypeFileName(c.Output.Type) {
				add(c, fmt.Sprintf("the types %q and %q would both be in %s", b.Output.Type, c.Output.Type, lambda.TypeFileName(c.Output.Type)), "rename one of them, or use one for both")
			}
		}
		answers = append(answers, c)
	}
	return out
}

// asked is the steps that wait for an answer and call no function, in the form of those that do.
func asked(directs []asl.Direct) []asl.Call {
	var out []asl.Call
	for _, d := range directs {
		if d.Waits {
			out = append(out, asl.Call{Step: d.Step, Method: d.Method, Output: d.Output, Waits: true, Line: d.At.Line, Field: d.At.Field})
		}
	}
	return out
}

// SchemasNamed is each schema that a step names. It implements kind.SchemaNamer.
func (Kind) SchemasNamed(attrs map[string]any) []schema.SchemaUse {
	m, _ := machineOf(attrs)
	return inStepsFile(attrs, m.Schemas)
}

// SchemasNotNamed is each place where a step names a Go type instead.
func (Kind) SchemasNotNamed(attrs map[string]any) []schema.SchemaUse {
	m, _ := machineOf(attrs)
	return inStepsFile(attrs, m.Types)
}

func inStepsFile(attrs map[string]any, uses []schema.SchemaUse) []schema.SchemaUse {
	out := slices.Clone(uses)
	for i := range out {
		out[i].File = textOf(attrs, stepsField)
	}
	return out
}

// inOrder sorts calls as the file has them.
func inOrder(calls []asl.Call) []asl.Call {
	slices.SortStableFunc(calls, func(a, b asl.Call) int { return cmp.Compare(a.Line, b.Line) })
	return calls
}

// waitingOf is the steps that wait for an answer, whether a function has the token or something else.
func waitingOf(attrs map[string]any) []asl.Call {
	m, _ := machineOf(attrs)
	calls := slices.DeleteFunc(slices.Clone(m.Calls), func(c asl.Call) bool { return !c.Waits })
	return inOrder(append(calls, asked(m.Directs)...))
}

func machineOf(attrs map[string]any) (asl.Machine, bool) {
	m, ok := attrs[machineAttr].(asl.Machine)
	return m, ok
}

func callsOf(attrs map[string]any) []asl.Call {
	m, _ := machineOf(attrs)
	return m.Calls
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// asText keeps Terraform from reading what the file says as an expression, and the module from reading it as a mark
// of rdk's.
var asText = strings.NewReplacer("${", "$${", "%{", "%%{", markStart, ownText)

// ModuleCall maps definition attrs to module inputs. What a policy gives comes from internal/settings.
func (Kind) ModuleCall(attrs map[string]any) (map[string]any, error) {
	m, ok := machineOf(attrs)
	if !ok {
		return nil, fmt.Errorf("stepfunction: the steps file was not read")
	}
	functions := map[string]any{}
	for _, c := range m.Calls {
		functions[c.Function] = "${module." + c.Function + ".function_arn}"
	}
	out := map[string]any{"description": attrs["description"], typeField: attrs[typeField], "definition": newWriter(attrs).part(m.Definition), "function_arns": functions}
	if len(extraOf(attrs)) > 0 {
		policy, err := extraPolicy(attrs)
		if err != nil {
			return nil, err
		}
		out[inputExtra] = policy
	}
	if heard := listening.Heard(attrs); len(heard) > 0 {
		out["events"] = listening.Input(heard)
	}
	switch starters := attrs[startersField].(type) {
	case nil:
	case map[string]any: // see schema.Field.ByType
		out[startersField] = startersInput(starters)
	default:
		return nil, fmt.Errorf("stepfunction: internal error: the starters still have a value for each type of environment")
	}
	if v, ok := attrs[protectionField]; ok {
		out[protectionField] = v
	}
	return out, nil
}

// part is a part of the steps as the root module has it. It is a copy.
func (w writer) part(v any) any {
	switch v := v.(type) {
	case string:
		return w.text(v)
	case asl.FunctionARN:
		// Not function_arn: AWS checks the steps in the plan only if nothing in them waits for something to be
		// made, and a function that they call can start jobs too.
		return "${module." + string(v) + ".arn_by_name}"
	case asl.Integration: // see the module's main.tf: a project can have environments in several partitions
		return "arn:@rdk-partition@:states:::" + string(v)
	case asl.Retries: // see the module's main.tf
		if v.Waits {
			return "@rdk-retry@waiting:" + v.Function + "@"
		}
		return "@rdk-retry@" + v.Function + "@"
	case asl.DirectRetries:
		return directRetries(v, w.express) // rdk's own, with a mark in it
	case asl.Output:
		return w.output(v)
	case asl.Arguments:
		return w.arguments(v)
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = w.part(v[i])
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for k := range v {
			out[w.text(k)] = w.part(v[k])
		}
		return out
	}
	return v
}

const (
	inputRoleName  = "role_name"
	inputLogGroup  = "log_group_name"
	inputAlarmName = "failed_alarm_name"

	// maxName is AWS's limit for a step function:
	// https://docs.aws.amazon.com/step-functions/latest/apireference/API_CreateStateMachine.html
	maxName = 80
)

// NameInputs lists the inputs NameNeeds fills.
func (Kind) NameInputs() []string {
	return []string{inputAlarmName, inputLogGroup, "name", inputRoleName}
}

// NameNeeds is the names of the step function, its role, its alarm and its log group. The last is asked for by a
// standard one too, as a module's names are the same whatever a definition says.
func (Kind) NameNeeds(attrs map[string]any, env naming.Environment) ([]naming.Need, error) {
	machines, err := naming.AWS("sfn-state-machine", env.Account, env.Region)
	if err != nil {
		return nil, err
	}
	roles, err := naming.AWS("iam-role", env.Account)
	if err != nil {
		return nil, err
	}
	groups, err := naming.AWS("log-group", env.Account, env.Region)
	if err != nil {
		return nil, err
	}
	failed, err := alarm.Need(env, inputAlarmName, "alarm for failed jobs", "failed")
	if err != nil {
		return nil, err
	}
	later := ""
	if !isExpress(attrs) {
		later = " (only made for the type express)"
	}
	more, err := eventNeeds(attrs, env)
	if err != nil {
		return nil, err
	}
	return append([]naming.Need{
		{Input: "name", Label: "step function", Namespace: machines, Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: maxName}},
		{Input: inputRoleName, Label: "role of the steps", Namespace: roles, Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 64}},
		{Input: inputLogGroup, Label: "log group for errors" + later, Namespace: groups, Shape: naming.NameShape{Style: naming.Path, MinLength: 1, MaxLength: 512}},
		failed,
	}, more...), nil
}

// CreatesRoles marks the module as one with a role: the one that the steps have.
func (Kind) CreatesRoles() {}

// MakesAlarms is always so.
func (Kind) MakesAlarms(map[string]any) bool { return true }

// ShownOnDashboard marks the module as one that says what the dashboard shows of a step function.
func (Kind) ShownOnDashboard() {}

const (
	outputARN       = "arn"
	outputName      = "name"
	outputARNByName = "arn_by_name"
)

// Outputs lists what other definitions may refer to. None gives any access.
func (Kind) Outputs(map[string]any) []string { return []string{outputARN, outputName} }

// CheckSettings refuses waits that no job could have, where a step uses them.
func (Kind) CheckSettings(attrs map[string]any, in []schema.Settings) []schema.FieldError {
	var out []schema.FieldError
	done := map[string]bool{}
	check := func(entry, field, steps string) {
		if done[entry] {
			return
		}
		done[entry] = true
		for _, s := range in {
			get := func(name string) int {
				v, _ := s.Get(retriesBlock, entry, name)
				n, _ := v.(int)
				return n
			}
			first, times, longest, more := get(firstWait), get(timesLonger), get(longestWait), get(moreTries)
			if more == 0 {
				continue // nothing waits
			}
			wrong := func(summary, hint string) {
				out = append(out, schema.FieldError{Code: diag.CodeStepsRetry, Field: field,
					Summary: fmt.Sprintf("the waits for %s %s: %s", steps, s.Where, summary), Hint: hint})
			}
			if longest < first {
				wrong(fmt.Sprintf("%s is %d, and %s is %d, which is more", longestWait, longest, firstWait, first), "raise "+longestWait+" in the policy, or lower "+firstWait)
				break
			}
			if !isExpress(attrs) {
				continue
			}
			sum, wait := 0, first
			for range more {
				sum += wait
				wait = min(wait*times, longest)
			}
			if sum >= expressSeconds {
				wrong(fmt.Sprintf("they come to %d seconds, and an express job ends after %d", sum, expressSeconds), "wait for less in the policy, or use type: standard")
				break
			}
		}
	}
	for _, c := range callsOf(attrs) {
		if !c.OwnRetry {
			check(c.Function, lambda.SettingField(c.Function, retryField), fmt.Sprintf("%q", c.Function))
		}
	}
	if retriesDirectly(attrs) {
		check(directSteps, stepsField, "the steps that call no function")
	}
	return out
}

// RegionInputs is the Regions in which the steps may call AWS, as a function's are: extra_permissions and a module of the
// user's may name things in any.
func (Kind) RegionInputs(_ map[string]any, rule schema.RegionRule) map[string]any {
	return map[string]any{"regions": lambda.RegionsIn(rule)} // kind.InputRegions, whose package imports this one
}

// DataHandled says that jobs run in the environment's Region. An express step function has a log of its errors. AWS's history of a standard job, which is there for 90 days, is no log. It is something
// stored, and has a key of AWS's.
func (Kind) DataHandled(attrs map[string]any, in schema.DataIn) schema.DataHandled {
	out := schema.DataHandled{Places: []schema.DataPlace{{}}, CallsAWS: true, OldestTLS: schema.TLS12, AtRest: schema.AtRestOnlyAWSKey}
	if isExpress(attrs) {
		out.Logs = in.KeptLog("the log of its errors")
	}
	return out
}

// Records: only an express step function has a log, which has errors and nothing else.
func (Kind) Records(attrs map[string]any) schema.Records {
	out := schema.Records{Logs: isExpress(attrs), NoTraces: "rdk records no traces of step functions"}
	if !out.Logs {
		out.NoLogs = "a standard step function has no log: AWS keeps the history of each job instead, for 90 days"
	}
	return out
}
