package schema

// What a kind says of the data that its definitions handle (DD-78): where it is, how old a version of TLS lets it
// in or out, and how long the logs about it are kept. internal/classification compares that with what the
// definition's classification allows.

// Versions of TLS, as a data classification names them.
const (
	TLS10 = "1.0"
	TLS12 = "1.2"
	TLS13 = "1.3"
)

// What a kind says in place of a version of TLS.
const (
	// TLSNoWayIn is for what nobody connects to. It only calls others, which say theirs.
	TLSNoWayIn = "no way in"
	// TLSUnknown is for what rdk cannot look into, such as a module of the user's. The README lists it.
	TLSUnknown = "unknown"
)

// DataPlace is one place where data is stored or processed, or to which it is sent.
type DataPlace struct {
	// Region is a Region that the definition names. If it is empty, and Worldwide is too, it is the environment's.
	Region string
	// Worldwide is why it can be in any Region, in words that go after "its data", such as "is kept all over the
	// world". No list of Regions has that.
	Worldwide string
	// Field is the definition's field that decides it, if there is one.
	Field string
}

// DataLog is a log about the data, or that can have some of it.
type DataLog struct {
	Name string // such as "the function's log"
	Days int
	// Field is the setting that decides it. It is empty if nobody can choose.
	Field string
}

// DataHandled is what a definition does with its data in one environment. A test over the registry finds a kind
// that leaves out Places or OldestTLS, or a log that its module makes.
type DataHandled struct {
	Places []DataPlace
	// MorePlaces is for what AWS alone knows. The kind's module gets the Regions, as InputRegions, and checks it
	// when Terraform runs.
	MorePlaces bool
	// CallsAWS is for code of the user's, with a role that is held to the Regions too (InputRegions). An exception can
	// let it call AWS in a Region where it has no data itself.
	CallsAWS bool
	// OldestTLS is the oldest version of TLS with which someone can get in, or TLSNoWayIn or TLSUnknown.
	OldestTLS string
	// TLSHint is what to do about it, if there is something.
	TLSHint string
	Logs    []DataLog
}

// DataIn is one environment, for the question what a definition does with its data there.
type DataIn struct {
	Settings
	// OwnName is whether it has a domain name of its own there.
	OwnName bool
}

// RegionRule is where the data of one definition may be, for its module.
type RegionRule struct {
	// Allowed is the Regions of its classification, and those that an exception accepts without a word. Accepted is
	// those of which an exception warns. Both are sorted.
	Allowed, Accepted []string
	// Level is what any other Region is: error, warning or ignore, as in a policy/data-classification.
	Level string
}
