package schema

// What rdk records of what a definition does (DD-90): its log, and the traces of its calls. A definition has a
// connection to each without saying so, and names one among its `connections` only to change something. No resource
// can have such a name.
const (
	LogsName   = "$logs"
	TracesName = "$traces"
)

// The module inputs with the settings of the two, which are also how the settings are called in the list of them all.
const (
	InputLogs   = "logs"
	InputTraces = "traces"
)

// The settings of a log and of traces, as an entry of a policy/logs or a policy/traces has them.
const (
	KeepDays    = "keep_days"
	LowestLevel = "lowest_level"
	RecordField = "record"
)

// InputRecordClass is the member of InputLogs with the classification of the log, if it is not the definition's.
const InputRecordClass = "classification"

// InputRecordKey is the member of InputLogs with the ARN of the log's key, if that is one of the project's.
const InputRecordKey = "encryption_key_arn"

// TraceRetentionDays is how long X-Ray keeps a trace, which nobody can change:
// https://docs.aws.amazon.com/general/latest/gr/xray.html
const TraceRetentionDays = 30

// Records is which of the two a definition has.
type Records struct {
	Logs bool
	// Levels says that the lines of the log have levels, of which the definition can choose the lowest.
	Levels bool
	Traces bool
	// NoLogs and NoTraces are why there is none, as a sentence with no full stop.
	NoLogs, NoTraces string
}

// RecordSettingName is a setting of a log or of traces for a person, such as $logs.keep_days. Any other setting
// has its own name.
func RecordSettingName(path ...string) string {
	name := SettingName(path...)
	if len(path) > 1 && (path[0] == InputLogs || path[0] == InputTraces) {
		return "$" + name
	}
	return name
}
