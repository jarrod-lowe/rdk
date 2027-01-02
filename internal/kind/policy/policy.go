// Package policy is the kinds of policy: what holds for the whole project and not for one
// resource (DD-29). Each is about one kind of resource, and is called after it, such as
// policy/lambda (DD-36). A definition asks for a size by name (`size_policy: large`), and a
// policy says what the name means in each type of environment. A default is for what a
// definition leaves out (DD-30).
//
// Like config they have a schema and no module. A policy is made from the schema of the
// kind that it is about: from the settings that a size may set (schema.Field.Sized), those
// that can have a default (schema.Field.RdkDefault), and the fields that name an entry of
// a policy (schema.Field.Entry). What each comes to for a
// definition is decided in internal/settings.
package policy

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Default is the key, beside the types of environment, for each type that is not listed.
const Default = "default"

// Prefix starts the name of every kind of policy.
const Prefix = "policy/"

// Is reports whether a kind with this name is a policy.
func Is(kind string) bool { return strings.HasPrefix(kind, Prefix) }

// Kind is one kind of policy.
type Kind struct {
	name, about string
	// The blocks that the kind it is about has settings for.
	blocks []schema.Field
	// Of those, the settings that hold for the whole project: their values are by type of environment, with no names.
	forAll []string
}

// New returns the kind of policy with a name, for resources of the given kind.
func New(name string, about schema.Kind) Kind {
	k := Kind{name: name, about: about.Name}
	if sized, example := byType(about.Fields, true, func(f schema.Field) bool { return f.Sized }); len(sized) > 0 {
		k.blocks = append(k.blocks, schema.Field{Name: "sizes", Type: schema.MapType,
			Description: "The sizes that a " + about.Name + " can ask for, by the names that you choose.",
			Example:     "{ large: " + example + " }",
			Item: &schema.Field{Type: schema.ObjectType, Fields: sized,
				Description: "What one size means.", Example: example}})
	}
	for _, f := range about.EntryFields() {
		settings, example := byType(f.Entry, false, func(schema.Field) bool { return true })
		k.blocks = append(k.blocks, schema.Field{Name: f.EntriesBlock(), Type: schema.MapType,
			Description: "What " + asks(about, f) + " can ask for with " + f.Name + ", by the names that you choose.",
			Example:     "{ my-" + f.EntryBlock() + ": " + example + " }",
			Item: &schema.Field{Type: schema.ObjectType, Fields: settings,
				Description: "What one name means. rdk's own value holds for what it leaves out.", Example: example}})
	}
	if defaults, example := byType(about.PolicyFields(), false, func(f schema.Field) bool { return f.RdkDefault != nil || len(f.Entry) > 0 }); len(defaults) > 0 {
		k.blocks = append(k.blocks, schema.Field{Name: "defaults", Type: schema.ObjectType, Fields: defaults,
			Description: "What each " + about.Name + " gets for a setting that its definition leaves out. A type of environment with no value gets rdk's own default.",
			Example:     example})
	}
	for _, f := range about.ForAll {
		block, _ := byType([]schema.Field{f}, false, func(schema.Field) bool { return true })
		block[0].Description = f.Description + " " + block[0].Description
		k.blocks, k.forAll = append(k.blocks, block[0]), append(k.forAll, f.Name)
	}
	if len(about.Findings) > 0 {
		var levels []schema.Field
		for _, f := range about.Findings {
			f.Description += fmt.Sprintf(" The default is %v.", f.RdkDefault)
			levels = append(levels, f)
		}
		k.blocks = append(k.blocks, schema.Field{Name: FindingsField, Type: schema.ObjectType, Fields: levels,
			Description: "How strict rdk is about each " + about.Name + ": for each finding, whether it is an error, a warning, or nothing at all (ignore).",
			Example:     "{ " + levels[0].Name + ": " + levels[0].Example + " }"})
	}
	return k
}

// asks is what has the field f, which names an entry: a definition of the kind, its connection to the function
// that it calls, or a connection to it.
func asks(about schema.Kind, f schema.Field) string {
	name := "a " + about.Name
	if strings.ContainsRune("aeiou", rune(about.Name[0])) {
		name = "an " + about.Name
	}
	if _, own := about.Field(f.Name); own {
		return name
	}
	if slices.ContainsFunc(about.CallFields, func(c schema.Field) bool { return c.Name == f.Name }) {
		return name + "'s connection to its function"
	}
	return "a connection to " + name
}

// byType is a field for each setting that is wanted, which holds a value for
// each type of environment, and an example with all of them.
func byType(settings []schema.Field, required bool, wanted func(schema.Field) bool) ([]schema.Field, string) {
	var out []schema.Field
	var examples []string
	for _, f := range settings {
		if !wanted(f) {
			continue
		}
		// The kind's own rules for the setting hold for each value. When it counts is checked
		// where the environments are known (internal/settings).
		item := f
		if len(f.Entry) > 0 {
			f.Name = f.EntryBlock()
		}
		item.Required, item.Sized, item.RdkDefault, item.RdkDefaultIn, item.Entry, item.When = false, false, nil, nil, nil, nil
		item.EntriesIn, item.Needs = "", ""
		example := "{ " + Default + ": " + f.Example + " }"
		out = append(out, schema.Field{Name: f.Name, Type: schema.MapType, Required: required, Item: &item,
			Description: "The value for each type of environment (dev, stage or prod), and " + Default + " for each type that is not listed.",
			Example:     example})
		if f.When == nil || !f.Required || slices.ContainsFunc(settings, func(o schema.Field) bool { return o.Name == f.When.Setting && f.When.Counts(o.Example) }) { // else the example would be of what does nothing
			examples = append(examples, f.Name+": "+example)
		}
	}
	return out, "{ " + strings.Join(examples, ", ") + " }"
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (k Kind) Name() string { return k.name }

// Schema returns the field metadata.
func (k Kind) Schema() schema.Kind {
	var moved func(map[string]any) []schema.FieldError
	if slices.Contains(hadLogDays, k.about) {
		moved = movedLogDefault
	}
	return schema.Kind{
		Moved:       moved,
		Name:        k.name,
		Description: "What holds for every " + k.about + " of the project: what each name that a definition asks for means in each type of environment, and defaults for what definitions leave out. A project can have several policies.",
		Validate:    k.validate,
		Data:        schema.HandlesNoData,
		Fields: append([]schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Policy name, a resource name. It shares its namespace with resources and environments, and is in no name in AWS.",
				Example:     "sizes"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this policy is for.",
				Example:     "What each size means"},
		}, k.blocks...),
	}
}

// validate refuses a policy that says nothing, or a default with no value, as either is
// more likely a mistake.
func (k Kind) validate(attrs map[string]any) *schema.FieldError {
	defaults, _ := attrs["defaults"].(map[string]any)
	for _, setting := range slices.Sorted(maps.Keys(defaults)) {
		if values, _ := defaults[setting].(map[string]any); len(values) == 0 {
			return noValue("defaults." + setting)
		}
	}
	var names []string
	says := false
	for _, b := range k.blocks {
		entries, _ := attrs[b.Name].(map[string]any)
		says = says || len(entries) > 0
		names = append(names, b.Name)
		if slices.Contains(k.forAll, b.Name) {
			if _, given := attrs[b.Name]; given && len(entries) == 0 {
				return noValue(b.Name)
			}
			continue
		}
		if b.Type != schema.MapType || slices.ContainsFunc(b.Item.Fields, func(f schema.Field) bool { return f.Required }) {
			continue // parse has refused an entry without what it needs
		}
		for _, name := range slices.Sorted(maps.Keys(entries)) {
			if entry, _ := entries[name].(map[string]any); len(entry) == 0 {
				field := b.Name + "." + name
				return &schema.FieldError{Code: diag.CodeMissingField, Field: field,
					Summary: fmt.Sprintf("%q says nothing", field),
					Hint:    "add a setting, for example " + b.Item.Example}
			}
		}
	}
	if says {
		return nil
	}
	last := len(names) - 1
	none := names[last]
	if last > 0 {
		none = strings.Join(names[:last], ", no ") + " and no " + none
	}
	return &schema.FieldError{Code: diag.CodeMissingField, Field: names[0],
		Summary: "the policy has no " + none + ", so it says nothing",
		Hint:    "add one, for example " + names[0] + ": " + k.blocks[0].Example}
}

// noValue is the error for a setting that is there with no value for any type of environment.
func noValue(field string) *schema.FieldError {
	return &schema.FieldError{Code: diag.CodeMissingField, Field: field,
		Summary: fmt.Sprintf("%q has no value", field),
		Hint:    "add one for " + Default + " or for a type of environment, or remove the setting"}
}

// Example is a block of sizes to copy, for a hint. Only a function has a size today.
func Example(size string) string {
	return "sizes:\n  " + size + ": { memory_mb: { default: 384, prod: 512 } }"
}
