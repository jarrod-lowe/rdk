package policy

import (
	"fmt"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Alarms is the kind of policy that is about every alarm of the project: those that rdk makes
// by itself, and those of the kind alarms (DD-47). When an alarm goes off is for the policies
// of each kind to say, such as policy/queue.
const Alarms = Prefix + "alarms"

// The settings of a place that alarms go to.
const (
	PlaceTopic   = "topic"
	PlaceAccount = "account"
)

// SendField is whether alarms send messages. Its RdkDefault holds where no policy says.
func SendField() schema.Field {
	return schema.Field{Name: "send", Type: schema.BoolType, LessSafe: schema.LessSafeIf("alarms-silent", false), RdkDefault: true,
		Description: "Whether alarms send messages. One that does not still shows in AWS.", Example: "true"}
}

// PlaceField is where alarms go, as a field that would name an entry of this policy. No definition has
// it: only a default of the policy names a place (DD-85).
func PlaceField() schema.Field {
	return schema.Field{Name: schema.PolicyField("place"), Type: schema.IdentifierType, EntriesIn: "places", Example: "on-call",
		Description: "The name of a place, under places in this kind of policy.",
		Entry: []schema.Field{
			{Name: PlaceTopic, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Example: "on-call",
				Pattern:     `^[A-Za-z0-9_-]{1,256}$`,
				PatternHint: "the name of a standard SNS topic, such as on-call, and not its ARN (a FIFO topic cannot get alarms)",
				Description: "The name of the SNS topic, in the environment's own region."},
			{Name: PlaceAccount, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Example: `"111111111111"`,
				Pattern:     `^[0-9]{12}$`,
				PatternHint: "an AWS account number: 12 digits, in quotes",
				Description: "The number of the account that has the topic."},
		}}
}

// AlarmsKind is policy/alarms.
type AlarmsKind struct{}

// NewAlarms returns the kind policy/alarms.
func NewAlarms() AlarmsKind { return AlarmsKind{} }

// Name is the kind's name as written in a definition file's `kind:` field.
func (AlarmsKind) Name() string { return Alarms }

// Schema returns the field metadata.
func (AlarmsKind) Schema() schema.Kind {
	item := SendField()
	item.RdkDefault = nil
	place := PlaceField()
	settings, _ := byType(place.Entry, false, func(schema.Field) bool { return true })
	settings[0].Required = true // the topic
	settings[1].Description += " Without it, the topic is in the environment's own account."
	defaults, _ := byType([]schema.Field{place}, false, func(schema.Field) bool { return true })
	const example = "{ topic: { default: on-call, dev: dev-alarms } }"
	return schema.Kind{
		Name:        Alarms,
		Description: "What holds for every alarm of the project: whether it sends messages, and where to. That is for the alarms that rdk makes by itself, and for those of your own. When an alarm goes off is in the policy of what it is about, such as policy/queue.",
		Data:        schema.HandlesNoData,
		Validate:    func(attrs map[string]any) *schema.FieldError { return validateAlarms(attrs, item.Name, place) },
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Policy name, a resource name. It shares its namespace with resources and environments, and is in no name in AWS.",
				Example:     "quiet"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this policy is for.",
				Example:     "Development environments send no alarms"},
			{Name: item.Name, Type: schema.MapType, Item: &item,
				Description: "Whether alarms send messages, for each type of environment (dev, stage or prod), and " + Default + " for each type that is not listed. " +
					"They do where nothing is said. An alarm that does not send still shows in AWS.",
				Example: "{ default: true, dev: false }"},
			{Name: place.EntriesIn, Type: schema.MapType,
				Description: "The places that alarms can go to, by the names that you choose. rdk makes no topic: its owner does, and lets CloudWatch in each account publish to it.",
				Example:     "{ on-call: " + example + " }",
				Item: &schema.Field{Type: schema.ObjectType, Fields: settings,
					Description: "One place.", Example: example}},
			{Name: "defaults", Type: schema.ObjectType, Fields: defaults,
				Description: "Which place the alarms go to. An alarm_topic in the deployment file comes before it.",
				Example:     "{ place: { default: on-call } }"},
		},
	}
}

// validateAlarms refuses a policy that says nothing, or a part of it with no value, as either is more likely
// a mistake.
func validateAlarms(attrs map[string]any, send string, place schema.Field) *schema.FieldError {
	says := false
	nothing := func(field string, values any, hint string) *schema.FieldError {
		if m, _ := values.(map[string]any); len(m) > 0 {
			says = true
			return nil
		}
		return &schema.FieldError{Code: diag.CodeMissingField, Field: field,
			Summary: fmt.Sprintf("%q has no value, so it says nothing", field), Hint: hint}
	}
	const byType = "add one for " + Default + " or for a type of environment, for example "
	if values, ok := attrs[send]; ok {
		if fe := nothing(send, values, byType+"{ default: true, dev: false }"); fe != nil {
			return fe
		}
	}
	if values, ok := attrs[place.EntriesIn]; ok {
		if fe := nothing(place.EntriesIn, values, "add a place, for example on-call: { topic: { default: on-call } }"); fe != nil {
			return fe
		}
	}
	defaults, _ := attrs["defaults"].(map[string]any) // parse adds an empty one
	if values, ok := defaults[place.EntryBlock()]; ok {
		if fe := nothing("defaults."+place.EntryBlock(), values, byType+"{ default: on-call }"); fe != nil {
			return fe
		}
	}
	if says {
		return nil
	}
	return &schema.FieldError{Code: diag.CodeMissingField, Field: send,
		Summary: "the policy has no send, no places and no defaults, so it says nothing",
		Hint:    "add one, for example send: { default: true, dev: false }"}
}
