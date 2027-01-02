package settings

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Variable is one value that a definition may give by type of environment
// (schema.Field.ByType): one of a function's variables (DD-38), a list of addresses of a
// pool's client (DD-42), a list of its own, such as the web pages of a bucket or an API (DD-57), a name in one item of a list, such as a sender of a queue
// (DD-44), the limit of an alarm (DD-47), or whether a schedule runs (DD-70). No policy has a say in it. All but a list are
// text, as that is how they reach the module: 50 and "50" are the same. A list is a []string.
type Variable struct {
	Setting // its Path is such as variables, PAGE_SIZE, or clients, web, return_to, or senders, 0, rule
	file    string
	byType  schema.ByType

	onlyForRdk bool
}

// For is the value in environments of one type. It is nil if there is none, which
// Resolve refuses once an environment has the type.
func (v Variable) For(typ string) Value {
	out := Value{Source: Source{File: v.file}}
	switch value, ok := v.byType.In(typ); list := value.(type) {
	case []string:
		out.Value = slices.Clone(list)
	default:
		if ok {
			out.Value = fmt.Sprint(value) // a string, an int or a bool: see schema.ScalarType
		}
	}
	return out
}

// IsText reports whether it is a text, and not a list.
func (v Variable) IsText() bool {
	for _, value := range v.byType {
		if _, list := value.([]string); list {
			return false
		}
	}
	return true
}

// OnlyForRdk reports whether no module gets it: where a file is to fetch from (DD-48), or an app's
// settings, and the addresses that may be in them (DD-59). It is a field of the definition itself,
// and rdk or its pipeline works with it.
func (v Variable) OnlyForRdk() bool { return v.onlyForRdk }

// InReadmeList reports whether the README has it in its list of what differs between environments.
// A pool's addresses are with the pool there, and OnlyForRdk's are with the kind.
func (v Variable) InReadmeList() bool {
	return !v.OnlyForRdk() && (v.IsText() || len(v.Path) == 1)
}

// Variables is every one that a definition has, sorted by name, or as in a list, in
// the order of the kind's fields, whether or not it is given by type.
func (t Table) Variables(resource string) []Variable { return t.variables[resource] }

// VariablesVary reports whether any in the README's list differs between environments.
func (t Table) VariablesVary() bool {
	for _, variables := range t.variables {
		if slices.ContainsFunc(variables, func(v Variable) bool { return v.Same == nil && v.InReadmeList() }) {
			return true
		}
	}
	return false
}

// readVariables collects the variables of every definition, by its name, and checks those
// that are given by type.
func readVariables(defs []parse.Definition, envs []naming.Environment) (map[string][]Variable, []diag.Diagnostic) {
	out := map[string][]Variable{}
	var ds []diag.Diagnostic
	for _, d := range defs {
		k, ok := kind.Lookup(d.Kind)
		if !ok {
			continue
		}
		for _, g := range givenByType(k.Schema().Fields, d.Attrs) {
			values, byType := g.value.(schema.ByType)
			if byType {
				ds = append(ds, checkVariable(d.File, g.name, values, envs)...)
			} else {
				values = schema.ByType{schema.DefaultType: g.value}
			}
			v := newVariable(d.File, g.name, g.path, values, envs)
			v.onlyForRdk = g.onlyForRdk
			out[d.Name] = append(out[d.Name], v)
		}
	}
	return out, ds
}

// given is one value of a definition that may be by type, and where it is.
type given struct {
	path  []string
	name  string // as a message has it
	value any

	onlyForRdk bool
}

// givenByType is each of them that a definition has: a text, a list, or true or false of its own, the items of a map, the
// lists in the objects of a map, or the texts and plain values in the objects of a list or a map. A test over the registry checks
// that there are no others.
func givenByType(fields []schema.Field, attrs map[string]any) []given {
	var out []given
	for _, f := range fields {
		if value, ok := attrs[f.Name]; ok && f.ByType && (f.Type == schema.StringType || f.Type == schema.ListType || f.Type == schema.BoolType) {
			out = append(out, given{[]string{f.Name}, f.Name, value, f.Type == schema.StringType || f.OnlyForRdk})
			continue
		}
		if f.Item == nil {
			continue
		}
		list, _ := attrs[f.Name].([]map[string]any)
		for i, item := range list {
			for _, inner := range f.Item.Fields {
				if value, ok := item[inner.Name]; ok && inner.ByType {
					out = append(out, given{[]string{f.Name, strconv.Itoa(i), inner.Name}, fmt.Sprintf("%s[%d].%s", f.Name, i, inner.Name), value, false})
				}
			}
		}
		entries, _ := attrs[f.Name].(map[string]any)
		for _, key := range slices.Sorted(maps.Keys(entries)) {
			add := func(value any, path ...string) {
				out = append(out, given{path, schema.SettingName(path...), value, false})
			}
			if f.ByType {
				add(entries[key], f.Name, key)
				continue
			}
			entry, _ := entries[key].(map[string]any)
			for _, inner := range f.Item.Fields {
				if value, ok := entry[inner.Name]; ok && inner.ByType {
					add(value, f.Name, key, inner.Name)
				}
			}
		}
	}
	return out
}

// CheckOnlyForRdk checks the types of environment of what no module gets, which rdk has to have
// right before it works with the files (DD-48).
func CheckOnlyForRdk(defs []parse.Definition) []diag.Diagnostic {
	envs := environmentsOf(defs)
	var ds []diag.Diagnostic
	for _, d := range defs {
		k, ok := kind.Lookup(d.Kind)
		if !ok {
			continue
		}
		for _, g := range givenByType(k.Schema().Fields, d.Attrs) {
			if values, byType := g.value.(schema.ByType); byType && g.onlyForRdk {
				ds = append(ds, checkVariable(d.File, g.name, values, envs)...)
			}
		}
	}
	return ds
}

// CheckByType checks the types of environment of a value that is in neither Table nor the other checks: who may have a
// bus's events (internal/sharedbus).
func CheckByType(file, field string, values schema.ByType, defs []parse.Definition) []diag.Diagnostic {
	return checkVariable(file, field, values, environmentsOf(defs))
}

// checkVariable checks the keys of one variable, and that every environment has a value,
// under the rules for a size in a policy. One with none has no default to fall to.
func checkVariable(file, field string, values schema.ByType, envs []naming.Environment) []diag.Diagnostic {
	ds := checkKeys(file, field, values, envs)
	for i := range ds {
		ds[i].Code = diag.CodeEnvironmentTypeUnknown // the other code is documented as a policy's
	}
	return append(ds, checkComplete(diag.CodeEnvironmentValueMissing, file, field, values, envs)...)
}

// newVariable is one variable in every environment. With no environment yet, it is the
// same everywhere if only one value is given.
func newVariable(file, name string, path []string, byType schema.ByType, envs []naming.Environment) Variable {
	out := Variable{Setting: Setting{Path: path, Name: name, In: map[string]Value{}},
		file: file, byType: byType}
	var values []any
	for _, e := range envs {
		out.In[e.Name] = out.For(e.Type)
		values = append(values, out.In[e.Name].Value)
	}
	if len(envs) == 0 {
		for typ := range byType {
			values = append(values, out.For(typ).Value)
		}
	}
	if len(values) > 0 && !slices.ContainsFunc(values, func(v any) bool { return !reflect.DeepEqual(v, values[0]) }) {
		out.Same = values[0]
	}
	return out
}
