package classification

import (
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// Regions is where data may be: a list of AWS Regions, or anywhere. It is one text, so that two can be compared.
type Regions string

// regionsOf reads what a policy has: anywhere, or a list.
func regionsOf(v any) Regions {
	switch v := v.(type) {
	case string:
		return Regions(v)
	case []string:
		return Regions(strings.Join(slices.Sorted(slices.Values(v)), " "))
	}
	return ""
}

// Listed reports whether there is a list, outside which the data may not be.
func (r Regions) Listed() bool { return r != "" && r != policy.Anywhere }

// List is the Regions in the list, sorted.
func (r Regions) List() []string {
	if !r.Listed() {
		return nil
	}
	return strings.Fields(string(r))
}

// Has reports whether a Region is in the list.
func (r Regions) Has(region string) bool { return slices.Contains(r.List(), region) }

// String is the Regions in words.
func (r Regions) String() string {
	if !r.Listed() {
		return string(r)
	}
	return settings.And(r.List())
}

// RegionRule is where the data of a definition may be, for its module. ok is false if it may be anywhere.
func (t Table) RegionRule(name string) (rule schema.RegionRule, ok bool) {
	for _, r := range t.resources {
		if r.Name != name {
			continue
		}
		for _, c := range t.classesOf(r) {
			switch {
			case !c.Regions.Listed():
			case !ok:
				rule.Allowed, ok = c.Regions.List(), true
			default: // it has to follow every one of them
				rule.Allowed = slices.DeleteFunc(rule.Allowed, func(region string) bool { return !c.Regions.Has(region) })
			}
		}
		if !ok {
			return rule, false
		}
		exception, wider := t.regionLevels(r)
		rule.Level = wider.Level
		switch {
		case exception.Level == policy.LevelError:
			rule.Level = policy.LevelError
		case exception.Level == policy.LevelWarning:
			rule.Accepted = exception.Accepted.List()
		default:
			rule.Allowed = append(rule.Allowed, exception.Accepted.List()...)
			slices.Sort(rule.Allowed)
			rule.Allowed = slices.Compact(rule.Allowed)
		}
	}
	return rule, ok
}

// regionLevels is the exception of a definition for outside_regions, which is empty if there is none, and the level
// that holds for what the exception does not accept.
func (t Table) regionLevels(r Resource) (exception, wider Level) {
	wider = t.levelOf(policy.OutsideRegions, "", r.Kind) // nothing has an empty name
	if l := t.levelOf(policy.OutsideRegions, r.Name, r.Kind); l.Resource != "" {
		exception = l
	}
	return exception, wider
}
