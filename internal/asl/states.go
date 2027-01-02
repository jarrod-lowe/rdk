package asl

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/openapi"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// check looks at the value of a field. Nil is for one that is right whatever it says, or that something else
// checks.
type check func(r *reader, at place)

// stateType is what one Type of step has.
type stateType struct {
	// both is the fields of both languages, and data and path those of JSONata and of JSONPath alone.
	both, data, path map[string]check
	// ends says that the job is over with it, and chooses that it says by itself where it leads.
	ends, chooses bool
}

var topFields = map[string]check{"Comment": text, "QueryLanguage": nil, "StartAt": nil, "States": nil, "TimeoutSeconds": seconds, "Version": text}

// scopeFields is for a branch and for what a Map does.
var scopeFields = map[string]check{"Comment": text, "StartAt": nil, "States": nil}

var processorFields = map[string]check{"Comment": text, "ProcessorConfig": processor, "StartAt": nil, "States": nil}

// The fields that most types have.
var (
	inOut     = map[string]check{"InputPath": path, "OutputPath": path}
	resulting = map[string]check{"InputPath": path, "OutputPath": path, "Parameters": nil, "ResultPath": path, "ResultSelector": nil}
	handling  = map[string]check{"Catch": nil, "Retry": retries}
)

var types = map[string]stateType{
	"Task": {
		both: with(handling, map[string]check{"HeartbeatSeconds": secondsOr, "Resource": text, "TimeoutSeconds": secondsOr, functionWord: nil, connectionWord: nil, eventWord: nil, inputWord: nil, outputWord: nil, inputWord + schemaEnd: nil, outputWord + schemaEnd: nil}),
		data: map[string]check{"Arguments": nil},
		path: with(resulting, map[string]check{"HeartbeatSecondsPath": path, "TimeoutSecondsPath": path}),
	},
	"Pass":     {path: with(resulting, map[string]check{"Result": nil})},
	"Wait":     {both: map[string]check{"Seconds": waitSeconds, "Timestamp": text}, path: with(inOut, map[string]check{"SecondsPath": path, "TimestampPath": path})},
	"Choice":   {both: map[string]check{"Choices": nil, "Default": nil}, path: inOut, chooses: true},
	"Succeed":  {path: inOut, ends: true},
	"Fail":     {both: map[string]check{"Cause": text, "Error": text}, path: map[string]check{"CausePath": path, "ErrorPath": path}, ends: true},
	"Parallel": {both: with(handling, map[string]check{"Branches": nil}), data: map[string]check{"Arguments": nil}, path: resulting},
	"Map": {
		both: with(handling, map[string]check{"ItemProcessor": nil, "ItemSelector": nil, "MaxConcurrency": countOr}),
		data: map[string]check{"Items": nil},
		path: with(resulting, map[string]check{"ItemsPath": path, "MaxConcurrencyPath": path}),
	},
}

// distributed is what a Map has only if it runs each item as a job of its own. rdk's roles have no permission to
// read or stop jobs, which that needs.
var distributed = []string{"ItemBatcher", "ItemReader", "Label", "ResultWriter", "ToleratedFailureCount", "ToleratedFailureCountPath", "ToleratedFailurePercentage", "ToleratedFailurePercentagePath"}

func with(sets ...map[string]check) map[string]check {
	out := map[string]check{}
	for _, s := range sets {
		for k, v := range s {
			out[k] = v
		}
	}
	return out
}

// fields is what a step of this type has in a language.
func (t stateType) fields(language string) map[string]check {
	out := with(t.both, map[string]check{"Comment": text, "QueryLanguage": nil, "Type": nil})
	if !t.ends && !t.chooses {
		out["End"], out["Next"] = nil, nil
	}
	if !t.ends {
		out["Assign"] = nil
	}
	if language == jsonpath {
		return with(out, t.path)
	}
	if !t.is("Fail") {
		out["Output"] = nil
	}
	return with(out, t.data)
}

func (t stateType) is(name string) bool {
	_, has := t.both["Cause"]
	return name == "Fail" && has
}

// state reads one step. It returns the step for AWS, and the names of those that it leads to.
func (r *reader) state(p place, name string, states place) (map[string]any, []string) {
	language := r.languageOf(p)
	kind := p.at("Type")
	if !kind.there() {
		r.wrong(RuleStructure, keyPlace(kind, p, "Type"), fmt.Sprintf("the step %q has no Type", name), "write one of "+strings.Join(typeNames(), ", "))
		return nil, nil
	}
	t, known := types[kind.node.Text]
	if !known {
		r.wrong(RuleStructure, kind, fmt.Sprintf("AWS has no type of step %q", kind.node.Text), "write one of "+strings.Join(typeNames(), ", "))
		return nil, nil
	}
	fields := t.fields(language)
	out := map[string]any{}
	for _, item := range p.node.Items {
		at := p.at(item.Key)
		c, known := fields[item.Key]
		if !known {
			r.wrongField(at, item.Key, kind.node.Text, t, language, fields)
			continue
		}
		if c != nil {
			c(r, at)
		}
		if !strings.HasPrefix(item.Key, ourWords) {
			out[item.Key] = item.Value()
		}
	}
	if language == jsonata {
		r.noPaths(p)
	}
	leads := r.leads(p, name, t, states)
	switch kind.node.Text {
	case "Task":
		r.task(p, name, language, out)
	case "Wait":
		r.one(p, "Seconds", "Timestamp", "SecondsPath", "TimestampPath")
	case "Choice":
		leads = append(leads, r.choices(p, language, states)...)
	case "Parallel":
		branches := p.at("Branches")
		if !branches.there() || branches.node.Kind != openapi.List || len(branches.node.Items) == 0 {
			r.wrong(RuleStructure, keyPlace(branches, p, "Branches"), "a step of the type Parallel needs a list of Branches", "write each with a StartAt and States of its own")
			break
		}
		var all []any
		for i := range branches.node.Items {
			all = append(all, r.inner(branches.item(i), scopeFields))
		}
		out["Branches"] = all
	case "Map":
		each := p.at("ItemProcessor")
		if !each.there() {
			r.wrong(RuleStructure, keyPlace(each, p, "ItemProcessor"), "a step of the type Map needs an ItemProcessor", "write what to do with each item, with a StartAt and States of its own")
			break
		}
		out["ItemProcessor"] = r.inner(each, processorFields)
	}
	return out, leads
}

func (r *reader) inner(p place, fields map[string]check) map[string]any {
	if p.node.Kind != openapi.Map {
		r.wrong(RuleStructure, p, "this has to have a StartAt and States", "write them as at the top of the file")
		return nil
	}
	return r.scope(p, fields)
}

func typeNames() []string {
	var out []string
	for name := range types {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// wrongField reports a field that a step of this type cannot have.
func (r *reader) wrongField(at place, key, kind string, t stateType, language string, fields map[string]check) {
	other := jsonata
	if language == jsonata {
		other = jsonpath
	}
	_, inOther := t.fields(other)[key]
	switch {
	case kind == "Map" && slices.Contains(distributed, key):
		r.wrong(RuleNotYet, at, key+" is for a Map that runs each item as a job of its own, which rdk does not have yet", "leave it out: the items are then steps of the same job, at most 40 at once")
	case kind == "Map" && key == "Iterator":
		r.wrong(RuleStructure, at, "Iterator is the old name of ItemProcessor", "write ItemProcessor")
	case kind == "Task" && key == "Credentials":
		r.wrong(RuleNotYet, at, "a step uses the role that rdk makes for the step function, and no other", "leave Credentials out, and let the function use the other role")
	case inOther:
		hint := "write it in JSONata: Arguments or Output, with {% ... %} around an expression"
		if language == jsonpath {
			hint = "write QueryLanguage: JSONata in the step, or use Parameters, ResultSelector and ResultPath"
		}
		r.wrong(RuleStructure, at, fmt.Sprintf("%s is only for %s, and this step is in %s", key, other, language), hint)
	default:
		r.unknown(at, key, "for a step of the type "+kind, fields)
	}
}

// noPaths reports the first field in a JSONata step whose name ends as those of JSONPath do: AWS would send it
// as it is.
func (r *reader) noPaths(p place) {
	for _, key := range []string{"Arguments", "Output", "Assign", "Items", "ItemSelector"} {
		var look func(at place) bool
		look = func(at place) bool {
			for i, item := range at.node.Items {
				if at.node.Kind == openapi.List {
					if look(at.item(i)) {
						return true
					}
					continue
				}
				in := at.at(item.Key)
				if strings.HasSuffix(item.Key, ".$") {
					r.wrong(RuleStructure, in, fmt.Sprintf("the name %q ends in .$, as in JSONPath, and this step is in JSONata", item.Key),
						fmt.Sprintf("write %s: \"{%% $states.input %%}\", with the expression that you need", strings.TrimSuffix(item.Key, ".$")))
					return true
				}
				if look(in) {
					return true
				}
			}
			return false
		}
		if at := p.at(key); at.there() {
			look(at)
		}
	}
}

// leads reads where a step leads by Next and by Catch, and that it says so.
func (r *reader) leads(p place, name string, t stateType, states place) []string {
	var out []string
	next, end := p.at("Next"), p.at("End")
	switch {
	case t.ends || t.chooses:
	case next.there() && end.there():
		r.wrong(RuleFlow, end, fmt.Sprintf("the step %q has both a Next and an End", name), "keep the one that is right")
	case next.there():
		out = append(out, r.leadsTo(next, states))
	case !end.there():
		r.wrong(RuleFlow, p, fmt.Sprintf("the step %q leads nowhere", name), "write Next: and the name of a step, or End: true if the job is over with it")
	case !end.node.Truth:
		r.wrong(RuleFlow, end, "End can only be true", "write End: true, or a Next in its place")
	}
	catch := p.at("Catch")
	if !catch.there() {
		return out
	}
	r.errorList(catch, func(at place, item *openapi.Node) {
		for _, f := range item.Items {
			if !slices.Contains([]string{"Assign", "Comment", "ErrorEquals", "Next", "Output", "ResultPath"}, f.Key) {
				r.wrong(RuleStructure, at.at(f.Key), fmt.Sprintf("AWS has no field %q in a Catch", f.Key), "it can have ErrorEquals, Next, Output and Assign")
			}
		}
		to := at.at("Next")
		if !to.there() {
			r.wrong(RuleFlow, place{at.node, to.path}, "this Catch leads nowhere", "write Next: and the name of the step for the error")
			return
		}
		out = append(out, r.leadsTo(to, states))
	})
	return out
}

// errorList reads a Retry or a Catch, whose entries each have a list of errors. do looks at the rest of an entry.
func (r *reader) errorList(list place, do func(at place, item *openapi.Node)) {
	if list.node.Kind != openapi.List {
		r.wrong(RuleStructure, list, "this has to be a list", "write each entry with - ErrorEquals: and a list of errors")
		return
	}
	for i, item := range list.node.Items {
		at := list.item(i)
		errors := at.at("ErrorEquals")
		if item.Kind != openapi.Map || !errors.there() || errors.node.Kind != openapi.List || len(errors.node.Items) == 0 {
			r.wrong(RuleStructure, at, "each entry needs ErrorEquals, a list of errors", "write ErrorEquals: [States.ALL] for all errors")
			continue
		}
		for _, e := range errors.node.Items {
			if e.Kind != openapi.Text {
				r.wrong(RuleStructure, errors, "an error is a name", "write it as text")
			}
			if e.Text == "States.ALL" && (len(errors.node.Items) > 1 || i < len(list.node.Items)-1) {
				r.wrong(RuleStructure, errors, "States.ALL has to be alone, and in the last entry", "move it to an entry of its own at the end")
			}
		}
		do(at, item)
	}
}

func retries(r *reader, list place) {
	fields := map[string]check{"BackoffRate": rate, "Comment": text, "ErrorEquals": nil, "IntervalSeconds": seconds, "JitterStrategy": jitter, "MaxAttempts": count, "MaxDelaySeconds": seconds}
	r.errorList(list, func(at place, item *openapi.Node) {
		for _, f := range item.Items {
			c, known := fields[f.Key]
			if !known {
				r.unknown(at.at(f.Key), f.Key, "in a Retry", fields)
			} else if c != nil {
				c(r, at.at(f.Key))
			}
		}
	})
}

// choices reads where a Choice leads.
func (r *reader) choices(p place, language string, states place) []string {
	var out []string
	if d := p.at("Default"); d.there() {
		out = append(out, r.leadsTo(d, states))
	}
	list := p.at("Choices")
	if !list.there() || list.node.Kind != openapi.List || len(list.node.Items) == 0 {
		r.wrong(RuleStructure, keyPlace(list, p, "Choices"), "a step of the type Choice needs a list of Choices", `write each with a Condition, such as "{% $states.input.age > 30 %}", and a Next`)
		return out
	}
	for i, item := range list.node.Items {
		at := list.item(i)
		if item.Kind != openapi.Map {
			r.wrong(RuleStructure, at, "a choice is a mapping", "write a Condition and a Next")
			continue
		}
		if language == jsonata {
			for _, f := range item.Items {
				if !slices.Contains([]string{"Assign", "Comment", "Condition", "Next", "Output"}, f.Key) {
					r.wrong(RuleStructure, at.at(f.Key), fmt.Sprintf("AWS has no field %q in a choice in JSONata", f.Key), `write what decides as a Condition, such as "{% $states.input.age > 30 %}"`)
				}
			}
			if c := at.at("Condition"); !c.there() {
				r.wrong(RuleStructure, keyPlace(c, at, "Condition"), "a choice needs a Condition", `write one, such as "{% $states.input.age > 30 %}"`)
			} else if c.node.Kind != openapi.Bool && !expression(c.node) {
				r.wrong(RuleStructure, c, "a Condition is an expression, or true or false", `write it as "{% ... %}"`)
			}
		}
		next := at.at("Next")
		if !next.there() {
			r.wrong(RuleFlow, place{at.node, next.path}, "this choice leads nowhere", "write Next: and the name of a step")
			continue
		}
		out = append(out, r.leadsTo(next, states))
	}
	return out
}

// one checks that exactly one of these is there.
func (r *reader) one(p place, names ...string) {
	var have []string
	for _, n := range names {
		if p.at(n).there() {
			have = append(have, n)
		}
	}
	if len(have) != 1 {
		r.wrong(RuleStructure, p, "a step of the type Wait needs one of Seconds and Timestamp", "write how long it waits: Seconds: 3600")
	}
}

func expression(n *openapi.Node) bool {
	return n.Kind == openapi.Text && strings.HasPrefix(n.Text, "{%") && strings.HasSuffix(n.Text, "%}")
}

func text(r *reader, at place) {
	if at.node.Kind != openapi.Text {
		r.wrong(RuleStructure, at, "this has to be text", "write it in quotes")
	}
}

func path(r *reader, at place) {
	if at.node.Kind != openapi.Text && at.node.Kind != openapi.Null {
		r.wrong(RuleStructure, at, "this has to be a path", "write it as text, such as $.job")
	}
}

// whole is a whole number, or -1.
func whole(n *openapi.Node) int {
	if n == nil || n.Kind != openapi.Number {
		return -1
	}
	v, err := strconv.Atoi(n.Text)
	if err != nil {
		return -1
	}
	return v
}

func between(r *reader, at place, least int) {
	if n := whole(at.node); n < least || n > maxSeconds {
		r.wrong(RuleStructure, at, fmt.Sprintf("this has to be a whole number from %d to %d", least, maxSeconds), "write the number without quotes")
	}
}

func seconds(r *reader, at place) { between(r, at, 1) }
func count(r *reader, at place)   { between(r, at, 0) }

func secondsOr(r *reader, at place) {
	if !expression(at.node) {
		seconds(r, at)
	}
}

func countOr(r *reader, at place) {
	if !expression(at.node) {
		count(r, at)
	}
}

func waitSeconds(r *reader, at place) {
	if !expression(at.node) {
		count(r, at)
	}
	if r.express && whole(at.node) >= expressSeconds {
		r.wrong(RuleWait, at, fmt.Sprintf("it waits %s seconds, and an express job ends after %d", at.node.Text, expressSeconds), "wait for less, or use type: standard")
	}
}

func rate(r *reader, at place) {
	if f, err := strconv.ParseFloat(at.node.Text, 64); at.node.Kind != openapi.Number || err != nil || f < 1 {
		r.wrong(RuleStructure, at, "this has to be a number of 1 or more", "write how many times longer each wait is, such as 2")
	}
}

func jitter(r *reader, at place) {
	if at.node.Text != "FULL" && at.node.Text != "NONE" {
		r.wrong(RuleStructure, at, "JitterStrategy is FULL or NONE", "write FULL to spread the tries")
	}
}

func processor(r *reader, at place) {
	for _, item := range at.node.Items {
		if item.Key != "Mode" {
			r.wrong(RuleNotYet, at.at(item.Key), item.Key+" is for a Map that runs each item as a job of its own, which rdk does not have yet", "leave ProcessorConfig out")
		} else if item.Text != "INLINE" {
			r.wrong(RuleNotYet, at.at(item.Key), "a Map that runs each item as a job of its own needs permissions that rdk does not give yet", "leave ProcessorConfig out: the items are then steps of the same job, at most 40 at once")
		}
	}
}

var (
	goType = regexp.MustCompile(`^[A-Z][A-Za-z0-9_]*$`)
	// resultField is a use of one field of a step's result.
	resultField = regexp.MustCompile(`\$states\.result\.([A-Za-z_][A-Za-z0-9_]*)`)
	// invokeFields is what AWS gives for a call of a function, in which Payload has what the function returned.
	invokeFields = []string{"ExecutedVersion", "FunctionError", "LogResult", "Payload", "SdkHttpMetadata", "SdkResponseMetadata", "StatusCode"}
)

// task reads a step that does work. In out, it puts what AWS needs in place of rdk's words.
func (r *reader) task(p place, name, language string, out map[string]any) {
	resource, function := p.at("Resource"), p.at(functionWord)
	called := ""
	if resource.there() {
		called = resource.node.Text
	}
	if connection := p.at(connectionWord); connection.there() {
		if function.there() {
			r.wrong(RuleConnection, connection, fmt.Sprintf("the step %q has both %s and %s", name, functionWord, connectionWord), "a step does one thing: keep the one that is right, and give the other a step of its own")
			return
		}
		r.direct(p, name, language, out)
		return
	}
	if !function.there() {
		switch {
		case called == "":
			r.wrong(RuleFunction, p, fmt.Sprintf("the step %q does not say what it does", name), "write "+functionWord+": and the name of a function in the definition's connections, or "+connectionWord+" and a Resource")
		case strings.Contains(called, ":lambda:") && !(ownInvoke.MatchString(called) && namesFunction(p)):
			r.wrong(RuleFunction, resource, "a step says which function it calls with "+functionWord, "write "+functionWord+": and the function's name in the definition, and remove the Resource unless the step waits for an answer. For a function that rdk does not manage, write arn:aws:states:::"+invoke+" and its FunctionName in Arguments")
		default:
			r.direct(p, name, language, out)
		}
		return
	}
	if at := p.at(eventWord); at.there() {
		r.wrong(RuleFunction, at, eventWord+" is only for a step that sends an event to an event bus of the project", "remove it, or send the event in a step of its own")
	}
	c := Call{Step: name, Method: methodName(name), Function: function.node.Text, Waits: strings.HasSuffix(called, waits), Line: function.node.Line, Field: function.path}
	before := len(r.problems)
	if function.node.Kind != openapi.Text || c.Function == "" {
		r.wrong(RuleFunction, function, functionWord+" has to be the name of a function", "write it as in the definition's connections")
	}
	if c.Method == "" {
		r.wrong(RuleFunction, p, fmt.Sprintf("the step's name %q cannot be that of a method in Go, which the function has for it", name), "begin it with a letter, and use only letters, digits, spaces, dashes and underscores")
	}
	if called != "" && !ownInvoke.MatchString(called) {
		r.wrong(RuleFunction, resource, fmt.Sprintf("a step with %s cannot have the Resource %q", functionWord, called), "remove it, or write arn:aws:states:::"+invoke+waits+" if the step waits for an answer")
	}
	for _, t := range []struct {
		word, about string
		to          *schema.TypeRef
	}{{inputWord, "what the function gets", &c.Input}, {outputWord, "the step's result", &c.Output}} {
		ref, there := r.typeRef(p, t.word)
		if !there {
			r.wrong(RuleFunction, place{p.node, p.at(t.word).path}, fmt.Sprintf("the step %q does not say the type of %s", name, t.about), "write "+t.word+": and the name of a Go type, such as EraseJob. rdk makes the type's file once, and it is yours. Or write "+t.word+schemaEnd+": and the name of a schema")
		}
		*t.to = ref
	}
	if language == jsonpath {
		r.wrong(RuleNotYet, function, "a step that calls a function has to be in JSONata, as rdk hands its input over in that", "write QueryLanguage: JSONata in this step; the others can stay as they are")
	}
	r.waiting(p, name, c.Waits)
	r.results(p, c)
	if len(r.problems) > before {
		return
	}
	_, c.OwnRetry = out["Retry"]
	r.calls = append(r.calls, c)
	out["Resource"] = Integration(invoke)
	input, given := out["Arguments"]
	if !given {
		input = "{% $states.input %}"
	}
	payload := map[string]any{"step_function": r.name, "step": name, "method": c.Method, "input": input}
	if c.Waits {
		out["Resource"] = Integration(invoke + waits)
		payload["token"] = "{% $states.context.Task.Token %}"
	} else if _, own := out["Output"]; !own {
		out["Output"] = "{% $states.result.Payload %}"
	}
	out["Arguments"] = map[string]any{"FunctionName": FunctionARN(c.Function), "Payload": payload}
	if !c.OwnRetry {
		out["Retry"] = Retries{c.Function, c.Waits}
	}
}

// typeRef is the type that a step names with a word, or the schema that it names with the other form of that. there says
// whether it has either, right or wrong.
func (r *reader) typeRef(p place, word string) (ref schema.TypeRef, there bool) {
	typ, named := p.at(word), p.at(word+schemaEnd)
	function := ""
	if at := p.at(functionWord); at.there() {
		function = at.node.Text
	}
	switch {
	case typ.there() && named.there():
		r.wrong(RuleFunction, named, "the step has both "+word+" and "+word+schemaEnd, "keep the one that is right")
	case typ.there():
		name := r.goType(typ)
		r.named = append(r.named, schema.SchemaUse{Type: name, Line: typ.node.Line, Field: typ.path, Function: function, Back: word == outputWord})
		return schema.TypeRef{Type: name}, true
	case !named.there():
		return schema.TypeRef{}, false
	case named.node.Kind != openapi.Text || !schema.IsSchemaName(named.node.Text):
		r.wrong(RuleFunction, named, word+schemaEnd+" has to be the name of a schema", "write that of its file in "+schema.SchemasDir+"/, without .yaml, such as erase-job, or of another repository's with its source first, such as mailer/erase-job")
	default:
		r.schemas = append(r.schemas, schema.SchemaUse{Name: named.node.Text, Line: named.node.Line, Field: named.path, Function: function, Back: word == outputWord})
		return schema.TypeRef{Schema: named.node.Text}, true
	}
	return schema.TypeRef{}, true
}

// goType is a name of a type of the user's, or "" if it cannot be one.
func (r *reader) goType(at place) string {
	if at.node.Kind != openapi.Text || !goType.MatchString(at.node.Text) || at.node.Text == "Handler" || at.node.Text == "New" {
		r.wrong(RuleFunction, at, at.path[strings.LastIndex(at.path, ".")+1:]+" has to be the name of a Go type of yours", "begin it with a capital letter, and use only letters and digits, such as EraseJob. Handler and New are taken")
		return ""
	}
	return at.node.Text
}

// waiting checks the limits of a step that waits for an answer, and that nothing else has them wrong.
func (r *reader) waiting(p place, name string, waits bool) {
	limit, beat := p.at("TimeoutSeconds"), p.at("HeartbeatSeconds")
	if waits {
		if r.express {
			r.wrong(RuleWait, p.at("Resource"), "an express job cannot wait for an answer", "use type: standard in the definition, or a step that does not wait")
		} else if !limit.there() {
			r.wrong(RuleWait, place{p.node, limit.path}, fmt.Sprintf("the step %q waits for an answer, and has no limit: without one it could wait for a year", name), "write TimeoutSeconds: and how long someone has to answer, such as 1209600 for two weeks")
		}
	}
	if l, b := whole(limit.node), whole(beat.node); l > 0 && b >= l {
		r.wrong(RuleWait, beat, "HeartbeatSeconds has to be less than TimeoutSeconds", "it is how long the step may be silent")
	}
}

// results finds a use of a function's result that skips the Payload, which the function's own fields are in.
func (r *reader) results(p place, c Call) {
	if c.Waits {
		return // the result is the answer
	}
	for _, key := range []string{"Output", "Assign"} {
		at := p.at(key)
		var look func(n *openapi.Node) bool
		look = func(n *openapi.Node) bool {
			if n.Kind == openapi.Text {
				for _, m := range resultField.FindAllStringSubmatch(n.Text, -1) {
					if !slices.Contains(invokeFields, m[1]) {
						r.wrong(RuleFunction, place{n, at.path}, fmt.Sprintf("$states.result has no field %q: what the function returned is in $states.result.Payload", m[1]), "write $states.result.Payload."+m[1])
						return true
					}
				}
			}
			return slices.ContainsFunc(n.Items, look)
		}
		if at.there() {
			look(at.node)
		}
	}
}
