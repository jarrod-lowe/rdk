package connect

import (
	"cmp"
	"fmt"
	"slices"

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
