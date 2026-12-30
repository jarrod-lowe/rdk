package offer

import "slices"

// Limit is one of a function's `limits` (DD-37), resolved: what one caller may do through
// the function's connections. It is in this package as the resolver makes it, and the kind,
// which the resolver imports, takes it.
type Limit struct {
	Name, Description string
	Values            []LimitValue // sorted by name; none if the limit is the same for every caller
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
	// Detail is the claim of a token, the field of the input, or the variable of the path.
	Detail string
	// Rows is where the ids are, if the value is one of the caller's ids (FromRows), and else nil.
	Rows *LimitRows
}

// LimitRows is where the ids of a caller are: in the sort keys of some rows of a table, all
// with one partition key.
type LimitRows struct {
	In string // the definition of the table
	// Partition is the partition key, with ${token.sub} and the like for the values that it
	// has. Those are in Values, each once, sorted, with such a name.
	Partition string
	Values    []LimitValue
	// Sort is how the sort key starts. The id is the rest.
	Sort string
	// Table is what the table's kind says of it, and Variable is the environment variable with its
	// name. The resolver fills them in.
	Table    RowTable
	Variable string
}

// RowTable is what a function needs to query a table whose rows hold ids.
type RowTable struct {
	PartitionKey, SortKey, Expiry string // the names of the attributes
	// Name is the output that has the table's name in AWS.
	Name string
	// Needs is what the query has to be allowed.
	Needs []IdentityPolicy
	// Writes is the actions that can add or change a row, and so an id.
	Writes []string
}

// HasRows says whether any of the values is one of the caller's ids in a table.
func HasRows(values []LimitValue) bool {
	return slices.ContainsFunc(values, func(v LimitValue) bool { return v.Source == FromRows })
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
	// FromPath is a variable of the path that the API matched, such as acct for {acct}. The
	// caller chooses it, so it does not say who they are (DD-51). It is only for calls that roles
	// sign.
	FromPath LimitSource = "path"
	// FromRows is one of the ids in the caller's own rows of a table.
	FromRows LimitSource = "rows"
)

// From is the source as a definition has it.
func (v LimitValue) From() string {
	if v.Source == FromRows {
		return string(v.Source)
	}
	return string(v.Source) + "." + v.Detail
}

// LimitEntry is one entry of a limit's `allow`: the settings of a target's offer, with the
// defaults filled in.
type LimitEntry struct {
	Target   string
	Settings map[string]any
}
