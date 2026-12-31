package sending

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/eventbridgev2"
	bustypes "github.com/aws/aws-sdk-go-v2/service/eventbridgev2/types"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/google/go-cmp/cmp"
	"github.com/jarrod-lowe/rdk/internal/kind/dynamodbtable/relay/rows"
)

var now = time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)

// sent is an event that a bus took.
type sent struct {
	Data     string
	Metadata map[string]string
}

// aBus is EventBridge, with the limits that it has.
type aBus struct {
	t      *testing.T
	refuse func(data string) string // an error code for one entry
	fail   func(n int) error        // for a whole call, by its number from 1
	calls  []int                    // the entries of each call
	got    map[string][]sent        // by ARN
	short  bool                     // the answer has too few results
}

func (b *aBus) PutRawEvents(ctx context.Context, in *eventbridgev2.PutRawEventsInput, _ ...func(*eventbridgev2.Options)) (*eventbridgev2.PutRawEventsOutput, error) {
	b.calls = append(b.calls, len(in.Entries))
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if b.fail != nil {
		if err := b.fail(len(b.calls)); err != nil {
			return nil, err
		}
	}
	size := 0
	out := &eventbridgev2.PutRawEventsOutput{}
	for _, e := range in.Entries {
		size += len(e.Data)
		for k, v := range e.Metadata {
			size += len(k) + len(v)
		}
		if aws.ToString(e.SystemMetadata.ContentType) != "application/json" {
			b.t.Errorf("the content type is %v", e.SystemMetadata.ContentType)
		}
		var result bustypes.PutRawEventsResultEntry
		if b.refuse != nil {
			if code := b.refuse(string(e.Data)); code == "INVALID" {
				return nil, &bustypes.InvalidInputException{Message: aws.String("secret")}
			} else if code != "" {
				result.ErrorCode, result.ErrorMessage = &code, aws.String("secret")
			}
		}
		out.Entries = append(out.Entries, result)
	}
	if size > 1<<20 || len(in.Entries) == 0 || len(in.Entries) > 100 {
		b.t.Errorf("a call has %d entries and %d bytes", len(in.Entries), size)
	}
	for i, e := range in.Entries {
		if out.Entries[i].ErrorCode == nil {
			b.got[*in.EventBusArn] = append(b.got[*in.EventBusArn], sent{string(e.Data), e.Metadata})
		}
	}
	if b.short {
		out.Entries = out.Entries[1:]
	}
	return out, nil
}

type message struct{ Body, Reason string }

// theQueues is SQS, with the limits that it has.
type theQueues struct {
	t      *testing.T
	err    error
	refuse func(body string) bool
	got    map[string][]message // by URL
	waits  map[string]int32     // seconds, by receipt
	again  error                // for a change of when messages come back
}

func (q *theQueues) SendMessageBatch(ctx context.Context, in *sqs.SendMessageBatchInput, _ ...func(*sqs.Options)) (*sqs.SendMessageBatchOutput, error) {
	if q.err != nil {
		return nil, q.err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	size := 0
	out := &sqs.SendMessageBatchOutput{}
	for _, e := range in.Entries {
		m := message{Body: *e.MessageBody}
		size += len(m.Body)
		for name, v := range e.MessageAttributes {
			m.Reason = *v.StringValue
			size += len(name) + len(m.Reason) + len(*v.DataType)
		}
		if strings.ContainsAny(m.Body, "\ufffe\uffff\x01") {
			q.t.Error("a message has a character that SQS refuses")
		}
		if q.refuse != nil && q.refuse(m.Body) {
			out.Failed = append(out.Failed, types.BatchResultErrorEntry{Id: e.Id, Code: aws.String("InternalError"), Message: aws.String("secret")})
			continue
		}
		q.got[*in.QueueUrl] = append(q.got[*in.QueueUrl], m)
		out.Successful = append(out.Successful, types.SendMessageBatchResultEntry{Id: e.Id})
	}
	if size > 1<<20 || len(in.Entries) == 0 || len(in.Entries) > 10 {
		q.t.Errorf("a call has %d messages and %d bytes", len(in.Entries), size)
	}
	return out, nil
}

func (q *theQueues) ChangeMessageVisibilityBatch(_ context.Context, in *sqs.ChangeMessageVisibilityBatchInput, _ ...func(*sqs.Options)) (*sqs.ChangeMessageVisibilityBatchOutput, error) {
	if *in.QueueUrl != "waiting" || len(in.Entries) > 10 {
		q.t.Errorf("%d messages of the queue %s", len(in.Entries), *in.QueueUrl)
	}
	if q.again != nil {
		return nil, q.again
	}
	for _, e := range in.Entries {
		q.waits[*e.ReceiptHandle] = e.VisibilityTimeout
	}
	return &sqs.ChangeMessageVisibilityBatchOutput{}, nil
}

type fixture struct {
	*Relay
	bus    *aBus
	queues *theQueues
	log    *bytes.Buffer
}

// newRelay has one event for each row with an id, and another, for another bus, for those that are big.
func newRelay(t *testing.T) fixture {
	t.Helper()
	is := func(field string, tests ...rows.Test) *rows.Tests {
		return &rows.Tests{New: map[string]rows.Field{field: {Any: tests}}}
	}
	yes, hundred := true, "100"
	shape := rows.Shape{Fields: map[string]rows.Shape{"id": {From: []string{"new", "id"}}, "note": {From: []string{"new", "note"}}}}
	f := fixture{bus: &aBus{t: t, got: map[string][]sent{}}, queues: &theQueues{t: t, got: map[string][]message{}, waits: map[string]int32{}}, log: &bytes.Buffer{}}
	f.Relay = &Relay{
		Settings: rows.Settings{Key: "PK", Events: []rows.Event{
			{Name: "seen", Bus: "events", On: []string{"added", "changed"}, Filter: is("id", rows.Test{ExistsSimple: &yes}), Shape: shape},
			{Name: "big", Bus: "other", On: []string{"added"}, Refine: is("total", rows.Test{Above: &hundred}), Shape: rows.Shape{Fields: map[string]rows.Shape{"total": {From: []string{"new", "total"}}}}},
		}},
		Places: Places{Buses: map[string]string{"events": "arn:events", "other": "arn:other"}, KeepTrying: map[string]int{"other/big": 10}, Waiting: "waiting", Unsent: "unsent"},
		Bus:    f.bus, Queues: f.queues, Now: func() time.Time { return now },
		Log: slog.New(slog.NewJSONHandler(f.log, nil)),
	}
	t.Cleanup(func() {
		if strings.Contains(f.log.String(), "secret") {
			t.Errorf("the log has what was in a row, or in AWS's message:\n%s", f.log)
		}
	})
	return f
}

func rowOf(n int, image string) string {
	return fmt.Sprintf(`{"eventID": "id%d", "eventName": "INSERT", "eventSource": "aws:dynamodb", "eventSourceARN": "arn:stream",
		"dynamodb": {"ApproximateCreationDateTime": 1798711200, "SequenceNumber": "%d", "NewImage": %s}}`, n, n, image)
}

func small(n int) string {
	return rowOf(n, fmt.Sprintf(`{"id": {"S": "secret%d"}, "note": {"S": "n"}}`, n))
}

func (f fixture) handle(t *testing.T, records ...string) []string {
	t.Helper()
	got, err := f.Handle(t.Context(), json.RawMessage(`{"Records": [`+strings.Join(records, ",")+`]}`))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, failure := range got.Failures {
		out = append(out, failure.ID)
	}
	return out
}

func check(t *testing.T, what string, got, want any) {
	t.Helper()
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("%s (-want +got):\n%s", what, diff)
	}
}

func TestEventsGoToTheirBuses(t *testing.T) {
	f := newRelay(t)
	failures := f.handle(t,
		rowOf(1, `{"id": {"S": "a"}, "total": {"N": "100.00000000000000000001"}, "note": {"S": "<&>"}}`),
		rowOf(2, `{"total": {"N": "5"}}`),
		rowOf(3, `{"id": {"N": "3"}}`))
	check(t, "failures", failures, []string(nil))
	check(t, "calls", f.bus.calls, []int{2, 1})
	meta := func(name, id string) map[string]string {
		return map[string]string{"event": name, "change": "added", "id": id, "time": "2026-12-31T10:00:00Z"}
	}
	check(t, "events", f.bus.got, map[string][]sent{
		"arn:events": {{`{"id":"a","note":"<&>"}`, meta("seen", "id1-seen")}, {`{"id":3}`, meta("seen", "id3-seen")}},
		"arn:other":  {{`{"total":100.00000000000000000001}`, meta("big", "id1-big")}},
	})
	check(t, "messages", f.queues.got, map[string][]message{})
	if log := f.log.String(); strings.Count(log, "\n") != 1 || !strings.Contains(log, `"event":"seen","field":"new.note","events":1`) {
		t.Errorf("the log is\n%s", log)
	}
}

// Changes that give nothing, as AWS's filter lets some through, make no call at all.
func TestNothingToSend(t *testing.T) {
	f := newRelay(t)
	check(t, "failures", f.handle(t, rowOf(1, `{"x": {"S": "a"}}`)), []string(nil))
	check(t, "calls", f.bus.calls, []int(nil))
}

func TestEventsAreSentInBatches(t *testing.T) {
	f := newRelay(t)
	var records []string
	for i := range 250 {
		records = append(records, small(i))
	}
	f.handle(t, records...)
	check(t, "calls", f.bus.calls, []int{100, 100, 50})

	f = newRelay(t)
	records = nil
	for i := range 5 {
		records = append(records, rowOf(i, `{"id": {"S": "`+strings.Repeat("x", 350_000)+`"}}`))
	}
	f.handle(t, records...)
	check(t, "calls with large events", f.bus.calls, []int{2, 2, 1})
}

func TestWhatTheBusRefusesWaits(t *testing.T) {
	f := newRelay(t)
	f.bus.refuse = func(data string) string {
		if strings.Contains(data, "secret2") {
			return "Throttling"
		}
		return ""
	}
	check(t, "failures", f.handle(t, small(1), small(2), small(3)), []string(nil))
	check(t, "events", len(f.bus.got["arn:events"]), 2)
	check(t, "messages", f.queues.got, map[string][]message{"waiting": {{Body: `{"bus":"events","event":"seen","change":"added","id":"id2-seen","time":"2026-12-31T10:00:00Z","data":{"id":"secret2","note":"n"}}`}}})
	if !strings.Contains(f.log.String(), `"problem":"Throttling"`) {
		t.Errorf("the log is\n%s", f.log)
	}
}

func TestOneBadEntryDoesNotHoldTheOthersOfItsCall(t *testing.T) {
	f := newRelay(t)
	f.bus.refuse = func(data string) string {
		if strings.Contains(data, "secret2\"") {
			return "INVALID"
		}
		return ""
	}
	var records []string
	for i := range 8 {
		records = append(records, small(i))
	}
	check(t, "failures", f.handle(t, records...), []string(nil))
	check(t, "events", len(f.bus.got["arn:events"]), 7)
	check(t, "waiting", len(f.queues.got["waiting"]), 1)
}

func TestWhenTheBusIsDownNothingMoreIsTried(t *testing.T) {
	f := newRelay(t)
	f.bus.fail = func(n int) error {
		if n == 2 {
			return errors.New("secret: no route")
		}
		return nil
	}
	var records []string
	for i := range 350 {
		records = append(records, small(i))
	}
	check(t, "failures", f.handle(t, records...), []string(nil))
	check(t, "calls", f.bus.calls, []int{100, 100})
	check(t, "waiting", len(f.queues.got["waiting"]), 250)
}

func TestAnAnswerThatIsTooShortMakesAllOfItWait(t *testing.T) {
	f := newRelay(t)
	f.bus.short = true
	f.handle(t, small(1), small(2))
	check(t, "waiting", len(f.queues.got["waiting"]), 2) // twice is better than never
}

func TestABusThatTheRelayDoesNotKnowYet(t *testing.T) {
	f := newRelay(t)
	delete(f.Places.Buses, "events")
	check(t, "failures", f.handle(t, small(1)), []string(nil))
	check(t, "waiting", len(f.queues.got["waiting"]), 1)
}

func TestTheStreamKeepsWhatNeitherTheBusNorTheQueueTook(t *testing.T) {
	refuse := func(data string) string {
		if strings.Contains(data, "secret1") {
			return ""
		}
		return "InternalError"
	}
	f := newRelay(t)
	f.bus.refuse, f.queues.err = refuse, errors.New("secret")
	check(t, "failures", f.handle(t, small(1), small(4), small(3)), []string{"4"})

	f = newRelay(t)
	f.bus.refuse, f.queues.refuse = refuse, func(body string) bool { return strings.Contains(body, "id3") }
	check(t, "failures", f.handle(t, small(1), small(4), small(3)), []string{"3"})
	check(t, "waiting", len(f.queues.got["waiting"]), 1)

	f = newRelay(t)
	f.queues.err = errors.New("secret")
	check(t, "failures of a record that can't be read", f.handle(t, small(1), rowOf(2, `{"id": {"S": 5}}`), small(3)), []string{"2"})

	if got, err := f.Handle(t.Context(), json.RawMessage(`{"Records": [{"eventSource": "aws:dynamodb"}]}`)); err == nil {
		t.Errorf("a record with no sequence number gives %v, and is lost", got)
	}
}

// The bus must leave time for the queue.
func TestTheQueueHasTimeWhenTheBusHangs(t *testing.T) {
	f := newRelay(t)
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(forQueues-time.Second))
	defer cancel()
	got, err := f.Handle(ctx, json.RawMessage(`{"Records": [`+small(1)+`]}`))
	check(t, "failures", got, Response{})
	check(t, "waiting", len(f.queues.got["waiting"]), 1)
	if err != nil {
		t.Error(err)
	}
}

func TestARecordThatCannotBeReadIsSetAside(t *testing.T) {
	f := newRelay(t)
	check(t, "failures", f.handle(t, small(1), rowOf(2, `{"id": {"S": ["secret"]}}`), rowOf(3, `{"id": {"XX": "secret"}}`), rowOf(4, `{"id": {"S": "a"}, "panic": {"": 1}}`), small(5)), []string(nil))
	check(t, "events", len(f.bus.got["arn:events"]), 2)
	unsent := f.queues.got["unsent"]
	if len(unsent) != 3 {
		t.Fatalf("%d are set aside: %+v", len(unsent), unsent)
	}
	check(t, "the note", unsent[0], message{Body: `{"id":"id2","record":"arn:stream 2"}`, Reason: "a value of the type S is not in DynamoDB's form"})
}

func TestAPanicIsOnlyThatRecordsProblem(t *testing.T) {
	f := newRelay(t)
	f.Settings.Events[1].Shape = rows.Shape{From: []string{}} // which rdk apply never writes
	check(t, "failures", f.handle(t, rowOf(1, `{"id": {"S": "secret"}, "total": {"N": "500"}}`), small(2)), []string(nil))
	check(t, "events", len(f.bus.got["arn:events"]), 1)
	check(t, "set aside", len(f.queues.got["unsent"]), 1)
}

func TestAnEventThatIsTooLargeIsSetAsideAsANote(t *testing.T) {
	f := newRelay(t)
	f.handle(t, rowOf(1, `{"id": {"S": "`+strings.Repeat("x", MaxEvent)+`"}}`), small(2))
	check(t, "events", len(f.bus.got["arn:events"]), 1)
	check(t, "set aside", f.queues.got["unsent"], []message{{Body: `{"bus":"events","event":"seen","change":"added","id":"id1-seen","time":"2026-12-31T10:00:00Z","record":"arn:stream 1"}`, Reason: "too-large"}})
}

// The largest event that may go has to fit both the bus and a message.
func TestTheLargestEventCanWait(t *testing.T) {
	f := newRelay(t)
	f.bus.fail = func(int) error { return errors.New("down") }
	f.handle(t, rowOf(1, `{"id": {"S": "`+strings.Repeat("x", MaxEvent-len(`{"id":""}`))+`"}}`))
	check(t, "waiting", len(f.queues.got["waiting"]), 1)
}

func TestWhatWaitsHasNoCharacterThatSQSRefuses(t *testing.T) {
	f := newRelay(t)
	f.bus.fail = func(int) error { return errors.New("down") }
	check(t, "failures", f.handle(t, rowOf(1, `{"id": {"S": "a\u0001\ufffe\uffff"}}`)), []string(nil))
	check(t, "waiting", len(f.queues.got["waiting"]), 1)
}

func waitingFor(n int, ago time.Duration, body string) string {
	b, _ := json.Marshal(map[string]any{"messageId": "m" + strconv.Itoa(n), "receiptHandle": "r" + strconv.Itoa(n), "body": body, "eventSource": "aws:sqs",
		"attributes": map[string]string{"SentTimestamp": strconv.FormatInt(now.Add(-ago).UnixMilli(), 10)}})
	return string(b)
}

func body(bus, name, data string) string {
	return `{"bus":"` + bus + `","event":"` + name + `","change":"added","id":"id1-` + name + `","time":"2026-12-31T10:00:00Z","data":` + data + `}`
}

func TestAWaitingEventIsSentAsItWas(t *testing.T) {
	f := newRelay(t)
	f.bus.fail = func(int) error { return errors.New("down") }
	record := rowOf(1, `{"id": {"S": "<é\u2028\ufffe\"> &"}, "note": {"N": "1.10000000000000000000000000000000000001"}}`)
	f.handle(t, record)
	f.bus.fail = nil
	f.handle(t, record)
	check(t, "failures", f.handle(t, waitingFor(1, time.Minute, f.queues.got["waiting"][0].Body)), []string(nil))
	got := f.bus.got["arn:events"]
	if len(got) != 2 || !json.Valid([]byte(got[1].Data)) {
		t.Fatalf("the bus got %v", got)
	}
	check(t, "the event the second time", got[1], got[0])
}

func TestHowLongAnEventWaits(t *testing.T) {
	const m = time.Minute
	for _, c := range []struct {
		event string // seen has the default, a day. big has 10 minutes
		ago   time.Duration
		want  time.Duration // 0 is that it goes to the unsent queue
	}{
		{"seen", 5 * time.Second, m}, {"seen", m, 5 * m}, {"seen", 6 * m, 15 * m}, {"seen", 21 * m, 60 * m}, {"seen", 81 * m, 60 * m},
		{"seen", 23*60*m + 30*m, 30 * m}, {"seen", 24 * 60 * m, 0}, {"seen", 200 * 60 * m, 0},
		{"big", m, 5 * m}, {"big", 6 * m, 4 * m}, {"big", 10 * m, 0},
	} {
		f := newRelay(t)
		f.bus.refuse = func(string) string { return "Throttling" }
		bus := map[string]string{"seen": "events", "big": "other"}[c.event]
		text := body(bus, c.event, `{"id":"secret"}`)
		failures := f.handle(t, waitingFor(1, c.ago, text))
		if c.want == 0 {
			check(t, fmt.Sprint(c), failures, []string(nil))
			check(t, fmt.Sprint(c), f.queues.got["unsent"], []message{{text, "bus-refused"}})
			continue
		}
		check(t, fmt.Sprint(c), failures, []string{"m1"})
		check(t, fmt.Sprint(c), f.queues.waits, map[string]int32{"r1": int32(c.want / time.Second)})
	}
}

func TestSomeOfTheWaitingEventsAreRefusedAgain(t *testing.T) {
	f := newRelay(t)
	f.bus.refuse = func(data string) string {
		if n, _ := strconv.Atoi(strings.Trim(data, `{"id:}`)); n%2 == 1 {
			return "Throttling"
		}
		return ""
	}
	var records, want []string
	for i := range 30 {
		records = append(records, waitingFor(i, 2*time.Minute, body("events", "seen", fmt.Sprintf(`{"id":%d}`, i))))
		if i%2 == 1 {
			want = append(want, "m"+strconv.Itoa(i))
		}
	}
	failures := f.handle(t, records...)
	check(t, "failures", failures, want)
	check(t, "events", len(f.bus.got["arn:events"]), 15)
	check(t, "waits", len(f.queues.waits), 15)

	f.queues.again = errors.New("secret") // they still must not be deleted
	check(t, "failures when the wait can't be set", f.handle(t, records...), want)
}

func TestAnEventStaysInTheQueueUntilTheOtherHasIt(t *testing.T) {
	f := newRelay(t)
	f.bus.fail = func(int) error { return errors.New("down") }
	f.queues.err = errors.New("down")
	check(t, "failures", f.handle(t, waitingFor(1, 48*time.Hour, body("events", "seen", `{}`))), []string{"m1"})
}

func TestAMessageThatIsNoWholeEvent(t *testing.T) {
	f := newRelay(t)
	whole := body("events", "seen", `{}`)
	records := []string{
		waitingFor(1, 0, "secret"), waitingFor(2, 0, `{"id":"id2","record":"arn:stream 2"}`), waitingFor(3, 0, strings.Replace(whole, `"added"`, `""`, 1)),
		waitingFor(4, 0, whole),
	}
	check(t, "failures", f.handle(t, records...), []string(nil))
	check(t, "events", len(f.bus.got["arn:events"]), 1)
	var bodies []string
	for _, m := range f.queues.got["unsent"] {
		bodies = append(bodies, m.Body)
	}
	if want := []string{`{"data":"secret"}`, `{"id":"id2","record":"arn:stream 2"}`}; len(bodies) != 3 || !slices.Equal(bodies[:2], want) {
		t.Errorf("set aside: %q", bodies)
	}
	if _, err := f.Handle(t.Context(), json.RawMessage(`{"Records": [{"eventSource": "aws:sqs"}]}`)); err == nil {
		t.Error("a message without an id is taken as done")
	}
}

func TestACallThatIsNotForTheRelay(t *testing.T) {
	f := newRelay(t)
	for _, raw := range []string{`{}`, `[]`, `{"Records": []}`, `{"Records": [{"eventSource": "aws:s3"}]}`, `{"Records": ["secret"]}`} {
		if _, err := f.Handle(t.Context(), json.RawMessage(raw)); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", raw, err)
		}
	}
}

func TestTheAnswerIsAsLambdaWantsIt(t *testing.T) {
	got, err := json.Marshal(Response{Failures: []Failure{{"7"}}})
	if want := `{"batchItemFailures":[{"itemIdentifier":"7"}]}`; err != nil || string(got) != want {
		t.Errorf("the answer is %s (%v), want %s", got, err, want)
	}
}
