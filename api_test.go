package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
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

// apiProject has an API with two functions. The second has limits.
var apiProject = map[string]string{
	"go.mod":           "module example.com/limited\n\ngo 1.26\n",
	"rdk/config.yaml":  "kind: config\nname: demo\n",
	"rdk/uploads.yaml": "kind: s3-bucket\nname: uploads\ndescription: d\n",
	"rdk/web.yaml":     "kind: http-api\nname: web\ndescription: d\nopenapi: api/openapi.yaml\n",
	"rdk/core.yaml":    "kind: dynamodb-table\nname: core\ndescription: d\n",
	"rdk/mail.yaml":    "kind: lambda\nname: mail\ndescription: d\n",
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
  /{rest+}:
    x-amazon-apigateway-any-method: { operationId: other, x-rdk-function: my-files }
components:
  schemas:
    Threads: { type: object, required: [names], properties: { names: { type: array, items: { type: string } } } }
  securitySchemes: { aws: { type: http, scheme: aws4-hmac-sha256, x-rdk-auth: iam } }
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
		if role != "" {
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
		event("GET /files/{name}", `{"name": "1"}`, "", "reader"))
	check(answers, []want{
		{200, `{"names":["a,b","c","reader"]}`}, {400, `"in":"query","name":"tags/0"`}, {501, "not implemented"}, {403, "not allowed"}, {404, "no such call"},
	})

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
