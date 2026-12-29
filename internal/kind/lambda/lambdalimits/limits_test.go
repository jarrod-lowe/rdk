package lambdalimits

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

const (
	baseSecret = "base-secret-that-nobody-may-see"
	baseToken  = "base-token-that-nobody-may-see" // #nosec G101 -- made up
)

var baseCredentials = aws.Credentials{AccessKeyID: "ASIABASE", SecretAccessKey: baseSecret, SessionToken: baseToken}

// fakeSTS answers GetScopedCredentials. Each answer has a key of its own.
type fakeSTS struct {
	*httptest.Server
	mu       sync.Mutex
	policies []string
	auth     []string
	lifetime time.Duration
	// answer, if set, is what it does in place of the usual answer.
	answer func(w http.ResponseWriter, r *http.Request)
}

func newFakeSTS(t *testing.T) *fakeSTS {
	t.Helper()
	f := &fakeSTS{lifetime: time.Hour}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("Action") != "GetScopedCredentials" || r.FormValue("DurationSeconds") != "" {
			t.Errorf("STS was asked for %s, for %q seconds", r.FormValue("Action"), r.FormValue("DurationSeconds"))
		}
		f.mu.Lock()
		f.policies = append(f.policies, r.FormValue("Policy"))
		f.auth = append(f.auth, r.Header.Get("Authorization")+" "+r.Header.Get("X-Amz-Security-Token"))
		n, lifetime, answer := len(f.policies), f.lifetime, f.answer
		f.mu.Unlock()
		if answer != nil {
			answer(w, r)
			return
		}
		fmt.Fprintf(w, `<GetScopedCredentialsResponse><GetScopedCredentialsResult><Credentials>
<AccessKeyId>ASIALIMITED%d</AccessKeyId><SecretAccessKey>limited</SecretAccessKey><SessionToken>limited-%d</SessionToken>
<Expiration>%s</Expiration></Credentials></GetScopedCredentialsResult></GetScopedCredentialsResponse>`,
			n, n, time.Now().Add(lifetime).UTC().Format(time.RFC3339Nano))
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeSTS) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.policies)
}

func (f *fakeSTS) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

// deny is an AWS error that quotes the request, as AWS's errors can.
func deny(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusForbidden)
	fmt.Fprint(w, `<ErrorResponse><Error><Code>AccessDenied</Code><Message>`)
	_ = xml.EscapeText(w, []byte("no: "+r.FormValue("Policy")))
	fmt.Fprint(w, `</Message></Error><RequestId>req-1</RequestId></ErrorResponse>`)
}

func (f *fakeSTS) endpoint(o *sts.Options) { o.BaseEndpoint = aws.String(f.URL) }

func limiterFor[In any](t *testing.T, f *fakeSTS, limit Limit) *Limiter[In] {
	t.Helper()
	t.Setenv("AWS_REGION", "ap-southeast-2")
	l, err := newLimiter[In](limit, &baseCredentials, f.endpoint)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

type order struct {
	Customer string `json:"customer"`
	Shop     string `json:"shop"`
}

const rowsPolicy = `{"Statement": [{"Effect": "Allow", "Action": "dynamodb:Query", "Resource": "${env:ORDERS_TABLE_ARN}",
	"Condition": {"ForAllValues:StringEquals": {"dynamodb:LeadingKeys": ["${shop}#${customer}"]}}}]}`

func rows() Limit {
	return Limit{Name: "own-orders", Policy: rowsPolicy, Values: []Value{InputField("customer", "customer"), InputField("shop", "shop")}}
}

func rowsLimiter(t *testing.T, f *fakeSTS) *Limiter[order] {
	t.Helper()
	t.Setenv("ORDERS_TABLE_ARN", "arn:aws:dynamodb:ap-southeast-2:111122223333:table/orders")
	return limiterFor[order](t, f, rows())
}

func keyOf(t *testing.T, cfg aws.Config) string {
	t.Helper()
	c, err := cfg.Credentials.Retrieve(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return c.AccessKeyID
}

func TestTheConfigHasOnlyTheLimitedCredentials(t *testing.T) {
	f := newFakeSTS(t)
	l := rowsLimiter(t, f)
	cfg, err := l.Config(context.Background(), order{Customer: `a"b\`, Shop: "s1"})
	if err != nil {
		t.Fatal(err)
	}
	if got := keyOf(t, cfg); got != "ASIALIMITED1" || cfg.Region != "ap-southeast-2" || cfg.HTTPClient == nil {
		t.Errorf("key %s, region %s, client %v", got, cfg.Region, cfg.HTTPClient)
	}
	want := `{"Statement":[{"Effect":"Allow","Action":"dynamodb:Query","Resource":"arn:aws:dynamodb:ap-southeast-2:111122223333:table/orders",` +
		`"Condition":{"ForAllValues:StringEquals":{"dynamodb:LeadingKeys":["s1#a\"b\\"]}}}]}`
	if f.policies[0] != want {
		t.Errorf("the policy is\n%s\nwant\n%s", f.policies[0], want)
	}
	if !strings.Contains(f.auth[0], "Credential=ASIABASE/") || !strings.HasSuffix(f.auth[0], " "+baseToken) {
		t.Errorf("STS was not called with the function's own credentials: %s", f.auth[0])
	}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		if s := fmt.Sprintf(verb+verb+verb, cfg, l, *l); strings.Contains(s, "nobody-may-see") || strings.Contains(s, "limited-1") || strings.Contains(s, "ASIABASE") {
			t.Errorf("%s shows the function's own credentials: %s", verb, s)
		}
	}
	if b, _ := json.Marshal(l); string(b) != "{}" { //nolint:staticcheck // that there is nothing to see is the point
		t.Errorf("as JSON, a limiter is %s", b)
	}
}

func TestSTSIsRegional(t *testing.T) {
	for _, region := range []string{"us-east-1", "ap-southeast-2"} {
		t.Setenv("AWS_REGION", region)
		t.Setenv("ORDERS_TABLE_ARN", "arn")
		var host string
		l, err := newLimiter[order](rows(), &baseCredentials, func(o *sts.Options) {
			o.HTTPClient = clientFunc(func(r *http.Request) (*http.Response, error) {
				host = r.URL.Host
				return nil, errors.New("stop here")
			})
			o.RetryMaxAttempts = 1
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := l.Config(context.Background(), order{"c", "s"}); err == nil || host != "sts."+region+".amazonaws.com" {
			t.Errorf("STS is asked at %q, with %v", host, err)
		}
	}
}

type clientFunc func(*http.Request) (*http.Response, error)

func (f clientFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }

func TestARefusedCallerIsNotAnAWSFailure(t *testing.T) {
	const secret = "caller-value-7"
	f := newFakeSTS(t)
	l := rowsLimiter(t, f)

	_, err := l.Config(context.Background(), order{Customer: secret + "*", Shop: "s"})
	if !errors.Is(err, ErrRefused) {
		t.Errorf("a wildcard gives %v", err)
	}
	checkText(t, err, secret, `"own-orders"`, `"customer"`)
	if f.calls() != 0 {
		t.Error("STS was asked for a refused caller")
	}

	f.set(func() { f.answer = deny })
	_, err = l.Config(context.Background(), order{Customer: secret, Shop: "s"})
	if err == nil || errors.Is(err, ErrRefused) {
		t.Errorf("an AWS failure gives %v", err)
	}
	checkText(t, err, secret, `"own-orders"`, "AccessDenied", "req-1", "403")

	f.set(func() { f.answer = nil })
	if _, err = l.Config(context.Background(), order{Customer: secret, Shop: "s"}); err != nil {
		t.Errorf("the failure was kept: %v", err)
	}
}

// checkText checks an error's text, and that of all that it wraps, in every form.
func checkText(t *testing.T, err error, never string, want ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("no error")
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("%q does not name %s", err, w)
		}
	}
	for e := err; e != nil; e = errors.Unwrap(e) {
		if s := fmt.Sprintf("%v %+v %#v", e, e, e); strings.Contains(s, never) || strings.Contains(s, "nobody-may-see") {
			t.Errorf("an error shows what it must not: %s", s)
		}
	}
}

func TestAnUnusableAnswerFromSTS(t *testing.T) {
	const secret = "caller-value-7"
	const id, key, token, expires = "<AccessKeyId>A</AccessKeyId>", "<SecretAccessKey>S</SecretAccessKey>", "<SessionToken>T</SessionToken>", "<Expiration>2099-01-01T00:00:00Z</Expiration>"
	answer := func(parts string) string {
		return "<GetScopedCredentialsResponse><GetScopedCredentialsResult>" + parts + "</GetScopedCredentialsResult></GetScopedCredentialsResponse>"
	}
	for name, answer := range map[string]string{
		"not XML":        answer("<Credentials></" + secret + ">"), // Go's own error quotes this
		"no credentials": answer(""),
		"no key id":      answer("<Credentials>" + key + token + expires + "</Credentials>"),
		"no secret key":  answer("<Credentials>" + id + token + expires + "</Credentials>"),
		"no token":       answer("<Credentials>" + id + key + expires + "</Credentials>"),
		"no expiry":      answer("<Credentials>" + id + key + token + "</Credentials>"),
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeSTS(t)
			f.answer = func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, answer) }
			_, err := rowsLimiter(t, f).Config(context.Background(), order{Customer: secret, Shop: "s"})
			if errors.Is(err, ErrRefused) {
				t.Error("it counts as a refused caller")
			}
			checkText(t, err, secret, `"own-orders"`)
		})
	}
}

func TestCredentialsAreReusedUntilAMinuteBeforeTheyExpire(t *testing.T) {
	f := newFakeSTS(t)
	l := rowsLimiter(t, f)
	now := time.Now()
	l.limiter.now = func() time.Time { return now }
	key := func(c, s string) string {
		t.Helper()
		cfg, err := l.Config(context.Background(), order{c, s})
		if err != nil {
			t.Fatal(err)
		}
		return keyOf(t, cfg)
	}
	if a, b := key("a", "s"), key("a", "s"); a != b || f.calls() != 1 {
		t.Errorf("%s then %s, with %d calls", a, b, f.calls())
	}
	if key("s", "a") == key("a", "s") || key(`a","s`, "x") == key("a", `s","x`) {
		t.Error("different callers share credentials")
	}
	calls := f.calls()
	now = now.Add(58 * time.Minute)
	if key("a", "s"); f.calls() != calls {
		t.Error("they were renewed too early")
	}
	now = now.Add(time.Minute + time.Second)
	if key("a", "s"); f.calls() != calls+1 {
		t.Error("they were used in their last minute")
	}
}

func TestAtMost100SetsAreKept(t *testing.T) {
	f := newFakeSTS(t)
	l := rowsLimiter(t, f)
	ask := func(i int) {
		t.Helper()
		if _, err := l.Config(context.Background(), order{fmt.Sprint(i), "s"}); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 100 {
		ask(i)
	}
	ask(0) // so that 1 is the one that was used longest ago
	ask(100)
	if n := len(l.limiter.kept); n != 100 || f.calls() != 101 {
		t.Fatalf("%d sets are kept after %d calls", n, f.calls())
	}
	ask(0)
	if f.calls() != 101 {
		t.Error("a set that was in use was dropped")
	}
	ask(1)
	if f.calls() != 102 {
		t.Error("the oldest set was not dropped")
	}
}

// Several invocations can ask for the same credentials at once. Then there is one call,
// and it goes on when the one that began it is cancelled.
func TestOneCallForAllWhoAskAtOnce(t *testing.T) {
	f := newFakeSTS(t)
	arrived, release := make(chan struct{}, 10), make(chan struct{})
	usual := newFakeSTS(t)
	f.answer = func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-release
		usual.Config.Handler.ServeHTTP(w, r)
	}
	l := rowsLimiter(t, f)

	first, cancel := context.WithCancel(context.Background())
	firstErr := make(chan error)
	go func() {
		_, err := l.Config(first, order{"a", "s"})
		firstErr <- err
	}()
	<-arrived
	results := make(chan error, 20)
	for range 20 {
		go func() {
			_, err := l.Config(context.Background(), order{"a", "s"})
			results <- err
		}()
	}
	waitFor(t, func() bool {
		l.limiter.mu.Lock()
		defer l.limiter.mu.Unlock()
		for _, c := range l.limiter.pending {
			return c.waiting == 21
		}
		return false
	})
	cancel()
	if err := <-firstErr; !errors.Is(err, context.Canceled) || errors.Is(err, ErrRefused) {
		t.Errorf("the cancelled caller got %v", err)
	}
	close(release)
	for range 20 {
		if err := <-results; err != nil {
			t.Errorf("another caller got %v", err)
		}
	}
	if f.calls() != 1 {
		t.Errorf("%d calls, want 1", f.calls())
	}
}

// A call that nobody waits for would else stay half done while Lambda freezes the process,
// and fail for the next invocation.
func TestACallThatNobodyWaitsForStops(t *testing.T) {
	f := newFakeSTS(t)
	arrived, stopped := make(chan struct{}, 1), make(chan struct{})
	f.answer = func(_ http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-r.Context().Done()
		close(stopped)
	}
	l := rowsLimiter(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-arrived; cancel() }()
	if _, err := l.Config(ctx, order{"a", "s"}); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the call goes on")
	}
	f.set(func() { f.answer = nil })
	if _, err := l.Config(context.Background(), order{"a", "s"}); err != nil {
		t.Errorf("the next caller got %v", err)
	}
}

func waitFor(t *testing.T, done func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !done(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("it did not happen")
		}
	}
}

func TestManyCallersAtOnce(t *testing.T) {
	f := newFakeSTS(t)
	l := rowsLimiter(t, f)
	var all sync.WaitGroup
	for i := range 400 {
		all.Go(func() {
			if _, err := l.Config(context.Background(), order{fmt.Sprint(i % 150), "s"}); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	if n := len(l.limiter.kept); n != 100 {
		t.Errorf("%d sets are kept", n)
	}
}

// A function's clients add to the options of its config. That must not reach another's.
func TestConfigsDoNotShareTheirOptions(t *testing.T) {
	l := rowsLimiter(t, newFakeSTS(t))
	a, _ := l.Config(context.Background(), order{"a", "s"})
	b, _ := l.Config(context.Background(), order{"b", "s"})
	if len(a.APIOptions) == 0 || &a.APIOptions[0] == &b.APIOptions[0] {
		t.Error("two callers' configs have the same list of options")
	}
}

func TestNewNeedsTheHiddenCredentialsAndTheRegion(t *testing.T) {
	t.Setenv("AWS_REGION", "ap-southeast-2")
	t.Setenv("ORDERS_TABLE_ARN", "arn")
	if _, err := New[order](rows()); err == nil || !strings.Contains(err.Error(), "TakeCredentials") {
		t.Errorf("without the credentials: %v", err)
	}
	t.Setenv("AWS_REGION", "")
	if _, err := newLimiter[order](rows(), &baseCredentials); err == nil || !strings.Contains(err.Error(), "AWS_REGION") {
		t.Errorf("without a region: %v", err)
	}
}

func jwtRequest(claims map[string]string) events.APIGatewayV2HTTPRequest {
	in := events.APIGatewayV2HTTPRequest{
		RawPath:               "/caller-path",
		Headers:               map[string]string{"sub": "from-a-header"},
		QueryStringParameters: map[string]string{"sub": "from-the-query"},
		PathParameters:        map[string]string{"sub": "from-the-path"},
		Body:                  `{"sub":"from-the-body"}`,
	}
	in.RequestContext.AccountID = "111122223333"
	in.RequestContext.Authorizer = &events.APIGatewayV2HTTPRequestContextAuthorizerDescription{
		JWT: &events.APIGatewayV2HTTPRequestContextAuthorizerJWTDescription{Claims: claims},
	}
	return in
}

func stsAt(url string) func(*sts.Options) {
	return func(o *sts.Options) { o.BaseEndpoint = aws.String(url) }
}
