package connect

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/events"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// WithConnections gives each definition that is not the same without its connections what those say
// (kind.ConnectionReader), before all else. It leaves out a connection with something wrong, which the
// resolver reports. defs are not modified.
func WithConnections(defs []parse.Definition, lookup func(string) (kind.Kind, bool)) []parse.Definition {
	byName := map[string]parse.Definition{}
	for _, d := range defs {
		if d.Kind != "config" { // not a resource: it is never a target
			byName[d.Name] = d
		}
	}
	out := slices.Clone(defs)
	for i, d := range defs {
		k, _ := lookup(d.Kind)
		r, ok := k.(kind.ConnectionReader)
		if !ok || len(d.Connections) == 0 {
			continue
		}
		var to []emit.Connected
		for _, c := range d.Connections {
			t := byName[c.Target]
			tk, _ := lookup(t.Kind)
			_, o, offers := kind.OfferTo(k, tk, t.Attrs)
			if !offers {
				continue
			}
			settings, err := parse.ValidateSettings(d.File, "", o.Settings, c.Settings)
			if err != nil {
				continue
			}
			to = append(to, emit.Connected{Target: c.Target, Kind: t.Kind, Entry: c.Entry, Attrs: t.Attrs, Settings: settings})
		}
		out[i].Attrs = r.WithConnections(d.Attrs, to)
	}
	return out
}

// SentEvent is an event on a bus, and the definition that sends it.
type SentEvent struct {
	events.Sent
	Sender, File string
}

// EventsOn is the events that definitions send to each bus, sorted by their names. defs have been
// through WithConnections. What listens to a bus can ask for these names, and test the fields that the
// shape of each has.
func EventsOn(defs []parse.Definition, lookup func(string) (kind.Kind, bool)) map[string][]SentEvent {
	out := map[string][]SentEvent{}
	for _, d := range defs {
		k, _ := lookup(d.Kind)
		s, ok := k.(kind.EventSender)
		if !ok {
			continue
		}
		for _, e := range s.SentEvents(d.Attrs) {
			out[e.Bus] = append(out[e.Bus], SentEvent{Sent: e, Sender: d.Name, File: d.File})
		}
	}
	for _, on := range out {
		slices.SortFunc(on, func(a, b SentEvent) int {
			return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.File, b.File), cmp.Compare(a.Sender, b.Sender), cmp.Compare(a.Entry, b.Entry))
		})
	}
	return out
}

// checkEventNames refuses two events of one name on a bus: what listens could not tell them apart.
func checkEventNames(defs []parse.Definition, lookup func(string) (kind.Kind, bool)) []diag.Diagnostic {
	var ds []diag.Diagnostic
	on := EventsOn(defs, lookup)
	for bus, sent := range on {
		for i := 1; i < len(sent); i++ {
			first := sent[i-1]
			for j := i - 1; j >= 0 && sent[j].Name == sent[i].Name; j-- {
				first = sent[j]
			}
			if first.Name != sent[i].Name {
				continue
			}
			ds = append(ds, diag.Diagnostic{Code: diag.CodeEventNameTaken, File: sent[i].File, Field: sent[i].At("event"),
				Summary: fmt.Sprintf("%q sends the event %q to the bus %q, and so does %q in %s", sent[i].Sender, sent[i].Name, bus, first.Sender, first.File),
				Hint:    "give each event on a bus a name of its own. For one event from several sorts of change, list them in on"})
		}
	}
	return ds
}

// checkListeners checks what each queue and step function asks of a bus against what is sent there: that something sends each event,
// that the event has the fields that the filter tests, and that no event comes to it by two entries.
func checkListeners(defs []parse.Definition, lookup func(string) (kind.Kind, bool)) []diag.Diagnostic {
	var ds []diag.Diagnostic
	on := EventsOn(defs, lookup)
	for _, d := range defs {
		k, _ := lookup(d.Kind)
		l, ok := k.(kind.EventListener)
		if !ok {
			continue
		}
		heard := map[string]events.Heard{} // by bus and event
		for _, h := range l.HeardEvents(d.Attrs) {
			for i, name := range h.Events {
				at := fmt.Sprintf("%s[%d]", h.At(events.EventsField), i)
				bad := func(code, field, summary, hint string) {
					ds = append(ds, diag.Diagnostic{Code: code, File: d.File, Field: field, Summary: fmt.Sprintf("%q %s", field, summary), Hint: hint})
				}
				if first, twice := heard[h.Bus+"/"+name]; twice {
					bad(diag.CodeEventTwice, at, fmt.Sprintf("asks for the event %q, and so does %q, so the %s could get it twice", name, first.At(events.EventsField), d.Kind),
						"ask for it in one of them. One field's list can have several tests, where one is enough")
					continue
				}
				heard[h.Bus+"/"+name] = h
				sent := slices.IndexFunc(on[h.Bus], func(e SentEvent) bool { return e.Name == name })
				if sent < 0 {
					if !triesToSend(defs, lookup, h.Bus, name) { // else its own error says what is wrong
						bad(diag.CodeEventUnknown, at, fmt.Sprintf("asks for the event %q, and nothing sends that to the bus %q", name, h.Bus), hintEvents(name, h.Bus, on[h.Bus]))
					}
					continue
				}
				e := on[h.Bus][sent]
				if fe := h.CheckShape(name, e.Shape); fe != nil {
					bad(fe.Code, h.At(fe.Field), fe.Summary+fmt.Sprintf(". %q in %s sends it", e.Sender, e.File), fe.Hint)
				}
			}
		}
	}
	return ds
}

// checkPermissions checks that something sends each event that a bus lets other projects have (DD-91).
func checkPermissions(defs []parse.Definition, lookup func(string) (kind.Kind, bool)) []diag.Diagnostic {
	var ds []diag.Diagnostic
	on := EventsOn(defs, lookup)
	for _, d := range defs {
		k, _ := lookup(d.Kind)
		s, ok := k.(kind.EventSharer)
		if !ok {
			continue
		}
		for _, p := range s.SubscribePermissions(d.Attrs) {
			for i, name := range p.Events {
				if slices.ContainsFunc(on[d.Name], func(e SentEvent) bool { return e.Name == name }) || triesToSend(defs, lookup, d.Name, name) {
					continue // what tries to has an error of its own
				}
				at := fmt.Sprintf("%s[%d]", p.At(events.EventsField), i)
				ds = append(ds, diag.Diagnostic{Code: diag.CodeEventUnknown, File: d.File, Field: at,
					Summary: fmt.Sprintf("%q shares the event %q, and nothing sends that to the bus %q", at, name, d.Name), Hint: hintEvents(name, d.Name, on[d.Name])})
			}
		}
	}
	return ds
}

// triesToSend reports whether a definition has a connection that would send the event, if it were right.
func triesToSend(defs []parse.Definition, lookup func(string) (kind.Kind, bool), bus, name string) bool {
	return slices.ContainsFunc(defs, func(d parse.Definition) bool {
		k, _ := lookup(d.Kind)
		_, sends := k.(kind.EventSender)
		return sends && slices.ContainsFunc(d.Connections, func(c parse.Connection) bool { return c.Target == bus && c.Settings["event"] == name })
	})
}

func hintEvents(name, bus string, sent []SentEvent) string {
	if len(sent) == 0 {
		return fmt.Sprintf("nothing sends anything to %s. Under the connections of a dynamodb-table or a stepfunction, add an entry for %s with event: %s", bus, bus, name)
	}
	var names []string
	for _, e := range sent {
		names = append(names, e.Name)
	}
	names = slices.Compact(names)
	hint := "the events there are " + strings.Join(names, ", ")
	if best, near := parse.Nearest(name, names); near {
		hint = fmt.Sprintf("did you mean %q? %s", best, hint)
	}
	return hint
}
