// Package encryptionkey is the encryption-key resource kind: a key of the project's own in AWS KMS, which the stores that
// name it encrypt their data with (DD-84). It also has what those stores' kinds have in common: the field that names
// the key, and the leave to use it that goes with a connection.
package encryptionkey

import (
	"embed"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module sharing
var moduleFS embed.FS

const (
	// Name is the kind's name as written in a definition file's `kind:` field.
	Name = "encryption-key"

	// AllowedField lists the data classifications that the key may be used for.
	AllowedField = "allowed_data_classifications"

	rotationField   = "rotation" + schema.PolicySuffix
	rotateEvery     = "rotate_every_days"
	protectionField = "deletion_protection"

	// never is the word for a key whose material stays.
	never = "never"

	// The defaults are also in the module's variables.tf. A test compares the two.
	defaultRotation   = 365
	defaultProtection = true

	outputARN = "arn"
	// outputWithPolicy is that ARN once the key's policy is there, which AWS looks at when it makes a bus, and when it gives
	// a log the key.
	outputWithPolicy = "arn_with_policy"

	// maxAlias is what KMS takes, with alias/ before the name:
	// https://docs.aws.amazon.com/kms/latest/APIReference/API_CreateAlias.html
	maxAlias = 256 - len("alias/")

	// maxDescription is KMS's limit: https://docs.aws.amazon.com/kms/latest/APIReference/API_CreateKey.html
	maxDescription = 8192
)

// AWS's limits on the time between two rotations:
// https://docs.aws.amazon.com/kms/latest/APIReference/API_EnableKeyRotation.html
var minRotation, maxRotation = 90, 2560

// The module's inputs for those that the key's policy has to let in. The spine fills them from the stores that use
// the key, and from every event bus (schema.KeyGrants). InputLogs is the names of all the project's logs, as one pattern.
const (
	InputCDNs    = "cdn_arns"
	InputBuses   = "event_bus_names"
	InputSenders = "senders"
	InputLogs    = "log_groups"
	// InputShared is only there with SharingFS: whether a bus that uses the key has events for other projects.
	InputShared = "shared"
)

// Kind is the encryption-key resource kind.
type Kind struct {
	module, sharing fs.FS
}

// New returns the encryption-key kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	sharing, err := fs.Sub(moduleFS, "sharing")
	if err != nil {
		panic(err) // unreachable, likewise
	}
	return Kind{module: sub, sharing: sharing}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return Name }

// SharingFS is what the module has beside ModuleFS in a project where a bus with a key shares its events (DD-91).
func (k Kind) SharingFS() fs.FS { return k.sharing }

// Policies lists the kinds of policy that a key accepts.
func (Kind) Policies() []string { return []string{"policy/" + Name} }

// Schema returns the encryption-key kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: Name,
		Description: "An encryption key of the project's own, in AWS KMS. An s3-bucket, dynamodb-table, queue or event-bus uses it with " + schema.EncryptionKey + ", and any number of them can have the same one. What has a log can name one for that, under " + schema.LogsName + " in its connections. " +
			"What connects to them gets the use of the key too, and only through them. An administrator can turn the key off, which closes all that use it.",
		Data: schema.HandlesNoData, // what it encrypts is in the stores
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the key's alias in AWS from it. A new name is a new key, and what the old one encrypted still needs that.",
				Example:     "mail-key"},
			{Name: "description", Type: schema.StringType, Required: true, MaxLen: maxDescription,
				Description: "What the key is for. It is also the key's description in AWS.",
				Example:     "For everything that holds mail"},
			{Name: rotationField, Type: schema.IdentifierType,
				Description: fmt.Sprintf("How often AWS replaces the key's material, by a name that a policy of yours defines. The default is a policy's, or every %d days. What was encrypted before can still be read.", defaultRotation),
				Example:     "yearly",
				Entry: []schema.Field{
					{Name: rotateEvery, Type: schema.IntType, LessSafe: schema.LessSafeIf("key-rotation-off", never), Min: &minRotation, Max: &maxRotation, Words: []string{never}, RdkDefault: defaultRotation,
						Description: fmt.Sprintf("How many days there are between two rotations, %d to %d, or never.", minRotation, maxRotation),
						Example:     "365"},
				}},
			{Name: protectionField, Type: schema.BoolType, LessSafe: schema.LessSafeIf("deletion-protection-off", false), RdkDefault: defaultProtection,
				Description: "Whether a deployment that would delete the key is refused. Default true. To delete a key, set this to false and deploy, and then remove the definition and deploy again. " +
					"AWS waits 30 more days, in which an administrator can cancel. After that, whatever the key encrypted is lost for good, backups too.",
				Example: "false"},
			{Name: AllowedField, Type: schema.ListType, Unique: true, NotEmpty: true,
				Description: "The data classifications that the key may be used for. Anything else that names the key is an error, and so is a store with no classification. " +
					"The list is exact: one that can become another is not that other. Without the list, the key is for any.",
				Example: "[protected]",
				Item: &schema.Field{Type: schema.IdentifierType, Link: schema.LinkNone,
					Description: "The name of a classification, from a policy/data-classification.", Example: "protected"}},
		},
	}
}

// Allowed is the classifications that a key may be used for, sorted. None means any.
func Allowed(attrs map[string]any) []string {
	names, _ := attrs[AllowedField].([]string)
	return slices.Sorted(slices.Values(names))
}

// classificationSeparator is between the names in the key's tag. No classification's name can have it.
const classificationSeparator = "+"

// MaxTag is the longest value that AWS takes for a tag.
const MaxTag = 256

// Classification is what the key's tag says it may be used for: the names in its list, or anyOf without one.
func Classification(attrs map[string]any, anyOf string) string {
	if names := Allowed(attrs); len(names) > 0 {
		return strings.Join(names, classificationSeparator)
	}
	return anyOf
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// ModuleCall maps definition attrs to module inputs. What a policy gives comes from internal/settings, and who is in the
// key's policy from the spine.
func (Kind) ModuleCall(attrs map[string]any) (map[string]any, error) {
	inputs := map[string]any{"description": attrs["description"]}
	if on, ok := attrs[protectionField]; ok {
		inputs[protectionField] = on
	}
	return inputs, nil
}

// NameInputs lists the inputs NameNeeds fills.
func (Kind) NameInputs() []string { return []string{"name"} }

// NameNeeds is the name of the key's alias. The key itself has only an id.
func (Kind) NameNeeds(_ map[string]any, env naming.Environment) ([]naming.Need, error) {
	ns, err := naming.AWS("kms-alias", env.Account, env.Region)
	if err != nil {
		return nil, err
	}
	return []naming.Need{{
		Input: "name", Label: "key alias", Namespace: ns,
		Shape: naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: maxAlias},
	}}, nil
}

// Outputs lists what other definitions may refer to. It gives no leave to use the key.
func (Kind) Outputs(map[string]any) []string { return []string{outputARN} }

// Catalogue is the README's list of keys.
func (Kind) Catalogue() (title, item, text string) { return "Encryption keys", "Key", catalogueText }

// CatalogueItem is what the README says of one key.
func (Kind) CatalogueItem(attrs map[string]any) []schema.Fact {
	if names := Allowed(attrs); len(names) > 0 {
		return []schema.Fact{{Name: "Only for data that is", Value: strings.Join(names, ", ")}}
	}
	return []schema.Fact{{Name: "For", Value: "data of any classification"}}
}
