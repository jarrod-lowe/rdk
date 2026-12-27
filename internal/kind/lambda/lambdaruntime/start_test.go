package lambdaruntime

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

type tooLong struct{ words int }

func (e tooLong) Error() string { return fmt.Sprintf("%d words\nare \"too\" many", e.words) }

// TestMain is also a whole function, when a test starts this program as one.
func TestMain(m *testing.M) {
	if os.Getenv("RDK_TEST_FUNCTION") == "" {
		os.Exit(m.Run())
	}
	Start(func(context.Context) (Handler[string, string], error) {
		return echo{func(_ context.Context, in string) (string, error) {
			switch in {
			case "typed":
				return "", tooLong{9}
			case "wrapped":
				return "", fmt.Errorf("save: %w", errors.New("denied"))
			case "panic":
				panic("lost")
			case "log":
				log.Print(`{"errorMessage":"mine"}`)
			}
			return in, nil
		}}, nil
	})
}

// invokeForReal runs the function under Lambda's runtime API, one invocation for each
// payload, and returns its log and what the callers got.
func invokeForReal(t *testing.T, payloads ...string) (logged []map[string]any, answers []string) {
	t.Helper()
	var mu sync.Mutex
	next := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if !strings.HasSuffix(r.URL.Path, "/next") {
			b, _ := io.ReadAll(r.Body)
			answers = append(answers, string(b))
			w.WriteHeader(http.StatusAccepted)
			return
		}
		if next == len(payloads) {
			w.WriteHeader(http.StatusGone) // the function stops
			return
		}
		next++
		w.Header().Set("Lambda-Runtime-Aws-Request-Id", fmt.Sprintf("req-%d", next))
		w.Header().Set("Lambda-Runtime-Deadline-Ms", fmt.Sprint(time.Now().Add(time.Minute).UnixMilli()))
		w.Header().Set("Lambda-Runtime-Trace-Id", "Root=1-01020304-05060708090a0b0c0d0e0f10;Parent=0102030405060708;Sampled=0")
		_, _ = io.WriteString(w, payloads[next-1])
	}))
	defer api.Close()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0])
	cmd.Env = append(os.Environ(), "RDK_TEST_FUNCTION=yes", "AWS_LAMBDA_RUNTIME_API="+strings.TrimPrefix(api.URL, "http://"), "AWS_LAMBDA_FUNCTION_NAME=f")
	out, _ := cmd.Output() // it always ends with an error, when there is nothing more to do
	lines := bufio.NewScanner(bytes.NewReader(out))
	for lines.Scan() {
		var line map[string]any
		if err := json.Unmarshal(lines.Bytes(), &line); err != nil {
			t.Fatalf("a log line is not JSON: %s", lines.Text())
		}
		logged = append(logged, line)
	}
	if len(logged) == 0 {
		t.Fatal("the function did not say why it stopped")
	}
	return logged[:len(logged)-1], answers
}

// An error that the handler returns is logged once, as an error and with the ids, and the
// caller gets what the Lambda library makes of it.
func TestAReturnedErrorIsLoggedOnceAsAnError(t *testing.T) {
	logged, answers := invokeForReal(t, `"typed"`, `"wrapped"`, `"wrapped"`, `"fine"`)
	wantAnswers := []string{
		`{"errorMessage":"9 words\nare \"too\" many","errorType":"tooLong"}`,
		`{"errorMessage":"save: denied","errorType":"wrapError"}`,
		`{"errorMessage":"save: denied","errorType":"wrapError"}`,
		`"fine"`,
	}
	if strings.Join(answers, "|") != strings.Join(wantAnswers, "|") {
		t.Errorf("the callers got\n%s\nwant\n%s", strings.Join(answers, "\n"), strings.Join(wantAnswers, "\n"))
	}
	want := []string{"9 words\nare \"too\" many", "save: denied", "save: denied"}
	if len(logged) != len(want) {
		t.Fatalf("%d lines, want %d: %v", len(logged), len(want), logged)
	}
	for i, line := range logged {
		if line["level"] != "ERROR" || line["error"] != want[i] || line["request_id"] != fmt.Sprintf("req-%d", i+1) ||
			line["trace_id"] != "0102030405060708090a0b0c0d0e0f10" {
			t.Errorf("line %d is %v", i, line)
		}
	}
}

// What goes wrong outside the handler's own code, and a panic, only the Lambda library
// knows of. Its line stays, as an error. A line of the function's own stays as it is.
func TestWhatTheLibraryLogsIsKept(t *testing.T) {
	logged, answers := invokeForReal(t, `"log"`, `{"not": "a string"}`, `"panic"`)
	if len(logged) != 3 || len(answers) != 3 {
		t.Fatalf("lines %v, answers %v", logged, answers)
	}
	for i, want := range []struct{ level, text string }{{"INFO", "mine"}, {"ERROR", "cannot unmarshal"}, {"ERROR", "lost"}} {
		if msg, _ := logged[i]["msg"].(string); logged[i]["level"] != want.level || !strings.Contains(msg, want.text) {
			t.Errorf("line %d is %v, want %s with %q", i, logged[i], want.level, want.text)
		}
	}
	if !strings.Contains(answers[2], `"stackTrace"`) {
		t.Errorf("the panic's caller got %s", answers[2])
	}
}

// A handler may log in its own way. The library's lines then go there, unchanged.
func TestAnotherLoggerIsLeftAlone(t *testing.T) {
	old := log.Writer()
	t.Cleanup(func() { log.SetOutput(old) })
	var buf bytes.Buffer
	log.SetOutput(&buf)
	invoke, err := prepare(context.Background(), func(context.Context) (Handler[string, string], error) {
		return echo{func(context.Context, string) (string, error) { return "", errors.New("boom") }}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := invoke(context.Background(), "x"); err == nil || log.Writer() != io.Writer(&buf) {
		t.Errorf("err = %v, or the log's writer changed", err)
	}
}
