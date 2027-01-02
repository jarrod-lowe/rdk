package main

import (
	"encoding/json"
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

// sendingProject has two functions that send to each other's queues, and to their own. The worker has limits, and the
// packer has none. The queue go has a name that no Go package can have, and notes is one whose messages have no schema.
var sendingProject = map[string]string{
	"go.mod":           "module example.com/sending\n\ngo 1.26\n",
	"rdk/config.yaml":  "kind: config\nname: demo\n",
	"rdk/uploads.yaml": "kind: s3-bucket\nname: uploads\ndescription: d\n",
	"rdk/work.yaml":    "kind: queue\nname: work\ndescription: d\nconnections: { worker: [{ schemas: [index-job, remove-job] }] }\n",
	"rdk/go.yaml":      "kind: queue\nname: go\ndescription: d\nconnections: { packer: [{ schemas: [parcel] }] }\n",
	"rdk/notes.yaml":   "kind: queue\nname: notes\ndescription: d\nconnections: { packer: [{ message: { type: Note } }] }\n",
	"rdk/worker.yaml": `kind: lambda
name: worker
description: d
connections:
  uploads: [{}]
  work: [{ profile: send, schemas: [remove-job] }]
  go: [{ schemas: [parcel] }]
limits:
  one-account:
    description: The files of one account
    values: { account: { from: input.account } }
    allow: { uploads: [{ folder: "accounts/${account}" }] }
`,
	"rdk/packer.yaml": `kind: lambda
name: packer
description: d
connections:
  work: [{ schemas: [index-job, remove-job] }]
  go: [{ schemas: [parcel] }]
  notes: [{}]
`,
	"schemas/address.yaml": "description: d\ntype: object\nrequired: [country]\nproperties: { country: { type: string }, city: { type: string } }\n",
	"schemas/index-job.yaml": `description: d
type: object
required: [task, account, sender, seen]
properties:
  task: { const: index }
  account: { type: string }
  sender: { $ref: address.yaml }
  seen: { type: [string, "null"] }
  until: { type: [string, "null"], format: date-time }
  note: { type: string }
  delivery:
    type: object
    required: [method, to]
    properties: { method: { const: courier }, to: { $ref: address.yaml }, back: { $ref: address.yaml } }
`,
	"schemas/remove-job.yaml": "description: d\ntype: object\nrequired: [task, account]\nproperties: { task: { const: remove }, account: { type: string }, from: { $ref: address.yaml } }\n",
	"schemas/parcel.yaml":     "description: d\ntype: object\nrequired: [id, to]\nproperties: { id: { type: string }, to: { $ref: address.yaml }, notes: { type: array, items: { type: string } } }\n",
}

// sendingHandlers is what the user writes.
var sendingHandlers = map[string]string{
	// Both sides compare with these, so a field that one of them loses is found.
	"examples/examples.go": `package examples

import (
	"time"

	"example.com/sending/rdk-managed/schemas"
)

// Jobs has everything, or the least: with what is optional, and null where it may be.
var Jobs = []schemas.IndexJob{
	{
		Account: "a1", Sender: schemas.Address{Country: "NZ", City: new("Nelson")}, Seen: new("yes"), Note: new(""),
		Delivery: &schemas.IndexJobDelivery{To: schemas.Address{Country: "FJ"}, Back: &schemas.Address{Country: "NZ"}},
	},
	{Account: "a2", Sender: schemas.Address{Country: "<&>\ufffe"}, Until: schemas.Null[time.Time]()},
}

var Removes = []schemas.RemoveJob{{Account: "a1", From: &schemas.Address{Country: "NZ"}}, {Account: "a2"}}

var Parcel = schemas.Parcel{Id: "p1", To: schemas.Address{Country: "NZ"}, Notes: []string{"one", "two"}}
`,
	"handlers/packer/handler.go": `package packer

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"

	goqueue "example.com/sending/rdk-managed/lambda/packer/send/go_queue"
	"example.com/sending/rdk-managed/lambda/packer/send/work"
	"example.com/sending/rdk-managed/schemas"
)

type Handler struct {
	work  *work.Client
	again *goqueue.Client
	Got   []schemas.Parcel
}

func New(context.Context) (*Handler, error) { return NewWith(aws.Config{}) }

func NewWith(cfg aws.Config) (*Handler, error) {
	w, err := work.NewFromConfig(cfg)
	if err != nil {
		return nil, err
	}
	again, err := goqueue.NewFromConfig(cfg)
	return &Handler{work: w, again: again}, err
}
`,
	"handlers/packer/go_queue.go": `package packer

import (
	"context"
	"errors"

	"example.com/sending/examples"
	"example.com/sending/rdk-managed/queue"
	"example.com/sending/rdk-managed/schemas"
)

// Go gets a parcel, and has everything else done. The first one comes again.
func (h *Handler) Go(ctx context.Context, m queue.Message[schemas.Parcel]) error {
	h.Got = append(h.Got, m.Body)
	if len(h.Got) > 1 {
		return nil
	}
	err := h.again.SendParcel(ctx, m.Body)
	for _, job := range examples.Jobs {
		err = errors.Join(err, h.work.SendIndexJob(ctx, job))
	}
	for _, job := range examples.Removes {
		err = errors.Join(err, h.work.SendRemoveJob(ctx, job))
	}
	return err
}
`,
	"handlers/packer/packer_test.go": `package packer_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"reflect"
	"strings"
	"testing"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/aws"

	"example.com/sending/examples"
	"example.com/sending/handlers/packer"
	goqueue "example.com/sending/rdk-managed/lambda/packer/send/go_queue"
	"example.com/sending/rdk-managed/lambda/packer/send/work"
	"example.com/sending/rdk-managed/queues/packer"
	"example.com/sending/rdk-managed/schemas"
)

func TestWhatIsSentArrives(t *testing.T) {
	sent := map[string][]string{} // by the queue's name
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ QueueUrl, MessageBody string }
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &in); err != nil || r.Header.Get("X-Amz-Target") != "AmazonSQS.SendMessage" {
			t.Errorf("SQS got %s", b)
		}
		sent[path.Base(in.QueueUrl)] = append(sent[path.Base(in.QueueUrl)], in.MessageBody)
		_, _ = io.WriteString(w, "{}")
	}))
	defer server.Close()
	cfg := aws.Config{Region: "ap-southeast-2", BaseEndpoint: &server.URL, Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: "k", SecretAccessKey: "s"}, nil
	})}
	if _, err := work.NewFromConfig(cfg); err == nil || !strings.Contains(err.Error(), "WORK_QUEUE_URL") {
		t.Errorf("without an address: %v", err)
	}
	t.Setenv("WORK_QUEUE_URL", server.URL+"/123456789012/demo-dev-work")
	t.Setenv("GO_QUEUE_URL", server.URL+"/123456789012/demo-dev-go")
	t.Setenv("RDK_CALLERS", ` + "`" + `{"go": {"name": "demo-dev-go", "waits_seconds": []}, "notes": {"name": "demo-dev-notes", "waits_seconds": []}}` + "`" + `)
	h, err := packer.NewWith(cfg)
	if err != nil {
		t.Fatal(err)
	}
	d, err := queues.New(h)
	if err != nil {
		t.Fatal(err)
	}
	again, err := goqueue.NewFromConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := again.SendParcel(t.Context(), examples.Parcel); err != nil {
		t.Fatal(err)
	}
	for i := range 2 { // the second is the one that the function sends to its own queue
		if len(sent["demo-dev-go"]) != i+1 {
			t.Fatalf("SQS got %q", sent)
		}
		out, err := d.Handle(t.Context(), events.SQSEvent{Records: []events.SQSMessage{{MessageId: "m", Body: sent["demo-dev-go"][i], EventSourceARN: "arn:aws:sqs:ap-southeast-2:123456789012:demo-dev-go"}}})
		if err != nil || len(out.BatchItemFailures) > 0 {
			t.Errorf("%+v, %v", out, err)
		}
	}
	if want := []schemas.Parcel{examples.Parcel, examples.Parcel}; !reflect.DeepEqual(h.Got, want) {
		t.Errorf("the function got %+v", h.Got)
	}
	want := []string{
		` + "`" + `{"task":"index","account":"a1","sender":{"country":"NZ","city":"Nelson"},"seen":"yes","note":"","delivery":{"method":"courier","to":{"country":"FJ"},"back":{"country":"NZ"}}}` + "`" + `,
		` + "`" + `{"task":"index","account":"a2","sender":{"country":"\u003c\u0026\u003e\ufffe"},"seen":null,"until":null}` + "`" + `,
		` + "`" + `{"task":"remove","account":"a1","from":{"country":"NZ"}}` + "`" + `,
		` + "`" + `{"task":"remove","account":"a2"}` + "`" + `,
	}
	if !reflect.DeepEqual(sent["demo-dev-work"], want) {
		t.Errorf("SQS got\n%s\nwant\n%s", strings.Join(sent["demo-dev-work"], "\n"), strings.Join(want, "\n"))
	}
	// A wrong fixed value is an error here, and nothing is sent.
	client, err := work.NewFromConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.SendRemoveJob(t.Context(), schemas.RemoveJob{Task: "index", Account: "secret"}); err == nil || strings.Contains(err.Error(), "secret") || len(sent["demo-dev-work"]) != 4 {
		t.Errorf("%v, %q", err, sent["demo-dev-work"])
	}
	b, _ := json.Marshal(sent["demo-dev-work"])
	if err := os.WriteFile(os.Getenv("SENT"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}
`,
	"handlers/worker/handler.go": `package worker

import (
	"context"

	goqueue "example.com/sending/rdk-managed/lambda/worker/send/go_queue"
	"example.com/sending/rdk-managed/lambda/worker/send/work"
)

type Handler struct {
	work  *work.Client
	parts *goqueue.Client
}

func New(context.Context) (*Handler, error) {
	w, err := work.New()
	if err != nil {
		return nil, err
	}
	parts, err := goqueue.New()
	return &Handler{w, parts}, err
}
`,
	"handlers/worker/work_index_job_queue.go": `package worker

import (
	"context"
	"errors"
	"reflect"

	"example.com/sending/examples"
	"example.com/sending/rdk-managed/lambda/worker/limits"
	"example.com/sending/rdk-managed/queue"
	"example.com/sending/rdk-managed/schemas"
)

func (h *Handler) WorkIndexJob(ctx context.Context, m queue.Message[schemas.IndexJob], _ limits.Limits) error {
	for i, job := range examples.Jobs {
		want, err := schemas.NewIndexJob(job)
		if err != nil || !reflect.DeepEqual(m.Body, want) {
			continue
		}
		return errors.Join(h.parts.SendParcel(ctx, examples.Parcel), h.work.SendRemoveJob(ctx, examples.Removes[i]))
	}
	return errors.New("this is not what was sent")
}
`,
	"handlers/worker/work_remove_job_queue.go": `package worker

import (
	"context"
	"errors"
	"reflect"

	"example.com/sending/examples"
	"example.com/sending/rdk-managed/lambda/worker/limits"
	"example.com/sending/rdk-managed/queue"
	"example.com/sending/rdk-managed/schemas"
)

func (h *Handler) WorkRemoveJob(_ context.Context, m queue.Message[schemas.RemoveJob], _ limits.Limits) error {
	for _, job := range examples.Removes {
		if want, err := schemas.NewRemoveJob(job); err == nil && reflect.DeepEqual(m.Body, want) {
			return nil
		}
	}
	return errors.New("this is not what was sent")
}
`,
}

// What a function sends with the methods that rdk makes is what the function of the queue gets: also between functions
// with limits and without, in a function that sends to the queue that it reads, and to several.
func TestSendingToQueuesEndToEnd(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("the launcher is for Linux")
	}
	work := t.TempDir()
	writeFiles(t, work, sendingProject)
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply.Run(store, "golden"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(work, "rdk-managed", "lambda", "packer", "send", "notes")); err == nil {
		t.Error("a connection that names no schema gives a client")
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

	writeFiles(t, work, sendingHandlers)
	file := filepath.Join(t.TempDir(), "sent.json")
	mustGo(t, work, nil, "vet", "./...")
	mustGo(t, work, []string{"SENT=" + file}, "test", "-race", "-count=1", "./...")

	var sent []string
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &sent); err != nil || len(sent) != 4 {
		t.Fatalf("%s, %v", b, err)
	}
	bin := t.TempDir()
	mustGo(t, work, nil, "build", "-tags", "lambda.norpc", "-o", filepath.Join(bin, "bootstrap"), "./rdk-managed/launcher")
	mustGo(t, work, nil, "build", "-tags", "lambda.norpc", "-o", filepath.Join(bin, "function"), "./rdk-managed/lambda/worker")
	// take gives the worker the messages, as Lambda does, and returns what it sent, by queue.
	take := func(bodies []string) map[string][]string {
		t.Helper()
		var records []jsonMap
		for _, body := range bodies {
			records = append(records, jsonMap{"messageId": "m", "body": body, "eventSourceARN": "arn:aws:sqs:ap-southeast-2:123456789012:demo-dev-work"})
		}
		event, err := json.Marshal(jsonMap{"Records": records})
		if err != nil {
			t.Fatal(err)
		}
		answers, asked := runCalledFunction(t, bin, `{"work": {"name": "demo-dev-work", "waits_seconds": []}}`, nil, string(event))
		if answers[0] != `{"batchItemFailures":null}` {
			t.Errorf("the worker answers %s", answers[0])
		}
		out := map[string][]string{}
		for _, a := range asked {
			text, ok := strings.CutPrefix(a, "Sent ROLE-KEY ") // the function's own key, and not that of a limit
			var in struct{ QueueUrl, MessageBody string }
			if !ok || json.Unmarshal([]byte(text), &in) != nil {
				t.Errorf("AWS got %s", a)
			}
			name := in.QueueUrl[strings.LastIndexByte(in.QueueUrl, '/')+1:]
			out[name] = append(out[name], in.MessageBody)
		}
		return out
	}
	got := take(sent)
	if parcel := `{"id":"p1","to":{"country":"NZ"},"notes":["one","two"]}`; !slices.Equal(got["demo-dev-go"], []string{parcel, parcel}) || !slices.Equal(got["demo-dev-work"], sent[2:]) {
		t.Errorf("the worker sent %q", got)
	}
	if more := take(got["demo-dev-work"]); len(more) > 0 {
		t.Errorf("the worker sent %q", more)
	}
}
