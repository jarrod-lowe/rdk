package offer

// Limit is one of a function's `limits` (DD-37), resolved: what one caller may do through
// the function's connections. It is in this package as the resolver makes it, and the kind,
// which the resolver imports, takes it.
type Limit struct {
	Name, Description string
	Values            []LimitValue // sorted by name
	Allow             []LimitEntry // sorted by target, then as in the definition
	// Through is the connections that every limit lets through whole, sorted: see
	// PolicyDocument.InLimits.
	Through []string
	// Policy is an IAM policy in JSON, with ${name} for a value, and ${env:NAME} for what a
	// connection delivers in the environment variable NAME.
	Policy string
	// Variables is the length of each such variable, by its name.
	Variables map[string]Length
}

// LimitValue is a value of the caller, and where it comes from.
type LimitValue struct {
	Name   string
	Source LimitSource
	// Detail is the claim of a token, or the field of the input.
	Detail string
}

// LimitSource is where a value of the caller comes from.
type LimitSource string

const (
	// FromToken is a claim of the token that the API has checked.
	FromToken LimitSource = "token"
	// FromCaller is the caller itself: only its role, for now.
	FromCaller LimitSource = "caller"
	// FromInput is a field of the function's input.
	FromInput LimitSource = "input"
)

// From is the source as a definition has it.
func (v LimitValue) From() string { return string(v.Source) + "." + v.Detail }

// LimitEntry is one entry of a limit's `allow`: the settings of a target's offer, with the
// defaults filled in.
type LimitEntry struct {
	Target   string
	Settings map[string]any
}
