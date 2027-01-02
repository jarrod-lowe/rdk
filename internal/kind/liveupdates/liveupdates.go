// Package liveupdates is the live-updates resource kind: an API of AWS AppSync Events that
// tells open pages at once that something happened (DD-60). Only connected functions can send,
// and a function of the project decides who may listen to what.
package liveupdates

import (
	"embed"
	"fmt"
	"go/token"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/alarm"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

// Name is the kind's name.
const Name = "live-updates"

const (
	poolField     = "user_pool"
	scopeField    = "scope"
	functionField = "function"
	channelsField = "channels"
	valuesField   = "values"
	messageField  = "message"

	// maxValues is AWS's limit of five parts in a channel's name, less the namespace and the
	// channel: https://docs.aws.amazon.com/appsync/latest/eventapi/channel-namespaces.html
	maxValues = 3
	// maxPart is AWS's limit for one part, which the names of the API and the namespace have too.
	maxPart = 50

	// defaultErrors is also in the module's variables.tf. A test compares the two. It is not 1, as
	// AWS answered one of 20 requests to send with an error of its own when this was tried, and
	// sending tries again.
	defaultErrors = 5
)

// Kind is the live-updates resource kind.
type Kind struct {
	module fs.FS
}

// New returns the kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: sub}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return Name }

// Policies lists the kinds of policy that the kind accepts.
func (Kind) Policies() []string { return []string{"policy/" + Name} }

// Schema returns the kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: Name,
		Description: "Tells open pages at once that something happened, with AWS AppSync Events. Functions that connect to it send, " +
			"people with a login token listen, and a function of the project decides who may listen to what.",
		Validate: validate,
		Data:     schema.HandlesData,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the names in AWS from it, and each channel starts with that. With the project and the environment it can have 50 characters. It is also the Go package with which functions send.",
				Example:     "live"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What these updates are for. It is also the Purpose tag, where a character that AWS does not take in a tag, such as a comma, is a space, and the end is cut at 256 characters.",
				Example:     "Tells open pages which threads changed"},
			schema.DataClassificationField(),
			{Name: poolField, Type: schema.IdentifierType, Link: schema.LinkNoData, Required: true,
				Description: "The user pool of this project whose login tokens let people connect.",
				Example:     "people"},
			{Name: scopeField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Required: true,
				Description: "The one scope that a login token needs, by its name in the user pool.",
				Example:     "api"},
			{Name: functionField, Type: schema.IdentifierType, Link: schema.LinkData, Required: true,
				Description: "The function that decides who may listen. Its own definition has no input or output, and nothing else calls it: no other live-updates, http-api, queue, schedule or stepfunction.",
				Example:     "may-listen"},
			{Name: channelsField, Type: schema.MapType, Required: true,
				Description: "The kinds of update, by a name for each. At least one.",
				Example:     "{ changes: { description: Threads that changed in one account, values: [account], message: { type: Changes } } }",
				Item: &schema.Field{Type: schema.ObjectType, Description: "One kind of update.",
					Example: "{ description: Threads that changed in one account, values: [account], message: { type: Changes } }",
					Fields: []schema.Field{
						{Name: "description", Type: schema.StringType, Required: true, Description: "What a message says.", Example: "Threads that changed in one account"},
						{Name: valuesField, Type: schema.ListType, Required: true, Unique: true, NotEmpty: true, MaxItems: maxValues,
							Item:        &schema.Field{Type: schema.IdentifierType, Link: schema.LinkNone, Description: "The name of one value.", Example: "account"},
							Description: "One to three names. Together the values say whose updates these are, such as one account's. Each value is a part of the channel's name, of 1 to 50 letters, digits and dashes.",
							Example:     "[account]"},
						{Name: messageField, Type: schema.TypeRefType, Required: true, OrSchema: true,
							Description: "The Go type of a message, which is yours to write: { type: <Name> }. It is sent as JSON, and everyone who listens gets all of it. rdk makes the type's file once, in handlers/<name>/. Or one of the project's schemas: { schema: <name> }. The code that sends then fills in its fixed values, and checks nothing else.",
							Example:     "{ type: Changes }"},
					}}},
			alarm.PolicyField("the live updates", fmt.Sprintf("%d errors of AWS's own in 5 minutes", defaultErrors),
				alarm.Count("errors", defaultErrors, "errors of AWS's own, among the answers to requests to send, in 5 minutes")),
		},
	}
}

// channel is one entry of channels.
type channel struct {
	name, description string
	message           schema.TypeRef
	values            []string
}

// channelsOf are the channels, sorted by name.
func channelsOf(attrs map[string]any) []channel {
	all, _ := attrs[channelsField].(map[string]any)
	var out []channel
	for _, name := range slices.Sorted(maps.Keys(all)) {
		c, _ := all[name].(map[string]any)
		description, _ := c["description"].(string)
		values, _ := c[valuesField].([]string)
		message, _ := c[messageField].(schema.TypeRef)
		out = append(out, channel{name, description, message, values})
	}
	return out
}

// packageName is the Go package with which functions send, and that of the messages' types.
func packageName(definition string) string { return strings.ReplaceAll(definition, "-", "") }

// clientType is what the generated client declares, beside the messages' types.
const clientType = "Client"

func validate(attrs map[string]any) *schema.FieldError {
	name, _ := attrs["name"].(string)
	if pkg := packageName(name); token.IsKeyword(pkg) || pkg == "main" {
		return &schema.FieldError{Code: diag.CodeLiveUpdatesName, Field: "name",
			Summary: fmt.Sprintf("live-updates cannot be called %q: it is also the name of a Go package, and Go does not take %s for one", name, pkg),
			Hint:    "rename it, for example to live"}
	}
	channels := channelsOf(attrs)
	if len(channels) == 0 {
		return &schema.FieldError{Code: diag.CodeEmptyField, Field: channelsField,
			Summary: fmt.Sprintf("field %q is empty, and there is nothing to listen to without a channel", channelsField),
			Hint:    "add one, such as changes, with a description, values and a message"}
	}
	wrong := func(field, summary, hint string) *schema.FieldError {
		return &schema.FieldError{Code: diag.CodeLiveUpdatesChannel, Field: field, Summary: summary, Hint: hint}
	}
	for i, c := range channels {
		at := channelsField + "." + c.name
		if len(c.name) > maxPart {
			return wrong(at, fmt.Sprintf("the channel's name %q has %d characters, and AWS takes %d", c.name, len(c.name), maxPart), "give it a shorter name")
		}
		if c.message.Type != "" {
			if fe := lambda.CheckOwnType(at+"."+messageField, c.message.Type); fe != nil {
				return fe
			}
		}
		if c.message.Type == clientType {
			return &schema.FieldError{Code: diag.CodeBadTypeRef, Field: at + "." + messageField,
				Summary: fmt.Sprintf("%q names the type %s, which the generated code for sending already declares", at+"."+messageField, clientType),
				Hint:    "rename the type, for example to Changes"}
		}
		for j, v := range c.values {
			for _, before := range c.values[:j] {
				if schema.GoName(before) == schema.GoName(v) || c.parameter(before) == c.parameter(v) {
					return wrong(at+"."+valuesField, fmt.Sprintf("the values %q and %q would both be %s in Go", before, v, schema.GoName(v)), "rename one of them")
				}
			}
		}
		for _, before := range channels[:i] {
			if schema.GoName(before.name) == schema.GoName(c.name) {
				return wrong(at, fmt.Sprintf("the methods for %q and %q would both be %s in Go", before.name, c.name, schema.GoName(c.name)), "rename one of the two, so that they differ in more than dashes")
			}
			if old, typ := before.message.Type, c.message.Type; old != "" && typ != "" && old != typ && lambda.TypeFileName(old) == lambda.TypeFileName(typ) {
				return &schema.FieldError{Code: diag.CodeBadTypeRef, Field: at + "." + messageField,
					Summary: fmt.Sprintf("the type %q, and %q of the channel %q, would both be seeded into %s", typ, old, before.name, lambda.TypeFileName(typ)),
					Hint:    "rename one of them so the two differ in more than capitalisation, or use one type for both"}
			}
		}
	}
	return nil
}

// SchemasNamed is the schemas of the channels' messages. It implements kind.SchemaNamer.
func (Kind) SchemasNamed(attrs map[string]any) []schema.SchemaUse {
	var out []schema.SchemaUse
	for _, c := range channelsOf(attrs) {
		if c.message.Schema != "" {
			out = append(out, schema.SchemaUse{Name: c.message.Schema, Field: channelsField + "." + c.name + "." + messageField})
		}
	}
	return out
}

// SchemasNotNamed is the channels whose messages are of Go types of the project's own.
func (Kind) SchemasNotNamed(attrs map[string]any) []schema.SchemaUse {
	var out []schema.SchemaUse
	for _, c := range channelsOf(attrs) {
		if c.message.Type != "" {
			out = append(out, schema.SchemaUse{Type: c.message.Type, Field: channelsField + "." + c.name + "." + messageField})
		}
	}
	return out
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// CreatesRoles marks the role with which AppSync calls the function.
func (Kind) CreatesRoles() {}

func textOf(attrs map[string]any, field string) string {
	s, _ := attrs[field].(string)
	return s
}

// ModuleCall maps definition attrs to module inputs. What a policy gives comes from
// internal/settings.
func (Kind) ModuleCall(attrs map[string]any) (map[string]any, error) {
	pool, scope, function := textOf(attrs, poolField), textOf(attrs, scopeField), textOf(attrs, functionField)
	if pool == "" || scope == "" || function == "" {
		return nil, fmt.Errorf("live-updates: internal error: there is no check of who may listen")
	}
	return map[string]any{
		"description":  attrs["description"],
		"pool_id":      "${module." + pool + ".pool_id}",
		"issuer":       "${module." + pool + ".issuer}",
		"scope":        fmt.Sprintf("${module.%s.scopes[%q]}", pool, scope),
		"function_arn": "${module." + function + ".function_arn}",
	}, nil
}

// NameInputs lists the inputs NameNeeds fills.
func (Kind) NameInputs() []string { return []string{"errors_alarm_name", "name", "role_name"} }

// MakesAlarms: there is always one, for AWS's own errors.
func (Kind) MakesAlarms(map[string]any) bool { return true }

// ShownOnDashboard marks the module as one that says what the dashboard shows of live updates.
func (Kind) ShownOnDashboard() {}

// NameNeeds is the name of the API and its namespace, that of the role with which AppSync calls
// the function, and that of the alarm. The data source's name is the first, with underscores, as
// AWS takes no dashes there.
func (Kind) NameNeeds(_ map[string]any, env naming.Environment) ([]naming.Need, error) {
	api, err := naming.AWS("appsync-api", env.Account, env.Region)
	if err != nil {
		return nil, err
	}
	role, err := naming.AWS("iam-role", env.Account)
	if err != nil {
		return nil, err
	}
	errors, err := alarm.Need(env, "errors_alarm_name", "alarm for errors", "errors")
	if err != nil {
		return nil, err
	}
	return []naming.Need{
		{Input: "name", Label: "API and channel namespace", Namespace: api, Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: maxPart}},
		{Input: "role_name", Label: "role that calls the function", Namespace: role, Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 64}},
		errors,
	}, nil
}

const (
	outputURL      = "url"
	outputHost     = "host"
	outputChannels = "channels"
	// outputPolicy is the leave to send, as an IAM policy in JSON.
	outputPolicy = "policy"
	// outputForFunction is what the function's code has to know.
	outputForFunction = "for_function"
)

// Outputs lists what other definitions may refer to. None gives any access.
func (Kind) Outputs(map[string]any) []string {
	return []string{outputChannels, outputHost, outputURL}
}

// Publishable is the address, for a page of another project. To listen, it still needs a login
// token of this project's user pool (DD-43).
func (Kind) Publishable(map[string]any) offer.Publishable {
	return offer.Publishable{Values: []offer.PublishableValue{
		{Name: "channels", Output: outputChannels}, {Name: "host", Output: outputHost}, {Name: "url", Output: outputURL},
	}}
}

const (
	profileSend    = "send"
	profileAddress = "address"
)

// Offer is the leave to send, or only the address.
func (Kind) Offer() offer.Offer {
	return offer.Offer{
		Description: "Leave to send messages to every channel, with the address. Or only the address, to pass on to a page.",
		Requires:    []offer.Capability{offer.Principal},
		Settings: []schema.Field{
			{Name: "profile", Type: schema.StringType, LessSafe: schema.NoneLessSafe, Choices: []string{profileSend, profileAddress}, Default: profileSend,
				Description: "What the consumer gets: send is leave to send to all channels of the definition, and address is only where they are. AWS cannot hold a function to one account's channel, " +
					"so a function with limits can send to all of them for every caller. Neither can listen. Default send.",
				Example: profileSend},
		},
	}
}

func profileOf(settings map[string]any) string { return textOf(settings, "profile") }

// Edge says what a connection means.
func (Kind) Edge(_, settings map[string]any) offer.Edge {
	if profileOf(settings) == profileAddress {
		return offer.Edge{Type: "address", Description: "gets the address of", Data: offer.DataToConsumer, Carries: offer.CarriesNoData}
	}
	return offer.Edge{Type: profileSend, Description: "sends messages to", Data: offer.DataToTarget, Carries: offer.CarriesData}
}

// publishAction is what a sender may do.
const publishAction = "appsync:EventPublish"

// policySize is about how long the module's policy is, with the longest names.
const policySize = 260

// Effects is what a connection gives. The policy to send is the module's own document, and not
// an IdentityPolicy, as a function's limits have to let it through as it is: AWS holds a sender
// to a namespace and to nothing smaller, so no value of a caller's could narrow it (as for
// ai-model).
func (Kind) Effects(_ string, _, settings map[string]any, names []string, consumer []offer.Capability) ([]offer.Effect, error) {
	var effects []offer.Effect
	switch profile := profileOf(settings); profile {
	case profileSend:
		effects = append(effects, offer.Document(offer.PolicyDocument{Output: outputPolicy, Actions: []string{publishAction}, Size: policySize, InLimits: true}))
	case profileAddress:
	default:
		return nil, fmt.Errorf("live-updates: unknown profile %q (parse should have rejected it)", profile)
	}
	if offer.Has(consumer, offer.KeyValue) {
		effects = append(effects,
			offer.Pair(outputURL, offer.RefTo(outputURL, ""), addressLength("wss://.appsync-realtime-api..amazonaws.com/event/realtime")),
			offer.Pair(outputHost, offer.RefTo(outputHost, ""), addressLength(".appsync-api..amazonaws.com")),
			offer.Pair(outputChannels, offer.RefTo(outputChannels, ""), channelsLength(names)))
	}
	return effects, nil
}

// addressLength is the length of an address with the Region and an ID of AWS's, which had 26
// characters in the trial, and is not documented.
func addressLength(rest string) offer.Length {
	const id = 26
	return offer.Between(len(rest)+id+len("us-east-1"), len(rest)+2*id+naming.MaxRegionLength)
}

// channelsLength is that of how the channels start: a slash and the name. An empty name, or none,
// is an environment where the name is not known.
func channelsLength(names []string) offer.Length {
	if len(names) == 0 || slices.Contains(names, "") {
		return offer.Between(2, 1+maxPart)
	}
	least, most := len(names[0]), len(names[0])
	for _, n := range names {
		least, most = min(least, len(n)), max(most, len(n))
	}
	return offer.Between(1+least, 1+most)
}

// TokensOf is the login token that someone needs to listen.
func (Kind) TokensOf(attrs map[string]any) []schema.TokenUse {
	return []schema.TokenUse{{Pool: textOf(attrs, poolField), Scope: textOf(attrs, scopeField), PoolField: poolField, ScopeField: scopeField}}
}

// CallsFunctions is the function that decides who may listen. Nothing else may call it: what
// lets people in has one job.
func (Kind) CallsFunctions(attrs map[string]any) []schema.FunctionUse {
	f, name := textOf(attrs, functionField), textOf(attrs, "name")
	return []schema.FunctionUse{{
		Function: f, Field: functionField,
		Unknown: diag.CodeLiveUpdatesFunctionUnknown, Stated: diag.CodeLiveUpdatesFunctionTypes,
		Input: lambda.ListenRequest, Output: lambda.ListenResponse, Package: checkPackage(f),
		LimitsFrom: []string{string(offer.FromToken)},
		Tells:      outputForFunction, TellsBytes: len(`{"":{"namespace":"","issuer":"","scope":""}}`) + 2*len(name),
	}}
}

// DataLinks is what the function gets to decide who may listen: the caller's login and the channel. Its answer is yes
// or no, and no data (DD-78).
func (Kind) DataLinks(attrs map[string]any) []offer.DataLink {
	return []offer.DataLink{{Other: textOf(attrs, functionField), At: schema.Place{Field: functionField}, What: "each request to listen",
		Edge: offer.Edge{Type: "ask", Description: "asks who may listen of", Data: offer.DataToTarget, Carries: offer.CarriesData}}}
}

// Catalogue is the README's list of live updates.
func (Kind) Catalogue() (title, item, text string) {
	return "Live updates", "Live updates", catalogueText
}

// CatalogueItem is what the README says of one definition.
func (Kind) CatalogueItem(attrs map[string]any) []schema.Fact {
	facts := []schema.Fact{
		{Name: "Who may listen", Value: "a login to " + textOf(attrs, poolField) + " with the scope " + textOf(attrs, scopeField) + ", if " + textOf(attrs, functionField) + " allows it", Code: true},
	}
	for _, c := range channelsOf(attrs) {
		message := c.message.Type
		if c.message.Schema != "" {
			message = "message of the schema " + c.message.Schema
		}
		facts = append(facts, schema.Fact{Name: "Channel", Value: c.name + "/<" + strings.Join(c.values, ">/<") + ">, with a " + message, Code: true})
	}
	return facts
}

// DataHandled says that messages stay in the environment's Region. AWS documents TLS 1.2 and 1.3 for a domain name of one's own,
// and there is no setting: https://docs.aws.amazon.com/appsync/latest/eventapi/event-api-custom-domains.html
func (Kind) DataHandled(map[string]any, schema.DataIn) schema.DataHandled {
	return schema.DataHandled{Places: []schema.DataPlace{{}}, OldestTLS: schema.TLS12, AtRest: schema.AtRestNothing}
}
