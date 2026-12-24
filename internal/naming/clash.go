package naming

import (
	"cmp"
	"slices"
)

// Clash is two requests given the same name in one namespace. A is the
// request that sorts first (see Tracker.Clashes). Whether it is the user's
// problem or rdk's depends on the sides: different definitions or
// environments are the user's, the same definition and environment is a kind
// that asked twice in one namespace without qualifiers.
type Clash struct {
	Namespace string
	Name      string
	A, B      Side
}

// Side is one of the two requests in a Clash.
type Side struct {
	Data NameData
	Tag  string
}

type entry struct {
	namespace, name string
	// key is the name with the placeholders replaced by the request's account
	// and region: what two names must have in common to clash. name keeps the
	// placeholders, which is the form the caller reports.
	key  string
	data NameData
	tag  string
}

// Tracker records every name handed out and finds clashes. The zero value is
// ready to use. It is shared by the default policy and by rdk's own re-check,
// which must not trust a policy to report its own clashes.
type Tracker struct {
	entries []entry
}

// Add records that the request was given name.
func (t *Tracker) Add(req NameRequest, name string) {
	t.entries = append(t.entries, entry{req.Namespace, name, Expand(name, req.Data.Environment.Account, req.Data.Environment.Region), req.Data, req.Tag})
}

// Clashes returns every pair of equal names in one namespace. The result does
// not depend on the order of Add: entries are sorted by (namespace, name,
// data, tag) first. Where three or more requests share a name, each later-sorted
// request is paired with the first, so n requests give n-1 clashes, all
// naming the same A. Pairs are ordered by (namespace, name, B's data).
func (t *Tracker) Clashes() []Clash {
	es := slices.Clone(t.entries)
	slices.SortFunc(es, func(a, b entry) int {
		return cmp.Or(
			cmp.Compare(a.namespace, b.namespace),
			cmp.Compare(a.key, b.key),
			cmp.Compare(a.name, b.name),
			compareData(a.data, b.data),
			cmp.Compare(a.tag, b.tag),
		)
	})
	var out []Clash
	for i := 0; i < len(es); {
		j := i + 1
		for j < len(es) && es[j].namespace == es[i].namespace && es[j].key == es[i].key {
			out = append(out, Clash{Namespace: es[i].namespace, Name: es[i].name, A: Side{es[i].data, es[i].tag}, B: Side{es[j].data, es[j].tag}})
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
