// Package aimodel is the ai-model resource kind: a Bedrock application inference profile,
// which wraps one model so that functions can be let to use that model and no other (DD-41).
package aimodel

import (
	"embed"
	"fmt"
	"io/fs"

	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

// Kind is the ai-model resource kind.
type Kind struct {
	module fs.FS
}

// New returns the ai-model kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: sub}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return "ai-model" }

const (
	modelField  = "model"
	regionField = "region"

	// regionPattern is as in a deployment file (internal/deployment). A test compares what
	// the two take.
	regionPattern = `^[a-z]{2}(-gov)?-[a-z]+-[0-9]$`
)

// Schema returns the ai-model kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name:        "ai-model",
		Description: "One AI model in Amazon Bedrock, for functions to use. It is an application inference profile: a function that connects to it can use this model and no other, and AWS counts what it costs by the project's tags.",
		Validate:    validate,
		Data:        schema.HandlesData,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the inference profile's name from it, and it is the Terraform module label always.",
				Example:     "rerank"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What the model is for. It is also the profile's Purpose tag, where a character that Bedrock does not take in a tag, such as a comma or a letter with an accent, is a space, and the end is cut at 256 characters.",
				Example:     "Puts search results in order"},
			schema.DataClassificationField(),
			{Name: modelField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Required: true,
				Pattern: modelPattern, PatternHint: modelHint,
				Description: "The ID of a model, such as cohere.rerank-v3-5:0, or of one of AWS's cross-Region inference profiles, such as au.anthropic.claude-haiku-4-5-20251001-v1:0. " +
					"With a profile AWS chooses the Region of each call, among those of the geography at the start of the ID. " +
					"rdk does not ask AWS whether it exists, or is offered in the Region: only the deployment finds out. Changing it makes a new profile and then removes the old one.",
				Example: "cohere.rerank-v3-5:0"},
			{Name: regionField, Type: schema.StringType, LessSafe: schema.NoneLessSafe,
				Pattern: regionPattern, PatternHint: "an AWS region code such as ap-southeast-2", MaxLen: naming.MaxRegionLength,
				Description: "The Region that functions call the model in. The default is the environment's own. Changing it makes a new profile and then removes the old one.",
				Example:     "us-west-2"},
		},
	}
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// ModuleCall maps definition attrs to module inputs. The name comes from the naming policy,
// and cross_region from the model's ID.
func (Kind) ModuleCall(attrs map[string]any) (map[string]any, error) {
	model, _ := attrs[modelField].(string)
	src, problem := sourceOf(model)
	if problem != nil {
		return nil, fmt.Errorf("ai-model: %s (parse should have rejected it)", problem.Summary)
	}
	inputs := map[string]any{"description": attrs["description"], modelField: model, "cross_region": src == crossRegion}
	if region, ok := attrs[regionField]; ok {
		inputs[regionField] = region
	}
	return inputs, nil
}

// NameInputs lists the inputs NameNeeds fills.
func (Kind) NameInputs() []string { return []string{"name"} }

// NameNeeds is the profile's name. Bedrock takes 64 letters, digits, spaces, _ and -, with
// no two of the last three together, which Flat keeps to.
//
// AWS lets two profiles have one name (tried in December 2026), so another model's profile can
// be made while the old one is there. The namespace is for people: two definitions with one
// name could not be told apart in a bill. It has no region, as a definition may choose one.
func (Kind) NameNeeds(_ map[string]any, env naming.Environment) ([]naming.Need, error) {
	ns, err := naming.AWS("bedrock-application-inference-profile", env.Account)
	if err != nil {
		return nil, err
	}
	return []naming.Need{{
		Input: "name", Label: "inference profile", Namespace: ns,
		Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 64},
	}}, nil
}

// Outputs lists what other definitions may refer to. The policy is not among them: only a
// connection gives it.
func (Kind) Outputs(map[string]any) []string { return []string{"arn", "region"} }

// Offer is the use of the model. There is nothing to choose.
func (Kind) Offer() offer.Offer {
	return offer.Offer{
		Description: "Use of this model and no other, and the ARN and Region to call it with.",
		Requires:    []offer.Capability{offer.Principal},
	}
}

// Edge says what a connection means: the consumer sends a prompt and gets the answer.
func (Kind) Edge(_, _ map[string]any) offer.Edge {
	return offer.Edge{Type: "invoke", Description: "uses the model", Data: offer.DataBothWays, Carries: offer.CarriesData}
}

// actions are what a consumer may do. The module's policy has the same, which a test checks.
// They cover Bedrock's Converse calls too, which have no actions of their own.
var actions = []string{"bedrock:InvokeModel", "bedrock:InvokeModelWithResponseStream"}

// Effects gives the consumer the policy that the module writes. An IdentityPolicy cannot say
// it: only AWS knows the Regions of a cross-Region profile, and so the models' ARNs.
//
// A model keeps nothing of one caller's that another could reach, so a function's limits let
// it through.
func (Kind) Effects(_ string, attrs, _ map[string]any, _ []string, consumer []offer.Capability) ([]offer.Effect, error) {
	effects := []offer.Effect{offer.Document(offer.PolicyDocument{Output: "policy", Actions: actions, Size: policySize(attrs), InLimits: true})}
	if offer.Has(consumer, offer.KeyValue) {
		region := offer.Between(len("us-east-1"), naming.MaxRegionLength)
		if r, ok := attrs[regionField].(string); ok {
			region = offer.Exactly(len(r))
		}
		effects = append(effects,
			offer.Pair("profile_arn", offer.RefTo("arn", ""), offer.UnknownLength()), // AWS chooses its ID
			offer.Pair("region", offer.RefTo("region", ""), region),
		)
	}
	return effects, nil
}

// policySize is about how long the module's policy is: its own text with the profile's ARN
// twice, and the ARN of the model in each Region. No profile that is held to a geography has
// had as many Regions as mostRegions, and a global one has two ARNs.
func policySize(attrs map[string]any) int {
	const own, arn, mostRegions = 600, 60, 12
	model, _ := attrs[modelField].(string)
	regions := 1
	if src, _ := sourceOf(model); src == crossRegion {
		regions = mostRegions
	}
	return own + regions*(arn+len(model))
}

// Catalogue is the README's list of models.
func (Kind) Catalogue() (title, item, text string) {
	return "AI models", "model", "Each is a Bedrock inference profile. A function can use only the models that it\n" +
		"connects to. A cross-Region profile of AWS's runs each call in one of several Regions, which AWS chooses."
}

// CatalogueItem is what the README says of one model.
func (Kind) CatalogueItem(attrs map[string]any) []schema.Fact {
	model, _ := attrs[modelField].(string)
	facts := []schema.Fact{{Name: "Model", Value: model, Code: true}}
	if src, _ := sourceOf(model); src == crossRegion {
		facts[0].Name = "Cross-Region profile"
	}
	if region, ok := attrs[regionField].(string); ok {
		return append(facts, schema.Fact{Name: "Region", Value: region, Code: true})
	}
	return append(facts, schema.Fact{Name: "Region", Value: "each environment's own"})
}
