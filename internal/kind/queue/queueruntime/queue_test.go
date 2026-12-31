package queue

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
)

type job struct {
	Account string         `json:"account"`
	Lines   map[string]int `json:"lines"`
	Parts   []part         `json:"parts"`
	Plain   int
}

type part struct {
	Size int `json:"size"`
}

// waited is what the runtime asked of SQS.
type waited struct {
	url, receipt string
	seconds      int32
}

// told is what a function with two waits gets of its queue jobs.
const told = `{"jobs": {"name": "demo-dev-jobs", "waits_seconds": [10, 20]}}`

func realEvent(t *testing.T) events.SQSEvent {
	t.Helper()
	b, err := os.ReadFile("testdata/event.json")
	if err != nil {
		t.Fatal(err)
	}
	var e events.SQSEvent
	if err := json.Unmarshal(b, &e); err != nil {
		t.Fatal(err)
	}
	return e
}

// dispatch hands an event to a function with one queue, and gives what failed, what the log
// says, and the waits.
func dispatch(t *testing.T, text string, route Route, waitError error, e events.SQSEvent) (failed []string, logged string, waits []waited) {
	t.Helper()
	t.Setenv(CallersVariable, text)
	var log bytes.Buffer
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(was) })
	d, err := New(map[string]Route{"jobs": route}, func(_ context.Context, url, receipt string, seconds int32) error {
		waits = append(waits, waited{url, receipt, seconds})
		return waitError
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := d.Handle(t.Context(), e)
	if err != nil {
		t.Fatalf("the whole call fails, so messages that are done come again: %v", err)
	}
	for _, f := range out.BatchItemFailures {
		failed = append(failed, f.ItemIdentifier)
	}
	return failed, log.String(), waits
}

// messages makes an event of bodies, each on its first try.
func messages(bodies ...string) events.SQSEvent {
	var e events.SQSEvent
	for i, body := range bodies {
		e.Records = append(e.Records, events.SQSMessage{MessageId: fmt.Sprintf("m%d", i), ReceiptHandle: fmt.Sprintf("r%d", i), Body: body,
			EventSourceARN: "arn:aws:sqs:ap-southeast-2:123456789012:demo-dev-jobs", Attributes: map[string]string{"ApproximateReceiveCount": "1", "SentTimestamp": "1"}})
	}
	return e
}

func TestAMethodGetsEachMessage(t *testing.T) {
	var got []Message[job]
	failed, logged, waits := dispatch(t, told, To(func(_ context.Context, m Message[job]) error {
		got = append(got, m)
		return nil
	}), nil, realEvent(t))
	want := []Message[job]{
		{Body: job{Account: "one", Lines: map[string]int{"a": 1}}, ID: "059f36b4-87a3-44ab-83d2-661975830a7d", SentAt: time.UnixMilli(1545082649183).UTC(), Try: 1},
		{Body: job{Account: "two"}, ID: "2e1424d4-f796-459a-8184-9c92662be6da", SentAt: time.UnixMilli(1545082650636).UTC(), Try: 3},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the method got\n%+v, want\n%+v", got, want)
	}
	if len(failed)+len(waits) != 0 || logged != "" {
		t.Errorf("messages that are done give failures %v, waits %v and the log %s", failed, waits, logged)
	}
}

// An event from a bus has four attributes beside it. Without all of them the message is of another sender, whose body
// is as good.
func TestAnEventSaysWhereItCameFrom(t *testing.T) {
	const at = "2026-12-31T01:02:03.5Z"
	event := map[string]string{"event": "placed", "change": "added", "id": "e1-placed", "time": at}
	when := time.Date(2026, 12, 31, 1, 2, 3, 5e8, time.UTC)
	without := func(name, value string) map[string]string {
		out := maps.Clone(event)
		if out[name] = value; value == "" {
			delete(out, name)
		}
		return out
	}
	for name, c := range map[string]struct {
		attributes map[string]string
		is         bool
	}{
		"an event": {event, true}, "nothing": {nil, false}, "an attribute of another sender": {map[string]string{"event": "x"}, false},
		"no id": {without("id", ""), false}, "a time that is none": {without("time", "today"), false}, "and one more": {without("trace", "x"), true},
	} {
		e := messages(`{"account": "a"}`)
		e.Records[0].MessageAttributes = map[string]events.SQSMessageAttribute{}
		for k, v := range c.attributes {
			e.Records[0].MessageAttributes[k] = events.SQSMessageAttribute{DataType: "String", StringValue: &v}
		}
		want := Message[job]{Body: job{Account: "a"}, ID: "m0", SentAt: time.UnixMilli(1).UTC(), Try: 1}
		if c.is {
			want.Event, want.Change, want.EventID, want.HappenedAt = "placed", "added", "e1-placed", when
		}
		for how, route := range map[string]func(func(Message[job])) Route{
			"To": func(got func(Message[job])) Route {
				return To(func(_ context.Context, m Message[job]) error { got(m); return nil })
			},
			"Limited": func(got func(Message[job])) Route {
				return Limited(func(context.Context, job) (int, error) { return 0, nil }, func(_ context.Context, m Message[job], _ int) error { got(m); return nil })
			},
		} {
			var got Message[job]
			if failed, logged, _ := dispatch(t, told, route(func(m Message[job]) { got = m }), nil, e); len(failed) > 0 || logged != "" || !reflect.DeepEqual(got, want) {
				t.Errorf("%s, %s: %+v, %v, %s", name, how, got, failed, logged)
			}
		}
	}
}

// What a method can do wrong fails its own message, and the next one is still handled.
func TestAMessageFailsAlone(t *testing.T) {
	for name, wrong := range map[string]struct {
		do   func() error
		says string
	}{
		"an error":        {func() error { return errors.New("no luck") }, `error="no luck"`},
		"a panic":         {func() error { panic("oh no") }, `panic="oh no"`},
		"a nil error":     {func() error { return fmt.Errorf("w: %w", (*ownError)(nil)) }, "level=ERROR"},
		"not implemented": {func() error { return ErrNotImplemented }, "not implemented"},
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			failed, logged, waits := dispatch(t, told, To(func(_ context.Context, m Message[job]) error {
				if calls++; m.Body.Account == "bad" {
					return wrong.do()
				}
				return nil
			}), nil, messages(`{"account": "bad"}`, `{"account": "good"}`))
			if calls != 2 || !reflect.DeepEqual(failed, []string{"m0"}) {
				t.Errorf("%d calls, and %v failed", calls, failed)
			}
			if !strings.Contains(logged, wrong.says) || !strings.Contains(logged, "queue=jobs message_id=m0 try=1 tries=3") {
				t.Errorf("the log says %s", logged)
			}
			if want := []waited{{"https://sqs.ap-southeast-2.amazonaws.com/123456789012/demo-dev-jobs", "r0", 10}}; !reflect.DeepEqual(waits, want) {
				t.Errorf("the waits are %v, want %v", waits, want)
			}
		})
	}
}

// The wait is the one after the try that failed. After the last try it is 0, so that
// SQS sets the message aside at once. With a count that makes no sense nothing is set (-1 here).
func TestTheWaitIsThatOfTheTry(t *testing.T) {
	for _, c := range []struct {
		count string
		want  int32
	}{{"1", 10}, {"2", 20}, {"3", 0}, {"4", -1}, {"0", -1}, {"-1", -1}, {"", -1}, {"x", -1}} {
		e := messages(`{}`)
		e.Records[0].Attributes["ApproximateReceiveCount"] = c.count
		failed, _, waits := dispatch(t, told, To(func(context.Context, Message[job]) error { return errors.New("x") }), nil, e)
		got := int32(-1)
		if len(waits) > 0 {
			got = waits[0].seconds
		}
		if got != c.want || len(failed) != 1 {
			t.Errorf("after the receive count %q: a wait of %d, want %d; failed %v", c.count, got, c.want, failed)
		}
	}
	if _, _, waits := dispatch(t, `{"jobs": {"name": "demo-dev-jobs", "waits_seconds": []}}`, To(func(context.Context, Message[job]) error { return errors.New("x") }), nil, messages(`{}`)); len(waits) != 1 || waits[0].seconds != 0 {
		t.Errorf("a queue with one try sets %v, want one wait of 0", waits)
	}
}

type apiError struct{}

func (apiError) Error() string     { return "the receipt handle SECRET is not valid" }
func (apiError) ErrorCode() string { return "ReceiptHandleIsInvalid" }

func TestAWaitThatFailsIsLogged(t *testing.T) {
	for want, err := range map[string]error{
		"sqs:ChangeMessageVisibility: ReceiptHandleIsInvalid":    fmt.Errorf("w: %w", apiError{}),
		"sqs:ChangeMessageVisibility: no answer in time":         context.DeadlineExceeded,
		"sqs:ChangeMessageVisibility: there is no usable answer": errors.New("SECRET"),
	} {
		failed, logged, _ := dispatch(t, told, To(func(context.Context, Message[job]) error { return errors.New("x") }), err, messages(`{}`, `{}`))
		if len(failed) != 2 {
			t.Errorf("only %v failed", failed)
		}
		if strings.Count(logged, want) != 2 || !strings.Contains(logged, "wait_seconds=10") || strings.Contains(logged, "SECRET") {
			t.Errorf("the log says %s, want %q", logged, want)
		}
	}
}

type picky struct{ Value pickyValue }
type pickyValue struct{}

func (*pickyValue) UnmarshalJSON(b []byte) error { return fmt.Errorf("cannot use %s", b) }

// A body that is not of the type fails without the method, and the log has none of it.
func TestABadBodyIsNotQuoted(t *testing.T) {
	for body, says := range map[string]string{
		`{"account": "SECRET"`:            "it is not JSON, at byte",
		`SECRET`:                          "it is not JSON, at byte",
		``:                                "it is not JSON, at byte",
		` null `:                          "it is null",
		`"SECRET"`:                        "a value does not fit the type queue.job",
		`{"account": 5}`:                  "in the field account, a value does not fit the type string",
		`{"lines": {"SECRET": "SECRET"}}`: "in the field lines, a value does not fit the type int",
		`{"parts": [{"size": "SECRET"}]}`: "in the field parts.size, a value does not fit the type int",
		`{"Plain": "SECRET"}`:             "in the field Plain, a value does not fit the type int",
		`{"Plain": 9999999999999999999}`:  "in the field Plain, a value does not fit the type int",
	} {
		called := false
		failed, logged, waits := dispatch(t, told, To(func(context.Context, Message[job]) error { called = true; return nil }), nil, messages(body))
		if called || len(failed) != 1 || len(waits) != 1 {
			t.Errorf("%s: called %v, failed %v, waits %v", body, called, failed, waits)
		}
		if !strings.Contains(logged, says) || strings.Contains(logged, "SECRET") || strings.Contains(logged, "99999") {
			t.Errorf("%s: the log says %s, want %q", body, logged, says)
		}
	}
	_, logged, _ := dispatch(t, told, To(func(context.Context, Message[picky]) error { return nil }), nil, messages(`{"Value": "SECRET"}`))
	if !strings.Contains(logged, "a type in it refused a value") || strings.Contains(logged, "SECRET") {
		t.Errorf("the log says %s", logged)
	}
}

func TestALimitThatIsRefusedFailsOnlyItsMessage(t *testing.T) {
	var got []string
	read := func(_ context.Context, j job) (string, error) {
		if j.Account == "*" {
			return "", errors.New(`limit "one-account": the value has characters that it may not have`)
		}
		return "limits of " + j.Account, nil
	}
	failed, logged, waits := dispatch(t, told, Limited(read, func(_ context.Context, m Message[job], limits string) error {
		got = append(got, m.ID+" "+limits)
		return nil
	}), nil, messages(`{"account": "a"}`, `{"account": "*"}`, `{"account": "b"}`))
	if !reflect.DeepEqual(got, []string{"m0 limits of a", "m2 limits of b"}) || !reflect.DeepEqual(failed, []string{"m1"}) || len(waits) != 1 {
		t.Errorf("the method got %v, failed %v, waits %v", got, failed, waits)
	}
	if !strings.Contains(logged, "its limits cannot be used") || !strings.Contains(logged, "one-account") {
		t.Errorf("the log says %s", logged)
	}
}

// AWS can change the code before or after the variables, and a mapping lives for a moment
// longer than its queue's definition. Neither stops the other queues.
func TestAQueueThatIsNotKnown(t *testing.T) {
	two := `{"jobs": {"name": "demo-dev-jobs", "waits_seconds": []}, "later": {"name": "demo-dev-later", "waits_seconds": [1]}}`
	e := messages(`{}`, `{}`, `{}`)
	e.Records[0].EventSourceARN = "arn:aws:sqs:ap-southeast-2:123456789012:demo-dev-later"
	e.Records[1].EventSourceARN = ""
	failed, logged, waits := dispatch(t, two, To(func(context.Context, Message[job]) error { return nil }), nil, e)
	if !reflect.DeepEqual(failed, []string{"m0", "m1"}) || len(waits) != 0 {
		t.Errorf("failed %v, waits %v", failed, waits)
	}
	if strings.Count(logged, "no method for its queue") != 2 {
		t.Errorf("the log says %s", logged)
	}
}

func TestNewNeedsToKnowTheQueues(t *testing.T) {
	for _, text := range []string{"", "x", `{"jobs": 1}`} {
		t.Setenv(CallersVariable, text)
		if _, err := New(nil, nil); err == nil || !strings.Contains(err.Error(), CallersVariable) {
			t.Errorf("with %q: %v", text, err)
		}
	}
}

// OwnWait signs with the credentials that Lambda gave the function.
func TestOwnWait(t *testing.T) {
	var target, auth, token, body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		target, auth, token, body = r.Header.Get("X-Amz-Target"), r.Header.Get("Authorization"), r.Header.Get("X-Amz-Security-Token"), string(b)
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		_, _ = w.Write([]byte("{}"))
	}))
	defer server.Close()
	for k, v := range map[string]string{"AWS_REGION": "ap-southeast-2", "AWS_ACCESS_KEY_ID": "KEY", "AWS_SECRET_ACCESS_KEY": "s", "AWS_SESSION_TOKEN": "TOKEN"} {
		t.Setenv(k, v)
	}
	// The address of a queue is not where the SDK sends a request, so without this it would
	// go to AWS.
	here := func(o *sqs.Options) { o.BaseEndpoint = &server.URL }
	if err := ownWait(here)(t.Context(), "https://sqs.example.com/123456789012/q", "r", 60); err != nil {
		t.Fatal(err)
	}
	if target != "AmazonSQS.ChangeMessageVisibility" || !strings.Contains(auth, "Credential=KEY/") || token != "TOKEN" {
		t.Errorf("SQS got %s, %s, %s", target, auth, token)
	}
	if !strings.Contains(body, `"VisibilityTimeout":60`) || !strings.Contains(body, `"ReceiptHandle":"r"`) {
		t.Errorf("SQS got %s", body)
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	if err := ownWait(here)(t.Context(), "https://sqs.example.com/123456789012/q", "r", 60); err == nil {
		t.Error("it works without credentials")
	}
}
