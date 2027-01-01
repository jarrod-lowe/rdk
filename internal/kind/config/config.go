// Package config is the global-configuration kind. It carries a schema (so it
// is validated and projectable, DD-13) but produces no module: config is not a
// deployable resource, so it implements kind.Kind, not kind.Resource.
//
// It holds the project's name and nothing that is one deployment's own: the
// repository, its ids and the state bucket's settings are in the deployment
// file (rdk/deployments/<host>/<owner>/<repo>.yaml), and the fields that used to
// be here say where they went (see moved).
package config

import (
	"fmt"

	"github.com/jarrod-lowe/rdk/internal/codecheck"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/ghrepo"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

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

// CodeChecks lists the checks that suit every repository, as each has a config.
func (Kind) CodeChecks() []codecheck.Name {
	return []codecheck.Name{codecheck.Secrets, codecheck.Markdown}
}

// Schema returns the config kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name:        "config",
		Description: "Global repository configuration. Exactly one config definition is required. It holds only what is shared by every deployment of the definitions; where a deployment runs (its repository, account numbers, regions, reviewers and state bucket prefix) is in its deployment file, rdk/deployments/<host>/<owner>/<repo>.yaml.",
		Data:        schema.HandlesNoData,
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
		Moved: moved,
	}
}

// deploymentFile is the shape of a deployment file's path, for messages.
const deploymentFile = "rdk/deployments/<host>/<owner>/<repo>.yaml"

// moved reports each field config used to have that is now in a deployment
// file, in alphabetical order, saying where it went. The repository is the
// deployment file's own path, so when the old value is a valid owner/name the
// message gives the exact path to create; any other value is not echoed.
func moved(doc map[string]any) []schema.FieldError {
	var out []schema.FieldError
	add := func(field, summary, hint string) {
		out = append(out, schema.FieldError{Code: diag.CodeFieldMoved, Field: field, Summary: summary, Hint: hint})
	}
	for _, field := range []string{"repository", "repository_id", "repository_owner_id", "state"} {
		v, present := doc[field]
		if !present {
			continue
		}
		switch field {
		case "repository":
			path := deploymentFile
			if s, ok := v.(string); ok && ghrepo.ValidRepository(s) {
				path = "rdk/deployments/github.com/" + s + ".yaml"
			}
			add(field, fmt.Sprintf("field %q has moved: the repository is now the path of its deployment file, %s, so config.yaml no longer holds it", field, path),
				fmt.Sprintf("create %s (in the repository's exact capitalisation, as GitHub shows it) and remove repository from config.yaml", path))
		case "repository_id":
			add(field, fmt.Sprintf("field %q has moved to github.repository_id in the deployment file %s", field, deploymentFile),
				"write it there, in quotes, and remove it from config.yaml")
		case "repository_owner_id":
			add(field, fmt.Sprintf("field %q has moved to github.owner_id in the deployment file %s", field, deploymentFile),
				"write it there, in quotes, and remove it from config.yaml")
		case "state":
			add(field, fmt.Sprintf("field %q has moved to the deployment file %s: state.prefix is aws.state_prefix and state.profile is aws.state_profile", field, deploymentFile),
				"write them there, and remove state from config.yaml")
		}
	}
	return out
}
