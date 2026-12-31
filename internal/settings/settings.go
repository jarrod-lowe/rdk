// Package settings decides the values that policies give to definitions (DD-7, DD-29,
// DD-30, DD-36).
// It is the one place that does: rdk apply generates from it, and anything that says
// where a value came from asks it too.
//
// For each setting, in each environment, the first of these that says something holds: the
// definition (its own number, or an entry of a policy that it names, such as a size), a
// policy's defaults, rdk's own default.
//
// An entry is what a policy says under a name: a size, or one of the kind's own
// (schema.Field.Entry), such as a bucket's retention. A definition asks for it by name.
package settings

import (
	"cmp"
	"fmt"
	"maps"
	"reflect"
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

// size is what an entry in the sizes is called. A definition asks for one with sizeField.
const size = "size"

var sizeField = schema.PolicyField(size)

// sizesBlock is where a policy has the sizes. Other entries are in a block with the name
// that the field that asks for them gives (schema.Field.EntriesBlock).
const sizesBlock = "sizes"

// Source is where a value was written. It is empty for rdk's own default.
type Source struct {
	File string // the policy's, or the definition's own
	Key  string // the type of environment, or policy.Default; empty for a definition's own value
	// Field and Entry are the policy's own names for the entry with the value: size and
	// large, which a definition asks for with `size_policy: large`. They are empty for a value that is not in an entry.
	Field, Entry string
	// Chosen is the policy with the default that names the entry. It is empty if the
	// definition does.
	Chosen string
	// Unused is why a setting does not count (schema.Field.When), such as "capacity.mode is
	// on-demand". It then has no value, and nothing is wrong. The rest is empty.
	Unused string
}

// Says is where the value came from, in words. dir is where the definitions are.
func (s Source) Says(dir string) string {
	switch {
	case s == Source{}:
		return "rdk's own default"
	case s.Unused != "":
		return "not used while " + s.Unused
	case s.Entry != "":
		return fmt.Sprintf("%s %q in %s/%s", s.Field, s.Entry, dir, s.File)
	case s.Key != "":
		return fmt.Sprintf("a default in %s/%s", dir, s.File)
	}
	return "from " + dir + "/" + s.File
}

// ByDefault is, for a value of an entry that a default names, which default: words to put after
// Says. It is empty for any other.
func (s Source) ByDefault(dir string) string {
	switch s.Chosen {
	case "":
		return ""
	case s.File:
		return ", by a default"
	}
	return ", by a default in " + dir + "/" + s.Chosen
}

// Value is one setting's value in one environment.
type Value struct {
	Value  any // nil if an entry has none for the type, which Resolve refuses once an environment has it
	Source Source
}

// Setting is one setting of one definition.
type Setting struct {
	// Path is where the setting is among the inputs of the module: its name, after the names
	// of what it is inside.
	Path []string
	Name string // the path as one word, such as folders.mail.remove_after_days
	// In is the value in each environment, by the environment's name.
	In map[string]Value
	// Same is the value if it is the same everywhere, and nil if not.
	Same any

	item  item
	given bool // a policy gives it, or rdk's own value depends on the type, so the module must be told
}

// Table is the settings of every definition.
type Table struct {
	byResource map[string][]Setting
	rules      rules
	variables  map[string][]Variable
}

// Of is what policies give to one definition, sorted by name. The rest is the same in
// every environment, and the kind or its module has it.
func (t Table) Of(resource string) []Setting {
	var out []Setting
	for _, s := range t.byResource[resource] {
		if s.given {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, func(a, b Setting) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// All is every setting of one definition that can come from somewhere else than the
// definition, in the order of the kind's fields.
func (t Table) All(resource string) []Setting { return t.byResource[resource] }

// Varying is each value in one environment of the settings and variables that differ
// between environments, by definition and by the name of the setting. The rest are the same everywhere.
func (t Table) Varying(env string) map[string]map[string]any {
	out := map[string]map[string]any{}
	for resource := range t.byResource {
		for _, s := range t.varying(resource) {
			if out[resource] == nil {
				out[resource] = map[string]any{}
			}
			out[resource][s.Name] = s.In[env].Value
		}
	}
	return out
}

// varying is the settings and variables of one definition that differ between
// environments.
func (t Table) varying(resource string) []Setting {
	all := t.Of(resource)
	for _, v := range t.variables[resource] {
		if !v.OnlyForRdk() {
			all = append(all, v.Setting)
		}
	}
	return slices.DeleteFunc(all, func(s Setting) bool { return s.Same != nil })
}

// Varies reports whether any setting or variable differs between environments.
func (t Table) Varies() bool {
	for resource := range t.byResource {
		if len(t.varying(resource)) > 0 {
			return true
		}
	}
	return false
}

// Types are the types of environment, which are the keys in a policy beside policy.Default.
var Types = []string{naming.TypeDev, naming.TypeStage, naming.TypeProd}

// item is one setting that a definition has, before anything is known of its value.
type item struct {
	path  []string
	field schema.Field
	// entry is the block of a policy that has the setting in its entries, and folder the key that the
	// field that names the entry is under, if it is in a map. Both are empty for a setting that is a field.
	entry, folder string
	beside        []schema.Field // the settings of the same entry, this one too
	// from is the kind of policy that gives the setting to the whole project (policy.Alarms). No
	// definition has a say in it. It is empty for every other setting.
	from string
	// use is for a setting of an entry that a connection asks for. It is nil for every other setting.
	use *schema.EntryUse
}

// kind is the one that the policies with the entry are about, for a setting of the definition d.
func (i item) kind(d parse.Definition) string {
	if i.use != nil {
		return i.use.About
	}
	return d.Kind
}

// named is the entry that d itself asks for, for the whole of it.
func (i item) named(d parse.Definition) string {
	if i.use != nil {
		return i.use.Name
	}
	return namedIn(d, i.entry, "", i.entry)
}

func (i item) name() string { return schema.SettingName(i.path...) }

// other is another setting of the same entry.
func (i item) other(setting string) item {
	i.path = append(slices.Clone(i.path[:len(i.path)-1]), setting)
	i.field = fieldIn(i.beside, setting)
	return i
}

func fieldIn(fields []schema.Field, name string) schema.Field {
	n := slices.IndexFunc(fields, func(f schema.Field) bool { return f.Name == name })
	return fields[n] // a test over the registry checks that When names one
}

// itemsOf is the settings that d has, in the order of the kind's fields. Those of the connection to its
// function are first, and those of its other connections last.
func itemsOf(d parse.Definition) []item {
	k, ok := kind.Lookup(d.Kind)
	if !ok {
		return nil
	}
	var out []item
	var uses []schema.EntryUse
	if u, ok := k.(kind.EntryUser); ok {
		uses = u.EntryUses(d.Attrs)
	}
	use := func(wanted func(schema.EntryUse) bool) {
		for _, u := range uses {
			if !wanted(u) {
				continue
			}
			for _, s := range u.Field.Entry {
				out = append(out, item{path: append(slices.Clone(u.To), s.Name), field: s, entry: u.Field.EntryBlock(), beside: u.Field.Entry, use: &u})
			}
		}
	}
	if c, ok := k.(kind.FunctionConnector); ok && len(c.CallsFunctions(d.Attrs)) > 0 {
		for _, f := range k.Schema().CallFields { // kind.ConnectionReader has put their values in the attributes
			if f.RdkDefault != nil {
				out = append(out, item{path: []string{f.Name}, field: f})
			}
			use(func(u schema.EntryUse) bool { return u.About == d.Kind && u.Field.Name == f.Name })
		}
	}
	for _, f := range k.Schema().Fields {
		if _, has := d.Attrs[f.Needs]; f.Needs != "" && !has {
			continue
		}
		// One that is by type is among the variables, if the definition gives it (readVariables).
		_, given := d.Attrs[f.Name]
		if f.RdkDefault != nil || f.OwnDefault != nil && !(f.ByType && given) {
			out = append(out, item{path: []string{f.Name}, field: f})
		}
		for _, s := range f.Entry {
			out = append(out, item{path: []string{f.EntryBlock(), s.Name}, field: s, entry: f.EntryBlock(), beside: f.Entry})
		}
		if f.Item == nil {
			continue
		}
		byFolder, _ := d.Attrs[f.Name].(map[string]any)
		for _, folder := range slices.Sorted(maps.Keys(byFolder)) {
			for _, e := range f.Item.Fields {
				for _, s := range e.Entry {
					out = append(out, item{path: []string{f.Name, folder, s.Name}, field: s, entry: e.EntryBlock(), folder: folder, beside: e.Entry})
				}
			}
		}
	}
	use(func(u schema.EntryUse) bool { return u.About != d.Kind })
	if kind.AlarmsOf(k, d.Attrs) {
		out = append(out, item{path: []string{kind.InputAlarm, kind.AlarmSend}, field: policy.SendField(), from: policy.Alarms})
	}
	return out
}

// asks is an entry that a definition asks for: the value of a field that names one.
type asks struct {
	kind  string   // that the policies are about
	path  []string // of the field in the definition
	entry string   // the block of the policy that has it
	name  string
}

// asked is every entry that d asks for, but for a size.
func asked(d parse.Definition) []asks {
	var out []asks
	for _, i := range itemsOf(d) {
		if i.entry == "" {
			continue
		}
		path := append(slices.Clone(i.path[:len(i.path)-1]), schema.PolicyField(i.entry))
		if i.folder == "" {
			path = []string{schema.PolicyField(i.entry)}
		}
		a := asks{kind: d.Kind, path: path, entry: i.entry, name: namedIn(d, i.path[0], i.folder, i.entry)}
		if i.use != nil {
			a = asks{kind: i.use.About, path: []string{i.use.At}, entry: i.entry, name: i.use.Name}
		}
		if a.name != "" && !slices.ContainsFunc(out, func(b asks) bool { return slices.Equal(a.path, b.path) }) {
			out = append(out, a)
		}
	}
	return out
}

// namedIn is the entry of a block that d names, or that it names under a folder in field.
func namedIn(d parse.Definition, field, folder, entry string) string {
	attrs := d.Attrs
	if folder != "" {
		byFolder, _ := attrs[field].(map[string]any)
		attrs, _ = byFolder[folder].(map[string]any)
	}
	name, _ := attrs[schema.PolicyField(entry)].(string)
	return name
}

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

// entry is what one policy says under one name, by setting.
type entry struct {
	file     string
	settings map[string]byType
}

// rules are what all policies say, by the kind of policy: the entries by their
// block and by name, and the defaults by setting.
type rules struct {
	entries  map[string]map[string]map[string]entry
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

// entry is the one with a name that a definition of the kind can ask for in a field.
func (r rules) entry(kindName, field, name string) (entry, bool) {
	for _, p := range accepted(kindName) {
		if e, ok := r.entries[p][field][name]; ok {
			return e, true
		}
	}
	return entry{}, false
}

// names is the names of all of those, sorted.
func (r rules) names(kindName, field string) []string {
	var out []string
	for _, p := range accepted(kindName) {
		out = slices.AppendSeq(out, maps.Keys(r.entries[p][field]))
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
// for an entry that has no value for the type: then that is all, as nothing takes its place.
func (r rules) says(d parse.Definition, i item, typ string) []Value {
	if i.entry != "" {
		return r.entrySays(d, i, typ)
	}
	f := i.field
	if i.from != "" {
		var out []Value
		if v, ok := r.defaults[i.from][f.Name].in(typ); ok {
			out = append(out, v)
		}
		return append(out, Value{Value: f.RdkDefault})
	}
	var out []Value
	if v, ok := d.Attrs[f.Name]; ok {
		out = append(out, Value{Value: v, Source: Source{File: d.File}})
	}
	if f.OwnDefault != nil {
		return append(out, Value{Value: f.OwnDefault})
	}
	if name, asked := d.Attrs[sizeField].(string); asked && f.Sized {
		v, _ := r.fromEntry(d.Kind, size, name, f, typ, "")
		if v.Value == nil {
			return []Value{v}
		}
		out = append(out, v)
	}
	if v, ok := r.defaultOf(d.Kind, f.Name).in(typ); ok {
		out = append(out, v)
	}
	if own, ok := f.RdkDefaultIn[typ]; ok {
		return append(out, Value{Value: own})
	}
	return append(out, Value{Value: f.RdkDefault})
}

// fromEntry is what an entry says of a setting for one type, and whether it says anything.
// With no value for the type, it is a Value with only its Source.
func (r rules) fromEntry(kindName, field, name string, f schema.Field, typ, chosen string) (Value, bool) {
	e, _ := r.entry(kindName, field, name)
	values, ok := e.settings[f.Name]
	v, _ := values.in(typ)
	if v.Value == nil {
		v.Source = Source{File: e.file, Field: field, Entry: name}
	}
	v.Source.Chosen = chosen
	return v, ok
}

// entrySays is says for a setting that only entries have. An entry that leaves it out
// means rdk's own value, but under a folder it means what the folder is in: a folder with
// a shorter name, or else the whole definition.
func (r rules) entrySays(d parse.Definition, i item, typ string) []Value {
	if when := i.field.When; when != nil {
		other := i.other(when.Setting)
		if is := r.entrySays(d, other, typ)[0].Value; is != nil && !when.Counts(is) {
			return []Value{{Source: Source{Unused: fmt.Sprintf("%s is %v", other.name(), is)}}}
		}
	}
	var out []Value
	ended := false // rdk's own value holds here, so nothing after it could
	add := func(name, chosen string, whole bool) {
		v, ok := r.fromEntry(i.kind(d), i.entry, name, i.field, typ, chosen)
		if whole = whole && !ended; !ok && whole {
			if i.field.RdkDefault != nil { // else the entry has to say it, and v names it
				v = Value{Value: i.field.RdkDefault}
			}
			ended = true
		}
		if ok || whole {
			out = append(out, v)
		}
	}
	if i.folder != "" {
		field := i.path[0]
		byFolder, _ := d.Attrs[field].(map[string]any)
		folders := slices.Sorted(maps.Keys(byFolder))
		slices.Reverse(folders) // the innermost first
		for _, folder := range folders {
			if folder == i.folder || strings.HasPrefix(i.folder, folder+"/") {
				add(namedIn(d, field, folder, i.entry), "", false)
			}
		}
	}
	if name := i.named(d); name != "" {
		add(name, "", true)
	}
	if v, ok := r.defaultOf(i.kind(d), i.entry).in(typ); ok {
		name, _ := v.Value.(string)
		add(name, v.Source.File, true)
	}
	if !ended && (i.field.RdkDefault != nil || len(out) == 0) {
		out = append(out, Value{Value: i.field.RdkDefault})
	}
	if out[0].Value == nil {
		return out[:1]
	}
	return out
}

// Why is every value that one setting of d could have in environments of one type, for
// rdk explain. The first is the one it has.
func (t Table) Why(d parse.Definition, s Setting, typ string) []Value {
	return t.rules.says(d, s.item, typ)
}

// Checker is an optional capability of a kind: rules for what its settings come to
// together, which no schema can say. It gets the values in each environment (or for each
// type, while there are none), and returns errors and warnings.
type Checker interface {
	CheckSettings(attrs map[string]any, in []schema.Settings) []schema.FieldError
}

// environmentsOf is the environments, sorted by name.
func environmentsOf(defs []parse.Definition) []naming.Environment {
	var envs []naming.Environment
	for _, d := range defs {
		if d.Kind == "environment" {
			envs = append(envs, environment.FromAttrs(d.Attrs))
		}
	}
	slices.SortFunc(envs, func(a, b naming.Environment) int { return strings.Compare(a.Name, b.Name) })
	return envs
}

// Resolve gives every definition its values, or says what is wrong with the
// policies, and with what the values come to together. Some of what it says can be
// warnings. The result does not depend on the order of the definitions.
func Resolve(defs []parse.Definition) (Table, []diag.Diagnostic) {
	defs = slices.Clone(defs)
	slices.SortStableFunc(defs, func(a, b parse.Definition) int { return cmp.Compare(a.File, b.File) })
	envs := environmentsOf(defs)
	entries, ds := readEntries(defs, envs)
	defaults, more := readDefaults(defs, envs)
	ds = append(ds, more...)
	r := rules{entries, defaults}
	ds = append(ds, r.checkDefaults(defs)...)
	variables, more := readVariables(defs, envs)
	ds = append(ds, more...)
	table := Table{byResource: map[string][]Setting{}, rules: r, variables: variables}
	for _, d := range defs {
		ds = append(ds, r.checkAsked(d)...)
		table.byResource[d.Name] = nil // there, even if it has only variables
		for _, i := range itemsOf(d) {
			table.byResource[d.Name] = append(table.byResource[d.Name], r.setting(d, i, envs))
		}
	}
	if len(ds) > 0 {
		return table, ds
	}
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		if c, ok := k.(Checker); ok {
			for _, e := range c.CheckSettings(d.Attrs, r.together(d, envs)) {
				ds = append(ds, diag.Diagnostic{Code: e.Code, File: d.File, Field: e.Field, Summary: e.Summary, Hint: e.Hint})
			}
		}
	}
	return table, ds
}

// checkAsked checks that a policy has each entry that d asks for, and that d does not also
// say itself what one gives.
func (r rules) checkAsked(d parse.Definition) []diag.Diagnostic {
	var ds []diag.Diagnostic
	if name, ok := d.Attrs[sizeField].(string); ok && len(sizedSettings(d.Kind)) > 0 {
		if _, known := r.entry(d.Kind, size, name); !known {
			ds = append(ds, r.unknown(d, asks{kind: d.Kind, path: []string{sizeField}, entry: size, name: name}))
		}
		for _, setting := range sizedSettings(d.Kind) {
			if _, own := d.Attrs[setting]; own {
				ds = append(ds, diag.Diagnostic{
					Code: diag.CodeSizeWithSetting, File: d.File, Field: setting,
					Summary: fmt.Sprintf("both %q and %q are given", sizeField, setting),
					Hint:    fmt.Sprintf("keep %q, or keep %q, which is then the same in every environment", sizeField, setting),
				})
			}
		}
	}
	for _, a := range asked(d) {
		if _, known := r.entry(a.kind, a.entry, a.name); !known {
			ds = append(ds, r.unknown(d, a))
		}
	}
	return ds
}

// together is what the settings of d come to, for each environment, or for each type while
// there are none.
func (r rules) together(d parse.Definition, envs []naming.Environment) []schema.Settings {
	where := func(e naming.Environment) string { return "in " + e.Name }
	there := len(envs) > 0
	if len(envs) == 0 {
		for _, typ := range Types {
			envs = append(envs, naming.Environment{Type: typ})
		}
		where = func(e naming.Environment) string { return "in an environment of type " + e.Type }
	}
	var out []schema.Settings
	for _, e := range envs {
		s := schema.Settings{Where: where(e), Values: map[string]any{}, Origins: map[string]schema.Origin{}}
		if there {
			s.Type = e.Type
		}
		for _, i := range itemsOf(d) {
			v := r.says(d, i, e.Type)[0]
			if v.Value != nil {
				s.Values[i.name()] = v.Value
			}
			if v.Source.Key != "" {
				s.Origins[i.name()] = schema.Origin{File: v.Source.File, Entry: v.Source.Entry}
			}
		}
		out = append(out, s)
	}
	return out
}

// setting is one setting of d in every environment.
func (r rules) setting(d parse.Definition, i item, envs []naming.Environment) Setting {
	out := Setting{Path: i.path, Name: i.name(), In: map[string]Value{}, item: i}
	var values []Value
	for _, e := range envs {
		v := r.says(d, i, e.Type)[0]
		out.In[e.Name] = v
		values = append(values, v)
	}
	if len(envs) == 0 { // what it would be for each type, where that is known
		for _, typ := range Types {
			if v := r.says(d, i, typ)[0]; v.Value != nil || v.Source.Unused != "" {
				values = append(values, v)
			}
		}
	}
	if len(values) > 0 && !slices.ContainsFunc(values, func(v Value) bool { return !reflect.DeepEqual(v.Value, values[0].Value) }) {
		out.Same = values[0].Value
	}
	if i.folder != "" {
		// Only what the folder's own entry says: the module leaves the rest to the rules
		// of what the folder is in.
		e, _ := r.entry(d.Kind, i.entry, namedIn(d, i.path[0], i.folder, i.entry))
		_, out.given = e.settings[i.field.Name]
		return out
	}
	_, own := d.Attrs[i.field.Name]
	out.given = slices.ContainsFunc(values, func(v Value) bool { return v.Source.Key != "" }) || len(i.field.RdkDefaultIn) > 0 && !own
	return out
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

// unknown is the error for an entry that d asks for and no policy has.
func (r rules) unknown(d parse.Definition, a asks) diag.Diagnostic {
	field, what := schema.SettingName(a.path...), a.entry
	known := r.names(a.kind, a.entry)
	out := diag.Diagnostic{Code: codesOf(a.entry).unknown, File: d.File, Field: field}
	if len(known) == 0 {
		out.Summary = fmt.Sprintf("%q is %q, and no policy defines any %s for %s", field, a.name, what, a.kind)
		out.Hint = addPolicy(accepted(a.kind)[0], a.entry, a.name)
		return out
	}
	out.Summary = fmt.Sprintf("%q is %q, which no policy defines for %s", field, a.name, a.kind)
	out.Hint = theKnown(a.kind, a.entry, known)
	return out
}

// theKnown lists the entries that there are, for a hint.
func theKnown(kindName, field string, known []string) string {
	one, all := "choice for "+field, "choices for "+field
	if field == size {
		one, all = "size for "+kindName, "sizes for "+kindName
	}
	if len(known) == 1 {
		return fmt.Sprintf("the only %s is %s", one, known[0])
	}
	return fmt.Sprintf("the %s are %s", all, And(known))
}

// entriesField is the block of a policy's schema with the entries that definitions ask for
// under a name, such as retries for retry.
func entriesField(k schema.Kind, name string) schema.Field {
	about, _ := kind.Lookup(strings.TrimPrefix(k.Name, policy.Prefix))
	for _, f := range about.Schema().EntryFields() {
		if f.EntryBlock() == name {
			block, _ := k.Field(f.EntriesBlock())
			return block
		}
	}
	return schema.Field{} // unreachable: the name is of such a field
}

// addPolicy is a hint with a policy to copy, which has one entry.
func addPolicy(policyKind, field, name string) string {
	file, says, text := "sizes", "What each size means", policy.Example(name)
	if field != size {
		file, says = field, "What each name for "+field+" means"
		k, _ := kind.Lookup(policyKind)
		block := entriesField(k.Schema(), field)
		if block.Name != field {
			file = block.Name
		}
		text = block.Name + ":\n  " + name + ": " + block.Item.Example
	}
	return "add a file such as rdk/" + file + ".yaml:\n  " +
		strings.ReplaceAll("kind: "+policyKind+"\nname: "+file+"\ndescription: "+says+"\n"+text, "\n", "\n  ")
}

// codes are the codes for what can be wrong with one sort of entry.
type codes struct{ unknown, incomplete, duplicate string }

func codesOf(field string) codes {
	if field == size {
		return codes{diag.CodeSizeUnknown, diag.CodeSizeIncomplete, diag.CodeSizeDuplicate}
	}
	return codes{diag.CodePolicyEntryUnknown, diag.CodePolicyEntryIncomplete, diag.CodePolicyEntryDuplicate}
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

// readEntries collects the entries of every policy, by its kind, the block that has
// them and their names, and checks each, whether or not a definition asks for it.
func readEntries(defs []parse.Definition, envs []naming.Environment) (map[string]map[string]map[string]entry, []diag.Diagnostic) {
	out := map[string]map[string]map[string]entry{}
	var ds []diag.Diagnostic
	for _, d := range defs {
		if !policy.Is(d.Kind) || d.Kind == policy.DataClassification { // that one is about no kind: internal/classification reads it
			continue
		}
		if out[d.Kind] == nil {
			out[d.Kind] = map[string]map[string]entry{}
		}
		k, _ := kind.Lookup(d.Kind)
		for _, block := range k.Schema().Fields {
			if block.Type != schema.MapType || block.Item.Type != schema.ObjectType {
				continue // name, description, the defaults, and what holds for the whole project
			}
			field := entryName(d.Kind, block.Name)
			if out[d.Kind][field] == nil {
				out[d.Kind][field] = map[string]entry{}
			}
			more := readBlock(d, block.Name, field, entryFields(d.Kind, field), out[d.Kind][field], envs)
			ds = append(ds, more...)
		}
	}
	return out, ds
}

// entryName is what definitions ask for with an entry of a policy's block: size for sizes,
// and retention for retention.
func entryName(policyKind, block string) string {
	if block == sizesBlock {
		return size
	}
	if about, ok := kind.Lookup(strings.TrimPrefix(policyKind, policy.Prefix)); ok {
		for _, f := range about.Schema().EntryFields() {
			if f.EntriesBlock() == block {
				return f.EntryBlock()
			}
		}
	}
	return block
}

// entryFields is the settings of an entry, as the kind that the policy is about has them.
// There are none for a size.
func entryFields(policyKind, field string) []schema.Field {
	k, ok := kind.Lookup(strings.TrimPrefix(policyKind, policy.Prefix))
	if !ok {
		return nil
	}
	for _, f := range k.Schema().EntryFields() {
		if f.EntryBlock() == field {
			return f.Entry
		}
	}
	return nil
}

// readBlock adds the entries of one block of one policy to those with the same use. The
// fields are the settings that an entry can have.
func readBlock(d parse.Definition, block, field string, fields []schema.Field, to map[string]entry, envs []naming.Environment) []diag.Diagnostic {
	var ds []diag.Diagnostic
	byName, _ := d.Attrs[block].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		at := block + "." + name
		if first, twice := to[name]; twice {
			ds = append(ds, diag.Diagnostic{
				Code: codesOf(field).duplicate, File: d.File, Field: at,
				Summary: fmt.Sprintf("the %s %q is also defined in %s", field, name, first.file),
				Hint:    "keep one of the two",
			})
			continue
		}
		e := entry{file: d.File, settings: map[string]byType{}}
		bySetting, _ := byName[name].(map[string]any)
		for _, setting := range slices.Sorted(maps.Keys(bySetting)) {
			values, _ := bySetting[setting].(map[string]any)
			ds = append(ds, checkKeys(d.File, at+"."+setting, values, envs)...)
			if !slices.ContainsFunc(fields, func(f schema.Field) bool { return f.Name == setting && f.When != nil }) {
				ds = append(ds, checkComplete(codesOf(field).incomplete, d.File, at+"."+setting, values, envs)...)
			}
			e.settings[setting] = byType{}
			for key, v := range values {
				e.settings[setting][key] = Value{Value: v, Source: Source{File: d.File, Key: key, Field: field, Entry: name}}
			}
		}
		ds = append(ds, checkWhen(d.File, at, fields, e, bySetting, envs)...)
		to[name] = e
	}
	return ds
}

// checkWhen checks the settings of an entry that count only beside a value of another
// (schema.Field.When): that they have a value wherever they count, and that they count
// somewhere if they are given.
func checkWhen(file, at string, fields []schema.Field, e entry, given map[string]any, envs []naming.Environment) []diag.Diagnostic {
	in := envs
	if len(envs) == 0 {
		for _, typ := range Types {
			in = append(in, naming.Environment{Type: typ})
		}
	}
	var ds []diag.Diagnostic
	for _, f := range fields {
		if f.When == nil {
			continue
		}
		other, says := e.settings[f.When.Setting]
		var counts []naming.Environment
		known := true
		for _, env := range in {
			is := fieldIn(fields, f.When.Setting).RdkDefault
			if says {
				v, _ := other.in(env.Type)
				is = v.Value
			}
			known = known && is != nil // else there is an error for the other one already
			if is != nil && f.When.Counts(is) {
				counts = append(counts, env)
			}
		}
		values, set := given[f.Name].(map[string]any)
		field := at + "." + f.Name
		if len(counts) == 0 {
			if set && known {
				ds = append(ds, diag.Diagnostic{
					Code: diag.CodePolicyEntryUnused, File: file, Field: field,
					Summary: fmt.Sprintf("%q does nothing: it is only for where %s, and that is in no environment", field, f.When),
					Hint:    fmt.Sprintf("remove it, or set %s to %s", f.When.Setting, strings.Join(valuesOf(fields, *f.When), " or ")),
				})
			}
			continue
		}
		if !set && !f.Required {
			continue
		}
		if len(envs) == 0 {
			counts = nil
		}
		for _, d := range checkComplete(diag.CodePolicyEntryIncomplete, file, field, values, counts) {
			d.Summary += fmt.Sprintf(". It needs one where %s", f.When)
			ds = append(ds, d)
		}
	}
	return ds
}

// valuesOf is the values of the other setting with which one counts.
func valuesOf(fields []schema.Field, w schema.When) []string {
	return slices.DeleteFunc(slices.Clone(fieldIn(fields, w.Setting).Choices), func(c string) bool { return !w.Counts(c) })
}

// checkDefaults checks that a policy has each entry that a default names.
func (r rules) checkDefaults(defs []parse.Definition) []diag.Diagnostic {
	var ds []diag.Diagnostic
	for _, d := range defs {
		if !policy.Is(d.Kind) {
			continue
		}
		bySetting, _ := d.Attrs["defaults"].(map[string]any)
		for _, setting := range slices.Sorted(maps.Keys(bySetting)) {
			byName, isEntry := r.entries[d.Kind][setting]
			if !isEntry {
				continue
			}
			values, _ := bySetting[setting].(map[string]any)
			for _, key := range slices.Sorted(maps.Keys(values)) {
				name, _ := values[key].(string)
				if _, ok := byName[name]; ok {
					continue
				}
				field := "defaults." + setting + "." + key
				about := strings.TrimPrefix(d.Kind, policy.Prefix)
				under := setting
				if k, _ := kind.Lookup(d.Kind); setting != size {
					under = entriesField(k.Schema(), setting).Name
				}
				hint := "define it under " + under + ", in this policy or in another"
				if len(byName) > 0 {
					hint = theKnown(about, setting, slices.Sorted(maps.Keys(byName))) + ". Or " + hint
				}
				ds = append(ds, diag.Diagnostic{
					Code: diag.CodePolicyEntryUnknown, File: d.File, Field: field,
					Summary: fmt.Sprintf("%q is %q, which no policy defines for %s", field, name, about),
					Hint:    hint,
				})
			}
		}
	}
	return ds
}

// readDefaults collects the defaults of every policy, by its kind and the setting. Several
// policies can each say something of one setting, but not for the same key. What policy.Alarms
// says of every alarm is here too, though it has no block of defaults.
func readDefaults(defs []parse.Definition, envs []naming.Environment) (map[string]map[string]byType, []diag.Diagnostic) {
	out := map[string]map[string]byType{}
	var ds []diag.Diagnostic
	for _, d := range defs {
		if !policy.Is(d.Kind) {
			continue
		}
		bySetting, _ := d.Attrs["defaults"].(map[string]any)
		in := "defaults."
		if d.Kind == policy.Alarms {
			send := policy.SendField().Name
			bySetting, in = map[string]any{send: d.Attrs[send]}, ""
		}
		for _, setting := range slices.Sorted(maps.Keys(bySetting)) {
			values, _ := bySetting[setting].(map[string]any)
			field := in + setting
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

// checkComplete checks that one setting of an entry has a value for every environment. An
// entry with none is an error, and does not fall to the kind's default: a "large" function
// with the smallest memory would be wrong with nothing to show it. A default that has
// none does fall through, as there nobody asked for anything.
func checkComplete(code, file, field string, values map[string]any, envs []naming.Environment) []diag.Diagnostic {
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
			Code: code, File: file, Field: field,
			Summary: fmt.Sprintf("%q has no value for the type %s, which %s", field, typ, whichHave(missing[typ])),
			Hint:    fmt.Sprintf("add %s, or add %s for every type that is not listed", typ, policy.Default),
		})
	}
	if len(values) == 0 && len(envs) == 0 {
		ds = append(ds, diag.Diagnostic{
			Code: code, File: file, Field: field,
			Summary: fmt.Sprintf("%q has no value", field),
			Hint:    fmt.Sprintf("add %s, or the types of environment: %s", policy.Default, strings.Join(Types, ", ")),
		})
	}
	return ds
}
