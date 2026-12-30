package live

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
)

const took = `{"failed": [], "successful": [{"identifier": "1", "index": 0}]}`

type message struct {
	Threads []string `json:"threads"`
}

// sender sends to a server that gives the answers one after another, and the last again.
func sender(t *testing.T, answers ...func(http.ResponseWriter)) (*Sender, *[]string) {
	t.Helper()
	var (
		mu  sync.Mutex // a request can still be here when the next one comes
		got []string
	)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, r.Method+" "+r.URL.Path+" "+string(b)+" "+r.Header.Get("Authorization"))
		next := answers[min(len(got), len(answers))-1]
		mu.Unlock()
		next(w)
	}))
	t.Cleanup(server.Close)
	t.Setenv("LIVE_HOST", strings.TrimPrefix(server.URL, "https://"))
	t.Setenv("LIVE_CHANNELS", "/demo-dev-live")
	t.Setenv("AWS_REGION", "ap-southeast-2")
	s, err := NewSender(aws.Config{Region: "us-east-1", HTTPClient: server.Client(), Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: "KEY", SecretAccessKey: "SECRET", SessionToken: "SESSION"}, nil
	})}, "LIVE")
	if err != nil {
		t.Fatal(err)
	}
	return s, &got
}

func answer(status int, body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func TestAMessageIsSent(t *testing.T) {
	s, got := sender(t, answer(200, took))
	if err := s.Send(t.Context(), "changes", []string{"alice", "Inbox-2"}, message{[]string{"t1"}}); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 1 {
		t.Fatalf("AWS got %v", *got)
	}
	for _, want := range []string{"POST /event ", `{"channel":"/demo-dev-live/changes/alice/Inbox-2","events":["{\"threads\":[\"t1\"]}"]}`, "Credential=KEY/", "/ap-southeast-2/appsync/aws4_request", "host"} {
		if !strings.Contains((*got)[0], want) {
			t.Errorf("AWS got %s, want %s", (*got)[0], want)
		}
	}
}

func TestWhatIsTriedAgain(t *testing.T) {
	broken := func(http.ResponseWriter) { panic(http.ErrAbortHandler) }
	oops := answer(500, `{"errors": [{"errorType": "InternalFailure", "message": "alice"}]}`)
	for _, c := range []struct {
		name    string
		answers []func(http.ResponseWriter)
		sent    int
		good    bool
	}{
		{"an error of AWS's", []func(http.ResponseWriter){oops, answer(200, took)}, 2, true},
		{"too many requests, and no answer", []func(http.ResponseWriter){answer(429, ""), broken, answer(200, took)}, 3, true},
		{"three errors", []func(http.ResponseWriter){oops}, 3, false},
		{"not allowed", []func(http.ResponseWriter){answer(403, "alice")}, 1, false},
		{"a redirect", []func(http.ResponseWriter){answer(302, "alice")}, 1, false},
		{"not taken", []func(http.ResponseWriter){answer(200, `{"failed": [{"message": "alice"}], "successful": []}`)}, 1, false},
		{"both", []func(http.ResponseWriter){answer(200, `{"failed": [{"message": "alice"}], "successful": [{}]}`)}, 1, false},
		{"neither", []func(http.ResponseWriter){answer(200, `{"failed": [], "successful": []}`)}, 1, false},
		{"something else", []func(http.ResponseWriter){answer(200, `alice`)}, 1, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, got := sender(t, c.answers...)
			err := s.Send(t.Context(), "changes", []string{"alice"}, message{})
			if len(*got) != c.sent || (err == nil) != c.good {
				t.Errorf("sent %d times: %v", len(*got), err)
			}
			if err != nil && (strings.Contains(err.Error(), "alice") || !strings.Contains(err.Error(), `"changes"`)) {
				t.Errorf("the error is %v", err)
			}
		})
	}
}

func TestSendingStopsInTime(t *testing.T) {
	stop := make(chan struct{})
	slow := func(http.ResponseWriter) { <-stop }
	s, _ := sender(t, slow)
	defer close(stop)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := s.Send(ctx, "changes", []string{"alice"}, message{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("the error is %v", err)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("it took %s", took)
	}
	start = time.Now()
	if err := s.Send(t.Context(), "changes", []string{"alice"}, message{}); err == nil || time.Since(start) > sendTime+time.Second {
		t.Errorf("it took %s: %v", time.Since(start), err)
	}
}

func TestAValueThatIsNotSent(t *testing.T) {
	s, got := sender(t, answer(200, took))
	for _, v := range []string{"", "*", "al/ice", "al ice", "alice\n", "al_ice", "ālice", strings.Repeat("a", 51)} {
		if err := s.Send(t.Context(), "changes", []string{v}, message{}); err == nil || v != "" && strings.Contains(err.Error(), v) {
			t.Errorf("%q: %v", v, err)
		}
	}
	if err := s.Send(t.Context(), "changes", []string{"alice"}, func() {}); err == nil {
		t.Error("a message that is no JSON is sent")
	}
	if len(*got) != 0 {
		t.Errorf("AWS got %v", *got)
	}
}

func TestASenderNeedsItsConnection(t *testing.T) {
	cfg := aws.Config{Credentials: aws.AnonymousCredentials{}}
	set := func(host, channels, region string) {
		t.Setenv("LIVE_HOST", host)
		t.Setenv("LIVE_CHANNELS", channels)
		t.Setenv("AWS_REGION", region)
	}
	set("h", "/c", "r")
	if _, err := NewSender(cfg, "LIVE"); err != nil {
		t.Error(err)
	}
	if _, err := NewSender(aws.Config{}, "LIVE"); err == nil {
		t.Error("it needs no credentials")
	}
	for _, v := range [][3]string{{"", "/c", "r"}, {"h", "", "r"}, {"h", "/c", ""}} {
		set(v[0], v[1], v[2])
		if _, err := NewSender(cfg, "LIVE"); err == nil {
			t.Errorf("it starts with %q", v)
		}
	}
}
