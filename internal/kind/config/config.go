// Package config is the global-configuration kind. It carries a schema (so it
// is validated and projectable, DD-13) but produces no module: config is not a
// deployable resource, so it implements kind.Kind, not kind.Resource.
package config

import "github.com/jarrod-lowe/rdk/internal/schema"

// Kind is the config kind.
type Kind struct{}

// New returns the config kind.
func New() Kind { return Kind{} }

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return "config" }

// Schema returns the config kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name:        "config",
		Description: "Global repository configuration. Exactly one config definition is required.",
		Fields: []schema.Field{
			// IdentifierType: the project name follows the resource-name rule
			// (lowercase letters, digits and dashes, starting with a letter and
			// not ending with a dash). Naming policy will prefix it onto bucket
			// and role names, which accept nothing wider. rdk init seeds a
			// valid one made from the directory name.
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Project name, a resource name: lowercase letters, digits and dashes, starting with a letter and not ending with a dash. Used in generated documentation and, later, naming policy.",
				Example:     "my-service"},
		},
	}
}
