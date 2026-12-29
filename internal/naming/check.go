package naming

import (
	"fmt"
	"strings"
)

// LengthError is a name outside the shape's length bounds. It is a type so a
// caller can report the name, its length and the limits without parsing text.
// The policy never truncates: a name that does not fit is an error carrying
// the name it would have produced. Lengths are in bytes, which equal
// characters because every valid name is ASCII.
type LengthError struct {
	Name     string // as written, with any placeholders
	Length   int    // in bytes, with the placeholders at their longest
	Min, Max int
}

func (e *LengthError) Error() string {
	n := e.Length
	if n < e.Min {
		return fmt.Sprintf("name %q is %d bytes; at least %d are required", e.Name, n, e.Min)
	}
	return fmt.Sprintf("name %q is %d bytes; over the limit of %d", e.Name, n, e.Max)
}

// WordError is a name with a text that the provider refuses anywhere in it. It is a type
// for the same reason.
type WordError struct{ Name, Word string }

func (e *WordError) Error() string {
	return fmt.Sprintf("name %q has %q in it, which the provider refuses", e.Name, e.Word)
}

// Check reports the first rule the name breaks, independently of whichever
// policy produced it, so a faulty policy is caught before it reaches a deploy.
// Length is in bytes; a non-ASCII name fails the style check anyway.
//
// A name may hold AccountPlaceholder and RegionPlaceholder. Check measures and
// tests it with a 12-digit number and the longest region code there, so a
// placeholder's own length never lets a name through, and a name that passes
// fits wherever it is deployed. The error still shows the name as written.
func Check(shape NameShape, written string) error {
	if err := shape.Valid(); err != nil {
		return fmt.Errorf("invalid shape: %w", err)
	}
	name := WithStandIns(written)
	if n := len(name); n < shape.MinLength || n > shape.MaxLength {
		return &LengthError{Name: written, Length: n, Min: shape.MinLength, Max: shape.MaxLength}
	}
	switch shape.Style {
	case Flat:
		if why := flatProblem(name); why != "" {
			return fmt.Errorf("name %q: %s", name, why)
		}
	case Path:
		rest, ok := strings.CutPrefix(name, "/")
		if !ok {
			return fmt.Errorf("name %q: a path must start with \"/\"", name)
		}
		for seg := range strings.SplitSeq(rest, "/") {
			if why := flatProblem(seg); why != "" {
				return fmt.Errorf("name %q: segment %q: %s", name, seg, why)
			}
		}
	}
	for _, a := range shape.Forbidden {
		if a.Prefix && strings.HasPrefix(name, a.Text) {
			return fmt.Errorf("name %q: starts with the reserved prefix %q", name, a.Text)
		}
		if !a.Prefix && strings.HasSuffix(name, a.Text) {
			return fmt.Errorf("name %q: ends with the reserved suffix %q", name, a.Text)
		}
	}
	for _, w := range shape.Words {
		if strings.Contains(name, w) {
			return &WordError{Name: written, Word: w}
		}
	}
	return nil
}

// flatProblem describes why s is not Flat, or returns "" if it is: lowercase
// letters and digits in groups joined by single dashes (^[a-z0-9]+(-[a-z0-9]+)*$).
func flatProblem(s string) string {
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return fmt.Sprintf("only lowercase letters, digits and dashes are allowed, not %q", r)
		}
	}
	switch {
	case s == "":
		return "empty; it needs at least one letter or digit"
	case strings.HasPrefix(s, "-"), strings.HasSuffix(s, "-"):
		return "must not start or end with a dash"
	case strings.Contains(s, "--"):
		return "must not contain a doubled dash"
	}
	return ""
}
