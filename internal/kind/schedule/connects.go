package schedule

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/encryptionkey"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// What a schedule does as a consumer: it connects to functions (kind.FunctionConnector), and to queues and step
// functions, whose offer to it is one message (offer.SendsMessage).

// queueName and jobName are the kinds of a queue and of a step function. Those packages are not imported, as nothing
// else of them is needed.
const (
	queueName = "queue"
	jobName   = "stepfunction"
)

// targetsAttr is where WithConnections puts what the schedule starts. No field can have a name with a space.
const targetsAttr = "targets started"

// target is one thing that the schedule starts.
type target struct {
	name, kind string
	// message is what a queue gets, or the input of a step function's job. It is nil for a function.
	message map[string]any
}

func targetsOf(attrs map[string]any) []target {
	out, _ := attrs[targetsAttr].([]target)
	return out
}

// WithConnections adds what the schedule starts, sorted by name.
func (Kind) WithConnections(attrs map[string]any, to []emit.Connected) map[string]any {
	var targets []target
	for _, c := range to {
		switch c.Kind {
		case lambda.Name:
			targets = append(targets, target{name: c.Target, kind: c.Kind})
		case queueName, jobName:
			message, _ := c.Settings[offer.MessageSetting].(map[string]any)
			if message == nil {
				message = map[string]any{}
			}
			targets = append(targets, target{c.Target, c.Kind, message})
		}
	}
	if len(targets) == 0 {
		return attrs
	}
	slices.SortFunc(targets, func(a, b target) int { return strings.Compare(a.name, b.name) })
	out := maps.Clone(attrs)
	out[targetsAttr] = targets
	return out
}

// Capabilities lists what a schedule can take from a connection.
func (Kind) Capabilities() []offer.Capability {
	return []offer.Capability{offer.CallsFunctions, offer.Principal, offer.SendsMessage}
}

// TargetKinds is what a schedule can connect to.
func (Kind) TargetKinds() []string { return []string{lambda.Name, queueName, jobName} }

// NeedsConnection marks a definition without one as a mistake.
func (Kind) NeedsConnection() {}

// CallEdge says what the connection to a function means.
func (Kind) CallEdge() offer.Edge {
	return offer.Edge{Type: "starts", Description: "starts", Data: offer.DataToTarget, Carries: offer.CarriesNoData}
}

// CheckReceived warns of each function that the schedule starts directly.
func (Kind) CheckReceived(attrs map[string]any, _ []offer.Rendered, _ []naming.Environment) []schema.FieldError {
	name, _ := attrs["name"].(string)
	var out []schema.FieldError
	for _, t := range targetsOf(attrs) {
		if t.message == nil {
			out = append(out, schema.FieldError{Code: diag.CodeScheduleStartsFunction, Field: lambda.ConnectionField(t.name),
				Summary: fmt.Sprintf("%q starts the function %q directly: a run that fails three times is lost", name, t.name),
				Hint:    "to keep it, connect the schedule to a queue, and the queue to the function"})
		}
	}
	return out
}

// DeliveredKey is never asked for: nothing that a schedule starts gives it values.
func (Kind) DeliveredKey(_, key string) string { return key }

// CheckKey refuses every value, as a schedule has no place for one.
func (Kind) CheckKey(key string) error {
	return fmt.Errorf("a schedule takes no values, and got %q", key)
}

// inputFor is the module's input for the targets of a connection, by all that the module lets the role do there, but for the
// use of a queue's key.
var inputFor = map[string]string{"sqs:SendMessage": "queue_arns", "states:StartExecution": "state_machine_arns"}

// ConnectionInputs gives the module the ARN of each queue and step function, and of the key of each queue that has one of the
// project's own.
func (Kind) ConnectionInputs(effects []offer.Rendered) (map[string]any, error) {
	out := map[string]any{"queue_arns": map[string]any{}}
	keys := map[string]any{}
	for _, r := range effects {
		p, ok := r.Policy()
		if key, is := encryptionkey.KeyIn(p); ok && is {
			keys[r.Source()] = key
			continue
		}
		if !ok || len(p.Resources) != 1 || len(p.Actions) != 1 || inputFor[p.Actions[0]] == "" {
			return nil, fmt.Errorf("schedule: internal error: %q gives something that a schedule has no use for", r.Source())
		}
		in := inputFor[p.Actions[0]]
		arns, _ := out[in].(map[string]any)
		if arns == nil {
			arns = map[string]any{}
			out[in] = arns
		}
		arns[r.Source()] = p.Resources[0]
	}
	if len(keys) > 0 {
		out["queue_keys"] = keys
	}
	return out, nil
}

// CallsFunctions is the functions that the schedule starts.
func (Kind) CallsFunctions(attrs map[string]any) []schema.FunctionUse {
	name, _ := attrs["name"].(string)
	var out []schema.FunctionUse
	for _, t := range targetsOf(attrs) {
		if t.message != nil {
			continue
		}
		out = append(out, schema.FunctionUse{
			Function: t.name, Field: lambda.ConnectionField(t.name), Shared: true, NoCaller: true,
			Unknown: diag.CodeConnectionTargetUnknown, Stated: diag.CodeScheduleFunctionTypes,
			Input: lambda.ScheduleStart, Output: lambda.ScheduleDone, Package: packageOf(t.name),
			Method: schema.GoName(name),
		})
	}
	return out
}

const (
	// Placeholder is what a message can have in a text, and dueTime what AWS puts the time in the place of:
	// https://docs.aws.amazon.com/scheduler/latest/UserGuide/managing-schedule-context-attributes.html
	Placeholder = "${due_at}"
	dueTime     = "<aws.scheduler.scheduled-time>"
	// awsKeyword is how each of AWS's keywords starts.
	awsKeyword = "<aws.scheduler."
	// maxInput is how long the text that AWS sends can be, in bytes.
	maxInput = 256 * 1024
)

// asText keeps Terraform from reading what a definition says as an expression.
var asText = strings.NewReplacer("${", "$${", "%{", "%%{")

// input is the JSON that the target gets.
func (t target) input(schedule string) (string, error) {
	v := t.message
	if v == nil { // see scheduleruntime.Start
		v = map[string]any{"schedule": schedule, "due_at": Placeholder}
	}
	// Not json.Marshal, which writes < in another way, and AWS would then not see its keyword. Terraform's
	// jsonencode does the same, so the module gets the text.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(filled(v)); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

// filled is a value with AWS's keyword for each placeholder. It is a copy.
func filled(v any) any {
	switch v := v.(type) {
	case string:
		return strings.ReplaceAll(v, Placeholder, dueTime)
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = filled(v[i])
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(v))
		for k := range v {
			out[k] = filled(v[k])
		}
		return out
	}
	return v
}

// CheckLinks checks the message for each queue and step function.
func (Kind) CheckLinks(links []emit.Connected) *schema.FieldError {
	for _, l := range links {
		message, ok := l.Settings[offer.MessageSetting].(map[string]any)
		if !ok || l.Kind != queueName && l.Kind != jobName {
			continue
		}
		field := lambda.SettingField(l.Target, offer.MessageSetting)
		if fe := checkText(field, message); fe != nil {
			return fe
		}
		text, err := target{l.Target, l.Kind, message}.input("")
		if err != nil {
			return &schema.FieldError{Code: diag.CodeScheduleMessage, Field: field,
				Summary: fmt.Sprintf("%q cannot be written as JSON: %v", field, err), Hint: "JSON has no infinity, and no number that is not one: write it as a text"}
		}
		if len(text) > maxInput {
			return &schema.FieldError{Code: diag.CodeScheduleMessage, Field: field,
				Summary: fmt.Sprintf("%q is %d bytes long as JSON, and AWS takes 256 KB", field, len(text)), Hint: "send less, such as where the rest is"}
		}
	}
	return nil
}

// anyPlaceholder is a placeholder, or the start of one.
var anyPlaceholder = regexp.MustCompile(`\$\{[^}]*\}?`)

// checkText checks each text in a value, and each name.
func checkText(field string, v any) *schema.FieldError {
	wrong := func(summary, hint string) *schema.FieldError {
		return &schema.FieldError{Code: diag.CodeScheduleMessage, Field: field, Summary: fmt.Sprintf("%q %s", field, summary), Hint: hint}
	}
	hasKeyword := func(s string) bool { return strings.Contains(strings.ToLower(s), awsKeyword) }
	switch v := v.(type) {
	case string:
		for _, p := range anyPlaceholder.FindAllString(v, -1) {
			if p != Placeholder {
				return wrong(fmt.Sprintf("has %q, and the only thing that a message can have filled in is %s", p, Placeholder),
					"use "+Placeholder+", which is the time that the run was due, or write it without ${")
			}
		}
		if hasKeyword(v) {
			return wrong("has a text that starts as AWS's own keywords do, "+awsKeyword+", and AWS could put something else there",
				"for the time that the run was due, write "+Placeholder)
		}
	case []any:
		for i, item := range v {
			if fe := checkText(fmt.Sprintf("%s[%d]", field, i), item); fe != nil {
				return fe
			}
		}
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(v)) {
			if strings.Contains(k, "${") || hasKeyword(k) {
				return wrong(fmt.Sprintf("has the name %q, and nothing is filled in in a name", k), "write the name as it is, and "+Placeholder+" only in a value")
			}
			if fe := checkText(field+"."+k, v[k]); fe != nil {
				return fe
			}
		}
	}
	return nil
}

// packageOf is where the code for the schedules of one function goes, below rdk-managed/.
func packageOf(function string) string { return path.Join(schedulesDir, function) }
