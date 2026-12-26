// Package settings decides the values that policies give to definitions (DD-7, DD-29).
// It is the one place that does: rdk apply generates from it, and anything that says
// where a value came from asks it too.
//
// Today a policy can only say what a size means. A setting that a definition gives as a
// number, or leaves to its kind's own default, is not here: it is the same in every
// environment, and the kind has it.
package settings

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/environment"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// SizeField is the field with which a definition asks for a size.
const SizeField = "size"

// Source is where a value was written.
type Source struct {
	File string // the policy's
	Size string
	Key  string // the type of environment, or policy.Default
}

// Value is one setting's value in one environment.
type Value struct {
	Value  any
	Source Source
}

// Setting is one setting of one definition, as a policy has it.
type Setting struct {
	Name string
	// In is the value in each environment, by the environment's name.
	In map[string]Value
	// Same is the value if it is the same everywhere, and nil if not.
	Same any
}

// Table is the settings that policies give, by definition.
type Table struct {
	byResource map[string][]Setting
}

// Of is what policies give to one definition, sorted by name.
func (t Table) Of(resource string) []Setting { return t.byResource[resource] }

// Varying is each value in one environment of the settings that differ between
// environments, by definition and setting. The rest are the same everywhere.
func (t Table) Varying(env string) map[string]map[string]any {
	out := map[string]map[string]any{}
	for resource, settings := range t.byResource {
		for _, s := range settings {
			if s.Same != nil {
				continue
			}
			if out[resource] == nil {
				out[resource] = map[string]any{}
			}
			out[resource][s.Name] = s.In[env].Value
		}
	}
	return out
}

// Varies reports whether any setting differs between environments.
func (t Table) Varies() bool {
	for _, settings := range t.byResource {
		if slices.ContainsFunc(settings, func(s Setting) bool { return s.Same == nil }) {
			return true
		}
	}
	return false
}

var types = []string{naming.TypeDev, naming.TypeStage, naming.TypeProd}

// size is what one policy says of one size: setting, then type or policy.Default.
type size struct {
	file     string
	settings map[string]map[string]any
}

// Resolve gives every definition its values, or says what is wrong with the sizes. The
// result does not depend on the order of the definitions.
func Resolve(defs []parse.Definition) (Table, []diag.Diagnostic) {
	defs = slices.Clone(defs)
	slices.SortStableFunc(defs, func(a, b parse.Definition) int { return cmp.Compare(a.File, b.File) })
	var envs []naming.Environment
	for _, d := range defs {
		if d.Kind == "environment" {
			envs = append(envs, environment.FromAttrs(d.Attrs))
		}
	}
	slices.SortFunc(envs, func(a, b naming.Environment) int { return strings.Compare(a.Name, b.Name) })

	sizes, ds := readSizes(defs, envs)
	table := Table{byResource: map[string][]Setting{}}
	for _, d := range defs {
		name, asked := d.Attrs[SizeField].(string)
		sized := sizedSettings(d.Kind)
		if !asked || len(sized) == 0 {
			continue
		}
		clash := false
		for _, s := range sized {
			if _, both := d.Attrs[s]; both {
				clash = true
				ds = append(ds, diag.Diagnostic{
					Code: diag.CodeSizeWithSetting, File: d.File, Field: s,
					Summary: fmt.Sprintf("both %q and %q are given", SizeField, s),
					Hint:    fmt.Sprintf("keep %q, or keep %q, which is then the same in every environment", SizeField, s),
				})
			}
		}
		found, ok := sizes[d.Kind][name]
		if !ok {
			ds = append(ds, unknownSize(d, name, slices.Sorted(maps.Keys(sizes[d.Kind]))))
			continue
		}
		if clash {
			continue
		}
		for _, s := range sized {
			table.byResource[d.Name] = append(table.byResource[d.Name], setting(s, name, found, envs))
		}
	}
	return table, ds
}

// sizedSettings is the settings of a kind that a size gives, sorted.
func sizedSettings(kindName string) []string {
	k, ok := kind.Lookup(kindName)
	if !ok {
		return nil
	}
	var out []string
	for _, f := range k.Schema().Fields {
		if f.Sized {
			out = append(out, f.Name)
		}
	}
	slices.Sort(out)
	return out
}

func unknownSize(d parse.Definition, name string, known []string) diag.Diagnostic {
	out := diag.Diagnostic{Code: diag.CodeSizeUnknown, File: d.File, Field: SizeField}
	if len(known) == 0 {
		out.Summary = fmt.Sprintf("%q is %q, and no policy defines any size for %s", SizeField, name, d.Kind)
		out.Hint = "add a file such as rdk/sizes.yaml:\n  " +
			strings.ReplaceAll("kind: policy\nname: sizes\ndescription: What each size means\n"+policy.Example(d.Kind, name), "\n", "\n  ")
		return out
	}
	out.Summary = fmt.Sprintf("%q is %q, which no policy defines for %s", SizeField, name, d.Kind)
	out.Hint = fmt.Sprintf("the sizes for %s are %s", d.Kind, and(known))
	if len(known) == 1 {
		out.Hint = fmt.Sprintf("the only size for %s is %s", d.Kind, known[0])
	}
	return out
}

// and is a list in words: "a", "a and b", "a, b and c".
func and(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	last := len(words) - 1
	return strings.Join(words[:last], ", ") + " and " + words[last]
}

func whichHave(envs []string) string {
	if len(envs) == 1 {
		return "the environment " + envs[0] + " has"
	}
	return "the environments " + and(envs) + " have"
}

// readSizes collects the sizes of every policy, by kind and name, and checks each,
// whether or not a definition asks for it.
func readSizes(defs []parse.Definition, envs []naming.Environment) (map[string]map[string]size, []diag.Diagnostic) {
	out := map[string]map[string]size{}
	var ds []diag.Diagnostic
	for _, d := range defs {
		if d.Kind != "policy" {
			continue
		}
		byKind, _ := d.Attrs["sizes"].(map[string]any)
		for _, k := range slices.Sorted(maps.Keys(byKind)) {
			byName, _ := byKind[k].(map[string]any)
			for _, name := range slices.Sorted(maps.Keys(byName)) {
				field := strings.Join([]string{"sizes", k, name}, ".")
				if first, twice := out[k][name]; twice {
					ds = append(ds, diag.Diagnostic{
						Code: diag.CodeSizeDuplicate, File: d.File, Field: field,
						Summary: fmt.Sprintf("the size %q for %s is also defined in %s", name, k, first.file),
						Hint:    "keep one of the two",
					})
					continue
				}
				s := size{file: d.File, settings: map[string]map[string]any{}}
				bySetting, _ := byName[name].(map[string]any)
				for _, setting := range slices.Sorted(maps.Keys(bySetting)) {
					s.settings[setting], _ = bySetting[setting].(map[string]any)
					ds = append(ds, checkTypes(d.File, field+"."+setting, s.settings[setting], envs)...)
				}
				if out[k] == nil {
					out[k] = map[string]size{}
				}
				out[k][name] = s
			}
		}
	}
	return out, ds
}

// checkTypes checks the keys of one setting, and that there is a value for every
// environment. A size with none is an error, and does not fall to the kind's default: a
// "large" function with the smallest memory would be wrong with nothing to show it.
func checkTypes(file, field string, values map[string]any, envs []naming.Environment) []diag.Diagnostic {
	var ds []diag.Diagnostic
	for _, key := range slices.Sorted(maps.Keys(values)) {
		if key == policy.Default || slices.Contains(types, key) {
			continue
		}
		hint := "the keys are " + and(append(slices.Clone(types), policy.Default))
		for _, e := range envs {
			if e.Name == key {
				hint += fmt.Sprintf(". The environment %s has the type %s", e.Name, e.Type)
			}
		}
		ds = append(ds, diag.Diagnostic{
			Code: diag.CodeSizeTypeUnknown, File: file, Field: field + "." + key,
			Summary: fmt.Sprintf("%q has the key %q, which is not a type of environment", field, key),
			Hint:    hint,
		})
	}
	if _, ok := values[policy.Default]; ok {
		return ds
	}
	missing := map[string][]string{} // type -> its environments
	for _, e := range envs {
		if _, ok := values[e.Type]; !ok {
			missing[e.Type] = append(missing[e.Type], e.Name)
		}
	}
	for _, typ := range slices.Sorted(maps.Keys(missing)) {
		ds = append(ds, diag.Diagnostic{
			Code: diag.CodeSizeIncomplete, File: file, Field: field,
			Summary: fmt.Sprintf("%q has no value for the type %s, which %s", field, typ, whichHave(missing[typ])),
			Hint:    fmt.Sprintf("add %s, or add %s for every type that is not listed", typ, policy.Default),
		})
	}
	if len(values) == 0 && len(envs) == 0 {
		ds = append(ds, diag.Diagnostic{
			Code: diag.CodeSizeIncomplete, File: file, Field: field,
			Summary: fmt.Sprintf("%q has no value", field),
			Hint:    fmt.Sprintf("add %s, or the types of environment: %s", policy.Default, strings.Join(types, ", ")),
		})
	}
	return ds
}

// setting is one setting of a size in every environment. With no environment yet, it is
// the same everywhere if all that the size says is one value.
func setting(name, sizeName string, from size, envs []naming.Environment) Setting {
	out := Setting{Name: name, In: map[string]Value{}}
	var values []any
	for _, e := range envs {
		key := e.Type
		v, ok := from.settings[name][key]
		if !ok {
			key = policy.Default
			v = from.settings[name][key]
		}
		out.In[e.Name] = Value{Value: v, Source: Source{File: from.file, Size: sizeName, Key: key}}
		values = append(values, v)
	}
	if len(envs) == 0 {
		values = slices.Collect(maps.Values(from.settings[name]))
	}
	if len(values) > 0 && !slices.ContainsFunc(values, func(v any) bool { return v != values[0] }) {
		out.Same = values[0]
	}
	return out
}
