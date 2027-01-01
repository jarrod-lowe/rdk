package asl

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/openapi"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Spot is a place in a file, for a message.
type Spot struct {
	Line  int
	Field string // such as States.Put.Resource
}

// Direct is a step that uses something of AWS itself, and calls no function of the project.
type Direct struct {
	// Step is the step's name. Method is that of the function with which it is answered, for one that waits.
	Step, Method string
	// Connection is what it uses, by its name in the project. It is empty for something that rdk does not manage.
	Connection string
	// Action is what it does, such as dynamodb:putItem or aws-sdk:s3:getObject: its Resource without the start that all
	// have, and without the end that says for what AWS waits.
	Action string
	// Event is the name of the event that it sends, if it says one. EventAt is where.
	Event   string
	EventAt Spot
	// Output is the user's type for the answer, or a schema, for a step that waits for one.
	Output schema.TypeRef
	// Waits says that someone gives the result later, with a token, and Syncs that AWS waits for the end of what the
	// step starts.
	Waits, Syncs bool
	// OwnRetry says that the step has a Retry of its own.
	OwnRetry bool
	// At is where it says what it uses: its connection, or else its Resource.
	At, Resource Spot
	// Given says whether it has arguments, and Whole that all of them are one expression.
	Given, Whole bool
	// Expression says that this one expression is there, and JSONPath that the step is in the older language.
	Expression, JSONPath bool
	arguments            place
}

// Argument is one of a step's arguments.
type Argument struct {
	// Text is what it says, if Fixed: if no expression makes it when the job runs.
	Text  string
	Fixed bool
	Spot
}

// Argument is the one with this name.
func (d Direct) Argument(name string) (Argument, bool) {
	if !d.arguments.there() {
		return Argument{}, false
	}
	if a := d.arguments.at(name); a.there() {
		out := Argument{Spot: spot(a)}
		if a.node.Kind == openapi.Text && !strings.HasPrefix(a.node.Text, "{%") {
			out.Text, out.Fixed = a.node.Text, true
		}
		return out, true
	}
	a := d.arguments.at(name + ".$") // JSONPath's form of an expression
	if !a.there() {
		return Argument{}, false
	}
	return Argument{Spot: spot(a)}, true
}

// outputPattern is the use of a value that a custom Terraform module gives.
var outputPattern = regexp.MustCompile(`\$\{outputs\.([^{}]*)\}`)

// Outputs is each name in the arguments that is written as ${outputs.<name>}.
func (d Direct) Outputs() []Argument {
	var out []Argument
	var look func(p place)
	look = func(p place) {
		if p.node.Kind == openapi.Text {
			for _, m := range outputPattern.FindAllStringSubmatch(p.node.Text, -1) {
				out = append(out, Argument{Text: m[1], Spot: spot(p)})
			}
		}
		for i, item := range p.node.Items {
			if p.node.Kind == openapi.List {
				look(p.item(i))
			} else {
				look(p.at(item.Key))
			}
		}
	}
	if d.Given {
		look(d.arguments)
	}
	return out
}

func spot(p place) Spot { return Spot{p.node.Line, p.path} }

// Arguments is in a Definition where a step that calls no function has its arguments. The caller puts in what the
// connection gives.
type Arguments struct {
	Step  string
	Given any
}

// SendEvent is the Action with which a step sends events to an event bus.
const SendEvent = "aws-sdk:eventbridgev2:putRawEvents"

// Output is in a Definition where a step in JSONata sends an event with a connection, in place of its Output. AWS calls it
// a success too if it refused the event, so the caller puts a test there.
type Output struct {
	Step string
	// Given is what the file has, and Has whether it has any.
	Given any
	Has   bool
}

// DirectRetries is in a Definition where a step that calls no function has no Retry of its own.
type DirectRetries struct {
	Action string
	// Waits says that the step waits for an answer, or for the end of a job.
	Waits bool
}

// integration is the Resource of what a step can do with AWS. Which partition it says does not matter. A :2 is the
// second form of AWS's waiting for the end, whose result is JSON.
var integration = regexp.MustCompile(`^arn:aws(?:-[a-z]+)*:states:::((?:aws-sdk:)?[a-z0-9-]+:[A-Za-z0-9]+)(\.[A-Za-z]+(?::2)?)?$`)

// secretly are the actions that read a secret: a web address's login is in one.
var secretly = regexp.MustCompile(`^(http:invoke|aws-sdk:secretsmanager:.*)$`)

// namesFunction says whether a step names the function itself, as it does for one that rdk does not manage.
func namesFunction(p place) bool {
	a := p.at("Arguments")
	if !a.there() {
		a = p.at("Parameters")
	}
	return a.there() && (a.at("FunctionName").there() || a.at("FunctionName.$").there())
}

// direct reads a step that calls no function.
func (r *reader) direct(p place, name, language string, out map[string]any) {
	before := len(r.problems)
	resource, connection := p.at("Resource"), p.at(connectionWord)
	d := Direct{Step: name}
	if connection.there() {
		d.Connection, d.At = connection.node.Text, spot(connection)
		if connection.node.Kind != openapi.Text || d.Connection == "" {
			r.wrong(RuleConnection, connection, connectionWord+" has to be the name of something that the definition connects to", "write it as in the definition's connections")
		}
	}
	if !resource.there() {
		r.wrong(RuleAction, place{p.node, resource.path}, fmt.Sprintf("the step %q does not say what it does with %q", name, d.Connection), "write a Resource, such as arn:aws:states:::dynamodb:putItem")
		return
	}
	found := integration.FindStringSubmatch(resource.node.Text)
	if found == nil {
		r.wrong(RuleAction, resource, fmt.Sprintf("%q is not something that a step can do", resource.node.Text), "write one of AWS's integrations, such as arn:aws:states:::dynamodb:putItem or arn:aws:states:::aws-sdk:s3:getObject")
		return
	}
	d.Action, d.Resource = found[1], spot(resource)
	d.Waits, d.Syncs = found[2] == waits, strings.HasPrefix(found[2], syncs)
	if !connection.there() {
		d.At = d.Resource
	}
	r.ends(p, d, found[2])
	r.waiting(p, name, d.Waits)
	if d.Waits {
		d.Method = methodName(name)
		if d.Method == "" {
			r.wrong(RuleWait, p, fmt.Sprintf("the step's name %q cannot be that of a method in Go, with which a function answers it", name), "begin it with a letter, and use only letters, digits, spaces, dashes and underscores")
		}
	}
	word, reference := "Arguments", "$states.context.Task.Token"
	if language == jsonpath {
		word, reference = "Parameters", "$$.Task.Token"
	}
	d.arguments = p.at(word)
	d.Given = d.arguments.there()
	d.Whole = d.Given && d.arguments.node.Kind != openapi.Map
	if d.Waits && !(d.Given && has(d.arguments.node, reference)) {
		r.wrong(RuleWait, keyPlace(d.arguments, p, word), fmt.Sprintf("the step %q waits for an answer, and gives nobody the token to answer with", name), "send "+reference+" to whoever answers, for example in the message")
	}
	d.JSONPath, d.Expression = language == jsonpath, d.Whole && expression(d.arguments.node)
	r.event(p, &d)
	d.Output = r.types(p, d)
	if len(r.problems) > before {
		return
	}
	_, d.OwnRetry = out["Retry"]
	r.directs = append(r.directs, d)
	out["Resource"] = Integration(found[1] + found[2])
	if d.Given || d.Connection != "" {
		out[word] = Arguments{name, out[word]}
	}
	if d.Action == SendEvent && d.Connection != "" && language == jsonata {
		given, has := out["Output"]
		out["Output"] = Output{name, given, has}
	}
	if !d.OwnRetry {
		out["Retry"] = DirectRetries{d.Action, d.Waits || d.Syncs}
	}
}

// ends checks what a step does with AWS, and for what AWS waits.
func (r *reader) ends(p place, d Direct, end string) {
	at := p.at("Resource")
	switch {
	case secretly.MatchString(d.Action):
		r.wrong(RuleSecret, at, fmt.Sprintf("%s reads a secret, and a step never does", d.Action), "call a function with "+functionWord+", which connects to the secret: only a function's code can read one")
	case d.Syncs && d.Connection != "" && strings.HasPrefix(d.Action, "states:"):
		r.wrong(RuleNotYet, at, "a step cannot wait for the end of another step function's job", "end the Resource with "+waits+", give the job the token in its Input, and let its last step answer with it")
	case d.Syncs && d.Connection != "":
		r.wrong(RuleNotYet, at, "a step with a connection cannot wait for the end of what it starts", "remove "+end+" from the Resource")
	case d.Syncs && r.express:
		r.wrong(RuleWait, at, "an express job cannot wait for the end of what it starts", "use type: standard in the definition, or a step that does not wait")
	case end != "" && !d.Waits && !d.Syncs:
		r.wrong(RuleAction, at, fmt.Sprintf("AWS has no Resource that ends with %s", end), "it can end with "+waits+", or with "+syncs+" where AWS has that")
	}
}

// event reads the name of the event that a step sends.
func (r *reader) event(p place, d *Direct) {
	at := p.at(eventWord)
	switch {
	case !at.there():
	case d.Action != SendEvent || d.Connection == "":
		r.wrong(RuleAction, at, eventWord+" is only for a step that sends an event to an event bus of the project", "remove it, or write "+connectionWord+" with the bus, and the Resource arn:aws:states:::"+SendEvent)
	case at.node.Kind != openapi.Text || at.node.Text == "" || strings.HasPrefix(at.node.Text, "{%"):
		r.wrong(RuleAction, at, eventWord+" has to be the name of an event", "write it as in the definition's connection to the bus. It is the same each time, so it cannot be an expression")
	default:
		d.Event, d.EventAt = at.node.Text, spot(at)
	}
}

// types is the type of the answer, for a step that waits for one. No other step without a function has a type.
func (r *reader) types(p place, d Direct) schema.TypeRef {
	refuse := func(word, only string) {
		for _, w := range []string{word, word + schemaEnd} {
			if at := p.at(w); at.there() {
				r.wrong(RuleFunction, at, w+" is only for a step that calls a function"+only, "remove it")
			}
		}
	}
	refuse(inputWord, "")
	if !d.Waits {
		refuse(outputWord, ", or that waits for an answer")
		return schema.TypeRef{}
	}
	ref, there := r.typeRef(p, outputWord)
	if !there {
		r.wrong(RuleWait, place{p.node, p.at(outputWord).path}, fmt.Sprintf("the step %q does not say the type of the answer that it waits for", d.Step), "write "+outputWord+": and the name of a Go type, such as Answer. rdk makes the type's file once, and it is yours. Or write "+outputWord+schemaEnd+": and the name of a schema")
	}
	return ref
}

// has says whether a text in n has this in it.
func has(n *openapi.Node, text string) bool {
	if n.Kind == openapi.Text && strings.Contains(n.Text, text) {
		return true
	}
	for _, item := range n.Items {
		if has(item, text) {
			return true
		}
	}
	return false
}
