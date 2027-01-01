package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A whole project with tests that run all the time: what rdk writes compiles and does nothing among the
// project's other tests, the build program makes a zip of it for Lambda, and the function passes and fails
// as it should.
func TestScheduledTestsEndToEnd(t *testing.T) {
	t.Parallel()
	work := projectThatBuilds(t, "scheduled-tests")
	if out := mustGo(t, work, nil, "test", "-v", "./scheduled-tests/..."); strings.Count(out, "--- SKIP") != 4 || strings.Contains(out, "--- PASS") {
		t.Errorf("with nothing deployed, some test ran:\n%s", out)
	}
	mustGo(t, work, nil, "run", "./rdk-managed/build")
	function := nativeTests(t, work, "health")

	// An API whose functions are not written yet, one that lets anybody in, and one that refuses the tests' role.
	const asItIs, open, shut = 0, 1, 2
	var mode, asked atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		signed := strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=ASIAFAKE/")
		if mode.Load() == shut || mode.Load() == asItIs && !signed {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"message":"Forbidden"}`)
			return
		}
		w.WriteHeader(http.StatusNotImplemented)
		_, _ = io.WriteString(w, `{"title":"not implemented"}`)
	}))
	defer server.Close()

	const passed = "TestCoreGetStartupAnswers, TestCoreGetStartupRefusesUnsigned, TestCoreModifyThreadsRefusesUnsigned"
	for _, tt := range []struct {
		name        string
		mode        int32
		environment string
		answer      string // the start of what Lambda gets
		says        string // in the answer or the log
		asked       int32
	}{
		{"all is well", asItIs, "dev", "response", "the tests passed in dev: " + passed + ". Skipped: TestCoreModifyThreadsAnswers", 3},
		{"and in production", asItIs, "prod", "response", "the tests passed in prod: " + passed, 3},
		{"anybody gets in", open, "dev", "error", "found something wrong in dev: TestCoreGetStartupRefusesUnsigned, TestCoreModifyThreadsRefusesUnsigned.", 3},
		// Not tried again for two minutes, as after a deployment: the run would end before it says what is wrong.
		{"the role is refused", shut, "dev", "error", "found something wrong in dev: TestCoreGetStartupAnswers.", 3},
	} {
		mode.Store(tt.mode)
		asked.Store(0)
		answer, log := oneRun(t, function, "RDK_API_CORE_URL="+server.URL, tt.environment)
		if !strings.HasPrefix(answer, tt.answer+" ") || !strings.Contains(answer+log, tt.says) || asked.Load() != tt.asked {
			t.Errorf("%s: the API was asked %d times, and Lambda gets %s\n%s", tt.name, asked.Load(), answer, log)
		}
		if strings.Contains(log, "SECRET-FAKE") || strings.Contains(log, "TOKEN-FAKE") || strings.Contains(log, "\x16") {
			t.Errorf("%s: the log has a secret, or Go's own marks:\n%s", tt.name, log)
		}
	}
}

// The same for a site, which a function asks for its front page as anybody can.
func TestScheduledTestsOfASiteEndToEnd(t *testing.T) {
	t.Parallel()
	work := projectThatBuilds(t, "scheduled-tests-site")
	if out := mustGo(t, work, nil, "test", "-v", "./scheduled-tests/..."); strings.Count(out, "--- SKIP") != 1 || strings.Contains(out, "--- PASS") {
		t.Errorf("with nothing deployed, some test ran:\n%s", out)
	}
	mustGo(t, work, nil, "run", "./rdk-managed/build")
	function := nativeTests(t, work, "health")

	var status, asked atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if r.URL.Path != "/" || r.Header.Get("Authorization") != "" {
			t.Errorf("it asks for %s, with Authorization %q", r.URL, r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(int(status.Load()))
	}))
	defer server.Close()
	for _, tt := range []struct {
		status      int32
		environment string
		answer      string // the start of what Lambda gets
		says        string // in the answer or the log
	}{
		{http.StatusOK, "prod", "response", "the tests passed in prod: TestSiteOpens"},
		{http.StatusForbidden, "prod", "error", "the CDN may not read its bucket"},
		{http.StatusNotFound, "dev", "error", "found something wrong in dev: TestSiteOpens."},
		{http.StatusServiceUnavailable, "dev", "error", "the status is 503, and not 200"},
	} {
		status.Store(tt.status)
		asked.Store(0)
		answer, log := oneRun(t, function, "RDK_SITE_SITE_URL="+server.URL, tt.environment)
		if !strings.HasPrefix(answer, tt.answer+" ") || !strings.Contains(answer+log, tt.says) || asked.Load() != 1 {
			t.Errorf("%d: the site was asked %d times, and Lambda gets %s\n%s", tt.status, asked.Load(), answer, log)
		}
	}
}

// nativeTests unpacks the zip of a definition, checks that its programs are for Lambda, and puts the same
// programs for this computer in their place.
func nativeTests(t *testing.T, work, name string) string {
	t.Helper()
	raw := mustRead(t, filepath.Join(work, ".rdk", "build", name+".zip"))
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.CopyFS(dir, z); err != nil {
		t.Fatal(err)
	}
	var programs []struct{ Package, Program string }
	if err := json.Unmarshal(mustRead(t, filepath.Join(dir, "tests.json")), &programs); err != nil {
		t.Fatal(err)
	}
	if len(programs) != 1 || programs[0].Package != "scheduled-tests/"+name {
		t.Fatalf("the zip lists %+v", programs)
	}
	for file, pkg := range map[string]string{"bootstrap": "", programs[0].Program: "./" + programs[0].Package} {
		program := filepath.Join(dir, filepath.FromSlash(file))
		// An ELF file for AArch64, which the header says in its bytes 18 and 19.
		if b := mustRead(t, program); len(b) < 20 || string(b[:4]) != "\x7fELF" || b[18] != 0xb7 || b[19] != 0 {
			t.Errorf("%s is no program for Lambda", file)
		}
		if err := os.Remove(program); err != nil {
			t.Fatal(err)
		}
		if pkg == "" {
			mustGo(t, work, nil, "build", "-tags", "lambda.norpc", "-o", program, "./rdk-managed/testrunner")
		} else {
			mustGo(t, work, nil, "test", "-c", "-o", program, pkg)
		}
	}
	return dir
}

// oneRun starts the function as Lambda does, and returns "response" or "error" with what it answered, and its log.
// address is the variable with what the tests ask.
func oneRun(t *testing.T, dir, address, environment string) (answer, log string) {
	t.Helper()
	answers, next := make(chan string, 1), make(chan struct{}, 1)
	next <- struct{}{}
	runtime := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			select {
			case <-next:
				w.Header().Set("Lambda-Runtime-Aws-Request-Id", "r")
				w.Header().Set("Lambda-Runtime-Deadline-Ms", fmt.Sprint(time.Now().Add(2*time.Minute).UnixMilli()))
				_, _ = io.WriteString(w, `{}`)
			case <-r.Context().Done():
			}
			return
		}
		b, _ := io.ReadAll(r.Body)
		w.WriteHeader(http.StatusAccepted)
		answers <- strings.TrimPrefix(r.URL.Path, "/2018-06-01/runtime/invocation/r/") + " " + string(b)
	}))
	defer runtime.Close()
	ctx, stop := context.WithTimeout(context.Background(), 2*time.Minute)
	defer stop()
	cmd := exec.CommandContext(ctx, filepath.Join(dir, "bootstrap"))
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.Env = []string{
		"AWS_LAMBDA_RUNTIME_API=" + strings.TrimPrefix(runtime.URL, "http://"), "AWS_LAMBDA_FUNCTION_NAME=demo-dev-health", "_HANDLER=bootstrap", "LAMBDA_TASK_ROOT=" + dir,
		"AWS_REGION=ap-southeast-2", "AWS_ACCESS_KEY_ID=ASIAFAKE", "AWS_SECRET_ACCESS_KEY=SECRET-FAKE", "AWS_SESSION_TOKEN=TOKEN-FAKE",
		"RDK_DEPLOY_TESTS=yes", "RDK_SCHEDULED_TESTS=yes", "RDK_ENVIRONMENT=" + environment, "RDK_ENVIRONMENT_TYPE=" + environment, address,
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	select {
	case answer = <-answers:
	case <-ctx.Done():
	}
	stop()
	_ = cmd.Wait() // it was killed
	if answer == "" {
		t.Fatalf("the function never answered:\n%s", out.String())
	}
	return answer, out.String()
}
