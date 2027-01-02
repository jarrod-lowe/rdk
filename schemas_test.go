package main

import (
	"path/filepath"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/generate"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// The golden project names a schema in every place where one can be named. Its code builds as rdk makes it and seeds it, and
// does what the design says.
func TestSchemasEndToEnd(t *testing.T) {
	t.Parallel()
	buildAndUse(t, "schemas", usesSchemas)
}

// The classifications of schemas are in the types that the code of a project has, and change nothing of how it is used.
func TestClassifiedSchemasEndToEnd(t *testing.T) {
	t.Parallel()
	buildAndUse(t, "classified-schemas", usesClassified)
}

// The schemas of another repository are types of a package of their own, which work beside those of the project itself.
func TestExternalSchemasEndToEnd(t *testing.T) {
	t.Parallel()
	buildAndUse(t, "external-schemas", usesExternalSchemas)
}

// buildAndUse applies a golden project, and runs the checks and the tests of its code with the given test in it.
func buildAndUse(t *testing.T, name, use string) {
	t.Helper()
	work := t.TempDir()
	golden := filepath.Join("testdata", "golden", name)
	copyDefinitions(t, golden, work)
	writeFiles(t, work, map[string]string{"go.mod": "module example.com/golden\n\ngo 1.26\n"})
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
	writeFiles(t, work, map[string]string{"use/use_test.go": use})
	mustGo(t, work, nil, "mod", "tidy")
	mustGo(t, work, nil, "vet", "./...")
	mustGo(t, work, nil, "test", "-race", "./...")
}

const usesSchemas = `package use

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/aws"

	"example.com/golden/handlers/erase"
	"example.com/golden/handlers/warehouse"
	"example.com/golden/rdk-managed/live-updates/live"
	"example.com/golden/rdk-managed/queue"
	"example.com/golden/rdk-managed/queues/warehouse"
	"example.com/golden/rdk-managed/schemas"
	"example.com/golden/rdk-managed/step"
	"example.com/golden/rdk-managed/steps/erase"
)

// through writes a value as JSON, and reads it again.
func through[T any](t *testing.T, v T, want string) {
	t.Helper()
	text, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if string(text) != want {
		t.Errorf("got  %s\nwant %s", text, want)
	}
	var back T
	if err := json.Unmarshal(text, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, v) {
		t.Errorf("the way through JSON changed %s to %+v", text, back)
	}
}

func TestTheExampleOfTheDesign(t *testing.T) {
	home := schemas.Address{Country: "NZ", City: new("Nelson")}
	given := schemas.OrderPlaced{
		OrderId:  "o-1",
		Total:    schemas.OrderPlacedTotal{Now: 250},
		Delivery: &schemas.OrderPlacedDelivery{Address: home},
		Items:    []schemas.OrderPlacedItemsItem{{Sku: "a", Count: new(int64(2))}, {Sku: "b"}},
	}
	order, err := schemas.NewOrderPlaced(given)
	if err != nil {
		t.Fatal(err)
	}
	through(t, order, ` + "`" + `{"type":"order-placed","orderId":"o-1","total":{"now":250},"delivery":{"method":"courier","address":{"country":"NZ","city":"Nelson"}},"items":[{"sku":"a","count":2},{"sku":"b"}]}` + "`" + `)
	if given.Type != "" || given.Delivery.Method != "" {
		t.Errorf("New changed the caller's own: %+v", given)
	}
	moved, err := schemas.NewCustomerMoved(schemas.CustomerMoved{CustomerId: "c-1", To: home})
	if err != nil {
		t.Fatal(err)
	}
	through(t, moved, ` + "`" + `{"type":"customer-moved","customerId":"c-1","to":{"country":"NZ","city":"Nelson"}}` + "`" + `)

	// What is not there stays away, at every level.
	least, err := schemas.NewOrderPlaced(schemas.OrderPlaced{OrderId: "o-2", Total: schemas.OrderPlacedTotal{Now: 1, Discount: new(0.5)}, Note: new("")})
	if err != nil {
		t.Fatal(err)
	}
	through(t, least, ` + "`" + `{"type":"order-placed","orderId":"o-2","note":"","total":{"now":1,"discount":0.5}}` + "`" + `)

	_, err = schemas.NewOrderPlaced(schemas.OrderPlaced{Delivery: &schemas.OrderPlacedDelivery{Method: "secret"}})
	if err == nil || !strings.Contains(err.Error(), "OrderPlaced.delivery.method") || strings.Contains(err.Error(), "secret") {
		t.Errorf("another value than the fixed one gives %v", err)
	}
	if _, err := schemas.NewOrderPlaced(order); err != nil {
		t.Errorf("the fixed value itself gives %v", err)
	}
	// Left out and null are two things.
	through(t, schemas.Changes{Type: "changes", Threads: []string{"a"}, Until: schemas.Null[time.Time]()}, ` + "`" + `{"type":"changes","threads":["a"],"until":null}` + "`" + `)
	through(t, schemas.Changes{Type: "changes", Threads: []string{"a"}}, ` + "`" + `{"type":"changes","threads":["a"]}` + "`" + `)
}

// heard is the methods of the function warehouse.
type heard struct{ got []string }

func (h *heard) ShopOrderPlaced(_ context.Context, m queue.Message[schemas.OrderPlaced]) error {
	h.got = append(h.got, "placed "+m.Body.OrderId)
	return nil
}

func (h *heard) ShopCustomerMoved(_ context.Context, m queue.Message[schemas.CustomerMoved]) error {
	h.got = append(h.got, "moved to "+m.Body.To.Country)
	return nil
}

func (h *heard) Review(context.Context, queue.Message[schemas.OrderToReview]) error { return nil }

func (h *heard) Returns(context.Context, queue.Message[warehouse.Return]) error { return nil }

func TestEachMessageGoesToTheMethodOfItsSchema(t *testing.T) {
	t.Setenv("RDK_CALLERS", ` + "`" + `{"shop": {"name": "demo-dev-shop", "waits_seconds": []}}` + "`" + `)
	h := &heard{}
	d, err := queues.New(h)
	if err != nil {
		t.Fatal(err)
	}
	var e events.SQSEvent
	for _, body := range []string{` + "`" + `{"type":"customer-moved","to":{"country":"NZ"}}` + "`, `" + `{"type":"order-placed","orderId":"o-1"}` + "`, `" + `{"type":"order-needs-review"}` + "`" + `} {
		e.Records = append(e.Records, events.SQSMessage{MessageId: body, Body: body, EventSourceARN: "arn:aws:sqs:ap-southeast-2:123456789012:demo-dev-shop"})
	}
	out, err := d.Handle(t.Context(), e)
	if err != nil || len(out.BatchItemFailures) != 1 || out.BatchItemFailures[0].ItemIdentifier != e.Records[2].Body {
		t.Errorf("%+v, %v", out, err)
	}
	if want := []string{"moved to NZ", "placed o-1"}; !reflect.DeepEqual(h.got, want) {
		t.Errorf("the methods got %q", h.got)
	}
}

// erasing is the methods of the function erase.
type erasing struct{ state schemas.ErasedState }

func (e erasing) EraseFiles(_ context.Context, input schemas.EraseJob) (schemas.Erased, error) {
	return schemas.Erased{State: e.state, Count: int64(len(input.Parts[0].Parts))}, nil
}

func (e erasing) EraseLogin(context.Context, erase.Login) (schemas.Erased, error) {
	return schemas.Erased{}, step.ErrNotImplemented
}

func TestTheResultOfAStepHasItsFixedValues(t *testing.T) {
	call := step.Call{StepFunction: "close-account", Step: "EraseFiles", Method: "EraseFiles", Input: []byte(` + "`" + `{"account":"a","parts":[{"name":"mail","parts":[{"name":"files"}]}]}` + "`" + `)}
	d, err := steps.New(erasing{})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := d.Handle(t.Context(), call); err != nil || string(out.RawMessage) != ` + "`" + `{"state":"erased","count":1}` + "`" + ` {
		t.Errorf("%s, %v", out.RawMessage, err)
	}
	if d, err = steps.New(erasing{"gone"}); err != nil {
		t.Fatal(err)
	}
	if out, err := d.Handle(t.Context(), call); err == nil || strings.Contains(err.Error(), "gone") {
		t.Errorf("another value gives %s, %v", out.RawMessage, err)
	}
}

func TestALiveUpdateHasItsFixedValues(t *testing.T) {
	var got []string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var sent struct{ Events []string }
		_ = json.Unmarshal(b, &sent)
		got = append(got, sent.Events...)
		_, _ = io.WriteString(w, ` + "`" + `{"failed": [], "successful": [{}]}` + "`" + `)
	}))
	defer server.Close()
	t.Setenv("LIVE_HOST", strings.TrimPrefix(server.URL, "https://"))
	t.Setenv("LIVE_CHANNELS", "/demo-dev-live")
	t.Setenv("AWS_REGION", "ap-southeast-2")
	client, err := live.NewFromConfig(aws.Config{HTTPClient: server.Client(), Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: "k", SecretAccessKey: "s"}, nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.SendChanges(t.Context(), "one", schemas.Changes{Threads: []string{"t1"}}); err != nil {
		t.Fatal(err)
	}
	if err := client.SendChanges(t.Context(), "one", schemas.Changes{Type: "other"}); err == nil {
		t.Error("a message with another fixed value was sent")
	}
	if want := []string{` + "`" + `{"type":"changes","threads":["t1"]}` + "`" + `}; !reflect.DeepEqual(got, want) {
		t.Errorf("AWS got %q", got)
	}
}
`

const usesClassified = `package use

import (
	"encoding/json"
	"reflect"
	"testing"

	"example.com/golden/rdk-managed/api/customers"
	"example.com/golden/rdk-managed/schemas"
)

// class is what a tag says: of a field, or of the whole type with the name _.
func class(v any, field string) string {
	f, _ := reflect.TypeOf(v).FieldByName(field)
	return f.Tag.Get("data_classification")
}

func TestTheClassificationsAreInTheTypes(t *testing.T) {
	for _, tt := range []struct {
		of    any
		field string
		want  string
	}{
		{schemas.OrderPlaced{}, "_", "protected"},
		{schemas.OrderPlaced{}, "OrderId", "internal"},
		{schemas.OrderPlaced{}, "Delivery", "protected"},
		{schemas.Note{}, "_", ""},
		{schemas.Note{}, "Text", "protected"},
		{api.Customer{}, "_", "protected"},
		{api.Customer{}, "Id", "internal"},
		{api.Customer{}, "Nickname", "protected"},
	} {
		if got := class(tt.of, tt.field); got != tt.want {
			t.Errorf("%T.%s is %q, want %q", tt.of, tt.field, got, tt.want)
		}
	}
}

func TestNothingElseChanges(t *testing.T) {
	note, err := schemas.NewNote(schemas.Note{CustomerId: "c-1", Text: schemas.Null[string]()})
	if err != nil {
		t.Fatal(err)
	}
	text, err := json.Marshal(note)
	if err != nil {
		t.Fatal(err)
	}
	if want := ` + "`" + `{"customerId":"c-1","text":null,"tags":null}` + "`" + `; string(text) != want {
		t.Errorf("got %s, want %s", text, want)
	}
	if home := (schemas.Address{Country: "NZ"}); home != (schemas.Address{Country: "NZ"}) {
		t.Error("two that are the same are not equal")
	}
}
`

const usesExternalSchemas = `package use

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"example.com/golden/rdk-managed/queue"
	"example.com/golden/rdk-managed/schemas"
	mailerschemas "example.com/golden/rdk-managed/schemas/mailer"
)

// The two schemas that name mailbox have one type for it, and an optional one is a pointer.
func TestTheyShareTheStructInside(t *testing.T) {
	box := mailerschemas.Mailbox{AccountId: "a-1"}
	job, err := mailerschemas.NewIndexJob(mailerschemas.IndexJob{EmailId: "e-1", Mailbox: box})
	if err != nil {
		t.Fatal(err)
	}
	moved, err := mailerschemas.NewEmailMoved(mailerschemas.EmailMoved{EmailId: "e-1", From: &job.Mailbox, To: box})
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		of   any
		want string
	}{
		{job, "{\"emailId\":\"e-1\",\"mailbox\":{\"accountId\":\"a-1\"},\"type\":\"index-job\"}"},
		{moved, "{\"emailId\":\"e-1\",\"from\":{\"accountId\":\"a-1\"},\"to\":{\"accountId\":\"a-1\"},\"type\":\"email-moved\"}"},
	} {
		text, err := json.Marshal(tt.of)
		if err != nil {
			t.Fatal(err)
		}
		var got, want any
		if err := errors.Join(json.Unmarshal(text, &got), json.Unmarshal([]byte(tt.want), &want)); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got %s, want %s", text, tt.want)
		}
	}
}

func TestTheClassificationsOfTheSourceAreInTheTypes(t *testing.T) {
	for field, want := range map[string]string{"_": "protected", "AccountId": "internal", "Address": "protected"} {
		f, _ := reflect.TypeOf(mailerschemas.Mailbox{}).FieldByName(field)
		if got := f.Tag.Get("data_classification"); got != want {
			t.Errorf("%s is %q, want %q", field, got, want)
		}
	}
}

// A function with methods for schemas of both places gets each message in the method for it.
type both struct{ got []string }

func (b *both) index(_ context.Context, m queue.Message[mailerschemas.IndexJob]) error {
	b.got = append(b.got, "index "+m.Body.Mailbox.AccountId)
	return nil
}

func (b *both) remove(_ context.Context, m queue.Message[schemas.RemoveJob]) error {
	b.got = append(b.got, "remove "+m.Body.EmailId)
	return nil
}

func TestThoseOfTheSourceAndOfTheProjectAreDifferentTypes(t *testing.T) {
	b := &both{}
	if err := b.index(t.Context(), queue.Message[mailerschemas.IndexJob]{Body: mailerschemas.IndexJob{Mailbox: mailerschemas.Mailbox{AccountId: "a-1"}}}); err != nil {
		t.Fatal(err)
	}
	if err := b.remove(t.Context(), queue.Message[schemas.RemoveJob]{Body: schemas.RemoveJob{EmailId: "e-1"}}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"index a-1", "remove e-1"}; !reflect.DeepEqual(b.got, want) {
		t.Errorf("got %v, want %v", b.got, want)
	}
}
`
