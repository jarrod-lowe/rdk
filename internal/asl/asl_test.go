package asl

import (
	"encoding/json"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"reflect"
	"strings"
	"testing"
)

const closing = `StartAt: Grace
States:
  Grace:
    Type: Wait
    Seconds: 604800
    Next: AskOwner
  AskOwner:
    Type: Task
    Resource: arn:aws:states:::lambda:invoke.waitForTaskToken
    x-rdk-function: ask-owner
    x-rdk-input: Question
    x-rdk-output: Answer
    TimeoutSeconds: 1209600        # two weeks to answer
    Next: Decide
  Decide:
    Type: Choice
    Choices:
      - Condition: "{% $states.input.yes %}"
        Next: Both
    Default: Kept
  Kept:
    Type: Succeed
  Both:
    Type: Parallel
    Branches:
      - StartAt: erase files
        States:
          erase files:
            Type: Task
            x-rdk-function: erase-files
            x-rdk-input: EraseJob
            x-rdk-output: Erased
            Arguments: { job: "{% $states.input.job %}", what: "${x}" }
            Output: "{% $states.result.Payload.count %}"
            Retry: [{ ErrorEquals: [States.ALL], MaxAttempts: 1 }]
            Catch: [{ ErrorEquals: [States.ALL], Next: Tell }]
            End: true
          Tell: { Type: Fail, Error: NotErased, Cause: See the log }
      - StartAt: Each
        States:
          Each:
            Type: Map
            Items: "{% $states.input.friends %}"
            MaxConcurrency: 5
            ItemProcessor:
              ProcessorConfig: { Mode: INLINE }
              StartAt: TellFriend
              States:
                TellFriend: { Type: Task, x-rdk-function: erase-files, x-rdk-input: Friend, x-rdk-output: Told, End: true }
            End: true
    End: true
`

func TestTheStepsForAWS(t *testing.T) {
	m, wrong := Parse([]byte(closing), "steps.yaml", "close-account", false)
	if len(wrong) > 0 {
		t.Fatalf("%+v", wrong)
	}
	want := []Call{
		{"AskOwner", "AskOwner", "ask-owner", own("Question"), own("Answer"), true, false, 10, "States.AskOwner.x-rdk-function"},
		{"erase files", "EraseFiles", "erase-files", own("EraseJob"), own("Erased"), false, true, 30, "States.Both.Branches[0].States.erase files.x-rdk-function"},
		{"TellFriend", "TellFriend", "erase-files", own("Friend"), own("Told"), false, false, 49, "States.Both.Branches[1].States.Each.ItemProcessor.States.TellFriend.x-rdk-function"},
	}
	if !reflect.DeepEqual(m.Calls, want) {
		t.Errorf("got  %+v\nwant %+v", m.Calls, want)
	}
	b, err := json.Marshal(m.Definition)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "x-rdk-") || m.Definition["QueryLanguage"] != "JSONata" {
		t.Errorf("%s", b)
	}
	states := m.Definition["States"].(map[string]any)
	if got, want := states["AskOwner"], map[string]any{
		"Type": "Task", "Resource": Integration("lambda:invoke.waitForTaskToken"), "TimeoutSeconds": json.Number("1209600"), "Next": "Decide",
		"Arguments": map[string]any{"FunctionName": FunctionARN("ask-owner"), "Payload": map[string]any{
			"step_function": "close-account", "step": "AskOwner", "method": "AskOwner", "input": "{% $states.input %}", "token": "{% $states.context.Task.Token %}"}},
		"Retry": Retries{"ask-owner", true},
	}; !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	branches := states["Both"].(map[string]any)["Branches"].([]any)
	erase := branches[0].(map[string]any)["States"].(map[string]any)["erase files"].(map[string]any)
	if erase["Resource"] != Integration("lambda:invoke") || erase["Output"] != "{% $states.result.Payload.count %}" || reflect.TypeOf(erase["Retry"]) != reflect.TypeFor[[]any]() {
		t.Errorf("what the step has of its own is not kept: %v", erase)
	}
	if input := erase["Arguments"].(map[string]any)["Payload"].(map[string]any)["input"].(map[string]any); input["job"] != "{% $states.input.job %}" || input["what"] != "${x}" {
		t.Errorf("%v", input)
	}
	tell := branches[1].(map[string]any)["States"].(map[string]any)["Each"].(map[string]any)["ItemProcessor"].(map[string]any)["States"].(map[string]any)["TellFriend"].(map[string]any)
	if tell["Output"] != "{% $states.result.Payload %}" || !reflect.DeepEqual(tell["Retry"], Retries{"erase-files", false}) {
		t.Errorf("%v", tell)
	}
}

// AWS's older language works too, for the steps that call no function.
func TestStepsInJSONPath(t *testing.T) {
	m, wrong := Parse([]byte(`{"QueryLanguage": "JSONPath", "StartAt": "A", "States": {
"A": {"Type": "Pass", "Parameters": {"x.$": "$.y"}, "ResultPath": "$.z", "Next": "B"},
"B": {"Type": "Choice", "Choices": [{"And": [{"Variable": "$.x", "IsPresent": true}], "Next": "C"}], "Default": "C"},
"C": {"Type": "Wait", "SecondsPath": "$.x", "Next": "D"},
"D": {"QueryLanguage": "JSONata", "Type": "Task", "x-rdk-function": "f", "x-rdk-input": "In", "x-rdk-output": "Out", "End": true}}}`), "steps.json", "a", false)
	if len(wrong) > 0 || len(m.Calls) != 1 || m.Definition["QueryLanguage"] != "JSONPath" {
		t.Errorf("%+v, %+v", m, wrong)
	}
}

// A step inside another has the language of the whole file, and not that of the step around it:
// https://docs.aws.amazon.com/step-functions/latest/dg/transforming-data.html
func TestStepsInsideAnotherHaveTheFilesLanguage(t *testing.T) {
	const file = `{"QueryLanguage": "JSONPath", "StartAt": "A", "States": {
"A": {"QueryLanguage": "JSONata", "Type": "Parallel", "Output": "{% $states.result %}", "Next": "M", "Branches": [{"StartAt": "B", "States": {
"B": {"Type": "Pass", INSIDE, "End": true}}}]},
"M": {"QueryLanguage": "JSONata", "Type": "Map", "Items": "{% $states.input %}", "End": true, "ItemProcessor": {"StartAt": "C", "States": {
"C": {"Type": "Pass", INSIDE, "End": true}}}}}}`
	for inside, bad := range map[string]int{
		`"Parameters": {"x.$": "$.y"}`:                                0,
		`"Output": "{% $states.input %}"`:                             2,
		`"QueryLanguage": "JSONata", "Output": "{% $states.input %}"`: 0,
	} {
		_, wrong := Parse([]byte(strings.ReplaceAll(file, "INSIDE", inside)), "steps.json", "a", false)
		if len(wrong) != bad || bad > 0 && (wrong[0].Field != "States.A.Branches[0].States.B.Output" || wrong[1].Field != "States.M.ItemProcessor.States.C.Output") {
			t.Errorf("%s: %+v", inside, wrong)
		}
	}
}

// Environments can be in different partitions, and a file is for all of them.
func TestAWaitCanNameAnyPartition(t *testing.T) {
	for _, partition := range []string{"aws", "aws-cn", "aws-us-gov"} {
		m, wrong := Parse([]byte("StartAt: A\nStates:\n  A: { Type: Task, x-rdk-function: f, x-rdk-input: In, x-rdk-output: Out, TimeoutSeconds: 60, End: true, Resource: arn:"+partition+":states:::lambda:invoke.waitForTaskToken }"), "steps.yaml", "a", false)
		if len(wrong) > 0 || !m.Calls[0].Waits || m.Definition["States"].(map[string]any)["A"].(map[string]any)["Resource"] != Integration("lambda:invoke.waitForTaskToken") {
			t.Errorf("%s: %+v, %+v", partition, m, wrong)
		}
	}
}

// A step can use something of AWS itself: what the definition connects to, or something that rdk does not manage.
func TestStepsThatCallNoFunction(t *testing.T) {
	m, wrong := Parse([]byte(`StartAt: Put
States:
  Put:
    Type: Task
    x-rdk-connection: main
    Resource: arn:aws-cn:states:::dynamodb:putItem
    Arguments:
      Item: { id: { S: "{% $states.input.id %}" } }
      TableName: mine
    Next: ask someone
  ask someone:
    Type: Task
    x-rdk-connection: questions
    x-rdk-output: Answer
    Resource: arn:aws:states:::sqs:sendMessage.waitForTaskToken
    TimeoutSeconds: 60
    Retry: [{ ErrorEquals: [States.ALL], MaxAttempts: 1 }]
    Arguments: { MessageBody: { token: "{% $states.context.Task.Token %}" } }
    Next: Job
  Job: { Type: Task, Resource: "arn:aws:states:::glue:startJobRun.sync", Arguments: "{% $states.input %}", Next: Theirs }
  Theirs: { Type: Task, Resource: "arn:aws:states:::lambda:invoke", Arguments: { FunctionName: theirs }, End: true }
`), "steps.yaml", "a", false)
	if len(wrong) > 0 || len(m.Calls) != 0 || len(m.Directs) != 4 {
		t.Fatalf("%+v, %+v", m, wrong)
	}
	type brief struct {
		Step, Method, Connection, Action, Output string
		Waits, Syncs, OwnRetry                   bool
		Line                                     int
		Field, Resource                          string
	}
	for i, want := range []brief{
		{"Put", "", "main", "dynamodb:putItem", "", false, false, false, 5, "States.Put.x-rdk-connection", "States.Put.Resource"},
		{"ask someone", "AskSomeone", "questions", "sqs:sendMessage", "Answer", true, false, true, 13, "States.ask someone.x-rdk-connection", "States.ask someone.Resource"},
		{"Job", "", "", "glue:startJobRun", "", false, true, false, 20, "States.Job.Resource", "States.Job.Resource"},
		{"Theirs", "", "", "lambda:invoke", "", false, false, false, 21, "States.Theirs.Resource", "States.Theirs.Resource"},
	} {
		d := m.Directs[i]
		if got := (brief{d.Step, d.Method, d.Connection, d.Action, d.Output.Type, d.Waits, d.Syncs, d.OwnRetry, d.At.Line, d.At.Field, d.Resource.Field}); got != want {
			t.Errorf("got  %+v\nwant %+v", got, want)
		}
	}
	if a, there := m.Directs[0].Argument("TableName"); !there || a != (Argument{Text: "mine", Fixed: true, Spot: Spot{9, "States.Put.Arguments.TableName"}}) {
		t.Errorf("%+v", a)
	}
	if a, there := m.Directs[0].Argument("Item"); !there || a.Fixed {
		t.Errorf("%+v", a)
	}
	if _, there := m.Directs[0].Argument("Key"); there || m.Directs[0].Whole || !m.Directs[2].Whole {
		t.Error("what the arguments are is read wrongly")
	}
	states := m.Definition["States"].(map[string]any)
	if got, want := states["Put"], map[string]any{
		"Type": "Task", "Resource": Integration("dynamodb:putItem"), "Next": "ask someone", "Retry": DirectRetries{"dynamodb:putItem", false},
		"Arguments": Arguments{"Put", map[string]any{"Item": map[string]any{"id": map[string]any{"S": "{% $states.input.id %}"}}, "TableName": "mine"}},
	}; !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	if s := states["ask someone"].(map[string]any); s["Resource"] != Integration("sqs:sendMessage.waitForTaskToken") || reflect.TypeOf(s["Retry"]) != reflect.TypeFor[[]any]() {
		t.Errorf("%v", s)
	}
	if s := states["Job"].(map[string]any); s["Resource"] != Integration("glue:startJobRun.sync") || s["Retry"] != (DirectRetries{"glue:startJobRun", true}) {
		t.Errorf("%v", s)
	}
}

// A step that sends an event says which, and its output is the caller's to make: AWS can answer that it took none.
func TestAStepThatSendsAnEvent(t *testing.T) {
	m, wrong := Parse([]byte(`QueryLanguage: JSONPath
StartAt: Tell
States:
  Tell:
    Type: Task
    QueryLanguage: JSONata
    x-rdk-connection: news
    x-rdk-event: account-closed
    Resource: arn:aws:states:::aws-sdk:eventbridgev2:putRawEvents
    Arguments: { account: "{% $states.input.id %}" }
    Output: "{% $states.input %}"
    Next: Again
  Again: { Type: Task, QueryLanguage: JSONata, x-rdk-connection: news, Resource: "arn:aws:states:::aws-sdk:eventbridgev2:putRawEvents", Arguments: "{% $states.input %}", Next: Old }
  Old: { Type: Task, x-rdk-connection: news, Resource: "arn:aws:states:::aws-sdk:eventbridgev2:putRawEvents", Parameters: { a: b }, Next: Theirs }
  Theirs: { Type: Task, QueryLanguage: JSONata, Resource: "arn:aws:states:::aws-sdk:eventbridgev2:putRawEvents", Arguments: { Entries: [] }, End: true }
`), "steps.yaml", "a", false)
	if len(wrong) > 0 || len(m.Directs) != 4 {
		t.Fatalf("%+v, %+v", m, wrong)
	}
	if d := m.Directs[0]; d.Event != "account-closed" || d.EventAt != (Spot{8, "States.Tell.x-rdk-event"}) || d.Expression || d.JSONPath {
		t.Errorf("%+v", d)
	}
	if d := m.Directs[1]; d.Event != "" || !d.Expression || !m.Directs[2].JSONPath {
		t.Errorf("%+v", d)
	}
	states := m.Definition["States"].(map[string]any)
	for name, want := range map[string]any{"Tell": Output{"Tell", "{% $states.input %}", true}, "Again": Output{Step: "Again"}, "Old": nil, "Theirs": nil} {
		step := states[name].(map[string]any)
		if got := step["Output"]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v", name, got)
		}
		if _, there := step["x-rdk-event"]; there {
			t.Errorf("%s: AWS gets rdk's word", name)
		}
	}
}

// Such a step can be in AWS's older language too, where the token and an expression are written otherwise.
func TestAStepThatCallsNoFunctionInJSONPath(t *testing.T) {
	m, wrong := Parse([]byte(`{"QueryLanguage": "JSONPath", "StartAt": "A", "States": {
"A": {"Type": "Task", "x-rdk-connection": "q", "x-rdk-output": "Answer", "Resource": "arn:aws:states:::sqs:sendMessage.waitForTaskToken", "TimeoutSeconds": 60,
"Parameters": {"MessageBody": {"token.$": "$$.Task.Token"}, "QueueUrl.$": "$.url"}, "End": true}}}`), "steps.json", "a", false)
	if len(wrong) > 0 || len(m.Directs) != 1 {
		t.Fatalf("%+v, %+v", m, wrong)
	}
	if a, there := m.Directs[0].Argument("QueueUrl"); !there || a.Fixed || a.Field != `States.A.Parameters["QueueUrl.$"]` {
		t.Errorf("%+v", a)
	}
	if _, is := m.Definition["States"].(map[string]any)["A"].(map[string]any)["Parameters"].(Arguments); !is {
		t.Errorf("%v", m.Definition)
	}
}

func TestWhatIsWrongWithSteps(t *testing.T) {
	const call = "x-rdk-function: f, x-rdk-input: In, x-rdk-output: Out"
	one := func(step string) string { return "StartAt: A\nStates:\n  A: { " + step + " }\n" }
	const put, sendWait, token = "arn:aws:states:::dynamodb:putItem", "arn:aws:states:::sqs:sendMessage.waitForTaskToken", `"{% $states.context.Task.Token %}"`
	task := func(more string) string { return one("Type: Task, " + call + ", End: true" + more) }
	for _, tt := range []struct {
		name, steps string
		rule        Rule
		line        int
		field, says string
	}{
		{"not YAML", "StartAt: [", RuleSyntax, 1, "", "YAML"},
		{"a list", "- a", RuleStructure, 1, "", "not a mapping"},
		{"no steps", "StartAt: A", RuleStructure, 1, "", "no steps"},
		{"no first", "States:\n  A: { Type: Succeed }", RuleFlow, 1, "StartAt", "first"},
		{"a first that is not there", "StartAt: B\nStates:\n  A: { Type: Succeed }", RuleFlow, 1, "StartAt", `"B"`},
		{"no type", one("End: true"), RuleStructure, 3, "States.A.Type", "no Type"},
		{"a type that AWS does not have", one("Type: Taks, End: true"), RuleStructure, 3, "States.A.Type", "Taks"},
		{"a field that AWS does not have", one("Type: Pass, Colour: red, End: true"), RuleStructure, 3, "States.A.Colour", "no field"},
		{"a field in small letters", one("Type: Pass, end: true, End: true"), RuleStructure, 3, "States.A.end", "no field"},
		{"a field at the top", "Name: x\nStartAt: A\nStates:\n  A: { Type: Succeed }", RuleStructure, 1, "Name", "no field"},
		{"a field of the other language", one("Type: Pass, ResultPath: $.x, End: true"), RuleStructure, 3, "States.A.ResultPath", "only for JSONPath"},
		{"a name of the other language", one(`Type: Pass, Output: { a: [{ "b.$": $.x }] }, End: true`), RuleStructure, 3, `States.A.Output.a[0]["b.$"]`, ".$"},
		{"JSONPath in a file that is not", one("Type: Pass, QueryLanguage: JSONPath, End: true"), RuleStructure, 3, "States.A.QueryLanguage", "cannot be JSONPath"},
		{"no such language", one("Type: Pass, QueryLanguage: Go, End: true"), RuleStructure, 3, "States.A.QueryLanguage", "JSONata or"},
		{"leads nowhere", one("Type: Pass"), RuleFlow, 3, "States.A", "leads nowhere"},
		{"leads to nothing", one("Type: Pass, Next: B"), RuleFlow, 3, "States.A.Next", `"B"`},
		{"both", one("Type: Pass, Next: A, End: true"), RuleFlow, 3, "States.A.End", "both"},
		{"an end that is false", one("Type: Pass, End: false"), RuleFlow, 3, "States.A.End", "only be true"},
		{"nothing leads to it", "StartAt: A\nStates:\n  A: { Type: Succeed }\n  B: { Type: Succeed }", RuleFlow, 4, "States.B", "nothing leads"},
		{"a loop that nothing leads to", "StartAt: A\nStates:\n  A: { Type: Succeed }\n  B: { Type: Pass, Next: B }", RuleFlow, 4, "States.B", "nothing leads"},
		{"a catch that leads nowhere", task(", Catch: [{ ErrorEquals: [States.ALL] }]"), RuleFlow, 3, "States.A.Catch[0].Next", "leads nowhere"},
		{"a catch to nothing", task(", Catch: [{ ErrorEquals: [States.ALL], Next: B }]"), RuleFlow, 3, "States.A.Catch[0].Next", `"B"`},
		{"all errors not last", task(", Retry: [{ ErrorEquals: [States.ALL] }, { ErrorEquals: [X] }]"), RuleStructure, 3, "States.A.Retry[0].ErrorEquals", "alone"},
		{"no errors", task(", Retry: [{ MaxAttempts: 1 }]"), RuleStructure, 3, "States.A.Retry[0]", "ErrorEquals"},
		{"a field of a retry", task(", Retry: [{ ErrorEquals: [X], Attempts: 1 }]"), RuleStructure, 3, "States.A.Retry[0].Attempts", "no field"},
		{"a rate", task(", Retry: [{ ErrorEquals: [X], BackoffRate: 0.5 }]"), RuleStructure, 3, "States.A.Retry[0].BackoffRate", "1 or more"},
		{"no choices", one("Type: Choice, Default: A"), RuleStructure, 3, "States.A.Choices", "needs a list"},
		{"a choice that leads nowhere", one(`Type: Choice, Choices: [{ Condition: "{% true %}" }]`), RuleFlow, 3, "States.A.Choices[0].Next", "leads nowhere"},
		{"a choice of the other language", one(`Type: Choice, Choices: [{ Variable: $.x, Condition: true, Next: A }]`), RuleStructure, 3, "States.A.Choices[0].Variable", "no field"},
		{"a condition that is none", one(`Type: Choice, Choices: [{ Condition: x > 1, Next: A }]`), RuleStructure, 3, "States.A.Choices[0].Condition", "expression"},
		{"a wait without a time", one("Type: Wait, End: true"), RuleStructure, 3, "States.A", "one of"},
		{"a wait in words", one("Type: Wait, Seconds: long, End: true"), RuleStructure, 3, "States.A.Seconds", "whole number"},
		{"no branches", one("Type: Parallel, End: true"), RuleStructure, 3, "States.A.Branches", "Branches"},
		{"a wrong step in a branch", "StartAt: A\nStates:\n  A:\n    Type: Parallel\n    End: true\n    Branches:\n      - StartAt: B\n        States:\n          B: { Type: Pass, Next: A }", RuleFlow, 9, "States.A.Branches[0].States.B.Next", `"A"`},
		{"a name twice", "StartAt: A\nStates:\n  A:\n    Type: Map\n    End: true\n    ItemProcessor:\n      StartAt: A\n      States:\n        A: { Type: Succeed }", RuleFlow, 9, "States.A.ItemProcessor.States.A", "line 3"},
		{"no item processor", one("Type: Map, End: true"), RuleStructure, 3, "States.A.ItemProcessor", "ItemProcessor"},
		{"jobs of their own", "StartAt: A\nStates:\n  A:\n    Type: Map\n    End: true\n    ItemProcessor:\n      ProcessorConfig: { Mode: DISTRIBUTED }\n      StartAt: B\n      States:\n        B: { Type: Succeed }", RuleNotYet, 7, "States.A.ItemProcessor.ProcessorConfig.Mode", "job of its own"},
		{"a field for those", "StartAt: A\nStates:\n  A:\n    Type: Map\n    End: true\n    Label: x\n    ItemProcessor:\n      StartAt: B\n      States:\n        B: { Type: Succeed }", RuleNotYet, 6, "States.A.Label", "job of its own"},
		{"nothing to do", one("Type: Task, End: true"), RuleFunction, 3, "States.A", "does not say what it does"},
		{"a connection without a resource", one("Type: Task, x-rdk-connection: main, End: true"), RuleAction, 3, "States.A.Resource", "does not say what it does with"},
		{"a connection that is no name", one("Type: Task, x-rdk-connection: 3, Resource: " + put + ", End: true"), RuleConnection, 3, "States.A.x-rdk-connection", "name"},
		{"a connection and a function", task(", x-rdk-connection: main"), RuleConnection, 3, "States.A.x-rdk-connection", "both"},
		{"a connection elsewhere", one("Type: Pass, x-rdk-connection: main, End: true"), RuleFunction, 3, "States.A.x-rdk-connection", "no meaning"},
		{"a resource that is none", one("Type: Task, Resource: arn:aws:sns:us-east-1:123456789012:x, End: true"), RuleAction, 3, "States.A.Resource", "is not something"},
		{"an activity", one("Type: Task, Resource: arn:aws:states:us-east-1:123456789012:activity:x, End: true"), RuleAction, 3, "States.A.Resource", "is not something"},
		{"a secret", one("Type: Task, Resource: arn:aws:states:::aws-sdk:secretsmanager:getSecretValue, End: true"), RuleSecret, 3, "States.A.Resource", "secret"},
		{"a web address", one("Type: Task, Resource: arn:aws:states:::http:invoke, End: true"), RuleSecret, 3, "States.A.Resource", "secret"},
		{"the end of a connection's job", one("Type: Task, x-rdk-connection: main, Resource: arn:aws:states:::states:startExecution.sync:2, End: true"), RuleNotYet, 3, "States.A.Resource", "the end"},
		{"a function outside rdk without its name", one("Type: Task, Resource: arn:aws:states:::lambda:invoke, End: true, Arguments: { Payload: {} }"), RuleFunction, 3, "States.A.Resource", "x-rdk-function"},
		{"an input's type without a function", one("Type: Task, x-rdk-connection: main, x-rdk-input: In, Resource: " + put + ", End: true"), RuleFunction, 3, "States.A.x-rdk-input", "calls a function"},
		{"an answer's type without a wait", one("Type: Task, x-rdk-connection: main, x-rdk-output: Out, Resource: " + put + ", End: true"), RuleFunction, 3, "States.A.x-rdk-output", "waits for an answer"},
		{"a wait without the answer's type", one("Type: Task, x-rdk-connection: q, Resource: " + sendWait + ", TimeoutSeconds: 60, Arguments: { MessageBody: " + token + " }, End: true"), RuleWait, 3, "States.A.x-rdk-output", "type of the answer"},
		{"a wait without a token", one("Type: Task, x-rdk-connection: q, Resource: " + sendWait + ", TimeoutSeconds: 60, x-rdk-output: Out, Arguments: { MessageBody: x }, End: true"), RuleWait, 3, "States.A.Arguments", "token"},
		{"a wait without a limit", one("Type: Task, x-rdk-connection: q, Resource: " + sendWait + ", x-rdk-output: Out, Arguments: { MessageBody: " + token + " }, End: true"), RuleWait, 3, "States.A.TimeoutSeconds", "no limit"},
		{"a wait whose name is no method", "StartAt: 1st\nStates:\n  1st: { Type: Task, x-rdk-connection: q, Resource: " + sendWait + ", TimeoutSeconds: 60, x-rdk-output: Out, Arguments: { MessageBody: " + token + " }, End: true }", RuleWait, 3, "States.1st", "method"},
		{"a function by its ARN", one("Type: Task, Resource: arn:aws:lambda:us-east-1:123456789012:function:x, End: true"), RuleFunction, 3, "States.A.Resource", "x-rdk-function"},
		{"another resource beside a function", task(", Resource: arn:aws:states:::sns:publish"), RuleFunction, 3, "States.A.Resource", "cannot have"},
		{"a type and a schema", one("Type: Task, x-rdk-function: f, x-rdk-input: In, x-rdk-input-schema: in, x-rdk-output: Out, End: true"), RuleFunction, 3, "States.A.x-rdk-input-schema", "has both"},
		{"a schema's wrong name", one("Type: Task, x-rdk-function: f, x-rdk-input-schema: In, x-rdk-output: Out, End: true"), RuleFunction, 3, "States.A.x-rdk-input-schema", "has to be the name of a schema"},
		{"a schema where nothing comes back", one(`Type: Task, Resource: "arn:aws:states:::dynamodb:putItem", x-rdk-output-schema: out, End: true`), RuleFunction, 3, "States.A.x-rdk-output-schema", "is only for a step that calls a function, or that waits"},
		{"a schema for a step without a function", one(`Type: Task, Resource: "arn:aws:states:::dynamodb:putItem", x-rdk-input-schema: in, End: true`), RuleFunction, 3, "States.A.x-rdk-input-schema", "is only for a step that calls a function"},
		{"no input", one("Type: Task, x-rdk-function: f, x-rdk-output: Out, End: true"), RuleFunction, 3, "States.A.x-rdk-input", "does not say the type"},
		{"a type that is none", one("Type: Task, x-rdk-function: f, x-rdk-input: in, x-rdk-output: Out, End: true"), RuleFunction, 3, "States.A.x-rdk-input", "Go type"},
		{"a type that is taken", one("Type: Task, x-rdk-function: f, x-rdk-input: Handler, x-rdk-output: Out, End: true"), RuleFunction, 3, "States.A.x-rdk-input", "Go type"},
		{"a word of rdk's that is none", task(", x-rdk-inputs: In"), RuleFunction, 3, "States.A.x-rdk-inputs", "no meaning"},
		{"a word of rdk's elsewhere", one("Type: Pass, x-rdk-function: f, End: true"), RuleFunction, 3, "States.A.x-rdk-function", "no meaning"},
		{"a name that is no method", "StartAt: 1st\nStates:\n  1st: { Type: Task, " + call + ", End: true }", RuleFunction, 3, "States.1st", "method"},
		{"a function in JSONPath", "QueryLanguage: JSONPath\n" + task(""), RuleNotYet, 4, "States.A.x-rdk-function", "JSONata"},
		{"a role of its own", task(", Credentials: { RoleArn: x }"), RuleNotYet, 3, "States.A.Credentials", "no other"},
		{"no limit", task(", Resource: arn:aws:states:::lambda:invoke.waitForTaskToken"), RuleWait, 3, "States.A.TimeoutSeconds", "no limit"},
		{"a silence longer than the limit", task(", TimeoutSeconds: 60, HeartbeatSeconds: 60"), RuleWait, 3, "States.A.HeartbeatSeconds", "less than"},
		{"an event for a table", one("Type: Task, x-rdk-connection: main, x-rdk-event: e, Resource: " + put + ", Arguments: { TableName: a }, End: true"), RuleAction, 3, "States.A.x-rdk-event", "only for a step that sends"},
		{"an event for no bus", one("Type: Task, x-rdk-event: e, Resource: arn:aws:states:::" + SendEvent + ", Arguments: { Entries: [] }, End: true"), RuleAction, 3, "States.A.x-rdk-event", "only for a step that sends"},
		{"an event for a function", task(", x-rdk-event: e"), RuleFunction, 3, "States.A.x-rdk-event", "only for a step that sends"},
		{"an event for no task", one("Type: Pass, x-rdk-event: e, End: true"), RuleFunction, 3, "States.A.x-rdk-event", "no meaning"},
		{"an event by an expression", one("Type: Task, x-rdk-connection: news, x-rdk-event: '{% $states.input.e %}', Resource: arn:aws:states:::" + SendEvent + ", Arguments: { a: 1 }, End: true"), RuleAction, 3, "States.A.x-rdk-event", "name of an event"},
		{"a result without its payload", task(`, Output: { n: "{% $states.result.count %}" }`), RuleFunction, 3, "States.A.Output", "Payload"},
	} {
		_, wrong := Parse([]byte(tt.steps), "steps.yaml", "a", false)
		if len(wrong) != 1 {
			t.Errorf("%s: got %+v", tt.name, wrong)
			continue
		}
		if w := wrong[0]; w.Rule != tt.rule || w.Line != tt.line || w.Field != tt.field || !strings.Contains(w.Summary, tt.says) || w.Hint == "" {
			t.Errorf("%s: got %+v", tt.name, w)
		}
	}
	for name, steps := range map[string]string{
		"a wait for an answer":        task(", TimeoutSeconds: 60, Resource: arn:aws:states:::lambda:invoke.waitForTaskToken"),
		"a wait for another's answer": one("Type: Task, x-rdk-connection: q, x-rdk-output: Out, Resource: arn:aws:states:::sqs:sendMessage.waitForTaskToken, TimeoutSeconds: 60, Arguments: { MessageBody: '{% $states.context.Task.Token %}' }, End: true"),
		"a wait for an end":           one("Type: Task, Resource: arn:aws:states:::glue:startJobRun.sync, End: true"),
		"a wait that is long":         one("Type: Wait, Seconds: 300, End: true"),
	} {
		if _, wrong := Parse([]byte(steps), "steps.yaml", "a", true); len(wrong) != 1 || wrong[0].Rule != RuleWait || !strings.Contains(wrong[0].Summary, "express") {
			t.Errorf("%s in an express job: %+v", name, wrong)
		}
	}
}

// Every mistake is said in one run, by the line.
func TestAllThatIsWrongIsSaidAtOnce(t *testing.T) {
	_, wrong := Parse([]byte("StartAt: A\nStates:\n  A: { Type: Pass, Next: B, Colour: red }\n  B: { Type: Wait, Next: C }\n  C: { Type: Succeed, Next: A }\n"), "steps.yaml", "a", false)
	if len(wrong) != 3 || wrong[0].Line != 3 || wrong[1].Line != 4 || wrong[2].Line != 5 {
		t.Errorf("%+v", wrong)
	}
}

func FuzzParse(f *testing.F) {
	f.Add(closing, false)
	f.Add("StartAt: A\nStates: { A: { Type: Map, ItemProcessor: 3, Catch: [1], Retry: {} } }", true)
	f.Fuzz(func(_ *testing.T, steps string, express bool) { Parse([]byte(steps), "steps.yaml", "a", express) })
}

func own(name string) schema.TypeRef { return schema.TypeRef{Type: name} }

func TestStepsNameSchemas(t *testing.T) {
	m, wrong := Parse([]byte(`StartAt: Erase
States:
  Erase:
    Type: Task
    x-rdk-function: f
    x-rdk-input-schema: erase-job
    x-rdk-output-schema: erased
    Next: Ask
  Ask:
    Type: Task
    x-rdk-connection: q
    Resource: arn:aws:states:::sqs:sendMessage.waitForTaskToken
    TimeoutSeconds: 60
    x-rdk-output-schema: mailer/answer
    Arguments: { MessageBody: { token: "{% $states.context.Task.Token %}" } }
    End: true
`), "steps.yaml", "a", false)
	if len(wrong) > 0 {
		t.Fatalf("%+v", wrong)
	}
	if c := m.Calls[0]; c.Input != (schema.TypeRef{Schema: "erase-job"}) || c.Output != (schema.TypeRef{Schema: "erased"}) || m.Directs[0].Output != (schema.TypeRef{Schema: "mailer/answer"}) {
		t.Errorf("%+v", m)
	}
	want := []schema.SchemaUse{
		{Name: "erase-job", Line: 6, Field: "States.Erase.x-rdk-input-schema", Function: "f"},
		{Name: "erased", Line: 7, Field: "States.Erase.x-rdk-output-schema", Function: "f", Back: true},
		{Name: "mailer/answer", Line: 14, Field: "States.Ask.x-rdk-output-schema", Back: true},
	}
	if !reflect.DeepEqual(m.Schemas, want) {
		t.Errorf("%+v", m.Schemas)
	}
	if b, _ := json.Marshal(m.Definition); strings.Contains(string(b), "x-rdk-") {
		t.Errorf("%s", b)
	}
}
