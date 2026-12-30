package deploytest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakePool is a user pool with one test login, and an API that takes its tokens. It keeps
// Cognito's rules: no more than two secrets, and never none.
type fakePool struct {
	mu      sync.Mutex
	clock   func() time.Time
	secrets []fakeSecret
	made    int
	tokens  map[string]bool
	calls   []string // each action, and token for a request for one
	// before answers a call in place of the pool, if it returns true.
	before func(what string, n int, w http.ResponseWriter) bool
	lasts  int
	api    http.HandlerFunc
}

type fakeSecret struct {
	ClientSecretId         string
	ClientSecretCreateDate float64
	value                  string
}

func (p *fakePool) count(what string) (n int) {
	for _, c := range p.calls {
		if c == what {
			n++
		}
	}
	return n
}

func (p *fakePool) add(value string, at time.Time) fakeSecret {
	p.made++
	s := fakeSecret{fmt.Sprintf("id-%d", p.made), float64(at.UnixMilli()) / 1000, value}
	p.secrets = append(p.secrets, s)
	return s
}

func (p *fakePool) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	w.Header().Set("Date", p.clock().UTC().Format(http.TimeFormat))
	refuse := func(name string) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprintf(w, `{"__type":%q,"message":"User: arn:aws:sts::123456789012:assumed-role/x"}`, name)
	}
	_, what, _ := strings.Cut(r.Header.Get("X-Amz-Target"), ".")
	if r.URL.Path == "/oauth2/token" {
		what = "token"
	} else if what == "" {
		p.api(w, r)
		return
	}
	p.calls = append(p.calls, what)
	if p.before != nil && p.before(what, p.count(what), w) {
		return
	}
	var in struct{ UserPoolId, ClientId, ClientSecretId string }
	if what != "token" {
		if json.Unmarshal(body, &in) != nil || in.UserPoolId != "ap-southeast-6_pool" || in.ClientId != "app" || !strings.Contains(r.Header.Get("Authorization"), "/ap-southeast-6/cognito-idp/aws4_request") {
			refuse("InvalidParameterException")
			return
		}
	}
	switch what {
	case "AddUserPoolClientSecret":
		if len(p.secrets) >= 2 {
			refuse("LimitExceededException")
			return
		}
		s := p.add(fmt.Sprintf("secret-value-%d", p.made), p.clock())
		_ = json.NewEncoder(w).Encode(map[string]any{"ClientSecretDescriptor": map[string]any{"ClientSecretId": s.ClientSecretId, "ClientSecretValue": s.value, "ClientSecretCreateDate": s.ClientSecretCreateDate}})
	case "ListUserPoolClientSecrets":
		_ = json.NewEncoder(w).Encode(map[string]any{"ClientSecrets": p.secrets})
	case "DeleteUserPoolClientSecret":
		i := slices.IndexFunc(p.secrets, func(s fakeSecret) bool { return s.ClientSecretId == in.ClientSecretId })
		switch {
		case i < 0:
			refuse("com.amazonaws.cognito#ResourceNotFoundException")
		case len(p.secrets) == 1:
			refuse("InvalidParameterException")
		default:
			p.secrets = slices.Delete(p.secrets, i, i+1)
			_, _ = io.WriteString(w, "{}")
		}
	case "token":
		id, secret, _ := r.BasicAuth()
		if string(body) != "grant_type=client_credentials" || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" ||
			id != "app" || !slices.ContainsFunc(p.secrets, func(s fakeSecret) bool { return s.value == secret }) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"invalid_client"}`)
			return
		}
		token := fmt.Sprintf("token-value-%d", len(p.tokens)+1)
		p.tokens[token] = true
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": token, "expires_in": p.lasts, "token_type": "Bearer"})
	default:
		refuse("UnknownOperationException")
	}
}

// me is a call that takes a login token.
var me = Request{Call: "getMe", Method: "GET", Path: "/me", Login: true}

// loginable sets up a pool whose test login has one secret, which nobody knows, and an API
// that takes its tokens. The time passes only when something waits.
func loginable(t *testing.T) (*fakePool, *time.Duration) {
	t.Helper()
	passed := new(time.Duration)
	start := time.Now()
	at := func() time.Time { return start.Add(*passed) }
	pool := &fakePool{clock: at, tokens: map[string]bool{}, lasts: 900}
	pool.add("nobody knows", start.Add(-1000*time.Hour))
	pool.api = func(w http.ResponseWriter, r *http.Request) {
		if token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); !ok || !pool.tokens[token] {
			answer(http.StatusUnauthorized, `{"message":"Unauthorized"}`)(w, r)
		}
	}
	deployed(t, pool.ServeHTTP)
	server := httptest.NewServer(pool)
	t.Cleanup(server.Close)
	t.Setenv("RDK_API_PEOPLE_TEST_LOGIN_TESTER", fmt.Sprintf(`{"pool_id":"ap-southeast-6_pool","client_id":"app","login_url":%q}`, server.URL))

	beforeURL, beforeNow, beforeRest, beforePatience := cognitoURL, now, rest, patience
	t.Cleanup(func() {
		cognitoURL, now, rest, patience = beforeURL, beforeNow, beforeRest, beforePatience
		tokens.Clear()
	})
	tokens.Clear()
	cognitoURL = func(string) string { return server.URL + "/" }
	now = at
	rest = func(_ context.Context, d time.Duration) error { *passed += d; return nil }
	patience = &waiter{limit: patience.limit, now: at, sleep: rest}
	return pool, passed
}

func tester(t testing.TB) Login { return NewLogin(t, "RDK_API_PEOPLE_TEST_LOGIN_TESTER", "tester") }

// logsIn is a test of a call that needs the login.
func logsIn(t testing.TB) { core(t).LoggedInAs(tester(t)).Send(me).Answered() }

func TestALogin(t *testing.T) {
	pool, _ := loginable(t)
	for range 3 {
		if got := run(t, logsIn); got.failed != "" {
			t.Fatal(got.failed)
		}
	}
	if want := []string{"AddUserPoolClientSecret", "token", "DeleteUserPoolClientSecret"}; !slices.Equal(pool.calls, want) {
		t.Errorf("three tests need %v, want %v", pool.calls, want)
	}
	if len(pool.secrets) != 1 || pool.secrets[0].value != "nobody knows" {
		t.Errorf("left behind: %+v", pool.secrets)
	}
}

func TestTestsThatRunAtOnceShareAToken(t *testing.T) {
	pool, _ := loginable(t)
	var all sync.WaitGroup
	for range 10 {
		all.Go(func() { logsIn(t) })
	}
	all.Wait()
	if len(pool.tokens) != 1 {
		t.Errorf("%d tokens", len(pool.tokens))
	}
}

func TestALongRunGetsAnotherToken(t *testing.T) {
	pool, passed := loginable(t)
	logsIn(t)
	*passed += 13 * time.Minute
	if logsIn(t); len(pool.tokens) != 1 {
		t.Error("a token that is good for two more minutes was not used")
	}
	*passed += 90 * time.Second
	if logsIn(t); len(pool.tokens) != 2 || len(pool.secrets) != 1 {
		t.Errorf("%d tokens and %d secrets", len(pool.tokens), len(pool.secrets))
	}
}

func TestANewSecretTakesAWhileToCount(t *testing.T) {
	pool, passed := loginable(t)
	pool.before = func(what string, n int, w http.ResponseWriter) bool {
		switch {
		case what == "AddUserPoolClientSecret" && n < 3: // as is new leave for the role
			answer(http.StatusBadRequest, `{"__type":"AccessDeniedException"}`)(w, nil)
		case what == "token" && n < 5:
			answer(http.StatusBadRequest, `{"error":"invalid_client"}`)(w, nil)
		default:
			return false
		}
		return true
	}
	if got := run(t, logsIn); got.failed != "" || *passed != 6*pause || len(pool.secrets) != 1 {
		t.Errorf("%+v after %s, with the secrets %+v", got, *passed, pool.secrets)
	}
}

func TestASecretIsDeletedWhateverComesOfIt(t *testing.T) {
	pool, passed := loginable(t)
	pool.before = func(what string, _ int, w http.ResponseWriter) bool {
		if what == "token" {
			answer(http.StatusBadRequest, `{"error":"invalid_client","error_description":"secret-value-1"}`)(w, nil)
			return true
		}
		return false
	}
	for range 2 { // the second is not kept waiting for the same
		got := run(t, logsIn)
		if !strings.Contains(got.failed, "logging in as tester: the pool gives no token: 400 invalid_client") {
			t.Errorf("%+v", got)
		}
	}
	if *passed != secretLimit || len(pool.secrets) != 1 || pool.count("AddUserPoolClientSecret") != 1 {
		t.Errorf("after %s: %+v", *passed, pool.secrets)
	}
}

func TestADeletionIsTriedAgainAndAFailureIsNoSuccess(t *testing.T) {
	pool, _ := loginable(t)
	works := 3
	pool.before = func(what string, n int, w http.ResponseWriter) bool {
		if what != "DeleteUserPoolClientSecret" || n >= works {
			return false
		}
		answer(http.StatusInternalServerError, `{"__type":"InternalErrorException"}`)(w, nil)
		return true
	}
	if got := run(t, logsIn); got.failed != "" || len(pool.secrets) != 1 {
		t.Errorf("%+v, %+v", got, pool.secrets)
	}
	tokens.Clear()
	works = 1000
	if got := run(t, logsIn); !strings.Contains(got.failed, "the next run deletes it") {
		t.Errorf("%+v", got)
	}
}

// Another run has the second secret. This one waits for it to be gone, and never deletes it.
func TestRunsTakeTurns(t *testing.T) {
	pool, _ := loginable(t)
	pool.add("another run's", pool.clock())
	pool.before = func(what string, n int, _ http.ResponseWriter) bool {
		if what == "AddUserPoolClientSecret" && n == 5 {
			pool.secrets = pool.secrets[:1]
		}
		return false
	}
	got := run(t, logsIn)
	if got.failed != "" || pool.count("DeleteUserPoolClientSecret") != 1 || pool.count("AddUserPoolClientSecret") != 5 || len(got.logged) != 1 {
		t.Errorf("%+v, %v", got, pool.calls)
	}
}

// A run that died leaves its secret, and the next deletes it, once no run can still use it.
func TestTheSecretOfARunThatDied(t *testing.T) {
	for name, age := range map[string]time.Duration{"long ago": 24 * time.Hour, "just now": time.Second} {
		pool, passed := loginable(t)
		// The list has no order.
		pool.add("the dead run's", pool.clock().Add(-age))
		slices.Reverse(pool.secrets)
		got := run(t, logsIn)
		if got.failed != "" || len(pool.secrets) != 1 || pool.secrets[0].value != "nobody knows" {
			t.Errorf("%s: %+v, %+v", name, got, pool.secrets)
		}
		if least := staleAfter - age; *passed < least || *passed > max(0, least)+2*pause {
			t.Errorf("%s: waited %s", name, *passed)
		}
	}
}

func TestWhereTestLoginsAreOff(t *testing.T) {
	pool, _ := loginable(t)
	t.Setenv("RDK_API_PEOPLE_TEST_LOGIN_TESTER", "off")
	if got := run(t, logsIn); !strings.Contains(got.skipped, "test logins are off in this environment") || len(pool.calls) > 0 {
		t.Errorf("%+v", got)
	}
	if got := run(t, func(t testing.TB) { core(t).Unsigned().Send(me).Refused() }); got.failed != "" || got.skipped != "" {
		t.Errorf("a test that needs no login: %+v", got)
	}
	for _, v := range []string{"", "{}", "of", `{"pool_id":"ap-southeast-6_pool","client_id":"app"}`} {
		t.Setenv("RDK_API_PEOPLE_TEST_LOGIN_TESTER", v)
		if got := run(t, logsIn); got.failed == "" || got.skipped != "" {
			t.Errorf("%q: %+v", v, got)
		}
	}
	t.Setenv("RDK_DEPLOY_TESTS", "")
	if got := run(t, func(t testing.TB) { tester(t) }); !strings.Contains(got.skipped, "deploy-tests.sh") {
		t.Errorf("with nothing deployed: %+v", got)
	}
}

func TestACallThatTakesALogin(t *testing.T) {
	pool, _ := loginable(t)
	if got := run(t, func(t testing.TB) { core(t).Send(me) }); !strings.Contains(got.failed, "LoggedInAs") {
		t.Errorf("without a login: %+v", got)
	}
	core(t).Unsigned().Send(me).Refused()
	core(t).LoggedInAs(tester(t)).Unsigned().Send(me).Refused()
	if got := run(t, func(t testing.TB) { core(t).Unsigned().Send(me).Answered() }); !strings.Contains(got.failed, "no login token") {
		t.Errorf("%+v", got)
	}
	if len(pool.calls) > 0 {
		t.Errorf("a request with no token needs %v", pool.calls)
	}

	// The other calls are signed as before, and there a 401 is the function's.
	var auth string
	pool.api = func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		answer(http.StatusUnauthorized, `{"message":"Unauthorized"}`)(w, r)
	}
	core(t).LoggedInAs(tester(t)).Send(get).Answered()
	if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256") || len(pool.calls) > 0 {
		t.Errorf("Authorization %q, %v", auth, pool.calls)
	}

	// A token that lacks the scope.
	sent := 0
	pool.api = func(w http.ResponseWriter, r *http.Request) { sent++; answer(http.StatusForbidden, forbidden)(w, r) }
	core(t).LoggedInAs(tester(t)).WithoutRetry().Send(me).Refused()
	if sent != 1 {
		t.Errorf("sent %d times", sent)
	}
	if got := run(t, logsIn); !strings.Contains(got.failed, "does not have the call's scope") || sent < 10 {
		t.Errorf("%+v, sent %d times", got, sent)
	}
	pool.api = answer(http.StatusUnauthorized, `{"message":"Unauthorized"}`)
	if got := run(t, logsIn); !strings.Contains(got.failed, "does not take the token") {
		t.Errorf("%+v", got)
	}
}

// Anyone may be able to read the pipeline's log.
func TestNothingOfALoginIsInTheLog(t *testing.T) {
	bad := []string{"secret-value", "token-value", "nobody knows", "123456789012", "Bearer"}
	for name, body := range map[string]string{
		"AddUserPoolClientSecret":    `{"ClientSecretDescriptor":{"ClientSecretValue":"secret-value-9"}}`,
		"DeleteUserPoolClientSecret": `{"__type":"secret-value-9 of 123456789012","message":"secret-value-9"}`,
		"token":                      `{"error":"token-value-9","access_token":"token-value-9"}`,
	} {
		for _, status := range []int{200, 400, 500} {
			pool, _ := loginable(t)
			pool.before = func(what string, _ int, w http.ResponseWriter) bool {
				if what == name {
					answer(status, body)(w, nil)
				}
				return what == name
			}
			got := run(t, logsIn)
			if status != 200 && got.failed == "" {
				t.Errorf("%s with %d is no failure", name, status)
			}
			for _, b := range bad {
				if text := got.failed + strings.Join(got.logged, "\n"); strings.Contains(text, b) {
					t.Errorf("%s with %d: %s", name, status, text)
				}
			}
		}
	}
}
