// Package policy is the policy kind: what holds for the whole project and not for one
// resource (DD-29). Today that is sizes. A definition asks for one by name
// (`size: large`), and a policy says what the name means in each type of environment.
//
// Like config it has a schema and no module. It knows no kind: it is given the others,
// and takes from their schemas the settings that a size may set (schema.Field.Sized).
// What a size comes to for each definition is decided in internal/settings.
package policy

import (
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Default is the key, beside the types of environment, for each type that is not listed.
const Default = "default"

// Kind is the policy kind.
type Kind struct {
	sized []schema.Field // the `sizes` block: one field for each kind with sized settings
}

// New returns the policy kind, for policies about the given kinds.
func New(kinds ...schema.Kind) Kind {
	var k Kind
	for _, about := range kinds {
		var settings []schema.Field
		var examples []string
		for _, f := range about.Fields {
			if !f.Sized {
				continue
			}
			// The kind's own rules for the setting hold for each value.
			item := f
			item.Required, item.Sized = false, false
			example := "{ " + Default + ": " + f.Example + " }"
			settings = append(settings, schema.Field{Name: f.Name, Type: schema.MapType, Required: true, Item: &item,
				Description: "The value for each type of environment (dev, stage or prod), and " + Default + " for each type that is not listed.",
				Example:     example})
			examples = append(examples, f.Name+": "+example)
		}
		if len(settings) == 0 {
			continue
		}
		size := "{ " + strings.Join(examples, ", ") + " }"
		k.sized = append(k.sized, schema.Field{Name: about.Name, Type: schema.MapType,
			Description: "The sizes that a " + about.Name + " can ask for, by the names that you choose.",
			Example:     "{ large: " + size + " }",
			Item: &schema.Field{Type: schema.ObjectType, Fields: settings,
				Description: "What one size means.", Example: size}})
	}
	return k
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return "policy" }

// Schema returns the policy kind's field metadata.
func (k Kind) Schema() schema.Kind {
	example := "{}"
	if len(k.sized) > 0 {
		example = "{ " + k.sized[0].Name + ": " + k.sized[0].Example + " }"
	}
	return schema.Kind{
		Name:        "policy",
		Description: "What holds for the whole project: the sizes that definitions ask for by name, and what each means in each type of environment. A project can have several policies. rdk has no sizes of its own.",
		Validate:    validate,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Policy name, a resource name. It shares its namespace with resources and environments, and is in no name in AWS.",
				Example:     "sizes"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this policy is for.",
				Example:     "What each size means"},
			{Name: "sizes", Type: schema.ObjectType, Fields: k.sized,
				Description: "By kind, and then by the name of the size.",
				Example:     example},
			{Name: "defaults", Type: schema.ObjectType, Planned: true,
				Description: "Values for what definitions leave out, by kind and setting.",
				Example:     "{}"},
		},
	}
}

// validate refuses a policy that says nothing, which is more likely a mistake.
func validate(attrs map[string]any) *schema.FieldError {
	sizes, _ := attrs["sizes"].(map[string]any)
	for _, byName := range sizes {
		if m, _ := byName.(map[string]any); len(m) > 0 {
			return nil
		}
	}
	return &schema.FieldError{Code: diag.CodeMissingField, Field: "sizes",
		Summary: "the policy has no sizes, so it says nothing",
		Hint:    "add one, for example\n" + Example("lambda", "large")}
}

// Example is a block of sizes to copy, for a hint. Only a function has a size today.
func Example(kind, size string) string {
	return "sizes:\n  " + kind + ":\n    " + size + ": { memory_mb: { default: 384, prod: 512 } }"
}
