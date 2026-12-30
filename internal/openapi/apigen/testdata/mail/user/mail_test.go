package mail

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/events"

	api "example.com/m/rdk-managed/api/mail"
)

func request(routeKey string) events.APIGatewayV2HTTPRequest {
	var r events.APIGatewayV2HTTPRequest
	r.RouteKey = routeKey
	r.RequestContext.HTTP.Method, _, _ = strings.Cut(routeKey, " ")
	r.RequestContext.AccountID = "111122223333"
	r.RequestContext.Authorizer = &events.APIGatewayV2HTTPRequestContextAuthorizerDescription{
		IAM: &events.APIGatewayV2HTTPRequestContextAuthorizerIAMDescription{UserARN: "arn:aws:sts::111122223333:assumed-role/reader/session"},
	}
	r.Headers = map[string]string{"content-type": "application/json"}
	return r
}

// send returns the answer, what the method got, and what was logged.
func send(t *testing.T, r events.APIGatewayV2HTTPRequest) (events.APIGatewayV2HTTPResponse, any, string) {
	t.Helper()
	var log bytes.Buffer
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
	h := &Handler{}
	d, err := api.New(h)
	if err != nil {
		t.Fatal(err)
	}
	out, err := d.Handle(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	return out, h.last, log.String()
}

// Anyone can read the document, and no method of the Handler has a part in it.
func TestTheDocument(t *testing.T) {
	r := request("GET /openapi.json")
	r.RequestContext.Authorizer = nil
	out, last, log := send(t, r)
	var doc struct {
		Info  struct{ Title string }
		Paths map[string]any
	}
	if err := json.Unmarshal([]byte(out.Body), &doc); err != nil || out.StatusCode != 200 || out.Headers["content-type"] != "application/json" || doc.Info.Title != "Mail" || len(doc.Paths) != 6 || strings.Contains(out.Body, "x-rdk") {
		t.Errorf("%v: %+v", err, out)
	}
	if last != nil || log != "" {
		t.Errorf("a method ran: %+v\n%s", last, log)
	}
}

func TestListThreads(t *testing.T) {
	r := request("GET /threads")
	r.RawQueryString = "label=inbox&state=open&state=on%20hold&after=2026-01-02T03:04:05Z"
	r.Headers["x-request-id"] = "123e4567-e89b-12d3-a456-426614174000"
	out, last, log := send(t, r)
	got := last.(api.ListThreadsRequest)
	if got.Caller.Role != "reader" || got.Label != "inbox" || got.Limit != 50 || len(got.State) != 2 || got.State[1] != api.StateOnHold ||
		!got.After.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) || *got.XRequestId != r.Headers["x-request-id"] {
		t.Errorf("request: %+v", got)
	}
	want := `{"threads":[{"archived":null,"from":{"email":"a@example.com","name":null},"id":"t1","labels":[],` +
		`"parent":{"archived":null,"from":{"email":"b@example.com"},"id":"t0","labels":[]},"replies":[],"state":"open"}]}`
	if out.StatusCode != 200 || out.Body != want || out.Headers["x-total"] != "1" || out.Headers["x-next"] != "n1" || log != "" {
		t.Errorf("answer: %+v\nlog: %s", out, log)
	}
	r.RawQueryString = "label=none&limit=5"
	out, last, _ = send(t, r)
	if out.StatusCode != 404 || out.Body != `{"code":7,"text":"no such label"}` || last.(api.ListThreadsRequest).Limit != 5 {
		t.Errorf("answer: %+v", out)
	}
}

func TestModifyThreads(t *testing.T) {
	r := request("POST /threads:modify")
	r.Body = `{"ids":["a","b"],"action":"add","note":null,"raw":"aGk=","options":{"extra":{"x":[1]}}}`
	out, last, _ := send(t, r)
	got := last.(api.ModifyThreadsRequest).Body
	if out.StatusCode != 200 || out.Body != `{"changed":2}` || got.Action != api.ChangeActionAdd || got.Priority != api.ChangePriority0 ||
		!got.Note.Present || got.Note.Value != nil || got.Score != nil || string(got.Raw) != "hi" || !got.Options.Quiet || string(got.Options.Extra) != `{"x":[1]}` {
		t.Errorf("answer %+v, request %+v", out, got)
	}
	for id, want := range map[string]int{"conflict": 409, "wrong-range": 500, "another-reply": 500, "error": 500, "panic": 500, "nothing": 500, "nil-pointer": 500} {
		r.Body = `{"ids":["` + id + `"],"action":"add"}`
		out, _, log := send(t, r)
		if out.StatusCode != want || strings.Contains(out.Body, "secret") || (want == 500) != (log != "") {
			t.Errorf("%s: %+v\nlog: %s", id, out, log)
		}
		if want == 500 && out.Body != `{"status":500,"title":"Internal Server Error"}` {
			t.Errorf("%s: %s", id, out.Body)
		}
	}
}

func TestRefusedRequests(t *testing.T) {
	for name, c := range map[string]struct {
		key, query, body string
		path             map[string]string
		want             []string // the names of the values that are wrong
	}{
		"query":        {"GET /threads", "limit=secret&state=secret&after=secret", "", nil, []string{"after", "label", "limit", "state/0"}},
		"path":         {"GET /threads/{thread_id}/messages/{number}", "", "", map[string]string{"thread_id": "SECRET", "number": "-1"}, []string{"number", "thread_id"}},
		"body":         {"POST /threads:modify", "", `{"ids":["secret","secret"],"action":"secret","note":"secret secret","score":1,"options":5}`, nil, []string{"/action", "/ids", "/note", "/options", "/score"}},
		"more fields":  {"POST /threads:modify", "", `{"ids":["a"],"action":"add","secret":1}`, nil, []string{""}},
		"too many":     {"POST /threads:modify", "", `{"ids":["a","b","c","d"],"action":"add"}`, nil, []string{"/ids"}},
		"no JSON":      {"POST /threads:modify", "", `secret`, nil, nil},
		"no body":      {"POST /threads:modify", "", ``, nil, nil},
		"nested":       {"POST /threads:modify", "", strings.Repeat("[", 100000), nil, nil},
		"broken query": {"GET /threads", "label=%secret", "", nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			r := request(c.key)
			r.RawQueryString, r.Body, r.PathParameters = c.query, c.body, c.path
			out, last, log := send(t, r)
			var problem struct {
				Status int
				Errors []struct{ In, Name, Detail string }
			}
			if err := json.Unmarshal([]byte(out.Body), &problem); err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, e := range problem.Errors {
				names = append(names, e.Name)
			}
			if out.StatusCode != 400 || problem.Status != 400 || strings.Join(names, " ") != strings.Join(c.want, " ") || out.Headers["content-type"] != "application/problem+json" {
				t.Errorf("answer: %+v, want %q", out, c.want)
			}
			if last != nil {
				t.Error("the method was called")
			}
			if strings.Contains(strings.ToLower(out.Body+log), "secret") || log == "" {
				t.Errorf("a value was shown, or nothing was logged:\n%s\n%s", out.Body, log)
			}
		})
	}
}

func TestTheOtherCalls(t *testing.T) {
	r := request("GET /threads/{thread_id}/messages/{number}")
	r.PathParameters = map[string]string{"thread_id": "t1", "number": "0"}
	out, _, _ := send(t, r)
	if body, _ := base64.StdEncoding.DecodeString(out.Body); string(body) != "From: \xff" || !out.IsBase64Encoded || out.Headers["content-type"] != "message/rfc822" {
		t.Errorf("getMessage: %+v", out)
	}

	r = request("ANY /echo")
	r.RequestContext.HTTP.Method = "PATCH"
	r.Body = `{"a":12345678901234567890}`
	out, last, _ := send(t, r)
	if out.Body != r.Body || last.(api.EchoRequest).Method != "PATCH" {
		t.Errorf("echo: %+v", out)
	}

	r = request("GET /files/{path+}")
	r.PathParameters = map[string]string{"path": "a/b"}
	out, _, _ = send(t, r)
	if body, _ := base64.StdEncoding.DecodeString(out.Body); string(body) != "reader a/b" {
		t.Errorf("files: %+v", out)
	}
	r.RequestContext.Authorizer = nil
	if out, _, _ = send(t, r); out.StatusCode != 403 {
		t.Errorf("files with no caller: %+v", out)
	}

	// Its method is still the one that rdk seeded.
	r = request("PUT /threads/{thread_id}/messages/{number}")
	r.PathParameters = map[string]string{"thread_id": "t1", "number": "0"}
	r.Headers["content-type"] = "message/rfc822"
	r.Body = "From: a"
	if out, _, _ = send(t, r); out.StatusCode != 501 {
		t.Errorf("putMessage: %+v", out)
	}
	if out, _, _ = send(t, request("GET /elsewhere")); out.StatusCode != 404 {
		t.Errorf("a call of another function: %+v", out)
	}
}
