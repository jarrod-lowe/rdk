package settings

import (
	"fmt"
	"maps"
	"slices"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Variable is one item of a field that a definition may give by type of environment
// (schema.Field.ByType), which today is only one of a function's variables (DD-38). No
// policy has a say in it. Its values are text, as that is how they reach the module: 50
// and "50" are the same.
type Variable struct {
	Setting // its Path is the field and the item's key: variables, and PAGE_SIZE
	file    string
	byType  schema.ByType
}

// For is the value in environments of one type. It is nil if there is none, which
// Resolve refuses once an environment has the type.
func (v Variable) For(typ string) Value {
	out := Value{Source: Source{File: v.file}}
	if value, ok := v.byType.In(typ); ok {
		out.Value = fmt.Sprint(value) // a string, an int or a bool: see schema.ScalarType
	}
	return out
}

// Variables is every one that a definition has, sorted by name in the order of the
// kind's fields, whether or not it is given by type.
func (t Table) Variables(resource string) []Variable { return t.variables[resource] }

// VariablesVary reports whether any of them differs between environments.
func (t Table) VariablesVary() bool {
	for _, variables := range t.variables {
		if slices.ContainsFunc(variables, func(v Variable) bool { return v.Same == nil }) {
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
		for _, f := range k.Schema().Fields {
			if !f.ByType {
				continue
			}
			entries, _ := d.Attrs[f.Name].(map[string]any)
			for _, key := range slices.Sorted(maps.Keys(entries)) {
				path := []string{f.Name, key}
				values, byType := entries[key].(schema.ByType)
				if byType {
					ds = append(ds, checkVariable(d.File, schema.SettingName(path...), values, envs)...)
				} else {
					values = schema.ByType{schema.DefaultType: entries[key]}
				}
				out[d.Name] = append(out[d.Name], newVariable(d.File, path, values, envs))
			}
		}
	}
	return out, ds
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
func newVariable(file string, path []string, byType schema.ByType, envs []naming.Environment) Variable {
	out := Variable{Setting: Setting{Path: path, Name: schema.SettingName(path...), In: map[string]Value{}},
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
	if len(values) > 0 && !slices.ContainsFunc(values, func(v any) bool { return v != values[0] }) {
		out.Same = values[0]
	}
	return out
}
