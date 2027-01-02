package classification

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// The levels of findings are the same for each kind of policy that has some: for the project, for a kind and for one resource,
// in the project's own policies and in shared ones.

// policies is one kind of policy that has findings.
type policies struct {
	kind     string
	findings []policy.Finding
	// nothing is why there is never anything to find for a kind of definition, and what to do. It is empty for the others.
	nothing func(kindName string) (problem, hint string)
}

// levelSet is what the policies of one kind come to.
type levelSet struct {
	of       policies
	held     []Level // those that hold: for the project, then for kinds, then for resources, each sorted
	replaced []Replaced
}

// sourcesIn is the definitions that bring shared policies, sorted by name.
func sourcesIn(defs []parse.Definition) []parse.Definition {
	out := slices.Clone(defs)
	slices.SortStableFunc(out, func(a, b parse.Definition) int { return strings.Compare(a.Name, b.Name) })
	return slices.DeleteFunc(out, func(d parse.Definition) bool { return len(d.Shared) == 0 })
}

// Level is one level that a policy sets.
type Level struct {
	Finding policy.Finding
	Level   string
	File    string
	Field   string
	Shared  settings.Shared // as in a Class
	// Kind or Resource is what it is for. With neither it is for the whole project.
	Kind, Resource string
	Reason         string // only of one for a resource
	// Accepted is the Regions that an exception for outside_regions is for. With none it is for every Region.
	Accepted Regions
}

// Loosened reports whether it makes less of the finding than rdk does by itself.
func (l Level) Loosened() bool { return severity(l.Level) < severity(l.Finding.Default) }

// Replaced is a level of a shared policy that does not hold, as the project's own sets another one for the
// same finding and the same scope: the project, or a kind.
type Replaced struct{ Shared, Own Level }

func severity(level string) int {
	return slices.Index([]string{policy.LevelIgnore, policy.LevelWarning, policy.LevelError}, level)
}

// Levels is every level that holds, the project's own and shared ones: for the project, for kinds, and
// then for resources.
func (t levelSet) Levels() []Level { return t.held }

// Replaced is every shared level that the project's own policies replace, in the same order. One that
// says the same counts as followed, and is not here.
func (t levelSet) Replaced() []Replaced { return t.replaced }

// levelOf is the level of a finding for one definition: the one with the narrowest scope, whoever set it,
// or rdk's own.
func (t levelSet) levelOf(finding, name, kindName string) Level {
	var level Level
	for _, f := range t.of.findings {
		if f.Name == finding {
			level = Level{Finding: f, Level: f.Default}
		}
	}
	for _, l := range t.held { // from the widest to the narrowest
		if l.Finding.Name == finding && (l.Kind == "" || l.Kind == kindName) && (l.Resource == "" || l.Resource == name) {
			level = l
		}
	}
	return level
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

// scope is what a level is for.
type scope struct{ kind, resource, finding string }

func (l Level) scope() scope { return scope{l.Kind, l.Resource, l.Finding.Name} }

// read decides which levels hold: the project's own, and those of each source for what the project's
// own say nothing of. defs is what the project has, and sources those of them that bring shared policies.
func (t *levelSet) read(defs, sources []parse.Definition, used bool, unused func(Level) (problem, hint string)) []diag.Diagnostic {
	levels, ds := t.of.levelsIn(defs)
	own := map[scope]Level{}
	for _, l := range levels {
		own[l.scope()] = l
		if problem, hint := unused(l); problem != "" {
			ds = append(ds, unusedLevel(l, problem, hint))
			continue
		}
		t.held = append(t.held, l)
	}
	var asked []scope // in the order of the sources, so that the messages are too
	shared := map[scope][]Level{}
	for _, d := range sources {
		levels, more := t.of.levelsIn(d.Shared)
		ds = append(ds, more...)
		if !used {
			continue // they do nothing, but the project did not write them
		}
		for _, l := range levels {
			at := l.scope()
			if mine, has := own[at]; !has {
				if shared[at] == nil {
					asked = append(asked, at)
				}
				shared[at] = append(shared[at], l)
			} else if mine.Level != l.Level {
				t.replaced = append(t.replaced, Replaced{Shared: l, Own: mine})
			}
		}
	}
	for _, at := range asked {
		each := shared[at]
		if len(each) > 1 { // there is no saying which of them should hold
			var said []string
			for _, l := range each {
				said = append(said, l.Shared.Says("", l.File))
			}
			ds = append(ds, diag.Diagnostic{Code: diag.CodeFindingLevelDuplicate, File: each[1].File, Field: each[1].Field,
				Summary: fmt.Sprintf("%q is set by more than one source: %s", each[1].Field, settings.And(said)),
				Hint:    "set it in a policy of this repository's own, or take only one of the sources"})
			continue
		}
		t.held = append(t.held, each...)
	}
	slices.SortFunc(t.held, byWidth)
	slices.SortStableFunc(t.replaced, func(a, b Replaced) int { return byWidth(a.Shared, b.Shared) })
	return ds
}

// width is larger for a narrower scope.
func (l Level) width() int {
	switch {
	case l.Resource != "":
		return 2
	case l.Kind != "":
		return 1
	}
	return 0
}

// byWidth sorts from the widest to the narrowest. No two levels that hold have the same scope.
func byWidth(a, b Level) int {
	return cmp.Or(cmp.Compare(a.width(), b.width()), strings.Compare(a.Kind+a.Resource, b.Kind+b.Resource), strings.Compare(a.Finding.Name, b.Finding.Name))
}

// levelsIn collects the levels of the project's own policies, or of those of one source. It refuses one that
// is set twice, one for a kind that has nothing to find, and an exception in a source.
func (p policies) levelsIn(defs []parse.Definition) ([]Level, []diag.Diagnostic) {
	var out []Level
	var ds []diag.Diagnostic
	first := map[scope]Level{}
	add := func(l Level) {
		if prev, twice := first[l.scope()]; twice {
			summary := fmt.Sprintf("%q is also set in %s", l.Field, prev.File)
			if l.Resource != "" {
				summary = fmt.Sprintf("%q is a second exception for %q and %s: the first is %q in %s", l.Field, l.Resource, l.Finding.Name, prev.Field, prev.File)
			}
			ds = append(ds, diag.Diagnostic{Code: diag.CodeFindingLevelDuplicate, File: l.File, Field: l.Field, Summary: summary, Hint: "keep one of the two"})
			return
		}
		first[l.scope()] = l
		if problem, hint := p.nothing(l.Kind); l.Kind != "" && problem != "" {
			ds = append(ds, unusedLevel(l, problem, hint))
			return
		}
		out = append(out, l)
	}
	for _, d := range defs {
		if d.Kind != p.kind {
			continue
		}
		each := func(field string, levels any, about string) {
			set, _ := levels.(map[string]any)
			for _, f := range p.findings {
				if level, ok := set[f.Name].(string); ok {
					add(Level{Finding: f, Level: level, File: d.File, Shared: settings.SharedOf(d), Field: field + "." + f.Name, Kind: about})
				}
			}
		}
		each(policy.FindingsField, d.Attrs[policy.FindingsField], "")
		byKind, _ := d.Attrs[policy.FindingsByKindField].(map[string]any)
		for _, name := range slices.Sorted(maps.Keys(byKind)) {
			each(policy.FindingsByKindField+"."+name, byKind[name], name)
		}
		exceptions, _ := d.Attrs[policy.ExceptionsField].([]map[string]any)
		if len(exceptions) > 0 && d.From != (parse.Source{}) {
			ds = append(ds, diag.Diagnostic{Code: diag.CodeFetchedUnusable, File: d.File, Field: policy.ExceptionsField,
				Summary: "a shared policy cannot have " + policy.ExceptionsField + ", as each names a resource of one project",
				Hint:    "the project with the resource can have it, in a " + p.kind + " of its own. For every project, use " + policy.FindingsField + " or " + policy.FindingsByKindField})
			continue
		}
		for i, e := range exceptions {
			text := func(field string) string { s, _ := e[field].(string); return s }
			for _, f := range p.findings {
				if f.Name == text(policy.ExceptionFinding) {
					add(Level{Finding: f, Level: text(policy.ExceptionLevel), File: d.File, Field: fmt.Sprintf("%s[%d]", policy.ExceptionsField, i),
						Resource: text(policy.ExceptionResource), Reason: text(policy.ExceptionReason), Accepted: regionsOf(e[policy.ExceptionRegions])})
				}
			}
		}
	}
	return out, ds
}

func unusedLevel(l Level, problem, hint string) diag.Diagnostic {
	return diag.Diagnostic{Code: diag.CodeFindingLevelUnused, File: l.File, Field: l.Field,
		Summary: fmt.Sprintf("%q does nothing: %s", l.Field, problem), Hint: hint}
}
