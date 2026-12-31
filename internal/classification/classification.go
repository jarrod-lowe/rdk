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
)

// Class is one of the project's classifications.
type Class struct {
	Name        string
	Description string
	File        string // the policy that has it
}

// Resource is a definition whose kind handles data.
type Resource struct {
	Name, Kind, File string
	// Class is the name of its classification, or empty.
	Class string
	// Level is what a policy says of it, if it has no classification.
	Level string
}

// Level is one level that a policy sets.
type Level struct {
	Finding policy.Finding
	Level   string
	File    string
	Field   string
	// Kind or Resource is what it is for. With neither it is for the whole project.
	Kind, Resource string
	Reason         string // only of one for a resource
}

// Loosened reports whether it makes less of the finding than rdk does by itself.
func (l Level) Loosened() bool { return severity(l.Level) < severity(l.Finding.Default) }

func severity(level string) int {
	return slices.Index([]string{policy.LevelIgnore, policy.LevelWarning, policy.LevelError}, level)
}

// Table is the answer for a project.
type Table struct {
	classes   map[string]Class
	resources []Resource // sorted by name
	levels    []Level    // for the project, then for kinds, then for resources, each sorted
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

// Levels is every level that a policy sets: for the project, for kinds, and then for resources.
func (t Table) Levels() []Level { return t.levels }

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

// levelOf is the level of a finding for one definition: the narrowest that a policy sets, or rdk's own.
func (t Table) levelOf(finding, name, kindName string) string {
	level := ""
	for _, f := range policy.Findings {
		if f.Name == finding {
			level = f.Default
		}
	}
	for _, l := range t.levels { // from the widest to the narrowest
		if l.Finding.Name == finding && (l.Kind == "" || l.Kind == kindName) && (l.Resource == "" || l.Resource == name) {
			level = l.Level
		}
	}
	return level
}

// Resolve decides it for the definitions, and returns all that is wrong: mistakes in the classifications
// themselves, which are always errors, and findings, at the level that the project gives them.
func Resolve(defs []parse.Definition) (Table, []diag.Diagnostic) {
	t := Table{classes: map[string]Class{}}
	ds := t.readClasses(defs)
	for _, d := range defs {
		k, ok := kind.Lookup(d.Kind)
		if !ok || k.Schema().Data != schema.HandlesData {
			continue
		}
		class, _ := d.Attrs[schema.DataClassification].(string)
		if _, known := t.classes[class]; class != "" && !known {
			ds = append(ds, t.unknown(d, class))
		}
		t.resources = append(t.resources, Resource{Name: d.Name, Kind: d.Kind, File: d.File, Class: class})
	}
	slices.SortFunc(t.resources, func(a, b Resource) int { return strings.Compare(a.Name, b.Name) })
	ds = append(ds, t.readLevels(defs)...)
	if !t.Any() {
		return t, ds
	}
	for i, r := range t.resources {
		if r.Class != "" {
			continue
		}
		level := t.levelOf(policy.NotClassified, r.Name, r.Kind)
		t.resources[i].Level = level
		ds = append(ds, finding(level, diag.Diagnostic{
			Code: diag.CodeNotClassified, File: r.File, Field: schema.DataClassification,
			Summary: fmt.Sprintf("%q (kind %q) handles data, and has no %s", r.Name, r.Kind, schema.DataClassification),
			Hint: fmt.Sprintf("add one: %s. If it is right without, add an exception with a reason to a %s, under %s",
				t.theKnown(), policy.DataClassification, policy.ExceptionsField),
		})...)
	}
	return t, ds
}

// finding is d at a level, or nothing if that is ignore.
func finding(level string, d diag.Diagnostic) []diag.Diagnostic {
	switch level {
	case policy.LevelIgnore:
		return nil
	case policy.LevelWarning:
		d.Level = diag.LevelWarning
	}
	return []diag.Diagnostic{d}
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

func (t Table) unknown(d parse.Definition, class string) diag.Diagnostic {
	out := diag.Diagnostic{Code: diag.CodePolicyEntryUnknown, File: d.File, Field: schema.DataClassification}
	if !t.Any() {
		out.Summary = fmt.Sprintf("%q is %q, and the project has no data classifications", schema.DataClassification, class)
		out.Hint = "remove it, or say what the classifications are, in a file such as our-data.yaml beside this one:\n" +
			"kind: " + policy.DataClassification + "\nname: our-data\ndescription: The data that this project handles\n" + policy.ClassificationExample
		return out
	}
	out.Summary = fmt.Sprintf("%q is %q, which no %s defines", schema.DataClassification, class, policy.DataClassification)
	if near, ok := parse.Nearest(class, slices.Sorted(maps.Keys(t.classes))); ok {
		out.Summary += fmt.Sprintf("; did you mean %q?", near)
	}
	out.Hint = t.theKnown()
	return out
}

// readClasses collects the classifications of every policy.
func (t Table) readClasses(defs []parse.Definition) []diag.Diagnostic {
	var ds []diag.Diagnostic
	for _, d := range defs {
		if d.Kind != policy.DataClassification {
			continue
		}
		classes, _ := d.Attrs[policy.ClassificationsField].(map[string]any)
		for _, name := range slices.Sorted(maps.Keys(classes)) {
			if first, twice := t.classes[name]; twice {
				ds = append(ds, diag.Diagnostic{
					Code: diag.CodePolicyEntryDuplicate, File: d.File, Field: policy.ClassificationsField + "." + name,
					Summary: fmt.Sprintf("the classification %q is also defined in %s", name, first.File),
					Hint:    "keep one of the two",
				})
				continue
			}
			class, _ := classes[name].(map[string]any)
			description, _ := class["description"].(string)
			t.classes[name] = Class{Name: name, Description: description, File: d.File}
		}
	}
	return ds
}

// readLevels collects the levels of every policy, and refuses one that is set twice or does nothing.
func (t *Table) readLevels(defs []parse.Definition) []diag.Diagnostic {
	var ds []diag.Diagnostic
	type scope struct{ kind, resource, finding string }
	first := map[scope]Level{}
	add := func(l Level) {
		at := scope{l.Kind, l.Resource, l.Finding.Name}
		if prev, twice := first[at]; twice {
			summary := fmt.Sprintf("%q is also set in %s", l.Field, prev.File)
			if l.Resource != "" {
				summary = fmt.Sprintf("%q is a second exception for %q and %s: the first is %q in %s", l.Field, l.Resource, l.Finding.Name, prev.Field, prev.File)
			}
			ds = append(ds, diag.Diagnostic{Code: diag.CodeFindingLevelDuplicate, File: l.File, Field: l.Field, Summary: summary, Hint: "keep one of the two"})
			return
		}
		first[at] = l
		if problem, hint := t.unused(l, defs); problem != "" {
			ds = append(ds, diag.Diagnostic{Code: diag.CodeFindingLevelUnused, File: l.File, Field: l.Field,
				Summary: fmt.Sprintf("%q does nothing: %s", l.Field, problem), Hint: hint})
			return
		}
		t.levels = append(t.levels, l)
	}
	for _, d := range defs {
		if d.Kind != policy.DataClassification {
			continue
		}
		each := func(field string, levels any, about string) {
			set, _ := levels.(map[string]any)
			for _, f := range policy.Findings {
				if level, ok := set[f.Name].(string); ok {
					add(Level{Finding: f, Level: level, File: d.File, Field: field + "." + f.Name, Kind: about})
				}
			}
		}
		each(policy.FindingsField, d.Attrs[policy.FindingsField], "")
		byKind, _ := d.Attrs[policy.FindingsByKindField].(map[string]any)
		for _, name := range slices.Sorted(maps.Keys(byKind)) {
			each(policy.FindingsByKindField+"."+name, byKind[name], name)
		}
		exceptions, _ := d.Attrs[policy.ExceptionsField].([]map[string]any)
		for i, e := range exceptions {
			text := func(field string) string { s, _ := e[field].(string); return s }
			for _, f := range policy.Findings {
				if f.Name == text(policy.ExceptionFinding) {
					add(Level{Finding: f, Level: text(policy.ExceptionLevel), File: d.File, Field: fmt.Sprintf("%s[%d]", policy.ExceptionsField, i),
						Resource: text(policy.ExceptionResource), Reason: text(policy.ExceptionReason)})
				}
			}
		}
	}
	width := func(l Level) int {
		switch {
		case l.Resource != "":
			return 2
		case l.Kind != "":
			return 1
		}
		return 0
	}
	slices.SortStableFunc(t.levels, func(a, b Level) int {
		return cmp.Or(cmp.Compare(width(a), width(b)), strings.Compare(a.Kind+a.Resource, b.Kind+b.Resource))
	})
	return ds
}

// unused is why a level does nothing, and what to do. It is empty for one that does something.
func (t Table) unused(l Level, defs []parse.Definition) (problem, hint string) {
	const remove = "remove it, or correct the name"
	if !t.Any() {
		return "the project has no data classifications", "add " + policy.ClassificationsField + " to a " + policy.DataClassification + ", or remove this"
	}
	switch {
	case l.Kind != "":
		var handle []string
		for _, k := range kind.All() {
			if k.Schema().Data == schema.HandlesData {
				handle = append(handle, k.Name())
			}
		}
		if slices.Contains(handle, l.Kind) {
			return "", ""
		}
		hint = "the kinds that handle data are " + strings.Join(handle, ", ")
		if _, known := kind.Lookup(l.Kind); known {
			return fmt.Sprintf("the kind %q handles no data", l.Kind), hint
		}
		problem = fmt.Sprintf("there is no kind %q", l.Kind)
		if near, ok := parse.Nearest(l.Kind, handle); ok {
			problem += fmt.Sprintf("; did you mean %q?", near)
		}
		return problem, hint
	case l.Resource != "":
		var names []string
		for _, r := range t.resources {
			names = append(names, r.Name)
			if r.Name != l.Resource {
				continue
			}
			if r.Class != "" { // not_classified is the only finding so far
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
	return "", ""
}
