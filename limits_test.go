package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/generate"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// limitedProject has two functions with limits: one for an API, and one with an input of its
// own.
var limitedProject = map[string]string{
	"go.mod":           "module example.com/limited\n\ngo 1.26\n",
	"rdk/config.yaml":  "kind: config\nname: demo\n",
	"rdk/uploads.yaml": "kind: s3-bucket\nname: uploads\ndescription: d\n",
	"rdk/files.yaml": `kind: lambda
name: files
description: d
input: { aws: APIGatewayV2HTTPRequest }
output: { aws: APIGatewayV2HTTPResponse }
connections: { uploads: [{}] }
limits:
  own-files:
    description: The caller's own folder
    values: { user: { from: token.sub } }
    allow: { uploads: [{ folder: "users/${user}" }] }
`,
	"rdk/jobs.yaml": `kind: lambda
name: jobs
description: d
input: { type: Job }
output: { type: Done }
connections: { uploads: [{}] }
limits:
  one-job:
    description: The job's own folder
    values: { id: { from: input.jobId } }
    allow: { uploads: [{ profile: read-only, folder: "jobs/${id}" }] }
  report:
    description: Where reports go
    values: { id: { from: input.jobId } }
    allow: { uploads: [{ profile: write-only, folder: "reports/${id}" }] }
`,
}

// showing is a handler that answers with the credentials that it has, for the limit files.
const showing = `package files

import (
	"context"
	"encoding/json"
	"os"
	"strings"

	"github.com/aws/aws-lambda-go/events"

	"example.com/limited/rdk-managed/lambda/files/limits"
)

type Handler struct{}

var early = strings.Join(os.Environ(), "\n")

func New(context.Context) (*Handler, error) { return &Handler{}, nil }

func (h *Handler) Handle(ctx context.Context, in events.APIGatewayV2HTTPRequest, caller limits.Limits) (events.APIGatewayV2HTTPResponse, error) {
	cfg, err := caller.OwnFiles(ctx)
	if err != nil {
		return events.APIGatewayV2HTTPResponse{}, err
	}
	c, err := cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return events.APIGatewayV2HTTPResponse{}, err
	}
	body, err := json.Marshal(map[string]string{"key": c.AccessKeyID, "environment": early})
	return events.APIGatewayV2HTTPResponse{StatusCode: 200, Body: string(body)}, err
}
`

// A whole project, from its definitions to a function that Lambda has started: nothing here
// is rdk's own code in another place than a user has it. Only Lambda and STS are not real.
func TestAFunctionWithLimitsEndToEnd(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("the launcher is for Linux")
	}
	work := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		p := filepath.Join(work, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range limitedProject {
		write(name, body)
	}
	generateProject(t, work)

	get := []string{"get"}
	for _, r := range append((lambda.Kind{}).GoRequires(), (lambda.Kind{}).LimitGoRequires(false)...) {
		get = append(get, r.Path+"@"+r.Version)
	}
	mustGo(t, work, nil, get...)
	mustGo(t, work, nil, "mod", "tidy")
	mustGo(t, work, nil, "vet", "./...") // with the handlers as rdk seeds them

	// The definition names a field that the seeded type does not have: the project's tests
	// say so, before it is deployed.
	if out, err := goTool(t, work, nil, "test", "./..."); err == nil || !strings.Contains(out, `"jobId"`) || !strings.Contains(out, "one-job") {
		t.Fatalf("the project's tests give %v:\n%s", err, out)
	}
	write("handlers/jobs/job_type.go", "package jobs\n\ntype Job struct {\n\tID string `json:\"jobId\"`\n}\n")
	write("handlers/files/handler.go", showing)
	// What the pipeline's check runs: go-test.sh.
	mustGo(t, work, nil, "build", "-o", os.DevNull, "./...")
	mustGo(t, work, nil, "mod", "tidy", "-diff")
	mustGo(t, work, nil, "test", "-race", "./...")

	mustGo(t, work, nil, "run", "./rdk-managed/build")
	for _, name := range []string{"files", "jobs"} {
		b := mustRead(t, filepath.Join(work, ".rdk", "build", name+".zip"))
		zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
		if err != nil {
			t.Fatal(err)
		}
		if len(zr.File) != 2 || zr.File[0].Name != "bootstrap" || zr.File[1].Name != "function" {
			t.Errorf("%s.zip has %+v", name, zr.File)
		}
	}
	if zips, _ := filepath.Glob(filepath.Join(work, ".rdk", "build", "*.zip")); len(zips) != 2 {
		t.Errorf("the build made %v", zips)
	}

	// The same programs, for this machine.
	bin := t.TempDir()
	mustGo(t, work, nil, "build", "-tags", "lambda.norpc", "-o", filepath.Join(bin, "bootstrap"), "./rdk-managed/launcher")
	mustGo(t, work, nil, "build", "-tags", "lambda.norpc", "-o", filepath.Join(bin, "function"), "./rdk-managed/lambda/files")
	request := func(claims string) string {
		return `{"version": "2.0", "requestContext": {"accountId": "111122223333", "authorizer": {"jwt": {"claims": ` + claims + `}}}}`
	}
	answers, policies := runFunction(t, bin, nil, request(`{"sub": "alice"}`), request(`{}`), request(`{"sub": "al*"}`), request(`{"sub": "bob"}`))

	for i, user := range map[int]string{0: "alice", 3: "bob"} {
		var got struct {
			StatusCode int
			Body       string
		}
		var body struct{ Key, Environment string }
		if json.Unmarshal([]byte(answers[i]), &got) != nil || got.StatusCode != 200 || json.Unmarshal([]byte(got.Body), &body) != nil {
			t.Fatalf("%s gets %s", user, answers[i])
		}
		if want := "LIMITED-" + fmt.Sprint(i/3+1); body.Key != want {
			t.Errorf("%s has the credentials %q, want %q", user, body.Key, want)
		}
		if strings.Contains(body.Environment, "ROLE-KEY") || !strings.Contains(body.Environment, "UPLOADS_BUCKET_ARN=") {
			t.Errorf("the function's environment is\n%s", body.Environment)
		}
	}
	for _, i := range []int{1, 2} {
		if !strings.Contains(answers[i], `"statusCode":403`) || !strings.Contains(answers[i], `Forbidden`) || strings.Contains(answers[i], "al*") {
			t.Errorf("a caller who is refused gets %s", answers[i])
		}
	}
	if len(policies) != 2 {
		t.Fatalf("STS had %d calls, want 2: %v", len(policies), policies)
	}
	for i, user := range []string{"alice", "bob"} {
		if want := `"Resource":"arn:aws:s3:::demo-dev-uploads/users/` + user + `/*"`; !strings.Contains(policies[i], want) || !strings.Contains(policies[i], `{"s3:prefix":"users/`+user+`/*"}`) {
			t.Errorf("the policy for %s is %s", user, policies[i])
		}
	}
}

// rowsProject has a function whose callers have ids in a table, one with an input of its own, and
// one with other limits. All of them get the same runtime.
var rowsProject = map[string]string{
	"go.mod":          "module example.com/limited\n\ngo 1.26\n",
	"rdk/config.yaml": "kind: config\nname: demo\n",
	"rdk/core.yaml":   "kind: dynamodb-table\nname: core\ndescription: d\n",
	"rdk/files.yaml": `kind: lambda
name: files
description: d
input: { aws: APIGatewayV2HTTPRequest }
output: { aws: APIGatewayV2HTTPResponse }
connections: { core: [{ rows: ["A#*"] }, { profile: read-only, rows: ["LOGIN#*"] }] }
limits:
  one-account:
    description: One of the caller's accounts
    values: { account: { from: rows, in: core, partition: "LOGIN#${token.iss}#${token.sub}", sort: "ACCT#${account}" } }
    allow: { core: [{ rows: ["A#${account}#*"] }] }
  read-account:
    description: The same, to read
    values: { account: { from: rows, in: core, partition: "LOGIN#${token.iss}#${token.sub}", sort: "ACCT#${account}" } }
    allow: { core: [{ profile: read-only, rows: ["A#${account}#*"] }] }
`,
	"rdk/jobs.yaml": `kind: lambda
name: jobs
description: d
input: { type: Job }
output: { type: Done }
connections: { core: [{}] }
limits:
  one-part:
    description: One part of the job
    values: { part: { from: rows, in: core, partition: "JOB#${input.jobId}", sort: "PART#${part}" } }
    allow: { core: [{ rows: ["P#${part}"] }] }
`,
	"rdk/plain.yaml": `kind: lambda
name: plain
description: d
input: { type: Job }
output: { type: Done }
connections: { core: [{}] }
limits:
  own:
    description: The job's own row
    values: { id: { from: input.jobId } }
    allow: { core: [{ rows: ["JOB#${id}"] }] }
`,
	"handlers/files/handler.go": `package files

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/aws/aws-lambda-go/events"

	"example.com/limited/rdk-managed/lambda/files/limits"
)

type Handler struct{}

func New(context.Context) (*Handler, error) { return &Handler{}, nil }

func (h *Handler) Handle(ctx context.Context, in events.APIGatewayV2HTTPRequest, caller limits.Limits) (events.APIGatewayV2HTTPResponse, error) {
	out := map[string]any{"accounts": caller.Accounts()}
	cfg, err := caller.OneAccount(ctx, in.RawPath)
	switch {
	case errors.Is(err, limits.ErrRefused):
		out["refused"] = true
	case err != nil:
		return events.APIGatewayV2HTTPResponse{}, err
	default:
		c, err := cfg.Credentials.Retrieve(ctx)
		if err != nil {
			return events.APIGatewayV2HTTPResponse{}, err
		}
		out["key"] = c.AccessKeyID
	}
	body, err := json.Marshal(out)
	return events.APIGatewayV2HTTPResponse{StatusCode: 200, Body: string(body)}, err
}
`,
}

// The same for ids that are in a table.
func TestAFunctionWithIDsFromRowsEndToEnd(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("the launcher is for Linux")
	}
	work := t.TempDir()
	writeFiles(t, work, rowsProject)
	generateProject(t, work)
	get := []string{"get"}
	for _, r := range append((lambda.Kind{}).GoRequires(), (lambda.Kind{}).LimitGoRequires(true)...) {
		get = append(get, r.Path+"@"+r.Version)
	}
	mustGo(t, work, nil, get...)
	mustGo(t, work, nil, "mod", "tidy")
	mustGo(t, work, nil, "vet", "./...") // with the other handlers as rdk seeds them
	if out, err := goTool(t, work, nil, "test", "./..."); err == nil || !strings.Contains(out, `the value "input.jobId" of the partition key`) {
		t.Fatalf("the project's tests do not find that the input lacks a field: %v:\n%s", err, out)
	}
	for _, name := range []string{"jobs", "plain"} {
		writeFiles(t, work, map[string]string{"handlers/" + name + "/job_type.go": "package " + name + "\n\ntype Job struct {\n\tID string `json:\"jobId\"`\n}\n"})
	}
	mustGo(t, work, nil, "test", "./...")
	mustGo(t, work, nil, "run", "./rdk-managed/build")

	bin := t.TempDir()
	mustGo(t, work, nil, "build", "-tags", "lambda.norpc", "-o", filepath.Join(bin, "bootstrap"), "./rdk-managed/launcher")
	mustGo(t, work, nil, "build", "-tags", "lambda.norpc", "-o", filepath.Join(bin, "function"), "./rdk-managed/lambda/files")
	request := func(sub, account string) string {
		return `{"version": "2.0", "rawPath": "` + account + `", "requestContext": {"accountId": "111122223333", "authorizer": {"jwt": {"claims": {"iss": "i", "sub": "` + sub + `"}}}}}`
	}
	rows := map[string][]string{"LOGIN#i#alice": {"ACCT#2", "ACCT#1", "ACCT#1#NOTE"}, "LOGIN#i#bob": {"ACCT#3"}}
	answers, asked := runFunction(t, bin, rows, request("alice", "1"), request("alice", "3"), request("bob", "3"), request("eve", "1"), request("al#ice", "1"))
	for i, want := range []string{
		`{"accounts":["1","2"],"key":"LIMITED-1"}`, `{"accounts":["1","2"],"refused":true}`, `{"accounts":["3"],"key":"LIMITED-2"}`, `{"accounts":[],"refused":true}`, `{"message":"Forbidden"}`,
	} {
		var got struct {
			StatusCode int
			Body       string
		}
		status := map[bool]int{true: 403, false: 200}[i == 4]
		if err := json.Unmarshal([]byte(answers[i]), &got); err != nil || got.StatusCode != status || got.Body != want {
			t.Errorf("answer %d is %s, want %d with %s", i, answers[i], status, want)
		}
	}
	// One query for each call that is not refused before, although two limits use it.
	for i, want := range []string{"Query LOGIN#i#alice", `"A#1#*"`, "Query LOGIN#i#alice", "Query LOGIN#i#bob", `"A#3#*"`, "Query LOGIN#i#eve"} {
		if len(asked) != 6 || !strings.Contains(asked[i], want) {
			t.Fatalf("AWS was asked %q", asked)
		}
	}
}

// generateProject does what rdk apply does. There is no environment, as the pipeline's files
// need more of rdk apply.
func generateProject(t *testing.T, work string) {
	t.Helper()
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	defs, _, err := parse.Dir(store, apply.DefsDir)
	if err != nil {
		t.Fatal(err)
	}
	names, ds := apply.NameTable(defs, naming.Default{})
	graph, more := connect.Resolve(defs, connect.Names{Table: names})
	if err := connect.Error(append(ds, more...)); err != nil {
		t.Fatal(err)
	}
	set, err := generate.Build(defs, nil, graph, names, generate.Context{ModulePath: "example.com/limited"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Materialize(apply.ManagedDir, set); err != nil {
		t.Fatal(err)
	}
}

// runFunction starts the bootstrap in bin as Lambda does, and gives it the events, one by
// one. It returns the answers, and what AWS was asked: the policies for STS, and Query with the
// partition key for DynamoDB, which has the rows, by that key.
func runFunction(t *testing.T, bin string, rows map[string][]string, inputs ...string) (answers, policies []string) {
	t.Helper()
	return runCalledFunction(t, bin, "", rows, inputs...)
}

// runCalledFunction does so for a function that queues call, which is told of them: SQS then
// answers too, and what it is asked for is the key that signed it and the body.
func runCalledFunction(t *testing.T, bin, callers string, rows map[string][]string, inputs ...string) (answers, policies []string) {
	t.Helper()
	answers, policies = runFunctionRaw(t, bin, callers, rows, inputs...)
	for i, a := range answers {
		body, ok := strings.CutPrefix(a, "invocation/r/response ")
		if !ok {
			t.Fatalf("the function gave %s", a)
		}
		answers[i] = body
	}
	return answers, policies
}

// runFunctionRaw is runCalledFunction with each answer as Lambda gets it: "invocation/r/response" or
// "invocation/r/error", a space, and the body. After a panic the function ends, so that has to be the last input.
func runFunctionRaw(t *testing.T, bin, callers string, rows map[string][]string, inputs ...string) (answers, policies []string) {
	t.Helper()
	proxy, certificate, asked := fakeAWS(t, rows, callers != "")

	done := make(chan string, len(inputs)+1)
	next := make(chan string, len(inputs))
	for _, e := range inputs {
		next <- e
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			select {
			case event := <-next:
				w.Header().Set("Lambda-Runtime-Aws-Request-Id", "r")
				w.Header().Set("Lambda-Runtime-Deadline-Ms", fmt.Sprint(time.Now().Add(time.Minute).UnixMilli()))
				w.Header().Set("Lambda-Runtime-Trace-Id", "Root=1-5759e988-bd862e3fe1be46a994272793;Parent=53995c3f42cd8ad8;Sampled=0")
				_, _ = io.WriteString(w, event)
			case <-r.Context().Done():
			}
			return
		}
		b, _ := io.ReadAll(r.Body)
		w.WriteHeader(http.StatusAccepted)
		done <- strings.TrimPrefix(r.URL.Path, "/2018-06-01/runtime/") + " " + string(b)
	}))
	t.Cleanup(api.Close)

	ctx, stop := context.WithTimeout(context.Background(), time.Minute)
	defer stop()
	cmd := exec.CommandContext(ctx, filepath.Join(bin, "bootstrap"))
	var logs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	cmd.Env = []string{
		"AWS_LAMBDA_RUNTIME_API=" + strings.TrimPrefix(api.URL, "http://"), "AWS_REGION=ap-southeast-2",
		"AWS_LAMBDA_FUNCTION_NAME=demo-dev-files", "_HANDLER=bootstrap", "LAMBDA_TASK_ROOT=" + bin,
		"AWS_ACCESS_KEY_ID=ROLE-KEY", "AWS_SECRET_ACCESS_KEY=ROLE-KEY-SECRET", "AWS_SESSION_TOKEN=ROLE-KEY-TOKEN",
		"UPLOADS_BUCKET_ARN=arn:aws:s3:::demo-dev-uploads", "UPLOADS_BUCKET_NAME=demo-dev-uploads",
		"CORE_TABLE_ARN=arn:aws:dynamodb:ap-southeast-2:111122223333:table/demo-dev-core", "CORE_TABLE_NAME=demo-dev-core",
		"WORK_QUEUE_URL=https://sqs.ap-southeast-2.amazonaws.com/123456789012/demo-dev-work", "GO_QUEUE_URL=https://sqs.ap-southeast-2.amazonaws.com/123456789012/demo-dev-go",
		// Every call to AWS goes to the fake one, and none can leave this machine.
		"HTTPS_PROXY=" + proxy, "SSL_CERT_FILE=" + certificate,
	}
	if callers != "" {
		cmd.Env = append(cmd.Env, schema.CallersVariable+"="+callers)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	defer func() {
		stop() // which kills it
		<-ended
		if strings.Contains(logs.String(), "ROLE-KEY") || strings.Contains(logs.String(), "alice") {
			t.Errorf("the log has a secret or a caller's value:\n%s", logs.String())
		}
	}()
	for range inputs {
		select {
		case answer := <-done:
			answers = append(answers, answer)
		case err := <-ended:
			ended <- err
			select {
			case answer := <-done: // it answered first
				answers = append(answers, answer)
				continue
			default:
			}
			t.Fatalf("the function ended: %v\n%s", err, logs.String())
		}
	}
	close(asked)
	for p := range asked {
		policies = append(policies, p)
	}
	return answers, policies
}

// fakeAWS is an HTTPS proxy that is every host itself, and answers as STS, and as DynamoDB if
// there are rows, and as SQS if there are queues. It returns the file with its certificate, and what it is asked for.
func fakeAWS(t *testing.T, rows map[string][]string, queues bool) (proxy, certificate string, policies chan string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "fake"}, DNSNames: []string{"sts.ap-southeast-2.amazonaws.com", "dynamodb.ap-southeast-2.amazonaws.com", "sqs.ap-southeast-2.amazonaws.com"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certificate = filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(certificate, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	config := &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, MinVersion: tls.VersionTLS12}

	policies = make(chan string, 100)
	calls := 0
	answer := func(conn net.Conn) {
		defer func() { _ = conn.Close() }()
		in := bufio.NewReader(conn)
		for {
			r, err := http.ReadRequest(in)
			if err != nil {
				return
			}
			b, _ := io.ReadAll(r.Body)
			if r.Header.Get("X-Amz-Target") == "DynamoDB_20120810.Query" {
				body, partition := queryRows(b, rows)
				policies <- "Query " + partition
				if _, err := fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Type: application/x-amz-json-1.0\r\nContent-Length: %d\r\n\r\n%s", len(body), body); err != nil {
					return
				}
				continue
			}
			if r.Header.Get("X-Amz-Target") == "AmazonSQS.ChangeMessageVisibility" {
				_, key, _ := strings.Cut(r.Header.Get("Authorization"), "Credential=")
				key, _, _ = strings.Cut(key, "/")
				policies <- "SQS " + key + " " + string(b)
				if _, err := io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Type: application/x-amz-json-1.0\r\nContent-Length: 2\r\n\r\n{}"); err != nil {
					return
				}
				continue
			}
			if r.Header.Get("X-Amz-Target") == "AmazonSQS.SendMessage" {
				_, key, _ := strings.Cut(r.Header.Get("Authorization"), "Credential=")
				key, _, _ = strings.Cut(key, "/")
				policies <- "Sent " + key + " " + string(b)
				if _, err := io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Type: application/x-amz-json-1.0\r\nContent-Length: 17\r\n\r\n{\"MessageId\":\"m\"}"); err != nil {
					return
				}
				continue
			}
			form, _ := url.ParseQuery(string(b))
			calls++
			policies <- form.Get("Policy")
			body := fmt.Sprintf(`<GetScopedCredentialsResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetScopedCredentialsResult><Credentials>`+
				`<AccessKeyId>LIMITED-%d</AccessKeyId><SecretAccessKey>s</SecretAccessKey><SessionToken>t</SessionToken><Expiration>%s</Expiration>`+
				`</Credentials></GetScopedCredentialsResult></GetScopedCredentialsResponse>`, calls, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
			if _, err := fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Type: text/xml\r\nContent-Length: %d\r\n\r\n%s", len(body), body); err != nil {
				return
			}
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != "sts.ap-southeast-2.amazonaws.com:443" && (rows == nil || r.Host != "dynamodb.ap-southeast-2.amazonaws.com:443") && (!queues || r.Host != "sqs.ap-southeast-2.amazonaws.com:443") {
			t.Errorf("the function calls %s", r.Host)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\n\r\n")
		answer(tls.Server(conn, config))
	}))
	t.Cleanup(server.Close)
	return server.URL, certificate, policies
}

// queryRows answers a query, and says for which partition key.
func queryRows(request []byte, rows map[string][]string) (answer, partition string) {
	var q struct {
		ExpressionAttributeValues map[string]struct{ S string }
	}
	_ = json.Unmarshal(request, &q)
	partition = q.ExpressionAttributeValues[":partition"].S
	items := []map[string]map[string]string{}
	for _, sort := range rows[partition] {
		items = append(items, map[string]map[string]string{"SK": {"S": sort}})
	}
	b, _ := json.Marshal(map[string]any{"Items": items, "Count": len(items)})
	return string(b), partition
}
