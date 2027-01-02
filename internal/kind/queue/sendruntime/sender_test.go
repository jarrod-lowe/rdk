package sender

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
)

const address = "https://sqs.ap-southeast-2.amazonaws.com/123456789012/demo-dev-work"

// fake is SQS: it keeps what it was sent, and gives these answers one after another, the last one for ever.
type fake struct {
	answers []string // "400 <code>", "500", or "" for one that is good
	bodies  []string
	urls    []string
	calls   []string
}

func (f *fake) config(t *testing.T) aws.Config {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var in struct{ QueueUrl, MessageBody string }
		_ = json.Unmarshal(b, &in)
		f.bodies, f.urls, f.calls = append(f.bodies, in.MessageBody), append(f.urls, in.QueueUrl), append(f.calls, r.Header.Get("X-Amz-Target"))
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		answer := f.answers[min(len(f.bodies), len(f.answers))-1]
		if code, ok := strings.CutPrefix(answer, "400 "); ok {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"__type":"`+code+`","message":"alice"}`)
			return
		}
		if answer == "500" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, `{"MessageId":"m"}`)
	}))
	t.Cleanup(server.Close)
	return aws.Config{Region: "ap-southeast-2", BaseEndpoint: &server.URL, HTTPClient: http.DefaultClient,
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "a", SecretAccessKey: "b"}, nil
		})}
}

type job struct {
	Account string  `json:"account"`
	Note    *string `json:"note,omitempty"`
}

func TestSending(t *testing.T) {
	f := &fake{answers: []string{"500", ""}}
	t.Setenv("WORK_QUEUE_URL", address)
	q, err := New("WORK", Own(f.config(t)))
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Send(t.Context(), job{Account: "alice"}); err != nil {
		t.Fatal(err)
	}
	// AWS's library tries again by itself.
	want := `{"account":"alice"}`
	if !slices.Equal(f.bodies, []string{want, want}) || f.urls[1] != address || f.calls[1] != "AmazonSQS.SendMessage" {
		t.Errorf("SQS got %q at %q, by %q", f.bodies, f.urls, f.calls)
	}
}

// SQS refuses a message with either of two characters that JSON can have, and every other one is fine or is written in
// another way already.
func TestCharactersThatSQSRefuses(t *testing.T) {
	f := &fake{answers: []string{""}}
	t.Setenv("WORK_QUEUE_URL", address)
	q, err := New("WORK", Own(f.config(t)))
	if err != nil {
		t.Fatal(err)
	}
	given := job{Account: "a\ufffeb\uffffc\x00\x1f\u2028\ufffd é 😀 \\ufffe"}
	if err := q.Send(t.Context(), given); err != nil {
		t.Fatal(err)
	}
	for _, r := range f.bodies[0] {
		if r == '\ufffe' || r == '\uffff' || r < ' ' {
			t.Errorf("SQS would refuse %U", r)
		}
	}
	var back job
	if err := json.Unmarshal([]byte(f.bodies[0]), &back); err != nil || back != given {
		t.Errorf("%q came as %q, %v", given.Account, back.Account, err)
	}
}

// refuses is a type that cannot be JSON, and whose error has what is in it.
type refuses struct{}

func (refuses) MarshalJSON() ([]byte, error) { return nil, errors.New("alice") }

func TestErrorsOfSending(t *testing.T) {
	t.Setenv("WORK_QUEUE_URL", address)
	f := &fake{answers: []string{"400 InvalidMessageContents"}}
	q, err := New("WORK", Own(f.config(t)))
	if err != nil {
		t.Fatal(err)
	}
	if err := q.Send(t.Context(), job{Account: "alice"}); err == nil || err.Error() != "sending to the queue: AWS answered InvalidMessageContents" {
		t.Errorf("%v", err)
	}
	if err := q.Send(t.Context(), refuses{}); err == nil || !strings.Contains(err.Error(), "sender.refuses") || strings.Contains(err.Error(), "alice") {
		t.Errorf("%v", err)
	}
	for name, tt := range map[string]struct{ from, want error }{
		"stopped":  {context.Canceled, context.Canceled},
		"too late": {context.DeadlineExceeded, context.DeadlineExceeded},
		"other":    {errors.New("alice"), nil},
	} {
		q, err := New("WORK", func(context.Context, string, string) error { return tt.from })
		if err != nil {
			t.Fatal(err)
		}
		err = q.Send(t.Context(), 1)
		if err == nil || tt.want != nil && !errors.Is(err, tt.want) || strings.Contains(err.Error(), "alice") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := New("OTHER", nil); err == nil || !strings.Contains(err.Error(), "OTHER_QUEUE_URL") {
		t.Errorf("%v", err)
	}
}
