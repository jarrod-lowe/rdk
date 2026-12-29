// Package settings decides the values that policies give to definitions (DD-7, DD-29,
// DD-30).
// It is the one place that does: rdk apply generates from it, and anything that says
// where a value came from asks it too.
//
// For each setting, in each environment, the first of these that says something holds: the
// definition (its own number, or its size), a policy's defaults, rdk's own default. A
// setting that no policy has a say in is not here: it is the same in every environment,
// and the kind has it.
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
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// SizeField is the field with which a definition asks for a size.
const SizeField = "size"

// Source is where a value was written. It is empty for rdk's own default.
type Source struct {
	File string // the policy's, or the definition's own
	Size string // empty for one of the policy's defaults
	Key  string // the type of environment, or policy.Default; empty for a definition's own value
}

// Value is one setting's value in one environment.
type Value struct {
	Value  any // nil if a size has none for the type, which Resolve refuses once an environment has it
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
	rules      rules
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

// Types are the types of environment, which are the keys in a policy beside policy.Default.
var Types = []string{naming.TypeDev, naming.TypeStage, naming.TypeProd}

// byType is what policies say of one setting, by type of environment or policy.Default.
type byType map[string]Value

// in is the value for one type of environment, if there is one.
func (b byType) in(typ string) (Value, bool) {
	if v, ok := b[typ]; ok {
		return v, true
	}
	v, ok := b[policy.Default]
	return v, ok
}

// size is what one policy says of one size, by setting.
type size struct {
	file     string
	settings map[string]byType
}

// rules are what all policies say, by the kind of policy: the sizes by name, and the
// defaults by setting.
type rules struct {
	sizes    map[string]map[string]size
	defaults map[string]map[string]byType
}

// accepted is the kinds of policy that definitions of a kind accept.
func accepted(kindName string) []string {
	k, _ := kind.Lookup(kindName)
	if g, ok := k.(kind.Governed); ok {
		return g.Policies()
	}
	return nil
}

// size is the size with a name that a definition of the kind can ask for.
func (r rules) size(kindName, name string) (size, bool) {
	for _, p := range accepted(kindName) {
		if s, ok := r.sizes[p][name]; ok {
			return s, true
		}
	}
	return size{}, false
}

// sizeNames is the names of all of those, sorted.
func (r rules) sizeNames(kindName string) []string {
	var out []string
	for _, p := range accepted(kindName) {
		out = slices.AppendSeq(out, maps.Keys(r.sizes[p]))
	}
	slices.Sort(out)
	return out
}

// defaultOf is the default for one setting of a definition of the kind.
func (r rules) defaultOf(kindName, setting string) byType {
	for _, p := range accepted(kindName) {
		if b := r.defaults[p][setting]; len(b) > 0 {
			return b
		}
	}
	return nil
}

// says is everything that gives d a value for one setting in environments of one type.
// The first holds, and it is over the others. The last is rdk's own default, unless d asks
// for a size that has no value for the type: then that is all, as nothing takes its place.
func (r rules) says(d parse.Definition, f schema.Field, typ string) []Value {
	var out []Value
	if v, ok := d.Attrs[f.Name]; ok {
		out = append(out, Value{Value: v, Source: Source{File: d.File}})
	}
	if name, asked := d.Attrs[SizeField].(string); asked && f.Sized {
		s, _ := r.size(d.Kind, name)
		v, ok := s.settings[f.Name].in(typ)
		if !ok {
			return []Value{{Source: Source{File: s.file, Size: name}}}
		}
		out = append(out, v)
	}
	if v, ok := r.defaultOf(d.Kind, f.Name).in(typ); ok {
		out = append(out, v)
	}
	return append(out, Value{Value: f.RdkDefault})
}

// Why is every value that one setting of d could have in environments of one type, for
// rdk explain. The first is the one it has. f is a field with an RdkDefault.
func (t Table) Why(d parse.Definition, f schema.Field, typ string) []Value {
	return t.rules.says(d, f, typ)
}

// Resolve gives every definition its values, or says what is wrong with the
// policies. The result does not depend on the order of the definitions.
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
	defaults, more := readDefaults(defs, envs)
	ds = append(ds, more...)
	r := rules{sizes, defaults}
	table := Table{byResource: map[string][]Setting{}, rules: r}
	for _, d := range defs {
		k, ok := kind.Lookup(d.Kind)
		if !ok {
			continue
		}
		fields := slices.SortedFunc(slices.Values(k.Schema().Fields), func(a, b schema.Field) int { return strings.Compare(a.Name, b.Name) })
		name, asked := d.Attrs[SizeField].(string)
		asked = asked && len(sizedSettings(d.Kind)) > 0
		found, known := r.size(d.Kind, name)
		if asked && !known {
			ds = append(ds, unknownSize(d, name, r.sizeNames(d.Kind)))
		}
		for _, f := range fields {
			_, own := d.Attrs[f.Name]
			fromSize := asked && f.Sized
			switch {
			case own && fromSize:
				ds = append(ds, diag.Diagnostic{
					Code: diag.CodeSizeWithSetting, File: d.File, Field: f.Name,
					Summary: fmt.Sprintf("both %q and %q are given", SizeField, f.Name),
					Hint:    fmt.Sprintf("keep %q, or keep %q, which is then the same in every environment", SizeField, f.Name),
				})
			case own:
			case fromSize && known:
				table.byResource[d.Name] = append(table.byResource[d.Name], r.setting(d, f, found.settings[f.Name], envs))
			case fromSize: // refused above
			case f.RdkDefault != nil:
				given := r.defaultOf(d.Kind, f.Name)
				s := r.setting(d, f, given, envs)
				if len(given) > 0 && (len(envs) == 0 || s.fromPolicy()) {
					table.byResource[d.Name] = append(table.byResource[d.Name], s)
				}
			}
		}
	}
	return table, ds
}

// fromPolicy reports whether a policy gives the setting in any environment.
func (s Setting) fromPolicy() bool {
	for _, v := range s.In {
		if v.Source != (Source{}) {
			return true
		}
	}
	return false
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
			strings.ReplaceAll("kind: "+accepted(d.Kind)[0]+"\nname: sizes\ndescription: What each size means\n"+policy.Example(name), "\n", "\n  ")
		return out
	}
	out.Summary = fmt.Sprintf("%q is %q, which no policy defines for %s", SizeField, name, d.Kind)
	out.Hint = fmt.Sprintf("the sizes for %s are %s", d.Kind, And(known))
	if len(known) == 1 {
		out.Hint = fmt.Sprintf("the only size for %s is %s", d.Kind, known[0])
	}
	return out
}

// And is a list in words: "a", "a and b", "a, b and c".
func And(words []string) string {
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
	return "the environments " + And(envs) + " have"
}

// readSizes collects the sizes of every policy, by its kind and their names, and checks
// each, whether or not a definition asks for it.
func readSizes(defs []parse.Definition, envs []naming.Environment) (map[string]map[string]size, []diag.Diagnostic) {
	out := map[string]map[string]size{}
	var ds []diag.Diagnostic
	for _, d := range defs {
		if !policy.Is(d.Kind) {
			continue
		}
		byName, _ := d.Attrs["sizes"].(map[string]any)
		for _, name := range slices.Sorted(maps.Keys(byName)) {
			field := "sizes." + name
			if first, twice := out[d.Kind][name]; twice {
				ds = append(ds, diag.Diagnostic{
					Code: diag.CodeSizeDuplicate, File: d.File, Field: field,
					Summary: fmt.Sprintf("the size %q is also defined in %s", name, first.file),
					Hint:    "keep one of the two",
				})
				continue
			}
			s := size{file: d.File, settings: map[string]byType{}}
			bySetting, _ := byName[name].(map[string]any)
			for _, setting := range slices.Sorted(maps.Keys(bySetting)) {
				values, _ := bySetting[setting].(map[string]any)
				ds = append(ds, checkKeys(d.File, field+"."+setting, values, envs)...)
				ds = append(ds, checkComplete(d.File, field+"."+setting, values, envs)...)
				s.settings[setting] = byType{}
				for key, v := range values {
					s.settings[setting][key] = Value{Value: v, Source: Source{File: d.File, Size: name, Key: key}}
				}
			}
			if out[d.Kind] == nil {
				out[d.Kind] = map[string]size{}
			}
			out[d.Kind][name] = s
		}
	}
	return out, ds
}

// readDefaults collects the defaults of every policy, by its kind and the setting. Several
// policies can each say something of one setting, but not for the same key.
func readDefaults(defs []parse.Definition, envs []naming.Environment) (map[string]map[string]byType, []diag.Diagnostic) {
	out := map[string]map[string]byType{}
	var ds []diag.Diagnostic
	for _, d := range defs {
		if !policy.Is(d.Kind) {
			continue
		}
		bySetting, _ := d.Attrs["defaults"].(map[string]any)
		for _, setting := range slices.Sorted(maps.Keys(bySetting)) {
			values, _ := bySetting[setting].(map[string]any)
			field := "defaults." + setting
			ds = append(ds, checkKeys(d.File, field, values, envs)...)
			if out[d.Kind] == nil {
				out[d.Kind] = map[string]byType{}
			}
			if out[d.Kind][setting] == nil {
				out[d.Kind][setting] = byType{}
			}
			for _, key := range slices.Sorted(maps.Keys(values)) {
				if first, twice := out[d.Kind][setting][key]; twice {
					ds = append(ds, diag.Diagnostic{
						Code: diag.CodeDefaultDuplicate, File: d.File, Field: field + "." + key,
						Summary: fmt.Sprintf("%q is also given in %s", field+"."+key, first.Source.File),
						Hint:    "keep one of the two",
					})
					continue
				}
				out[d.Kind][setting][key] = Value{Value: values[key], Source: Source{File: d.File, Key: key}}
			}
		}
	}
	return out, ds
}

// checkKeys checks that the keys of one setting are types of environment.
func checkKeys(file, field string, values map[string]any, envs []naming.Environment) []diag.Diagnostic {
	var ds []diag.Diagnostic
	for _, key := range slices.Sorted(maps.Keys(values)) {
		if key == policy.Default || slices.Contains(Types, key) {
			continue
		}
		hint := "the keys are " + And(append(slices.Clone(Types), policy.Default))
		for _, e := range envs {
			if e.Name == key {
				hint += fmt.Sprintf(". The environment %s has the type %s", e.Name, e.Type)
			}
		}
		ds = append(ds, diag.Diagnostic{
			Code: diag.CodePolicyTypeUnknown, File: file, Field: field + "." + key,
			Summary: fmt.Sprintf("%q has the key %q, which is not a type of environment", field, key),
			Hint:    hint,
		})
	}
	return ds
}

// checkComplete checks that one setting of a size has a value for every environment. A
// size with none is an error, and does not fall to the kind's default: a "large" function
// with the smallest memory would be wrong with nothing to show it. A default that has
// none does fall through, as there nobody asked for anything.
func checkComplete(file, field string, values map[string]any, envs []naming.Environment) []diag.Diagnostic {
	if _, ok := values[policy.Default]; ok {
		return nil
	}
	var ds []diag.Diagnostic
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
			Hint:    fmt.Sprintf("add %s, or the types of environment: %s", policy.Default, strings.Join(Types, ", ")),
		})
	}
	return ds
}

// setting is one setting of d in every environment. With no environment yet, it is the
// same everywhere if only one value is possible: given is then what decides, which is
// what d's size says, or else the policies' defaults.
func (r rules) setting(d parse.Definition, f schema.Field, given byType, envs []naming.Environment) Setting {
	out := Setting{Name: f.Name, In: map[string]Value{}}
	var values []any
	for _, e := range envs {
		v := r.says(d, f, e.Type)[0]
		out.In[e.Name] = v
		values = append(values, v.Value)
	}
	if len(envs) == 0 {
		for _, v := range given {
			values = append(values, v.Value)
		}
		_, rest := given[policy.Default]
		_, asked := d.Attrs[SizeField]
		if size := asked && f.Sized; !size && !rest && len(given) < len(Types) { // a size must have a value
			values = append(values, f.RdkDefault)
		}
	}
	if len(values) > 0 && !slices.ContainsFunc(values, func(v any) bool { return v != values[0] }) {
		out.Same = values[0]
	}
	return out
}
