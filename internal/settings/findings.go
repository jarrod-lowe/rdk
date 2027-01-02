package settings

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// about is one finding of a kind (schema.Kind.Findings).
type about struct{ kind, finding string }

// level is what one policy says of one.
type level struct {
	is   string
	file string
	from Shared
}

// readLevels collects the levels that some policies set for the findings of a kind. Two that set the same one are an
// error, as there is no saying which should hold.
func readLevels(policies []parse.Definition) (map[about]level, []diag.Diagnostic) {
	out := map[about]level{}
	var ds []diag.Diagnostic
	for _, d := range policies {
		name := strings.TrimPrefix(d.Kind, policy.Prefix)
		k, ok := kind.Lookup(name)
		if !ok || !policy.Is(d.Kind) {
			continue
		}
		set, _ := d.Attrs[policy.FindingsField].(map[string]any)
		for _, f := range k.Schema().Findings {
			is, given := set[f.Name].(string)
			if !given {
				continue
			}
			at := about{name, f.Name}
			if first, twice := out[at]; twice {
				ds = append(ds, diag.Diagnostic{Code: diag.CodeFindingLevelDuplicate, File: d.File, Field: policy.FindingsField + "." + f.Name,
					Summary: fmt.Sprintf("%q is also set in %s", policy.FindingsField+"."+f.Name, first.file), Hint: "keep one of the two"})
				continue
			}
			out[at] = level{is, d.File, SharedOf(d)}
		}
	}
	return out, ds
}

// levelsOf is the levels that hold: the project's own, and those of its sources for what its own say nothing of.
func levelsOf(defs, sources []parse.Definition) (map[about]level, []diag.Diagnostic) {
	out, ds := readLevels(defs)
	shared := map[about][]level{}
	for _, d := range sources {
		theirs, more := readLevels(d.Shared)
		ds = append(ds, more...)
		for at, l := range theirs {
			if _, own := out[at]; !own {
				shared[at] = append(shared[at], l)
			}
		}
	}
	for _, at := range slices.SortedFunc(maps.Keys(shared), func(a, b about) int { return strings.Compare(a.kind+"/"+a.finding, b.kind+"/"+b.finding) }) {
		each := shared[at]
		out[at] = each[0]
		if len(each) == 1 {
			continue
		}
		var said []string
		for _, l := range each {
			said = append(said, l.from.Says("", l.file))
		}
		field := policy.FindingsField + "." + at.finding
		ds = append(ds, diag.Diagnostic{Code: diag.CodeFindingLevelDuplicate, File: each[1].file, Field: field,
			Summary: fmt.Sprintf("%q is set by more than one source: %s", field, And(said)),
			Hint:    "set it in a policy of this repository's own, or take only one of the sources"})
	}
	return out, ds
}

// FindingFrom is the file with the level of a finding, and the source of that if it is shared. ok is false where no policy says it.
func (t Table) FindingFrom(kindName, finding string) (file string, from Shared, ok bool) {
	l, ok := t.rules.levels[about{kindName, finding}]
	return l.file, l.from, ok
}

// FindingLevel is the level of a finding of a kind: what a policy says, or rdk's own.
func (t Table) FindingLevel(kindName, finding string) string {
	if l, ok := t.rules.levels[about{kindName, finding}]; ok {
		return l.is
	}
	k, _ := kind.Lookup(kindName)
	is, _ := fieldIn(k.Schema().Findings, finding).RdkDefault.(string)
	return is
}
