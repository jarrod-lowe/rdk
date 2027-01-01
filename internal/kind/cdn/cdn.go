// Package cdn is the cdn resource kind: a CloudFront distribution that serves the files of one
// bucket over HTTPS, on CloudFront's Free plan unless a policy says otherwise (DD-54), at a name of
// its own if a dns-zone gives it one (DD-66). It connects to both: see connects.go.
package cdn

import (
	"embed"
	"fmt"
	"io/fs"

	"github.com/jarrod-lowe/rdk/internal/kind/alarm"
	"github.com/jarrod-lowe/rdk/internal/kind/cdnnumbers"
	"github.com/jarrod-lowe/rdk/internal/kind/helper"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

const (
	unknownField    = "unknown_paths"
	planField       = "plan"
	requestsField   = "requests_per_address"
	protectionField = "deletion_protection"

	notFound  = "not-found"
	startPage = "start-page"
	free      = "free"
	byUse     = "pay-as-you-go"

	// The defaults are also in the module's variables.tf. A test compares the two.
	defaultPlan       = free
	defaultRequests   = 2000
	defaultProtection = true
	defaultErrors     = 5
)

// Kind is the cdn resource kind.
type Kind struct {
	module fs.FS
}

// New returns the cdn kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: sub}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return "cdn" }

// Policies lists the kinds of policy that a CDN accepts.
func (Kind) Policies() []string { return []string{"policy/cdn"} }

func intp(n int) *int { return &n }

// Schema returns the cdn kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: "cdn",
		Description: "A CDN: it serves the files of one bucket to everyone, over HTTPS, from an address of its own (a CloudFront distribution). " +
			"A connection to an s3-bucket says which, and the bucket has to name the CDN too, with served_by. Another to a dns-zone gives the CDN a domain name.",
		Moved:          moved,
		Data:           schema.HandlesData,
		ServesEveryone: true,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name. AWS gives a CDN no name: the naming policy builds those of its parts from this.",
				Example:     "site"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this CDN is for. CloudFront's list shows its first 128 characters. It is also the Purpose tag, where a character that AWS does not take in a tag, such as a comma, is a space, and the end is cut at 256 characters.",
				Example:     "The web app"},
			schema.DataClassificationField(),
			{Name: unknownField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Choices: []string{notFound, startPage}, Default: notFound,
				Description: "What a path gets that is not a file. not-found is a 404. start-page is index.html, for an app that has pages of its own: a path whose last part has a dot, such as a missing script, is still a 404. Default not-found.",
				Example:     startPage},
			{Name: planField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Choices: []string{free, byUse}, RdkDefault: defaultPlan,
				Description: "How the CDN is paid for: free is CloudFront's Free plan, which AWS allows three of in an account, and pay-as-you-go is charged by use, with no hard limit. The default is a policy's, or free.",
				Example:     byUse},
			{Name: requestsField, Type: schema.IntType, LessSafe: schema.NoneLessSafe, Min: intp(10), Max: intp(2_000_000_000), RdkDefault: defaultRequests,
				Description: fmt.Sprintf("The most requests that one address may make in 5 minutes. After that it is refused for a while. It works on the Free plan only, which has a firewall. The default is a policy's, or %d.", defaultRequests),
				Example:     "2000"},
			{Name: protectionField, Type: schema.BoolType, LessSafe: schema.LessSafeIf("deletion-protection-off", false), RdkDefault: defaultProtection,
				Description: "Whether a deployment that would delete the CDN is stopped. Default true. To delete a CDN, set this to false and deploy, and then remove the definition and deploy again. Its address is then gone for good. " +
					"A deployment that would change or remove the domain name of the CDN is stopped too, until this is false.",
				Example: "false"},
			alarm.PolicyField("the CDN", fmt.Sprintf("%d answers in the 500s within 5 minutes", defaultErrors),
				alarm.Count("errors", defaultErrors, "answers in the 500s within 5 minutes")),
		},
	}
}

// MakesAlarms: every CDN has one, for its answers in the 500s.
func (Kind) MakesAlarms(map[string]any) bool { return true }

// ShownOnDashboard marks the module as one that says what the dashboard shows of a CDN.
func (Kind) ShownOnDashboard() {}

// Helper is what the alarm asks for its number, as an alarm cannot look in another Region (DD-65).
func (Kind) Helper() helper.Helper { return cdnnumbers.New() }

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// ModuleCall maps definition attrs to module inputs. What a policy gives comes from
// internal/settings, and the module has rdk's own values for what nobody says.
//
// The bucket's domain name is an output of its module that no other definition may refer to: unlike
// the others it does not wait for the bucket's policy, which names this CDN and so waits for it.
func (Kind) ModuleCall(attrs map[string]any) (map[string]any, error) {
	inputs := map[string]any{}
	if bucket := BucketOf(attrs); bucket != "" {
		inputs["bucket_domain_name"] = "${module." + bucket + ".regional_domain_name}"
	}
	for _, name := range []string{"description", unknownField, planField, requestsField, protectionField} {
		if v, ok := attrs[name]; ok {
			inputs[name] = v
		}
	}
	return inputs, nil
}

// maxName is the longest name that a certificate takes as its main one:
// https://docs.aws.amazon.com/cli/v1/reference/acm/request-certificate.html
const maxName = 64

// DomainUse is what the name has to be. CloudFront wants its certificate in us-east-1, which only one
// partition has.
func (Kind) DomainUse() offer.DomainUse {
	return offer.DomainUse{What: "a site's name", MaxLength: maxName, Partition: "aws", Site: true}
}

// CheckReceived finds nothing wrong: the deployment file has the names, and is checked by itself.
func (Kind) CheckReceived(map[string]any, []offer.Rendered, []naming.Environment) []schema.FieldError {
	return nil
}

// DeliveredKey changes nothing: a CDN gets no key-value data.
func (Kind) DeliveredKey(_, key string) string { return key }

// CheckKey takes every key: see DeliveredKey.
func (Kind) CheckKey(string) error { return nil }

// ConnectionInputs is the site's name. Its address is only given to others once the records of the zone's
// sites are there (Domain.Sites), which are its own and those of others. No record waits for that address.
func (Kind) ConnectionInputs(effects []offer.Rendered) (map[string]any, error) {
	inputs := map[string]any{}
	for _, r := range effects {
		d, ok := r.Domain()
		if !ok || len(inputs) > 0 {
			return nil, fmt.Errorf("cdn: %q gives something other than one domain name", r.Source())
		}
		inputs["domain_name"], inputs["domain_proved"], inputs["domain_reached"] = d.Name, d.Proof, d.Sites
	}
	return inputs, nil
}

// NameInputs lists the inputs NameNeeds fills.
func (Kind) NameInputs() []string {
	return []string{"access_name", "errors_alarm_name", "firewall_name", "function_name"}
}

// NameNeeds is the names of the parts, as a distribution has none. Each is of the whole account,
// in no Region, but for the alarm's. The firewall's is asked for without the Free plan too, so that a change of plan
// brings no surprise, and is the start of a name: AWS takes 128 characters, and Terraform's
// provider adds 26 after a dash. AWS's limits:
// https://docs.aws.amazon.com/cloudfront/latest/APIReference/API_CreateFunction.html
// https://docs.aws.amazon.com/cloudfront/latest/APIReference/API_OriginAccessControlConfig.html
// https://docs.aws.amazon.com/waf/latest/APIReference/API_CreateWebACL.html
func (Kind) NameNeeds(_ map[string]any, env naming.Environment) ([]naming.Need, error) {
	var out []naming.Need
	for _, n := range []struct {
		input, label, service string
		longest               int
	}{
		{"function_name", "CloudFront function", "cloudfront-function", 64},
		{"access_name", "origin access control", "cloudfront-origin-access-control", 64},
		{"firewall_name", "firewall", "wafv2-global-web-acl", 101},
	} {
		ns, err := naming.AWS(n.service, env.Account)
		if err != nil {
			return nil, err
		}
		out = append(out, naming.Need{Input: n.input, Label: n.label, Namespace: ns,
			Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: n.longest}})
	}
	errors, err := alarm.Need(env, "errors_alarm_name", "alarm for errors", "errors")
	if err != nil {
		return nil, err
	}
	return append(out, errors), nil
}

const outputURL = "url"

// Outputs lists what other definitions may refer to. The bucket's policy names the arn. The
// domain_name is always CloudFront's own, as a DNS record leads to that one, and the url has the CDN's
// name if it has one.
func (Kind) Outputs(map[string]any) []string {
	return []string{"arn", "domain_name", "id", outputURL}
}

// Publishable is where the CDN is (DD-43).
func (Kind) Publishable(map[string]any) offer.Publishable {
	return offer.Publishable{Values: []offer.PublishableValue{{Name: "url", Output: outputURL}}}
}

// SiteURL is the name of the value that a connection gives: the CDN's address.
const SiteURL = "site_url"

// maxURL is well over the longest address: https:// and a name of the CDN's own (maxName), or that of a
// distribution, such as d111111abcdef8.cloudfront.net.
const maxURL = 100

// Offer describes what a connection to a CDN gives: its address, to the tests that visit it.
func (Kind) Offer() offer.Offer {
	return offer.Offer{
		Description: "The address of the site, for tests: browser-tests open it in a browser, and scheduled-tests ask for a page again and again. It gives no leave to do anything, as everyone may read the site.",
		Requires:    []offer.Capability{offer.KeyValue, offer.VisitsSite},
	}
}

// Edge says what a connection means.
func (Kind) Edge(map[string]any, map[string]any) offer.Edge {
	return offer.Edge{Type: "opens", Description: "opens", Data: offer.DataToConsumer, Carries: offer.CarriesData}
}

// Effects is what a connection gives.
func (Kind) Effects(string, map[string]any, map[string]any, []string, []offer.Capability) ([]offer.Effect, error) {
	return []offer.Effect{offer.Pair(SiteURL, offer.RefTo(outputURL, ""), offer.AtMost(maxURL))}, nil
}

// Catalogue is the README's list of CDNs.
func (Kind) Catalogue() (title, item, text string) { return "CDNs", "CDN", catalogueText }

const catalogueText = "Each CDN serves the files of one bucket to everyone, over HTTPS. Its address ends in `cloudfront.net`. To\n" +
	"find it, open **Distributions** in the CloudFront console, and look for the description.\n\n" +
	"A CDN with a connection to a domain has a name there, in each environment that has the domain. The\n" +
	"`cloudfront.net` address then redirects to the name, with the same path and query. While the CDN has deletion\n" +
	"protection, a deployment can add a name, and cannot change or remove one: installed apps, and what a browser\n" +
	"keeps for a site, belong to the address.\n\n" +
	"A file is kept in the CDN's cache for as long as its `Cache-Control` says, and for a day if it says nothing.\n" +
	"The pipeline marks the files of a `typescript` app that names the bucket. If you upload files yourself, give\n" +
	"`index.html`, and whatever else changes under the same name, `Cache-Control: no-cache`.\n\n" +
	"Each has an alarm for its answers in the 500s: see \"Alarms\" above. A site that nobody can reach has no visits,\n" +
	"and so sets nothing off. Tests of the kind `scheduled-tests` that connect to the CDN see it.\n\n" +
	"AWS allows three Free plans in an account, for all its projects together, and none in an account that is on the\n" +
	"AWS Free Tier. Beyond that a deployment fails, and nobody can reach the files of a new CDN. But the CDN and its\n" +
	"firewall are then there, and are charged by use, about US$6 a month or more. So choose `plan: pay-as-you-go`\n" +
	"for that environment, in a `policy/cdn`, or delete the CDN. That plan is charged by use, with no hard limit. A\n" +
	"change of plan keeps the address. If AWS refuses the Free plan to a CDN that was on `pay-as-you-go`, its files\n" +
	"stay open to everyone.\n\n" +
	"A deployment cannot delete a CDN while it has deletion protection. To delete one, set\n" +
	"`deletion_protection: false` and deploy, and then remove the definition, and the bucket's `served_by`, and\n" +
	"deploy again. Its address is then gone for good."

// CatalogueItem is what the README says of one CDN.
func (Kind) CatalogueItem(attrs map[string]any) []schema.Fact {
	unknown := "a 404"
	if attrs[unknownField] == startPage {
		unknown = "index.html, unless the last part has a dot in it: that is a 404"
	}
	return []schema.Fact{{Name: "Bucket", Value: BucketOf(attrs), Code: true}, {Name: "A path that is not a file", Value: unknown}}
}

// DataHandled says that copies are kept all over the world. At CloudFront's own address it accepts TLS 1.0, and AWS has
// no setting for that: https://repost.aws/knowledge-center/cloudfront-security-protocols-ciphers. With a name of its own
// it accepts TLS 1.2 (the module says which), and the other address gives no files, but only leads there.
func (Kind) DataHandled(_ map[string]any, in schema.DataIn) schema.DataHandled {
	out := schema.DataHandled{Places: []schema.DataPlace{{Worldwide: "is kept all over the world, as CloudFront has copies near its visitors"}}, OldestTLS: schema.TLS12, AtRest: schema.AtRestNothing}
	if !in.OwnName {
		out.OldestTLS = schema.TLS10
		out.TLSHint = "give it a domain name there, with a connection to a dns-zone: it then accepts TLS 1.2 or newer. CloudFront's own address has no setting for it"
	}
	return out
}
