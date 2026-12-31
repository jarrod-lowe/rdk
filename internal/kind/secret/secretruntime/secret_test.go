package secret

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

// fakeAWS is Secrets Manager with one secret. Like the function's role, it refuses a read that
// names no label.
type fakeAWS struct {
	mu                sync.Mutex
	current, previous string // the values; the version's id is the value reversed
	fail              string // an error's code, or "none" for no answer
	message           string
	status            int
	asked             []string
	onCurrent         func() // after a read of the current value
}

func (f *fakeAWS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var in struct{ SecretId, VersionStage, VersionId string }
	b, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(b, &in)
	f.asked = append(f.asked, in.VersionStage)
	refuse := func(status int, code, message string) {
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		w.Header().Set("X-Amzn-Requestid", "req-1")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"__type": code, "message": message})
	}
	if f.fail == "none" {
		panic(http.ErrAbortHandler)
	}
	if f.fail != "" {
		refuse(f.status, f.fail, f.message)
		return
	}
	text := map[string]string{Current: f.current, Previous: f.previous}[in.VersionStage]
	switch {
	case in.VersionStage == "" || in.SecretId != "arn:key":
		refuse(400, "AccessDeniedException", "no")
	case text == "":
		refuse(400, "ResourceNotFoundException", "Secrets Manager can't find the specified secret value for staging label: "+in.VersionStage)
	default:
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		id := []byte(text)
		slices.Reverse(id)
		_ = json.NewEncoder(w).Encode(map[string]string{"SecretString": text, "VersionId": string(id)})
	}
	if in.VersionStage == Current && f.onCurrent != nil {
		f.onCurrent()
	}
}

// change changes what it answers, though an earlier question may still be with it.
func (f *fakeAWS) change(how func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	how()
}

func (f *fakeAWS) reads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := len(f.asked)
	f.asked = nil
	return n
}

// source is a Source of a fake's secret, with a clock to move. log is what it logs.
func source(t *testing.T, f *fakeAWS) (s *Source, clock *time.Time, log *bytes.Buffer) {
	t.Helper()
	server := httptest.NewServer(f)
	server.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, slog.LevelError)
	t.Cleanup(server.Close)
	for k, v := range map[string]string{"AWS_REGION": "ap-southeast-2", "AWS_ACCESS_KEY_ID": "a", "AWS_SECRET_ACCESS_KEY": "b", "AWS_SESSION_TOKEN": "c", "KEY_SECRET_ARN": "arn:key"} {
		t.Setenv(k, v)
	}
	log = &bytes.Buffer{}
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(log, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	s = New("key", "KEY_SECRET_ARN", func() (Read, error) {
		return own(func(o *secretsmanager.Options) {
			o.BaseEndpoint = &server.URL
			o.Retryer = retry.AddWithMaxAttempts(retry.NewStandard(), 1)
		})
	})
	at := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return at }
	return s, &at, log
}

// holds checks what the function has. No old value is "".
func holds(t *testing.T, s *Source, current, previous string) {
	t.Helper()
	v, err := s.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	old := ""
	if v.Previous != nil {
		old = v.Previous.Reveal()
	}
	if v.Current.Reveal() != current || old != previous {
		t.Errorf("the function has %q and %q, want %q and %q", v.Current.Reveal(), old, current, previous)
	}
}

func TestAValueIsKeptForFiveMinutes(t *testing.T) {
	f := &fakeAWS{current: "one"}
	s, clock, log := source(t, f)
	holds(t, s, "one", "")
	if n := f.reads(); n != 2 {
		t.Errorf("%d reads for the first time, want one for each label", n)
	}
	f.change(func() { f.current, f.previous = "two", "one" })
	*clock = clock.Add(5*time.Minute - time.Second)
	holds(t, s, "one", "")
	if n := f.reads(); n != 0 {
		t.Errorf("%d reads within five minutes", n)
	}
	*clock = clock.Add(time.Second)
	holds(t, s, "two", "one")
	f.change(func() { f.previous = "" })
	*clock = clock.Add(5 * time.Minute)
	holds(t, s, "two", "")
	// A clock that goes back is no reason to keep a value for longer.
	f.reads()
	*clock = clock.Add(-time.Hour)
	holds(t, s, "two", "")
	if n := f.reads(); n != 2 {
		t.Errorf("%d reads after the clock went back, want 2", n)
	}
	if log.Len() > 0 {
		t.Errorf("in the log: %s", log)
	}
}

func TestNoValueYet(t *testing.T) {
	f := &fakeAWS{}
	s, _, _ := source(t, f)
	for range 2 { // it is not remembered
		if _, err := s.Get(t.Context()); !errors.Is(err, ErrNotSet) || !strings.Contains(err.Error(), "key") || !strings.Contains(err.Error(), "secret.sh") {
			t.Errorf("without a value: %v", err)
		}
	}
	f.change(func() { f.current = "one" })
	holds(t, s, "one", "")
}

// If the secret is replaced between the two reads, the function has both values and not the old
// one twice.
func TestAReplacementWhileItIsRead(t *testing.T) {
	f := &fakeAWS{current: "one"}
	s, _, _ := source(t, f)
	f.onCurrent = func() { f.current, f.previous, f.onCurrent = "two", "one", nil }
	holds(t, s, "two", "one")

	f = &fakeAWS{current: "one"}
	s, _, _ = source(t, f)
	f.change(func() { f.onCurrent = func() { f.current, f.previous = f.current+"x", f.current } })
	if _, err := s.Get(t.Context()); err == nil || !strings.Contains(err.Error(), "again and again") {
		t.Errorf("replaced without an end: %v", err)
	}
}

func TestWhenAWSDoesNotAnswer(t *testing.T) {
	for name, f := range map[string]*fakeAWS{
		"no answer": {fail: "none"},
		"an error":  {fail: "InternalServiceError", status: 500, message: "quoted-text"},
		"busy":      {fail: "ThrottlingException", status: 400, message: "quoted-text"},
	} {
		t.Run(name, func(t *testing.T) {
			fail := f.fail
			f.fail, f.current, f.previous = "", madeUp, "old-"+madeUp
			s, clock, log := source(t, f)
			holds(t, s, madeUp, "old-"+madeUp)
			start := *clock
			f.change(func() { f.fail = fail })
			f.reads()

			*clock = start.Add(5 * time.Minute)
			holds(t, s, madeUp, "old-"+madeUp)
			if n := f.reads(); n != 1 {
				t.Errorf("%d reads, want 1", n)
			}
			if !strings.Contains(log.String(), `"level":"WARN"`) || !strings.Contains(log.String(), `"secret":"key"`) || !strings.Contains(log.String(), `"read_minutes_ago":5`) {
				t.Errorf("the log has %s", log)
			}
			*clock = clock.Add(29 * time.Second)
			holds(t, s, madeUp, "old-"+madeUp)
			if n := f.reads(); n != 0 {
				t.Errorf("%d reads within 30 seconds of the last try", n)
			}
			*clock = start.Add(time.Hour - 10*time.Second)
			holds(t, s, madeUp, "old-"+madeUp)

			*clock = start.Add(time.Hour)
			if _, err := s.Get(t.Context()); err == nil || strings.Contains(err.Error(), madeUp) || strings.Contains(err.Error(), "quoted-text") {
				t.Errorf("after an hour: %v", err)
			}
			if strings.Contains(log.String(), madeUp) || strings.Contains(log.String(), "quoted-text") {
				t.Errorf("the log has %s", log)
			}
			f.change(func() { f.fail = "" })
			holds(t, s, madeUp, "old-"+madeUp)
		})
	}
}

// These are answers, so the function has no value at once, also when it had one before.
func TestWhenAWSRefuses(t *testing.T) {
	for _, tt := range []struct{ code, message, want string }{
		{"AccessDeniedException", "User: arn:aws:sts::1:x is not authorized", "role does not allow"},
		{"ResourceNotFoundException", "Secrets Manager can't find the specified secret.", "not there"},
		{"InvalidRequestException", "You can't perform this operation on the secret because it was marked for deletion.", "being deleted"},
		{"DecryptionFailure", "x", "DecryptionFailure, status 400, request req-1"},
	} {
		f := &fakeAWS{current: "one"}
		s, clock, _ := source(t, f)
		holds(t, s, "one", "")
		*clock = clock.Add(5 * time.Minute)
		f.change(func() { f.fail, f.status, f.message = tt.code, 400, tt.message })
		v, err := s.Get(t.Context())
		if err == nil || errors.Is(err, ErrNotSet) || !strings.Contains(err.Error(), tt.want) || strings.Contains(err.Error(), tt.message) && tt.message != "x" || v.Current.Reveal() != "" {
			t.Errorf("%s: %v", tt.code, err)
		}
		if _, err := s.Get(t.Context()); err == nil {
			t.Errorf("%s: the second time it is no error", tt.code)
		}
	}
}

func TestOneThatGivesUp(t *testing.T) {
	f := &fakeAWS{current: "one"}
	s, clock, log := source(t, f)
	holds(t, s, "one", "")
	*clock = clock.Add(5 * time.Minute)
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Get(ended); !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
	if log.Len() > 0 {
		t.Errorf("in the log: %s", log)
	}
	holds(t, s, "one", "") // and the value is still there

	s.turn <- struct{}{} // someone else asks AWS now
	if _, err := s.Get(ended); !errors.Is(err, context.Canceled) {
		t.Errorf("while another waits for AWS: %v", err)
	}
}

func TestManyAtOnceAskOnce(t *testing.T) {
	f := &fakeAWS{current: "one", previous: "old"}
	s, _, _ := source(t, f)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if v, err := s.Get(t.Context()); err != nil || v.Current.Reveal() != "one" {
				t.Errorf("%v", err)
			}
		})
	}
	wg.Wait()
	if n := f.reads(); n != 2 {
		t.Errorf("%d reads, want 2", n)
	}
}

func TestWhatTheFunctionNeeds(t *testing.T) {
	s, _, _ := source(t, &fakeAWS{current: "one"})
	t.Setenv("KEY_SECRET_ARN", "")
	if _, err := s.Get(t.Context()); err == nil || !strings.Contains(err.Error(), "KEY_SECRET_ARN is not set") {
		t.Errorf("without the ARN: %v", err)
	}
	t.Setenv("AWS_REGION", "")
	if _, err := New("key", "KEY_SECRET_ARN", Own).Get(t.Context()); err == nil || !strings.Contains(err.Error(), "AWS_REGION is not set") {
		t.Errorf("without a Region: %v", err)
	}
}
