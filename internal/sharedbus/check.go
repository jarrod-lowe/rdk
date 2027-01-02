package sharedbus

import (
	"cmp"
	"fmt"
	"maps"
	"slices"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/events"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/environment"
	"github.com/jarrod-lowe/rdk/internal/kind/eventbus"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// Of is the permissions of a definition, if it is a bus that has some.
func Of(d parse.Definition) []events.Permission {
	k, _ := kind.Lookup(d.Kind)
	if s, ok := k.(kind.EventSharer); ok {
		return s.SubscribePermissions(d.Attrs)
	}
	return nil
}

// Class is the classification of one of a bus's shared events, which is the bus's own unless an entry says another. It is empty if neither
// does.
func Class(d parse.Definition, event string) string {
	for _, p := range Of(d) {
		if p.Stated != nil && slices.Contains(p.Events, event) {
			return p.Stated.Class
		}
	}
	class, _ := d.Attrs[schema.DataClassification].(string)
	return class
}

// Check says what is wrong with the permissions of every bus, but for an event that nothing sends, which
// internal/connect finds, and the classifications, which are internal/classification's. names is the names in AWS.
func Check(defs []parse.Definition, names naming.Table, given settings.Table) []diag.Diagnostic {
	var ds []diag.Diagnostic
	project := ""
	var envs []naming.Environment
	for _, d := range defs {
		switch d.Kind {
		case "config":
			project, _ = d.Attrs["name"].(string)
		case "environment":
			envs = append(envs, environment.FromAttrs(d.Attrs))
		}
	}
	slices.SortFunc(envs, func(a, b naming.Environment) int { return cmp.Compare(a.Name, b.Name) })
	for _, d := range defs {
		permissions := Of(d)
		if len(permissions) == 0 {
			continue
		}
		ds = append(ds, checkClasses(d, permissions)...)
		wrong := false
		for _, p := range permissions {
			for _, g := range p.Roles {
				lists := g.Lists()
				for _, field := range slices.Sorted(maps.Keys(lists)) {
					found := settings.CheckByType(d.File, field, lists[field], defs)
					wrong = wrong || len(found) > 0
					ds = append(ds, found...)
				}
				if g.Everywhere() {
					ds = append(ds, everywhere(d, g, given.FindingLevel(eventbus.Name, eventbus.RoleEverywhere))...)
				}
			}
		}
		if wrong {
			continue
		}
		for _, e := range envs {
			name, _ := names.Get(e.Name, d.Name, "name")
			policy, ok := Policy(project, e.Name, e.Type, permissions)
			long := size(policy, naming.WithStandIns(name))
			if ok && long <= maxPolicy {
				continue
			}
			what := fmt.Sprintf("is %d characters", long)
			if !ok {
				what = "would be far longer than that"
			}
			ds = append(ds, diag.Diagnostic{Code: diag.CodeSubscribeTooLarge, File: d.File, Field: events.PermissionsField,
				Summary: fmt.Sprintf("the policy that %q comes to in %s %s, and AWS takes %d", events.PermissionsField, e.Name, what, maxPolicy),
				Hint:    "let one description be for several projects, such as rdk:project: [one, two], give their roles a path or a tag in common, or share fewer events with roles of their own"})
			break // the others are as long
		}
	}
	return ds
}

// checkClasses refuses one event that has different data in two entries.
func checkClasses(d parse.Definition, permissions []events.Permission) []diag.Diagnostic {
	var ds []diag.Diagnostic
	own, _ := d.Attrs[schema.DataClassification].(string)
	type said struct {
		class string
		by    events.Permission
	}
	first := map[string]said{}
	for _, p := range permissions {
		class := own
		if p.Stated != nil {
			class = p.Stated.Class
		}
		for i, e := range p.Events {
			before, seen := first[e]
			if !seen {
				first[e] = said{class, p}
				continue
			}
			if before.class != class {
				at := fmt.Sprintf("%s[%d]", p.At(events.EventsField), i)
				ds = append(ds, diag.Diagnostic{Code: diag.CodeSubscribeClassesDiffer, File: d.File, Field: at,
					Summary: fmt.Sprintf("%q shares the event %q as %s, and %q shares it as %s", at, e, cmp.Or(class, "no classification"), before.by.At(events.EventsField), cmp.Or(before.class, "no classification")),
					Hint:    "give both entries the same " + schema.DataClassification + ", with its reason"})
			}
		}
	}
	return ds
}

func everywhere(d parse.Definition, g events.RoleGrant, level string) []diag.Diagnostic {
	out := diag.Diagnostic{Code: diag.CodeRoleEverywhere, File: d.File, Field: g.Field,
		Summary: fmt.Sprintf("%q is the same in every environment, so one role could get the events of both test and production", g.Field),
		Hint:    "add the tag rdk:environment: [\"${environment}\"], put ${environment} in the name or the path, or give a value for each type of environment"}
	switch level {
	case schema.LevelIgnore:
		return nil
	case schema.LevelWarning:
		out.Level = diag.LevelWarning
	}
	return []diag.Diagnostic{out}
}
