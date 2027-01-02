// Package externalschemas is the external-schemas kind: the schemas of another repository, at a version that this one chooses
// (DD-89). Like external-policies it has fields and no module. `rdk fetch` keeps copies of the schemas, and
// internal/sharedschemas reads them.
package externalschemas

import (
	"github.com/jarrod-lowe/rdk/internal/gitsource"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Name is the kind's name.
const Name = "external-schemas"

// Kind is the external-schemas kind.
type Kind struct{}

// New returns the external-schemas kind.
func New() Kind { return Kind{} }

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return Name }

// Schema returns the field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: Name,
		Description: "The schemas of another repository, by a version tag. `rdk fetch` keeps copies of them in rdk-fetched/, and `rdk apply` makes their Go types from the copies. " +
			"A connection names one with the name of this definition before it, as in mailer/index-job. The source has them in its own schemas/, and needs no setting for it.",
		Data:     schema.HandlesNoData,
		Validate: gitsource.Validate,
		Fields: append([]schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "What this source is called here, a resource name. It is before the name of each of its schemas, and is in no name in AWS.",
				Example:     "mailer"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What the schemas are for; feeds generated documentation.",
				Example:     "What the mailer sends us"},
		}, gitsource.Fields("schemas", "https://github.com/acme/mailer")...),
	}
}
