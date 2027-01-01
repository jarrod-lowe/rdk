// Package externaluserpool is the external-user-pool resource kind: a user pool of another project in
// the AWS account, whose test logins this project's tests in a browser may use (DD-63). The other
// project says which projects may, and publishes how to log in. What a test login is, and what the
// tests get of it, is in package userpool, as for a pool of this project's own.
package externaluserpool

import (
	"embed"
	"fmt"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/addresslookup"
	"github.com/jarrod-lowe/rdk/internal/kind/userpool"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

// Name is the kind's name.
const Name = "external-user-pool"

const (
	projectField = "project"
	addressField = "address"
	// loginsInput is the module's list of the test logins to read. WithUses puts it in the
	// attributes: no definition can have the key, as it is not in the schema.
	loginsInput = "test_logins"
)

// Kind is the external-user-pool resource kind.
type Kind struct {
	module fs.FS
}

// New returns the external-user-pool kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: addresslookup.In(sub)}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return Name }

// Schema returns the external-user-pool kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: Name,
		Description: "A user pool of another project in the same AWS account, for this project's tests in a browser. `connections:` of a browser-tests to it name one of its test_logins, as for a user-pool. " +
			"The other project has to name this one in the login's used_by_projects, and to publish the pool. A deployment stops if it does not publish the login.",
		Data: schema.HandlesNoData,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name, which connections use. It is also the Terraform module label.",
				Example:     "people"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "Who logs in there; feeds generated documentation.",
				Example:     "Where the app's people log in"},
			{Name: projectField, Type: schema.IdentifierType, Link: schema.LinkNone, Required: true,
				Description: "The other project's name, as in its rdk/config.yaml.",
				Example:     "acme-core"},
			{Name: addressField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Required: true, Pattern: naming.FlatPattern, PatternHint: "lowercase letters and digits, in words joined by single dashes",
				Description: "The name that the other project publishes the pool under, in its published-addresses.",
				Example:     "login"},
		},
	}
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// ModuleCall says which address of which project it is, and which of its test logins are used. The
// spine adds kind.InputReadPath and kind.InputReadNames.
func (Kind) ModuleCall(attrs map[string]any) (map[string]any, error) {
	return map[string]any{projectField: attrs[projectField], addressField: attrs[addressField], loginsInput: used(attrs)}, nil
}

// used is the test logins that WithUses found, sorted. It is never nil, as Terraform wants a list.
func used(attrs map[string]any) []string {
	logins, _ := attrs[loginsInput].([]string)
	return append([]string{}, logins...)
}

// loginName is what the name of a value can begin with, and what a user-pool can call a test login.
var loginName = regexp.MustCompile(naming.FlatPattern)

// WithUses keeps the test logins that the connections name. One that is no name is left out: the
// check of that connection refuses it.
func (Kind) WithUses(attrs map[string]any, uses []map[string]any) map[string]any {
	var logins []string
	for _, settings := range uses {
		if login := userpool.TestLogin(settings); loginName.MatchString(login) && len(login) <= userpool.MaxTestLoginName {
			logins = append(logins, login)
		}
	}
	slices.Sort(logins)
	out := maps.Clone(attrs)
	out[loginsInput] = slices.Compact(logins)
	return out
}

// Wanted is how to log in with each test login that something here uses.
func (Kind) Wanted(attrs map[string]any) offer.Wanted {
	var out offer.Wanted
	out.Project, _ = attrs[projectField].(string)
	out.Address, _ = attrs[addressField].(string)
	for _, login := range used(attrs) {
		out.Values = append(out.Values, offer.WantedValue{Address: out.Address, Value: userpool.PublishedLogin(login)})
	}
	return out
}

// Offer is one of the pool's test logins.
func (Kind) Offer() offer.Offer {
	return offer.Offer{
		Description: "A login for tests in a browser, as a user-pool gives it. No secret is kept: each run of the tests makes one, gets a token with it, and deletes it. For what else an app needs of the pool, use an external-addresses.",
		Requires:    []offer.Capability{offer.KeyValue, offer.Principal, offer.TestLogin},
		Settings: []schema.Field{
			{Name: userpool.LoginSetting, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Required: true, MaxLen: userpool.MaxTestLoginName,
				Pattern: naming.FlatPattern, PatternHint: "the name of one of the pool's test_logins",
				Description: "The login, by its name in the test_logins of the other project's pool.", Example: "web"},
		},
	}
}

// Edge says what a connection means.
func (Kind) Edge(_, settings map[string]any) offer.Edge { return userpool.Kind{}.Edge(nil, settings) }

// Effects is what a user-pool gives for a test login, of the pool that the module found.
func (Kind) Effects(_ string, _, settings map[string]any, _ []string, _ []offer.Capability) ([]offer.Effect, error) {
	return userpool.LoginEffects(settings, func(login string) (arn, how offer.Value) {
		return offer.RefToEntry("test_logins_arn", login), offer.RefToEntry("test_logins", login)
	}), nil
}

// ExplainNote says what no setting shows.
func (Kind) ExplainNote() string {
	return "A deployment reads how to log in from the other project's environment with the same name. It stops before it changes anything if that is not there,\n" +
		"or if it is not a test login of a pool in this Region. Where the other project has its test logins off, the tests that log in are skipped."
}

// Catalogue is the README's list of other projects' user pools.
func (Kind) Catalogue() (title, item, text string) {
	return "User pools of other projects", "user pool", "Tests in a browser log in to these. Each deployment reads how from the other project's environment with\n" +
		"the same name, in SSM Parameter Store. If that is not there, the plan stops, with the names that it\n" +
		"looked for. The other project says in `used_by_projects` who may use a test login."
}

// CatalogueItem is what the README says of one definition.
func (k Kind) CatalogueItem(attrs map[string]any) []schema.Fact {
	w := k.Wanted(attrs)
	out := []schema.Fact{{Name: "Project", Value: w.Project, Code: true}, {Name: "Address", Value: w.Address, Code: true}}
	if logins := used(attrs); len(logins) > 0 {
		out = append(out, schema.Fact{Name: "Test logins used here", Value: strings.Join(logins, ", "), Code: true})
	}
	return out
}

// CheckConnection finds nothing more wrong: only a deployment sees which test logins there are.
func (Kind) CheckConnection(_ string, attrs, settings map[string]any, _ []offer.Capability) *schema.FieldError {
	if login := userpool.TestLogin(settings); !slices.Contains(used(attrs), login) {
		return &schema.FieldError{Code: diag.CodeInternal, Summary: fmt.Sprintf("the test login %q was not looked for", login), Hint: "this is an rdk bug: report it"}
	}
	return nil
}
