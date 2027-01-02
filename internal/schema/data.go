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

// AtRest is what a kind says of the encryption of what it stores (DD-84).
type AtRest string

const (
	// AtRestNothing is for what keeps no data of the project's. It only passes data on, or works on it.
	AtRestNothing AtRest = "stores nothing"
	// AtRestAWSKey is for what has a key of AWS's, and could have one of the project's (EncryptionKeyField).
	AtRestAWSKey AtRest = "a key of AWS's"
	// AtRestOwnKey is for what has one of the project's.
	AtRestOwnKey AtRest = "a key of the project's"
	// AtRestOnlyAWSKey is for what has a key of AWS's, and that rdk cannot give another yet.
	AtRestOnlyAWSKey AtRest = "only a key of AWS's"
	// AtRestUnknown is for what rdk cannot look into, such as a module of the user's.
	AtRestUnknown AtRest = "unknown"
)

// KeyOf is the answer of a kind with EncryptionKeyField.
func KeyOf(attrs map[string]any) AtRest {
	if key, _ := attrs[EncryptionKey].(string); key != "" {
		return AtRestOwnKey
	}
	return AtRestAWSKey
}

// KeyGrants is whom a key's own policy has to let in for one store that uses it, as they have no role of the project's
// whose policy could say so.
type KeyGrants struct {
	// CDN is the definition of the cdn that serves the store's files, or empty.
	CDN string
	// EventBus is for an event bus, whose events EventBridge encrypts as itself. Every key of the project lets it in, as the
	// bus may have used any of them before.
	EventBus bool
	// Senders is for a queue to which something outside the project may send. Its module has OutputSenders.
	Senders bool
}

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
// that leaves out Places, OldestTLS or AtRest, or a log that its module makes.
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
	// AtRest is whose key encrypts what it stores. Its log does not count here: the definition says under $logs which key that has.
	AtRest AtRest
	Logs   []DataLog
	// Traces says that X-Ray gets traces of it, which AWS keeps for TraceRetentionDays.
	Traces bool
}

// DataIn is one environment, for the question what a definition does with its data there.
type DataIn struct {
	Settings
	// OwnName is whether it has a domain name of its own there.
	OwnName bool
}

// KeptLog is a log of a definition that is kept for as long as its $logs say there (DD-90).
func (in DataIn) KeptLog(name string) []DataLog {
	kept, _ := in.Get(InputLogs, KeepDays)
	days, _ := kept.(int)
	return []DataLog{{Name: name, Days: days, Field: SettingName(InputLogs, KeepDays)}}
}

// RegionRule is where the data of one definition may be, for its module.
type RegionRule struct {
	// Allowed is the Regions of its classification, and those that an exception accepts without a word. Accepted is
	// those of which an exception warns. Both are sorted.
	Allowed, Accepted []string
	// Level is what any other Region is: error, warning or ignore, as in a policy/data-classification.
	Level string
}
