// Package config is the global-configuration kind. It carries a schema (so it
// is validated and projectable, DD-13) but produces no module: config is not a
// deployable resource, so it implements kind.Kind, not kind.Resource.
package config

import "github.com/jarrod-lowe/rdk/internal/schema"

// MaxNameLen is the longest project name. Naming policy will compose
// <project>-<env>-<name>, and AWS caps function and role names at 64
// characters; a Lambda's own name takes up to 32, so project, environment and
// the two dashes must fit in the other 32: 20 for the project leaves 10 for
// the environment and its dashes.
const MaxNameLen = 20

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
			// and role names, which accept nothing wider, and is capped at MaxNameLen
			// (see there for why). rdk init seeds a valid one made from the
			// directory name.
			{Name: "name", Type: schema.IdentifierType, Required: true, MaxLen: MaxNameLen,
				Description: "Project name, a resource name of at most 20 characters: lowercase letters, digits and dashes, starting with a letter and not ending with a dash. Used in generated documentation and, later, naming policy.",
				Example:     "my-service"},
		},
	}
}
