package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/generate"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// apiProject has an API with five functions. The second to the fourth have limits. The third takes
// login tokens, and the fourth has limits by what the path names. Anyone may call the fifth.
var apiProject = map[string]string{
	"go.mod":           "module example.com/limited\n\ngo 1.26\n",
	"rdk/config.yaml":  "kind: config\nname: demo\n",
	"rdk/uploads.yaml": "kind: s3-bucket\nname: uploads\ndescription: d\n",
	"rdk/web.yaml":     "kind: http-api\nname: web\ndescription: d\nopenapi: api/openapi.yaml\n",
	"rdk/core.yaml":    "kind: dynamodb-table\nname: core\ndescription: d\n",
	"rdk/mail.yaml":    "kind: lambda\nname: mail\ndescription: d\n",
	"rdk/clients.yaml": "kind: lambda\nname: clients\ndescription: d\n",
	"rdk/my-files.yaml": `kind: lambda
name: my-files
description: d
connections: { uploads: [{}], core: [{ rows: ["A#*"] }, { profile: read-only, rows: ["LOGIN#*"] }] }
limits:
  own-files:
    description: The folder of the role that calls
    values: { who: { from: caller.role } }
    allow: { uploads: [{ folder: "users/${who}" }] }
  one-account:
    description: One of the caller's accounts
    values: { account: { from: rows, in: core, partition: "LOGIN#${caller.role}", sort: "ACCT#${account}" } }
    allow: { core: [{ rows: ["A#${account}#*"] }] }
`,
	"rdk/intake.yaml": `kind: lambda
name: intake
description: d
connections: { uploads: [{}], core: [{ rows: ["A#*"] }, { profile: read-only, rows: ["ADDR#*"] }] }
limits:
  one-account:
    description: The account that the path names
    values: { account: { from: path.acct } }
    allow: { core: [{ rows: ["A#${account}#*"] }], uploads: [{ folder: "mail/${account}" }] }
  addresses:
    description: Who has an address
    allow: { core: [{ profile: read-only, rows: ["ADDR#*"] }] }
`,
	"rdk/people.yaml": `kind: user-pool
name: people
description: d
scopes: { api: Use the files }
clients:
  web: { description: d, return_to: ["https://app.example.com/callback"], log_out_to: ["https://app.example.com/"] }
`,
	"rdk/me.yaml": `kind: lambda
name: me
description: d
connections: { uploads: [{}] }
limits:
  own-files:
    description: The folder of the person who is logged in
    values: { who: { from: token.sub } }
    allow: { uploads: [{ folder: "people/${who}" }] }
`,
	"api/openapi.yaml": `openapi: 3.1.0
info: { title: t, version: "1" }
x-rdk-function: mail
security: [{ aws: [] }]
paths:
  /threads:
    get:
      operationId: listThreads
      parameters: [{ name: tags, in: query, schema: { type: array, items: { type: string, maxLength: 5 } } }]
      responses: { "200": { description: d, content: { application/json: { schema: { $ref: "#/components/schemas/Threads" } } } } }
  /threads/{id}:
    get:
      operationId: getThread
      parameters: [{ name: id, in: path, required: true, schema: { type: string } }]
      responses: { "200": { description: d } }
  /files/{name}:
    get:
      operationId: getFile
      x-rdk-function: my-files
      parameters: [{ name: name, in: path, required: true, schema: { type: string } }]
      responses: { "200": { description: d, content: { text/plain: {} } } }
  /types/{type}/accounts/{acct}/messages:prepare:
    post:
      operationId: prepareMessage
      x-rdk-function: intake
      parameters: [{ name: type, in: path, required: true, schema: { type: string } }, { name: acct, in: path, required: true, schema: { type: string } }]
      responses: { "200": { description: d, content: { text/plain: {} } } }
  /types/{type}/addresses:resolve:
    post:
      operationId: resolveAddresses
      x-rdk-function: intake
      parameters: [{ name: type, in: path, required: true, schema: { type: string } }]
      responses: { "200": { description: d, content: { text/plain: {} } } }
  /types/{type}/{acct+}:
    x-amazon-apigateway-any-method: { operationId: otherOfType, x-rdk-function: intake }
  /{rest+}:
    x-amazon-apigateway-any-method: { operationId: other, x-rdk-function: my-files }
  /me:
    get:
      operationId: getMe
      x-rdk-function: me
      security: [{ login: [api] }]
      responses: { "200": { description: d, content: { text/plain: {} } } }
  /me/{path+}:
    x-amazon-apigateway-any-method: { operationId: myRest, x-rdk-function: me, security: [{ login: [api] }] }
  /clients/{name}:
    get:
      operationId: getClient
      x-rdk-function: clients
      security: [{ anyone: [] }]
      parameters: [{ name: name, in: path, required: true, schema: { type: string, maxLength: 5 } }]
      responses: { "200": { description: d, content: { text/plain: {} } } }
components:
  schemas:
    Threads: { type: object, required: [names], properties: { names: { type: array, items: { type: string } } } }
  securitySchemes:
    aws: { type: http, scheme: aws4-hmac-sha256, x-rdk-auth: iam }
    login: { type: http, scheme: bearer, x-rdk-auth: token, x-rdk-user-pool: people }
    anyone: { type: http, scheme: none, x-rdk-auth: open, description: An app needs this before anyone can log in }
`,
}

// A whole project with an API, from its definitions to functions that Lambda has started and
// that get events as API Gateway sends them. The user writes the methods and nothing else.
func TestAnAPIEndToEnd(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("the launcher is for Linux")
	}
	work := t.TempDir()
	writeFiles(t, work, apiProject)
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	run := func() apply.Result {
		t.Helper()
		result, err := apply.Run(store, "golden")
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	run()
	defs, _, err := parse.Dir(store, apply.DefsDir)
	if err != nil {
		t.Fatal(err)
	}
	get := []string{"get"}
	for _, r := range generate.GoRequires(defs) {
		get = append(get, r.Path+"@"+r.Version)
	}
	mustGo(t, work, nil, get...)
	mustGo(t, work, nil, "mod", "tidy")
	mustGo(t, work, nil, "vet", "./...") // with the handlers as rdk seeds them

	writeFiles(t, work, map[string]string{
		"handlers/mail/list_threads_call.go": `package mail

import (
	"context"

	api "example.com/limited/rdk-managed/api/mail"
)

func (h *Handler) ListThreads(_ context.Context, request api.ListThreadsRequest) (api.ListThreadsReply, error) {
	return api.ListThreads200{Body: api.Threads{Names: append(request.Tags, request.Caller.Role)}}, nil
}
`,
		"handlers/my-files/get_file_call.go": `package myfiles

import (
	"context"
	"strings"

	api "example.com/limited/rdk-managed/api/my-files"
	"example.com/limited/rdk-managed/lambda/my-files/limits"
)

func (h *Handler) GetFile(ctx context.Context, request api.GetFileRequest, caller limits.Limits) (api.GetFileReply, error) {
	cfg, err := caller.OwnFiles(ctx)
	if account, ok := strings.CutPrefix(request.Name, "account-"); ok {
		cfg, err = caller.OneAccount(ctx, account)
	}
	if err != nil {
		return nil, err
	}
	c, err := cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return nil, err
	}
	return api.GetFile200{Body: []byte(c.AccessKeyID + " " + request.Name)}, nil
}
`,
		"handlers/intake/prepare_message_call.go": `package intake

import (
	"context"

	api "example.com/limited/rdk-managed/api/intake"
	"example.com/limited/rdk-managed/lambda/intake/limits"
)

func (h *Handler) PrepareMessage(ctx context.Context, request api.PrepareMessageRequest, caller limits.Limits) (api.PrepareMessageReply, error) {
	cfg, err := caller.OneAccount(ctx)
	if err != nil {
		return nil, err
	}
	c, err := cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return nil, err
	}
	return api.PrepareMessage200{Body: []byte(c.AccessKeyID + " " + request.Acct)}, nil
}
`,
		"handlers/intake/resolve_addresses_call.go": `package intake

import (
	"context"

	api "example.com/limited/rdk-managed/api/intake"
	"example.com/limited/rdk-managed/lambda/intake/limits"
)

func (h *Handler) ResolveAddresses(ctx context.Context, request api.ResolveAddressesRequest, caller limits.Limits) (api.ResolveAddressesReply, error) {
	cfg, err := caller.Addresses(ctx)
	if request.Type == "mistaken" {
		cfg, err = caller.OneAccount(ctx) // no path of this call names one
	}
	if err != nil {
		return nil, err
	}
	c, err := cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return nil, err
	}
	return api.ResolveAddresses200{Body: []byte(c.AccessKeyID)}, nil
}
`,
		"handlers/intake/other_of_type_call.go": `package intake

import (
	"context"

	"github.com/aws/aws-lambda-go/events"

	"example.com/limited/rdk-managed/lambda/intake/limits"
)

func (h *Handler) OtherOfType(ctx context.Context, _ events.APIGatewayV2HTTPRequest, caller limits.Limits) (events.APIGatewayV2HTTPResponse, error) {
	_, err := caller.OneAccount(ctx) // the rest of the path is no account
	return events.APIGatewayV2HTTPResponse{StatusCode: 200}, err
}
`,
		"handlers/clients/get_client_call.go": `package clients

import (
	"context"

	api "example.com/limited/rdk-managed/api/clients"
)

func (h *Handler) GetClient(_ context.Context, request api.GetClientRequest) (api.GetClientReply, error) {
	return api.GetClient200{Body: []byte("client " + request.Name)}, nil
}
`,
		"handlers/me/get_me_call.go": `package me

import (
	"context"
	"time"

	api "example.com/limited/rdk-managed/api/me"
	"example.com/limited/rdk-managed/lambda/me/limits"
)

func (h *Handler) GetMe(ctx context.Context, request api.GetMeRequest, caller limits.Limits) (api.GetMeReply, error) {
	cfg, err := caller.OwnFiles(ctx)
	if err != nil {
		return nil, err
	}
	c, err := cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return nil, err
	}
	who := request.Caller
	return api.GetMe200{Body: []byte(c.AccessKeyID + " " + who.Issuer + " " + who.Subject + " " + who.Client + " " + who.LoggedInAt.UTC().Format(time.RFC3339))}, nil
}
`,
	})
	for _, w := range run().Warnings {
		if w.Code != diag.CodeNoEnvironments {
			t.Errorf("after everything that rdk asks for, it still says: %+v", w)
		}
	}
	// What the pipeline's check runs: go-test.sh.
	mustGo(t, work, nil, "vet", "./...")
	mustGo(t, work, nil, "mod", "tidy", "-diff")
	mustGo(t, work, nil, "test", "-race", "./...")
	mustGo(t, work, nil, "run", "./rdk-managed/build")

	event := func(route, path, query, role string) string {
		method, _, _ := strings.Cut(route, " ")
		if method == "ANY" {
			method = "PUT"
		}
		who := ""
		if strings.HasPrefix(role, "{") { // what is in a token
			who = `, "authorizer": {"jwt": {"claims": ` + role + `, "scopes": null}}`
		} else if role != "" {
			who = `, "authorizer": {"iam": {"userArn": "arn:aws:sts::111122223333:assumed-role/` + role + `/alice@example.com"}}`
		}
		return fmt.Sprintf(`{"version": "2.0", "routeKey": %q, "rawPath": "/x", "rawQueryString": %q, "headers": {"host": "h"}, "pathParameters": %s,
			"requestContext": {"accountId": "111122223333", "http": {"method": %q}%s}, "isBase64Encoded": false}`, route, query, path, method, who)
	}
	type want struct {
		status int
		body   string
	}
	check := func(answers []string, wants []want) {
		t.Helper()
		for i, w := range wants {
			var got struct {
				StatusCode      int
				Body            string
				IsBase64Encoded bool
			}
			if err := json.Unmarshal([]byte(answers[i]), &got); err != nil || got.StatusCode != w.status || !strings.Contains(got.Body, w.body) || strings.Contains(got.Body, "secret") {
				t.Errorf("answer %d is %s, want %+v", i, answers[i], w)
			}
		}
	}

	bin := t.TempDir()
	mustGo(t, work, nil, "build", "-tags", "lambda.norpc", "-o", filepath.Join(bin, "bootstrap"), "./rdk-managed/lambda/mail")
	answers, _ := runFunction(t, bin, nil,
		event("GET /threads", "null", "tags=a%2Cb&tags=c", "reader"),
		event("GET /threads", "null", "tags=secret", "reader"),
		event("GET /threads/{id}", `{"id": "1"}`, "", "reader"),
		event("GET /threads", "null", "", ""),
		event("GET /files/{name}", `{"name": "1"}`, "", "reader"),
		event("GET /openapi.json", "null", "", ""))
	check(answers, []want{
		{200, `{"names":["a,b","c","reader"]}`}, {400, `"in":"query","name":"tags/0"`}, {501, "not implemented"}, {403, "not allowed"}, {404, "no such call"},
		{200, `"operationId": "listThreads"`},
	})
	published, err := os.ReadFile(filepath.Join(work, "rdk-managed/openapi/web.json"))
	var given struct{ Body string }
	if err != nil || json.Unmarshal([]byte(answers[5]), &given) != nil || given.Body != string(published) || strings.Contains(given.Body, "x-") {
		t.Errorf("%v: anyone gets %s, and the file is\n%s", err, answers[5], published)
	}

	bin = t.TempDir()
	mustGo(t, work, nil, "build", "-tags", "lambda.norpc", "-o", filepath.Join(bin, "bootstrap"), "./rdk-managed/launcher")
	mustGo(t, work, nil, "build", "-tags", "lambda.norpc", "-o", filepath.Join(bin, "function"), "./rdk-managed/lambda/my-files")
	answers, asked := runFunction(t, bin, map[string][]string{"LOGIN#reader": {"ACCT#1"}},
		event("GET /files/{name}", `{"name": "a"}`, "", "reader"),
		event("GET /files/{name}", `{"name": "a"}`, "", ""),
		event("ANY /{rest+}", `{"rest": "a/b"}`, "", "reader"),
		event("GET /files/{name}", `{"name": "account-1"}`, "", "reader"),
		event("GET /files/{name}", `{"name": "account-2"}`, "", "reader"))
	check(answers, []want{
		{200, "TElNSVRFRC0xIGE="}, {403, "not allowed"}, {501, "not implemented"}, // LIMITED-1 a
		{200, base64.StdEncoding.EncodeToString([]byte("LIMITED-2 account-1"))}, {500, ""}, // the id is not the caller's
	})
	// Which accounts a caller has is read once for each request, after AWS has said who it is.
	for i, want := range []string{"Query LOGIN#reader", "demo-dev-uploads/users/reader/", "Query LOGIN#reader", "Query LOGIN#reader", `"A#1#*"`, "Query LOGIN#reader"} {
		if len(asked) != 6 || !strings.Contains(asked[i], want) {
			t.Fatalf("AWS was asked %q", asked)
		}
	}

	bin = t.TempDir()
	mustGo(t, work, nil, "build", "-tags", "lambda.norpc", "-o", filepath.Join(bin, "bootstrap"), "./rdk-managed/launcher")
	mustGo(t, work, nil, "build", "-tags", "lambda.norpc", "-o", filepath.Join(bin, "function"), "./rdk-managed/lambda/me")
	token := func(use, scope string) string {
		return `{"iss": "https://issuer.example.com/pool", "sub": "person-1", "client_id": "app-1", "token_use": "` + use + `", "scope": "` + scope + `", "auth_time": "1790000000", "username": "secret"}`
	}
	answers, asked = runFunction(t, bin, nil,
		event("GET /me", "null", "", token("access", "openid demo/api")),
		event("GET /me", "null", "", token("access", "openid demo/apis")),
		event("GET /me", "null", "", token("id", "openid demo/api")),
		event("GET /me", "null", "", "reader"),
		event("GET /me", "null", "", ""),
		event("ANY /me/{path+}", `{"path": "a/b"}`, "", token("access", "demo/api")),
		event("ANY /me/{path+}", `{"path": "a/b"}`, "", token("access", "openid")),
		// The route of such a call in an API for web pages, which has one for each method.
		event("PATCH /me/{path+}", `{"path": "a/b"}`, "", token("access", "demo/api")),
		event("PATCH /me/{path+}", `{"path": "a/b"}`, "", token("access", "openid")))
	check(answers, []want{
		{200, base64.StdEncoding.EncodeToString([]byte("LIMITED-1 https://issuer.example.com/pool person-1 app-1 2026-09-21T14:13:20Z"))},
		{403, "not allowed"}, {403, "not allowed"}, {403, "not allowed"}, {403, "not allowed"}, {501, "not implemented"}, {403, "not allowed"}, {501, "not implemented"}, {403, "not allowed"},
	})
	if len(asked) != 1 || !strings.Contains(asked[0], "demo-dev-uploads/people/person-1/") {
		t.Errorf("AWS was asked %q", asked)
	}

	// Anyone may make an open call, and AWS says nothing of who does. The request is still checked
	// against the document, and no other call is open.
	anyones := t.TempDir()
	mustGo(t, work, nil, "build", "-tags", "lambda.norpc", "-o", filepath.Join(anyones, "bootstrap"), "./rdk-managed/lambda/clients")
	answers, _ = runFunction(t, anyones, nil,
		event("GET /clients/{name}", `{"name": "web"}`, "", ""),
		event("GET /clients/{name}", `{"name": "web"}`, "", "reader"),
		event("GET /clients/{name}", `{"name": "too-long"}`, "", ""),
		event("GET /threads", "null", "", ""),
		event("GET /openapi.json", "null", "", ""))
	check(answers, []want{
		{200, base64.StdEncoding.EncodeToString([]byte("client web"))}, {200, base64.StdEncoding.EncodeToString([]byte("client web"))},
		{400, `"in":"path","name":"name"`}, {404, "no such call"}, {404, "no such call"},
	})

	// If the function for logins has the first call, it answers with the document, and still asks AWS nothing.
	writeFiles(t, work, map[string]string{"api/openapi.yaml": strings.Replace(apiProject["api/openapi.yaml"], "paths:\n", `paths:
  /first:
    get: { operationId: getFirst, x-rdk-function: me, security: [{ login: [api] }], responses: { "204": { description: d } } }
`, 1)})
	run()
	mustGo(t, work, nil, "build", "-tags", "lambda.norpc", "-o", filepath.Join(bin, "function"), "./rdk-managed/lambda/me")
	answers, asked = runFunction(t, bin, nil, event("GET /openapi.json", "null", "", ""), event("GET /first", "null", "", ""))
	check(answers, []want{{200, `"operationId": "getFirst"`}, {403, "not allowed"}})
	if len(asked) > 0 {
		t.Errorf("AWS was asked %q for the document", asked)
	}

	bin = t.TempDir()
	mustGo(t, work, nil, "build", "-tags", "lambda.norpc", "-o", filepath.Join(bin, "bootstrap"), "./rdk-managed/launcher")
	mustGo(t, work, nil, "build", "-tags", "lambda.norpc", "-o", filepath.Join(bin, "function"), "./rdk-managed/lambda/intake")
	const prepare, resolve = "POST /types/{type}/accounts/{acct}/messages:prepare", "POST /types/{type}/addresses:resolve"
	answers, asked = runFunction(t, bin, nil,
		event(prepare, `{"type": "email", "acct": "a"}`, "", "receive"),
		event(prepare, `{"type": "email", "acct": "b"}`, "", "receive"),
		event(prepare, `{"type": "email", "acct": "a"}`, "", "receive"),
		event(resolve, `{"type": "email"}`, "", "receive"),
		event(resolve, `{"type": "mistaken"}`, "", "receive"),
		event("ANY /types/{type}/{acct+}", `{"type": "email", "acct": "a"}`, "", "receive"),
		event(prepare, `{"type": "email", "acct": "*"}`, "", "receive"),
		event(prepare, `{"type": "email", "acct": "a#STATE"}`, "", "receive"),
		event(prepare, `{"type": "email", "acct": "../a"}`, "", "receive"),
		event(prepare, `{"type": "email", "acct": "a"}`, "", token("access", "demo/api")),
		event(prepare, `{"type": "email", "acct": "a"}`, "", ""))
	key := func(text string) string { return base64.StdEncoding.EncodeToString([]byte(text)) }
	check(answers, []want{
		{200, key("LIMITED-1 a")}, {200, key("LIMITED-2 b")}, {200, key("LIMITED-1 a")}, // each account's own, used again
		{200, key("LIMITED-3")}, {500, ""}, {500, ""},
		{403, "not allowed"}, {403, "not allowed"}, {403, "not allowed"}, {403, "not allowed"}, {403, "not allowed"},
	})
	for i, want := range [][2]string{{`"A#a#*"`, "demo-dev-uploads/mail/a/"}, {`"A#b#*"`, "demo-dev-uploads/mail/b/"}, {`"ADDR#*"`, ""}} {
		if len(asked) != 3 || !strings.Contains(asked[i], want[0]) || !strings.Contains(asked[i], want[1]) || i == 2 && strings.Contains(asked[i], "A#") {
			t.Fatalf("AWS was asked %q", asked)
		}
	}

	// With a call taken away, the compiler refuses the method that is left, as rdk said.
	writeFiles(t, work, map[string]string{"api/openapi.yaml": strings.Replace(apiProject["api/openapi.yaml"], "operationId: listThreads", "operationId: threads", 1)})
	said := fmt.Sprint(run().Warnings)
	if !strings.Contains(said, "api.ListThreadsRequest") || strings.Contains(said, "get_thread_call") {
		t.Errorf("rdk says %s", said)
	}
	if out, err := goTool(t, work, nil, "vet", "./handlers/mail"); err == nil || !strings.Contains(out, "undefined: api.ListThreadsRe") {
		t.Errorf("the compiler says %v, %s", err, out)
	}
}
