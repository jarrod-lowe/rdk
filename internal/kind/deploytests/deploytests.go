// Package deploytests is the deploy-tests resource kind: tests in Go that the pipeline runs
// against each environment after it has deployed it (DD-45). It makes the role that the tests
// sign their requests with, the code that sends the requests, and once, a file with working
// tests for each call. The pipeline's part is in package pipeline.
package deploytests

import (
	"embed"
	"fmt"
	"go/token"
	"io/fs"
	"regexp"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/codecheck"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/externalapi"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

// Name is the kind's name.
const Name = "deploy-tests"

// Kind is the deploy-tests resource kind.
type Kind struct {
	module fs.FS
}

// New returns the deploy-tests kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: sub}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return Name }

// CodeChecks lists the checks for the Go code that the tests are.
func (Kind) CodeChecks() []codecheck.Name {
	return []codecheck.Name{codecheck.GoTest, codecheck.GoLint, codecheck.GoVuln}
}

// Schema returns the deploy-tests kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: Name,
		Description: "Tests in Go that the pipeline runs against each environment after it has deployed it. If they fail in a development or stage environment, production is not deployed. " +
			"`connections:` to an http-api, or an external-api, names the calls that they may make. rdk writes a file with working tests for each call to deploy-tests/<name>/, once, and it is yours from then on.",
		Validate: validate,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the name of the tests' role from it, and it is the directory deploy-tests/<name>/ and the Terraform module label always.",
				Example:     "smoke"},
			{Name: "description", Type: schema.StringType, Required: true, MaxLen: 256,
				Description: "What these tests check, at most 256 characters; feeds generated documentation.",
				Example:     "Checks that the API answers after each deploy"},
		},
	}
}

// namePattern is a lambda's, for the same reasons: the name is also a role's, a Go package
// and a directory.
var namePattern = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,30}[a-z0-9])?$`)

// notPackages are the names that a package of tests cannot have: Go gives some a meaning of
// their own, and the tests that rdk writes import packages with the others.
var notPackages = []string{"deploytest", "internal", "main", "testdata", "testing", "url", "vendor"}

func validate(attrs map[string]any) *schema.FieldError {
	name, _ := attrs["name"].(string)
	pkg := packageOf(name)
	if namePattern.MatchString(name) && !token.IsKeyword(pkg) && !slices.Contains(notPackages, pkg) {
		return nil
	}
	return &schema.FieldError{Code: diag.CodeBadDeployTestsName, Field: "name",
		Summary: fmt.Sprintf("the name %q must be 1 to 32 lowercase letters, digits or dashes, starting with a letter, and, without its dashes, neither a Go keyword nor one of %s", name, strings.Join(notPackages, ", ")),
		Hint:    "the name is the role's, the Go package and the directory deploy-tests/<name>/; e.g. smoke"}
}

// packageOf is the Go package of a definition's generated code.
func packageOf(name string) string { return strings.ReplaceAll(name, "-", "") }

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// CreatesRoles marks the module as one that creates an IAM role: the one that the tests use.
func (Kind) CreatesRoles() {}

// TestsDeployments marks the kind as the one whose definitions the pipeline runs.
func (Kind) TestsDeployments() {}

// ModuleCall maps definition attrs to module inputs. Which repository the role trusts is the
// deployment's data, so it is a reference to the variable that the deployment fills, and no
// definition says it.
func (Kind) ModuleCall(map[string]any) (map[string]any, error) {
	return map[string]any{"environment": "${var.environment.name}", "repository": "${var.deployment.repository}"}, nil
}

// NameInputs lists the inputs NameNeeds fills.
func (Kind) NameInputs() []string { return []string{"role_name"} }

// NameNeeds is the role that the tests use.
func (Kind) NameNeeds(_ map[string]any, env naming.Environment) ([]naming.Need, error) {
	role, err := naming.AWS("iam-role", env.Account)
	if err != nil {
		return nil, err
	}
	return []naming.Need{
		{Input: "role_name", Label: "role", Namespace: role, Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 64}},
	}, nil
}

// TargetKinds is what tests can connect to. There is a way to ask only an API whether it works.
func (Kind) TargetKinds() []string { return []string{externalapi.Name, "http-api"} }

// Capabilities lists what tests can receive: policies on their role, and values.
func (Kind) Capabilities() []offer.Capability {
	return []offer.Capability{offer.Principal, offer.KeyValue}
}

// CheckReceived finds nothing wrong: there is no limit on what tests can get, but for a
// policy's, which the target has checked.
func (Kind) CheckReceived(map[string]any, []offer.Rendered, []naming.Environment) []schema.FieldError {
	return nil
}

// DeliveredKey names a value as the environment variable that the tests get it in. All start
// with RDK_API_, as an API called aws-endpoint would otherwise give AWS_ENDPOINT_URL, with
// which every AWS tool would go to the API.
func (Kind) DeliveredKey(target, key string) string {
	return "RDK_API_" + strings.ToUpper(strings.ReplaceAll(target, "-", "_")+"_"+key)
}

// CheckKey takes every key, as each has its prefix and is made from the name of a resource.
func (Kind) CheckKey(string) error { return nil }

// ConnectionInputs maps received effects to the module's policy_statements and values.
func (Kind) ConnectionInputs(effects []offer.Rendered) (map[string]any, error) {
	var statements []map[string]any
	values := map[string]string{}
	for _, r := range effects {
		if p, ok := r.Policy(); ok && len(p.Condition) == 0 {
			statements = append(statements, map[string]any{"effect": p.Effect, "actions": p.Actions, "resources": p.Resources})
		} else if kv, ok := r.Pair(); ok {
			values[kv.Key] = kv.Value
		} else {
			return nil, fmt.Errorf("deploy-tests: %q gives something that tests cannot have", r.Source())
		}
	}
	return map[string]any{"policy_statements": statements, "values": values}, nil
}
