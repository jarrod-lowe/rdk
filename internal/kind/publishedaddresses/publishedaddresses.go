// Package publishedaddresses is the published-addresses resource kind: the addresses of a
// project's entry points, kept where the other projects of the AWS account can read them (DD-43).
package publishedaddresses

import (
	"embed"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

// Kind is the published-addresses resource kind.
type Kind struct {
	module fs.FS
}

// New returns the published-addresses kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: sub}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return "published-addresses" }

const (
	addressesField = "addresses"
	targetField    = "target"
	valuesField    = "values"

	nameHint = "lowercase letters and digits, in words joined by single dashes"
)

// Schema returns the published-addresses kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: "published-addresses",
		Description: "The addresses of this project's entry points, for other projects in the same AWS account to find. Each is kept as plain text in SSM Parameter Store, " +
			"in each environment, and the projects read the one of the environment with the same name (kind: external-addresses). It lets nobody call anything.",
		Validate: validate,
		Data:     schema.HandlesNoData,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name, for this repository only. Neither other projects nor Terraform's state have it, so an address can move from one definition to another and stay as it is.",
				Example:     "entry-points"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What these addresses are; feeds generated documentation.",
				Example:     "Where the API is"},
			{Name: addressesField, Type: schema.MapType, Required: true,
				Description: "What to publish, by the name that other projects ask for. No two definitions can publish the same name.",
				Example:     "{ raw-email: { target: raw-email, values: { url: endpoint_url } } }",
				KeyPattern:  naming.FlatPattern, KeyPatternHint: nameHint,
				Item: &schema.Field{Type: schema.ObjectType,
					Description: "One address.",
					Example:     "{ target: raw-email, values: { url: endpoint_url } }",
					Fields: []schema.Field{
						{Name: targetField, Type: schema.IdentifierType, Link: schema.LinkNoData, Required: true,
							Description: "The definition that the address is of. It must be an entry point: an http-api, a queue, live-updates, a user-pool, a cdn, or a module of your own (kind: terraform).",
							Example:     "raw-email"},
						{Name: valuesField, Type: schema.MapType, LessSafe: schema.NoneLessSafe,
							Description: "Only for a module of your own, as an http-api and a queue always have url and arn, live-updates have url, host and channels, and a user-pool has issuer, login-url, <client>-client-id for each client, and <login>-test-login for each test login with used_by_projects. The values that the address has, each with the module's output that holds it. " +
								"rdk cannot see what an output holds, so name only those that are addresses: any project in the account can read them, and so can any branch of its repository.",
							Example:    "{ url: endpoint_url, arn: function_arn }",
							KeyPattern: naming.FlatPattern, KeyPatternHint: nameHint,
							Item: &schema.Field{Type: schema.StringType, Pattern: `^[a-z][a-z0-9_]*$`, PatternHint: "the name of one of the module's outputs",
								Description: "One of the outputs that the target's definition declares.",
								Example:     "endpoint_url"}},
					}}},
		},
	}
}

func validate(attrs map[string]any) *schema.FieldError {
	if addresses, _ := attrs[addressesField].(map[string]any); len(addresses) == 0 {
		return &schema.FieldError{Code: diag.CodeEmptyField, Field: addressesField,
			Summary: fmt.Sprintf("%q names nothing to publish", addressesField),
			Hint:    "add an address, such as { raw-email: { target: raw-email, values: { url: endpoint_url } } }, or remove the file"}
	}
	return nil
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// ModuleCall gives the module nothing of its own: the spine calls it once for all the
// definitions, with kind.InputPublished.
func (Kind) ModuleCall(map[string]any) (map[string]any, error) { return map[string]any{}, nil }

// Publications is the addresses, sorted.
func (Kind) Publications(attrs map[string]any) []offer.Publication {
	addresses, _ := attrs[addressesField].(map[string]any)
	var out []offer.Publication
	for _, name := range slices.Sorted(maps.Keys(addresses)) {
		fields, _ := addresses[name].(map[string]any)
		p := offer.Publication{Address: name}
		p.Target, _ = fields[targetField].(string)
		if values, ok := fields[valuesField].(map[string]any); ok {
			p.Values = map[string]string{}
			for v, output := range values {
				p.Values[v], _ = output.(string)
			}
		}
		out = append(out, p)
	}
	return out
}

// Catalogue is the README's list of what is published.
func (Kind) Catalogue() (title, item, text string) {
	return "Addresses for other projects", "addresses", "Each environment publishes these in SSM Parameter Store, as plain text. Every project of\n" +
		"rdk's in the same AWS account may read them in its environment with the same name. That lets\n" +
		"it find them, and not call them."
}

// CatalogueItem is what the README says of one definition.
func (k Kind) CatalogueItem(attrs map[string]any) []schema.Fact {
	var out []schema.Fact
	for _, p := range k.Publications(attrs) {
		value := "of " + p.Target
		if len(p.Values) > 0 {
			value += ", with " + strings.Join(slices.Sorted(maps.Keys(p.Values)), ", ")
		}
		out = append(out, schema.Fact{Name: "Address " + p.Address, Value: value})
	}
	return out
}
