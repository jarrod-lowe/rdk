// Package diag carries structured, user-facing diagnostics from the packages
// that detect problems to the logger that renders them. It is types only, with
// no dependencies: everything that can go wrong is describable here without
// knowing how it will be printed.
package diag

import (
	"encoding/json"
	"strconv"
)

// Attr is an extra key/value carried into the JSONL output only. It is built
// solely by the typed constructors below, so no call site can smuggle an
// arbitrary value into the log.
type Attr struct {
	Key string
	val any
}

// Value is how the logger reads an attr it cannot construct.
func (a Attr) Value() any { return a.val }

// Str, Int, Bool, List and JSON are the complete set of attr types. Anything else wants
// to be prose in the summary.
func Str(key, val string) Attr       { return Attr{Key: key, val: val} }
func Int(key string, val int) Attr   { return Attr{Key: key, val: val} }
func Bool(key string, val bool) Attr { return Attr{Key: key, val: val} }

// List is a list of items that each have attrs of their own. It is there if empty too.
func List(key string, items [][]Attr) Attr {
	out := make([]map[string]any, len(items))
	for i, item := range items {
		out[i] = map[string]any{}
		for _, a := range item {
			out[i][a.Key] = a.val
		}
	}
	return Attr{Key: key, val: out}
}

// JSON is a whole document of a form of its own, such as the audit report. It has to be valid JSON.
func JSON(key string, document []byte) Attr { return Attr{Key: key, val: json.RawMessage(document)} }

// Diagnostic is one thing rdk has to say. Summary must stand alone — Attrs is
// a machine-readable duplicate of what it says, never the only place a fact
// appears, or text mode would silently lose information (rule 11).
type Diagnostic struct {
	Code    string // stable slug from codes.go
	File    string // repo-relative user file, when there is one
	At      int    // line of File, from 1, when known
	Field   string // yaml field, when known; machine-only
	Summary string // what is wrong and where
	Hint    string // what to do next
	Attrs   []Attr
	// Level is for a code whose level the project chooses (HasLevel), and says nothing of any other.
	Level Level
}

// Level is whether a diagnostic stops an apply, for a code that does not say so by itself.
type Level int

// LevelError is the zero value, so one that was forgotten stops the apply.
const (
	LevelError Level = iota
	LevelWarning
)

// IsWarning reports whether d is a warning rather than an error: by its code, or by its own level for a
// code whose level the project chooses.
func (d Diagnostic) IsWarning() bool {
	if leveled[d.Code] {
		return d.Level == LevelWarning
	}
	return warnings[d.Code]
}

// Line is the one-line human form. Field is deliberately absent: the summary
// already names it.
func (d Diagnostic) Line() string {
	if d.File == "" {
		return d.Summary
	}
	if d.At > 0 {
		return d.File + ":" + strconv.Itoa(d.At) + ": " + d.Summary
	}
	return d.File + ": " + d.Summary
}
