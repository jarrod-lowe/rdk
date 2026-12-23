// Package config is the global-configuration kind. It carries a schema (so it
// is validated and projectable, DD-13) but produces no module: config is not a
// deployable resource, so it implements kind.Kind, not kind.Resource.
package config

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// MaxNameLen is the longest project name. Naming policy will compose
// <project>-<env>-<name>, and AWS caps function and role names at 64
// characters; a Lambda's own name takes up to 32, so project, environment and
// the two dashes must fit in the other 32: 20 for the project leaves 10 for
// the environment and its dashes.
const MaxNameLen = 20

// MaxOwnerLen is the longest GitHub user or organisation name. The repository
// pattern cannot bound it (RE2 has no lookahead, and a pattern that allows
// single hyphens between runs of characters has no fixed length), so Validate
// checks it.
const MaxOwnerLen = 39

// repositoryPattern is the repository field's pattern. A single pattern (RE2
// has no lookahead) for owner/name. Owner: alphanumerics with single hyphens
// between them, never leading or trailing (ValidRepository bounds its length).
// Name: letters, digits, dot, dash and underscore, 1 to 100 characters, and
// not "." or ".." (the three alternatives are "starts with a non-dot", "starts
// with one dot and has more", and "starts with two dots and has more").
const repositoryPattern = `^[A-Za-z0-9](?:-?[A-Za-z0-9])*/(?:[A-Za-z0-9_-][A-Za-z0-9._-]{0,99}|\.[A-Za-z0-9_-][A-Za-z0-9._-]{0,98}|\.\.[A-Za-z0-9._-]{1,98})$`

// idPattern is a GitHub numeric id: digits, no leading zero (YAML would have
// dropped it, and GitHub's ids have none).
const idPattern = `^[1-9][0-9]{0,19}$`

var idRE = regexp.MustCompile(idPattern)

// ValidID reports whether s is a GitHub numeric id the id fields accept.
func ValidID(s string) bool { return idRE.MatchString(s) }

// repositoryRE is compiled once at package initialisation, from a constant
// that is tested to compile.
var repositoryRE = regexp.MustCompile(repositoryPattern)

// ValidRepository reports whether s is an owner/name the repository field
// accepts: the pattern, and an owner of at most MaxOwnerLen characters. It is
// the one definition of the rule, for callers (rdk init) that must not seed a
// value the config would then reject.
func ValidRepository(s string) bool {
	if !repositoryRE.MatchString(s) {
		return false
	}
	owner, _, _ := strings.Cut(s, "/")
	return len(owner) <= MaxOwnerLen
}

// DefaultStatePrefix is the state bucket's name prefix when config does not
// set one. It is the schema's default and the one place it is spelt.
const DefaultStatePrefix = "rdk-terraform-state"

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
			{Name: "repository", Type: schema.StringType, MaxLen: MaxOwnerLen + 1 + 100,
				Pattern:     repositoryPattern,
				PatternHint: "a GitHub owner and repository name joined by a slash, such as acme-org/acme",
				Description: "The GitHub repository that deploys this project, as owner/name. The deployment roles' trust policies name it, so it is required once an environment exists. It must match GitHub's capitalisation exactly: GitHub puts the repository's real case in the token it presents, and the trust policy compares it case-sensitively. rdk init fills it in from the git remote when that is a GitHub URL. The names are part of GitHub's immutable OIDC subject, so after the repository is renamed or transferred, update this and deploy the roles stacks again.",
				Example:     "acme-org/acme"},
			{Name: "repository_id", Type: schema.StringType, RejectNumber: true,
				Pattern:     idPattern,
				PatternHint: "GitHub's numeric repository id, written in quotes",
				Description: "GitHub's numeric id of the repository, in quotes. GitHub's immutable OIDC subjects name the repository and its owner by id as well as by name, and the deployment roles trust exactly that form, so it is required once an environment exists. Look it up with: gh api repos/<owner>/<name> --jq .id. rdk init fills it in when it can.",
				Example:     `"1508062318"`},
			{Name: "repository_owner_id", Type: schema.StringType, RejectNumber: true,
				Pattern:     idPattern,
				PatternHint: "GitHub's numeric owner id, written in quotes",
				Description: "GitHub's numeric id of the repository's owner (the user or organisation), in quotes, for the same immutable OIDC subjects as repository_id. Look it up with: gh api repos/<owner>/<name> --jq .owner.id. rdk init fills it in when it can.",
				Example:     `"41766555"`},
			{Name: "state", Type: schema.ObjectType,
				Description: "Where Terraform state lives. Every setting has a default, so the block can be left out.",
				Example:     "{ prefix: rdk-terraform-state, profile: standard }",
				Fields: []schema.Field{
					{Name: "prefix", Type: schema.IdentifierType, Default: DefaultStatePrefix,
						Description: "The start of the state bucket's name, a resource name. The bucket is <prefix>-<account>-<region>-an, which must fit in 63 characters, so a longer prefix may not fit in every region.",
						Example:     "rdk-terraform-state"},
					{Name: "profile", Type: schema.StringType, Choices: []string{DefaultStateProfile}, Default: DefaultStateProfile,
						Description: "How the state bucket is configured. standard is versioned and encrypted with public access blocked, and expires old versions after 90 days.",
						Example:     "standard"},
				}},
		},
		Validate: validate,
	}
}

// validate checks what the repository pattern cannot: the owner's length.
func validate(attrs map[string]any) *schema.FieldError {
	owner, _, _ := strings.Cut(Repository(attrs), "/")
	if len(owner) > MaxOwnerLen {
		return &schema.FieldError{
			Code:    diag.CodeFieldBadFormat,
			Field:   "repository",
			Summary: fmt.Sprintf("field \"repository\" has an owner of %d characters; GitHub allows at most %d", len(owner), MaxOwnerLen),
			Hint:    "example: acme-org/acme",
		}
	}
	return nil
}

// Repository returns the validated config attrs' GitHub repository
// (owner/name), or "" when none is set.
func Repository(attrs map[string]any) string {
	r, _ := attrs["repository"].(string)
	return r
}

// RepositoryID returns the validated config attrs' GitHub repository id, or ""
// when none is set.
func RepositoryID(attrs map[string]any) string {
	r, _ := attrs["repository_id"].(string)
	return r
}

// RepositoryOwnerID returns the validated config attrs' GitHub owner id, or ""
// when none is set.
func RepositoryOwnerID(attrs map[string]any) string {
	r, _ := attrs["repository_owner_id"].(string)
	return r
}

// StatePrefix returns the validated config attrs' state bucket prefix. Parse
// applies the default, so it is set for any attrs parse produced; a map built
// by hand gets the default here rather than an empty name.
func StatePrefix(attrs map[string]any) string {
	state, _ := attrs["state"].(map[string]any)
	if p, ok := state["prefix"].(string); ok && p != "" {
		return p
	}
	return DefaultStatePrefix
}

// DefaultStateProfile is the state bucket's profile when config does not set
// one. It is the schema's default and the one place it is spelt.
const DefaultStateProfile = "standard"

// StateProfile returns the validated config attrs' state bucket profile, with
// the same default handling as StatePrefix.
func StateProfile(attrs map[string]any) string {
	state, _ := attrs["state"].(map[string]any)
	if p, ok := state["profile"].(string); ok && p != "" {
		return p
	}
	return DefaultStateProfile
}
