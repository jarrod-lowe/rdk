package events

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/reasons"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// What a bus says of the roles outside its project that may subscribe to its events (DD-91).
const (
	PermissionsField = "subscribe_permissions"
	rolesField       = "granted_to_roles"
	tagsField        = "tags"
	pathField        = "path"
	roleNameField    = "name"

	tagEnvironment = "rdk:environment"

	// environmentPlaceholder is the bus's own environment.
	environmentPlaceholder = "environment"
	placeholder            = "${" + environmentPlaceholder + "}"
)

// Permission is one entry of a bus's subscribe_permissions: these events, for any one of these roles.
type Permission struct {
	Entry  int // from 0
	Events []string
	Roles  []RoleGrant
	// Stated is which data the events have, if that is not what the bus is prepared to handle.
	Stated *schema.DataStatement
}

// At is a field of the entry, as a message names it.
func (p Permission) At(field string) string {
	return fmt.Sprintf("%s[%d].%s", PermissionsField, p.Entry, field)
}

// RoleGrant describes roles. One has to fit all that is here. Each list is by type of environment, and any one item of
// it is enough. One that the author left out is nil.
type RoleGrant struct {
	Field      string // where it is, as a message names it
	Tags       map[string]schema.ByType
	Path, Name schema.ByType
}

// Lists is each list, by the field that has it.
func (g RoleGrant) Lists() map[string]schema.ByType {
	out := map[string]schema.ByType{}
	for key, values := range g.Tags {
		out[g.Field+"."+tagsField+"."+key] = values
	}
	if g.Path != nil {
		out[g.Field+"."+pathField] = g.Path
	}
	if g.Name != nil {
		out[g.Field+"."+roleNameField] = g.Name
	}
	return out
}

// Everywhere reports whether one role could fit in every environment: each list has a value without the environment in it that is
// there for every type of environment.
func (g RoleGrant) Everywhere() bool {
	for _, byType := range g.Lists() {
		lists := slices.Collect(maps.Values(byType))
		if len(lists) == 0 {
			continue
		}
		first, _ := lists[0].([]string)
		if !slices.ContainsFunc(first, func(v string) bool {
			return !strings.Contains(v, placeholder) && !slices.ContainsFunc(lists, func(l any) bool { return !slices.Contains(l.([]string), v) })
		}) {
			return false
		}
	}
	return true
}

// AnyProject reports whether nothing in the description is of one project, so that roles of any could fit: it has no tag but
// rdk:environment, and a path or a name that could begin with anything.
func (g RoleGrant) AnyProject() bool {
	for key := range g.Tags {
		if !strings.EqualFold(key, tagEnvironment) {
			return false
		}
	}
	for _, byType := range []schema.ByType{g.Path, g.Name} {
		open := len(byType) == 0
		for _, values := range byType {
			list, _ := values.([]string)
			open = open || slices.ContainsFunc(list, func(v string) bool {
				v = strings.TrimPrefix(v, "/")
				return v == "" || strings.HasPrefix(v, "*") || strings.HasPrefix(v, placeholder)
			})
		}
		if !open {
			return false
		}
	}
	return true
}

// Role is a RoleGrant in one environment. A list that is not there is empty.
type Role struct {
	Tags         map[string][]string
	Paths, Names []string
}

// In is the description in one environment.
func (g RoleGrant) In(environment, typ string) Role {
	list := func(byType schema.ByType) []string {
		value, _ := byType.In(typ)
		given, _ := value.([]string)
		var out []string
		for _, v := range given {
			out = append(out, strings.ReplaceAll(v, placeholder, environment))
		}
		return out
	}
	out := Role{Tags: map[string][]string{}, Paths: list(g.Path), Names: list(g.Name)}
	for key, values := range g.Tags {
		out.Tags[key] = list(values)
	}
	return out
}

const (
	inName   = `([A-Za-z0-9_+=,.@*-]|\$\{environment\})+`
	sameForm = " It is a list, or a list for each type of environment, and ${environment} in it is the bus's own environment."
	roleHint = "{ tags: { \"rdk:project\": [other-app], \"rdk:environment\": [\"${environment}\"] } }"
)

func roleField(name, pattern, hint, description, example string) schema.Field {
	return schema.Field{Name: name, Type: schema.ListType, ByType: true, NotEmpty: true, Unique: true, LessSafe: schema.NoneLessSafe,
		Description: description + sameForm, Example: example,
		Item: &schema.Field{Type: schema.StringType, Placeholders: []string{environmentPlaceholder}, MaxLen: 512, Pattern: pattern, PatternHint: hint,
			Description: "One of them.", Example: strings.Trim(example, "[]")}}
}

// PermissionsSetting is the field of a bus.
func PermissionsSetting() schema.Field {
	tag := roleField("", `^([A-Za-z0-9 _.:/=+@-]|\$\{environment\})+$`, "a whole value of a tag, such as other-app: letters, digits, spaces and _ . : / = + - @. It can have ${environment}, and a * does not work in it",
		"The values that the tag can have.", "[other-app]")
	tag.ByType = false // the map says it
	const entry = "{ events: [order-placed], granted_to_roles: [" + roleHint + "] }"
	return schema.Field{Name: PermissionsField, Type: schema.ListType, NotEmpty: true,
		Description: "Which events roles outside this project may subscribe to, in the same AWS account and Region. It is leave to subscribe, and subscribes nothing. " +
			"The role is the one that makes the subscriber, such as the other project's deploy role. This project's own roles need no entry. With it, AWS refuses any other role from outside, and rdk publishes the bus's ARN for other projects.",
		Example: "[" + entry + "]",
		Item: &schema.Field{Type: schema.ObjectType, Description: "Some events, and who may have them.", Example: entry,
			Fields: append([]schema.Field{
				{Name: EventsField, Type: schema.ListType, Required: true, Unique: true, NotEmpty: true,
					Item:        &schema.Field{Type: schema.IdentifierType, MaxLen: maxName, Link: schema.LinkNone, Description: "The name of an event that is sent to the bus.", Example: "order-placed"},
					Description: "The names of the events. A table or a step function of this project has to send each of them to this bus.",
					Example:     "[order-placed]"},
				{Name: rolesField, Type: schema.ListType, Required: true, NotEmpty: true,
					Description: "The roles that may have them. One has to fit all that one of these says: its tags, its path and its name.",
					Example:     "[" + roleHint + "]",
					Item: &schema.Field{Type: schema.ObjectType, Description: "A description of roles, with at least one of tags, path and name.", Example: roleHint,
						Fields: []schema.Field{
							{Name: tagsField, Type: schema.MapType, ByType: true, LessSafe: schema.NoneLessSafe,
								KeyPattern: `^[A-Za-z0-9_.:/=+@-]{1,128}$`, KeyPatternHint: "the key of a tag: up to 128 letters, digits and _ . : / = + - @",
								Description: "Tags of the role, by key, and for each the values that it can have. The role has to have all of the tags. rdk's deploy roles have rdk:project and rdk:environment." + sameForm,
								Example:     "{ \"rdk:project\": [other-app], \"rdk:environment\": [\"${environment}\"] }",
								Item:        &tag},
							roleField(pathField, `^/(`+inName+`/)*$`, "the path of a role in IAM, which starts and ends with /, such as /other-app/. It can have * and ${environment}",
								"The path of the role, such as /other-app/. That is also for the paths under it. Without this, any path will do.", "[/other-app/]"),
							roleField(roleNameField, `^`+inName+`$`, "the name of a role, without its path, such as other-app-*. It can have * and ${environment}",
								"The name of the role, without its path. A * in it is for any characters, also for a /: app-* also fits a role with any name at the path /app-team/, as IAM compares the two as one text. Without this, any name will do.", "[\"other-app-${environment}-*\"]"),
						}}},
			}, statementFields()...)}}
}

// statementFields are those with which a connection states which data it carries.
func statementFields() []schema.Field {
	out := schema.DataStatementFields()
	for i := range out {
		switch out[i].Name {
		case schema.DataClassification:
			out[i].Required = false
			out[i].Description = "Which data the events have, if that is not what the bus is prepared to handle."
		case schema.LoweredFrom:
			out[i].Description, out[i].Example = "The bus's classification, if its data could not become this one.", "[protected]"
		}
	}
	return out
}

// Permissions reads them from the attributes of a bus.
func Permissions(attrs map[string]any) []Permission {
	entries, _ := attrs[PermissionsField].([]map[string]any)
	var out []Permission
	for i, entry := range entries {
		p := Permission{Entry: i}
		p.Events, _ = entry[EventsField].([]string)
		roles, _ := entry[rolesField].([]map[string]any)
		for j, role := range roles {
			g := RoleGrant{Field: p.At(fmt.Sprintf("%s[%d]", rolesField, j)), Path: byType(role[pathField]), Name: byType(role[roleNameField])}
			tags, _ := role[tagsField].(map[string]any)
			for key, values := range tags {
				if g.Tags == nil {
					g.Tags = map[string]schema.ByType{}
				}
				g.Tags[key] = byType(values)
			}
			p.Roles = append(p.Roles, g)
		}
		if class, given := entry[schema.DataClassification].(string); given {
			p.Stated = &schema.DataStatement{Class: class, Place: schema.Place{Field: p.At(schema.DataClassification)}}
			p.Stated.LoweredFrom, _ = entry[schema.LoweredFrom].([]string)
			reason, _ := entry[schema.ClassificationReason].(string)
			p.Stated.Reason = strings.TrimSpace(reason)
		}
		out = append(out, p)
	}
	return out
}

func byType(v any) schema.ByType {
	switch v := v.(type) {
	case schema.ByType:
		return v
	case []string:
		return schema.ByType{schema.DefaultType: v}
	}
	return nil
}

// CheckPermissions says what is wrong with them that no schema can say. Whether something sends the events, and what the types
// of environment are, is checked with all of the definitions together (internal/sharedbus).
func CheckPermissions(attrs map[string]any) *schema.FieldError {
	entries, _ := attrs[PermissionsField].([]map[string]any)
	for i, p := range Permissions(attrs) {
		for _, g := range p.Roles {
			if len(g.Tags) == 0 && g.Path == nil && g.Name == nil {
				return &schema.FieldError{Code: diag.CodeSubscribeRole, Field: g.Field,
					Summary: fmt.Sprintf("%q does not say which roles it is for", g.Field),
					Hint:    "give at least one of tags, path and name, such as " + roleHint}
			}
			keys := map[string]string{}
			for _, key := range slices.Sorted(maps.Keys(g.Tags)) {
				if first, twice := keys[strings.ToLower(key)]; twice {
					field := g.Field + "." + tagsField + "." + key
					return &schema.FieldError{Code: diag.CodeSubscribeRole, Field: field,
						Summary: fmt.Sprintf("%q is the same tag as %q: IAM does not tell the key's small and capital letters apart", field, first),
						Hint:    "keep one of the two, with all of the values"}
				}
				keys[strings.ToLower(key)] = key
			}
			if g.Name != nil {
				continue
			}
			for typ, v := range g.Path {
				if paths, _ := v.([]string); slices.Contains(paths, "/") {
					return &schema.FieldError{Code: diag.CodeSubscribeRole, Field: g.Field + "." + pathField,
						Summary: fmt.Sprintf("%q has the path / (%s), and no name with it: that would be every role of the account, as IAM's * takes any path", g.Field+"."+pathField, typ),
						Hint:    "give the name of the role too, or, if you do mean every role, write name: [\"*\"] in place of the path"}
				}
			}
		}
		for _, name := range []string{schema.ClassificationReason, schema.LoweredFrom} {
			if _, given := entries[i][name]; given && p.Stated == nil {
				return &schema.FieldError{Code: diag.CodeFieldNeedsAnother, Field: p.At(name),
					Summary: fmt.Sprintf("field %q does nothing without the field %q", p.At(name), schema.DataClassification),
					Hint:    fmt.Sprintf("add %q, or remove %q", schema.DataClassification, name)}
			}
		}
		if reason, given := entries[i][schema.ClassificationReason].(string); given {
			problem, hint := "", "say why the events have only data of this classification: the generated README shows it to whoever reviews the project"
			if found := reasons.Check(reason); len(found) > 0 {
				problem = found[0].Text
				if found[0].Hint != "" {
					hint = found[0].Hint
				}
			} else if reasons.Hidden(reason) {
				problem, hint = "must be one line with no control, invisible or bidirectional character", "write it again on one line"
			}
			if problem != "" {
				return &schema.FieldError{Code: diag.CodeFieldBadFormat, Field: p.At(schema.ClassificationReason),
					Summary: fmt.Sprintf("%q %s", p.At(schema.ClassificationReason), problem), Hint: hint}
			}
		}
	}
	return nil
}
