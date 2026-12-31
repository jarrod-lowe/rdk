package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/generate"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// queueProject has a function with two queues, and one with limits.
var queueProject = map[string]string{
	"go.mod":           "module example.com/limited\n\ngo 1.26\n",
	"rdk/config.yaml":  "kind: config\nname: demo\n",
	"rdk/uploads.yaml": "kind: s3-bucket\nname: uploads\ndescription: d\n",
	"rdk/index.yaml":   "kind: queue\nname: index-mail\ndescription: d\nconnections: { worker: [{ message: { type: IndexJob } }] }\n",
	"rdk/outbox.yaml":  "kind: queue\nname: outbox\ndescription: d\nconnections: { worker: [{ message: { type: Email } }] }\n",
	"rdk/files.yaml":   "kind: queue\nname: files\ndescription: d\nconnections: { filer: [{ message: { type: FileJob } }] }\n",
	"rdk/worker.yaml":  "kind: lambda\nname: worker\ndescription: d\nconnections: { outbox: [{}] }\n",
	"rdk/filer.yaml": `kind: lambda
name: filer
description: d
connections: { uploads: [{}] }
limits:
  own-files:
    description: The files of the user that the message names
    values: { who: { from: input.user } }
    allow: { uploads: [{ folder: "users/${who}" }] }
`,
}

// queueEvent is an event as SQS and Lambda make it, with one message for each body.
func queueEvent(t *testing.T, queue string, try int, bodies ...string) string {
	t.Helper()
	var records []jsonMap
	for i, body := range bodies {
		records = append(records, jsonMap{
			"messageId": fmt.Sprintf("m%d", i), "receiptHandle": fmt.Sprintf("handle-%d", i), "body": body,
			"attributes":        jsonMap{"ApproximateReceiveCount": fmt.Sprint(try), "SentTimestamp": "1545082649183", "SenderId": "AIDAIENQZJOLO23YVJ4VO", "ApproximateFirstReceiveTimestamp": "1545082649185"},
			"messageAttributes": jsonMap{}, "md5OfBody": "x", "eventSource": "aws:sqs", "eventSourceARN": "arn:aws:sqs:ap-southeast-2:123456789012:" + queue, "awsRegion": "ap-southeast-2",
		})
	}
	b, err := json.Marshal(jsonMap{"Records": records})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The function worker sends to the queue outbox, which calls it. Terraform must find an order for that,
// and would not if the queue itself waited for the function.
func TestAFunctionThatSendsToItsOwnQueueIsNoCycle(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	work := t.TempDir()
	writeFiles(t, work, queueProject)
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply.Run(store, "golden"); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(work, apply.ManagedDir, "terraform")
	initTerraform(t, tf, dir, "-backend=false")
	runTerraform(t, tf, dir, "validate", "-no-color")

	main := filepath.Join(dir, "main.tf.json")
	b, err := os.ReadFile(main)
	if err != nil {
		t.Fatal(err)
	}
	waits := strings.ReplaceAll(string(b), "${module.worker.timeout_seconds}", "${length(module.worker.function_arn)}")
	if waits == string(b) {
		t.Fatal("no queue has the timeout of its function")
	}
	if err := os.WriteFile(main, []byte(waits), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := terraformOutput(terraformCommand(tf, dir, "validate", "-no-color")); err == nil || !strings.Contains(out, "Cycle: ") {
		t.Errorf("a real loop is not found, so this test shows nothing: %v\n%s", err, out)
	}
}

// A whole project with queues, from its definitions to functions that Lambda has started and
// that get real events. The user writes the methods and nothing else.
func TestQueuesEndToEnd(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("the launcher is for Linux")
	}
	work := t.TempDir()
	writeFiles(t, work, queueProject)
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply.Run(store, "golden"); err != nil {
		t.Fatal(err)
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

	// The seeded type lacks the field that the limits name.
	if out, err := goTool(t, work, nil, "test", "./..."); err == nil || !strings.Contains(out, `"user"`) || !strings.Contains(out, "change the message's type") {
		t.Fatalf("the project's tests give %v:\n%s", err, out)
	}
	writeFiles(t, work, map[string]string{
		"handlers/worker/index_job_type.go": "package worker\n\ntype IndexJob struct {\n\tDo string `json:\"do\"`\n}\n",
		"handlers/worker/index_mail_queue.go": `package worker

import (
	"context"
	"errors"

	"example.com/limited/rdk-managed/queue"
)

func (h *Handler) IndexMail(_ context.Context, m queue.Message[IndexJob]) error {
	switch m.Body.Do {
	case "fail":
		return errors.New("no luck")
	case "panic":
		panic("oh no")
	}
	return nil
}
`,
		"handlers/filer/file_job_type.go": "package filer\n\ntype FileJob struct {\n\tUser string `json:\"user\"`\n\tKey  string `json:\"key\"`\n}\n",
		// It fails if it does not get the credentials of its own message.
		"handlers/filer/files_queue.go": `package filer

import (
	"context"
	"errors"
	"os"

	"example.com/limited/rdk-managed/lambda/filer/limits"
	"example.com/limited/rdk-managed/queue"
)

func (h *Handler) Files(ctx context.Context, m queue.Message[FileJob], caller limits.Limits) error {
	cfg, err := caller.OwnFiles(ctx)
	if err != nil {
		return err
	}
	c, err := cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return err
	}
	if c.AccessKeyID != m.Body.Key || os.Getenv("AWS_ACCESS_KEY_ID") != "" {
		return errors.New("the credentials are not those of the message")
	}
	return nil
}
`,
	})
	mustGo(t, work, nil, "mod", "tidy", "-diff")
	mustGo(t, work, nil, "test", "-race", "./...")
	mustGo(t, work, nil, "run", "./rdk-managed/build")

	bin := t.TempDir()
	mustGo(t, work, nil, "build", "-tags", "lambda.norpc", "-o", filepath.Join(bin, "bootstrap"), "./rdk-managed/lambda/worker")
	answers, asked := runCalledFunction(t, bin, `{"index-mail": {"name": "demo-dev-index-mail", "waits_seconds": [60, 300]}, "outbox": {"name": "demo-dev-outbox", "waits_seconds": []}}`, nil,
		queueEvent(t, "demo-dev-index-mail", 1, `{"do": "fail", "for": "alice"}`, `{"do": "panic", "for": "alice"}`, `{}`, `{"do": alice}`),
		queueEvent(t, "demo-dev-index-mail", 2, `{"do": "fail"}`),
		queueEvent(t, "demo-dev-index-mail", 3, `{"do": "fail"}`),
		queueEvent(t, "demo-dev-index-mail", 1, `{"do": "well"}`),
		queueEvent(t, "demo-dev-outbox", 1, `{}`))
	wantAnswers(t, answers, []string{"m0", "m1", "m3"}, []string{"m0"}, []string{"m0"}, nil, []string{"m0"})
	hide := func(handle string, seconds int) string {
		return fmt.Sprintf(`SQS ROLE-KEY {"QueueUrl":"https://sqs.ap-southeast-2.amazonaws.com/123456789012/demo-dev-index-mail","ReceiptHandle":"%s","VisibilityTimeout":%d}`, handle, seconds)
	}
	if want := []string{hide("handle-0", 60), hide("handle-1", 60), hide("handle-3", 60), hide("handle-0", 300),
		// After the last try there is no wait, so that SQS sets the message aside at once.
		hide("handle-0", 0), strings.ReplaceAll(hide("handle-0", 0), "index-mail", "outbox")}; !slices.Equal(asked, want) {
		t.Errorf("AWS was asked\n%s, want\n%s", strings.Join(asked, "\n"), strings.Join(want, "\n"))
	}

	bin = t.TempDir()
	mustGo(t, work, nil, "build", "-tags", "lambda.norpc", "-o", filepath.Join(bin, "bootstrap"), "./rdk-managed/launcher")
	mustGo(t, work, nil, "build", "-tags", "lambda.norpc", "-o", filepath.Join(bin, "function"), "./rdk-managed/lambda/filer")
	answers, asked = runCalledFunction(t, bin, `{"files": {"name": "demo-dev-files", "waits_seconds": [7]}}`, nil,
		queueEvent(t, "demo-dev-files", 1, `{"user": "alice", "key": "LIMITED-1"}`, `{"user": "al*ice"}`, `{}`, `{"user": "bob", "key": "LIMITED-2"}`))
	wantAnswers(t, answers, []string{"m1", "m2"})
	if len(asked) != 4 {
		t.Fatalf("AWS was asked %v", asked)
	}
	for i, want := range []string{"users/alice/*", `"handle-1","VisibilityTimeout":7`, `"handle-2","VisibilityTimeout":7`, "users/bob/*"} {
		if !strings.Contains(asked[i], want) || strings.Contains(want, "handle") && !strings.HasPrefix(asked[i], "SQS ROLE-KEY ") {
			t.Errorf("AWS was asked %s, want %s", asked[i], want)
		}
	}
}

// wantAnswers checks which messages each call says have failed.
func wantAnswers(t *testing.T, answers []string, want ...[]string) {
	t.Helper()
	for i, w := range want {
		var got struct {
			BatchItemFailures []struct{ ItemIdentifier string }
		}
		if err := json.Unmarshal([]byte(answers[i]), &got); err != nil {
			t.Fatalf("answer %d is %s", i, answers[i])
		}
		var failed []string
		for _, f := range got.BatchItemFailures {
			failed = append(failed, f.ItemIdentifier)
		}
		if !slices.Equal(failed, w) {
			t.Errorf("answer %d says that %v failed, want %v", i, failed, w)
		}
	}
}
