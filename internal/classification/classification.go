// Package classification decides what the project's data classifications come to (DD-78): which
// classification each definition has, what is wrong, and how serious the project says that is. The
// policies are of the kind policy/data-classification.
package classification

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// Class is one of the project's classifications.
type Class struct {
	Name        string
	Description string
	File        string // the policy that has it
	// Shared says which shared policy that is (DD-79). It is empty for the project's own.
	Shared settings.Shared
	// CanBecome is what it names itself. Upgrades follow on from those: see Table.canBecome.
	CanBecome   []string
	MayBePublic bool
	// Regions is where its data may be.
	Regions Regions
	// Encryption is the least encryption at rest, and MinimumTLS the oldest version of TLS. Each is empty if it asks
	// for none.
	Encryption, MinimumTLS string
	// MaximumLogDays is the longest that logs are kept, or 0 for any time.
	MaximumLogDays int
	// MaximumTraceDays is the longest that traces are kept, or 0 for any time.
	MaximumTraceDays int
}

// LogDays is the longest that logs are kept, in words.
func (c Class) LogDays() string { return days(c.MaximumLogDays) }

// TraceDays is the same for traces.
func (c Class) TraceDays() string { return days(c.MaximumTraceDays) }

// NoTraces reports whether AWS keeps traces for longer than the classification allows, so that there can be none.
func (c Class) NoTraces() bool {
	return c.MaximumTraceDays > 0 && c.MaximumTraceDays < schema.TraceRetentionDays
}

// Resource is a definition whose kind handles data.
type Resource struct {
	Name, Kind, File string
	// Class is the name of its classification, or empty.
	Class string
	// Level is the one that holds for it, if it has no classification. Without a file it is rdk's own.
	Level Level
}

// Table is the answer for a project.
type Table struct {
	levelSet
	classes   map[string]Class
	resources []Resource // sorted by name
	// stated is, for what has no classification, those of the data that connections and calls say it gets or gives.
	stated map[string][]string
	// logs and traces are, by definition, the classification that it says its log and its traces have (DD-90).
	logs, traces map[string]string
}

// Any reports whether the project has classifications. If not, rdk does nothing about them.
func (t Table) Any() bool { return len(t.classes) > 0 }

// Classes is the project's classifications, sorted by name.
func (t Table) Classes() []Class {
	var out []Class
	for _, name := range slices.Sorted(maps.Keys(t.classes)) {
		out = append(out, t.classes[name])
	}
	return out
}

// Resources is every definition whose kind handles data, sorted by name.
func (t Table) Resources() []Resource { return t.resources }

// Of is the classification of a definition, or policy.Unclassified for one that has none or handles no
// data. It is what its tag says.
func (t Table) Of(name string) string {
	for _, r := range t.resources {
		if r.Name == name && r.Class != "" {
			return r.Class
		}
	}
	return policy.Unclassified
}

// LogsOf is the classification of what a definition logs: what its $logs say, or its own. It is what its log's tag says.
func (t Table) LogsOf(name string) string { return cmp.Or(t.logs[name], t.Of(name)) }

// TracesOf is the same of its traces.
func (t Table) TracesOf(name string) string { return cmp.Or(t.traces[name], t.Of(name)) }

// classesOf is the classifications whose rules hold for a definition: its own, or without one, those of the data that
// its connections say it handles.
func (t Table) classesOf(r Resource) []Class {
	names := []string{r.Class}
	if r.Class == "" {
		names = t.stated[r.Name]
	}
	var out []Class
	for _, name := range names {
		if c, known := t.classes[name]; known {
			out = append(out, c)
		}
	}
	return out
}

// Resolve decides it for the definitions, and returns all that is wrong: mistakes in the classifications
// themselves, which are always errors, and findings, at the level that the project gives them. The shared
// policies that a definition brings (parse.Definition.Shared) count too.
func Resolve(defs []parse.Definition) (Table, []diag.Diagnostic) {
	t := Table{levelSet: levelSet{of: dataPolicies}, classes: map[string]Class{}}
	sources := sourcesIn(defs)
	var policies []parse.Definition // the shared ones first, so that a name of the project's own is the one to change
	for _, d := range sources {
		policies = append(policies, d.Shared...)
	}
	ds := t.readClasses(append(policies, defs...))
	for _, d := range defs {
		k, ok := kind.Lookup(d.Kind)
		if !ok || k.Schema().Data != schema.HandlesData {
			continue
		}
		class, _ := d.Attrs[schema.DataClassification].(string)
		if _, known := t.classes[class]; class != "" && !known {
			ds = append(ds, t.unknown(d.File, schema.Place{Field: schema.DataClassification}, class))
		}
		t.resources = append(t.resources, Resource{Name: d.Name, Kind: d.Kind, File: d.File, Class: class})
	}
	t.stated, t.logs, t.traces = map[string][]string{}, map[string]string{}, map[string]string{}
	for _, s := range Statements(defs) {
		switch _, known := t.classes[s.Class]; {
		case known && s.Record == schema.LogsName:
			t.logs[s.Definition] = s.Class
		case known && s.Record == schema.TracesName:
			t.traces[s.Definition] = s.Class
		}
		for _, end := range []string{s.Definition, s.To} {
			if !s.Result && s.Record == "" && !slices.Contains(t.stated[end], s.Class) {
				t.stated[end] = append(t.stated[end], s.Class)
			}
		}
	}
	for _, classes := range t.stated {
		slices.Sort(classes)
	}
	slices.SortFunc(t.resources, func(a, b Resource) int { return strings.Compare(a.Name, b.Name) })
	ds = append(ds, t.read(defs, sources, t.Any(), func(l Level) (problem, hint string) { return t.unused(l, defs) })...)
	if !t.Any() {
		return t, ds
	}
	for i, r := range t.resources {
		if r.Class != "" {
			continue
		}
		level := t.levelOf(policy.NotClassified, r.Name, r.Kind)
		t.resources[i].Level = level
		ds = append(ds, finding(level.Level, diag.Diagnostic{
			Code: diag.CodeNotClassified, File: r.File, Field: schema.DataClassification,
			Summary: fmt.Sprintf("%q (kind %q) handles data, and has no %s", r.Name, r.Kind, schema.DataClassification),
			Hint: fmt.Sprintf("add one: %s. If it is right without, add an exception with a reason to a %s, under %s",
				t.theKnown(), policy.DataClassification, policy.ExceptionsField),
		})...)
	}
	return t, ds
}

// Mistakes is what Resolve found but for the findings: what is wrong with the classifications themselves.
func Mistakes(ds []diag.Diagnostic) []diag.Diagnostic {
	return slices.DeleteFunc(slices.Clone(ds), func(d diag.Diagnostic) bool { return diag.HasLevel(d.Code) })
}

// theKnown is the project's classifications, for a hint.
func (t Table) theKnown() string {
	names := slices.Sorted(maps.Keys(t.classes))
	if len(names) == 1 {
		return "the only classification is " + names[0]
	}
	return "the classifications are " + strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

func (t Table) unknown(file string, at schema.Place, class string) diag.Diagnostic {
	out := diag.Diagnostic{Code: diag.CodePolicyEntryUnknown, File: file, At: at.Line, Field: at.Field}
	if !t.Any() {
		out.Summary = fmt.Sprintf("%q is %q, and the project has no data classifications", at.Field, class)
		out.Hint = "remove it, or say what the classifications are, in a file such as our-data.yaml beside this one:\n" +
			"kind: " + policy.DataClassification + "\nname: our-data\ndescription: The data that this project handles\n" + policy.ClassificationExample
		return out
	}
	out.Summary = fmt.Sprintf("%q is %q, which no %s defines", at.Field, class, policy.DataClassification)
	if near, ok := parse.Nearest(class, slices.Sorted(maps.Keys(t.classes))); ok {
		out.Summary += fmt.Sprintf("; did you mean %q?", near)
	}
	out.Hint = t.theKnown()
	return out
}

// readClasses collects the classifications of every policy.
func (t Table) readClasses(defs []parse.Definition) []diag.Diagnostic {
	var ds []diag.Diagnostic
	first := map[string]parse.Definition{}
	for _, d := range defs {
		if d.Kind != policy.DataClassification {
			continue
		}
		classes, _ := d.Attrs[policy.ClassificationsField].(map[string]any)
		for _, name := range slices.Sorted(maps.Keys(classes)) {
			if other, twice := first[name]; twice {
				ds = append(ds, settings.Twice(diag.CodePolicyEntryDuplicate, fmt.Sprintf("the classification %q", name), policy.ClassificationsField+"."+name, d, other))
				continue
			}
			first[name] = d
			class, _ := classes[name].(map[string]any)
			c := Class{Name: name, File: d.File, Shared: settings.SharedOf(d)}
			c.Description, _ = class["description"].(string)
			c.CanBecome, _ = class[policy.CanBecomeField].([]string)
			c.MayBePublic, _ = class[policy.MayBePublicField].(bool)
			c.Regions = regionsOf(class[policy.RegionsField])
			c.Encryption, _ = class[policy.EncryptionField].(string)
			c.MinimumTLS, _ = class[policy.MinimumTLSField].(string)
			c.MaximumLogDays, _ = class[policy.MaximumLogsField].(int)
			c.MaximumTraceDays, _ = class[policy.MaximumTracesField].(int)
			t.classes[name] = c
		}
	}
	return append(ds, t.checkUpgrades(first)...)
}

// dataPolicies is those of the kind policy/data-classification.
var dataPolicies = policies{kind: policy.DataClassification, findings: policy.Findings, nothing: noData}

// CheckShared checks the classifications and levels of one source by themselves, as nobody knows what a
// project that takes it has.
func CheckShared(policies []parse.Definition) []diag.Diagnostic {
	_, ds := dataPolicies.levelsIn(policies)
	return append(Table{classes: map[string]Class{}}.readClasses(policies), ds...)
}

// noData is why there is nothing to find for a kind, and what to do. It is empty for one that handles data.
func noData(name string) (problem, hint string) {
	var handle []string
	for _, k := range kind.All() {
		if k.Schema().Data == schema.HandlesData {
			handle = append(handle, k.Name())
		}
	}
	if slices.Contains(handle, name) {
		return "", ""
	}
	hint = "the kinds that handle data are " + strings.Join(handle, ", ")
	if _, known := kind.Lookup(name); known {
		return fmt.Sprintf("the kind %q handles no data", name), hint
	}
	problem = fmt.Sprintf("there is no kind %q", name)
	if near, ok := parse.Nearest(name, handle); ok {
		problem += fmt.Sprintf("; did you mean %q?", near)
	}
	return problem, hint
}

// unused is why a level of the project's own does nothing, and what to do. It is empty for one that does
// something. Without anything that handles data there is nothing to say: the repository of a source can have only levels.
func (t Table) unused(l Level, defs []parse.Definition) (problem, hint string) {
	const remove = "remove it, or correct the name"
	if !t.Any() && len(t.resources) > 0 {
		return "the project has no data classifications", "add " + policy.ClassificationsField + " to a " + policy.DataClassification + ", or remove this"
	}
	if l.Resource == "" {
		return "", ""
	}
	var names []string
	for _, r := range t.resources {
		names = append(names, r.Name)
		if r.Name != l.Resource {
			continue
		}
		if r.Class != "" && l.Finding.Name == policy.NotClassified { // Handling looks at the others
			return fmt.Sprintf("%q has the classification %s", r.Name, r.Class), "remove the exception"
		}
		return "", ""
	}
	for _, d := range defs {
		if d.Kind != "config" && d.Name == l.Resource { // the name of the config is the project's
			return fmt.Sprintf("%q is of the kind %q, which handles no data", d.Name, d.Kind), remove
		}
	}
	problem = fmt.Sprintf("there is no resource %q", l.Resource)
	if near, ok := parse.Nearest(l.Resource, names); ok {
		problem += fmt.Sprintf("; did you mean %q?", near)
	}
	return problem, remove
}
