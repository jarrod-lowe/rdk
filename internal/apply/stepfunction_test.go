package apply

import (
	"errors"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

const (
	closeYAML = "kind: stepfunction\nname: close-account\ndescription: Erases an account\nsteps: workflows/close.yaml\nconnections:\n  ask-owner: [{}]\n  erase: [{ retry_policy: patient }]\n"
	closeText = `StartAt: AskOwner
States:
  AskOwner:
    Type: Task
    Resource: arn:aws:states:::lambda:invoke.waitForTaskToken
    x-rdk-function: ask-owner
    x-rdk-input: Question
    x-rdk-output: Answer
    TimeoutSeconds: 1209600
    Next: EraseFiles
  EraseFiles:
    Type: Task
    x-rdk-function: erase
    x-rdk-input: EraseJob
    x-rdk-output: Erased
    Arguments: { note: "${x} %{y}", "${z}": 1 }
    Next: EraseRows
  EraseRows:
    Type: Task
    x-rdk-function: erase
    x-rdk-input: EraseJob
    x-rdk-output: Erased
    Retry: [{ ErrorEquals: [States.ALL], MaxAttempts: 1 }]
    End: true
`
	quickYAML = "kind: stepfunction\nname: quick\ndescription: d\ntype: express\nsteps: workflows/quick.yaml\nconnections:\n  erase: [{}]\n"
	quickText = `StartAt: Tidy
States:
  Tidy: { Type: Task, x-rdk-function: erase, x-rdk-input: EraseJob, x-rdk-output: Tidied, End: true }
`
	patientYAML = `kind: policy/stepfunction
name: retries
description: d
retries:
  patient:
    first_wait_seconds: { default: 300 }
    times_longer: { default: 2 }
    longest_wait_seconds: { default: 3600 }
    more_tries: { default: 8 }
`
)

func jobFiles(more map[string]string) map[string]string {
	files := map[string]string{"go.mod": goModText, "rdk/close.yaml": closeYAML, "workflows/close.yaml": closeText, "rdk/policies.yaml": patientYAML,
		"rdk/ask.yaml": behindAnAPI("ask-owner"), "rdk/erase.yaml": behindAnAPI("erase"),
		"rdk/front.yaml": lambdaYAMLNamed("front") + "connections:\n  close-account: [{ profile: start }, { profile: answer }]\n"}
	maps.Copy(files, more)
	return files
}

func TestAStepFunction(t *testing.T) {
	m := repoOf(t, jobFiles(map[string]string{"rdk/quick.yaml": quickYAML, "workflows/quick.yaml": quickText,
		"rdk/sweep.yaml": scheduleYAML("sweep", atHalfPast, `close-account: [{ message: { due: "${due_at}" } }]`)}))
	res, err := Run(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range res.Warnings {
		if w.Code != diag.CodeNoEnvironments && w.Code != diag.CodeGoModIncomplete && w.Code != diag.CodeEnvironmentSizeUnchecked {
			t.Errorf("%+v", w)
		}
	}
	got := moduleInputs(t, m.ReadFile, "close-account")
	for name, want := range map[string]any{
		"type": "standard", "description": "Erases an account",
		"function_arns": map[string]any{"ask-owner": "${module.ask-owner.function_arn}", "erase": "${module.erase.function_arn}"},
	} {
		if !reflect.DeepEqual(got[name], want) {
			t.Errorf("%s: %v", name, got[name])
		}
	}
	definition := got["definition"].(map[string]any)
	states := definition["States"].(map[string]any)
	if definition["QueryLanguage"] != "JSONata" || definition["StartAt"] != "AskOwner" || len(states) != 3 {
		t.Errorf("%v", definition)
	}
	if got, want := states["EraseFiles"], map[string]any{"Type": "Task", "Resource": "arn:@rdk-partition@:states:::lambda:invoke", "Next": "EraseRows", "Output": "{% $states.result.Payload %}",
		"Retry": "@rdk-retry@erase@", "Arguments": map[string]any{"FunctionName": "${module.erase.arn_by_name}",
			"Payload": map[string]any{"step_function": "close-account", "step": "EraseFiles", "method": "EraseFiles", "input": map[string]any{"note": "$${x} %%{y}", "$${z}": float64(1)}}},
	}; !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	if retry := states["AskOwner"].(map[string]any)["Retry"]; retry != "@rdk-retry@waiting:ask-owner@" {
		t.Errorf("%v", retry)
	}
	if _, own := states["EraseRows"].(map[string]any)["Retry"].([]any); !own {
		t.Error("the step has lost its own Retry")
	}
	if got := moduleInputs(t, m.ReadFile, "sweep"); !reflect.DeepEqual(got["state_machine_arns"], map[string]any{"close-account": "${module.close-account.arn}"}) {
		t.Errorf("%v", got)
	}
	for name, wants := range map[string][]string{
		"handlers/ask-owner/ask_owner_step.go":               {"func (h *Handler) AskOwner(ctx context.Context, input Question, token step.Token) error", "treat it as a secret"},
		"handlers/ask-owner/question_type.go":                {"type Question struct{}"},
		"handlers/close-account/answer_type.go":              {"package closeaccount", "type Answer struct{}"},
		"handlers/erase/erase_files_step.go":                 {"func (h *Handler) EraseFiles(ctx context.Context, input EraseJob) (Erased, error)", "pass IDs, not content"},
		"handlers/erase/erase_rows_step.go":                  {"EraseRows("},
		"handlers/erase/tidy_step.go":                        {"Tidy(ctx context.Context, input EraseJob) (Tidied, error)"},
		"handlers/erase/tidied_type.go":                      {"type Tidied"},
		"handlers/erase/handler.go":                          {"a method for each of its steps"},
		"rdk-managed/steps/erase/steps.go":                   {`"EraseFiles": step.To(calls.EraseFiles)`, `"quick": {`},
		"rdk-managed/steps/ask-owner/steps.go":               {`step.Waiting(calls.AskOwner)`},
		"rdk-managed/lambda/erase/main.go":                   {"steps/erase", "step.Call, step.Result"},
		"rdk-managed/step-functions/close-account/client.go": {"package closeaccount", `"CLOSE_ACCOUNT"`, "AnswerAskOwner(ctx context.Context, token string, answer Answer) error", "StartOnce("},
		"rdk-managed/stepfunction/stepfunction.go":           {"package stepfunction"},
		"rdk-managed/step/step.go":                           {"package step"},
	} {
		b, err := m.ReadFile(name)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		for _, want := range wants {
			if !strings.Contains(string(b), want) {
				t.Errorf("%s has no %s:\n%s", name, want, b)
			}
		}
	}
	if _, err := m.ReadFile("handlers/ask-owner/answer_type.go"); err == nil {
		t.Error("the answer's type is the asking function's too")
	}
}

func TestMistakesWithAStepFunction(t *testing.T) {
	steps := func(old, now string) map[string]string {
		return map[string]string{"workflows/close.yaml": strings.Replace(closeText, old, now, 1)}
	}
	definition := func(old, now string) map[string]string {
		return map[string]string{"rdk/close.yaml": strings.Replace(closeYAML, old, now, 1)}
	}
	quick := func(function string) map[string]string {
		return map[string]string{"rdk/quick.yaml": quickYAML, "workflows/quick.yaml": strings.Replace(quickText, "Tidy", function, 2)}
	}
	express := strings.Replace(closeYAML, "steps:", "type: express\nsteps:", 1)
	for name, tt := range map[string]struct {
		files             map[string]string
		code, file        string
		line              int
		field, says, hint string
	}{
		"no file":                        {definition("workflows/close.yaml", "workflows/gone.yaml"), diag.CodeStepsUnreadable, "close.yaml", 0, "steps", "no such file", "root of the repository"},
		"not in the repository":          {definition("workflows/close.yaml", "../close.yaml"), diag.CodeFieldBadFormat, "close.yaml", 0, "steps", "", ""},
		"one of rdk's":                   {definition("workflows/close.yaml", "rdk/close.yaml"), diag.CodeFieldBadFormat, "close.yaml", 0, "steps", "rdk's own files", ""},
		"a name of Go's":                 {definition("close-account", "func"), diag.CodeStepsName, "close.yaml", 0, "name", "Go package", ""},
		"not YAML":                       {map[string]string{"workflows/close.yaml": "a: b: c"}, diag.CodeStepsSyntax, "workflows/close.yaml", 1, "", "", ""},
		"a wrong field":                  {steps("TimeoutSeconds: 1209600", "TimeoutSeconds: 1209600\n    Retires: []"), diag.CodeStepsStructure, "workflows/close.yaml", 10, "", "Retires", ""},
		"a step that leads nowhere":      {steps("Next: EraseRows", "Next: EraseRow"), diag.CodeStepsFlow, "workflows/close.yaml", 17, "", "EraseRow", "EraseRows"},
		"no limit":                       {steps("    TimeoutSeconds: 1209600\n", ""), diag.CodeStepsWait, "workflows/close.yaml", 3, "", "TimeoutSeconds", ""},
		"waiting in express":             {map[string]string{"rdk/close.yaml": express}, diag.CodeStepsWait, "workflows/close.yaml", 5, "", "express", "standard"},
		"a table":                        {steps("x-rdk-function: erase\n    x-rdk-input: EraseJob\n    x-rdk-output: Erased", "x-rdk-connection: main\n    Resource: arn:aws:states:::dynamodb:putItem"), diag.CodeStepsNotYet, "workflows/close.yaml", 13, "", "", "x-rdk-function"},
		"starters":                       {definition("steps:", "starters: [{ rule: a }]\nsteps:"), diag.CodeNotSupportedYet, "close.yaml", 0, "starters", "", ""},
		"extra_permissions":              {definition("steps:", "extra_permissions: [{ a: b }]\nsteps:"), diag.CodeNotSupportedYet, "close.yaml", 0, "extra_permissions", "", ""},
		"an event bus":                   {map[string]string{"rdk/close.yaml": closeYAML + "  news: [{ events: [a] }]\n", "rdk/news.yaml": "kind: event-bus\nname: news\ndescription: d\n"}, diag.CodeConnectionTargetRefused, "close.yaml", 0, "connections.news", "", ""},
		"a function that is not there":   {map[string]string{"rdk/ask.yaml": behindAnAPI("other") + "input: { type: In }\noutput: { type: Out }\n"}, diag.CodeConnectionTargetUnknown, "close.yaml", 0, "connections.ask-owner", "", ""},
		"a function that it lacks":       {definition("  ask-owner: [{}]\n", ""), diag.CodeStepsFunction, "workflows/close.yaml", 6, "", `"ask-owner", which the definition does not connect to`, "ask-owner: [{}]"},
		"a function that no step calls":  {map[string]string{"rdk/close.yaml": closeYAML + "  idle: [{}]\n", "rdk/idle.yaml": behindAnAPI("idle")}, diag.CodeStepsFunction, "close.yaml", 0, "connections.idle", "no step", ""},
		"its own input":                  {map[string]string{"rdk/erase.yaml": behindAnAPI("erase") + "input: { type: In }\n"}, diag.CodeStepsFunctionTypes, "erase.yaml", 0, "input", "", "each step has a method"},
		"limits":                         {map[string]string{"rdk/erase.yaml": strings.Replace(limitedMail("caller.role"), "name: mail", "name: erase", 1), "rdk/photos.yaml": photosYAML}, diag.CodeLimitsNotAccepted, "erase.yaml", 0, "limits", "", "remove limits"},
		"a queue as well":                {map[string]string{"rdk/jobs.yaml": queueYAML("jobs", "erase", "Job")}, diag.CodeFunctionCallersMixed, "jobs.yaml", 0, "connections.erase", "", "a function of its own"},
		"a second step of the same name": {quick("EraseRows"), diag.CodeStepsFunction, "workflows/quick.yaml", 3, "", `"EraseRows"`, "rename"},
		"two types for one file":         {map[string]string{"rdk/quick.yaml": quickYAML, "workflows/quick.yaml": strings.Replace(quickText, "Tidied", "ERASED", 1)}, diag.CodeStepsFunction, "workflows/quick.yaml", 3, "", "erased_type.go", "rename"},
		"a type of the client's":         {steps("x-rdk-output: Answer", "x-rdk-output: Answers"), diag.CodeStepsFunction, "workflows/close.yaml", 6, "", "Answers", "rename"},
		"waits that shrink": {map[string]string{"rdk/policies.yaml": strings.Replace(patientYAML, "longest_wait_seconds: { default: 3600 }", "longest_wait_seconds: { default: 60 }", 1)},
			diag.CodeStepsRetry, "close.yaml", 0, "connections.erase[0].retry_policy", "longest_wait_seconds", ""},
		"waits longer than an express job": {map[string]string{"rdk/quick.yaml": strings.Replace(quickYAML, "erase: [{}]", "erase: [{ retry_policy: patient }]", 1), "workflows/quick.yaml": quickText},
			diag.CodeStepsRetry, "quick.yaml", 0, "connections.erase[0].retry_policy", "express", ""},
		"a function longer than an express job": {map[string]string{"rdk/quick.yaml": quickYAML, "workflows/quick.yaml": quickText, "rdk/erase.yaml": behindAnAPI("erase") + "timeout_seconds: 600\n"},
			diag.CodeAPIFunctionTimeout, "erase.yaml", 0, "timeout_seconds", "whose jobs end after 300 seconds", ""},
		"a schedule without a message": {map[string]string{"rdk/sweep.yaml": scheduleYAML("sweep", atHalfPast, "close-account: [{}]")}, diag.CodeMissingField, "sweep.yaml", 0, "connections.close-account[0].message", "", ""},
		"no profile":                   {map[string]string{"rdk/front.yaml": lambdaYAMLNamed("front") + "connections: { close-account: [{}] }\n"}, diag.CodeMissingField, "front.yaml", 0, "connections.close-account[0].profile", "", ""},
	} {
		_, err := Run(repoOf(t, jobFiles(tt.files)), "v")
		var d *diag.Error
		if !errors.As(err, &d) || d.Code != tt.code || tt.file != "" && d.File != tt.file || tt.line != 0 && d.At != tt.line || tt.field != "" && d.Field != tt.field || !strings.Contains(d.Summary, tt.says) || !strings.Contains(d.Hint, tt.hint) {
			t.Errorf("%s: %+v", name, err)
		}
	}
}

// A policy counts only for the steps that use it: those without a Retry of their own, and only if it has a second try.
func TestWaitsThatNoStepUses(t *testing.T) {
	quick := strings.Replace(quickYAML, "erase: [{}]", "erase: [{ retry_policy: patient }]", 1)
	own := strings.Replace(quickText, "x-rdk-function: erase", "x-rdk-function: erase, Retry: [{ ErrorEquals: [States.ALL], MaxAttempts: 1 }]", 1)
	if own == quickText {
		t.Fatal("the step has no Retry")
	}
	second := strings.Replace(strings.Replace(quickText, "Tidy", "Sweep", 2), "End: true", "Next: Tidy", 1) + quickText[strings.Index(quickText, "  Tidy:"):]
	shrinks := strings.Replace(patientYAML, "longest_wait_seconds: { default: 3600 }", "longest_wait_seconds: { default: 60 }", 1)
	for name, tt := range map[string]struct {
		steps, policy string
		refused       bool
	}{
		"no step uses waits that are too long": {own, patientYAML, false},
		"no step uses waits that shrink":       {own, shrinks, false},
		"one step of two uses them":            {strings.Replace(second, "x-rdk-function: erase", "x-rdk-function: erase, Retry: []", 1), patientYAML, true},
		"there is no second try to wait for":   {quickText, strings.Replace(shrinks, "more_tries: { default: 8 }", "more_tries: { default: 0 }", 1), false},
		"a second try with waits that shrink":  {quickText, strings.Replace(shrinks, "more_tries: { default: 8 }", "more_tries: { default: 1 }", 1), true},
	} {
		files := map[string]string{"rdk/quick.yaml": quick, "workflows/quick.yaml": tt.steps, "rdk/policies.yaml": tt.policy,
			"rdk/close.yaml": strings.Replace(closeYAML, "{ retry_policy: patient }", "{}", 1)}
		_, err := Run(repoOf(t, jobFiles(files)), "v")
		var d *diag.Error
		if refused := errors.As(err, &d) && d.Code == diag.CodeStepsRetry && d.File == "quick.yaml"; refused != tt.refused || !tt.refused && err != nil {
			t.Errorf("%s: %+v", name, err)
		}
	}
}

func TestAWarningForAPolicyThatNoStepUses(t *testing.T) {
	own := strings.Replace(closeText, "x-rdk-output: Erased\n    Arguments", "x-rdk-output: Erased\n    Retry: []\n    Arguments", 1)
	for name, tt := range map[string]struct {
		files map[string]string
		warns bool
	}{
		"one step of two uses it":  {nil, false},
		"no step uses it":          {map[string]string{"workflows/close.yaml": own}, true},
		"nobody named a policy":    {map[string]string{"workflows/close.yaml": own, "rdk/close.yaml": strings.Replace(closeYAML, "{ retry_policy: patient }", "{}", 1)}, false},
		"and its waits do not fit": {map[string]string{"workflows/close.yaml": own, "rdk/policies.yaml": strings.Replace(patientYAML, "{ default: 3600 }", "{ default: 60 }", 1)}, true},
	} {
		res, err := Run(repoOf(t, jobFiles(tt.files)), "v")
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var got []diag.Diagnostic
		for _, w := range res.Warnings {
			if w.Code == diag.CodeStepsRetryUnused {
				got = append(got, w)
			}
		}
		if tt.warns != (len(got) == 1) || len(got) > 1 {
			t.Errorf("%s: %+v", name, got)
		} else if tt.warns && (got[0].File != "close.yaml" || got[0].Field != "connections.erase[0].retry_policy" || !strings.Contains(got[0].Summary, "workflows/close.yaml")) {
			t.Errorf("%s: %+v", name, got[0])
		}
	}
}

// What becomes of the user's files when steps come, go and get other names. A job that started before still calls
// the old method.
func TestHandlersOfSteps(t *testing.T) {
	m := repoOf(t, jobFiles(nil))
	if ds := again(t, m, nil); len(ds) > 0 {
		t.Fatalf("a new project: %+v", ds)
	}
	ds := again(t, m, map[string]string{"workflows/close.yaml": strings.ReplaceAll(closeText, "EraseRows", "EraseTables")})
	wantOutdated(t, ds, "handlers/erase/erase_rows_step.go", "no step now has the method EraseRows", "keep it until they are over")
	if len(ds) != 1 {
		t.Errorf("%+v", ds)
	}

	ds = again(t, m, map[string]string{"workflows/close.yaml": strings.ReplaceAll(closeText, "x-rdk-function: erase", "x-rdk-function: ask-owner"),
		"rdk/close.yaml": strings.Replace(closeYAML, "  erase: [{ retry_policy: patient }]\n", "", 1), "rdk/erase.yaml": behindAnAPI("erase") + "input: { type: In }\noutput: { type: Out }\n"})
	wantOutdated(t, ds, "handlers/erase/erase_files_step.go", "never calls the method EraseFiles", "needs the method Handle")

	for _, name := range []string{"rdk/close.yaml", "rdk/ask.yaml", "rdk/front.yaml"} {
		delete(m.Files(), name)
	}
	ds = again(t, m, nil)
	wantOutdated(t, ds, "handlers/erase/erase_files_step.go", "imports rdk-managed/step, which rdk does not generate any more", "needs the method Handle")

	// The user can put an answer's type in another file.
	m = repoOf(t, jobFiles(map[string]string{"handlers/close-account/types.go": "package closeaccount\n\ntype Answer struct{ Yes bool }\n"}))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ReadFile("handlers/close-account/answer_type.go"); err == nil {
		t.Error("the type is there twice")
	}
}
