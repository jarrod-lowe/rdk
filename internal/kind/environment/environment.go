// Package environment is the environment kind: a deployment target (the name
// of an account, with a type that later drives policy and pipeline gating).
// Like config it carries a schema but produces no module, so it implements
// kind.Kind and not kind.Resource; it also cannot be connected to or from. Its
// name shares the namespace of resources, so an environment and a resource
// cannot have the same name.
//
// An environment is a definition, so it holds nothing that is one deployment's
// own: the account's number, the region and the reviewers are in the
// deployment file (rdk/deployments/<host>/<owner>/<repo>.yaml). The fields that
// used to be here say where they went (see moved).
package environment

import (
	"fmt"
	"regexp"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// MaxNameLen is the longest environment name. Names are built as
// <project>-<env>-<resource> under limits as low as 63 characters (S3
// buckets), so the environment gets few; 8 fits prod, stage, dev, sandbox.
const MaxNameLen = 8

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
		Description: "A deployment target: the name of an AWS account, and the kind of use it is for. The same resources are deployed to every environment. Which AWS account the name is, and the region, are each deployment's own, in its deployment file.",
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true, MaxLen: MaxNameLen,
				Description: "Environment name, a resource name of at most 8 characters: lowercase letters, digits and dashes, starting with a letter and not ending with a dash. It becomes part of every physical name, and cannot be shared with a resource or be `default`, Terraform's own workspace.",
				Example:     "stage"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this environment is for.",
				Example:     "Pre-production; deploys on merge"},
			{Name: "type", Type: schema.StringType, Required: true,
				Choices:     []string{naming.TypeDev, naming.TypeStage, naming.TypeProd},
				Description: "The kind of use: dev, stage or prod. A prod environment is deployed last, after its reviewers approve. It is not the name: prod-eu and prod-us can both have the type prod.",
				Example:     "stage"},
			{Name: "account", Type: schema.IdentifierType, Required: true,
				Description: "The name of the AWS account this environment deploys to, a resource name such as workloads-dev. Several environments may share one, and one account name is one directory of bootstrap files. The account's 12-digit number is not here: each deployment file gives it, under aws.accounts, so a copy of this repository can use its own accounts. The provider refuses to apply this environment to any other account.",
				Example:     "workloads-dev"},
		},
		Moved: moved,
	}
}

// deploymentFile is the shape of a deployment file's path, for messages.
const deploymentFile = "rdk/deployments/<host>/<owner>/<repo>.yaml"

var accountNumberRE = regexp.MustCompile(`^[0-9]{12}$`)

// OldTypes are what two of the types were called before v0.3, and their names now.
var OldTypes = map[string]string{"development": naming.TypeDev, "production": naming.TypeProd}

// moved reports a type's old name, and what an environment definition holds that is
// now in a deployment file: its region, its reviewers, and an account that is still a
// number (a YAML number of any kind, or 12 digits in quotes). The number is
// never echoed.
func moved(doc map[string]any) []schema.FieldError {
	var out []schema.FieldError
	add := func(field, summary, hint string) {
		out = append(out, schema.FieldError{Code: diag.CodeFieldMoved, Field: field, Summary: summary, Hint: hint})
	}
	if v, ok := doc["type"].(string); ok && OldTypes[v] != "" {
		out = append(out, schema.FieldError{Code: diag.CodeOldEnvironmentType, Field: "type",
			Summary: fmt.Sprintf("the type %q is now called %q", v, OldTypes[v]),
			Hint:    fmt.Sprintf("write type: %s. Nothing that is deployed changes", OldTypes[v])})
	}
	if v, ok := doc["account"]; ok && isAccountNumber(v) {
		add("account", fmt.Sprintf("field \"account\" is an account number, which has moved: the number is now aws.accounts.<name> in the deployment file %s, and account names it", deploymentFile),
			"choose a name for the account, such as workloads-dev; write account: <name> here and aws.accounts.<name>: \"<12-digit number>\" in the deployment file")
	}
	if _, ok := doc["region"]; ok {
		add("region", fmt.Sprintf("field \"region\" has moved to environments.<env>.region in the deployment file %s, so each deployment can choose its own", deploymentFile),
			"write region: <region> under the environment's name in environments, and remove it from this definition")
	}
	if _, ok := doc["reviewers"]; ok {
		add("reviewers", fmt.Sprintf("field \"reviewers\" has moved to environments.<env>.reviewers in the deployment file %s, because a copy has its own people", deploymentFile),
			"write reviewers: [...] under the environment's name in environments, and remove it from this definition")
	}
	return out
}

// isAccountNumber reports whether v is what the account field used to hold:
// any number, or a string of exactly 12 digits.
func isAccountNumber(v any) bool {
	switch n := v.(type) {
	case int, int64, uint64, float64:
		return true
	case string:
		return accountNumberRE.MatchString(n)
	}
	return false
}

// FromAttrs builds the naming view of a parsed environment definition's
// attrs: its name and type and the name of its account. They have been
// validated against the schema, so every field is a string. The account's
// number and the region are a deployment's, so they are not set.
func FromAttrs(attrs map[string]any) naming.Environment {
	s := func(k string) string { v, _ := attrs[k].(string); return v }
	return naming.Environment{Name: s("name"), Type: s("type"), Account: s("account")}
}
