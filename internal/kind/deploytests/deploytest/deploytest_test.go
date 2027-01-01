package deploytest

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
)

// fakeT is a test that can fail without this one failing.
type fakeT struct {
	testing.TB
	ctx             context.Context
	failed, skipped string
	logged          []string
}

func (f *fakeT) Helper()                  {}
func (f *fakeT) Context() context.Context { return f.ctx }
func (f *fakeT) Logf(format string, args ...any) {
	f.logged = append(f.logged, fmt.Sprintf(format, args...))
}
func (f *fakeT) Fatalf(format string, args ...any) {
	f.failed = fmt.Sprintf(format, args...)
	runtime.Goexit()
}
func (f *fakeT) Errorf(format string, args ...any) {
	f.failed += fmt.Sprintf(format, args...)
}
func (f *fakeT) Skip(args ...any) {
	f.skipped = fmt.Sprint(args...)
	runtime.Goexit()
}

// run is what a test comes to.
func run(t *testing.T, test func(t testing.TB)) *fakeT {
	t.Helper()
	f := &fakeT{TB: t, ctx: t.Context()}
	var done sync.WaitGroup
	done.Go(func() { test(f) })
	done.Wait()
	return f
}

// deployed sets what deploy-tests.sh does, for an API that answers with the handler.
func deployed(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	for name, v := range map[string]string{
		"RDK_DEPLOY_TESTS": "1", "RDK_ENVIRONMENT": "try", "RDK_ENVIRONMENT_TYPE": "dev", "RDK_API_CORE_URL": server.URL + "/",
	} {
		t.Setenv(name, v)
	}
	before := loadConfig
	t.Cleanup(func() { loadConfig = before })
	loadConfig = func() (aws.Config, error) {
		return aws.Config{Region: "ap-southeast-2", Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{AccessKeyID: "AKID", SecretAccessKey: "secret", SessionToken: "session"}, nil
		})}, nil
	}
}

// clock makes the time pass only when something waits, and returns how much has.
func clock(t *testing.T) *time.Duration {
	t.Helper()
	before := patience
	t.Cleanup(func() { patience = before })
	passed := new(time.Duration)
	patience = &waiter{limit: before.limit, now: func() time.Time { return time.Unix(1, 0).Add(*passed) },
		sleep: func(_ context.Context, d time.Duration) error { *passed += d; return nil }}
	return passed
}

func core(t testing.TB) Client { return NewClient(t, "RDK_API_CORE_URL") }

func answer(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

var get = Request{Call: "getLabel", Method: "GET", Path: "/labels/{id}", Variables: map[string]string{"id": "a/b c"}}

func TestSkippedOutsideADeployment(t *testing.T) {
	t.Setenv("RDK_DEPLOY_TESTS", "")
	for name, use := range map[string]func(testing.TB){
		"a call": func(t testing.TB) { core(t) }, "the name": func(t testing.TB) { Environment(t) }, "the type": func(t testing.TB) { EnvironmentType(t) },
	} {
		if got := run(t, use); !strings.Contains(got.skipped, "deploy-tests.sh") {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestTheEnvironment(t *testing.T) {
	deployed(t, answer(200, ""))
	if Environment(t) != "try" || EnvironmentType(t) != Dev {
		t.Errorf("environment %s, type %s", Environment(t), EnvironmentType(t))
	}
	t.Setenv("RDK_ENVIRONMENT_TYPE", "production")
	if got := run(t, func(t testing.TB) { EnvironmentType(t) }); !strings.Contains(got.failed, "no type of environment") {
		t.Errorf("a type that there is not: %+v", got)
	}
	// Never skipped: the pipeline would then pass without a test.
	for _, name := range []string{"RDK_API_CORE_URL", "RDK_ENVIRONMENT", "RDK_ENVIRONMENT_TYPE"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("RDK_ENVIRONMENT_TYPE", "dev")
			t.Setenv(name, "")
			got := run(t, func(t testing.TB) { core(t); Environment(t); EnvironmentType(t) })
			if !strings.Contains(got.failed, name+" is not set") || got.skipped != "" {
				t.Errorf("%+v", got)
			}
		})
	}
}

func TestWhatIsSent(t *testing.T) {
	var got *http.Request
	var body string
	deployed(t, func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got, body = r, string(b)
	})
	core(t).Send(get)
	if got.RequestURI != "/labels/a%2Fb%20c" || got.Header.Get("Content-Type") != "" {
		t.Errorf("sent %s, headers %v", got.RequestURI, got.Header)
	}
	if auth := got.Header.Get("Authorization"); !strings.Contains(auth, "Credential=AKID/") || !strings.Contains(auth, "/ap-southeast-2/execute-api/aws4_request") {
		t.Errorf("Authorization = %q", auth)
	}
	if got.Header.Get("X-Amz-Security-Token") != "session" {
		t.Error("the session of a role's credentials is not there")
	}

	post := Request{Call: "put", Method: "POST", Path: "/files/{path+}", Variables: map[string]string{"path": "a b/c"},
		Query: url.Values{"q": {"x y", "+"}}, Header: http.Header{"X-One": {"1", "2"}}, Body: map[string]int{"n": 1}, ContentType: "application/json"}
	core(t).Unsigned().Send(post)
	if got.RequestURI != "/files/a%20b/c?q=x%20y&q=%2B" || body != `{"n":1}` || got.Header.Get("Content-Type") != "application/json" ||
		len(got.Header.Values("X-One")) != 2 || got.Header.Get("Authorization") != "" {
		t.Errorf("sent %s, body %s, headers %v", got.RequestURI, body, got.Header)
	}
	post.Body, post.Header = []byte("raw"), http.Header{"Content-Type": {"text/plain"}}
	core(t).Send(post)
	if body != "raw" || got.Header.Get("Content-Type") != "text/plain" {
		t.Errorf("body %q, headers %v", body, got.Header)
	}

	empty := get
	empty.Variables = nil
	if f := run(t, func(t testing.TB) { core(t).Send(empty) }); !strings.Contains(f.failed, "no value for {id}") {
		t.Errorf("without a value: %+v", f)
	}
}

func TestARedirectIsAnAnswer(t *testing.T) {
	deployed(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/elsewhere", http.StatusFound) })
	if got := core(t).Send(get); got.Status != http.StatusFound {
		t.Errorf("status %d", got.Status)
	}
}

const forbidden = `{"message":"Forbidden"}`

func TestOnlyAWSsOwnRefusalIsRetried(t *testing.T) {
	passed := clock(t)
	sent := 0
	reply := http.HandlerFunc(nil)
	deployed(t, func(w http.ResponseWriter, r *http.Request) { sent++; reply(w, r) })

	reply = func(w http.ResponseWriter, r *http.Request) {
		if sent < 4 {
			answer(403, forbidden)(w, r)
		}
	}
	if got := run(t, func(t testing.TB) { core(t).Send(get).Answered() }); got.failed != "" || sent != 4 || len(got.logged) != 1 {
		t.Errorf("sent %d times: %+v", sent, got)
	}

	for name, body := range map[string]string{"in other words": `{"message":"forbidden"}`, "with more": `{"message":"Forbidden","code":1}`, "as text": "Forbidden"} {
		sent, reply = 0, answer(403, body)
		core(t).Send(get).Answered() // the function's own refusal is an answer
		if sent != 1 {
			t.Errorf("the function's own 403, %s, was asked for %d times", name, sent)
		}
	}
	sent, reply = 0, answer(403, forbidden)
	core(t).Unsigned().Send(get).Refused()
	core(t).WithoutRetry().Send(get).Refused()
	if sent != 2 {
		t.Errorf("two requests that should be refused were sent %d times", sent)
	}

	// All tests together wait for two minutes, and no more.
	sent = 0
	for range 3 {
		got := run(t, func(t testing.TB) { core(t).Send(get).Answered() })
		if !strings.Contains(got.failed, "may not make the call") {
			t.Errorf("a role that may not: %+v", got)
		}
	}
	if *passed != 2*time.Minute || sent > 45 {
		t.Errorf("waited %s, sent %d requests", *passed, sent)
	}
}

func TestAnsweredAndRefused(t *testing.T) {
	clock(t)
	for name, c := range map[string]struct {
		status            int
		body              string
		answered, refused bool
	}{
		"an answer":                    {200, "{}", true, false},
		"no such thing":                {404, `{"title":"no"}`, true, false},
		"a bad request":                {400, "", true, false},
		"a call that is not written":   {501, "", true, false},
		"a function's own refusal":     {403, `{"title":"no"}`, true, false},
		"a function that failed":       {500, `{"message":"Internal Server Error"}`, false, false},
		"a function that was too slow": {503, `{"message":"Service Unavailable"}`, false, false},
		"no such call":                 {404, `{"message":"Not Found"}`, false, false},
		"too many":                     {429, `{"message":"Too Many Requests"}`, false, false},
		"AWS's refusal":                {403, forbidden, false, true},
	} {
		deployed(t, answer(c.status, c.body))
		if got := run(t, func(t testing.TB) { core(t).Send(get).Answered() }); (got.failed == "") != c.answered {
			t.Errorf("%s: Answered: %q", name, got.failed)
		}
		if got := run(t, func(t testing.TB) { core(t).WithoutRetry().Send(get).Refused() }); (got.failed == "") != c.refused {
			t.Errorf("%s: Refused: %q", name, got.failed)
		}
	}
	// An answer to HEAD has no body to tell AWS's refusal by.
	deployed(t, answer(403, ""))
	head := get
	head.Method = "HEAD"
	core(t).Unsigned().Send(head).Refused()
}

// Anyone may make an open call, so no client signs it, and a refusal of AWS's is asked again: the
// deployment that opened the call may not count yet.
func TestAnOpenCall(t *testing.T) {
	passed := clock(t)
	sent, signed, refusal := 0, false, answer(403, forbidden)
	deployed(t, func(w http.ResponseWriter, r *http.Request) {
		sent++
		signed = signed || r.Header.Get("Authorization") != ""
		if sent < 3 {
			refusal(w, r)
		}
	})
	open := get
	open.Open = true
	clients := map[string]func(testing.TB) Client{"ordinary": core, "unsigned": func(t testing.TB) Client { return core(t).Unsigned() }}
	for name, client := range clients {
		for status, body := range map[int]string{403: forbidden, 401: `{"message":"Unauthorized"}`} {
			sent, refusal = 0, answer(status, body)
			if got := run(t, func(t testing.TB) { client(t).Send(open).Answered() }); got.failed != "" || sent != 3 || signed {
				t.Errorf("%s, %d: sent %d times, signed %t: %+v", name, status, sent, signed, got)
			}
		}
	}
	*passed = 0
	deployed(t, answer(403, forbidden))
	if got := run(t, func(t testing.TB) { core(t).Unsigned().Send(open).Answered() }); !strings.Contains(got.failed, "anyone may make") {
		t.Errorf("a call that is still closed: %+v", got)
	}
	deployed(t, answer(429, `{"message":"Too Many Requests"}`))
	if got := run(t, func(t testing.TB) { core(t).Unsigned().Send(open).Answered() }); !strings.Contains(got.failed, "limit of its own") {
		t.Errorf("too many: %+v", got)
	}
}

func TestTheBodyIsNotInTheLog(t *testing.T) {
	deployed(t, answer(500, "a secret"))
	got := run(t, func(t testing.TB) { core(t).Send(get).Answered() })
	if got.failed == "" || strings.Contains(got.failed, "secret") {
		t.Errorf("failed with %q", got.failed)
	}
}

func TestJSON(t *testing.T) {
	deployed(t, answer(200, `{"n":1}`))
	var into struct{ N int }
	if core(t).Send(get).JSON(&into); into.N != 1 {
		t.Errorf("read %+v", into)
	}
	if got := run(t, func(t testing.TB) { core(t).Send(get).JSON(&[]int{}) }); !strings.Contains(got.failed, "cannot be read as JSON") {
		t.Errorf("%+v", got)
	}
}

func TestTheRegionIsTheAPIs(t *testing.T) {
	for host, want := range map[string]string{
		"abc.execute-api.ap-southeast-6.amazonaws.com": "ap-southeast-6", "abc.execute-api.cn-north-1.amazonaws.com.cn": "cn-north-1",
		"127.0.0.1": "", "api.example.com": "", "a.b.c.example.com": "",
	} {
		if got := regionOf(host); got != want {
			t.Errorf("%s: %q, want %q", host, got, want)
		}
	}
}

// transport answers in place of the network.
type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func through(t *testing.T, f transport) {
	t.Helper()
	before := client.Transport
	t.Cleanup(func() { client.Transport = before })
	client.Transport = f
}

// What API Gateway's edges and DNS do while a name is new.
var (
	noSuchName = &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: "api.example.com", IsNotFound: true}}
	othersCert = &tls.CertificateVerificationError{Err: x509.HostnameError{Host: "api.example.com", Certificate: &x509.Certificate{DNSNames: []string{"*.execute-api.ap-southeast-2.amazonaws.com"}}}}
)

// A request that never got to the API is sent again, whoever sends it and whatever it is.
func TestANameThatIsNotReady(t *testing.T) {
	open, post := get, get
	open.Open = true
	post.Method, post.Body = "POST", []byte("all of it")
	for name, send := range map[string]func(testing.TB){
		"signed":        func(t testing.TB) { core(t).Send(post).Answered() },
		"unsigned":      func(t testing.TB) { core(t).Unsigned().Send(post) },
		"open":          func(t testing.TB) { core(t).Send(open).Answered() },
		"without retry": func(t testing.TB) { core(t).WithoutRetry().Send(post) },
		"the document":  func(t testing.TB) { _, _, _ = core(t).document(t.Context()) },
	} {
		for why, err := range map[string]error{"no record": noSuchName, "another's certificate": othersCert} {
			t.Run(name+", "+why, func(t *testing.T) {
				passed := clock(t)
				got := ""
				deployed(t, func(_ http.ResponseWriter, r *http.Request) {
					b, _ := io.ReadAll(r.Body)
					got += r.Method + string(b)
				})
				tries, ready := 0, 5 // more than document asks on its own account
				through(t, func(r *http.Request) (*http.Response, error) {
					if tries++; tries < ready {
						return nil, err
					}
					return http.DefaultTransport.RoundTrip(r)
				})
				f := run(t, send)
				want := "POSTall of it"
				if name == "open" || name == "the document" {
					want = "GET"
				}
				if f.failed != "" || got != want || tries != 5 || len(f.logged) != 1 || !strings.Contains(f.logged[0], "not ready") {
					t.Errorf("%d tries, the API got %q: %+v", tries, got, f)
				}

				// It never is: the tests share the two minutes.
				*passed, tries, ready, patience.since = 0, 0, 1000, time.Time{}
				f = run(t, send)
				run(t, send)
				if *passed != 2*time.Minute || tries > 50 {
					t.Errorf("waited %s, with %d tries", *passed, tries)
				}
				if name != "the document" && (!strings.Contains(f.failed, "may not be ready yet") || !strings.Contains(f.failed, err.Error())) {
					t.Errorf("%+v", f)
				}
			})
		}
	}
}

// A run on a schedule has little time, and nothing was just deployed: what goes wrong is the answer.
func TestNothingIsTriedAgainOnASchedule(t *testing.T) {
	set := func(name string) func(string) string {
		return func(asked string) string {
			if asked == name {
				return "yes"
			}
			return ""
		}
	}
	if got := patienceIn(set("RDK_DEPLOY_TESTS")); got != 2*time.Minute {
		t.Errorf("after a deployment: %s", got)
	}
	passed := clock(t)
	patience.limit = patienceIn(set("RDK_SCHEDULED_TESTS"))
	tries := 0
	deployed(t, func(w http.ResponseWriter, _ *http.Request) {
		tries++
		w.Header().Set("apigw-requestid", "id")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"message":"Forbidden"}`)
	})
	got := run(t, func(t testing.TB) { core(t).Send(get).Answered() })
	if tries != 1 || *passed != 0 || len(got.logged) != 0 || !strings.Contains(got.failed, "AWS refused the request") {
		t.Errorf("refused: %d tries in %s: %+v", tries, *passed, got)
	}
	tries = 0
	through(t, func(*http.Request) (*http.Response, error) { tries++; return nil, noSuchName })
	got = run(t, func(t testing.TB) { core(t).Send(get) })
	if tries != 1 || *passed != 0 || len(got.logged) != 0 || !strings.Contains(got.failed, "no such host") || strings.Contains(got.failed, "some minutes") {
		t.Errorf("no such name: %d tries in %s: %+v", tries, *passed, got)
	}
}

// The API could have got any other request that fails, and done what it asks.
func TestARequestThatMayHaveArrivedIsNotSentAgain(t *testing.T) {
	clock(t)
	deployed(t, answer(200, ""))
	for name, err := range map[string]error{
		"cut off":             io.ErrUnexpectedEOF,
		"too slow":            context.DeadlineExceeded,
		"no connection":       &net.OpError{Op: "dial", Err: errors.New("connection refused")},
		"DNS that is down":    &net.DNSError{Err: "server misbehaving", IsTemporary: true},
		"nobody's signature":  &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}},
		"an old certificate":  &tls.CertificateVerificationError{Err: x509.CertificateInvalidError{Reason: x509.Expired}},
		"a broken connection": &net.OpError{Op: "read", Err: errors.New("connection reset by peer")},
	} {
		tries := 0
		through(t, func(*http.Request) (*http.Response, error) { tries++; return nil, err })
		got := run(t, func(t testing.TB) { core(t).Send(get) })
		if tries != 1 || !strings.Contains(got.failed, "no answer") || strings.Contains(got.failed, "ready") {
			t.Errorf("%s: %d tries: %+v", name, tries, got)
		}
	}
}

// With a real server, whose certificate is for another name.
func TestACertificateForAnotherNameIsNeverTaken(t *testing.T) {
	clock(t)
	got := 0
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { got++ }))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	t.Cleanup(server.Close)
	deployed(t, answer(200, ""))
	t.Setenv("RDK_API_CORE_URL", strings.Replace(server.URL, "127.0.0.1", "localhost", 1))
	before := client.Transport
	t.Cleanup(func() { client.Transport = before })
	client.Transport = server.Client().Transport // which trusts the server's certificate
	f := run(t, func(t testing.TB) { core(t).Send(get) })
	if got != 0 || !strings.Contains(f.failed, "may not be ready yet") {
		t.Errorf("the server got %d requests: %+v", got, f)
	}
}
