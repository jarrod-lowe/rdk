package schema

import "slices"

// LessSafe is what a field says of its values, for the audit report (DD-88): which of them are less safe than
// rdk's own default, or that none are. Every field of a kind says it, as a new one could else be a way around
// rdk's defaults that no report has. A test over the registry finds one that says neither, and has the few that
// need not.
//
// A number is never less safe by itself, however far it is from the default: logs kept for 14 days and for 400
// are both wrong for someone. The report has the number, and that it differs.
type LessSafe struct {
	// Bypass is what the report calls a less safe value, such as deletion-protection-off.
	Bypass string
	// Values are the less safe ones. Without any, all are: the field is for what rdk does not do by itself.
	Values []any
	// None says that no value is less safe.
	None bool
}

// NoneLessSafe is for a field with no value that is less safe than another.
var NoneLessSafe = LessSafe{None: true}

// LessSafeIf is for a field with these less safe values.
func LessSafeIf(bypass string, values ...any) LessSafe {
	return LessSafe{Bypass: bypass, Values: values}
}

// LessSafeIfGiven is for a field that is less safe with any value than without one. On a list or a mapping, it
// speaks for all that is inside, and each item is a bypass of its own.
func LessSafeIfGiven(bypass string) LessSafe { return LessSafe{Bypass: bypass} }

// Said reports whether the field says anything.
func (l LessSafe) Said() bool { return l.None || l.Bypass != "" }

// Than reports whether a value is a less safe one, and rdk's default, which can differ by type of environment, is not
// one of them too. Two values that are listed are not compared with each other.
func (l LessSafe) Than(v, standard any) bool {
	return l.Has(v) && (len(l.Values) == 0 || !l.Has(standard))
}

// Has reports whether a value is a less safe one.
func (l LessSafe) Has(v any) bool {
	return l.Bypass != "" && v != nil && (len(l.Values) == 0 || slices.Contains(l.Values, v))
}
