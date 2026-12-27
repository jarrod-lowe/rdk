package diag

import "errors"

// Error is a failure that knows which user file and field caused it. There is
// exactly one such type: the variation between failures lives in the fields,
// not in a family of types.
type Error struct {
	Diagnostic
	Cause error // the plain error being upgraded, if any
}

// Error returns the composed line rather than the bare summary, so a consumer
// that merely prints the error still sees the file and the cause.
func (e *Error) Error() string {
	s := e.Diagnostic.Line()
	if e.Cause != nil {
		s += ": " + e.Cause.Error()
	}
	return s
}

// Unwrap keeps errors.Is working on the cause.
func (e *Error) Unwrap() error { return e.Cause }

// New reports a failure rdk detected itself.
func New(d Diagnostic) *Error { return &Error{Diagnostic: d} }

// Wrap upgrades a plain error at the boundary that knows the user-facing
// context. There is deliberately no automatic conversion: an upgrade that
// guessed a code would fabricate provenance, which is rule 11 backwards. An
// error that reaches the top unwrapped is genuinely unanticipated, and says so
// by exiting 2.
//
// Wrap is for a cause that is known non-nil — call it inside the caller's
// `if err != nil`. It does not check, because returning a nil *Error here
// would produce a non-nil error interface at the call site.
func Wrap(err error, d Diagnostic) *Error {
	return &Error{Diagnostic: d, Cause: err}
}

// MapDiagnostics applies f to every *Error in err and reports whether it found
// any. An error joining several (errors.Join, as connect.Error produces) is
// mapped member by member and re-joined, so a wrapper that adds a notice does
// not collapse the join to its first diagnostic; members that are not
// diagnostics are kept as they are. Any other error is mapped through the first
// *Error errors.As finds, as before. f receives a copy and returns the
// replacement.
func MapDiagnostics(err error, f func(Error) Error) (error, bool) {
	if multi, ok := err.(interface{ Unwrap() []error }); ok {
		members := multi.Unwrap()
		if len(members) > 0 {
			out := make([]error, len(members))
			found := false
			for i, m := range members {
				mapped, ok := MapDiagnostics(m, f)
				out[i], found = mapped, found || ok
			}
			if !found {
				return err, false
			}
			return errors.Join(out...), true
		}
	}
	var d *Error
	if !errors.As(err, &d) {
		return err, false
	}
	mapped := f(*d)
	return &mapped, true
}

// ExitCode classifies a failure for the process exit status: 1 when the user's
// definitions are at fault, 2 when rdk is: an error that is not a diagnostic,
// or any diagnostic (including one inside a join) with the internal code.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	if hasInternal(err) {
		return 2
	}
	var d *Error
	if errors.As(err, &d) {
		return 1
	}
	return 2
}

func hasInternal(err error) bool {
	for err != nil {
		if d, ok := err.(*Error); ok && d.Code == CodeInternal { //nolint:errorlint // this function does the unwrapping, as it needs every error of a join
			return true
		}
		switch u := err.(type) { //nolint:errorlint // as above
		case interface{ Unwrap() []error }:
			for _, m := range u.Unwrap() {
				if hasInternal(m) {
					return true
				}
			}
			return false
		case interface{ Unwrap() error }:
			err = u.Unwrap()
		default:
			return false
		}
	}
	return false
}
