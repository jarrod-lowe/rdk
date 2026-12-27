package logger

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

func newTestLogger(f Format) (*Logger, *bytes.Buffer, *bytes.Buffer) {
	var out, errBuf bytes.Buffer
	l := New(Options{Format: f, Level: slog.LevelDebug, Color: ColorNever,
		Stdout: &out, Stderr: &errBuf, Env: noEnv})
	return l, &out, &errBuf
}

// stdout is the command's answer, so `rdk apply | tail -1` keeps working;
// anything diagnostic stays out of that stream.
func TestResultsGoToStdoutAndDiagnosticsToStderr(t *testing.T) {
	l, out, errBuf := newTestLogger(FormatText)
	l.Result(diag.Diagnostic{Code: diag.CodeVersion, Summary: "rdk version 0.1.0"})
	l.Warn(diag.Diagnostic{Code: diag.CodeSetAside, File: "rdk/a.yaml.disabled", Summary: "ignored"})
	l.Fail(diag.New(diag.Diagnostic{Code: diag.CodeUnknownKind, File: "rdk/x.yaml", Summary: "unknown kind"}))

	if got := out.String(); got != "rdk version 0.1.0\n" {
		t.Errorf("stdout = %q, want just the result", got)
	}
	got := errBuf.String()
	if !strings.Contains(got, "warning: rdk/a.yaml.disabled: ignored") {
		t.Errorf("stderr missing the warning: %q", got)
	}
	if !strings.Contains(got, "error: rdk/x.yaml: unknown kind") {
		t.Errorf("stderr missing the error: %q", got)
	}
}

func TestJSONLResultCarriesAttrs(t *testing.T) {
	l, out, _ := newTestLogger(FormatJSONL)
	l.Result(diag.Diagnostic{
		Code:    diag.CodeApplyComplete,
		Summary: "rdk apply: wrote 4 files to rdk-managed/",
		Attrs:   []diag.Attr{diag.Int("files", 4), diag.Str("dir", "rdk-managed")},
	})

	var rec map[string]any
	if err := json.Unmarshal(out.Bytes(), &rec); err != nil {
		t.Fatalf("stdout is not JSON: %v (%q)", err, out.String())
	}
	if rec["level"] != "INFO" {
		t.Errorf("level = %v, want INFO", rec["level"])
	}
	if rec["code"] != diag.CodeApplyComplete {
		t.Errorf("code = %v, want %v", rec["code"], diag.CodeApplyComplete)
	}
	if rec["files"] != float64(4) {
		t.Errorf("files = %v, want 4", rec["files"])
	}
	if rec["dir"] != "rdk-managed" {
		t.Errorf("dir = %v, want rdk-managed", rec["dir"])
	}
}

// A timestamp would make identical runs produce different output.
func TestJSONLHasNoTimestamp(t *testing.T) {
	l, out, _ := newTestLogger(FormatJSONL)
	l.Result(diag.Diagnostic{Code: diag.CodeVersion, Summary: "rdk version 0.1.0"})
	var rec map[string]any
	if err := json.Unmarshal(out.Bytes(), &rec); err != nil {
		t.Fatalf("stdout is not JSON: %v", err)
	}
	if _, present := rec["time"]; present {
		t.Errorf("record carries a timestamp: %v", rec)
	}
}

// Our sentence stays machine-stable; the library's wording lives in its own
// field rather than being spliced into the message.
func TestJSONLKeepsCauseSeparateFromMessage(t *testing.T) {
	l, _, errBuf := newTestLogger(FormatJSONL)
	l.Fail(diag.Wrap(errors.New("line 3: bad mapping"), diag.Diagnostic{
		Code: diag.CodeInvalidYAML, File: "rdk/x.yaml", Summary: "invalid YAML",
	}))
	var rec map[string]any
	if err := json.Unmarshal(errBuf.Bytes(), &rec); err != nil {
		t.Fatalf("stderr is not JSON: %v (%q)", err, errBuf.String())
	}
	if rec["msg"] != "invalid YAML" {
		t.Errorf("msg = %v, want the summary alone", rec["msg"])
	}
	if rec["cause"] != "line 3: bad mapping" {
		t.Errorf("cause = %v", rec["cause"])
	}
	if rec["file"] != "rdk/x.yaml" {
		t.Errorf("file = %v", rec["file"])
	}
}

// A JSON line with escape codes in it is broken for every consumer.
func TestJSONLIsNeverColoured(t *testing.T) {
	var out, errBuf bytes.Buffer
	l := New(Options{Format: FormatJSONL, Level: slog.LevelDebug, Color: ColorAlways,
		Stdout: &out, Stderr: &errBuf, Env: noEnv})
	l.Warn(diag.Diagnostic{Code: diag.CodeEditorArtifact, File: "a.yaml.bak", Summary: "leftover"})
	if strings.Contains(errBuf.String(), "\x1b[") {
		t.Errorf("JSONL output carries ANSI codes: %q", errBuf.String())
	}
}

// An unwrapped error means rdk failed in a way it did not anticipate, and the
// output should say so rather than implying the user's YAML is at fault.
func TestFailOnAPlainErrorIsInternal(t *testing.T) {
	l, _, errBuf := newTestLogger(FormatJSONL)
	l.Fail(errors.New("no such file or directory"))
	var rec map[string]any
	if err := json.Unmarshal(errBuf.Bytes(), &rec); err != nil {
		t.Fatalf("stderr is not JSON: %v", err)
	}
	if rec["code"] != diag.CodeInternal {
		t.Errorf("code = %v, want %v", rec["code"], diag.CodeInternal)
	}
	if _, present := rec["file"]; present {
		t.Error("an internal error invented provenance")
	}
}

func TestFailFindsAWrappedDiagnostic(t *testing.T) {
	l, _, errBuf := newTestLogger(FormatText)
	inner := diag.New(diag.Diagnostic{Code: diag.CodeUnknownKind, File: "rdk/x.yaml", Summary: "unknown kind"})
	l.Fail(fmt.Errorf("apply: %w", inner))
	if !strings.Contains(errBuf.String(), "error: rdk/x.yaml: unknown kind") {
		t.Errorf("stderr = %q", errBuf.String())
	}
}

// --log-level filters diagnostics, not a command's answer: a result survives
// any configured level, while a warning at a stricter level than it carries
// does not.
func TestLogLevelFiltersWarningsButNeverResults(t *testing.T) {
	var out, errBuf bytes.Buffer
	l := New(Options{Format: FormatText, Level: slog.LevelError, Color: ColorNever,
		Stdout: &out, Stderr: &errBuf, Env: noEnv})
	l.Result(diag.Diagnostic{Code: diag.CodeApplyComplete, Summary: "rdk apply: wrote 4 files"})
	l.Warn(diag.Diagnostic{Code: diag.CodeSetAside, File: "a.yaml.disabled", Summary: "ignored"})
	if out.Len() == 0 {
		t.Error("stdout is empty, want the result to survive --log-level=error")
	}
	if errBuf.Len() != 0 {
		t.Errorf("stderr = %q, want the warning suppressed at error level", errBuf.String())
	}
}

func TestDebugIsSilentAtTheDefaultLevel(t *testing.T) {
	var out, errBuf bytes.Buffer
	l := New(Options{Format: FormatText, Level: slog.LevelInfo, Color: ColorNever,
		Stdout: &out, Stderr: &errBuf, Env: noEnv})
	l.Debug(diag.Diagnostic{Code: diag.CodeInternal, Summary: "considering rdk/x.yaml"})
	if errBuf.Len() != 0 {
		t.Errorf("stderr = %q, want empty", errBuf.String())
	}
}

func TestFailOnNilDoesNothing(t *testing.T) {
	l, out, errBuf := newTestLogger(FormatText)
	l.Fail(nil)
	if out.Len() != 0 || errBuf.Len() != 0 {
		t.Errorf("Fail(nil) wrote output: stdout=%q stderr=%q", out.String(), errBuf.String())
	}
}

// The shared mutex is the most deliberate decision in this file, and nothing
// exercised it. Run with -race.
func TestConcurrentWritesDoNotInterleave(t *testing.T) {
	for _, f := range []Format{FormatText, FormatJSONL} {
		l, out, errBuf := newTestLogger(f)
		var wg sync.WaitGroup
		for i := 0; i < 50; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				l.Result(diag.Diagnostic{Code: diag.CodeVersion, Summary: "a result"})
				l.Warn(diag.Diagnostic{Code: diag.CodeSetAside, File: "a.yaml", Summary: "a warning"})
			}()
		}
		wg.Wait()
		for _, line := range strings.Split(strings.TrimSpace(out.String()+errBuf.String()), "\n") {
			if line == "" {
				t.Error("blank line in output")
			}
		}
	}
}

// Nothing pinned Field reaching the record, so deleting its promotion stayed green.
func TestJSONLCarriesTheField(t *testing.T) {
	l, _, errBuf := newTestLogger(FormatJSONL)
	l.Fail(diag.New(diag.Diagnostic{
		Code: diag.CodeUnknownField, File: "rdk/x.yaml", Field: "colour",
		Summary: `unknown field "colour"`, Hint: "valid fields: name, description",
	}))
	var rec map[string]any
	if err := json.Unmarshal(errBuf.Bytes(), &rec); err != nil {
		t.Fatalf("stderr is not JSON: %v", err)
	}
	if rec["field"] != "colour" {
		t.Errorf("field = %v, want colour", rec["field"])
	}
	if rec["hint"] != "valid fields: name, description" {
		t.Errorf("hint = %v", rec["hint"])
	}
}

// A warning in JSONL has to be a warning, on stderr, with stdout untouched.
func TestJSONLWarningGoesToStderrAtWarnLevel(t *testing.T) {
	l, out, errBuf := newTestLogger(FormatJSONL)
	l.Warn(diag.Diagnostic{Code: diag.CodeSetAside, File: "a.yaml.disabled", Summary: "ignored"})
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want empty", out.String())
	}
	var rec map[string]any
	if err := json.Unmarshal(errBuf.Bytes(), &rec); err != nil {
		t.Fatalf("stderr is not JSON: %v", err)
	}
	if rec["level"] != "WARN" {
		t.Errorf("level = %v, want WARN", rec["level"])
	}
}

// An attr may not quietly rewrite the diagnostic that carries it.
func TestReservedAttrKeysAreDropped(t *testing.T) {
	l, _, errBuf := newTestLogger(FormatText)
	l.Warn(diag.Diagnostic{
		Code: diag.CodeSetAside, File: "real.yaml", Summary: "ignored",
		Attrs: []diag.Attr{diag.Str("file", "attr.yaml"), diag.Str("hint", "invented")},
	})
	if got, want := errBuf.String(), "warning: real.yaml: ignored\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// A caller-built zero Options must not panic; the zero values are the defaults.
func TestZeroOptionsIsUsable(t *testing.T) {
	if New(Options{}) == nil {
		t.Error("New(Options{}) returned nil")
	}
}

// failingWriter always fails, standing in for a full disk or a broken pipe on
// a redirected stream — the concrete case that motivates Delivered.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("write: no space left on device")
}

// Delivered is the only route a handler's write error has back to a caller:
// Result sits on slog.Logger.LogAttrs, which is void, so the failure this
// test forces would otherwise vanish the instant Handle returns it.
func TestDeliveredReportsAFailedResultWrite(t *testing.T) {
	for _, f := range []Format{FormatText, FormatJSONL} {
		l := New(Options{Format: f, Level: slog.LevelDebug, Color: ColorNever,
			Stdout: failingWriter{}, Stderr: &bytes.Buffer{}, Env: noEnv})
		if err := l.Delivered(); err != nil {
			t.Errorf("%v: Delivered before any write = %v, want nil", f, err)
		}
		l.Result(diag.Diagnostic{Code: diag.CodeVersion, Summary: "rdk version 0.1.0"})
		if err := l.Delivered(); err == nil {
			t.Errorf("%v: Delivered after a failed write = nil, want the write error", f)
		}
	}
}

// A stderr failure must not trip Delivered: losing a warning, or losing the
// very error message that already made the run fail, does not change whether
// the run's actual deliverable — a result on stdout — got through.
func TestDeliveredIgnoresStderrFailures(t *testing.T) {
	l := New(Options{Format: FormatText, Level: slog.LevelDebug, Color: ColorNever,
		Stdout: &bytes.Buffer{}, Stderr: failingWriter{}, Env: noEnv})
	l.Warn(diag.Diagnostic{Code: diag.CodeSetAside, File: "a.yaml", Summary: "ignored"})
	l.Fail(errors.New("boom"))
	if err := l.Delivered(); err != nil {
		t.Errorf("Delivered = %v, want nil — a stderr failure must not surface here", err)
	}
}

// flakyWriter fails its first Write and succeeds after that, so a test can
// prove which failure sticks once more than one write happens.
type flakyWriter struct{ calls int }

func (w *flakyWriter) Write(p []byte) (int, error) {
	w.calls++
	if w.calls == 1 {
		return 0, errors.New("write: no space left on device")
	}
	return len(p), nil
}

// The first failure is the one that matters; Delivered must not paper over it
// with whatever a later, successful write happens to report — a caller
// checking once, after a run finishes, must still learn about a result that
// failed earlier even if a subsequent write went fine.
func TestDeliveredLatchesTheFirstFailure(t *testing.T) {
	w := &flakyWriter{}
	l := New(Options{Format: FormatText, Level: slog.LevelDebug, Color: ColorNever,
		Stdout: w, Stderr: &bytes.Buffer{}, Env: noEnv})
	l.Result(diag.Diagnostic{Code: diag.CodeVersion, Summary: "first"})
	first := l.Delivered()
	if first == nil {
		t.Fatal("Delivered after a failed write = nil, want the error")
	}
	l.Result(diag.Diagnostic{Code: diag.CodeVersion, Summary: "second"})
	if got := l.Delivered(); got != first { //nolint:errorlint // it must be the same value, not a wrapped one
		t.Errorf("Delivered = %v, want the first failure (%v) to survive a later successful write", got, first)
	}
}

// A joined error carries several diagnostics (every connection problem is
// reported in one run); each is its own record, not just the first.
func TestFailReportsEveryDiagnosticInAJoinedError(t *testing.T) {
	l, _, errBuf := newTestLogger(FormatText)
	l.Fail(errors.Join(
		diag.New(diag.Diagnostic{Code: diag.CodeUnknownKind, File: "a.yaml", Summary: "first problem"}),
		diag.New(diag.Diagnostic{Code: diag.CodeUnknownKind, File: "b.yaml", Summary: "second problem"}),
	))
	got := errBuf.String()
	for _, want := range []string{"a.yaml: first problem", "b.yaml: second problem"} {
		if !strings.Contains(got, want) {
			t.Errorf("stderr lacks %q: %q", want, got)
		}
	}
}

// emptyJoin joins nothing, so reporting its members would report nothing.
type emptyJoin struct{}

func (emptyJoin) Error() string   { return "joined nothing" }
func (emptyJoin) Unwrap() []error { return nil }

func TestFailOnAnEmptyJoinStillReportsIt(t *testing.T) {
	l, _, errBuf := newTestLogger(FormatText)
	l.Fail(emptyJoin{})
	if !strings.Contains(errBuf.String(), "joined nothing") {
		t.Errorf("an empty join vanished: %q", errBuf.String())
	}
}

func TestAnswerWritesOneShape(t *testing.T) {
	text := diag.Diagnostic{Code: diag.CodeExplained, Summary: "a  table"}
	records := []diag.Diagnostic{{Code: diag.CodeExplained, Summary: "one"}, {Code: diag.CodeExplained, Summary: "two",
		Attrs: []diag.Attr{diag.List("items", [][]diag.Attr{{diag.Str("b", "x"), diag.Int("a", 1)}}), diag.List("none", nil)}}}
	for format, want := range map[Format]string{
		FormatText:  "a  table\n",
		FormatJSONL: `{"level":"INFO","msg":"one","code":"explained"}` + "\n" + `{"level":"INFO","msg":"two","code":"explained","items":[{"a":1,"b":"x"}],"none":[]}` + "\n",
	} {
		var out bytes.Buffer
		New(Options{Format: format, Stdout: &out}).Answer(text, records)
		if out.String() != want {
			t.Errorf("got  %q\nwant %q", out.String(), want)
		}
	}
}
