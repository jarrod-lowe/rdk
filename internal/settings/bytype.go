package settings

import (
	"cmp"
	"fmt"
	"maps"
	"slices"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Item is one item of a field that a definition may give by type of environment
// (schema.Field.ByType), such as one of a function's variables. No policy has a say in
// it. Its values are text, as that is how they reach the module: 50 and "50" are the same.
type Item struct {
	// Setting has the item's path as its name, such as variables.PAGE_SIZE.
	Setting
	Field, Key string // variables, and PAGE_SIZE
	file       string
	given      schema.ByType
}

// For is the item's value in environments of one type. The value is nil if there is
// none, which Resolve refuses once an environment has the type.
func (i Item) For(typ string) Value {
	out := Value{Source: Source{File: i.file}}
	if v, ok := i.given.In(typ); ok {
		out.Value = fmt.Sprint(v) // a string, an int or a bool: see schema.ScalarType
	}
	return out
}

// Items is every item of one definition that could be given by type, sorted by field
// and key, whether or not it is.
func (t Table) Items(resource string) []Item { return t.items[resource] }

// ItemsVary reports whether any item differs between environments.
func (t Table) ItemsVary() bool {
	for _, items := range t.items {
		if slices.ContainsFunc(items, func(i Item) bool { return i.Same == nil }) {
			return true
		}
	}
	return false
}

// addVaryingItems adds to out what the items that differ between environments are in
// one of them, by definition, field and key.
func (t Table) addVaryingItems(out map[string]map[string]any, env string) {
	for resource, items := range t.items {
		for _, i := range items {
			if i.Same != nil {
				continue
			}
			if out[resource] == nil {
				out[resource] = map[string]any{}
			}
			byKey, ok := out[resource][i.Field].(map[string]any)
			if !ok {
				byKey = map[string]any{}
				out[resource][i.Field] = byKey
			}
			byKey[i.Key] = i.In[env].Value
		}
	}
}

// readItems collects the items of every definition, by its name, and checks those that
// are given by type.
func readItems(defs []parse.Definition, envs []naming.Environment) (map[string][]Item, []diag.Diagnostic) {
	out := map[string][]Item{}
	var ds []diag.Diagnostic
	for _, d := range defs {
		k, ok := kind.Lookup(d.Kind)
		if !ok {
			continue
		}
		for _, f := range k.Schema().Fields {
			if !f.ByType {
				continue
			}
			entries, _ := d.Attrs[f.Name].(map[string]any)
			for _, key := range slices.Sorted(maps.Keys(entries)) {
				given, byType := entries[key].(schema.ByType)
				if byType {
					ds = append(ds, checkItem(d.File, f.Name+"."+key, given, envs)...)
				} else {
					given = schema.ByType{schema.DefaultType: entries[key]}
				}
				out[d.Name] = append(out[d.Name], newItem(d.File, f.Name, key, given, envs))
			}
		}
		slices.SortStableFunc(out[d.Name], func(a, b Item) int { return cmp.Compare(a.Field, b.Field) })
	}
	return out, ds
}

// checkItem checks the keys of one item, and that every environment has a value, under
// the rules for a size in a policy. An item with none has no default to fall to.
func checkItem(file, field string, given schema.ByType, envs []naming.Environment) []diag.Diagnostic {
	ds := append(checkKeys(file, field, given, envs), checkComplete(file, field, given, envs)...)
	for i := range ds {
		switch ds[i].Code { // the policies' codes are documented as theirs
		case diag.CodePolicyTypeUnknown:
			ds[i].Code = diag.CodeEnvironmentTypeUnknown
		case diag.CodeSizeIncomplete:
			ds[i].Code = diag.CodeEnvironmentValueMissing
		}
	}
	return ds
}

// newItem is one item in every environment. With no environment yet, it is the same
// everywhere if only one value is given.
func newItem(file, field, key string, given schema.ByType, envs []naming.Environment) Item {
	out := Item{Setting: Setting{Name: field + "." + key, In: map[string]Value{}},
		Field: field, Key: key, file: file, given: given}
	var values []any
	for _, e := range envs {
		out.In[e.Name] = out.For(e.Type)
		values = append(values, out.In[e.Name].Value)
	}
	if len(envs) == 0 {
		for typ := range given {
			values = append(values, out.For(typ).Value)
		}
	}
	if len(values) > 0 && !slices.ContainsFunc(values, func(v any) bool { return v != values[0] }) {
		out.Same = values[0]
	}
	return out
}
