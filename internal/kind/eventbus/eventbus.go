// Package eventbus is the event-bus resource kind: a Custom Event Bus of Amazon EventBridge,
// which keeps each event for as long as a policy says (DD-64). Tables connect to it, and send it
// events. Queues connect to it, and get them.
package eventbus

import (
	"embed"
	"fmt"
	"io/fs"
	"maps"

	"github.com/jarrod-lowe/rdk/internal/events"
	"github.com/jarrod-lowe/rdk/internal/kind/encryptionkey"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module sharing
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
	module, sharing fs.FS
}

// New returns the event-bus kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	sharing, err := fs.Sub(moduleFS, "sharing")
	if err != nil {
		panic(err) // unreachable, likewise
	}
	return Kind{module: sub, sharing: sharing}
}

// Name is the kind's name as written in a definition file's `kind:` field.
const Name = "event-bus"

// Name is that.
func (Kind) Name() string { return Name }

// Policies lists the kinds of policy that an event bus accepts.
func (Kind) Policies() []string { return []string{"policy/event-bus"} }

func intp(n int) *int { return &n }

// Schema returns the event-bus kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name:        Name,
		Description: "An event bus of Amazon EventBridge, which keeps each event for some days. A dynamodb-table connects to it to send events about its rows, a queue to get them, and a stepfunction to do either.",
		Data:        schema.HandlesData,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the name of the bus in AWS from it.",
				Example:     "events"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this bus is for. It is also the description of the bus in AWS, where a line break is a space and the end is cut at 512 characters.",
				Example:     "What happens in the shop"},
			schema.DataClassificationField(),
			{Name: retentionField, Type: schema.IdentifierType,
				Description: fmt.Sprintf("How long the bus keeps each event, by a name that a policy of yours defines. The default is a policy's, or %d days.", defaultDays),
				Example:     "two-weeks",
				Entry: []schema.Field{
					{Name: "days", Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: intp(1), Max: intp(maxDays), RdkDefault: defaultDays,
						Description: fmt.Sprintf("How many days the bus keeps each event, at most %d. An event that it still has can be sent again.", maxDays),
						Example:     "14"},
				}},
			schema.EncryptionKeyField("the events that the bus keeps", "Events that are there already stay readable."),
			{Name: protectionField, Type: schema.BoolType, LessSafe: schema.LessSafeIf("deletion-protection-off", false), RdkDefault: defaultProtection,
				Description: "Whether a deployment that would delete the bus is refused. Default true. To delete a bus, set this to false and deploy, and then remove the definition and deploy again. All events that it keeps go with it.",
				Example:     "false"},
			events.PermissionsSetting(),
		},
		ConnectionFields: []schema.Field{RetryPolicy(), AlarmPolicy()},
		Findings: []schema.Field{{Name: RoleEverywhere, Type: schema.StringType, Choices: schema.Levels(), RdkDefault: schema.LevelWarning, LessSafe: schema.LessSafeIf("shared-events-unchecked", schema.LevelIgnore),
			Description: "One of the granted_to_roles of a bus is the same in every environment, so that one role could get the events of both test and production.", Example: schema.LevelError}},
		Validate: events.CheckPermissions,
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
	maps.Copy(inputs, encryptionkey.BusInputs(attrs))
	return inputs, nil
}

// RoleEverywhere is the finding for roles that may have a bus's events in every environment alike.
const RoleEverywhere = "role_in_every_environment"

// SubscribePermissions is what roles outside the project may subscribe to (DD-91).
func (Kind) SubscribePermissions(attrs map[string]any) []events.Permission {
	return events.Permissions(attrs)
}

// SharingFS is the part of the module for that.
func (k Kind) SharingFS() fs.FS { return k.sharing }

// References is the key that encrypts the events.
func (Kind) References(attrs map[string]any) []offer.Reference {
	return encryptionkey.References(attrs)
}

// KeyGrants is EventBridge, for this bus. Every key has it, so that the bus can leave one.
func (Kind) KeyGrants(map[string]any) schema.KeyGrants { return schema.KeyGrants{EventBus: true} }

// NameInputs lists the inputs NameNeeds fills.
func (Kind) NameInputs() []string { return []string{"name"} }

// maxBusName is EventBridge's limit:
// https://docs.aws.amazon.com/AWSCloudFormation/latest/TemplateReference/aws-resource-eventsv2-eventbus.html
const maxBusName = 256

// NameNeeds is the name of the bus, which only has to differ from the account's others in the
// region.
func (Kind) NameNeeds(_ map[string]any, env naming.Environment) ([]naming.Need, error) {
	ns, err := naming.AWS(Name, env.Account, env.Region)
	if err != nil {
		return nil, err
	}
	return []naming.Need{{
		Input: "name", Label: "event bus", Namespace: ns,
		Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: maxBusName},
	}}, nil
}

// Outputs lists what other definitions may refer to. Neither gives any access.
func (Kind) Outputs(map[string]any) []string { return []string{outputARN, "name"} }

// DataHandled says that the events are in the environment's Region.
func (Kind) DataHandled(attrs map[string]any, _ schema.DataIn) schema.DataHandled {
	return schema.DataHandled{Places: []schema.DataPlace{{}}, OldestTLS: schema.TLS12, AtRest: schema.KeyOf(attrs)}
}
