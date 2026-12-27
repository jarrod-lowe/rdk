// Package policy is the policy kind: what holds for the whole project and not for one
// resource (DD-29). That is sizes and defaults. A definition asks for a size by
// name (`size: large`), and a policy says what the name means in each type of
// environment. A default is for what a definition leaves out (DD-30).
//
// Like config it has a schema and no module. It knows no kind: it is given the others,
// and takes from their schemas the settings that a size may set (schema.Field.Sized),
// and those that can have a default (schema.Field.RdkDefault). What each comes to for a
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

// Kind is the policy kind.
type Kind struct {
	// The blocks `sizes` and `defaults`: one field for each kind that has such settings.
	sizes, defaults []schema.Field
}

// New returns the policy kind, for policies about the given kinds.
func New(kinds ...schema.Kind) Kind {
	var k Kind
	for _, about := range kinds {
		sized, example := byType(about, true, func(f schema.Field) bool { return f.Sized })
		if len(sized) > 0 {
			k.sizes = append(k.sizes, schema.Field{Name: about.Name, Type: schema.MapType,
				Description: "The sizes that a " + about.Name + " can ask for, by the names that you choose.",
				Example:     "{ large: " + example + " }",
				Item: &schema.Field{Type: schema.ObjectType, Fields: sized,
					Description: "What one size means.", Example: example}})
		}
		defaults, example := byType(about, false, func(f schema.Field) bool { return f.RdkDefault != nil })
		if len(defaults) > 0 {
			k.defaults = append(k.defaults, schema.Field{Name: about.Name, Type: schema.ObjectType, Fields: defaults,
				Description: "What each " + about.Name + " gets for a setting that its definition leaves out.",
				Example:     example})
		}
	}
	return k
}

// byType is a field for each setting of a kind that is wanted, which holds a value for
// each type of environment, and an example with all of them.
func byType(about schema.Kind, required bool, wanted func(schema.Field) bool) ([]schema.Field, string) {
	var out []schema.Field
	var examples []string
	for _, f := range about.Fields {
		if !wanted(f) {
			continue
		}
		// The kind's own rules for the setting hold for each value.
		item := f
		item.Required, item.Sized, item.RdkDefault = false, false, nil
		example := "{ " + Default + ": " + f.Example + " }"
		out = append(out, schema.Field{Name: f.Name, Type: schema.MapType, Required: required, Item: &item,
			Description: "The value for each type of environment (dev, stage or prod), and " + Default + " for each type that is not listed.",
			Example:     example})
		examples = append(examples, f.Name+": "+example)
	}
	return out, "{ " + strings.Join(examples, ", ") + " }"
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return "policy" }

// Schema returns the policy kind's field metadata.
func (k Kind) Schema() schema.Kind {
	example := func(block []schema.Field) string {
		if len(block) == 0 {
			return "{}"
		}
		return "{ " + block[0].Name + ": " + block[0].Example + " }"
	}
	return schema.Kind{
		Name:        "policy",
		Description: "What holds for the whole project: the sizes that definitions ask for by name, what each means in each type of environment, and defaults for what definitions leave out. A project can have several policies. rdk has no sizes of its own.",
		Validate:    validate,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Policy name, a resource name. It shares its namespace with resources and environments, and is in no name in AWS.",
				Example:     "sizes"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this policy is for.",
				Example:     "What each size means"},
			{Name: "sizes", Type: schema.ObjectType, Fields: k.sizes,
				Description: "By kind, and then by the name of the size.",
				Example:     example(k.sizes)},
			{Name: "defaults", Type: schema.ObjectType, Fields: k.defaults,
				Description: "Values for what definitions leave out, by kind and setting. A type of environment with no value gets rdk's own default.",
				Example:     example(k.defaults)},
		},
	}
}

// validate refuses a policy that says nothing, or a default with no value, as either is
// more likely a mistake.
func validate(attrs map[string]any) *schema.FieldError {
	defaults, _ := attrs["defaults"].(map[string]any)
	some := false
	for _, k := range slices.Sorted(maps.Keys(defaults)) {
		bySetting, _ := defaults[k].(map[string]any)
		for _, setting := range slices.Sorted(maps.Keys(bySetting)) {
			if values, _ := bySetting[setting].(map[string]any); len(values) == 0 {
				field := "defaults." + k + "." + setting
				return &schema.FieldError{Code: diag.CodeMissingField, Field: field,
					Summary: fmt.Sprintf("%q has no value", field),
					Hint:    "add one for " + Default + " or for a type of environment, or remove the setting"}
			}
			some = true
		}
	}
	if some {
		return nil
	}
	sizes, _ := attrs["sizes"].(map[string]any)
	for _, byName := range sizes {
		if m, _ := byName.(map[string]any); len(m) > 0 {
			return nil
		}
	}
	return &schema.FieldError{Code: diag.CodeMissingField, Field: "sizes",
		Summary: "the policy has no sizes and no defaults, so it says nothing",
		Hint:    "add one, for example\n" + Example("lambda", "large")}
}

// Example is a block of sizes to copy, for a hint. Only a function has a size today.
func Example(kind, size string) string {
	return "sizes:\n  " + kind + ":\n    " + size + ": { memory_mb: { default: 384, prod: 512 } }"
}
