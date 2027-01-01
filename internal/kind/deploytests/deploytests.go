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
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/codecheck"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/externalapi"
	"github.com/jarrod-lowe/rdk/internal/kind/httpapi"
	"github.com/jarrod-lowe/rdk/internal/kind/userpool"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/openapi"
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
			"`connections:` to an http-api, or an external-api, names the calls that they may make. For calls that take a login token, another to a user-pool names one of its test_logins. A call that is open to anyone needs no leave, and its test sends a request that nobody signed. rdk writes a file with working tests for each call to deploy-tests/<name>/, once, and it is yours from then on.",
		Validate: validate,
		Data:     schema.HandlesData,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the name of the tests' role from it, and it is the directory deploy-tests/<name>/ and the Terraform module label always.",
				Example:     "smoke"},
			{Name: "description", Type: schema.StringType, Required: true, MaxLen: 256,
				Description: "What these tests check, at most 256 characters; feeds generated documentation.",
				Example:     "Checks that the API answers after each deploy"},
			schema.DataClassificationField(),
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
	return CheckName(attrs, Dir, diag.CodeBadDeployTestsName)
}

// CheckName refuses a name that a package of tests in a directory of dir cannot have.
func CheckName(attrs map[string]any, dir, code string) *schema.FieldError {
	name, _ := attrs["name"].(string)
	pkg := packageOf(name)
	if namePattern.MatchString(name) && !token.IsKeyword(pkg) && !slices.Contains(notPackages, pkg) {
		return nil
	}
	return &schema.FieldError{Code: code, Field: "name",
		Summary: fmt.Sprintf("the name %q must be 1 to 32 lowercase letters, digits or dashes, starting with a letter, and, without its dashes, neither a Go keyword nor one of %s", name, strings.Join(notPackages, ", ")),
		Hint:    "the name is the role's, the Go package and the directory " + dir + "/<name>/; e.g. smoke"}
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

// SiteKind is the kind of a site, which scheduled tests can connect to, and those of a deployment cannot.
const SiteKind = "cdn"

// The kinds that tests can connect to. There is a way to ask only an API whether it works, and
// a user pool gives a login to ask it with.
const (
	apiKind  = "http-api"
	poolKind = "user-pool"
)

// TargetKinds is those kinds.
func (Kind) TargetKinds() []string { return []string{externalapi.Name, apiKind, poolKind} }

// NamesItsCalls marks that each call is a connection, so that a test login carries no data of its own.
func (Kind) NamesItsCalls() {}

// NeedsConnection marks a definition without one as a mistake.
func (Kind) NeedsConnection() {}

// Capabilities lists what tests can receive: policies on their role, values, and a login of
// their own.
func (Kind) Capabilities() []offer.Capability {
	return []offer.Capability{offer.Principal, offer.KeyValue, offer.TestLogin}
}

// CheckLinks refuses a login with no call to make with it, and a call that takes a login token which no
// test login of the definition's would have.
func (Kind) CheckLinks(links []emit.Connected) *schema.FieldError {
	var pools []emit.Connected
	apis, sites := 0, 0
	for _, l := range links {
		switch l.Kind {
		case poolKind:
			pools = append(pools, l)
		case SiteKind:
			sites++
		default:
			apis++
		}
	}
	if apis == 0 && len(pools) > 0 && sites > 0 {
		return &schema.FieldError{Code: diag.CodeConnectionNoCalls, Field: "connections." + pools[0].Target,
			Summary: "the connections name a login and no call to make with it, and a visit to a site uses none",
			Hint:    "remove the connection to " + pools[0].Target + ", or connect to an " + apiKind + " too, with the calls to test"}
	}
	if apis == 0 && sites == 0 {
		return &schema.FieldError{Code: diag.CodeConnectionNoCalls, Field: "connections",
			Summary: "the connections name a login and no call to make with it, so there is nothing to test",
			Hint:    "connect to an " + apiKind + " too, with the calls to test"}
	}
	for _, l := range links {
		if l.Kind != apiKind {
			continue
		}
		api, err := httpapi.Kind{}.API(l.Attrs)
		var calls []openapi.Call
		if err == nil {
			calls, err = api.Named(l.Settings)
		}
		if err != nil {
			return &schema.FieldError{Code: diag.CodeInternal, Field: "connections." + l.Target, Summary: err.Error(), Hint: "this is an rdk bug: report it"}
		}
		for _, c := range calls {
			if c.Auth.Check != openapi.AuthToken || slices.ContainsFunc(pools, func(p emit.Connected) bool {
				return p.Target == c.Auth.Pool && slices.Contains(userpool.TestLoginScopes(p.Attrs, p.Settings), c.Auth.Scope)
			}) {
				continue
			}
			return &schema.FieldError{Code: diag.CodeConnectionTestLoginMissing, Field: "connections." + l.Target,
				Summary: fmt.Sprintf("the call %q of %q takes a login token of %q with the scope %q, and no connection gives these tests a login that has it", c.OperationID, l.Target, c.Auth.Pool, c.Auth.Scope),
				Hint:    fmt.Sprintf("connect to %s: [{ test_login: <name> }], one of its test_logins with the scope %s; or do not name the call", c.Auth.Pool, c.Auth.Scope)}
		}
	}
	return nil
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

// SiteVariable is the environment variable that tests get a site's address in. Nothing else gives a name
// that starts so.
func SiteVariable(target string) string {
	return "RDK_SITE_" + strings.ToUpper(strings.ReplaceAll(target, "-", "_")) + "_URL"
}

// CheckKey takes every key, as each has its prefix and is made from the name of a resource.
func (Kind) CheckKey(string) error { return nil }

// ConnectionInputs maps received effects to the module's policy_statements and values.
func (Kind) ConnectionInputs(effects []offer.Rendered) (map[string]any, error) {
	statements := []map[string]any{} // never null: calls that anyone may make need none
	values := map[string]string{}
	for _, r := range effects {
		if p, ok := r.Policy(); ok && len(p.Condition) == 0 {
			s := map[string]any{"effect": p.Effect, "actions": p.Actions, "resources": p.Resources}
			// Two test logins of one pool need the same.
			if !slices.ContainsFunc(statements, func(have map[string]any) bool { return reflect.DeepEqual(have, s) }) {
				statements = append(statements, s)
			}
		} else if kv, ok := r.Pair(); ok {
			values[kv.Key] = kv.Value
		} else {
			return nil, fmt.Errorf("%q gives something that tests cannot have", r.Source())
		}
	}
	return map[string]any{"policy_statements": statements, "values": values}, nil
}

// OnGitHub is where the data of tests is, in words: see schema.DataPlace.
const OnGitHub = "goes to GitHub's machines, which can be anywhere"

// DataHandled says that what the tests see is on GitHub's machines. They only call others, which say their own TLS.
func (Kind) DataHandled(map[string]any, schema.DataIn) schema.DataHandled {
	return schema.DataHandled{Places: []schema.DataPlace{{Worldwide: OnGitHub}}, OldestTLS: schema.TLSNoWayIn, AtRest: schema.AtRestNothing}
}
