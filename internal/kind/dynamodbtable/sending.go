package dynamodbtable

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/events"
	"github.com/jarrod-lowe/rdk/internal/kind/alarm"
	"github.com/jarrod-lowe/rdk/internal/kind/dynamodbtable/relay/rows"
	"github.com/jarrod-lowe/rdk/internal/kind/encryptionkey"
	"github.com/jarrod-lowe/rdk/internal/kind/eventbus"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// What a table does as a consumer: it connects to event buses, and sends them events (DD-64).

// sentAttr is where WithConnections puts the table's events in its attributes. No field can have a
// name with a space.
const sentAttr = "events sent"

// WithConnections adds the events that the table's connections say. One with something wrong is left out,
// as the resolver reports it.
func (Kind) WithConnections(attrs map[string]any, to []emit.Connected) map[string]any {
	var sent []events.Sent
	for _, c := range to {
		if c.Kind != eventbus.Name {
			continue
		}
		if e, err := events.Parse(c.Settings); err == nil {
			e.Bus, e.Entry = c.Target, c.Entry
			sent = append(sent, e)
		}
	}
	if len(sent) == 0 {
		return attrs
	}
	slices.SortStableFunc(sent, func(a, b events.Sent) int {
		return strings.Compare(a.Bus+"/"+a.Name, b.Bus+"/"+b.Name)
	})
	out := make(map[string]any, len(attrs)+1)
	for k, v := range attrs {
		out[k] = v
	}
	out[sentAttr] = sent
	return out
}

// SentEvents is the events that the table sends, sorted by the bus and the name. It implements
// kind.EventSender.
func (Kind) SentEvents(attrs map[string]any) []events.Sent {
	sent, _ := attrs[sentAttr].([]events.Sent)
	return sent
}

func (k Kind) sends(attrs map[string]any) bool { return len(k.SentEvents(attrs)) > 0 }

// Capabilities lists what a table can take from a connection.
func (Kind) Capabilities() []offer.Capability {
	return []offer.Capability{offer.Principal, offer.SendsEvents}
}

// TargetKinds is what a table can connect to.
func (Kind) TargetKinds() []string { return []string{eventbus.Name} }

// DeliveredKey is never asked for: a bus gives no values.
func (Kind) DeliveredKey(_, key string) string { return key }

// CheckKey refuses every value, as a table has no place for one.
func (Kind) CheckKey(key string) error {
	return fmt.Errorf("a dynamodb-table takes no values, and got %q", key)
}

// maxVariables is what the variables of a function can have together, in bytes:
// https://docs.aws.amazon.com/lambda/latest/dg/configuration-envvars.html
const maxVariables = 4096

// variablesSize is the most that the relay's variables can come to. The names in AWS are not known here, so
// it takes the longest that there can be of all but the project's and the environment's own.
func variablesSize(sent []events.Sent) int {
	const (
		queues   = 2 * (len("WAITING_QUEUE") + len("https://sqs..amazonaws.com.cn/123456789012/") + naming.MaxRegionLength + 80)
		oneARN   = len(`"":"",`) + len("arn:aws-us-gov:events::123456789012:event-busv2//") + naming.MaxRegionLength + 80 + 40
		oneRetry = len(`"/":1440,`)
	)
	size := queues + len("BUSES{}KEEP_TRYING{}")
	buses := map[string]bool{}
	for _, e := range sent {
		if !buses[e.Bus] {
			buses[e.Bus] = true
			size += oneARN + 2*len(e.Bus)
		}
		size += oneRetry + len(e.Bus) + len(e.Name)
	}
	return size
}

// CheckReceived checks what the table's events come to together, and warns of one that makes the relay
// run for more changes than it has to.
func (k Kind) CheckReceived(attrs map[string]any, _ []offer.Rendered, _ []naming.Environment) []schema.FieldError {
	sent := k.SentEvents(attrs)
	if len(sent) == 0 {
		return nil
	}
	key, _ := attrs[partitionKeyField].(string)
	var out []schema.FieldError
	for _, e := range sent {
		if e.Filter == nil {
			out = append(out, schema.FieldError{Code: diag.CodeEventWithoutFilter, Field: e.At("filter"),
				Summary: fmt.Sprintf("the event %q has no filter, so rdk's relay runs for every row that is %s, and AWS charges for each run", e.Name, strings.Join(e.On, " or ")),
				Hint:    "if only some rows can give the event, say which in filter, as AWS does those tests for nothing. If all of them do, all is well"})
			continue
		}
		if size, combinations, ok := events.Fits(e.Event, key); !ok {
			what := fmt.Sprintf("comes to %d characters for AWS, and the limit is %d", size, events.MaxPattern)
			if size <= events.MaxPattern {
				what = fmt.Sprintf("comes to more than %d combinations for AWS, and that is the limit", events.MaxCombinations)
				if combinations <= events.MaxCombinations {
					what = "is more than AWS takes" // unreachable: one of the two is too large
				}
			}
			out = append(out, schema.FieldError{Code: diag.CodeEventFilterTooLarge, Field: e.At("filter"),
				Summary: fmt.Sprintf("the filter of the event %q %s", e.Name, what),
				Hint:    "leave the tests in filter that stop the most rows, and move the others to refine. Each has_item, exists, and field with values of several types makes the combinations twice as many or more"})
		}
	}
	var first *events.Sent // that names limits for the alarms
	for i, e := range sent {
		switch {
		case e.Alarm == "":
		case first == nil:
			first = &sent[i]
		case e.Alarm != first.Alarm:
			out = append(out, schema.FieldError{Code: diag.CodeEventPoliciesDiffer, Field: e.At(events.AlarmField),
				Summary: fmt.Sprintf("the alarm_policy is %q, and that of %q is %q. A table has one set of alarms for all its events", e.Alarm, first.Name, first.Alarm),
				Hint:    "give the same one, or give it for one of the events only"})
		}
	}
	if size := variablesSize(sent); size > maxVariables {
		out = append(out, schema.FieldError{Code: diag.CodeEventRelayTooLarge, Field: "connections",
			Summary: fmt.Sprintf("the table sends %d events, and their names can come to %d bytes in the settings of rdk's relay, where AWS takes %d", len(sent), size, maxVariables),
			Hint:    "give the events and the bus shorter names, or send fewer events: one event with a field that says which sort it is can take the place of several"})
	}
	return out
}

// ConnectionInputs gives the module the ARN of each bus, and of the key of each that has one of the project's own.
func (Kind) ConnectionInputs(effects []offer.Rendered) (map[string]any, error) {
	buses, keys := map[string]any{}, map[string]any{}
	for _, r := range effects {
		p, ok := r.Policy()
		if key, is := encryptionkey.KeyIn(p); ok && is {
			keys[r.Source()] = key
			continue
		}
		if !ok || len(p.Resources) != 1 || !slices.Equal(p.Actions, eventbus.SendActions()) {
			return nil, fmt.Errorf("dynamodb-table: internal error: %q gives something that a table has no use for", r.Source())
		}
		buses[r.Source()] = p.Resources[0]
	}
	out := map[string]any{"buses": buses}
	if len(keys) > 0 {
		out["bus_keys"] = keys
	}
	return out, nil
}

// EntryUses says which entries of the bus's policy the table's events ask for. It implements
// kind.EntryUser.
func (k Kind) EntryUses(attrs map[string]any) []schema.EntryUse {
	sent := k.SentEvents(attrs)
	if len(sent) == 0 {
		return nil
	}
	var out []schema.EntryUse
	for _, e := range sent {
		out = append(out, schema.EntryUse{About: eventbus.Name, Field: eventbus.RetryPolicy(), Name: e.Retry, At: e.At(events.RetryField), To: []string{"retries", e.Bus + "/" + e.Name}})
	}
	alarms := schema.EntryUse{About: eventbus.Name, Field: eventbus.SenderAlarms(), At: sent[0].At(events.AlarmField), To: []string{"alarm"}}
	for _, e := range sent {
		if e.Alarm != "" {
			alarms.Name, alarms.At = e.Alarm, e.At(events.AlarmField)
			break
		}
	}
	return append(out, alarms)
}

// CreatesRoles and MakesRole: the relay has a role, and there is only one if the table sends events.
func (Kind) CreatesRoles()                           {}
func (k Kind) MakesRole(attrs map[string]any) bool   { return k.sends(attrs) }
func (k Kind) MakesAlarms(attrs map[string]any) bool { return k.sends(attrs) }

// The names of what a table that sends events has besides.
const (
	relayNames      = "relay_names"
	nameFunction    = "function"
	nameRole        = "role"
	nameLogGroup    = "log_group"
	nameWaiting     = "waiting"
	nameUnsent      = "unsent"
	alarmBehind     = "behind_alarm"
	alarmErrors     = "errors_alarm"
	alarmUnsent     = "unsent_alarm"
	alarmWaiting    = "waiting_alarm"
	maxFunctionName = 64
	maxRoleName     = 64
	maxQueueName    = 80
	maxLogGroupName = 512
)

// EntryNamesInput and EntryNames give the module these names in one map.
func (Kind) EntryNamesInput() string { return relayNames }

// EntryNames is empty for a table that sends nothing.
func (k Kind) EntryNames(attrs map[string]any) []string {
	if !k.sends(attrs) {
		return nil
	}
	return []string{alarmBehind, alarmErrors, nameFunction, nameLogGroup, nameRole, nameUnsent, alarmUnsent, nameWaiting, alarmWaiting}
}

func relayNeeds(env naming.Environment) ([]naming.Need, error) {
	var out []naming.Need
	for _, n := range []struct {
		entry, label, service, qualifier string
		style                            naming.Style
		most                             int
	}{
		{nameFunction, "relay for events", "lambda-function", "relay", naming.Flat, maxFunctionName},
		{nameRole, "role of the relay for events", "iam-role", "relay", naming.Flat, maxRoleName},
		{nameLogGroup, "log group of the relay for events", "log-group", "relay", naming.Path, maxLogGroupName},
		{nameWaiting, "queue for events that wait", "sqs-queue", "waiting", naming.Flat, maxQueueName},
		{nameUnsent, "queue for events that were not sent", "sqs-queue", "unsent", naming.Flat, maxQueueName},
	} {
		region := []string{env.Account, env.Region}
		if n.service == "iam-role" {
			region = region[:1]
		}
		ns, err := naming.AWS(n.service, region...)
		if err != nil {
			return nil, err
		}
		out = append(out, naming.Need{Input: naming.EntryInput(relayNames, n.entry), Label: n.label, Namespace: ns, Qualifier: n.qualifier,
			Shape: naming.NameShape{Style: n.style, MinLength: 1, MaxLength: n.most}})
	}
	for _, a := range []struct{ entry, label, qualifier string }{
		{alarmUnsent, "alarm for events that were not sent", "unsent"},
		{alarmWaiting, "alarm for events that wait", "waiting"},
		{alarmBehind, "alarm for a relay that is behind", "behind"},
		{alarmErrors, "alarm for a relay that crashed", "relay-errors"},
	} {
		need, err := alarm.Need(env, naming.EntryInput(relayNames, a.entry), a.label, a.qualifier)
		if err != nil {
			return nil, err
		}
		out = append(out, need)
	}
	return out, nil
}

// relayInput is the module's input about the relay.
func relayInput(attrs map[string]any, sent []events.Sent) map[string]any {
	name, _ := attrs["name"].(string)
	settings := relaySettings(attrs, sent)
	names := []string{}
	for _, e := range sent {
		names = append(names, e.Bus+"/"+e.Name)
	}
	filters := []string{}
	for _, f := range events.Filters(settings.Events, settings.Key) {
		filters = append(filters, asText.Replace(f))
	}
	return map[string]any{"events": names, "filters": filters, "zip_path": "${path.module}/../../.rdk/build/" + name + ".zip"}
}

// asText keeps Terraform from reading what a definition says as an expression.
var asText = strings.NewReplacer("${", "$${", "%{", "%%{")

func relaySettings(attrs map[string]any, sent []events.Sent) rows.Settings {
	var out rows.Settings
	out.Key, _ = attrs[partitionKeyField].(string)
	for _, e := range sent {
		out.Events = append(out.Events, e.Event)
	}
	return out
}
