package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/generate"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// stepProject has two step functions whose steps call one function, and a function that starts jobs and answers.
// Its function closer both does steps and starts jobs, which must be no loop in Terraform.
var stepProject = map[string]string{
	"go.mod":          "module example.com/jobs\n\ngo 1.26\n",
	"rdk/config.yaml": "kind: config\nname: demo\n",
	"rdk/close.yaml":  "kind: stepfunction\nname: close-account\ndescription: Closes an account\nsteps: workflows/close.yaml\nconnections: { closer: [{}] }\n",
	"rdk/quick.yaml":  "kind: stepfunction\nname: quick\ndescription: d\ntype: express\nsteps: workflows/quick.json\nconnections: { closer: [{}] }\n",
	"rdk/closer.yaml": "kind: lambda\nname: closer\ndescription: d\nconnections: { quick: [{ profile: start }] }\n",
	"rdk/front.yaml":  "kind: lambda\nname: front\ndescription: d\ninput: { type: In }\noutput: { type: Out }\nconnections: { close-account: [{ profile: start }, { profile: answer }], quick: [{ profile: start }] }\n",
	"workflows/close.yaml": `StartAt: AskOwner
States:
  AskOwner:
    Type: Task
    Resource: arn:aws:states:::lambda:invoke.waitForTaskToken
    x-rdk-function: closer
    x-rdk-input: Question
    x-rdk-output: Answer
    TimeoutSeconds: 60
    Next: erase files
  erase files: { Type: Task, x-rdk-function: closer, x-rdk-input: EraseJob, x-rdk-output: Erased, End: true }
`,
	"workflows/quick.json": `{"StartAt": "Tidy", "States": {"Tidy": {"Type": "Task", "x-rdk-function": "closer", "x-rdk-input": "EraseJob", "x-rdk-output": "Erased", "End": true}}}`,
}

// A whole project with step functions, from its definitions to a function that Lambda has started and that gets what
// AWS sends. An error and a panic have to reach Lambda as an error, and a result as it is.
func TestStepFunctionsEndToEnd(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("the launcher is for Linux")
	}
	work := t.TempDir()
	writeFiles(t, work, stepProject)
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply.Run(store, "golden"); err != nil {
		t.Fatal(err)
	}
	tf := terraformBinary(t)
	initTerraform(t, tf, filepath.Join(work, "rdk-managed", "terraform"), "-backend=false")
	if out, err := terraformOutput(terraformCommand(tf, filepath.Join(work, "rdk-managed", "terraform"), "validate", "-no-color")); err != nil {
		t.Errorf("a function that starts a job whose steps call it: %v\n%s", err, out)
	}
	defs, _, err := parse.Dir(store, apply.DefsDir)
	if err != nil {
		t.Fatal(err)
	}
	get := []string{"get"}
	for _, r := range generate.GoRequires(defs) {
		get = append(get, r.Path+"@"+r.Version)
	}
	mustGo(t, work, nil, get...)
	mustGo(t, work, nil, "mod", "tidy")
	mustGo(t, work, nil, "vet", "./...") // with the handlers as rdk seeds them
	writeFiles(t, work, map[string]string{
		"handlers/closer/erase_job_type.go": "package closer\n\ntype EraseJob struct{ Job string }\n",
		"handlers/closer/erased_type.go":    "package closer\n\ntype Erased struct{ Files int }\n",
		"handlers/closer/erase_files_step.go": `package closer

import (
	"context"
	"errors"
)

func (h *Handler) EraseFiles(_ context.Context, job EraseJob) (Erased, error) {
	switch job.Job {
	case "bad":
		return Erased{}, errors.New("no luck")
	case "worse":
		panic("oh no")
	}
	return Erased{Files: 3}, nil
}

// OldStep is for jobs from before the step was removed.
func (h *Handler) OldStep(_ context.Context, job EraseJob) (Erased, error) { return Erased{Files: 7}, nil }
`,
		"handlers/closer/ask_owner_step.go": `package closer

import (
	"context"
	"errors"

	"example.com/jobs/rdk-managed/step"
)

func (h *Handler) AskOwner(_ context.Context, _ Question, token step.Token) error {
	if token != "tok" {
		return errors.New("no token")
	}
	return nil
}
`,
		// What a user writes to start a job and to answer.
		"handlers/front/use.go": `package front

import (
	"context"
	"errors"

	"github.com/aws/aws-sdk-go-v2/aws"

	"example.com/jobs/rdk-managed/step-functions/close-account"
	"example.com/jobs/rdk-managed/step-functions/quick"
	"example.com/jobs/rdk-managed/stepfunction"
)

func use(ctx context.Context, cfg aws.Config, token string) error {
	jobs, err := closeaccount.NewStarter(cfg)
	if err != nil {
		return err
	}
	if err := jobs.StartOnce(ctx, "account-1", In{}); err != nil && !errors.Is(err, stepfunction.ErrAlreadyStarted) {
		return err
	}
	if _, err := jobs.Start(ctx, In{}); err != nil {
		return err
	}
	fast, err := quick.NewStarter(cfg)
	if err != nil {
		return err
	}
	var out Out
	if err := fast.Run(ctx, In{}, &out); err != nil {
		return err
	}
	answers := closeaccount.NewAnswers(cfg)
	if err := answers.AnswerAskOwner(ctx, token, closeaccount.Answer{}); errors.Is(err, stepfunction.ErrNotWaiting) {
		return errors.New("too late")
	}
	return errors.Join(answers.StillWorking(ctx, token), answers.Fail(ctx, token, "Refused", "the owner said no"))
}

var _ = use
`,
	})
	mustGo(t, work, nil, "vet", "./...")
	mustGo(t, work, nil, "test", "-race", "./...")
	mustGo(t, work, nil, "run", "./rdk-managed/build")

	bin := t.TempDir()
	mustGo(t, work, nil, "build", "-tags", "lambda.norpc", "-o", filepath.Join(bin, "bootstrap"), "./rdk-managed/lambda/closer")
	if info, err := os.Stat(filepath.Join(bin, "bootstrap")); err == nil {
		t.Logf("the program is %d MB", info.Size()>>20)
	}
	call := func(of, step, method, input, more string) string {
		return `{"step_function":"` + of + `","step":"` + step + `","method":"` + method + `","input":` + input + more + `}`
	}
	answers, _ := runFunctionRaw(t, bin, "", nil,
		call("close-account", "erase files", "EraseFiles", `{"Job":"j"}`, ""),
		call("close-account", "erase files", "EraseFiles", `{"Job":"bad"}`, ""),
		call("close-account", "AskOwner", "AskOwner", `{}`, `,"token":"tok"`),
		call("quick", "Tidy", "Tidy", `{"Job":"j"}`, ""), // as rdk seeds it
		call("close-account", "old step", "OldStep", `{}`, ""),
		call("close-account", "gone", "Gone", `{}`, ""),
		`{"Records":[]}`,
		call("close-account", "erase files", "EraseFiles", `{"Job":"worse"}`, "")) // it panics, and so is the last
	for i, want := range []string{`invocation/r/response {"Files":3}`, "no luck", "invocation/r/response null", "not implemented", `invocation/r/response {"Files":7}`, `no method for the step \"gone\"`, "names no step", "oh no"} {
		if !strings.Contains(answers[i], want) || i != 0 && i != 2 && i != 4 && !strings.HasPrefix(answers[i], "invocation/r/error ") {
			t.Errorf("answer %d is %s, want %s", i, answers[i], want)
		}
	}
}
