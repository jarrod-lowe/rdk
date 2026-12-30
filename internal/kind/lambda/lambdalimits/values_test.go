package lambdalimits

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-lambda-go/events"
)

// folder is a limit with one value, which is the last part of the resource.
func folder(v Value) Limit {
	return Limit{Name: "own-files", Policy: `{"Statement":{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::files/${who}/*"}}`, Values: []Value{v}}
}

// limitOf is the value that ends up in the policy, or the error.
func limitOf[In any](t *testing.T, v Value, in In) (string, error) {
	t.Helper()
	f := newFakeSTS(t)
	if _, err := configFor(limiterFor[In](t, f, folder(v)), context.Background(), in); err != nil {
		if f.calls() != 0 {
			t.Error("STS was asked for a refused caller")
		}
		return "", err
	}
	_, after, _ := strings.Cut(f.policies[0], "files/")
	who, _, _ := strings.Cut(after, "/")
	return who, nil
}

func TestAClaimOfTheJWT(t *testing.T) {
	if got, err := limitOf(t, JWTClaim("who", "sub"), jwtRequest(map[string]string{"sub": "u-1"})); got != "u-1" || err != nil {
		t.Errorf("got %q, %v", got, err)
	}
	noJWT := jwtRequest(nil)
	noJWT.RequestContext.Authorizer.JWT = nil
	for name, in := range map[string]events.APIGatewayV2HTTPRequest{
		"no authorizer":   {Headers: map[string]string{"sub": "u-1"}},
		"another":         noJWT,
		"no claims":       jwtRequest(nil),
		"not this claim":  jwtRequest(map[string]string{"email": "u-1", "Sub": "u-1"}),
		"an empty claim":  jwtRequest(map[string]string{"sub": ""}),
		"two path levels": jwtRequest(map[string]string{"sub": "u/1"}),
	} {
		if got, err := limitOf(t, JWTClaim("who", "sub"), in); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: got %q, %v", name, got, err)
		}
	}
}

func iamRequest(arn string) events.APIGatewayV2HTTPRequest {
	in := events.APIGatewayV2HTTPRequest{}
	in.RequestContext.AccountID = "111122223333"
	in.RequestContext.Authorizer = &events.APIGatewayV2HTTPRequestContextAuthorizerDescription{
		IAM: &events.APIGatewayV2HTTPRequestContextAuthorizerIAMDescription{UserARN: arn, AccountID: "111122223333"},
	}
	return in
}

// The caller chooses the name of its session, so only the role's name counts.
func TestTheRoleOfAnIAMCaller(t *testing.T) {
	for _, arn := range []string{
		"arn:aws:sts::111122223333:assumed-role/billing/admin",
		"arn:aws-us-gov:sts::111122223333:assumed-role/billing/billing2",
	} {
		if got, err := limitOf(t, IAMRole("who"), iamRequest(arn)); got != "billing" || err != nil {
			t.Errorf("%s: got %q, %v", arn, got, err)
		}
	}
	for _, arn := range []string{
		"",
		"billing",
		"arn:aws:iam::111122223333:user/billing",
		"arn:aws:iam::111122223333:role/billing",
		"arn:aws:iam::111122223333:root",
		"arn:aws:sts::111122223333:federated-user/billing",
		"arn:aws:sts::111122223333:assumed-role/billing",
		"arn:aws:sts::111122223333:assumed-role/billing/a/b",
		"arn:aws:sts::111122223333:assumed-role//admin",
		"arn:aws:iam::111122223333:assumed-role/billing/admin",
		"arn:aws:sts::444455556666:assumed-role/billing/admin", // another account's role of that name
		"arn:aws:sts:::assumed-role/billing/admin",
	} {
		if got, err := limitOf(t, IAMRole("who"), iamRequest(arn)); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: got %q, %v", arn, got, err)
		}
	}
	noAccounts := iamRequest("arn:aws:sts:::assumed-role/billing/admin")
	noAccounts.RequestContext.AccountID = ""
	for name, in := range map[string]events.APIGatewayV2HTTPRequest{"a JWT": jwtRequest(map[string]string{"sub": "u"}), "nobody": {}, "no account": noAccounts} {
		if got, err := limitOf(t, IAMRole("who"), in); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: got %q, %v", name, got, err)
		}
	}
}

type tenant string

type job struct {
	Tenant  tenant `json:"tenant,omitempty"`
	Plain   string
	Count   int               `json:"count"`
	Pointer *string           `json:"pointer"`
	Nested  map[string]string `json:"nested"`
	Hidden  string            `json:"-"`
	Twice   string            `json:"Again"`
	Again   string
	private string
}

func TestAFieldOfTheInput(t *testing.T) {
	in := job{Tenant: "t-1", Plain: "p-1", private: "x"}
	for field, want := range map[string]string{"tenant": "t-1", "Plain": "p-1"} {
		if got, err := limitOf(t, InputField("who", field), in); got != want || err != nil {
			t.Errorf("%s: got %q, %v", field, got, err)
		}
		if got, err := limitOf(t, InputField("who", field), &in); got != want || err != nil {
			t.Errorf("%s of a pointer: got %q, %v", field, got, err)
		}
	}
	if _, err := limitOf(t, InputField("who", "tenant"), job{}); !errors.Is(err, ErrRefused) {
		t.Errorf("an empty field: %v", err)
	}
	if _, err := limitOf[*job](t, InputField("who", "tenant"), nil); !errors.Is(err, ErrRefused) {
		t.Errorf("no input: %v", err)
	}
	for _, field := range []string{"", "Tenant", "TENANT", "count", "pointer", "nested", "Hidden", "-", "Again", "private", "none"} {
		wrongLimit[job](t, folder(InputField("who", field)), `"who"`)
	}
}

// ownHTTP is a type of the user's own for an HTTP event.
type ownHTTP struct {
	RawPath string            `json:"rawPath"`
	Headers map[string]string `json:"headers"`
}

type withHTTP struct {
	events.APIGatewayV2HTTPRequest
	Extra string `json:"extra"`
}

// The caller chooses all of an HTTP event but what the authorizer says.
func TestNoOtherPartOfAnHTTPEvent(t *testing.T) {
	path, own, extra, body := folder(InputField("who", "rawPath")), folder(InputField("who", "rawPath")), folder(InputField("who", "extra")), folder(InputField("who", "body"))
	wrongLimit[events.APIGatewayV2HTTPRequest](t, path, "HTTP")
	wrongLimit[*events.APIGatewayV2HTTPRequest](t, path, "HTTP")
	wrongLimit[ownHTTP](t, own, "HTTP")
	wrongLimit[withHTTP](t, extra, "HTTP")
	wrongLimit[events.APIGatewayProxyRequest](t, body, "HTTP")
	wrongLimit[events.ALBTargetGroupRequest](t, body, "HTTP")
	wrongLimit[events.LambdaFunctionURLRequest](t, body, "HTTP")
	wrongLimit[events.APIGatewayWebsocketProxyRequest](t, body, "HTTP")

	wrongLimit[job](t, folder(JWTClaim("who", "sub")), "APIGatewayV2HTTPRequest")
	wrongLimit[job](t, folder(IAMRole("who")), "APIGatewayV2HTTPRequest")
	wrongLimit[events.APIGatewayV2HTTPRequest](t, folder(JWTClaim("who", "")), "claim")
	wrongLimit[string](t, folder(InputField("who", "x")), `"who"`)
}

// wrongLimit checks that New refuses the limit, with an error that says want.
func wrongLimit[In any](t *testing.T, limit Limit, want string) {
	t.Helper()
	t.Setenv("AWS_REGION", "ap-southeast-2")
	_, err := newLimiter[In](limit, &baseCredentials)
	if err == nil || errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), limit.Name) {
		t.Errorf("%+v for %T gives %v, want an error with %s", limit, *new(In), err, want)
	}
}

// pathRequest is a call for the path, which the API matched with the route.
func pathRequest(route string, variables map[string]string) events.APIGatewayV2HTTPRequest {
	in := iamRequest("arn:aws:sts::111122223333:assumed-role/email/session")
	in.RouteKey, in.PathParameters = route, variables
	return in
}

const prepare = "POST /types/{type}/accounts/{acct}/messages:prepare"

func TestAVariableOfThePath(t *testing.T) {
	who := PathVariable("who", "acct")
	if got, err := limitOf(t, who, pathRequest(prepare, map[string]string{"type": "email", "acct": "a-1"})); got != "a-1" || err != nil {
		t.Errorf("got %q, %v", got, err)
	}
	// A call that takes any method can be there as ANY, or once for each method.
	for _, method := range []string{"ANY", "GET", "POST"} {
		if got, err := limitOf(t, who, pathRequest(method+" /accounts/{acct}/{path+}", map[string]string{"acct": "a-1", "path": "b/c"})); got != "a-1" || err != nil {
			t.Errorf("%s: got %q, %v", method, got, err)
		}
	}
	// AWS has decoded the path, so an escape cannot hide what is in it.
	for _, unsafe := range []string{"", ".", "..", "a/b", "*", "a?", "${x}", "é", strings.Repeat("a", 257)} {
		if got, err := limitOf(t, who, pathRequest(prepare, map[string]string{"acct": unsafe})); !errors.Is(err, ErrRefused) {
			t.Errorf("%q: got %q, %v", unsafe, got, err)
		}
	}
	both := pathRequest(prepare, map[string]string{"acct": "a-1"})
	both.RequestContext.Authorizer.JWT = &events.APIGatewayV2HTTPRequestContextAuthorizerJWTDescription{}
	login := jwtRequest(map[string]string{"sub": "u"})
	person := iamRequest("arn:aws:iam::111122223333:user/u")
	open := events.APIGatewayV2HTTPRequest{}
	for name, in := range map[string]*events.APIGatewayV2HTTPRequest{"a login": &login, "a login beside a role": &both, "a user": &person, "nobody": &open} {
		in.RouteKey, in.PathParameters = prepare, map[string]string{"acct": "a-1"}
		if got, err := limitOf(t, who, *in); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: got %q, %v", name, got, err)
		}
	}
	wrongLimit[job](t, folder(who), "APIGatewayV2HTTPRequest")
	wrongLimit[events.APIGatewayV2HTTPRequest](t, folder(PathVariable("who", "")), "variable")
}

// A function can have calls with the variable and calls without. For the latter only the limit
// itself fails, and that is a mistake in the function and not the caller's.
func TestACallWithoutTheVariable(t *testing.T) {
	f := newFakeSTS(t)
	l := limiterFor[events.APIGatewayV2HTTPRequest](t, f, folder(PathVariable("who", "acct")))
	for _, route := range []string{"POST /types/{type}/addresses:resolve", "ANY /types/{type}/{acct+}", "PUT /types/{type}/{acct+}", "GET /acct", "GET /{acct2}", "$default", ""} {
		caller, err := l.Read(context.Background(), pathRequest(route, map[string]string{"type": "email", "acct": "some/value-9"}))
		if err != nil {
			t.Fatalf("%s: %v", route, err)
		}
		_, err = caller.Config(context.Background())
		if err == nil || errors.Is(err, ErrRefused) {
			t.Errorf("%s: %v", route, err)
			continue
		}
		checkText(t, err, "value-9", `"who"`, "{acct}", route)
	}
	if f.calls() != 0 {
		t.Error("STS was asked")
	}
}

// What refuses the caller counts first, wherever it is among the values.
func TestARefusalWinsOverAMissingVariable(t *testing.T) {
	limit := func(names ...string) Limit {
		return Limit{Name: "l", Policy: `{"R":"x/${` + names[0] + `}/${` + names[1] + `}/*"}`, Values: []Value{PathVariable(names[0], "acct"), IAMRole(names[1])}}
	}
	in := pathRequest("GET /none", nil)
	in.RequestContext.Authorizer.IAM.UserARN = "arn:aws:sts::111122223333:assumed-role/a*b/session"
	l := limiterFor[events.APIGatewayV2HTTPRequest](t, newFakeSTS(t), limit("a", "b"))
	if _, err := l.Read(context.Background(), in); !errors.Is(err, ErrRefused) {
		t.Errorf("a role that is unsafe gives %v", err)
	}
}

func TestALimitWithoutValues(t *testing.T) {
	f := newFakeSTS(t)
	l := limiterFor[events.APIGatewayV2HTTPRequest](t, f, Limit{Name: "all", Policy: `{"R":"ADDR#*"}`})
	for range 2 {
		if _, err := configFor(l, context.Background(), pathRequest("GET /none", nil)); err != nil {
			t.Fatal(err)
		}
	}
	if f.calls() != 1 || f.policies[0] != `{"R":"ADDR#*"}` {
		t.Errorf("STS had %d calls, with %v", f.calls(), f.policies)
	}
}

// Calls for two accounts can run at the same time in one function.
func TestTwoPathsDoNotShareCredentials(t *testing.T) {
	f := newFakeSTS(t)
	l := limiterFor[events.APIGatewayV2HTTPRequest](t, f, folder(PathVariable("who", "acct")))
	var callers []*Caller
	for _, acct := range []string{"a", "b"} {
		c, err := l.Read(context.Background(), pathRequest(prepare, map[string]string{"acct": acct}))
		if err != nil {
			t.Fatal(err)
		}
		callers = append(callers, c)
	}
	keys := make([]string, 40)
	var wg sync.WaitGroup
	for i := range keys {
		wg.Go(func() {
			if cfg, err := callers[i%2].Config(context.Background()); err == nil {
				keys[i] = keyOf(t, cfg)
			}
		})
	}
	wg.Wait()
	for i, k := range keys {
		if k == "" || k != keys[i%2] || k == keys[(i+1)%2] {
			t.Fatalf("the credentials are %v", keys)
		}
	}
	if f.calls() != 2 {
		t.Errorf("STS had %d calls", f.calls())
	}
}
