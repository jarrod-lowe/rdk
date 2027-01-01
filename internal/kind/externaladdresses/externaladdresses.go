// Package externaladdresses is the external-addresses resource kind: the addresses that another
// project in the AWS account publishes, for this project's functions and modules (DD-43).
package externaladdresses

import (
	"embed"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/addresslookup"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

// Kind is the external-addresses resource kind.
type Kind struct {
	module fs.FS
}

// New returns the external-addresses kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: addresslookup.In(sub)}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return "external-addresses" }

const (
	projectField   = "project"
	addressesField = "addresses"

	nameHint = "lowercase letters and digits, in words joined by single dashes"
)

// Schema returns the external-addresses kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: "external-addresses",
		Description: "The addresses that another project in the same AWS account publishes, for this project's functions and modules. A deployment reads those of its own environment's name. " +
			"One that is not published yet is an empty text, and the deployment warns of it.",
		Validate: validate,
		Data:     schema.HandlesNoData,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name, which connections use. It is also the Terraform module label, and the start of each variable that a function gets: core gives CORE_API_URL.",
				Example:     "core"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What the other project's addresses are for here; feeds generated documentation.",
				Example:     "The mail service's API"},
			{Name: projectField, Type: schema.IdentifierType, Link: schema.LinkNone, Required: true,
				Description: "The other project's name, as in its rdk/config.yaml. One definition has all that is read from one project.",
				Example:     "jmail-core"},
			{Name: addressesField, Type: schema.MapType, LessSafe: schema.NoneLessSafe, Required: true,
				Description: "What to read: the values wanted of each address, by the names that the other project gave them.",
				Example:     "{ api: [url, arn] }",
				KeyPattern:  naming.FlatPattern, KeyPatternHint: nameHint,
				Item: &schema.Field{Type: schema.ListType, Unique: true, NotEmpty: true,
					Description: "The values wanted of this address.",
					Example:     "[url, arn]",
					Item: &schema.Field{Type: schema.StringType, Pattern: naming.FlatPattern, PatternHint: nameHint,
						Description: "The name of one value.",
						Example:     "url"}}},
		},
	}
}

func validate(attrs map[string]any) *schema.FieldError {
	values := Kind{}.Wanted(attrs).Values
	if len(values) == 0 {
		return &schema.FieldError{Code: diag.CodeEmptyField, Field: addressesField,
			Summary: fmt.Sprintf("%q names nothing to read", addressesField),
			Hint:    "add an address with the values that you want of it, such as { api: [url] }, or remove the file"}
	}
	first := map[string]offer.WantedValue{}
	for _, v := range values {
		key := offer.AddressKey(v.Address, v.Value)
		if have, clash := first[key]; clash {
			return &schema.FieldError{Code: diag.CodeAddressVariableClash, Field: addressesField + "." + v.Address,
				Summary: fmt.Sprintf("%q of the address %q and %q of the address %q would be one variable, ending in %s", have.Value, have.Address, v.Value, v.Address, strings.ToUpper(key)),
				Hint:    "read only one of them, or have the other project rename one"}
		}
		first[key] = v
	}
	return nil
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// ModuleCall gives the module the other project's name, for its messages. The spine gives it
// kind.InputReadPath and kind.InputReadNames.
func (Kind) ModuleCall(attrs map[string]any) (map[string]any, error) {
	return map[string]any{projectField: attrs[projectField]}, nil
}

// Wanted is the values to read, sorted by address and value.
func (Kind) Wanted(attrs map[string]any) offer.Wanted {
	var out offer.Wanted
	out.Project, _ = attrs[projectField].(string)
	addresses, _ := attrs[addressesField].(map[string]any)
	for _, address := range slices.Sorted(maps.Keys(addresses)) {
		values, _ := addresses[address].([]string)
		for _, v := range slices.Sorted(slices.Values(values)) {
			out.Values = append(out.Values, offer.WantedValue{Address: address, Value: v})
		}
	}
	return out
}

// Offer is the addresses. There is nothing to choose.
func (Kind) Offer() offer.Offer {
	return offer.Offer{
		Description: "The addresses, as text that is empty while the other project has not published it. It gives no permission to call anything.",
		Requires:    []offer.Capability{offer.KeyValue},
	}
}

// Edge says what a connection means: the consumer learns the addresses.
func (Kind) Edge(_, _ map[string]any) offer.Edge {
	return offer.Edge{Type: "addresses", Description: "gets the addresses of", Data: offer.DataToConsumer, Carries: offer.CarriesNoData}
}

// Effects gives the consumer each address. Its length is not known: rdk has not seen it, and it
// is empty at first. The most that it can be (512) would make a few addresses look
// too large for a function's variables.
func (k Kind) Effects(_ string, attrs, _ map[string]any, _ []string, _ []offer.Capability) ([]offer.Effect, error) {
	var out []offer.Effect
	for _, v := range k.Wanted(attrs).Values {
		out = append(out, offer.Pair(offer.AddressKey(v.Address, v.Value), offer.RefToEntry("values", offer.AddressInput(v.Address, v.Value)), offer.UnknownLength()))
	}
	return out, nil
}

// Catalogue is the README's list of what is read of other projects.
func (Kind) Catalogue() (title, item, text string) {
	return "Addresses of other projects", "addresses", "Each deployment reads these from the other project's environment with the same name, in SSM\n" +
		"Parameter Store. One that is not published is an empty text, and the plan and the deployment\n" +
		"warn of it, with the name that they looked for."
}

// CatalogueItem is what the README says of one definition.
func (k Kind) CatalogueItem(attrs map[string]any) []schema.Fact {
	w := k.Wanted(attrs)
	out := []schema.Fact{{Name: "Project", Value: w.Project, Code: true}}
	var values []string
	for i, v := range w.Values {
		values = append(values, v.Value)
		if i+1 == len(w.Values) || w.Values[i+1].Address != v.Address {
			out = append(out, schema.Fact{Name: "Address " + v.Address, Value: strings.Join(values, ", ")})
			values = nil
		}
	}
	return out
}
