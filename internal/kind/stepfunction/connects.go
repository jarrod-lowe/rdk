package stepfunction

import (
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// What a step function does as a consumer: it connects to the functions that its steps call
// (kind.FunctionConnector). And what it offers: to start its jobs, and to answer its steps.

// usedAttr is where WithConnections puts the settings of the connection to each function, by its name. No field
// can have a name with a space.
const usedAttr = "functions connected"

func usedOf(attrs map[string]any) map[string]map[string]any {
	out, _ := attrs[usedAttr].(map[string]map[string]any)
	return out
}

// WithConnections adds the functions that the definition connects to, and the other things.
func (Kind) WithConnections(attrs map[string]any, to []emit.Connected) map[string]any {
	attrs, to = withEvents(attrs, to)
	used, things := map[string]map[string]any{}, map[string][]emit.Connected{}
	for _, c := range to {
		if c.Kind == lambda.Name {
			used[c.Target] = c.Settings
		} else {
			things[c.Target] = append(things[c.Target], c)
		}
	}
	out := maps.Clone(attrs)
	out[usedAttr], out[connectedAttr] = used, things
	return out
}

// Capabilities lists what a step function can take from a connection.
func (Kind) Capabilities() []offer.Capability {
	return []offer.Capability{offer.CallsFunctions, offer.Principal, offer.KeyValue, offer.GetsEvents, offer.WritesEvents}
}

// TargetKinds is what a step function can connect to.
func (Kind) TargetKinds() []string {
	return slices.Sorted(slices.Values(append(slices.Collect(maps.Keys(directKinds)), customKind, lambda.Name)))
}

// CallEdge says what the connection to a function means.
func (Kind) CallEdge() offer.Edge {
	return offer.Edge{Type: "calls", Description: "has steps that call", Data: offer.DataToTarget, Carries: offer.CarriesData, Returns: true}
}

// CheckLinks has nothing to refuse: the steps say what is wrong with a connection (CheckReceived).
func (Kind) CheckLinks([]emit.Connected) *schema.FieldError { return nil }

// CheckReceived reports a step whose function the definition does not connect to, and a connection that no step
// uses. It warns of a policy that no step uses, as each has a Retry of its own. And it checks the steps that use
// something else (checkDirect).
func (k Kind) CheckReceived(attrs map[string]any, received []offer.Rendered, _ []naming.Environment) []schema.FieldError {
	var out []schema.FieldError
	used, called, waits := usedOf(attrs), map[string]bool{}, map[string]bool{}
	for _, c := range callsOf(attrs) {
		called[c.Function] = true
		waits[c.Function] = waits[c.Function] || !c.OwnRetry
		if to := thingsOf(attrs)[c.Function]; len(to) > 0 {
			out = append(out, schema.FieldError{Code: diag.CodeStepsFunction, File: textOf(attrs, stepsField), At: c.Line,
				Summary: fmt.Sprintf("%s: the step %q calls %q as a function, and that is of the kind %s", c.Field, c.Step, c.Function, to[0].Kind),
				Hint:    "write x-rdk-connection: " + c.Function + ", and a Resource that says what the step does with it"})
		} else if _, ok := used[c.Function]; !ok {
			out = append(out, schema.FieldError{Code: diag.CodeStepsFunction, File: textOf(attrs, stepsField), At: c.Line, Connection: c.Function,
				Summary: fmt.Sprintf("%s: the step %q calls the function %q, which the definition does not connect to", c.Field, c.Step, c.Function),
				Hint:    fmt.Sprintf("add it to the connections of %q: { %s: [{}] }", textOf(attrs, "name"), c.Function)})
		}
	}
	for _, d := range directsOf(attrs) {
		called[d.Connection], waits[d.Connection] = true, true // checkDirect says which word is right for a function
	}
	for _, f := range slices.Sorted(maps.Keys(used)) {
		if !called[f] {
			out = append(out, schema.FieldError{Code: diag.CodeStepsFunction, Field: lambda.ConnectionField(f),
				Summary: fmt.Sprintf("no step in %s calls the function %q", textOf(attrs, stepsField), f),
				Hint:    "remove the connection, or write x-rdk-function: " + f + " in a step"})
		} else if policy, _ := used[f][retryField].(string); policy != "" && !waits[f] {
			out = append(out, schema.FieldError{Code: diag.CodeStepsRetryUnused, Field: lambda.SettingField(f, retryField),
				Summary: fmt.Sprintf("nothing uses the policy %q: each step in %s that calls the function %q has a Retry of its own", policy, textOf(attrs, stepsField), f),
				Hint:    "remove " + retryField + ", or remove the Retry of the steps that should use the policy"})
		}
	}
	out = append(out, starts.Check(k.HeardEvents(attrs))...)
	return append(out, checkDirect(attrs, received)...)
}

// DeliveredKey names a connection's value for the module, which puts it in the steps. No name in a project has a slash.
func (Kind) DeliveredKey(target, key string) string { return target + "/" + key }

// CheckKey takes every value.
func (Kind) CheckKey(string) error { return nil }

// ConnectionInputs is what the role may do with what the steps use, and the values that go in their arguments.
// ModuleCall has what the module needs of the functions. Each event that the steps send to a bus gives the same leave, which
// the role needs once.
func (Kind) ConnectionInputs(effects []offer.Rendered) (map[string]any, error) {
	var once []offer.Rendered
	for _, e := range effects {
		if !slices.ContainsFunc(once, func(o offer.Rendered) bool { return reflect.DeepEqual(o, e) }) {
			once = append(once, e)
		}
	}
	return lambda.New().ConnectionInputs(once)
}

// EntryUses says which retries each connection to a function asks for, and that the steps which call none have the
// default ones. Then it says how long to try with an event that starts a job. It implements kind.EntryUser.
func (k Kind) EntryUses(attrs map[string]any) []schema.EntryUse {
	var out []schema.EntryUse
	used := usedOf(attrs)
	for _, f := range slices.Sorted(maps.Keys(used)) {
		name, _ := used[f][retryField].(string)
		out = append(out, schema.EntryUse{About: k.Name(), Field: retryPolicy(textOf(attrs, typeField)), Name: name, At: lambda.SettingField(f, retryField), To: []string{retriesBlock, f}})
	}
	if retriesDirectly(attrs) {
		out = append(out, schema.EntryUse{About: k.Name(), Field: retryPolicy(textOf(attrs, typeField)), To: []string{retriesBlock, directSteps}})
	}
	return append(out, starts.Uses(k.HeardEvents(attrs))...)
}

// Functions is every function that the steps name, whether the definition connects to it or not.
func Functions(attrs map[string]any) []string {
	var out []string
	for _, c := range callsOf(attrs) {
		out = append(out, c.Function)
	}
	return out
}

// CallsFunctions is one use for each step that calls a function.
func (Kind) CallsFunctions(attrs map[string]any) []schema.FunctionUse {
	used := usedOf(attrs)
	var out []schema.FunctionUse
	for _, c := range callsOf(attrs) {
		if _, ok := used[c.Function]; !ok {
			continue // CheckReceived says so
		}
		use := schema.FunctionUse{
			Function: c.Function, File: textOf(attrs, stepsField), Line: c.Line, Shared: true, NoCaller: true,
			Unknown: diag.CodeConnectionTargetUnknown, Stated: diag.CodeStepsFunctionTypes,
			Input: lambda.StepCall, Output: lambda.StepResult, Package: packageOf(c.Function),
			Method: c.Method, Step: c.Step, Types: []schema.TypeRef{c.Input},
		}
		if !c.Waits {
			use.Types = append(use.Types, c.Output)
		}
		if isExpress(attrs) {
			use.MaxTimeoutSeconds = expressSeconds
		}
		out = append(out, use)
	}
	return out
}

const (
	profileStart  = "start"
	profileAnswer = "answer"

	startAction = "states:StartExecution"
	runAction   = "states:StartSyncExecution"
	arnKey      = "state_machine_arn"
)

// answerActions are all with which a step can be answered. AWS cannot hold them to one step function:
// https://docs.aws.amazon.com/service-authorization/latest/reference/list_awsstepfunctions.html
var answerActions = []string{"states:SendTaskFailure", "states:SendTaskHeartbeat", "states:SendTaskSuccess"}

// Offer is the leave to start jobs, and that to answer steps.
func (Kind) Offer() offer.Offer {
	return offer.Offer{
		Description: "Leave to start jobs, with the step function's address, or to answer the steps that wait. rdk makes a Go package for both.",
		Requires:    []offer.Capability{offer.Principal},
		Several:     true,
		Settings: []schema.Field{
			{Name: "profile", Type: schema.StringType, LessSafe: schema.NoneLessSafe, Required: true, Choices: []string{profileStart, profileAnswer},
				Description: "What the consumer may do: start jobs, or answer a step that waits. AWS cannot hold an answer to one step function: who has answer can answer any step of the account whose token it has. Neither can read a job.",
				Example:     profileStart},
		},
	}
}

// Offers is that, but for a consumer that sends one message which its definition says, such as a schedule: the
// message is then the job's input (DD-70).
func (k Kind) Offers() []offer.Offer {
	return []offer.Offer{{
		Description: "Being started, with one input.",
		Requires:    []offer.Capability{offer.Principal, offer.SendsMessage},
		Settings: []schema.Field{
			{Name: offer.MessageSetting, Type: schema.FreeType, LessSafe: schema.NoneLessSafe, Required: true,
				Description: "The job's input, which the first step gets. rdk cannot check that it fits. In a text, ${due_at} becomes the time that the run was due, in UTC.",
				Example:     `{ task: daily-sweep, due: "${due_at}" }`},
		},
	}, k.Offer()}
}

// Edge says what a connection means. Who starts an express job can wait for what comes of it (StartSyncExecution).
func (Kind) Edge(attrs, settings map[string]any) offer.Edge {
	if textOf(settings, "profile") == profileAnswer {
		return offer.Edge{Type: profileAnswer, Description: "answers steps of", Data: offer.DataToTarget, Carries: offer.CarriesData}
	}
	return offer.Edge{Type: profileStart, Description: "starts", Data: offer.DataToTarget, Carries: offer.CarriesData, Returns: isExpress(attrs)}
}

// Effects is what a connection gives.
func (Kind) Effects(_ string, attrs, settings map[string]any, _ []string, consumer []offer.Capability) ([]offer.Effect, error) {
	if offer.Has(consumer, offer.SendsMessage) {
		return []offer.Effect{offer.Policy("Allow", []string{startAction}, []offer.Value{offer.RefTo(outputARN, "")})}, nil
	}
	switch profile := textOf(settings, "profile"); profile {
	case profileStart:
		actions := []string{startAction}
		if isExpress(attrs) {
			actions = append(actions, runAction)
		}
		// By its name, as a function that starts jobs can be one that the steps call.
		effects := []offer.Effect{offer.Policy("Allow", actions, []offer.Value{offer.RefTo(outputARNByName, "")})}
		if offer.Has(consumer, offer.KeyValue) {
			effects = append(effects, offer.Pair(arnKey, offer.RefTo(outputARNByName, ""), arnLength()))
		}
		return effects, nil
	case profileAnswer:
		return []offer.Effect{offer.Policy("Allow", answerActions, []offer.Value{offer.Literal("*")})}, nil
	default:
		return nil, fmt.Errorf("stepfunction: unknown profile %q (parse should have rejected it)", profile)
	}
}

// arnLength is the length of the address, in bytes.
func arnLength() offer.Length {
	return offer.Between(len("arn:aws:states:us-east-1:123456789012:stateMachine:")+1, len("arn:aws-cn:states::123456789012:stateMachine:")+naming.MaxRegionLength+maxName)
}
