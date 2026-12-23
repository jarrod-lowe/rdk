// Package environment is the environment kind: a deployment target (an
// account and region, with a type that later drives policy and pipeline
// gating). Like config it carries a schema but produces no module, so it
// implements kind.Kind and not kind.Resource; it also cannot be connected to or
// from. Its name shares the namespace of resources, so an environment and a
// resource cannot have the same name.
package environment

import (
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// MaxNameLen is the longest environment name. Names are built as
// <project>-<env>-<resource> under limits as low as 63 characters (S3
// buckets), so the environment gets few; 8 fits prod, stage, dev, sandbox.
const MaxNameLen = 8

// MaxReviewers is GitHub's limit on required reviewers per environment.
const MaxReviewers = 6

// Kind is the environment kind.
type Kind struct{}

// New returns the environment kind.
func New() Kind { return Kind{} }

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return "environment" }

// Schema returns the environment kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name:        "environment",
		Description: "A deployment target: an AWS account and region, and the kind of use it is for. The same resources are deployed to every environment.",
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true, MaxLen: MaxNameLen,
				Description: "Environment name, a resource name of at most 8 characters: lowercase letters, digits and dashes, starting with a letter and not ending with a dash. It becomes part of every physical name, and cannot be shared with a resource or be `default`, Terraform's own workspace.",
				Example:     "stage"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this environment is for.",
				Example:     "Pre-production; deploys on merge"},
			{Name: "type", Type: schema.StringType, Required: true,
				Choices:     []string{"development", "stage", "production"},
				Description: "The kind of use: development, stage or production. It will drive policy and pipeline gating; today it only has to be one of those.",
				Example:     "stage"},
			{Name: "account", Type: schema.StringType, Required: true, RejectNumber: true,
				Pattern:     `^[0-9]{12}$`,
				PatternHint: "exactly 12 digits, written in quotes",
				Description: "The 12-digit AWS account id, in quotes so YAML keeps leading zeros. The provider refuses to apply this environment to any other account.",
				Example:     `"123456789012"`},
			{Name: "region", Type: schema.StringType, Required: true,
				Pattern:     `^[a-z]{2}(-gov)?-[a-z]+-[0-9]$`,
				PatternHint: "an AWS region code such as ap-southeast-2",
				Description: "The AWS region code. Checked by shape rather than against a list, so new regions work without an rdk release.",
				Example:     "ap-southeast-2"},
			// The pattern is a GitHub user (alphanumerics with single hyphens,
			// at most 39 characters in GitHub's own rules, not enforced here)
			// or org/team-slug. A team slug is looser than a user name.
			{Name: "reviewers", Type: schema.ListType, Unique: true, UniqueFold: true, MaxItems: MaxReviewers,
				Item: &schema.Field{Type: schema.StringType, Required: true, RejectNumber: true,
					Pattern:     `^[A-Za-z0-9](?:-?[A-Za-z0-9])*(?:/[A-Za-z0-9][A-Za-z0-9_.-]*)?$`,
					PatternHint: "a GitHub user, or an organisation and team joined by a slash",
					Description: "A GitHub user or org/team that must approve a deployment to this environment.",
					Example:     "acme-org/platform"},
				Description: "Who must approve a deployment to this environment: GitHub users, or teams written org/team. Takes effect only on production environments (it is accepted but unused elsewhere); at most 6, GitHub's limit; no repeats (case is ignored, as GitHub's names are). A production environment with none is warned about, since only the branch rule then guards it.",
				Example:     "[acme-org/platform]"},
		},
	}
}

// FromAttrs builds the naming view of a parsed environment definition's
// attrs. They have been validated against the schema, so every field is a
// string.
func FromAttrs(attrs map[string]any) naming.Environment {
	s := func(k string) string { v, _ := attrs[k].(string); return v }
	return naming.Environment{Name: s("name"), Type: s("type"), Account: s("account"), Region: s("region")}
}

// Reviewers returns a validated environment definition's reviewers, none if
// the field is absent.
func Reviewers(attrs map[string]any) []string {
	r, _ := attrs["reviewers"].([]string)
	return r
}
