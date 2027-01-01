// Package dnszone is the dns-zone resource kind: a domain that others ask for names in (DD-55). It
// makes no zone. What the zone is in each environment is in the deployment file. Its module makes
// every record of the names, with a provider of its own.
package dnszone

import (
	"embed"
	"fmt"
	"io/fs"

	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

// nameSetting is the setting of a connection: the name that it asks for.
const nameSetting = "name"

// Kind is the dns-zone resource kind.
type Kind struct {
	module fs.FS
}

// New returns the dns-zone kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: sub}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return "dns-zone" }

// Schema returns the dns-zone kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: "dns-zone",
		Description: "A domain that other definitions ask for names in, with a connection. A name comes with its certificate. " +
			"What the domain is, and where its DNS zone is, can differ by environment, so the deployment file says that, under dns_zones. rdk makes no zone.",
		Data: schema.HandlesNoData,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name. The deployment file says under this name what the zone is in each environment, and it is the Terraform module label.",
				Example:     "main"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What the domain is for; feeds generated documentation.",
				Example:     "Where our names live"},
		},
	}
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// ModuleCall gives no inputs: all come from the deployment and from who asks for a name, which the
// spine knows.
func (Kind) ModuleCall(map[string]any) (map[string]any, error) { return map[string]any{}, nil }

// Offer describes what a connection to a zone gives: one name.
func (Kind) Offer() offer.Offer {
	return offer.Offer{
		Description: "A domain name, with its certificate and its DNS records. Where the deployment file says that the zone has no domain, AWS's own address stays.",
		Requires:    []offer.Capability{offer.DomainName},
		Settings: []schema.Field{
			{Name: nameSetting, Type: schema.IdentifierType, Link: schema.LinkNone, Required: true, MaxLen: 63, // of one part of a domain name
				Description: "The name to ask for. The full name is this, a dot and the zone's domain, unless the deployment file gives another under names.",
				Example:     "login"},
		},
	}
}

// AskedName is the name that a connection with these settings asks for.
func (Kind) AskedName(settings map[string]any) string {
	name, _ := settings[nameSetting].(string)
	return name
}

// Edge says what a connection means.
func (Kind) Edge(_, _ map[string]any) offer.Edge {
	return offer.Edge{Type: "domain-name", Description: "has a name in", Data: offer.DataToConsumer, Carries: offer.CarriesNoData}
}

// Effects is the name, which is empty where the zone has no domain.
func (k Kind) Effects(_ string, _, settings map[string]any, _ []string, _ []offer.Capability) ([]offer.Effect, error) {
	entry := func(output string) offer.Value {
		return offer.RefTo(fmt.Sprintf("%s[%q]", output, k.AskedName(settings)), "")
	}
	return []offer.Effect{offer.DomainEffect(offer.Domain{Name: entry("names"), Proof: entry("proved"), Sites: offer.RefTo("sites", "")})}, nil
}

// Catalogue is the README's list of zones.
func (Kind) Catalogue() (title, item, text string) { return "Domains", "domain", catalogueText }

// CatalogueItem has nothing to add: the names are with the connections.
func (Kind) CatalogueItem(map[string]any) []schema.Fact { return nil }

const catalogueText = "Each gives names to what asks for one, a user pool, a CDN or an API, with a certificate. The deployment file says what it is in each\n" +
	"environment, under `dns_zones`: a zone in the environment's account, a zone reached by two roles, or no domain.\n" +
	"rdk makes the records of its names, and never makes, changes or deletes a zone.\n\n" +
	"A full name is the name asked for, a dot and the domain, or the one under `names`. The deployment's JSON has\n" +
	"them all, under `dns_zones`.\n\n" +
	"A name's certificate is renewed only while the record that proves it is there, a `CNAME` whose name starts with\n" +
	"`_`. So leave it alone.\n\n" +
	"To remove a zone's definition, first remove what asks it for names, and deploy that to every environment. Until its\n" +
	"records are gone, Terraform needs the definition to delete them, and refuses a plan without it."
