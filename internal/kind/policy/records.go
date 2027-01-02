package policy

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Logs and Traces are the kinds of policy about the logs and the traces of every definition that has one (DD-90),
// whatever its kind. A definition names an entry of them with $logs or $traces, among its connections.
const (
	Logs   = Prefix + schema.InputLogs
	Traces = Prefix + schema.InputTraces
)

// rdk's own values, which are what it did before there were these policies. The modules have the same. A test
// over the registry compares them.
const (
	defaultKeepDays    = 30
	defaultLowestLevel = "info"
	defaultRecord      = true
)

// For the audit report (DD-88) no value of the three settings is less safe. Less is recorded with one, and more can be seen
// by somebody with the other, and a strict classification can ask for no traces. The report says where they differ.

// LogField is how $logs names an entry of a policy/logs. The RdkDefault of each setting holds where no policy says.
func LogField() schema.Field {
	return schema.Field{Name: schema.PolicyField("log"), Type: schema.IdentifierType, EntriesIn: "logs", Example: "brief",
		Description: fmt.Sprintf("How long the log is kept and what is in it, by a name that a policy of yours defines. The default is a policy's. The default policy keeps logs for %d days, from %s up.", defaultKeepDays, defaultLowestLevel),
		Entry: []schema.Field{
			{Name: schema.KeepDays, Type: schema.IntType, LessSafe: schema.NoneLessSafe, IntChoices: schema.LogRetentionDays, RdkDefault: defaultKeepDays, Example: "30",
				Description: fmt.Sprintf("How many days a log is kept. A lower number deletes the older lines at the next deployment. The default is %d.", defaultKeepDays)},
			{Name: schema.LowestLevel, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Choices: []string{"debug", "info", "warn", "error"}, RdkDefault: defaultLowestLevel, Example: "info",
				Description: "The lowest level of a line that is written with slog or the log package. It is for the logs of functions, as no other log has lines with levels to choose from. The default is " + defaultLowestLevel + "."},
		}}
}

// TraceField is how $traces names an entry of a policy/traces.
func TraceField() schema.Field {
	return schema.Field{Name: schema.PolicyField("trace"), Type: schema.IdentifierType, EntriesIn: "traces", Example: "never",
		Description: "Whether traces are recorded, by a name that a policy of yours defines. The default is a policy's. The default policy records them.",
		Entry: []schema.Field{
			{Name: schema.RecordField, Type: schema.BoolType, LessSafe: schema.NoneLessSafe, RdkDefault: defaultRecord, Example: "false",
				Description: fmt.Sprintf("Whether traces are recorded. AWS keeps them for %d days. Without them, the function may not send any, whatever its code does. The default is true.", schema.TraceRetentionDays)},
		}}
}

// General is the fields that name an entry of a kind of policy that is about no one kind of definition. There are none
// for any other policy.
func General(policyKind string) []schema.Field {
	switch policyKind {
	case Alarms:
		return []schema.Field{PlaceField()}
	case Logs:
		return []schema.Field{LogField()}
	case Traces:
		return []schema.Field{TraceField()}
	}
	return nil
}

// RecordsKind is policy/logs or policy/traces.
type RecordsKind struct {
	name, about   string
	asks          schema.Field
	entry, chosen string // an entry to copy, and its name
}

// NewLogs returns the kind policy/logs.
func NewLogs() RecordsKind {
	return RecordsKind{Logs, "how long logs are kept, and what is in them", LogField(), "{ keep_days: { default: 7, prod: 90 }, lowest_level: { default: debug, prod: info } }", "normal"}
}

// NewTraces returns the kind policy/traces.
func NewTraces() RecordsKind {
	return RecordsKind{Traces, "whether traces are recorded", TraceField(), "{ record: { default: false } }", "never"}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (k RecordsKind) Name() string { return k.name }

// Schema returns the field metadata.
func (k RecordsKind) Schema() schema.Kind {
	settings, _ := byType(k.asks.Entry, false, func(schema.Field) bool { return true })
	defaults, _ := byType([]schema.Field{k.asks}, false, func(schema.Field) bool { return true })
	what := strings.TrimPrefix(k.name, Prefix)
	return schema.Kind{
		Name: k.name,
		Description: fmt.Sprintf("What holds for the %s of every definition that has some: %s. A definition asks for an entry by its name, with %s under $%s in its connections, and the rest get the one that the policy's defaults name.",
			what, k.about, k.asks.Name, what),
		Data:     schema.HandlesNoData,
		Validate: k.validate,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Policy name, a resource name. It shares its namespace with resources and environments, and is in no name in AWS.",
				Example:     "our-" + what},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this policy is for.",
				Example:     strings.ToUpper(k.about[:1]) + k.about[1:]},
			{Name: k.asks.EntriesIn, Type: schema.MapType,
				Description: "What a definition can ask for with " + k.asks.Name + ", by the names that you choose.",
				Example:     "{ " + k.chosen + ": " + k.entry + " }",
				Item: &schema.Field{Type: schema.ObjectType, Fields: settings,
					Description: "What one name means. rdk's own value holds for what it leaves out.", Example: k.entry}},
			{Name: "defaults", Type: schema.ObjectType, Fields: defaults,
				Description: "Which entry holds for what names none. Without it, rdk's own values do.",
				Example:     "{ " + k.asks.EntryBlock() + ": { default: " + k.chosen + " } }"},
		},
	}
}

// validate refuses a policy that says nothing, or a part of it with no value, as either is more likely a mistake.
func (k RecordsKind) validate(attrs map[string]any) *schema.FieldError {
	missing := func(field, problem, hint string) *schema.FieldError {
		return &schema.FieldError{Code: diag.CodeMissingField, Field: field, Summary: fmt.Sprintf("%q %s, so it says nothing", field, problem), Hint: hint}
	}
	block := k.asks.EntriesIn
	entries, given := attrs[block].(map[string]any)
	if given && len(entries) == 0 {
		return missing(block, "has no entry", "add one, for example "+k.chosen+": "+k.entry)
	}
	for _, name := range slices.Sorted(maps.Keys(entries)) {
		settings, _ := entries[name].(map[string]any)
		if len(settings) == 0 {
			return missing(block+"."+name, "has no setting", "add one, for example "+k.entry)
		}
		for _, setting := range slices.Sorted(maps.Keys(settings)) {
			if values, _ := settings[setting].(map[string]any); len(values) == 0 {
				return noValue(block + "." + name + "." + setting)
			}
		}
	}
	defaults, _ := attrs["defaults"].(map[string]any) // parse adds an empty one
	values, given := defaults[k.asks.EntryBlock()].(map[string]any)
	if given && len(values) == 0 {
		return noValue("defaults." + k.asks.EntryBlock())
	}
	if len(entries)+len(values) > 0 {
		return nil
	}
	return &schema.FieldError{Code: diag.CodeMissingField, Field: block,
		Summary: fmt.Sprintf("the policy has no %s and no defaults, so it says nothing", block),
		Hint:    "add one, for example " + block + ": { " + k.chosen + ": " + k.entry + " }"}
}
