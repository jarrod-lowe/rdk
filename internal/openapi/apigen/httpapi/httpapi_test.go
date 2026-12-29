package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/aws/aws-lambda-go/events"
)

const account = "111122223333"

func signed(routeKey string) events.APIGatewayV2HTTPRequest {
	var r events.APIGatewayV2HTTPRequest
	r.RouteKey = routeKey
	r.RequestContext.AccountID = account
	r.RequestContext.Authorizer = &events.APIGatewayV2HTTPRequestContextAuthorizerDescription{
		IAM: &events.APIGatewayV2HTTPRequestContextAuthorizerIAMDescription{UserARN: "arn:aws:sts::" + account + ":assumed-role/reader/chosen-by-caller"},
	}
	return r
}

type project struct{ problem func(Problem) ProblemReply }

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

func handle(t *testing.T, p project, route Route, request events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, string) {
	t.Helper()
	var out events.APIGatewayV2HTTPResponse
	log := logged(t, func() {
		var err error
		if out, err = New(p, Types{}, map[string]Route{"GET /a": route}).Handle(context.Background(), request); err != nil {
			t.Errorf("Handle returned the error %v", err)
		}
	})
	return out, log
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

// A route that lost its check, in AWS or in the code, answers nobody.
func TestACallWithoutACheckedCallerIsRefused(t *testing.T) {
	ok := func(context.Context, *Input) (Reply, error) { return Reply{Status: 204}, nil }
	raw := func(context.Context, events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, error) {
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
		"another check":   {Route{Auth: "token", Call: ok}, signed("GET /a"), 403},
	} {
		if got, _ := handle(t, project{}, c.route, c.request); got.StatusCode != c.want {
			t.Errorf("%s: status %d, want %d", name, got.StatusCode, c.want)
		}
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
		"an error":        {fail(func() (Reply, error) { return Reply{}, errors.New("table secret-table is gone") }), 500, "secret-table"},
		"a panic":         {fail(func() (Reply, error) { panic("secret-panic") }), 500, "secret-panic"},
		"not implemented": {fail(func() (Reply, error) { return Reply{}, ErrNotImplemented }), 501, "not implemented"},
		"a wrong status":  {fail(func() (Reply, error) { return Reply{Status: 404, Range: 5}, nil }), 500, "status 404"},
		"no JSON": {fail(func() (Reply, error) {
			return Reply{Status: 200, ContentType: "application/json", Schema: &Schema{Type: Any}, Body: func() {}}, nil
		}), 500, "cannot be JSON"},
		"a line break": {fail(func() (Reply, error) {
			return Reply{Status: 200, Headers: []Header{{Name: "X-A", Value: "a\r\nb: c"}}}, nil
		}), 500, "line break"},
	} {
		t.Run(name, func(t *testing.T) {
			got, log := handle(t, project{}, c.route, signed("GET /a"))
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
		got, _ := handle(t, project{c.problem}, route, signed("GET /a"))
		if got.StatusCode != 500 || got.Body != c.body || got.Headers["content-type"] != c.kind {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestAnUnknownRouteIsNotFound(t *testing.T) {
	for _, key := range []string{"GET /b", "$default", ""} {
		if got, _ := handle(t, project{}, Route{}, signed(key)); got.StatusCode != 404 {
			t.Errorf("%q: status %d", key, got.StatusCode)
		}
	}
}

func TestParameters(t *testing.T) {
	list := &Schema{Type: Array, Items: &Schema{Type: Integer}}
	type want struct {
		status int
		values string // what the method got, or what was wrong
	}
	for name, c := range map[string]struct {
		parameter Parameter
		change    func(*events.APIGatewayV2HTTPRequest)
		want      want
	}{
		"path":             {Parameter{In: "path", Schema: &Schema{Type: String}}, func(r *events.APIGatewayV2HTTPRequest) { r.PathParameters = map[string]string{"p": "a%2F"} }, want{204, `{"P":"a%2F"}`}},
		"no path":          {Parameter{In: "path", Required: true, Schema: &Schema{Type: String}}, nil, want{400, "is missing"}},
		"query":            {Parameter{In: "query", Schema: &Schema{Type: String}}, query("p=a%2Cb+c"), want{204, `{"P":"a,b c"}`}},
		"twice":            {Parameter{In: "query", Schema: &Schema{Type: String}}, query("p=a&p=b"), want{400, "must be there once"}},
		"an empty text":    {Parameter{In: "query", Schema: &Schema{Type: String}}, query("p="), want{204, `{"P":""}`}},
		"an empty integer": {Parameter{In: "query", Schema: &Schema{Type: Integer}}, query("p="), want{400, "must be an integer"}},
		"optional":         {Parameter{In: "query", Schema: &Schema{Type: Integer}}, query("q=1"), want{204, `{}`}},
		"a default":        {Parameter{In: "query", Schema: &Schema{Type: Integer, Default: "5"}}, query("q=1"), want{204, `{"P":5}`}},
		"a default of 5.0": {Parameter{In: "query", Schema: &Schema{Type: Integer, Default: "5.0"}}, nil, want{204, `{"P":5}`}},
		"a list":           {Parameter{In: "query", Separate: true, Schema: list}, query("p=1&p=2"), want{204, `{"P":[1,2]}`}},
		"commas":           {Parameter{In: "query", Separate: true, Schema: list}, query("p=1,2"), want{400, "must be an integer"}},
		"a list in one":    {Parameter{In: "query", Schema: list}, query("p=1,2"), want{204, `{"P":[1,2]}`}},
		"joined by AWS": {Parameter{In: "query", Separate: true, Schema: list}, func(r *events.APIGatewayV2HTTPRequest) {
			r.QueryStringParameters = map[string]string{"p": "1,2"}
		}, want{204, `{"P":[1,2]}`}},
		"a broken query": {Parameter{In: "query", Schema: list}, query("p=%zz-secret"), want{400, "The query is not valid"}},
		"no UTF-8":       {Parameter{In: "query", Schema: &Schema{Type: String}}, query("p=%ff"), want{400, "must be text in UTF-8"}},
		"no integer":     {Parameter{In: "query", Schema: &Schema{Type: Integer}}, query("p=0x1"), want{400, "must be an integer"}},
		"a fraction":     {Parameter{In: "query", Schema: &Schema{Type: Integer}}, query("p=1.0"), want{400, "must be an integer"}},
		"a number":       {Parameter{In: "query", Schema: &Schema{Type: Number}}, query("p=1.5e1"), want{204, `{"P":1.5e1}`}},
		"not a number":   {Parameter{In: "query", Schema: &Schema{Type: Number}}, query("p=NaN"), want{400, "must be a number"}},
		"a boolean":      {Parameter{In: "query", Schema: &Schema{Type: Boolean}}, query("p=true"), want{204, `{"P":true}`}},
		"another":        {Parameter{In: "query", Schema: &Schema{Type: Boolean}}, query("p=1"), want{400, "must be a boolean"}},
		"a header": {Parameter{In: "header", Schema: &Schema{Type: String}}, func(r *events.APIGatewayV2HTTPRequest) {
			r.Headers = map[string]string{"P": "x"}
		}, want{204, `{"P":"x"}`}},
		"a list in a header": {Parameter{In: "header", Schema: list}, func(r *events.APIGatewayV2HTTPRequest) {
			r.Headers = map[string]string{"p": "1, 2"}
		}, want{204, `{"P":[1,2]}`}},
	} {
		t.Run(name, func(t *testing.T) {
			c.parameter.Name, c.parameter.Field = "p", "P"
			var got string
			route := Route{Auth: IAM, Parameters: []Parameter{c.parameter}, Call: func(_ context.Context, in *Input) (Reply, error) {
				b, err := json.Marshal(in.values)
				got = string(b)
				return Reply{Status: 204}, err
			}}
			request := signed("GET /a")
			if c.change != nil {
				c.change(&request)
			}
			response, _ := handle(t, project{}, route, request)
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
	schema := &Schema{Type: Object, Properties: []Property{{"a", true, &Schema{Type: String, MaxLength: Ptr(5)}}, {"n", false, &Schema{Type: Integer, Default: "7"}}}}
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
		"null":              {body: "null", kind: kind, optional: true, status: 400, want: "must be an object"},
		"broken":            {body: `{"a":secret`, kind: kind, status: 400, want: "not valid JSON"},
		"other capitals":    {body: `{"A":"secret","a":"x"}`, kind: kind, status: 204, want: `{"Body":{"a":"x","n":7}}`},
		"a wrong value":     {body: `{"a":"secret"}`, kind: kind, status: 400, want: `"/a"`},
		"too large":         {body: strings.Repeat(" ", maxBody+1), kind: kind, status: 400, want: "too large"},
		"far too large":     {body: strings.Repeat(" ", 2*maxBody), kind: kind, encoded: true, status: 400, want: "too large"},
		"deep":              {body: strings.Repeat("[", 9000) + strings.Repeat("]", 9000), kind: kind, status: 400, want: "nested too deeply"},
		"bytes":             {body: "\xff\x00", kind: kind, bytes: true, status: 204, want: "\xff\x00"},
	} {
		t.Run(name, func(t *testing.T) {
			body := &Body{ContentType: kind, Required: !c.optional, Schema: schema}
			if c.bytes {
				body.Schema = nil
			}
			var got string
			route := Route{Auth: IAM, Body: body, Call: func(_ context.Context, in *Input) (Reply, error) {
				b, err := json.Marshal(in.values)
				got = string(b) + string(in.Bytes)
				return Reply{Status: 204}, err
			}}
			request := signed("GET /a")
			request.Body, request.IsBase64Encoded, request.Headers = c.body, c.encoded, map[string]string{"content-type": c.kind}
			response, log := handle(t, project{}, route, request)
			if response.StatusCode != c.status || !strings.Contains(got+response.Body, c.want) {
				t.Errorf("status %d, method got %s, answer %s; want %d and %s", response.StatusCode, got, response.Body, c.status, c.want)
			}
			if strings.Contains(response.Body+log+got, "secret") {
				t.Errorf("a value of the caller's was kept: %s\n%s\n%s", response.Body, log, got)
			}
		})
	}
}

func TestReplies(t *testing.T) {
	list := &Schema{Type: Array, Items: &Schema{Type: Object, Properties: []Property{{"tags", true, &Schema{Type: Map, Items: &Schema{Type: Any}}}}}}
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
		"nil list":     {Reply{Status: 200, ContentType: "application/json", Schema: list, Body: []item(nil)}, `[]`, false, ""},
		"nil map":      {Reply{Status: 200, ContentType: "application/json", Schema: list, Body: []item{{}}}, `[{"tags":{}}]`, false, ""},
		"bytes":        {Reply{Status: 200, ContentType: "image/png", Bytes: []byte("\xff")}, "/w==", true, ""},
		"no body":      {Reply{Status: 200, Headers: []Header{{"X-A", &text, nil}, {"X-B", none, nil}, {"X-C", 5, nil}}}, "", false, ""},
		"a wrong body": {Reply{Status: 200, ContentType: "application/json", Schema: &Schema{Type: String, MaxLength: Ptr(1)}, Body: "secret"}, `"secret"`, false, "must have at most 1 character"},
	} {
		t.Run(name, func(t *testing.T) {
			got, log := handle(t, project{}, Route{Auth: IAM, Call: func(context.Context, *Input) (Reply, error) { return c.reply, nil }}, signed("GET /a"))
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
	schema := &Schema{Type: Object, Properties: []Property{{"a", true, &Schema{Type: Array, Unique: true, Items: &Schema{Type: Number}}}, {"t", false, &Schema{Type: String, Format: "date-time"}}}}
	route := Route{Auth: IAM, Parameters: []Parameter{{Name: "p", In: "query", Field: "P", Schema: &Schema{Type: Integer}}}, Body: &Body{ContentType: "application/json", Schema: schema},
		Call: func(_ context.Context, in *Input) (Reply, error) {
			var to struct {
				P    *int64
				Body *struct {
					A []float64
					T *string
				}
			}
			return Reply{Status: 204}, in.Decode(&to)
		}}
	f.Add("p=1", `{"a":[1,1.0]}`, "application/json", false)
	f.Add("p=%", `{"a":[1e400],"t":"2026-01-01T00:00:00Z"}`, "a/b;", true)
	slog.SetDefault(slog.New(slog.DiscardHandler))
	f.Fuzz(func(t *testing.T, query, body, kind string, encoded bool) {
		request := signed("GET /a")
		request.RawQueryString, request.Body, request.IsBase64Encoded, request.Headers = query, body, encoded, map[string]string{"content-type": kind}
		got, err := New(project{}, Types{}, map[string]Route{"GET /a": route}).Handle(context.Background(), request)
		if err != nil || got.StatusCode != 204 && got.StatusCode != 400 {
			t.Fatalf("%+v, %v", got, err)
		}
	})
}
