package schema

// FunctionUse is one function of the project that another definition calls, and what the
// function has to be like for that.
type FunctionUse struct {
	Function string
	// File, Line and Field are the first place that names it.
	File  string
	Line  int
	Field string
	// Input and Output are the AWS types that the function has to take and return.
	Input, Output string
	// MaxTimeoutSeconds is how long the caller waits for an answer.
	MaxTimeoutSeconds int
}

// LogRetentionDays is every number of days that CloudWatch Logs keeps a log group for.
var LogRetentionDays = []int{1, 3, 5, 7, 14, 30, 60, 90, 120, 150, 180, 365, 400, 545, 731, 1096, 1827, 2192, 2557, 2922, 3288, 3653}
