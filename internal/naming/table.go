package naming

import (
	"cmp"
	"slices"
)

// Item is one answered name: the module input it fills, a label for messages
// and the README, and the name the policy gave. Order is the position of the
// need in its kind's declaration, so listings follow the kind's order.
type Item struct {
	Input string
	Label string
	Name  string
	Order int
	// Theirs says that another project makes what has the name, and this one only reads it.
	Theirs bool
}

// Table holds every answered name: environment, then resource, then input.
// The zero value is empty and ready to use. Accessors return sorted slices
// (DD-1), never map order.
type Table struct {
	m map[string]map[string]map[string]Item
}

// Set records the item for the resource's input in env, replacing any earlier
// one.
func (t *Table) Set(env, resource string, it Item) {
	if t.m == nil {
		t.m = map[string]map[string]map[string]Item{}
	}
	if t.m[env] == nil {
		t.m[env] = map[string]map[string]Item{}
	}
	if t.m[env][resource] == nil {
		t.m[env][resource] = map[string]Item{}
	}
	t.m[env][resource][it.Input] = it
}

// Get returns the name for the resource's input in env.
func (t Table) Get(env, resource, input string) (string, bool) {
	it, ok := t.m[env][resource][input]
	return it.Name, ok
}

// Environments lists the environments that have any name, sorted. It is not
// the list of environments: an environment with no resource that needs a name
// is absent, so callers that must cover every environment (the variables
// files) loop over the environment definitions, not this.
func (t Table) Environments() []string { return sortedKeys(t.m) }

// Resources lists the resources with names in env, sorted.
func (t Table) Resources(env string) []string { return sortedKeys(t.m[env]) }

// Names lists the resource's items in env, in the kind's declared order and
// then by input.
func (t Table) Names(env, resource string) []Item {
	var out []Item
	for _, it := range t.m[env][resource] {
		out = append(out, it)
	}
	slices.SortFunc(out, func(a, b Item) int {
		return cmp.Or(cmp.Compare(a.Order, b.Order), cmp.Compare(a.Input, b.Input))
	})
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
