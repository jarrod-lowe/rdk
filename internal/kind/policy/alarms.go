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

// SendField is whether alarms send messages. Its RdkDefault holds where no policy says.
func SendField() schema.Field {
	return schema.Field{Name: "send", Type: schema.BoolType, RdkDefault: true,
		Description: "Whether alarms send messages. One that does not still shows in AWS.", Example: "true"}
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
	return schema.Kind{
		Name:        Alarms,
		Description: "What holds for every alarm of the project: whether it sends messages. That is for the alarms that rdk makes by itself, and for those of your own. When an alarm goes off is in the policy of what it is about, such as policy/queue.",
		Data:        schema.HandlesNoData,
		Validate: func(attrs map[string]any) *schema.FieldError {
			if values, _ := attrs[item.Name].(map[string]any); len(values) == 0 {
				return &schema.FieldError{Code: diag.CodeMissingField, Field: item.Name,
					Summary: fmt.Sprintf("%q has no value, so the policy says nothing", item.Name),
					Hint:    "add one for " + Default + " or for a type of environment, for example { default: true, dev: false }"}
			}
			return nil
		},
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Policy name, a resource name. It shares its namespace with resources and environments, and is in no name in AWS.",
				Example:     "quiet"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this policy is for.",
				Example:     "Development environments send no alarms"},
			{Name: item.Name, Type: schema.MapType, Required: true, Item: &item,
				Description: "Whether alarms send messages, for each type of environment (dev, stage or prod), and " + Default + " for each type that is not listed. " +
					"They do where nothing is said. An alarm that does not send still shows in AWS.",
				Example: "{ default: true, dev: false }"},
		},
	}
}
