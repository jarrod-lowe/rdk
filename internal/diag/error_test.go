package diag

import (
	"errors"
	"fmt"
	"io/fs"
	"testing"
)

func TestErrorTextIsTheComposedLine(t *testing.T) {
	err := New(Diagnostic{Code: "unknown-kind", File: "rdk/x.yaml", Summary: `unknown kind "volcano"`})
	if got, want := err.Error(), `rdk/x.yaml: unknown kind "volcano"`; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

// A consumer that only prints the error must still see what the library said,
// or the underlying reason is lost.
func TestWrapAppendsTheCause(t *testing.T) {
	cause := errors.New(`"description" already defined at line 3`)
	err := Wrap(cause, Diagnostic{Code: "invalid-yaml", File: "rdk/x.yaml", Summary: "invalid YAML"})
	want := `rdk/x.yaml: invalid YAML: "description" already defined at line 3`
	if got := err.Error(); got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

// Wrapping must not sever errors.Is, or callers lose the ability to test for
// sentinel filesystem errors.
func TestWrapPreservesErrorsIs(t *testing.T) {
	err := Wrap(fs.ErrNotExist, Diagnostic{Code: "read-file", File: "rdk/x.yaml", Summary: "cannot read"})
	if !errors.Is(err, fs.ErrNotExist) {
		t.Error("errors.Is lost the cause")
	}
}

// The positive case alone would still pass if matching were over-broad.
func TestNewDoesNotMatchAnUnrelatedSentinel(t *testing.T) {
	err := New(Diagnostic{Code: "unknown-kind", File: "rdk/x.yaml", Summary: "unknown kind"})
	if errors.Is(err, fs.ErrNotExist) {
		t.Error("a causeless diagnostic matched an unrelated sentinel")
	}
}

// A failure with no file to name still has to show its cause.
func TestErrorWithoutFileStillShowsTheCause(t *testing.T) {
	err := Wrap(errors.New("boom"), Diagnostic{Code: "internal", Summary: "cannot read the definitions directory"})
	if got, want := err.Error(), "cannot read the definitions directory: boom"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

// Diagnostics bubble up through fmt.Errorf wrapping in intermediate packages.
func TestErrorsAsFindsADeeplyWrappedDiagnostic(t *testing.T) {
	inner := New(Diagnostic{Code: "unknown-kind", File: "rdk/x.yaml", Summary: "unknown kind"})
	outer := fmt.Errorf("apply: %w", fmt.Errorf("parse: %w", inner))
	var got *Error
	if !errors.As(outer, &got) {
		t.Fatal("errors.As did not find the diagnostic")
	}
	if got.Code != "unknown-kind" {
		t.Errorf("Code = %q, want %q", got.Code, "unknown-kind")
	}
}

// The split is what lets a script tell "fix your YAML" from "rdk is broken".
func TestExitCode(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"success", nil, 0},
		{"diagnostic", New(Diagnostic{Code: "unknown-kind", Summary: "x"}), 1},
		{"wrapped diagnostic", fmt.Errorf("apply: %w", New(Diagnostic{Code: "unknown-kind", Summary: "x"})), 1},
		{"plain error", errors.New("boom"), 2},
	}
	for _, c := range cases {
		if got := ExitCode(c.err); got != c.want {
			t.Errorf("%s: ExitCode = %d, want %d", c.name, got, c.want)
		}
	}
}

func TestExitCodeOfAJoinWithAnInternalMemberIsTwo(t *testing.T) {
	user := New(Diagnostic{Code: "connection-self", Summary: "x"})
	bug := New(Diagnostic{Code: CodeInternal, Summary: "y"})
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"user errors only", errors.Join(user, user), 1},
		{"internal among them", errors.Join(user, bug), 2},
		{"nested", fmt.Errorf("w: %w", errors.Join(user, errors.Join(user, bug))), 2},
		{"internal alone", bug, 2},
	}
	for _, c := range cases {
		if got := ExitCode(c.err); got != c.want {
			t.Errorf("%s: ExitCode = %d, want %d", c.name, got, c.want)
		}
	}
}
