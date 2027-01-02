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
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-lambda-go/lambda/messages"
	"go.opentelemetry.io/otel/trace"
)

type tooLong struct{ words int }

func (e tooLong) Error() string { return fmt.Sprintf("%d words\nare \"too\" many", e.words) }

// These two say something of their own to a JSON encoder, and to slog.
type marshals struct{}

func (marshals) Error() string                { return "marshals" }
func (marshals) MarshalJSON() ([]byte, error) { return []byte(`{}`), nil }

type logsItself struct{}

func (*logsItself) Error() string        { return "logs itself" }
func (*logsItself) LogValue() slog.Value { return slog.StringValue("hidden") }

// TestMain is also a whole function, when a test starts this program as one.
func TestMain(m *testing.M) {
	if os.Getenv("RDK_TEST_FUNCTION") == "" {
		os.Exit(m.Run())
	}
	Start(func(context.Context) (Handler[string, string], error) {
		return echo{func(ctx context.Context, in string) (string, error) {
			switch in {
			case "typed":
				return "", tooLong{9}
			case "wrapped":
				return "", fmt.Errorf("save: %w", errors.New("denied"))
			case "panic":
				panic("lost")
			case "log":
				log.Print(`{"errorMessage":"mine"}`)
			case "marshals":
				return "", marshals{}
			case "logs itself":
				return "", &logsItself{}
			case "not UTF-8":
				return "", errors.New("a\xffb")
			case "same text":
				log.Print("denied")
				log.Print(`{"errorMessage":"denied","errorType":"errorString"}`)
				return "", errors.New("denied")
			case "same panic":
				panic(errors.New("denied"))
			case "lambda's":
				return "", messages.InvokeResponse_Error{Message: "denied", Type: "Mine"}
			case "lambda's with a trace":
				return "", messages.InvokeResponse_Error{Message: "denied", Type: "Mine", StackTrace: []*messages.InvokeResponse_Error_StackFrame{{Path: "a.go", Line: 7, Label: "f"}}}
			case "flags":
				log.SetFlags(log.LstdFlags | log.Lshortfile)
				return "", errors.New("denied")
			case "levels":
				slog.DebugContext(ctx, "debug")
				slog.InfoContext(ctx, "info")
				slog.WarnContext(ctx, "warn")
				log.Print("the log package")
				span := trace.SpanFromContext(ctx)
				return fmt.Sprint(span.IsRecording(), " ", span.SpanContext().IsSampled()), nil
			case "parallel":
				time.Sleep(time.Millisecond)
				return "", errors.New("denied")
			}
			return in, nil
		}}, nil
	})
}

// invokeForReal runs the function under Lambda's runtime API, one invocation for each
// payload, and returns its log and what the callers got.
func invokeForReal(t *testing.T, payloads ...string) (logged []map[string]any, answers []string) {
	t.Helper()
	return invokeInParallel(t, 1, payloads...)
}

func invokeInParallel(t *testing.T, parallel int, payloads ...string) (logged []map[string]any, answers []string) {
	t.Helper()
	return invokeWith(t, parallel, nil, payloads...)
}

// invokeWith has more variables of the function's.
func invokeWith(t *testing.T, parallel int, variables []string, payloads ...string) (logged []map[string]any, answers []string) {
	t.Helper()
	var mu sync.Mutex
	answered := sync.NewCond(&mu)
	next := 0
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if !strings.HasSuffix(r.URL.Path, "/next") {
			b, _ := io.ReadAll(r.Body)
			answers = append(answers, string(b))
			answered.Broadcast()
			w.WriteHeader(http.StatusAccepted)
			return
		}
		if next == len(payloads) {
			for len(answers) < len(payloads) {
				answered.Wait()
			}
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
	cmd.Env = append(os.Environ(), "RDK_TEST_FUNCTION=yes", "AWS_LAMBDA_RUNTIME_API="+strings.TrimPrefix(api.URL, "http://"), "AWS_LAMBDA_FUNCTION_NAME=f",
		"OTEL_TRACES_SAMPLER=always_off", // there is nothing here to send a trace to
		fmt.Sprintf("AWS_LAMBDA_MAX_CONCURRENCY=%d", parallel))
	cmd.Env = append(cmd.Env, variables...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, _ := cmd.Output() // it always ends with an error, when there is nothing more to do
	if strings.Contains(stderr.String(), "DATA RACE") {
		t.Error(stderr.String())
	}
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
	if logged[len(logged)-1]["level"] == "INFO" { // why it stopped, which is not there with a higher level
		logged = logged[:len(logged)-1]
	}
	return logged, answers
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
	types := []string{"tooLong", "wrapError", "wrapError"}
	if len(logged) != len(want) {
		t.Fatalf("%d lines, want %d: %v", len(logged), len(want), logged)
	}
	for i, line := range logged {
		if line["level"] != "ERROR" || line["error"] != want[i] || line["error_type"] != types[i] || line["request_id"] != fmt.Sprintf("req-%d", i+1) ||
			line["trace_id"] != "0102030405060708090a0b0c0d0e0f10" {
			t.Errorf("line %d is %v", i, line)
		}
	}
}

// The library's line of a returned error is left out only if it is the same, byte for byte,
// as what is logged already. Every other line stays: a line too many is better than one that
// is lost.
func TestOnlyTheLibrarysCopyIsLeftOut(t *testing.T) {
	ours := func(message, errorType string) string { return "ERROR " + message + " " + errorType }
	theirs := func(level, msg string) string { return level + " " + msg }
	const denied = `{"errorMessage":"denied","errorType":"errorString"}`
	for name, c := range map[string]struct {
		payloads []string
		want     []string // the start of each line
	}{
		"an error with a MarshalJSON":               {[]string{"marshals"}, []string{ours("marshals", "marshals")}},
		"an error with a LogValue":                  {[]string{"logs itself"}, []string{ours("logs itself", "logsItself")}},
		"not UTF-8":                                 {[]string{"not UTF-8"}, []string{ours("a\ufffdb", "errorString")}},
		"the same text in a line of the function's": {[]string{"same text"}, []string{theirs("INFO", "denied"), theirs("ERROR", denied), ours("denied", "errorString")}},
		"the same text in a panic":                  {[]string{"same text", "same panic"}, []string{theirs("INFO", "denied"), theirs("ERROR", denied), ours("denied", "errorString"), theirs("ERROR", `{"errorMessage":"denied","errorType":"errorString","stackTrace":[{`)}},
		"the library's own error":                   {[]string{"lambda's"}, []string{ours("denied", "Mine")}},
		"the library's own error, with a trace":     {[]string{"lambda's with a trace"}, []string{ours("denied", "Mine"), theirs("ERROR", `{"errorMessage":"denied","errorType":"Mine","stackTrace":[{"path":"a.go"`)}},
		"other flags of the log package":            {[]string{"flags", "log"}, []string{ours("denied", "errorString"), "ERROR 20", "INFO 20"}},
	} {
		t.Run(name, func(t *testing.T) {
			var payloads []string
			for _, p := range c.payloads {
				b, _ := json.Marshal(p)
				payloads = append(payloads, string(b))
			}
			logged, _ := invokeForReal(t, payloads...)
			var got []string
			for _, line := range logged {
				s := fmt.Sprint(line["level"], " ", line["msg"])
				if line["msg"] == "the handler returned an error" {
					s = fmt.Sprint(line["level"], " ", line["error"], " ", line["error_type"])
				}
				got = append(got, s)
			}
			ok := len(got) == len(c.want)
			for i := 0; ok && i < len(got); i++ {
				ok = strings.HasPrefix(got[i], c.want[i])
			}
			if !ok {
				t.Errorf("the log is\n%s\nwant lines that start with\n%s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}

// Lambda can run several invocations at once in one process.
func TestInvocationsAtTheSameTime(t *testing.T) {
	var payloads []string
	for range 100 {
		payloads = append(payloads, `"parallel"`)
	}
	logged, answers := invokeInParallel(t, 8, payloads...)
	ids := map[any]bool{}
	for _, line := range logged {
		if line["error"] != "denied" {
			t.Errorf("another line: %v", line)
		}
		ids[line["request_id"]] = true
	}
	if len(logged) != 100 || len(ids) != 100 || len(answers) != 100 {
		t.Errorf("%d lines of %d invocations, %d answers", len(logged), len(ids), len(answers))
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

// The lowest level is from the definition, and Lambda's own setting has no part in it. What the log package writes is at INFO.
func TestTheLowestLevelOfTheLog(t *testing.T) {
	for setting, want := range map[string]string{"": "info, warn, the log package", "debug": "debug, info, warn, the log package", "info": "info, warn, the log package", "warn": "warn", "error": "", "other": "info, warn, the log package"} {
		logged, _ := invokeWith(t, 1, []string{"RDK_LOWEST_LEVEL=" + setting, "AWS_LAMBDA_LOG_LEVEL=INFO"}, `"levels"`, `"panic"`)
		var got []string
		for _, line := range logged[:len(logged)-1] {
			got = append(got, fmt.Sprint(line["msg"]))
		}
		if strings.Join(got, ", ") != want {
			t.Errorf("%q: %v, want %s", setting, got, want)
		}
		if last := logged[len(logged)-1]; last["level"] != "ERROR" || !strings.Contains(fmt.Sprint(last["msg"]), "lost") {
			t.Errorf("%q: the panic is not in the log: %v", setting, last)
		}
	}
}

// Nothing that the function's definition sets turns traces on again, and the lines of the log keep their id.
func TestWithoutTraces(t *testing.T) {
	variables := func(record string) []string {
		return []string{"RDK_RECORD_TRACES=" + record, "OTEL_TRACES_SAMPLER=always_on", "OTEL_SDK_DISABLED=false", "OTEL_EXPORTER_OTLP_TIMEOUT=1", "OTEL_BSP_EXPORT_TIMEOUT=1"}
	}
	for record, want := range map[string]string{"false": "false false", "true": "true true"} {
		logged, answers := invokeWith(t, 1, variables(record), `"levels"`)
		if len(answers) != 1 || answers[0] != `"`+want+`"` {
			t.Errorf("%s: recording and sampled are %v, want %s", record, answers, want)
		}
		for _, line := range logged {
			if line["msg"] == "info" && line["trace_id"] != "0102030405060708090a0b0c0d0e0f10" {
				t.Errorf("%s: %v has no trace id", record, line)
			}
		}
	}
}
