package classification

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// rules are what an upgrade may not loosen. Each compares two classifications, and says how the second is looser
// than the first, or nothing. Upgrades follow on, so a rule has to be one for which "not looser" does, too.
var rules = []func(from, to Class) string{
	func(from, to Class) string {
		if to.MayBePublic && !from.MayBePublic {
			return fmt.Sprintf("%s has %s: true, and %s has not", to.Name, policy.MayBePublicField, from.Name)
		}
		return ""
	},
}

// canBecome reports whether data of a classification is right where another is handled: the two are one, or an
// upgrade leads there, through others too.
func (t Table) canBecome(from, to string) bool { return t.path(from, to, map[string]bool{}) != nil }

// mayUpgrade reports whether one could be allowed to become the other: that makes no circle, and loosens no rule.
func (t Table) mayUpgrade(from, to string) bool {
	return !t.canBecome(to, from) && !slices.ContainsFunc(rules, func(looser func(from, to Class) string) bool { return looser(t.classes[from], t.classes[to]) != "" })
}

// path is a way from one classification to another by upgrades, with both ends, or nil. seen are those that
// were tried.
func (t Table) path(from, to string, seen map[string]bool) []string {
	if from == to {
		return []string{to}
	}
	seen[from] = true
	for _, next := range t.classes[from].CanBecome {
		if seen[next] {
			continue
		}
		if rest := t.path(next, to, seen); rest != nil {
			return append([]string{from}, rest...)
		}
	}
	return nil
}

// checkUpgrades checks what each classification can become. in is the policy that has each.
func (t Table) checkUpgrades(in map[string]parse.Definition) []diag.Diagnostic {
	var ds []diag.Diagnostic
	inCircle := map[string]bool{} // reported
	for _, name := range slices.Sorted(maps.Keys(t.classes)) {
		c, d := t.classes[name], in[name]
		field := policy.ClassificationsField + "." + name + "." + policy.CanBecomeField
		bad := func(code, summary, hint string) {
			ds = append(ds, diag.Diagnostic{Code: code, File: d.File, Field: field, Summary: summary, Hint: hint})
		}
		var same []string // that this one can name
		for _, other := range slices.Sorted(maps.Keys(t.classes)) {
			if other != name && (d.From == (parse.Source{}) || in[other].From.Name == d.From.Name) {
				same = append(same, other)
			}
		}
		hint := "there is no other classification that it can become, so remove it"
		if len(same) > 0 {
			hint = "it can name " + strings.Join(same, ", ")
		}
		for _, next := range c.CanBecome {
			to, known := t.classes[next]
			switch {
			case !known:
				summary := fmt.Sprintf("%q names %q, which no %s defines", field, next, policy.DataClassification)
				if near, ok := parse.Nearest(next, same); ok {
					summary += fmt.Sprintf("; did you mean %q?", near)
				}
				bad(diag.CodePolicyEntryUnknown, summary, hint)
				continue
			case next != name && !slices.Contains(same, next):
				bad(diag.CodeUpgradeOtherSource, fmt.Sprintf("%q names %q, which is in %s, and a shared policy can name only classifications of its own source", field, next, to.File),
					hint+". A policy of a project's own can name shared ones")
				continue
			}
			for _, looser := range rules {
				if how := looser(c, to); how != "" {
					bad(diag.CodeUpgradeLoosens, fmt.Sprintf("%q names %q, and an upgrade cannot loosen a rule: %s", field, next, how),
						"make the two agree, or remove "+next+" from "+policy.CanBecomeField)
				}
			}
			if inCircle[name] {
				continue
			}
			if back := t.path(next, name, map[string]bool{}); back != nil {
				for _, n := range back {
					inCircle[n] = true
				}
				bad(diag.CodeUpgradeCircle, fmt.Sprintf("%q leads back to where it starts: %s", field, strings.Join(append([]string{name}, back...), " can become ")),
					"remove one of these upgrades: two classifications that can become each other are one")
			}
		}
	}
	return ds
}
