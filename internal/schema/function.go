package schema

// FunctionUse is one function of the project that another definition calls: what the
// function has to be like for that, and what the definition gives it. Every definition that
// calls one function is of the same kind. A function that none calls says itself what it
// takes and returns.
type FunctionUse struct {
	Function string
	// File, Line and Field are the first place that names it.
	File  string
	Line  int
	Field string
	// MessageField is the place that names Message.
	MessageField string
	// Shared says that other definitions of the kind may call the function too.
	Shared bool
	// Unknown and Stated are the codes of the errors that there is no such function, and that
	// its own definition says what it takes or returns.
	Unknown, Stated string
	// Input and Output are the AWS types that the function takes and returns. Its own
	// definition does not have them.
	Input, Output string
	// Package is the directory below rdk-managed/ of a Go package that the calling kind
	// generates for the function (kind.FunctionCaller.GenerateCalls). It has the interface
	// Calls, which the user's Handler has to satisfy, and New, which makes of that a
	// lambdaruntime.Handler of Input and Output:
	//
	//	func New(calls Calls) (*T, error)
	//	func New(calls Calls, reader *limits.Reader[In]) (*T, error) // of a function with limits
	//
	// With a Message, New never takes a reader: it makes one for each type of message.
	//
	// The kind also seeds what the Handler needs besides the type itself and its New, and the
	// types of the user's that Message names.
	Package string
	// Message is for a kind that hands the function its messages one at a time: the user's
	// own type for what one says, or a schema, which a limit's input.<field> is then a field of. Method is
	// the Handler's method that gets them. No two definitions may ask for the same one. A definition whose
	// messages are of several schemas has a use for each.
	Message TypeRef
	Method  string
	// Step is the step of a step function that calls it (DD-80). One definition can then have several uses of one
	// function. Types are what the method takes and returns, beside Message.
	Step  string
	Types []TypeRef
	// LimitsFrom is where the function's limits can take a value from beside the input
	// ("caller", as in caller.role, "token", as in token.sub, or "path", as in path.id), as the caller of the function is checked by the calling
	// definition.
	LimitsFrom []string
	// Anyone says that nobody is checked who calls the function, so it cannot have limits.
	Anyone bool
	// NoCaller says that nobody calls the function: it runs by itself, at a time. So it cannot have limits.
	NoCaller bool
	// PathVariables are the variables in the paths of the calls that the function answers, each
	// once, sorted. One that takes the rest of a path ends in a +, as in the path.
	PathVariables []string
	// MaxTimeoutSeconds is how long the caller waits for an answer. 0 is for one that does not.
	MaxTimeoutSeconds int
	// Tells is an output of the calling definition's module that the function gets when it
	// runs, in the variable CallersVariable. It is empty if there is nothing to tell. The
	// output must depend only on the module's variables, as the module can depend on the
	// function. TellsBytes is the least that it adds.
	Tells      string
	TellsBytes int
}

// Caller is a definition that calls a function, and how.
type Caller struct {
	FunctionUse
	Name, Kind string
}

// CalledBy is the attribute of a function's definition with its []Caller. rdk apply adds it to
// what the file says. No definition can have the key, as it is in no schema.
const CalledBy = "called by"

// CallersVariable is a function's environment variable with what the definitions that call it
// tell it (FunctionUse.Tells): a JSON object, by the names of the definitions.
const CallersVariable = "RDK_CALLERS"

// LogRetentionDays is every number of days that CloudWatch Logs keeps a log group for.
var LogRetentionDays = []int{1, 3, 5, 7, 14, 30, 60, 90, 120, 150, 180, 365, 400, 545, 731, 1096, 1827, 2192, 2557, 2922, 3288, 3653}
