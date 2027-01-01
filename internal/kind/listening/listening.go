// Package listening is what a kind has to get events from event buses (DD-64): the connections to buses as its definitions
// have them, and the part of its module with the role, the queue of undelivered records, the alarms and the subscribers.
// A queue and a step function have it.
package listening

import (
	"embed"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/events"
	"github.com/jarrod-lowe/rdk/internal/kind/alarm"
	"github.com/jarrod-lowe/rdk/internal/kind/eventbus"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

// Module is a kind's own module with the files of this one beside its own. They need some locals of it, which
// module/events.tf lists, and its variables events_retries or retries, and alarm.
func Module(own fs.FS) fs.FS {
	shared, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: go:embed has the directory at compile time
	}
	return both{own, shared}
}

// both is two trees of files in one. A file that both have is the first one's.
type both struct{ first, second fs.FS }

func (b both) Open(name string) (fs.File, error) {
	f, err := b.first.Open(name)
	if err != nil {
		return b.second.Open(name)
	}
	return f, nil
}

// ReadDir implements fs.ReadDirFS, which all that walks a tree goes by.
func (b both) ReadDir(name string) ([]fs.DirEntry, error) {
	first, err := fs.ReadDir(b.first, name)
	second, also := fs.ReadDir(b.second, name)
	if err != nil {
		return second, also
	}
	for _, e := range second {
		if !slices.ContainsFunc(first, func(f fs.DirEntry) bool { return f.Name() == e.Name() }) {
			first = append(first, e)
		}
	}
	slices.SortFunc(first, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return first, nil
}

// Listener is what the words and names need to know of a kind.
type Listener struct {
	// What is the kind in a sentence, such as queue.
	What string
	// Another says what to do with more entries than one can have.
	Another string
	// Retries is the module's input for how long AWS tries to deliver, by events.Heard.Key.
	Retries string
}

// heardAttr is where With puts what the definition gets in its attributes. No field can have a name
// with a space.
const heardAttr = "events heard"

// MaxEntries is how many entries a definition can have for all its buses. Each is a subscriber, and one alarm looks at
// them all: an alarm can take 10 metrics.
// https://docs.aws.amazon.com/AmazonCloudWatch/latest/monitoring/cloudwatch_limits.html
const MaxEntries = 10

// With adds what the definition's connections to buses say. One with something wrong is left out, as the
// resolver reports it.
func With(attrs map[string]any, to []emit.Connected) map[string]any {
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
	maps.Copy(out, attrs)
	out[heardAttr] = heard
	return out
}

// Heard is what With added, as kind.EventListener has it.
func Heard(attrs map[string]any) []events.Heard {
	heard, _ := attrs[heardAttr].([]events.Heard)
	return heard
}

// Check checks the entries together.
func (l Listener) Check(heard []events.Heard) []schema.FieldError {
	var out []schema.FieldError
	if len(heard) > MaxEntries {
		out = append(out, schema.FieldError{Code: diag.CodeEventEntriesTooMany, Field: "connections",
			Summary: fmt.Sprintf("the %s has %d entries for event buses, and can have %d", l.What, len(heard), MaxEntries),
			Hint:    "one entry can name several events, if one filter is right for all of them. " + l.Another})
	}
	var first *events.Heard // that names limits for the alarms
	for i, h := range heard {
		switch {
		case h.Alarm == "":
		case first == nil:
			first = &heard[i]
		case h.Alarm != first.Alarm:
			out = append(out, schema.FieldError{Code: diag.CodeEventPoliciesDiffer, Field: h.At(events.AlarmField),
				Summary: fmt.Sprintf("the alarm_policy is %q, and %q is %q. A %s has one set of alarms for all the events that it gets", h.Alarm, first.At(events.AlarmField), first.Alarm, l.What),
				Hint:    "give the same one, or give it in one entry only"})
		}
	}
	return out
}

// Uses says which entries of the bus's policy the definition asks for.
func (l Listener) Uses(heard []events.Heard) []schema.EntryUse {
	if len(heard) == 0 {
		return nil
	}
	var out []schema.EntryUse
	for _, h := range heard {
		out = append(out, schema.EntryUse{About: eventbus.Name, Field: eventbus.RetryPolicy(), Name: h.Retry, At: h.At(events.RetryField), To: []string{l.Retries, h.Key()}})
	}
	// Beside the definition's own limits, which have other names.
	alarms := schema.EntryUse{About: eventbus.Name, Field: eventbus.ListenerAlarms(), At: heard[0].At(events.AlarmField), To: []string{"alarm"}}
	for _, h := range heard {
		if h.Alarm != "" {
			alarms.Name, alarms.At = h.Alarm, h.At(events.AlarmField)
			break
		}
	}
	return append(out, alarms)
}

// NamesInput is the module's input for the names of what a definition that gets events has besides. Those of its subscribers are beside them, by events.Heard.Key,
// which has a slash.
const NamesInput = "event_names"

const (
	nameRole         = "role"
	nameUndelivered  = "undelivered"
	alarmUndelivered = "undelivered_alarm"
	alarmUnrecorded  = "unrecorded_alarm"

	maxRoleName = 64
	// maxQueueName is SQS's: https://docs.aws.amazon.com/AWSSimpleQueueService/latest/SQSDeveloperGuide/quotas-queues.html
	maxQueueName = 80
	// maxSubscriberName is EventBridge's:
	// https://docs.aws.amazon.com/AWSCloudFormation/latest/TemplateReference/aws-resource-eventsv2-subscriber.html
	maxSubscriberName = 256
)

// Names is the keys of that input. It is empty for a definition that gets no events.
func Names(heard []events.Heard) []string {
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

// Needs is what those names have to be.
func Needs(heard []events.Heard, env naming.Environment) ([]naming.Need, error) {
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
		out = append(out, naming.Need{Input: naming.EntryInput(NamesInput, n.entry), Label: n.label, Namespace: ns, Qualifier: n.qualifier,
			Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: n.most}})
	}
	for _, a := range []struct{ entry, label, qualifier string }{
		{alarmUndelivered, "alarm for events that were not delivered", "undelivered"},
		{alarmUnrecorded, "alarm for events without even a record", "unrecorded"},
	} {
		need, err := alarm.Need(env, naming.EntryInput(NamesInput, a.entry), a.label, a.qualifier)
		if err != nil {
			return nil, err
		}
		out = append(out, need)
	}
	return out, nil
}

// asText keeps Terraform from reading what a definition says as an expression.
var asText = strings.NewReplacer("${", "$${", "%{", "%%{")

// Input is the module's input events: for each entry, the ARN of its bus and the two filters, as AWS takes them.
func Input(heard []events.Heard) map[string]any {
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

// Text is what the definition gets, for the README.
func Text(heard []events.Heard) string {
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
