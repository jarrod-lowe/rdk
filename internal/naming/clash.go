package naming

import (
	"cmp"
	"slices"
)

// Clash is two requests given the same name in one namespace. A is the
// request that sorts first (see Tracker.Clashes).
type Clash struct {
	Namespace string
	Name      string
	A, B      NameData
}

type entry struct {
	namespace, name string
	data            NameData
}

// Tracker records every name handed out and finds clashes. The zero value is
// ready to use. It is shared by the default policy and by rdk's own re-check,
// which must not trust a policy to report its own clashes.
type Tracker struct {
	entries []entry
}

// Add records that the request was given name.
func (t *Tracker) Add(req NameRequest, name string) {
	t.entries = append(t.entries, entry{req.Namespace, name, req.Data})
}

// Clashes returns every pair of equal names in one namespace. The result does
// not depend on the order of Add: entries are sorted by (namespace, name,
// data) first. Where three or more requests share a name, each later-sorted
// request is paired with the first, so n requests give n-1 clashes, all
// naming the same A. Pairs are ordered by (namespace, name, B's data).
func (t *Tracker) Clashes() []Clash {
	es := slices.Clone(t.entries)
	slices.SortFunc(es, func(a, b entry) int {
		return cmp.Or(
			cmp.Compare(a.namespace, b.namespace),
			cmp.Compare(a.name, b.name),
			compareData(a.data, b.data),
		)
	})
	var out []Clash
	for i := 0; i < len(es); {
		j := i + 1
		for j < len(es) && es[j].namespace == es[i].namespace && es[j].name == es[i].name {
			out = append(out, Clash{Namespace: es[i].namespace, Name: es[i].name, A: es[i].data, B: es[j].data})
			j++
		}
		i = j
	}
	return out
}

func compareData(a, b NameData) int {
	return cmp.Or(
		cmp.Compare(a.Project, b.Project),
		cmp.Compare(a.Environment.Name, b.Environment.Name),
		cmp.Compare(a.Environment.Type, b.Environment.Type),
		cmp.Compare(a.Environment.Account, b.Environment.Account),
		cmp.Compare(a.Environment.Region, b.Environment.Region),
		cmp.Compare(a.Resource, b.Resource),
		cmp.Compare(a.Qualifier, b.Qualifier),
	)
}
