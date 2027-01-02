package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"
)

const account = "111122223333"

// plain takes a request and a reply without values.
const plain = `"request": {"type": "object"}, "reply": {"type": "object"}`

func signed(routeKey string) events.APIGatewayV2HTTPRequest {
	var r events.APIGatewayV2HTTPRequest
	r.RouteKey = routeKey
	r.RequestContext.AccountID = account
	r.RequestContext.Authorizer = &events.APIGatewayV2HTTPRequestContextAuthorizerDescription{
		IAM: &events.APIGatewayV2HTTPRequestContextAuthorizerIAMDescription{UserARN: "arn:aws:sts::" + account + ":assumed-role/reader/chosen-by-caller"},
	}
	return r
}

type project struct {
	problem func(Problem) ProblemReply
	limit   Limiter
}

func (p project) Problem(_ context.Context, problem Problem) ProblemReply {
	if p.problem != nil {
		return p.problem(problem)
	}
	return ProblemReply{Body: problem}
}

// logged is what is logged while f runs.
func logged(t *testing.T, f func()) string {
	t.Helper()
	var b bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&b, nil)))
	defer slog.SetDefault(before)
	f()
	return b.String()
}

// defs is a document with schemas, as rdk writes it.
func defs(schemas string) []byte { return []byte(`{"$defs": {` + schemas + `}}`) }

// handle answers a request to a route with the schema request, and the schema reply.
func handle(t *testing.T, p project, schemas string, route Route, request events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, string) {
	t.Helper()
	var out events.APIGatewayV2HTTPResponse
	log := logged(t, func() {
		route.Request = "request"
		d, err := New(p, defs(schemas), map[string]Route{"GET /a": route}, p.limit)
		if err != nil {
			t.Fatal(err)
		}
		if out, err = d.Handle(context.Background(), request); err != nil {
			t.Errorf("Handle returned the error %v", err)
		}
	})
	return out, log
}

// The API has a call for any method as one route, or as one for each method. Both find it, but not a
// method that has a call of its own there, nor another path, and the caller is checked in each.
func TestTheRouteOfACallWithAnyMethod(t *testing.T) {
	answer := func(name string) Route {
		return Route{Name: name, Auth: IAM, Raw: func(_ context.Context, in *Input) (events.APIGatewayV2HTTPResponse, error) {
			return events.APIGatewayV2HTTPResponse{StatusCode: 200, Body: name + " " + in.Method}, nil
		}}
	}
	d, err := New(project{}, defs(plain), map[string]Route{"ANY /files/{path+}": answer("files"), "GET /files/{path+}": answer("getFile"), "POST /a": answer("a")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ key, method, want string }{
		{"ANY /files/{path+}", "PUT", "files PUT"}, {"PUT /files/{path+}", "PUT", "files PUT"}, {"HEAD /files/{path+}", "HEAD", "files HEAD"},
		{"GET /files/{path+}", "GET", "getFile GET"}, {"POST /a", "POST", "a POST"},
		{"GET /a", "GET", ""}, {"ANY /a", "GET", ""}, {"PUT /files/{other+}", "PUT", ""}, {"$default", "PUT", ""}, {"", "PUT", ""}, {"ANY ", "PUT", ""},
	} {
		request := signed(tt.key)
		request.RequestContext.HTTP.Method = tt.method
		var out, refused events.APIGatewayV2HTTPResponse
		log := logged(t, func() {
			out, _ = d.Handle(context.Background(), request)
			request.RequestContext.Authorizer = nil
			refused, _ = d.Handle(context.Background(), request)
		})
		if tt.want == "" {
			if out.StatusCode != 404 {
				t.Errorf("%q: %+v", tt.key, out)
			}
			continue
		}
		if out.Body != tt.want || refused.StatusCode != 403 || !strings.Contains(log, `"call":"`+strings.Fields(tt.want)[0]+`"`) {
			t.Errorf("%q: %+v, and without a caller %+v\n%s", tt.key, out, refused, log)
		}
	}
}

func TestCallerOf(t *testing.T) {
	for name, c := range map[string]struct {
		arn, account, want string
	}{
		"a role":           {"arn:aws:sts::111122223333:assumed-role/reader/me", account, "reader"},
		"in China":         {"arn:aws-cn:sts::111122223333:assumed-role/reader/me", account, "reader"},
		"another account":  {"arn:aws:sts::444455556666:assumed-role/reader/me", account, ""},
		"no account":       {"arn:aws:sts:::assumed-role/reader/me", "", ""},
		"a user":           {"arn:aws:iam::111122223333:user/reader", account, ""},
		"a federated user": {"arn:aws:sts::111122223333:federated-user/reader", account, ""},
		"no session":       {"arn:aws:sts::111122223333:assumed-role/reader", account, ""},
		"more parts":       {"arn:aws:sts::111122223333:assumed-role/a/b/c", account, ""},
		"no role":          {"arn:aws:sts::111122223333:assumed-role//c", account, ""},
		"nothing":          {"", account, ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := signed("GET /a")
			r.RequestContext.Authorizer.IAM.UserARN = c.arn
			r.RequestContext.AccountID = c.account
			got, err := CallerOf(r)
			if got.Role != c.want || (err == nil) != (c.want != "") {
				t.Errorf("got %q, %v; want %q", got.Role, err, c.want)
			}
		})
	}
}

// loggedIn is a request with an access token, as API Gateway hands it over.
func loggedIn(change map[string]string) events.APIGatewayV2HTTPRequest {
	claims := map[string]string{
		"token_use": "access", "iss": "https://issuer.example/pool", "sub": "person-1", "client_id": "app-1",
		"scope": "openid demo/api", "auth_time": "1767225600", "username": "secret-name",
	}
	for name, value := range change {
		claims[name] = value
	}
	r := signed("GET /a")
	r.RequestContext.Authorizer = &events.APIGatewayV2HTTPRequestContextAuthorizerDescription{
		JWT: &events.APIGatewayV2HTTPRequestContextAuthorizerJWTDescription{Claims: claims},
	}
	return r
}

func TestLoginOf(t *testing.T) {
	good := Login{"https://issuer.example/pool", "person-1", "app-1", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	if got, err := LoginOf(loggedIn(nil)); err != nil || got != good {
		t.Errorf("%+v, %v", got, err)
	}
	for claim, want := range map[string]time.Time{
		"1767225600": good.LoggedInAt, "1.7672256E9": good.LoggedInAt, "1767225600.9": good.LoggedInAt,
		"": {}, "yesterday": {}, "0": {}, "0.5": {}, "-1767225600": {}, "NaN": {}, "Inf": {}, "1e300": {}, "2026-01-01T00:00:00Z": {},
	} {
		got, err := LoginOf(loggedIn(map[string]string{"auth_time": claim}))
		if err != nil || !got.LoggedInAt.Equal(want) || got.LoggedInAt.IsZero() != want.IsZero() || got.Subject != "person-1" {
			t.Errorf("%q: %+v, %v", claim, got, err)
		}
		if want.IsZero() && time.Since(got.LoggedInAt) < 100*365*24*time.Hour {
			t.Errorf("%q counts as a login of %v ago", claim, time.Since(got.LoggedInAt))
		}
	}
}

// The published document is for everybody, so nothing is checked, asked for or logged first.
func TestTheDocumentIsAnsweredToAnyone(t *testing.T) {
	nobody := signed("GET /a")
	nobody.RequestContext.Authorizer = nil
	never := project{
		problem: func(Problem) ProblemReply { t.Error("the project's code ran"); return ProblemReply{} },
		limit: func(context.Context, events.APIGatewayV2HTTPRequest) (any, error) {
			t.Error("the caller's limits were asked for")
			return nil, nil
		},
	}
	for name, request := range map[string]events.APIGatewayV2HTTPRequest{"nobody": nobody, "a role": signed("GET /a"), "a login": loggedIn(nil)} {
		got, log := handle(t, never, plain, Route{Name: "d", Document: []byte(`{"openapi":"3.1.0"}`)}, request)
		if got.StatusCode != 200 || got.Body != `{"openapi":"3.1.0"}` || got.IsBase64Encoded || len(got.Headers) != 1 || got.Headers["content-type"] != "application/json" || log != "" {
			t.Errorf("%s: %+v\n%s", name, got, log)
		}
	}
	// A route whose document is missing is not open.
	if got, _ := handle(t, project{}, plain, Route{Name: "d", Document: []byte{}}, nobody); got.StatusCode != 403 {
		t.Errorf("without a document: %+v", got)
	}
}

// What AWS checks is checked again, for a route that lost its check or its scope.
func TestACallWithoutTheRightTokenIsRefused(t *testing.T) {
	var in *Input
	call := func(_ context.Context, i *Input) (Reply, error) {
		in = i
		return Reply{Status: 204, Schema: "reply"}, nil
	}
	raw := func(_ context.Context, i *Input) (events.APIGatewayV2HTTPResponse, error) {
		in = i
		return events.APIGatewayV2HTTPResponse{StatusCode: 204}, nil
	}
	with := func(claim, value string) events.APIGatewayV2HTTPRequest {
		return loggedIn(map[string]string{claim: value})
	}
	nothing, empty := loggedIn(nil), loggedIn(nil)
	nothing.RequestContext.Authorizer = nil
	empty.RequestContext.Authorizer.JWT.Claims = nil
	listed := with("scope", "openid") // what API Gateway says beside the claims does not count
	listed.RequestContext.Authorizer.JWT.Scopes = []string{"demo/api"}
	for name, c := range map[string]struct {
		request events.APIGatewayV2HTTPRequest
		auth    Auth
		scope   string
		reason  string // "" if the call is made
	}{
		"good":                       {loggedIn(nil), Token, "demo/api", ""},
		"the scope alone":            {with("scope", "demo/api"), Token, "demo/api", ""},
		"the scope first":            {with("scope", "demo/api openid"), Token, "demo/api", ""},
		"no authorizer":              {nothing, Token, "demo/api", "no login token"},
		"no claims":                  {empty, Token, "demo/api", "not an access token"},
		"a role":                     {signed("GET /a"), Token, "demo/api", "no login token"},
		"an ID token":                {with("token_use", "id"), Token, "demo/api", "not an access token"},
		"a token of no sort":         {with("token_use", ""), Token, "demo/api", "not an access token"},
		"no scopes":                  {with("scope", ""), Token, "demo/api", "the call's scope"},
		"another scope":              {with("scope", "openid demo/admin"), Token, "demo/api", "the call's scope"},
		"a longer scope":             {with("scope", "demo/api2 xdemo/api"), Token, "demo/api", "the call's scope"},
		"a scope with other letters": {with("scope", "DEMO/API"), Token, "demo/api", "the call's scope"},
		"another list of scopes":     {listed, Token, "demo/api", "the call's scope"},
		"no issuer":                  {with("iss", ""), Token, "demo/api", "whose it is"},
		"no subject":                 {with("sub", ""), Token, "demo/api", "whose it is"},
		"a call without a scope":     {with("scope", ""), Token, "", "the call has no scope"},
		"a call for a role":          {loggedIn(nil), IAM, "", "no IAM caller"},
		"a call with no check":       {loggedIn(nil), "", "demo/api", "no check"},
	} {
		for sort, route := range map[string]Route{"typed": {Name: "a", Call: call}, "raw": {Name: "a", Raw: raw}} {
			in = nil
			route.Auth, route.Scope = c.auth, c.scope
			got, log := handle(t, project{}, plain, route, c.request)
			if c.reason == "" {
				if got.StatusCode != 204 || in == nil || in.Login.Subject != "person-1" || in.Caller != (Caller{}) || log != "" {
					t.Errorf("%s, %s: %+v, %+v\n%s", name, sort, got, in, log)
				}
				continue
			}
			if got.StatusCode != 403 || in != nil || !strings.Contains(log, c.reason) {
				t.Errorf("%s, %s: %+v, %+v\n%s", name, sort, got, in, log)
			}
			for _, sent := range []string{"person-1", "secret-name", "issuer.example", "app-1", "openid", "demo/"} {
				if strings.Contains(got.Body+log, sent) {
					t.Errorf("%s, %s: %q of the token is shown: %s\n%s", name, sort, sent, got.Body, log)
				}
			}
		}
	}
}

// The limits of a caller are looked for only once the token is known to be right.
func TestTheLimitsOfALogin(t *testing.T) {
	asked := 0
	p := project{limit: func(_ context.Context, r events.APIGatewayV2HTTPRequest) (any, error) {
		asked++
		return r.RequestContext.Authorizer.JWT.Claims["sub"], nil
	}}
	route := Route{Auth: Token, Scope: "demo/api", Call: func(_ context.Context, in *Input) (Reply, error) {
		if in.Limits != in.Login.Subject {
			t.Errorf("%+v", in)
		}
		return Reply{Status: 204, Schema: "reply"}, nil
	}}
	if got, _ := handle(t, p, plain, route, loggedIn(nil)); got.StatusCode != 204 || asked != 1 {
		t.Errorf("%+v, asked %d times", got, asked)
	}
	if got, _ := handle(t, p, plain, route, loggedIn(map[string]string{"scope": "openid"})); got.StatusCode != 403 || asked != 1 {
		t.Errorf("%+v, asked %d times", got, asked)
	}
}

// A route that lost its check, in AWS or in the code, answers nobody.
func TestACallWithoutACheckedCallerIsRefused(t *testing.T) {
	ok := func(context.Context, *Input) (Reply, error) { return Reply{Status: 204, Schema: "reply"}, nil }
	raw := func(context.Context, *Input) (events.APIGatewayV2HTTPResponse, error) {
		return events.APIGatewayV2HTTPResponse{StatusCode: 200}, nil
	}
	open := signed("GET /a")
	open.RequestContext.Authorizer = nil
	for name, c := range map[string]struct {
		route   Route
		request events.APIGatewayV2HTTPRequest
		want    int
	}{
		"signed":          {Route{Auth: IAM, Call: ok}, signed("GET /a"), 204},
		"not signed":      {Route{Auth: IAM, Call: ok}, open, 403},
		"raw, not signed": {Route{Auth: IAM, Raw: raw}, open, 403},
		"raw":             {Route{Auth: IAM, Raw: raw}, signed("GET /a"), 200},
		"no check":        {Route{Call: ok}, signed("GET /a"), 403},
		"another check":   {Route{Auth: "other", Call: ok}, signed("GET /a"), 403},
	} {
		if got, _ := handle(t, project{}, plain, c.route, c.request); got.StatusCode != c.want {
			t.Errorf("%s: status %d, want %d", name, got.StatusCode, c.want)
		}
	}
}

// Only a route that says so is open. Its request is checked like any other, and nothing is said of
// who sent it, whoever that is.
func TestAnOpenCallIsForAnyone(t *testing.T) {
	var in *Input
	open := Route{Name: "a", Auth: Open, Call: func(_ context.Context, i *Input) (Reply, error) {
		in = i
		return Reply{Status: 204, Schema: "reply"}, nil
	}}
	nobody := signed("GET /a")
	nobody.RequestContext.Authorizer = nil
	for name, request := range map[string]events.APIGatewayV2HTTPRequest{"nobody": nobody, "a role": signed("GET /a"), "a login": loggedIn(nil)} {
		in = nil
		if got, log := handle(t, project{}, plain, open, request); got.StatusCode != 204 || in == nil || in.Caller != (Caller{}) || in.Login != (Login{}) || in.Limits != nil || log != "" {
			t.Errorf("%s: %+v, %+v\n%s", name, got, in, log)
		}
	}
	in = nil
	const strict = `"request": {"type": "object", "required": ["P"]}, "reply": {"type": "object"}`
	if got, _ := handle(t, project{}, strict, open, nobody); got.StatusCode != 400 || in != nil {
		t.Errorf("a wrong request: %+v", got)
	}
	// What cannot be open: a call for any path, whose request nobody checks, and a function with
	// limits, which are for a caller that is known.
	raw := Route{Name: "a", Auth: Open, Raw: func(context.Context, *Input) (events.APIGatewayV2HTTPResponse, error) {
		t.Error("the method for any path ran")
		return events.APIGatewayV2HTTPResponse{StatusCode: 200}, nil
	}}
	if got, log := handle(t, project{}, plain, raw, nobody); got.StatusCode != 403 || !strings.Contains(log, "cannot be open") {
		t.Errorf("any path: %+v\n%s", got, log)
	}
	limited := project{limit: func(context.Context, events.APIGatewayV2HTTPRequest) (any, error) {
		t.Error("the limits of nobody were asked for")
		return "anything", nil
	}}
	if got, log := handle(t, limited, plain, open, nobody); got.StatusCode != 403 || in != nil || !strings.Contains(log, "has limits") {
		t.Errorf("limits: %+v\n%s", got, log)
	}
	// Whatever else a route says of its caller, it is not open.
	for _, auth := range []Auth{"", "Open", "open ", "none", "NONE", IAM, Token} {
		route := open
		route.Auth, route.Scope = auth, "demo/api"
		if got, _ := handle(t, project{}, plain, route, nobody); got.StatusCode != 403 || in != nil {
			t.Errorf("%q lets anyone in: %+v", auth, got)
		}
	}
}

// The limits of a caller are found before the request is looked at, and for every sort of
// route. One that has none, or a failure, never gets as far as a method.
func TestLimits(t *testing.T) {
	called := false
	route := Route{Auth: IAM, Call: func(_ context.Context, in *Input) (Reply, error) {
		called = in.Limits == "alice's"
		return Reply{Status: 204, Schema: "reply"}, nil
	}}
	raw := Route{Auth: IAM, Raw: func(_ context.Context, in *Input) (events.APIGatewayV2HTTPResponse, error) {
		called = in.Limits == "alice's"
		return events.APIGatewayV2HTTPResponse{StatusCode: 204}, nil
	}}
	const strict = `"request": {"type": "object", "required": ["P"]}, "reply": {"type": "object"}`
	for name, c := range map[string]struct {
		schemas string
		limits  any
		err     error
		want    int
	}{
		"allowed":     {plain, "alice's", nil, 204},
		"refused":     {strict, nil, fmt.Errorf("%w: no role", ErrRefused), 403},
		"a failure":   {strict, nil, errors.New("secret-table"), 500},
		"bad request": {strict, "alice's", nil, 400},
	} {
		for _, route := range []Route{route, raw} {
			if route.Raw != nil && c.want == 400 {
				continue // nothing of its request is checked
			}
			called = false
			p := project{limit: func(context.Context, events.APIGatewayV2HTTPRequest) (any, error) { return c.limits, c.err }}
			got, log := handle(t, p, c.schemas, route, signed("GET /a"))
			if got.StatusCode != c.want || called != (c.want == 204) || strings.Contains(got.Body, "secret") || (c.want == 204) != (log == "") {
				t.Errorf("%s: %+v, called: %v, log: %s", name, got, called, log)
			}
		}
	}
	open := signed("GET /a")
	open.RequestContext.Authorizer = nil
	p := project{limit: func(context.Context, events.APIGatewayV2HTTPRequest) (any, error) {
		t.Error("the limits of an unknown caller were asked for")
		return nil, nil
	}}
	if got, _ := handle(t, p, plain, route, open); got.StatusCode != 403 {
		t.Error(got)
	}
}

func TestFailuresShowTheCallerNothing(t *testing.T) {
	fail := func(f func() (Reply, error)) Route {
		return Route{Name: "a", Auth: IAM, Call: func(context.Context, *Input) (Reply, error) { return f() }}
	}
	for name, c := range map[string]struct {
		route  Route
		status int
		log    string
	}{
		"an error":                  {fail(func() (Reply, error) { return Reply{}, errors.New("table secret-table is gone") }), 500, "secret-table"},
		"a panic":                   {fail(func() (Reply, error) { panic("secret-panic") }), 500, "secret-panic"},
		"not implemented":           {fail(func() (Reply, error) { return Reply{}, ErrNotImplemented }), 501, "not implemented"},
		"a wrong status":            {fail(func() (Reply, error) { return Reply{Status: 404, Range: 5}, nil }), 500, "status 404"},
		"a status of another reply": {fail(func() (Reply, error) { return Reply{Status: 200, Others: []int{200, 4}}, nil }), 500, "status 200"},
		"a range of another reply":  {fail(func() (Reply, error) { return Reply{Status: 404, Others: []int{200, 4}}, nil }), 500, "status 404"},
		"no JSON": {fail(func() (Reply, error) {
			return Reply{Status: 200, ContentType: "application/json", Schema: "reply", Body: func() {}}, nil
		}), 500, "cannot be JSON"},
		"a line break": {fail(func() (Reply, error) {
			return Reply{Status: 200, Schema: "reply", Headers: []Header{{Name: "X-A", Field: "XA", Value: "a\r\nb: c"}}}, nil
		}), 500, "line break"},
	} {
		t.Run(name, func(t *testing.T) {
			got, log := handle(t, project{}, plain, c.route, signed("GET /a"))
			if got.StatusCode != c.status || !strings.Contains(log, c.log) {
				t.Errorf("status %d, want %d; log %s", got.StatusCode, c.status, log)
			}
			if strings.Contains(got.Body, "secret") {
				t.Errorf("the answer shows what happened: %s", got.Body)
			}
		})
	}
}

func TestProblemMethod(t *testing.T) {
	route := Route{Auth: IAM, Call: func(context.Context, *Input) (Reply, error) { return Reply{}, errors.New("x") }}
	for name, c := range map[string]struct {
		problem func(Problem) ProblemReply
		body    string
		kind    string
	}{
		"its own format": {func(p Problem) ProblemReply {
			return ProblemReply{"application/json", map[string]int{"code": p.Status}}
		}, `{"code":500}`, "application/json"},
		"it panics": {func(Problem) ProblemReply { panic("x") }, `{"status":500,"title":"Internal Server Error"}`, "application/problem+json"},
		"no JSON":   {func(Problem) ProblemReply { return ProblemReply{Body: func() {}} }, `{"status":500,"title":"Internal Server Error"}`, "application/problem+json"},
	} {
		got, _ := handle(t, project{problem: c.problem}, plain, route, signed("GET /a"))
		if got.StatusCode != 500 || got.Body != c.body || got.Headers["content-type"] != c.kind {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestAnUnknownRouteIsNotFound(t *testing.T) {
	for _, key := range []string{"GET /b", "$default", ""} {
		if got, _ := handle(t, project{}, plain, Route{}, signed(key)); got.StatusCode != 404 {
			t.Errorf("%q: status %d", key, got.StatusCode)
		}
	}
}

func TestParameters(t *testing.T) {
	const text, integer, number, boolean = `{"type":"string"}`, `{"type":"integer"}`, `{"type":"number"}`, `{"type":"boolean"}`
	const list, texts = `{"type":"array","items":{"type":"integer"}}`, `{"type":"array","items":{"type":"string"}}`
	type want struct {
		status int
		values string // what the method got, or what was wrong
	}
	for name, c := range map[string]struct {
		parameter Parameter
		schema    string
		change    func(*events.APIGatewayV2HTTPRequest)
		want      want
	}{
		"path":                 {Parameter{In: "path"}, text, func(r *events.APIGatewayV2HTTPRequest) { r.PathParameters = map[string]string{"p": "a%2F"} }, want{204, `{"P":"a%2F"}`}},
		"no path":              {Parameter{In: "path"}, text, nil, want{400, "is missing"}},
		"query":                {Parameter{In: "query"}, text, query("p=a%2Cb+c"), want{204, `{"P":"a,b c"}`}},
		"twice":                {Parameter{In: "query"}, text, query("p=a&p=b"), want{400, "must be there once"}},
		"an empty text":        {Parameter{In: "query"}, text, query("p="), want{204, `{"P":""}`}},
		"an empty integer":     {Parameter{In: "query"}, integer, query("p="), want{400, "must be of the type integer"}},
		"optional":             {Parameter{In: "query"}, integer, query("q=1"), want{204, `{}`}},
		"a default":            {Parameter{In: "query"}, `{"type":"integer","default":5}`, query("q=1"), want{204, `{"P":5}`}},
		"a default of 5.0":     {Parameter{In: "query"}, `{"type":"integer","default":5.0}`, nil, want{204, `{"P":5}`}},
		"a list":               {Parameter{In: "query"}, list, query("p=1&p=2"), want{204, `{"P":[1,2]}`}},
		"commas":               {Parameter{In: "query"}, list, query("p=1,2"), want{400, "must be of the type integer"}},
		"commas in a list":     {Parameter{In: "query"}, texts, query("p=a%2Cb&%70=c,d"), want{204, `{"P":["a,b","c,d"]}`}},
		"no list, with commas": {Parameter{In: "query"}, text, query("p=a%2Cb,c"), want{204, `{"P":"a,b,c"}`}},
		"no list, from a test": {Parameter{In: "query"}, text, func(r *events.APIGatewayV2HTTPRequest) {
			r.QueryStringParameters = map[string]string{"p": "a,b+c%2C"}
		}, want{204, `{"P":"a,b+c%2C"}`}},
		"joined by AWS": {Parameter{In: "query"}, list, func(r *events.APIGatewayV2HTTPRequest) {
			r.QueryStringParameters = map[string]string{"p": "1,2"}
		}, want{204, `{"P":[1,2]}`}},
		"a semicolon":    {Parameter{In: "query"}, text, query("p=1;q=2"), want{400, "The query is not valid"}},
		"a broken query": {Parameter{In: "query"}, list, query("p=%zz-secret"), want{400, "The query is not valid"}},
		"no UTF-8":       {Parameter{In: "query"}, text, query("p=%ff"), want{400, "must be text in UTF-8"}},
		"no integer":     {Parameter{In: "query"}, integer, query("p=0x1"), want{400, "must be of the type integer"}},
		"a whole number": {Parameter{In: "query"}, integer, query("p=1.0"), want{204, `{"P":1}`}},
		"a fraction":     {Parameter{In: "query"}, integer, query("p=1.5"), want{400, "must be of the type integer"}},
		"a huge number":  {Parameter{In: "query"}, integer, query("p=1e999999999"), want{400, "must be of the type integer"}},
		"JSON":           {Parameter{In: "query"}, integer, query("p=%201"), want{400, "must be of the type integer"}},
		"null":           {Parameter{In: "query"}, integer, query("p=null"), want{400, "must be of the type integer"}},
		"text of digits": {Parameter{In: "query"}, text, query("p=01"), want{204, `{"P":"01"}`}},
		"a number":       {Parameter{In: "query"}, number, query("p=1.5e1"), want{204, `{"P":15}`}},
		"not a number":   {Parameter{In: "query"}, number, query("p=NaN"), want{400, "must be of the type number"}},
		"a boolean":      {Parameter{In: "query"}, boolean, query("p=true"), want{204, `{"P":true}`}},
		"another":        {Parameter{In: "query"}, boolean, query("p=1"), want{400, "must be of the type boolean"}},
		"a header": {Parameter{In: "header"}, text, func(r *events.APIGatewayV2HTTPRequest) {
			r.Headers = map[string]string{"P": "x"}
		}, want{204, `{"P":"x"}`}},
		"a list in a header": {Parameter{In: "header"}, list, func(r *events.APIGatewayV2HTTPRequest) {
			r.Headers = map[string]string{"p": "1, 2"}
		}, want{204, `{"P":[1,2]}`}},
	} {
		t.Run(name, func(t *testing.T) {
			c.parameter.Name, c.parameter.Field = "p", "P"
			var got string
			route := Route{Auth: IAM, Parameters: []Parameter{c.parameter}, Call: func(_ context.Context, in *Input) (Reply, error) {
				b, err := json.Marshal(in.values)
				got = string(b)
				return Reply{Status: 204, Schema: "reply"}, err
			}}
			request := signed("GET /a")
			if c.change != nil {
				c.change(&request)
			}
			required := ""
			if name == "no path" {
				required = `"P"`
			}
			schemas := `"request": {"type":"object","required":[` + required + `],"properties":{"P":` + c.schema + `}}, "reply": {"type":"object"}`
			response, _ := handle(t, project{}, schemas, route, request)
			if response.StatusCode != c.want.status || !strings.Contains(got+response.Body, c.want.values) {
				t.Errorf("status %d, method got %s, answer %s; want %+v", response.StatusCode, got, response.Body, c.want)
			}
		})
	}
}

func query(raw string) func(*events.APIGatewayV2HTTPRequest) {
	return func(r *events.APIGatewayV2HTTPRequest) { r.RawQueryString = raw }
}

func TestBodies(t *testing.T) {
	const schema = `{"type":"object","required":["a"],"properties":{"a":{"type":"string","maxLength":5},"n":{"type":"integer","default":7},"in":{"type":"object","minProperties":1,"properties":{"ids":{"type":"string"}}}}}`
	const kind = "application/json"
	for name, c := range map[string]struct {
		body, kind string
		encoded    bool
		optional   bool
		bytes      bool
		status     int
		want       string
	}{
		"fine":              {body: `{"a":"x"}`, kind: kind, status: 204, want: `{"Body":{"a":"x","n":7}}`},
		"with a charset":    {body: `{"a":"x"}`, kind: "Application/JSON; charset=UTF-8", status: 204},
		"base64":            {body: base64.StdEncoding.EncodeToString([]byte(`{"a":"x"}`)), kind: kind, encoded: true, status: 204, want: `"a":"x"`},
		"bad base64":        {body: `%%`, kind: kind, encoded: true, status: 400, want: "cannot be read"},
		"another charset":   {body: `{"a":"x"}`, kind: "application/json; charset=latin1", status: 400, want: "Content-Type"},
		"no type":           {body: `{"a":"x"}`, status: 400, want: "must be application/json"},
		"another type":      {body: `{"a":"x"}`, kind: "text/plain", status: 400, want: "must be application/json"},
		"a broken type":     {body: `{"a":"x"}`, kind: "secret;;=", status: 400, want: "must be application/json"},
		"missing":           {kind: kind, status: 400, want: "is missing"},
		"missing, optional": {optional: true, status: 204, want: `{}`},
		"null":              {body: "null", kind: kind, optional: true, status: 400, want: "must be of the type object"},
		"broken":            {body: `{"a":secret`, kind: kind, status: 400, want: "not valid JSON"},
		"other capitals":    {body: `{"A":"secret","a":"x"}`, kind: kind, status: 204, want: `{"Body":{"a":"x","n":7}}`},
		"capitals, after":   {body: `{"a":"x","A":"secret","in":{"ids":"y","IDS":"secret","Ids":1}}`, kind: kind, status: 204, want: `{"Body":{"a":"x","in":{"ids":"y"},"n":7}}`},
		"only unknown":      {body: `{"a":"x","in":{"other":"secret"}}`, kind: kind, status: 400, want: `"/in","detail":"must have at least 1 fields"`},
		"twice":             {body: `{"a":"secret","a":"x"}`, kind: kind, status: 204, want: `{"Body":{"a":"x","n":7}}`},
		"twice, last wrong": {body: `{"a":"x","a":"secret"}`, kind: kind, status: 400, want: `"/a"`},
		"a wrong value":     {body: `{"a":"secret"}`, kind: kind, status: 400, want: `"/a"`},
		"too large":         {body: strings.Repeat(" ", maxBody+1), kind: kind, status: 400, want: "too large"},
		"far too large":     {body: strings.Repeat(" ", 2*maxBody), kind: kind, encoded: true, status: 400, want: "too large"},
		"deep":              {body: strings.Repeat("[", 9000) + strings.Repeat("]", 9000), kind: kind, status: 400, want: "nested too deeply"},
		"bytes":             {body: "\xff\x00", kind: kind, bytes: true, status: 204, want: "\xff\x00"},
	} {
		t.Run(name, func(t *testing.T) {
			body := &Body{ContentType: kind, Required: !c.optional, Bytes: c.bytes}
			required := `"Body"`
			if c.optional || c.bytes {
				required = ""
			}
			schemas := `"request": {"type":"object","required":[` + required + `],"properties":{"Body":` + schema + `}}, "reply": {"type":"object"}`
			var got string
			route := Route{Auth: IAM, Body: body, Call: func(_ context.Context, in *Input) (Reply, error) {
				b, err := json.Marshal(in.values)
				got = string(b) + string(in.Bytes)
				return Reply{Status: 204, Schema: "reply"}, err
			}}
			request := signed("GET /a")
			request.Body, request.IsBase64Encoded, request.Headers = c.body, c.encoded, map[string]string{"content-type": c.kind}
			response, log := handle(t, project{}, schemas, route, request)
			if response.StatusCode != c.status || !strings.Contains(got+response.Body, c.want) || strings.HasPrefix(c.want, "{") && got != c.want {
				t.Errorf("status %d, method got %s, answer %s; want %d and %s", response.StatusCode, got, response.Body, c.status, c.want)
			}
			if strings.Contains(response.Body+log+got, "secret") {
				t.Errorf("a value of the caller's was kept: %s\n%s\n%s", response.Body, log, got)
			}
		})
	}
}

// The check is of the float64 that the method gets, and not of the number as sent.
func TestANumberIsCheckedAsTheMethodGetsIt(t *testing.T) {
	number := func(more string) string { return `{"type":"number",` + more + `}` }
	least := number(`"minimum":9007199254740993`)
	for name, c := range map[string]struct {
		schema, body string
		status       int
		want         string
	}{
		"rounded below the least":  {least, `9007199254740993`, 400, ""},
		"above the least":          {least, `9007199254740994`, 204, `9.007199254740994e+15`},
		"rounded to an outer edge": {number(`"exclusiveMaximum":1`), `0.99999999999999999999`, 400, ""},
		"a plain fraction":         {number(`"minimum":0.1,"multipleOf":0.1`), `0.1`, 204, `0.1`},
		"or null":                  {`{"anyOf":[` + least + `,{"type":"null"}]}`, `9007199254740993`, 400, ""},
		"in a list":                {`{"type":"array","items":` + least + `}`, `[9007199254740993]`, 400, ""},
		"in a field":               {`{"type":"object","properties":{"a":` + least + `}}`, `{"a":9007199254740993}`, 400, ""},
		"in a map":                 {`{"type":"object","additionalProperties":` + least + `}`, `{"a":9007199254740993}`, 400, ""},
		"an integer":               {`{"type":"integer","minimum":9007199254740993}`, `9007199254740993`, 204, `9007199254740993`},
	} {
		t.Run(name, func(t *testing.T) {
			var got string
			route := Route{Auth: IAM, Body: &Body{ContentType: "application/json"}, Call: func(_ context.Context, in *Input) (Reply, error) {
				b, err := json.Marshal(in.values)
				got = string(b)
				return Reply{Status: 204, Schema: "reply"}, err
			}}
			request := signed("GET /a")
			request.Body, request.Headers = c.body, map[string]string{"content-type": "application/json"}
			schemas := `"request": {"type":"object","properties":{"Body":` + c.schema + `}}, "reply": {"type":"object"}`
			response, _ := handle(t, project{}, schemas, route, request)
			if c.want != "" {
				c.want = `{"Body":` + c.want + `}`
			}
			if response.StatusCode != c.status || got != c.want {
				t.Errorf("status %d, method got %s; want %d and %s", response.StatusCode, got, c.status, c.want)
			}
		})
	}
}

func TestReplies(t *testing.T) {
	const schemas = `
		"list": {"type":"object","properties":{"Body":{"type":"array","items":{"type":"object","properties":{"tags":{"type":"object","additionalProperties":{}}}}}}},
		"text": {"type":"object","properties":{"Body":{"type":"string","maxLength":1}}},
		"none": {"type":"object","properties":{"XA":{"type":"string"},"XB":{"type":"string"},"XC":{"type":"integer"}}},
		"request": {"type":"object"}`
	type item struct {
		Tags map[string]string `json:"tags"`
	}
	text := "x"
	var none *string
	for name, c := range map[string]struct {
		reply   Reply
		body    string
		encoded bool
		log     string
	}{
		"nil list":     {Reply{Status: 200, ContentType: "application/json", Schema: "list", Body: []item(nil)}, `[]`, false, ""},
		"nil map":      {Reply{Status: 200, ContentType: "application/json", Schema: "list", Body: []item{{}}}, `[{"tags":{}}]`, false, ""},
		"bytes":        {Reply{Status: 200, Schema: "none", ContentType: "image/png", Bytes: []byte("\xff")}, "/w==", true, ""},
		"no body":      {Reply{Status: 200, Schema: "none", Headers: []Header{{"X-A", "XA", &text}, {"X-B", "XB", none}, {"X-C", "XC", 5}}}, "", false, ""},
		"a wrong body": {Reply{Status: 200, ContentType: "application/json", Schema: "text", Body: "secret"}, `"secret"`, false, "must have at most 1 characters"},
	} {
		t.Run(name, func(t *testing.T) {
			got, log := handle(t, project{}, schemas, Route{Auth: IAM, Call: func(context.Context, *Input) (Reply, error) { return c.reply, nil }}, signed("GET /a"))
			if got.StatusCode != 200 || got.Body != c.body || got.IsBase64Encoded != c.encoded || got.Headers["content-type"] != c.reply.ContentType {
				t.Errorf("%+v", got)
			}
			if !strings.Contains(log, c.log) || c.log == "" && log != "" || strings.Contains(log, "secret") {
				t.Errorf("log: %s", log)
			}
			if name == "no body" {
				if _, there := got.Headers["x-b"]; there || got.Headers["x-a"] != "x" || got.Headers["x-c"] != "5" {
					t.Errorf("headers: %v", got.Headers)
				}
			}
		})
	}
}

// Some types of Go have a nil of their own, so an optional header of theirs is no pointer.
func TestAHeaderThatIsNotSetIsNotSent(t *testing.T) {
	type named []byte
	for name, c := range map[string]struct {
		value any
		want  string
		there bool
	}{
		"bytes":           {[]byte("hi"), "aGk=", true},
		"empty bytes":     {[]byte{}, "", true},
		"no bytes":        {[]byte(nil), "", false},
		"no named bytes":  {named(nil), "", false},
		"no list":         {[]string(nil), "", false},
		"no map":          {map[string]string(nil), "", false},
		"no JSON":         {json.RawMessage(nil), "", false},
		"nothing":         {nil, "", false},
		"an unset number": {(*int)(nil), "", false},
	} {
		t.Run(name, func(t *testing.T) {
			reply := Reply{Status: 200, Schema: "reply", Headers: []Header{{"X-A", "XA", c.value}}}
			schemas := `"request": {"type":"object"}, "reply": {"type":"object","properties":{"XA":{"type":"string","contentEncoding":"base64"}}}`
			got, log := handle(t, project{}, schemas, Route{Auth: IAM, Call: func(context.Context, *Input) (Reply, error) { return reply, nil }}, signed("GET /a"))
			if text, there := got.Headers["x-a"]; got.StatusCode != 200 || text != c.want || there != c.there || log != "" {
				t.Errorf("%+v, log %s", got, log)
			}
		})
	}
}

func TestOptional(t *testing.T) {
	type change struct {
		Note Optional[string] `json:"note,omitzero"`
	}
	for text, want := range map[string]change{`{}`: {}, `{"note":null}`: {Null[string]()}, `{"note":"a"}`: {Some("a")}} {
		var got change
		if err := json.Unmarshal([]byte(text), &got); err != nil {
			t.Fatal(err)
		}
		if got.Note.Present != want.Note.Present || (got.Note.Value == nil) != (want.Note.Value == nil) {
			t.Errorf("%s: %+v", text, got)
		}
		if b, _ := json.Marshal(want); string(b) != text {
			t.Errorf("%s becomes %s", text, b)
		}
	}
}

// Whatever a caller sends, the dispatcher answers, and shows nothing of a panic.
func FuzzHandle(f *testing.F) {
	const schemas = `"reply": {"type":"object"}, "request": {"type":"object","properties":{"P":{"type":"integer","minimum":-9223372036854775808,"maximum":9223372036854775807},"Body":{
		"type":"object","required":["a"],"properties":{"a":{"type":"array","uniqueItems":true,"items":{"type":"number","multipleOf":0.1}},"t":{"type":"string","format":"date-time"},
		"m":{"type":"object","additionalProperties":{"type":"string","pattern":"^a+$"}}}}}}`
	route := Route{Auth: IAM, Request: "request", Parameters: []Parameter{{Name: "p", In: "query", Field: "P"}}, Body: &Body{ContentType: "application/json"},
		Call: func(_ context.Context, in *Input) (Reply, error) {
			var to struct {
				P    *int64
				Body *struct {
					A []float64
					T *time.Time
					M map[string]string
				}
			}
			return Reply{Status: 204, Schema: "reply"}, in.Decode(&to)
		}}
	f.Add("p=1", `{"a":[1,1.0]}`, "application/json", false)
	f.Add("p=%", `{"a":[1e400],"t":"2026-01-01T00:00:00Z"}`, "a/b;", true)
	slog.SetDefault(slog.New(slog.DiscardHandler))
	d, err := New(project{}, defs(schemas), map[string]Route{"GET /a": route}, nil)
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, query, body, kind string, encoded bool) {
		request := signed("GET /a")
		request.RawQueryString, request.Body, request.IsBase64Encoded, request.Headers = query, body, encoded, map[string]string{"content-type": kind}
		got, err := d.Handle(context.Background(), request)
		if err != nil || got.StatusCode != 204 && got.StatusCode != 400 {
			t.Fatalf("%+v, %v", got, err)
		}
	})
}

// AWS puts the stage canary in front of the path, and the function does not see that. Any other path stays as it is.
func TestTheFunctionSeesTheSamePathAtBothStages(t *testing.T) {
	var got *Input
	route := Route{Name: "a", Auth: IAM, Raw: func(_ context.Context, in *Input) (events.APIGatewayV2HTTPResponse, error) {
		got = in
		return events.APIGatewayV2HTTPResponse{StatusCode: 200}, nil
	}}
	for _, tt := range []struct{ stage, path, want string }{
		{"canary", "/canary/a/b%20c", "/a/b%20c"}, {"canary", "/canary", "/"}, {"canary", "/canary/", "/"}, {"canary", "/canary/canary/a", "/canary/a"},
		{"canary", "/canaryx/a", "/canaryx/a"}, {"canary", "/a", "/a"}, {"canary", "", ""},
		{"$default", "/canary/a", "/canary/a"}, {"$default", "/a", "/a"}, {"", "/canary/a", "/canary/a"},
	} {
		got = nil
		request := signed("GET /a")
		request.RequestContext.Stage, request.RawPath, request.RequestContext.HTTP.Path = tt.stage, tt.path, tt.path
		if reply, log := handle(t, project{}, plain, route, request); reply.StatusCode != 200 || got == nil || got.Event.RawPath != tt.want || got.Event.RequestContext.HTTP.Path != tt.want {
			t.Errorf("%+v: %+v %+v\n%s", tt, reply, got, log)
		}
	}
}
