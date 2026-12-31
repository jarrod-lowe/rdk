package eventbus

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/events"
	"github.com/jarrod-lowe/rdk/internal/kind/alarm"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

const (
	outputARN = "arn"
	alarmDay  = 24 * 60 // minutes
)

// RetryPolicy is the setting of a connection for how long to try.
func RetryPolicy() schema.Field {
	return schema.Field{Name: retryField, Type: schema.IdentifierType, EntriesIn: "retries",
		Description: "How long to keep trying to deliver an event, by a name that a policy of yours defines. The default is a policy's. The default policy tries for a day.",
		Example:     "patient",
		Entry: []schema.Field{
			{Name: "keep_trying_minutes", Type: schema.IntType, Min: intp(1), Max: intp(maxTryingMinutes), RdkDefault: defaultTryingMinutes,
				Description: "How long to keep trying, in minutes, at most a day. This is for an event on its way to the bus, and from the bus to a queue.",
				Example:     "1440"},
		}}
}

// AlarmPolicy is the setting of a connection for when the alarms of the one that connects go off.
func AlarmPolicy() schema.Field {
	const unsent, minutes, failed = 1, 15, 1
	// An alarm of CloudWatch looks back over a day at most, and AWS keeps a change for a day.
	ofADay := func(name, of string) schema.Field {
		f := alarm.Minutes(name, minutes, of)
		f.Max = intp(alarmDay)
		f.Description = strings.Replace(f.Description, "At most 7 days.", "At most a day.", 1)
		return f
	}
	return alarm.PolicyField("a table that sends events",
		fmt.Sprintf("%d event that was not sent, for events that have waited %d minutes for the bus, for a relay that is %d minutes behind, and for %d crash of it", unsent, minutes, minutes, failed), "",
		alarm.Count("unsent", unsent, "events that did not reach the bus"),
		ofADay("waiting_minutes", "events that wait for the bus"),
		ofADay("behind_minutes", "a relay that has not read a change yet"),
		alarm.Count("relay_errors", failed, "crashes of the relay in 5 minutes"))
}

// SendActions is what sending to a bus takes. Only this one sends to a bus of this sort.
func SendActions() []string { return []string{"events:PutRawEvents"} }

// Offer is the leave to send, and what to send. Only a table can take it.
func (Kind) Offer() offer.Offer {
	return offer.Offer{
		Description: "Events, which a table's changed rows give.",
		Requires:    []offer.Capability{offer.Principal, offer.SendsEvents},
		Several:     true,
		Settings:    events.Settings([]schema.Field{RetryPolicy(), AlarmPolicy()}),
	}
}

// CheckConnection refuses what no table could do.
func (Kind) CheckConnection(_ string, _, settings map[string]any, _ []offer.Capability) *schema.FieldError {
	_, err := events.Parse(settings)
	return err
}

// Edge says what a connection means.
func (Kind) Edge(_, settings map[string]any) offer.Edge {
	name, _ := settings["event"].(string)
	return offer.Edge{Type: "event " + name, Description: "sends the event " + name + " to", Data: offer.DataToTarget}
}

// Effects is leave to send to this bus only.
func (Kind) Effects(string, map[string]any, map[string]any, []string, []offer.Capability) ([]offer.Effect, error) {
	return []offer.Effect{offer.Policy("Allow", slices.Clone(SendActions()), []offer.Value{offer.RefTo(outputARN, "")})}, nil
}
