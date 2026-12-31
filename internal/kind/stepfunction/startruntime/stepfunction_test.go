package stepfunction

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
)

const arn = "arn:aws:states:ap-southeast-2:123456789012:stateMachine:shop-dev-close-account"

// fake is AWS: it keeps what it was sent, and gives these answers one after another, the last one for ever.
type fake struct {
	answers []string // "400 InvalidToken", or 200 and a body
	sent    []map[string]any
	calls   []string
}

func (f *fake) config(t *testing.T) aws.Config {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var in map[string]any
		_ = json.Unmarshal(b, &in)
		f.sent, f.calls = append(f.sent, in), append(f.calls, strings.TrimPrefix(r.Header.Get("X-Amz-Target"), "AWSStepFunctions."))
		answer := f.answers[min(len(f.sent), len(f.answers))-1]
		if code, ok := strings.CutPrefix(answer, "400 "); ok {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"__type":"`+code+`","message":"secret-token and alice"}`)
			return
		}
		if answer == "500" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(server.Close)
	return aws.Config{Region: "ap-southeast-2", BaseEndpoint: &server.URL, HTTPClient: http.DefaultClient,
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "a", SecretAccessKey: "b"}, nil
		})}
}

func TestStarting(t *testing.T) {
	f := &fake{answers: []string{"500", "400 ExecutionAlreadyExists"}}
	t.Setenv("CLOSE_ACCOUNT_STATE_MACHINE_ARN", arn)
	s, err := NewStarter(f.config(t), "CLOSE_ACCOUNT")
	if err != nil {
		t.Fatal(err)
	}
	// The first try did start it, although AWS's reply said nothing.
	name, err := s.Start(t.Context(), map[string]string{"job": "j1"})
	if err != nil || len(name) < 20 || len(f.sent) != 2 || f.sent[0]["name"] != name || f.sent[1]["name"] != name || f.sent[0]["input"] != `{"job":"j1"}` || f.sent[0]["stateMachineArn"] != arn {
		t.Errorf("%q, %v, %v", name, err, f.sent)
	}
	if err := s.StartOnce(t.Context(), "account-1", 1); !errors.Is(err, ErrAlreadyStarted) || f.sent[2]["name"] != "account-1" {
		t.Errorf("%v, %v", err, f.sent)
	}
	f.answers = []string{"400 InvalidName"}
	if err := s.StartOnce(t.Context(), "a b", 1); err == nil || err.Error() != "starting the job: AWS answered InvalidName" {
		t.Errorf("%v", err)
	}
	if _, err := s.Start(t.Context(), func() {}); err == nil {
		t.Error("a function is JSON")
	}
	if _, err := NewStarter(aws.Config{}, "OTHER"); err == nil || !strings.Contains(err.Error(), "OTHER_STATE_MACHINE_ARN") {
		t.Errorf("%v", err)
	}
}

func TestRunning(t *testing.T) {
	const about = `"executionArn":"a","startDate":1,"stopDate":2,`
	f := &fake{answers: []string{
		"{" + about + `"status":"SUCCEEDED","output":"{\"n\":3}"}`,
		"{" + about + `"status":"FAILED","error":"NotErased","cause":"alice"}`,
		"{" + about + `"status":"SUCCEEDED","output":"\"alice\""}`,
	}}
	t.Setenv("QUICK_STATE_MACHINE_ARN", arn)
	cfg := f.config(t)
	// AWS has this call at another host, sync-..., which a local server has no name for.
	cfg.HTTPClient = dropPrefix{}
	s, err := NewStarter(cfg, "QUICK")
	if err != nil {
		t.Fatal(err)
	}
	var out struct{ N int }
	if err := s.Run(t.Context(), 1, &out); err != nil || out.N != 3 || f.calls[0] != "StartSyncExecution" {
		t.Errorf("%v, %v, %v", err, out, f.calls)
	}
	if err := s.Run(t.Context(), 1, &out); err == nil || !strings.Contains(err.Error(), "NotErased") || strings.Contains(err.Error(), "alice") {
		t.Errorf("%v", err)
	}
	if err := s.Run(t.Context(), 1, &out); err == nil || strings.Contains(err.Error(), "alice") {
		t.Errorf("%v", err)
	}
}

func TestAnswering(t *testing.T) {
	f := &fake{answers: []string{"{}"}}
	a := NewAnswers(f.config(t))
	if err := errors.Join(a.Answer(t.Context(), "tok", map[string]bool{"yes": true}), a.Fail(t.Context(), "tok", "Refused", "said no"), a.StillWorking(t.Context(), "tok")); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.calls, " "); got != "SendTaskSuccess SendTaskFailure SendTaskHeartbeat" || f.sent[0]["output"] != `{"yes":true}` || f.sent[0]["taskToken"] != "tok" ||
		f.sent[1]["error"] != "Refused" || f.sent[1]["cause"] != "said no" || f.sent[2]["taskToken"] != "tok" {
		t.Errorf("%s: %v", got, f.sent)
	}
	for _, code := range []string{"TaskTimedOut", "TaskDoesNotExist", "InvalidToken"} {
		f.answers = []string{"400 " + code}
		if err := a.Answer(t.Context(), "tok", 1); !errors.Is(err, ErrNotWaiting) {
			t.Errorf("%s: %v", code, err)
		}
	}
	f.answers = []string{"400 AccessDeniedException"}
	if err := a.StillWorking(t.Context(), "tok"); err == nil || err.Error() != "the sign that work goes on: AWS answered AccessDeniedException" {
		t.Errorf("%v", err)
	}
}

type dropPrefix struct{}

func (dropPrefix) Do(r *http.Request) (*http.Response, error) {
	r.URL.Host = strings.TrimPrefix(r.URL.Host, "sync-")
	return http.DefaultClient.Do(r) //nolint:gosec // the test's own server
}
