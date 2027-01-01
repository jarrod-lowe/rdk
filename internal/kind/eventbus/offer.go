package eventbus

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/events"
	"github.com/jarrod-lowe/rdk/internal/kind/alarm"
	"github.com/jarrod-lowe/rdk/internal/kind/encryptionkey"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

const (
	outputARN = "arn"
	// ValueARN is what a connection calls it for steps that send.
	ValueARN = "arn"
	alarmDay = 24 * 60 // minutes
)

// RetryPolicy is the setting of a connection for how long to try.
func RetryPolicy() schema.Field {
	return schema.Field{Name: retryField, Type: schema.IdentifierType, EntriesIn: "retries",
		Description: "How long to keep trying to deliver an event, by a name that a policy of yours defines. The default is a policy's. The default policy tries for a day.",
		Example:     "patient",
		Entry: []schema.Field{
			{Name: "keep_trying_minutes", Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: intp(1), Max: intp(maxTryingMinutes), RdkDefault: defaultTryingMinutes,
				Description: "How long to keep trying, in minutes, at most a day. This is for an event on its way to the bus, and from the bus to a queue or a step function.",
				Example:     "1440"},
		}}
}

// The limits of the alarms, for what sends and for what listens.
const (
	unsent, minutes, failed = 1, 15, 1
	undelivered, unrecorded = 1, 1
)

func senderLimits() []schema.Field {
	// An alarm of CloudWatch looks back over a day at most, and AWS keeps a change for a day.
	ofADay := func(name, of string) schema.Field {
		f := alarm.Minutes(name, minutes, of)
		f.Max = intp(alarmDay)
		f.Description = strings.Replace(f.Description, "At most 7 days.", "At most a day.", 1)
		return f
	}
	return []schema.Field{
		alarm.Count("unsent", unsent, "events that did not reach the bus"),
		ofADay("waiting_minutes", "events that wait for the bus"),
		ofADay("behind_minutes", "a relay that has not read a change yet"),
		alarm.Count("relay_errors", failed, "crashes of the relay in 5 minutes"),
	}
}

func listenerLimits() []schema.Field {
	return []schema.Field{
		alarm.Count("undelivered", undelivered, "records of events that were not delivered"),
		alarm.Count("unrecorded", unrecorded, "such events in 5 minutes that AWS could not even leave a record of"),
	}
}

const (
	sendersAlarms = "a table that sends events"
	queuesAlarms  = "a queue or a step function that gets events"
)

func sendersDefault() string {
	return fmt.Sprintf("%d event that was not sent, for events that have waited %d minutes for the bus, for a relay that is %d minutes behind, and for %d crash of it", unsent, minutes, minutes, failed)
}

func queuesDefault() string {
	return fmt.Sprintf("%d event that was not delivered, and for %d that AWS could not leave a record of", undelivered, unrecorded)
}

// AlarmPolicy is the setting of a connection for when the alarms of the one that connects go off. One name in a
// policy has the limits for tables, and for queues and step functions.
func AlarmPolicy() schema.Field {
	return alarm.PolicyField(sendersAlarms+", or for "+queuesAlarms, sendersDefault()+". For a queue or a step function, it is for "+queuesDefault(), append(senderLimits(), listenerLimits()...)...)
}

// SenderAlarms is AlarmPolicy with what is for a table only, and ListenerAlarms for a queue and a step function.
func SenderAlarms() schema.Field {
	return alarm.PolicyField(sendersAlarms, sendersDefault(), senderLimits()...)
}

// ListenerAlarms is that for what gets events.
func ListenerAlarms() schema.Field {
	return alarm.PolicyField(queuesAlarms, queuesDefault(), listenerLimits()...)
}

// SendActions is what sending to a bus takes. Only this one sends to a bus of this sort.
func SendActions() []string { return []string{"events:PutRawEvents"} }

// Offer is the leave to send, and what to send. Only a table can take it.
func (Kind) Offer() offer.Offer {
	return offer.Offer{
		Description: "Events, which a table's changed rows give.",
		Requires:    []offer.Capability{offer.Principal, offer.SendsEvents},
		Several:     true,
		Settings:    events.Settings([]schema.Field{RetryPolicy(), SenderAlarms()}),
	}
}

// Offers is that, and the events that others send, for a queue, and for a step function, whose steps can send too.
func (k Kind) Offers() []offer.Offer {
	return []offer.Offer{{
		Description: "Events that start jobs, or leave for the steps to send one.",
		Requires:    []offer.Capability{offer.Principal, offer.GetsEvents, offer.WritesEvents},
		Several:     true,
		Settings:    events.StepSettings([]schema.Field{RetryPolicy(), ListenerAlarms()}),
	}, k.Offer(), {
		Description: "Events that tables and step functions send, for a queue.",
		Requires:    []offer.Capability{offer.GetsEvents},
		Several:     true,
		Settings:    events.HeardSettings([]schema.Field{RetryPolicy(), ListenerAlarms()}),
	}}
}

// CheckConnection refuses what no table, queue or step function could do. What a queue asks of the events of others is checked with
// all of the definitions together.
func (Kind) CheckConnection(_ string, _, settings map[string]any, consumer []offer.Capability) *schema.FieldError {
	if offer.Has(consumer, offer.WritesEvents) {
		_, _, err := events.ParseStep(settings)
		return err
	}
	if offer.Has(consumer, offer.GetsEvents) {
		_, err := events.ParseHeard(settings)
		return err
	}
	_, err := events.Parse(settings)
	return err
}

// Edge says what a connection means.
func (Kind) Edge(_, settings map[string]any) offer.Edge {
	if names, ok := settings[events.EventsField].([]string); ok {
		all := strings.Join(names, ", ")
		return offer.Edge{Type: "gets " + all, Description: "gets the events " + all + " from", Data: offer.DataToConsumer, Carries: offer.CarriesData}
	}
	name, _ := settings["event"].(string)
	return offer.Edge{Type: "event " + name, Description: "sends the event " + name + " to", Data: offer.DataToTarget, Carries: offer.CarriesData}
}

// Effects is leave to send to this bus only. What gets events has none: it is EventBridge that sends to it, with a role that
// its own module makes. AWS looks for the use of the bus's key in the sender's own leave, to decrypt only:
// https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-custom-bus-encryption.html
// Steps that send need the bus's ARN too, for their arguments.
func (Kind) Effects(_ string, attrs, settings map[string]any, _ []string, consumer []offer.Capability) ([]offer.Effect, error) {
	if _, listens := settings[events.EventsField]; listens {
		return nil, nil
	}
	out := []offer.Effect{offer.Policy("Allow", slices.Clone(SendActions()), []offer.Value{offer.RefTo(outputARN, "")})}
	for _, s := range encryptionkey.Use(attrs, "events", encryptionkey.Decrypt) {
		out = append(out, offer.PolicyWith(s))
	}
	if offer.Has(consumer, offer.WritesEvents) {
		out = append(out, offer.Pair(ValueARN, offer.RefTo(outputARN, ""), offer.AtLeast(len("arn:aws:events:us-east-1:123456789012:event-busv2/x/"))))
	}
	return out, nil
}
