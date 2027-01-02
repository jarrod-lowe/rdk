// Package asl reads the steps of a step function: a file of the user's in the Amazon States Language, with
// words of rdk's own that say which function a step calls, or which connection it uses (DD-80). AWS has no checker that works without an
// account, so this has rdk's. It gives back the steps as AWS takes them, without rdk's words.
//
// The language: https://states-language.net and
// https://docs.aws.amazon.com/step-functions/latest/dg/concepts-amazon-states-language.html
package asl

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jarrod-lowe/rdk/internal/openapi"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Rule is the group of rules that a problem is against, for its documented code.
type Rule string

// The groups.
const (
	// RuleSyntax is for a file that is not one readable YAML or JSON document.
	RuleSyntax Rule = "syntax"
	// RuleStructure is for a type, a field or a value that AWS does not have.
	RuleStructure Rule = "structure"
	// RuleFlow is for a step that leads nowhere, or that nothing leads to.
	RuleFlow Rule = "flow"
	// RuleFunction is for a call of a function that does not say what rdk needs, or says it wrongly.
	RuleFunction Rule = "function"
	// RuleWait is for a step that waits for an answer, and must not or has no limit.
	RuleWait Rule = "wait"
	// RuleConnection is for a step that does not say rightly which connection it uses.
	RuleConnection Rule = "connection"
	// RuleAction is for a step that does not say rightly what it does with AWS.
	RuleAction Rule = "action"
	// RuleSecret is for a step that would read a secret.
	RuleSecret Rule = "secret"
	// RuleNotYet is for what is right for AWS, and rdk does not have yet.
	RuleNotYet Rule = "not-yet"
)

// Problem is one thing that is wrong with a file.
type Problem struct {
	Rule    Rule
	Line    int    // from 1; 0 if it is not known
	Field   string // the place in the file, such as States.AskOwner.Next
	Summary string
	Hint    string
}

// Call is a step that calls a function.
type Call struct {
	// Step is the step's name, and Method that of the function's method for it.
	Step, Method string
	Function     string
	// Input and Output are the user's types for what the function gets, and for the step's result, or the project's schemas.
	Input, Output schema.TypeRef
	// Waits says that someone else gives the result later, with a token.
	Waits bool
	// OwnRetry says that the step has a Retry of its own, so the connection's waits are not for it.
	OwnRetry bool
	Line     int
	Field    string // where it names the function
}

// Machine is what a file says.
type Machine struct {
	// Definition is for AWS. Its values are those of encoding/json with UseNumber, but for a FunctionARN, an
	// Integration, a Retries, a DirectRetries, an Arguments and an Output, which the caller has to fill in.
	Definition map[string]any
	// Calls are the steps that call functions, and Directs those that use something else of AWS, in the file's order.
	Calls   []Call
	Directs []Direct
	// Schemas is each place where a step names a schema, in the file's order.
	Schemas []schema.SchemaUse
	// Types is each place where one names a Go type instead, in the same order.
	Types []schema.SchemaUse
}

// FunctionARN is in a Definition where AWS wants the ARN of this function.
type FunctionARN string

// Integration is in a Definition where AWS wants the ARN of something that a step can do, such as lambda:invoke. It is
// the end of the ARN: the partition before it is the environment's.
type Integration string

// Retries is in a Definition where a step gets the retries of the connection to its function, as it has none of
// its own.
type Retries struct {
	Function string
	Waits    bool
}

const (
	// jsonata and jsonpath are the two languages for expressions. AWS's default is the older one, and rdk's is not.
	jsonata  = "JSONata"
	jsonpath = "JSONPath"

	functionWord = "x-rdk-function"
	inputWord    = "x-rdk-input"
	outputWord   = "x-rdk-output"
	// schemaEnd is how each of the two ends that names a schema in place of a type.
	schemaEnd      = "-schema"
	connectionWord = "x-rdk-connection"
	eventWord      = "x-rdk-event"
	ourWords       = "x-rdk-"

	invoke = "lambda:invoke"
	// waits is the end of a Resource with which AWS waits for an answer, and syncs that with which it waits for the end.
	waits = ".waitForTaskToken"
	syncs = ".sync"

	// The limits are AWS's: https://docs.aws.amazon.com/step-functions/latest/dg/service-quotas.html
	maxName    = 80
	maxSeconds = 99999999
	// expressSeconds is how long an express job can run.
	expressSeconds = 300
)

// ownInvoke is the Resource of a call of a function, as a file can have it. Which partition it says does not matter,
// as one file is for environments in any of them.
var ownInvoke = regexp.MustCompile(`^arn:aws(-[a-z]+)*:states:::` + invoke + `(` + regexp.QuoteMeta(waits) + `)?$`)

// Parse reads a file for the step function with this name. express says that the step function is of that type, whose jobs cannot wait for an answer.
func Parse(raw []byte, file, name string, express bool) (Machine, []Problem) {
	root, bad := openapi.ReadTree(raw, file)
	if bad != nil {
		return Machine{}, []Problem{{RuleSyntax, bad.Line, "", bad.Summary, bad.Hint}}
	}
	r := &reader{name: name, express: express, names: map[string]int{}}
	if root.Kind != openapi.Map {
		return Machine{}, []Problem{{RuleStructure, root.Line, "", "the file is not a mapping with StartAt and States", "start it with StartAt: and the name of the first step"}}
	}
	r.language = jsonata
	if l := (place{node: root}).at("QueryLanguage"); l.there() && l.node.Text == jsonpath {
		r.language = jsonpath
	}
	definition := r.scope(place{node: root}, topFields)
	if len(r.problems) > 0 {
		slices.SortStableFunc(r.problems, func(a, b Problem) int { return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Field, b.Field)) })
		return Machine{}, r.problems
	}
	if _, has := definition["QueryLanguage"]; !has {
		definition["QueryLanguage"] = jsonata
	}
	return Machine{definition, r.calls, r.directs, r.schemas, r.named}, nil
}

// place is a node and where it is.
type place struct {
	node *openapi.Node
	path string
}

func (p place) at(key string) place {
	path := key
	if strings.ContainsAny(key, `.[]"`) || key == "" {
		path = fmt.Sprintf("%s[%q]", p.path, key)
	} else if p.path != "" {
		path = p.path + "." + key
	}
	return place{p.node.Get(key), path}
}

func (p place) item(i int) place { return place{p.node.Items[i], fmt.Sprintf("%s[%d]", p.path, i)} }

func (p place) there() bool { return p.node != nil }

type reader struct {
	name     string
	express  bool
	names    map[string]int // the line of each step, by its name
	calls    []Call
	directs  []Direct
	schemas  []schema.SchemaUse
	named    []schema.SchemaUse // the Go types
	problems []Problem
	language string // of the whole file
}

func (r *reader) wrong(rule Rule, at place, summary, hint string) {
	line := 0
	if at.node != nil {
		line = at.node.Line
	}
	r.problems = append(r.problems, Problem{rule, line, at.path, summary, hint})
}

// languageOf is which of the two a step says, or else that of the whole file, also for a step inside another one:
// https://docs.aws.amazon.com/step-functions/latest/dg/transforming-data.html
func (r *reader) languageOf(p place) string {
	l := p.at("QueryLanguage")
	if !l.there() {
		return r.language
	}
	if l.node.Text != jsonata && l.node.Text != jsonpath {
		r.wrong(RuleStructure, l, "QueryLanguage is JSONata or JSONPath", "remove it: rdk's default is JSONata, which is the newer one")
		return r.language
	}
	if l.node.Text == jsonpath && r.language == jsonata && strings.Contains(p.path, ".") {
		r.wrong(RuleStructure, l, "a step cannot be JSONPath in a file that is JSONata", "write QueryLanguage: JSONPath at the top of the file, and QueryLanguage: JSONata in each step that has it")
	}
	return l.node.Text
}

// scope reads steps that lead to each other: those of the file, of a branch, or of what a Map does.
func (r *reader) scope(p place, fields map[string]check) map[string]any {
	before := len(r.problems)
	r.languageOf(p)
	out := map[string]any{}
	for _, item := range p.node.Items {
		at := p.at(item.Key)
		c, known := fields[item.Key]
		if !known {
			r.unknown(at, item.Key, "here", fields)
			continue
		}
		if c != nil {
			c(r, at)
		}
		if item.Key != "States" {
			out[item.Key] = item.Value()
		}
	}
	states := p.at("States")
	if !states.there() || states.node.Kind != openapi.Map || len(states.node.Items) == 0 {
		r.wrong(RuleStructure, either(states, p), "there are no steps", "write them under States, each by its name")
		return out
	}
	first := p.at("StartAt")
	steps := map[string]any{}
	leads := map[string][]string{} // from each step
	for _, item := range states.node.Items {
		at := states.at(item.Key)
		r.stepName(at, item.Key)
		if item.Kind != openapi.Map {
			r.wrong(RuleStructure, at, fmt.Sprintf("the step %q is not a mapping", item.Key), "give it a Type, such as Task")
			continue
		}
		steps[item.Key], leads[item.Key] = r.state(at, item.Key, states)
	}
	// Where a step does not say rightly where it leads, what it does not lead to would only hide that.
	astray := slices.ContainsFunc(r.problems[before:], func(p Problem) bool { return p.Rule == RuleFlow || strings.HasSuffix(p.Field, "Type") })
	out["States"] = steps
	if !first.there() || first.node.Text == "" {
		r.wrong(RuleFlow, keyPlace(first, p, "StartAt"), "nothing says which step is the first", fmt.Sprintf("write StartAt: %s", states.node.Items[0].Key))
		return out
	}
	r.leadsTo(first, states)
	if astray || states.node.Get(first.node.Text) == nil {
		return out
	}
	reached, next := map[string]bool{}, []string{first.node.Text}
	for len(next) > 0 {
		step := next[0]
		next = next[1:]
		if !reached[step] {
			reached[step] = true
			next = append(next, leads[step]...)
		}
	}
	for _, item := range states.node.Items {
		if !reached[item.Key] {
			r.wrong(RuleFlow, states.at(item.Key), fmt.Sprintf("nothing leads to the step %q", item.Key), "name it in the Next of another step, or remove it")
		}
	}
	return out
}

func either(a, b place) place {
	if a.there() {
		return a
	}
	return b
}

// keyPlace is where a key is, or where it is missing.
func keyPlace(p, around place, key string) place {
	if p.there() {
		return p
	}
	return place{around.node, around.at(key).path}
}

// stepName checks a step's name, which AWS wants once in the whole file, in all branches.
func (r *reader) stepName(at place, name string) {
	if line, twice := r.names[name]; twice {
		r.wrong(RuleFlow, at, fmt.Sprintf("there is a step called %q in line %d too, and AWS wants each name once in the whole file", name, line), "give one of them another name")
		return
	}
	r.names[name] = at.node.Line
	if n := utf8.RuneCountInString(name); n == 0 || n > maxName {
		r.wrong(RuleStructure, at, fmt.Sprintf("the step's name has %d characters, and AWS takes 1 to %d", n, maxName), "give it another name")
	}
}

// leadsTo checks a field that names the next step.
func (r *reader) leadsTo(at, states place) string {
	if at.node.Kind != openapi.Text || at.node.Text == "" {
		r.wrong(RuleFlow, at, "this has to be the name of a step", "write the name as it is under States")
		return ""
	}
	if states.node.Get(at.node.Text) == nil {
		hint := "write one of the steps beside it: "
		if len(states.node.Items) > 0 {
			var names []string
			for _, s := range states.node.Items {
				names = append(names, s.Key)
			}
			hint += strings.Join(names, ", ")
		}
		if r.elsewhere(at.node.Text) {
			hint = "a step can only lead to one beside it: not into a branch or a Map, and not out of one. " + hint
		}
		r.wrong(RuleFlow, at, fmt.Sprintf("it leads to the step %q, which is not there", at.node.Text), hint)
	}
	return at.node.Text
}

func (r *reader) elsewhere(name string) bool { _, there := r.names[name]; return there }

// unknown reports a field that AWS does not have there.
func (r *reader) unknown(at place, key, where string, fields map[string]check) {
	if strings.HasPrefix(key, ourWords) {
		r.wrong(RuleFunction, at, fmt.Sprintf("%s has no meaning here", key), "rdk's words are "+functionWord+", "+connectionWord+", "+eventWord+", "+inputWord+" and "+outputWord+", and the last two with "+schemaEnd+"; and all belong to a step with Type: Task")
		return
	}
	hint := "it can have " + strings.Join(sortedKeys(fields), ", ")
	for name := range fields {
		if strings.EqualFold(name, key) {
			hint = "write " + name + ": AWS counts capital letters"
		}
	}
	r.wrong(RuleStructure, at, fmt.Sprintf("AWS has no field %q %s", key, where), hint)
}

func sortedKeys(fields map[string]check) []string {
	var out []string
	for name := range fields {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// stepPattern is a step's name of which a method's can be made.
var stepPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9 _-]*$`)

// methodName is a step's name as a method in Go, or "" if none can be made of it: AskOwner for "ask owner" and
// for AskOwner.
func methodName(step string) string {
	if !stepPattern.MatchString(step) {
		return ""
	}
	return schema.GoName(strings.ReplaceAll(step, " ", "-"))
}
