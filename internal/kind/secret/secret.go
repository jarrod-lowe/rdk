// Package secret is the secret resource kind: a secret in AWS Secrets Manager that a deployment
// makes empty, an administrator gives its value, and only the functions that connect to it can
// read (DD-61). The value is never in the repository, in Terraform's state or in a log.
package secret

import (
	"embed"
	"fmt"
	"io/fs"
	"slices"

	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

const (
	// KindName is the kind's name as written in a definition file's `kind:` field.
	KindName = "secret"

	protectionField = "deletion_protection"
	// defaultProtection is also in the module's variables.tf. A test compares the two.
	defaultProtection = true

	outputARN = "arn"
	// pairKey is what a connection calls the secret's ARN. Of push-key, a function has it as
	// PUSH_KEY_SECRET_ARN.
	pairKey = "secret_arn"

	// maxName is what Secrets Manager takes.
	maxName = 512
)

// labels are those of the values that a function may read. The runtime has the same, which a test
// compares.
func labels() []string { return []string{"AWSCURRENT", "AWSPREVIOUS"} }

// Kind is the secret resource kind.
type Kind struct {
	module fs.FS
}

// New returns the secret kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: sub}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return KindName }

// Schema returns the secret kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: KindName,
		Description: "A secret in AWS Secrets Manager, such as a signing key. A deployment makes it empty in each environment, and an administrator sets its value there with rdk-managed/pipeline/secret.sh. " +
			"The value is never in a definition, in Terraform's state or in a log. Only a function that connects to the secret can read it.",
		Data: schema.HandlesData,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the secret's name in AWS from it. In a function that connects to it, its function in Go has it too: secrets.PushKey for push-key. A new name is a new secret, with no value.",
				Example:     "push-key"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What the secret is for, and never its value. It is also the secret's Purpose tag, where a character that AWS does not take in a tag, such as a comma, is a space, and the end is cut at 256 characters.",
				Example:     "Signs the notifications to phones"},
			schema.DataClassificationField(),
			{Name: protectionField, Type: schema.BoolType, LessSafe: schema.LessSafeIf("deletion-protection-off", false), RdkDefault: defaultProtection,
				Description: "Whether a deployment that would delete the secret is refused. Default true. To delete a secret, set this to false and deploy, and then remove the definition and deploy again. AWS keeps it for 30 more days, in which an administrator can restore it.",
				Example:     "false"},
		},
	}
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// ModuleCall maps definition attrs to module inputs. The name comes from the naming policy.
func (Kind) ModuleCall(attrs map[string]any) (map[string]any, error) {
	inputs := map[string]any{"description": attrs["description"]}
	if on, ok := attrs[protectionField]; ok {
		inputs[protectionField] = on
	}
	return inputs, nil
}

// NameInputs lists the inputs NameNeeds fills.
func (Kind) NameInputs() []string { return []string{"name"} }

// NameNeeds is the secret's name. AWS adds a hyphen and six characters to it in the ARN, so a
// name that ends in the same shape can be taken for part of another's ARN. Nothing of rdk's
// looks a secret up by part of an ARN: functions have the whole one, and secret.sh the name.
func (Kind) NameNeeds(_ map[string]any, env naming.Environment) ([]naming.Need, error) {
	ns, err := naming.AWS("secretsmanager-secret", env.Account, env.Region)
	if err != nil {
		return nil, err
	}
	return []naming.Need{{
		Input: "name", Label: "secret", Namespace: ns,
		Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: maxName},
	}}, nil
}

// Offer is leave to read the value. There is nothing to choose. Only a function has the code to
// read it, so rdk refuses tests, which would have the value in the pipeline, and modules of the
// user's own, which could put it in the state.
func (Kind) Offer() offer.Offer {
	return offer.Offer{
		Description: "The value of this secret, and the one before it, by a function in Go that rdk writes.",
		Requires:    []offer.Capability{offer.Principal, offer.KeyValue, offer.Secret},
	}
}

// Edge says what a connection means.
func (Kind) Edge(_, _ map[string]any) offer.Edge {
	return offer.Edge{Type: "read", Description: "reads the secret", Data: offer.DataToConsumer, Carries: offer.CarriesData}
}

// Effects gives the function leave to read the two values that have these labels, and no older
// one. The code that rdk writes always names the label, and AWS refuses a call that names neither
// of them.
//
// Nothing goes to the credentials of a function's limits: those are for one caller, and a secret
// is the same for all.
func (Kind) Effects(_ string, _, _ map[string]any, names []string, _ []offer.Capability) ([]offer.Effect, error) {
	return []offer.Effect{
		offer.PolicyWith(offer.IdentityPolicy{
			Effect: "Allow", Actions: []string{"secretsmanager:GetSecretValue"}, Resources: []offer.Value{offer.RefTo(outputARN, "")},
			Condition: []perm.Operator{{Name: "StringEquals", Keys: []perm.Key{{Name: "secretsmanager:VersionStage", Values: labels()}}}},
		}),
		offer.Pair(pairKey, offer.RefTo(outputARN, ""), arnLength(names)),
	}, nil
}

// arnLength is the length of the secret's ARN, in bytes. An empty name, or none, is an
// environment where the name is not known.
func arnLength(names []string) offer.Length {
	const (
		shortest = len("arn:aws:secretsmanager:us-east-1:123456789012:secret:-AbCdEf")
		longest  = len("arn:aws-us-gov:secretsmanager::123456789012:secret:-AbCdEf") + naming.MaxRegionLength
	)
	if len(names) == 0 || slices.Contains(names, "") {
		return offer.AtLeast(shortest + 1)
	}
	least, most := len(names[0]), len(names[0])
	for _, n := range names {
		least, most = min(least, len(n)), max(most, len(n))
	}
	return offer.Between(shortest+least, longest+most)
}

// Catalogue is the README's list of secrets.
func (Kind) Catalogue() (title, item, text string) { return "Secrets", "Secret", catalogueText }

// CatalogueItem is what the README says of one secret.
func (Kind) CatalogueItem(attrs map[string]any) []schema.Fact {
	name, _ := attrs["name"].(string)
	return []schema.Fact{{Name: "In Go", Value: fmt.Sprintf("secrets.%s(ctx)", schema.GoName(name)), Code: true}}
}

// DataHandled says that the values are in the environment's Region.
func (Kind) DataHandled(map[string]any, schema.DataIn) schema.DataHandled {
	return schema.DataHandled{Places: []schema.DataPlace{{}}, OldestTLS: schema.TLS12, AtRest: schema.AtRestOnlyAWSKey}
}
