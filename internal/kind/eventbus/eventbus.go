// Package eventbus is the event-bus resource kind: a Custom Event Bus of Amazon EventBridge,
// which keeps each event for as long as a policy says (DD-64). What sends to it and what
// listens to it are connections, which come later. So it offers nothing yet.
package eventbus

import (
	"embed"
	"fmt"
	"io/fs"

	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

const (
	retentionField  = "retention_policy"
	retryField      = "retry_policy"
	protectionField = "deletion_protection"

	// The defaults are also in the module's variables.tf. A test compares the two.
	defaultDays       = 14
	defaultProtection = true

	// maxDays is the longest that a bus keeps an event:
	// https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-quota.html
	maxDays = 365
	// maxTryingMinutes is a day, the longest that EventBridge tries to deliver an event:
	// https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-custom-bus-retry.html
	maxTryingMinutes     = 24 * 60
	defaultTryingMinutes = maxTryingMinutes
)

// Kind is the event-bus resource kind.
type Kind struct {
	module fs.FS
}

// New returns the event-bus kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: sub}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return "event-bus" }

// Policies lists the kinds of policy that an event bus accepts.
func (Kind) Policies() []string { return []string{"policy/event-bus"} }

func intp(n int) *int { return &n }

// Schema returns the event-bus kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name:        "event-bus",
		Description: "An event bus of Amazon EventBridge, which keeps each event for some days. In this version of rdk no other definition can send to it or listen to it yet.",
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the name of the bus in AWS from it.",
				Example:     "events"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this bus is for. It is also the description of the bus in AWS, where a line break is a space and the end is cut at 512 characters.",
				Example:     "What happens in the shop"},
			{Name: retentionField, Type: schema.IdentifierType,
				Description: fmt.Sprintf("How long the bus keeps each event, by a name that a policy of yours defines. The default is a policy's, or %d days.", defaultDays),
				Example:     "two-weeks",
				Entry: []schema.Field{
					{Name: "days", Type: schema.IntType, Min: intp(1), Max: intp(maxDays), RdkDefault: defaultDays,
						Description: fmt.Sprintf("How many days the bus keeps each event, at most %d. An event that it still has can be sent again.", maxDays),
						Example:     "14"},
				}},
			{Name: protectionField, Type: schema.BoolType, RdkDefault: defaultProtection,
				Description: "Whether a deployment that would delete the bus is refused. Default true. To delete a bus, set this to false and deploy, and then remove the definition and deploy again. All events that it keeps go with it.",
				Example:     "false"},
		},
		ConnectionFields: []schema.Field{
			{Name: retryField, Type: schema.IdentifierType, EntriesIn: "retries",
				Description: "How long to keep trying to deliver an event, by a name that a policy of yours defines. The default is a policy's, or a day.",
				Example:     "patient",
				Entry: []schema.Field{
					{Name: "keep_trying_minutes", Type: schema.IntType, Min: intp(1), Max: intp(maxTryingMinutes), RdkDefault: defaultTryingMinutes,
						Description: "How long to keep trying, in minutes, at most a day. This is for an event on its way to the bus, and from the bus to a queue.",
						Example:     "1440"},
				}},
		},
	}
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// ModuleCall maps definition attrs to module inputs. What a policy gives comes from
// internal/settings, and the module has rdk's own values for what nobody says.
func (Kind) ModuleCall(attrs map[string]any) (map[string]any, error) {
	inputs := map[string]any{"description": attrs["description"]}
	if v, ok := attrs[protectionField]; ok {
		inputs[protectionField] = v
	}
	return inputs, nil
}

// NameInputs lists the inputs NameNeeds fills.
func (Kind) NameInputs() []string { return []string{"name"} }

// maxBusName is EventBridge's limit:
// https://docs.aws.amazon.com/AWSCloudFormation/latest/TemplateReference/aws-resource-eventsv2-eventbus.html
const maxBusName = 256

// NameNeeds is the name of the bus, which only has to differ from the account's others in the
// region.
func (Kind) NameNeeds(_ map[string]any, env naming.Environment) ([]naming.Need, error) {
	ns, err := naming.AWS("event-bus", env.Account, env.Region)
	if err != nil {
		return nil, err
	}
	return []naming.Need{{
		Input: "name", Label: "event bus", Namespace: ns,
		Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: maxBusName},
	}}, nil
}

// Outputs lists what other definitions may refer to. Neither gives any access.
func (Kind) Outputs(map[string]any) []string { return []string{"arn", "name"} }
