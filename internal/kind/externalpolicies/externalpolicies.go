// Package externalpolicies is the external-policies kind: policies that several repositories take
// from one git repository, each at a version that it chooses (DD-79). Like config it has a schema
// and no module. `rdk fetch` keeps copies of the policies, and internal/sharedpolicies reads them.
package externalpolicies

import (
	"github.com/jarrod-lowe/rdk/internal/gitsource"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Name is the kind's name.
const Name = "external-policies"

// VersionField is the field with the tag.
const VersionField = gitsource.VersionField

// Source is what a definition asks for.
type Source = gitsource.Source

// FromAttrs reads a definition's attributes.
func FromAttrs(attrs map[string]any) Source { return gitsource.FromAttrs(attrs) }

// Kind is the external-policies kind.
type Kind struct{}

// New returns the external-policies kind.
func New() Kind { return Kind{} }

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return Name }

// Schema returns the field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: Name,
		Description: "Policies that several repositories share, from one git repository with version tags. `rdk fetch` keeps copies of them in rdk-fetched/, and `rdk apply` uses the copies beside the policies in rdk/. " +
			"A default in rdk/ comes before a shared one. The source has them in its own rdk/, where every file has to be a policy: only config.yaml and deployments/ are passed over.",
		Data:     schema.HandlesNoData,
		Validate: gitsource.Validate,
		Fields: append([]schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "What this source is called here, a resource name. It is the directory of the copies in rdk-fetched/, and is in no name in AWS.",
				Example:     "house-rules"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What the policies are for; feeds generated documentation.",
				Example:     "What all our repositories share"},
		}, gitsource.Fields("policies", "https://github.com/acme/rdk-policies")...),
	}
}
