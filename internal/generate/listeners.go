package generate

import (
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/classification"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// listeners is what joins queues and step functions to event buses in the root module: the calls that make the subscribers, and more inputs for
// some definitions, by name.
type listeners struct {
	calls  map[string]moduleCall
	inputs map[string]map[string]any
}

// subscriberCall is the name of the root's module call for one entry of a definition. No definition's name has
// an underscore.
func subscriberCall(definition, bus string, entry int) string {
	return fmt.Sprintf("rdk_subscribe_%s_%s_%d", definition, bus, entry)
}

// listenersOf makes the subscribers of each bus into a chain, sorted by definition and entry. AWS makes and deletes only one
// subscriber of a bus at a time, and refuses the others (measured, DD-64). Terraform follows the chain when it makes them, and
// goes back along it when it deletes them. It has no order for what it deletes and what it makes, and apply.sh sees to that.
//
// What sends to a bus begins once the chain's last is there. This makes no loop: a subscriber needs its bus, a role and, if
// it is a queue's, the queue, and none of those needs a function or a table. A step function's subscriber needs only the
// name of the step function, as that one can send to the same bus. So the subscriber can be there a moment before the step
// function, and AWS tries again until it is.
func listenersOf(defs []parse.Definition, classes classification.Table) (listeners, error) {
	out := listeners{map[string]moduleCall{}, map[string]map[string]any{}}
	defs = slices.Clone(defs)
	slices.SortFunc(defs, func(a, b parse.Definition) int { return strings.Compare(a.Name, b.Name) })
	last := map[string]string{} // for each bus, the reference to the ARN of its last subscriber so far
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		l, ok := k.(kind.EventListener)
		if !ok {
			continue
		}
		arns := map[string]any{}
		for _, h := range l.HeardEvents(d.Attrs) {
			inputs := map[string]any{kind.InputSubscription: fmt.Sprintf("${module.%s.%s[%q]}", d.Name, kind.OutputSubscriptions, h.Key())}
			if before, ok := last[h.Bus]; ok {
				inputs[kind.InputAfter] = before
			}
			subscriber, err := fs.Sub(l.ModuleFS(), kind.SubscriberModule)
			if err != nil {
				return listeners{}, fmt.Errorf("%s: kind %q: %w", d.File, d.Kind, err)
			}
			maps.Copy(inputs, classificationInput(classes, subscriber, classes.Of(d.Name)))
			name := subscriberCall(d.Name, h.Bus, h.Entry)
			call, err := newModuleCall(moduleSource(d)+"/"+kind.SubscriberModule, inputs)
			if err != nil {
				return listeners{}, fmt.Errorf("%s: kind %q: %w", d.File, d.Kind, err)
			}
			out.calls[name] = call
			last[h.Bus] = "${module." + name + "." + kind.OutputSubscriber + "}"
			arns[h.Key()] = last[h.Bus]
		}
		if len(arns) > 0 {
			out.inputs[d.Name] = map[string]any{kind.InputSubscribers: arns}
		}
	}
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		s, ok := k.(kind.EventSender)
		if !ok {
			continue
		}
		wait := map[string]any{}
		for _, e := range s.SentEvents(d.Attrs) {
			if arn, ok := last[e.Bus]; ok {
				wait[e.Bus] = arn
			}
		}
		if len(wait) > 0 {
			if out.inputs[d.Name] == nil { // a step function can get events too
				out.inputs[d.Name] = map[string]any{}
			}
			out.inputs[d.Name][kind.InputListeners] = wait
		}
	}
	return out, nil
}
