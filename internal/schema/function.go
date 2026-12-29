package schema

// FunctionUse is one function of the project that another definition calls: what the
// function has to be like for that, and what the definition gives it. A function has one
// definition that calls it, or none, and then says itself what it takes and returns.
type FunctionUse struct {
	Function string
	// File, Line and Field are the first place that names it.
	File  string
	Line  int
	Field string
	// Input and Output are the AWS types that the function takes and returns. Its own
	// definition does not have them.
	Input, Output string
	// Package is the directory below rdk-managed/ of a Go package that the calling kind
	// generates for the function. It has the interface Calls, which the user's Handler has
	// to satisfy, and New, which makes of that a lambdaruntime.Handler of Input and Output:
	//
	//	func New(calls Calls) (*T, error)
	//	func New(calls Calls, reader *limits.Reader[In]) (*T, error) // of a function with limits
	//
	// The kind also seeds what the Handler needs besides the type itself and its New.
	Package string
	// LimitsFrom is where the function's limits can take a value from ("caller", as in
	// caller.role), as the caller of the function is checked by the calling definition.
	LimitsFrom []string
	// MaxTimeoutSeconds is how long the caller waits for an answer.
	MaxTimeoutSeconds int
}

// LogRetentionDays is every number of days that CloudWatch Logs keeps a log group for.
var LogRetentionDays = []int{1, 3, 5, 7, 14, 30, 60, 90, 120, 150, 180, 365, 400, 545, 731, 1096, 1827, 2192, 2557, 2922, 3288, 3653}
