package stepfunction

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/asl"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/events"
	"github.com/jarrod-lowe/rdk/internal/kind/eventbus"
	"github.com/jarrod-lowe/rdk/internal/kind/listening"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// What a step function does with event buses. An event can start a job, as it goes to a queue (package listening). And a
// step can send one, which looks to what listens as one of a table's does (DD-64): with a name, a change, an id and a time
// beside it, and nothing around what is in it.

// eventRetries is the module's input for how long AWS tries to start a job with an event.
const eventRetries = "event_retries"

// starts is what a step function is to the events that start its jobs.
var starts = listening.Listener{What: "step function", Another: "Or send them to a queue, whose function starts the job", Retries: eventRetries}

// sentAttr is where WithConnections puts the events that the steps may send. No field can have a name with a space.
const sentAttr = "events sent"

// withEvents adds what the connections to buses say, and returns the other connections, with those to buses for events that
// the steps send. One with something wrong is left out, as the resolver reports it.
func withEvents(attrs map[string]any, to []emit.Connected) (map[string]any, []emit.Connected) {
	var rest, heard []emit.Connected
	var sent []events.Sent
	for _, c := range to {
		if c.Kind != eventbus.Name {
			rest = append(rest, c)
			continue
		}
		s, h, err := events.ParseStep(c.Settings)
		switch {
		case err != nil:
		case h != nil:
			heard = append(heard, c)
		default:
			s.Bus, s.Entry = c.Target, c.Entry
			sent = append(sent, *s)
			rest = append(rest, c)
		}
	}
	slices.SortStableFunc(sent, func(a, b events.Sent) int { return strings.Compare(a.Bus+"/"+a.Name, b.Bus+"/"+b.Name) })
	out := maps.Clone(listening.With(attrs, heard))
	if len(sent) > 0 {
		out[sentAttr] = sent
	}
	return out, rest
}

// SentEvents is what the steps may send. It implements kind.EventSender.
func (Kind) SentEvents(attrs map[string]any) []events.Sent {
	sent, _ := attrs[sentAttr].([]events.Sent)
	return sent
}

// HeardEvents is what starts a job. It implements kind.EventListener.
func (Kind) HeardEvents(attrs map[string]any) []events.Heard { return listening.Heard(attrs) }

// EntryNamesInput and EntryNames give the module the names of what there is for events, and of the roles of the starters.
func (Kind) EntryNamesInput() string { return listening.NamesInput }

// EntryNames is empty for a step function that only what is in the project starts, and not with an event.
func (k Kind) EntryNames(attrs map[string]any) []string {
	return slices.Sorted(slices.Values(append(listening.Names(k.HeardEvents(attrs)), starterNames(attrs)...)))
}

func eventNeeds(attrs map[string]any, env naming.Environment) ([]naming.Need, error) {
	events, err := listening.Needs(listening.Heard(attrs), env)
	if err != nil {
		return nil, err
	}
	starters, err := starterNeeds(attrs, env)
	return append(events, starters...), err
}

// namesOn is the names of the events that the steps may send to a bus.
func namesOn(to []emit.Connected) []string {
	var out []string
	for _, c := range to {
		if s, _, err := events.ParseStep(c.Settings); err == nil && s != nil {
			out = append(out, s.Name)
		}
	}
	return out
}

// eventOf is the event that the step sends. It is empty if the step does not say which of several.
func eventOf(d asl.Direct, to []emit.Connected) string {
	if names := namesOn(to); d.Event == "" && len(names) == 1 {
		return names[0]
	}
	return d.Event
}

// checkSend checks a step that sends an event, whose connection is right by itself.
func checkSend(d asl.Direct, to []emit.Connected, wrong func(code string, at asl.Spot, summary, hint string)) {
	names, all := namesOn(to), strings.Join(namesOn(to), ", ")
	switch name := eventOf(d, to); {
	case name == "":
		wrong(diag.CodeStepsConnection, d.At, fmt.Sprintf("the step %q does not say which event it sends to %q", d.Step, d.Connection), "write x-rdk-event: with one of "+all)
	case !slices.Contains(names, name):
		wrong(diag.CodeStepsConnection, d.EventAt, fmt.Sprintf("the step %q sends the event %q, and the connection to %q does not have it", d.Step, name, d.Connection), fmt.Sprintf("send one of %s, or add - { event: %s } to the connection", all, name))
	}
	if d.JSONPath {
		wrong(diag.CodeStepsNotYet, d.At, "a step that sends an event has to be in JSONata, as rdk puts in it what goes beside the event", "write QueryLanguage: JSONata in this step; the others can stay as they are")
		return
	}
	const write = "write only what is in the event. rdk adds the bus, the event's name and the rest"
	switch {
	case !d.Given:
		wrong(diag.CodeStepsArgument, d.Resource, fmt.Sprintf("the step %q does not say what is in the event", d.Step), `write Arguments with the event's fields, such as accountId: "{% $states.input.accountId %}"`)
	case d.Whole && !d.Expression:
		wrong(diag.CodeStepsArgument, d.Resource, fmt.Sprintf("the event of the step %q is not a mapping", d.Step), "write Arguments with the event's fields, or as one expression that makes them")
	}
	for _, name := range []string{"Entries", "EventBusArn"} {
		if a, there := d.Argument(name); there {
			wrong(diag.CodeStepsArgument, a.Spot, fmt.Sprintf("%s is a part of AWS's call, and the step's arguments are the event itself", name), write)
		}
	}
}

// unsent reports each event of a connection that no step sends.
func unsent(attrs map[string]any) []schema.FieldError {
	sends := map[string]bool{}
	for _, d := range directsOf(attrs) {
		if to := thingsOf(attrs)[d.Connection]; len(to) > 0 && to[0].Kind == eventbus.Name {
			sent := namesOn(to)
			if name := eventOf(d, to); slices.Contains(sent, name) {
				sent = []string{name}
			} // or else the step has an error of its own, which is enough
			for _, name := range sent {
				sends[d.Connection+"/"+name] = true
			}
		}
	}
	var out []schema.FieldError
	for _, s := range (Kind{}).SentEvents(attrs) {
		if !sends[s.Bus+"/"+s.Name] {
			out = append(out, schema.FieldError{Code: diag.CodeStepsConnection, Field: s.At("event"),
				Summary: fmt.Sprintf("no step in %s sends the event %q to %q", textOf(attrs, stepsField), s.Name, s.Bus),
				Hint:    fmt.Sprintf("remove the entry, or write x-rdk-connection: %s and x-rdk-event: %s in a step", s.Bus, s.Name)})
		}
	}
	return out
}

// eventID is the same for each try of a step, as all of these are: what listens can tell by it that it has an event
// already. In a Map the items can be the same and begin at the same moment, and only their place tells them apart. AWS
// says that only the Map's ItemSelector can read that, so the README has authors give it to each item. It is here in case
// a step can read it after all, and JSONata leaves out what is not there.
const eventID = `{% $hash($join([$states.context.Execution.Id, $states.context.State.Name, $states.context.State.EnteredTime, ` +
	`$string($states.context.Map.Item.Index), $string($states.input)], "/"), "SHA-256") %}`

// sending is AWS's call for a step that sends the event given, in the form of the relay's (relay/sending): one event.
func sending(d asl.Direct, to []emit.Connected, given any) map[string]any {
	return map[string]any{
		"EventBusArn": valueText(d.Connection, eventbus.ValueARN),
		"Entries": []any{map[string]any{
			// AWS makes JSON of it, as it does of what a step puts in a bucket.
			"Data": given,
			"Metadata": map[string]any{
				events.NameAttribute: eventOf(d, to), "change": events.SentByStep,
				"id": eventID, "time": "{% $states.context.State.EnteredTime %}",
			},
			"SystemMetadata": map[string]any{"ContentType": "application/json"},
		}},
	}
}

// AWS's call is a success too if the bus refused the event, and its answer says so. The step then has to fail, so that it is
// tried again. An error in Output does that, which a Retry and a Catch take (States.QueryEvaluationError):
// https://docs.aws.amazon.com/step-functions/latest/dg/transforming-data.html
const (
	taken   = "{% $states.result.FailedEntryCount = 0 ? ("
	refused = `) : $error("The bus did not take the event: " & $states.result.Entries[0].ErrorCode) %}`
)

// tested is a step's output with that test in the first place of it that can have one.
func tested(o asl.Output) any {
	if !o.Has {
		return taken + "$states.result" + refused
	}
	return testedPart(o.Given)
}

// testedPart is a copy of a part of the output, with the test in the first place of it.
func testedPart(v any) any {
	switch v := v.(type) {
	case string:
		if inner, is := strings.CutPrefix(v, "{%"); is {
			return taken + strings.TrimSpace(strings.TrimSuffix(inner, "%}")) + refused
		}
	case map[string]any:
		if len(v) > 0 {
			all := maps.Clone(v)
			key := slices.Sorted(maps.Keys(v))[0]
			all[key] = testedPart(v[key])
			return all
		}
	case []any:
		if len(v) > 0 {
			all := slices.Clone(v)
			all[0] = testedPart(v[0])
			return all
		}
	}
	// A fixed value: JSON is an expression too.
	b, err := json.Marshal(v)
	if err != nil {
		return v // unreachable: it was read from a file
	}
	return taken + string(b) + refused
}
