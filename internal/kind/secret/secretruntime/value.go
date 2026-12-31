package secret

import (
	"fmt"
	"io"
	"log/slog"
)

// shown is what there is to see of a Value.
const shown = "[secret]"

// Value is one value of a secret. Print it, log it or put it in JSON, and there is only [secret]:
// Reveal gives the text. Use that where it is needed and no sooner, as nothing guards the text
// after that. The zero Value has no text.
//
// It cannot be compared with ==. Compare what somebody sent you by hmac.Equal, or by
// subtle.ConstantTimeCompare, and not by == either, whose time says how much was right.
type Value struct {
	// A function and not a string: what looks into a struct by reflection, as a print of a struct
	// with a Value in an unexported field does, shows an address then.
	text func() string
}

// NewValue makes a Value. It is for the tests of your code: a function gets its values from its
// package secrets.
func NewValue(text string) Value { return Value{func() string { return text }} }

// Reveal is the text itself.
func (v Value) Reveal() string {
	if v.text == nil {
		return ""
	}
	return v.text()
}

// String is what a print shows.
func (Value) String() string { return shown }

// GoString is what a print with %#v shows.
func (Value) GoString() string { return shown }

// Format is for every other verb.
func (Value) Format(w fmt.State, _ rune) { _, _ = io.WriteString(w, shown) }

// LogValue is what log/slog shows.
func (Value) LogValue() slog.Value { return slog.StringValue(shown) }

// MarshalText is what most other encodings have, JSON among them.
func (Value) MarshalText() ([]byte, error) { return []byte(shown), nil }
