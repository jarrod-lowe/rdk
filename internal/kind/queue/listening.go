package queue

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/events"
	"github.com/jarrod-lowe/rdk/internal/kind/alarm"
	"github.com/jarrod-lowe/rdk/internal/kind/eventbus"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// What a queue does as a consumer: it connects to event buses, and gets their events (DD-64).

// heardAttr is where WithConnections puts what the queue gets in its attributes. No field can have a name
// with a space.
const heardAttr = "events heard"

// maxHeard is how many entries a queue can have for all its buses. Each is a subscriber, and one alarm looks at
// them all: an alarm can take 10 metrics.
// https://docs.aws.amazon.com/AmazonCloudWatch/latest/monitoring/cloudwatch_limits.html
const maxHeard = 10

// WithConnections adds what the queue's connections say. One with something wrong is left out, as the
// resolver reports it.
func (Kind) WithConnections(attrs map[string]any, to []emit.Connected) map[string]any {
	var heard []events.Heard
	for _, c := range to {
		if c.Kind != eventbus.Name {
			continue
		}
		if h, err := events.ParseHeard(c.Settings); err == nil {
			h.Bus, h.Entry = c.Target, c.Entry
			heard = append(heard, h)
		}
	}
	if len(heard) == 0 {
		return attrs
	}
	slices.SortStableFunc(heard, func(a, b events.Heard) int {
		if a.Bus != b.Bus {
			return strings.Compare(a.Bus, b.Bus)
		}
		return a.Entry - b.Entry
	})
	out := make(map[string]any, len(attrs)+1)
	for k, v := range attrs {
		out[k] = v
	}
	out[heardAttr] = heard
	return out
}

// HeardEvents implements kind.EventListener.
func (Kind) HeardEvents(attrs map[string]any) []events.Heard {
	heard, _ := attrs[heardAttr].([]events.Heard)
	return heard
}

func (k Kind) listens(attrs map[string]any) bool { return len(k.HeardEvents(attrs)) > 0 }

// Capabilities lists what a queue can take from a connection.
func (Kind) Capabilities() []offer.Capability { return []offer.Capability{offer.GetsEvents} }

// TargetKinds is what a queue can connect to.
func (Kind) TargetKinds() []string { return []string{eventbus.Name} }

// DeliveredKey is never asked for: a bus gives no values.
func (Kind) DeliveredKey(_, key string) string { return key }

// CheckKey refuses every value, as a queue has no place for one.
func (Kind) CheckKey(key string) error {
	return fmt.Errorf("a queue takes no values, and got %q", key)
}

// CheckReceived checks the entries together.
func (k Kind) CheckReceived(attrs map[string]any, _ []offer.Rendered, _ []naming.Environment) []schema.FieldError {
	heard := k.HeardEvents(attrs)
	var out []schema.FieldError
	if len(heard) > maxHeard {
		out = append(out, schema.FieldError{Code: diag.CodeEventEntriesTooMany, Field: "connections",
			Summary: fmt.Sprintf("the queue has %d entries for event buses, and can have %d", len(heard), maxHeard),
			Hint:    "one entry can name several events, if one filter is right for all of them. Or use a second queue: one function can handle both"})
	}
	var first *events.Heard // that names limits for the alarms
	for i, h := range heard {
		switch {
		case h.Alarm == "":
		case first == nil:
			first = &heard[i]
		case h.Alarm != first.Alarm:
			out = append(out, schema.FieldError{Code: diag.CodeEventPoliciesDiffer, Field: h.At(events.AlarmField),
				Summary: fmt.Sprintf("the alarm_policy is %q, and %q is %q. A queue has one set of alarms for all the events that it gets", h.Alarm, first.At(events.AlarmField), first.Alarm),
				Hint:    "give the same one, or give it in one entry only"})
		}
	}
	return out
}

// ConnectionInputs gives nothing, as ModuleCall has it all.
func (Kind) ConnectionInputs(effects []offer.Rendered) (map[string]any, error) {
	if len(effects) > 0 {
		return nil, fmt.Errorf("queue: internal error: %q gives something that a queue has no use for", effects[0].Source())
	}
	return nil, nil
}

// EntryUses says which entries of the bus's policy the queue asks for. It implements kind.EntryUser.
func (k Kind) EntryUses(attrs map[string]any) []schema.EntryUse {
	heard := k.HeardEvents(attrs)
	if len(heard) == 0 {
		return nil
	}
	var out []schema.EntryUse
	for _, h := range heard {
		out = append(out, schema.EntryUse{About: eventbus.Name, Field: eventbus.RetryPolicy(), Name: h.Retry, At: h.At(events.RetryField), To: []string{"retries", h.Key()}})
	}
	// Beside the queue's own limits, which have other names.
	alarms := schema.EntryUse{About: eventbus.Name, Field: eventbus.ListenerAlarms(), At: heard[0].At(events.AlarmField), To: []string{"alarm"}}
	for _, h := range heard {
		if h.Alarm != "" {
			alarms.Name, alarms.At = h.Alarm, h.At(events.AlarmField)
			break
		}
	}
	return append(out, alarms)
}

// CreatesRoles and MakesRole: EventBridge delivers with a role of the queue's own, and there is only one if the
// queue gets events.
func (Kind) CreatesRoles()                         {}
func (k Kind) MakesRole(attrs map[string]any) bool { return k.listens(attrs) }

// The names of what a queue that gets events has besides. Those of its subscribers are beside them, by events.Heard.Key,
// which has a slash.
const (
	eventNames       = "event_names"
	nameRole         = "role"
	nameUndelivered  = "undelivered"
	alarmUndelivered = "undelivered_alarm"
	alarmUnrecorded  = "unrecorded_alarm"

	maxRoleName = 64
	// maxSubscriberName is EventBridge's:
	// https://docs.aws.amazon.com/AWSCloudFormation/latest/TemplateReference/aws-resource-eventsv2-subscriber.html
	maxSubscriberName = 256
)

// EntryNamesInput and EntryNames give the module these names in one map.
func (Kind) EntryNamesInput() string { return eventNames }

// EntryNames is empty for a queue that gets no events.
func (k Kind) EntryNames(attrs map[string]any) []string {
	heard := k.HeardEvents(attrs)
	if len(heard) == 0 {
		return nil
	}
	out := []string{nameRole, nameUndelivered, alarmUndelivered, alarmUnrecorded}
	for _, h := range heard {
		out = append(out, h.Key())
	}
	slices.Sort(out)
	return out
}

func (k Kind) eventNeeds(attrs map[string]any, env naming.Environment) ([]naming.Need, error) {
	heard := k.HeardEvents(attrs)
	if len(heard) == 0 {
		return nil, nil
	}
	type need struct {
		entry, label, service, qualifier string
		most                             int
	}
	needs := []need{
		{nameRole, "role that EventBridge delivers events with", "iam-role", "delivery", maxRoleName},
		{nameUndelivered, "queue for the records of events that were not delivered", "sqs-queue", "undelivered", maxQueueName},
	}
	for _, h := range heard {
		needs = append(needs, need{h.Key(), fmt.Sprintf("subscriber to %s, entry %d", h.Bus, h.Entry+1), "event-subscriber", fmt.Sprintf("%s-%d", h.Bus, h.Entry), maxSubscriberName})
	}
	var out []naming.Need
	for _, n := range needs {
		region := []string{env.Account, env.Region}
		if n.service == "iam-role" {
			region = region[:1]
		}
		ns, err := naming.AWS(n.service, region...)
		if err != nil {
			return nil, err
		}
		out = append(out, naming.Need{Input: naming.EntryInput(eventNames, n.entry), Label: n.label, Namespace: ns, Qualifier: n.qualifier,
			Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: n.most}})
	}
	for _, a := range []struct{ entry, label, qualifier string }{
		{alarmUndelivered, "alarm for events that were not delivered", "undelivered"},
		{alarmUnrecorded, "alarm for events without even a record", "unrecorded"},
	} {
		need, err := alarm.Need(env, naming.EntryInput(eventNames, a.entry), a.label, a.qualifier)
		if err != nil {
			return nil, err
		}
		out = append(out, need)
	}
	return out, nil
}

// asText keeps Terraform from reading what a definition says as an expression.
var asText = strings.NewReplacer("${", "$${", "%{", "%%{")

// eventsInput is the module's input about the events that the queue gets: for each entry, the ARN of its bus and the
// two filters, as AWS takes them.
func eventsInput(heard []events.Heard) map[string]any {
	out := map[string]any{}
	for _, h := range heard {
		names, data := h.Patterns()
		entry := map[string]any{"bus": "${module." + h.Bus + ".arn}", "names": names}
		if data != "" {
			entry["data"] = asText.Replace(data)
		}
		out[h.Key()] = entry
	}
	return out
}

// eventsText is what the queue gets, for the README.
func eventsText(heard []events.Heard) string {
	var parts []string
	for _, h := range heard {
		text := strings.Join(h.Events, ", ") + " from " + h.Bus
		if h.Filter != nil {
			text += ", if they pass a filter"
		}
		parts = append(parts, text)
	}
	return strings.Join(parts, "; ")
}
