// Package dynamodbtable is the dynamodb-table resource kind: a DynamoDB table with a
// partition key and a sort key, that AWS refuses to delete unless a definition says
// otherwise (DD-40). It owns its schema, its Terraform module (embedded below), and its
// definition->module-input mapping.
package dynamodbtable

import (
	"embed"
	"fmt"
	"io/fs"
	"maps"
	"slices"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/encryptionkey"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

// Kind is the dynamodb-table resource kind.
type Kind struct {
	module fs.FS
}

// New returns the dynamodb-table kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: sub}
}

const (
	partitionKeyField = "partition_key"
	sortKeyField      = "sort_key"
	expiryField       = "expiry"
	protectionField   = "deletion_protection"
)

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return "dynamodb-table" }

// Policies lists the kinds of policy that a table accepts.
func (Kind) Policies() []string { return []string{"policy/dynamodb-table"} }

// ShownOnDashboard marks the module as one that says what the dashboard shows of a table.
func (Kind) ShownOnDashboard() {}

// Schema returns the dynamodb-table kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name:        "dynamodb-table",
		Description: "A DynamoDB table that is charged by use, that AWS refuses to delete, and that no function can scan.",
		Validate:    validate,
		Data:        schema.HandlesData,
		KeepsData:   true,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the table's name in AWS from it, and it is the Terraform module label always.",
				Example:     "main"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this table is for. It is also the table's Purpose tag, where a character that DynamoDB does not take in a tag, such as a comma, is a space, and the end is cut at 256 characters.",
				Example:     "Accounts, threads and messages"},
			schema.DataClassificationField(),
			{Name: partitionKeyField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Default: "PK",
				Description: "The attribute that is the partition key, which is text. Default PK. Another name needs a new table. While the table has deletion protection, the deployment then fails and the table stays.",
				Example:     "PK"},
			{Name: sortKeyField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Default: "SK",
				Description: "The attribute that is the sort key, which is text. Every table has one. Default SK. Another name needs a new table, as for the partition key.",
				Example:     "SK"},
			{Name: expiryField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Default: "ttl",
				Description: "The attribute that says when a row expires, as a number: the seconds since 1970. A row without it is kept. Default ttl. " +
					"DynamoDB deletes a row some time after it expired, typically within two days, so code that cares must look at the time itself. " +
					"Choose the name before the first deployment: DynamoDB refuses to change it in one step, and the deployment fails. " +
					"Someone has to turn off Time to Live on the table by hand first, and wait for up to an hour.",
				Example: "ttl"},
			{Name: capacityField, Type: schema.IdentifierType, Entry: capacity,
				Description: "How the table is paid for, and how fast it can be read and written, by a name that a policy of yours defines. The default is a policy's. " +
					"Without one the table is on-demand in every environment: AWS charges for what is read and written, up to a rate that stops runaway code.",
				Example: "small"},
			{Name: backupField, Type: schema.IdentifierType, Entry: backup,
				Description: "How long the table's backups go back, by a name that a policy of yours defines. The default is a policy's. " +
					"With the default policy, an administrator can restore the table to any second of the last 35 days, in every environment.",
				Example: "personal-data"},
			schema.EncryptionKeyField("the table, its stream and its backups, and the events that wait to be sent", "AWS changes a table that exists in place. Backups that are there already keep what they have."),
			schema.OldEncryptionKeysField("It is for the minutes in which AWS changes the table, and for events that wait, which takes 14 days at most. Then remove it from here. A backup needs its key for as long as you want to restore it, and not this field."),
			{Name: protectionField, Type: schema.BoolType, LessSafe: schema.LessSafeIf("deletion-protection-off", false), RdkDefault: defaultProtection,
				Description: "Whether AWS refuses to delete the table. Default true. To delete a table, set this to false and deploy, and then remove the definition and deploy again. All rows go with it.",
				Example:     "false"},
		},
	}
}

// maxAttribute is the longest name of an attribute that is a key, or that says when a row
// expires, in bytes:
// https://docs.aws.amazon.com/amazondynamodb/latest/APIReference/API_KeySchemaElement.html
// https://docs.aws.amazon.com/amazondynamodb/latest/APIReference/API_TimeToLiveSpecification.html
const maxAttribute = 255

// validate is the kind's schema.Kind.Validate hook. DynamoDB takes any text as the name of
// an attribute, so only the length can be wrong, and one name for two things.
func validate(attrs map[string]any) *schema.FieldError {
	if wrong := encryptionkey.CheckOld(attrs); wrong != nil {
		return wrong
	}
	first := map[string]string{} // name -> the field that has it
	for _, field := range []string{partitionKeyField, sortKeyField, expiryField} {
		name, _ := attrs[field].(string)
		if len(name) > maxAttribute {
			return &schema.FieldError{Code: diag.CodeStringTooLong, Field: field,
				Summary: fmt.Sprintf("the name in %q is %d bytes long; the limit is %d", field, len(name), maxAttribute),
				Hint:    "shorten it: a short name also makes each row smaller"}
		}
		if other, twice := first[name]; twice {
			return &schema.FieldError{Code: diag.CodeTableAttributeTwice, Field: field,
				Summary: fmt.Sprintf("%q and %q are both %q", other, field, name),
				Hint:    fmt.Sprintf("give each a name of its own. With nothing said, %s is PK, %s is SK and %s is ttl", partitionKeyField, sortKeyField, expiryField)}
		}
		first[name] = field
	}
	return nil
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// ModuleCall maps definition attrs to module inputs. The mapping is identity except for
// the name, which the root module fills from the naming policy's answer (kind.Named), and
// the names of a policy's entries: internal/settings gives the module what those say. And
// encryption_key is the key's ARN, and old_encryption_keys those of the keys before it. The
// module has rdk's own values for what nobody says.
func (k Kind) ModuleCall(attrs map[string]any) (map[string]any, error) {
	inputs := make(map[string]any, len(attrs))
	for name, v := range attrs {
		if name != "name" && name != capacityField && name != backupField && name != sentAttr && name != schema.EncryptionKey && name != schema.OldEncryptionKeys {
			inputs[name] = v
		}
	}
	if sent := k.SentEvents(attrs); len(sent) > 0 {
		inputs["relay"] = relayInput(attrs, sent)
	}
	maps.Copy(inputs, encryptionkey.Inputs(attrs))
	return inputs, nil
}

// NameInputs lists the inputs NameNeeds fills.
func (Kind) NameInputs() []string { return []string{"name"} }

// DynamoDB's limits on the length of a table's name:
// https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/HowItWorks.NamingRulesDataTypes.html
const (
	minTableName = 3
	maxTableName = 255
)

// NameNeeds is the table's name, which only has to differ from the account's others in the
// region, and the names that its events need, if it sends any.
func (k Kind) NameNeeds(attrs map[string]any, env naming.Environment) ([]naming.Need, error) {
	ns, err := naming.AWS("dynamodb-table", env.Account, env.Region)
	if err != nil {
		return nil, err
	}
	needs := []naming.Need{{
		Input: "name", Label: "table", Namespace: ns,
		Shape: naming.NameShape{Style: naming.Flat, MinLength: minTableName, MaxLength: maxTableName},
	}}
	if !k.sends(attrs) {
		return needs, nil
	}
	relay, err := relayNeeds(env)
	return append(needs, relay...), err
}

const (
	profileReadOnly  = "read-only"
	profileReadWrite = "read-write"

	// rowsSetting is the setting of a connection that holds it to some partition keys.
	rowsSetting = "rows"

	// rowsPattern is a partition key, or the start of some and a *. It has none of the
	// characters that mean something else in an IAM condition, and only those that an IAM
	// policy can have:
	// https://docs.aws.amazon.com/IAM/latest/APIReference/API_PutRolePolicy.html
	rowsPattern = `^[ -#%-)+->@-~\x{a0}-\x{ff}]+\*?$`
	rowsHint    = "a partition key such as ACCTS, or the start of some and a * at the end, such as A#*. " +
		"It has no other *, no ? and no $, and no letters outside Latin-1. For the whole table, leave out rows"

	maxPartitionKey = 2048 // bytes, for a key that is text
)

// Offer is what a consumer may ask of a table: a profile, which says what the consumer may
// do with rows, and the partition keys that all of that is held to.
func (Kind) Offer() offer.Offer {
	return offer.Offer{
		Description: "Access to the table's rows, and the table's name and ARN.",
		Requires:    []offer.Capability{offer.Principal},
		Several:     true,
		Settings: []schema.Field{
			{Name: "profile", Type: schema.StringType, LessSafe: schema.NoneLessSafe,
				Choices: []string{profileReadOnly, profileReadWrite},
				Default: profileReadWrite,
				Description: "What the consumer may do: read-only (get and query rows), or read-write (also put, update and delete them), one at a time, in batches and in transactions. " +
					"Neither can scan the table or use PartiQL. Default read-write.",
				Example: "read-only"},
			{Name: rowsSetting, Type: schema.ListType, LessSafe: schema.NoneLessSafe, Unique: true, NotEmpty: true, InLimit: true,
				Item: &schema.Field{Type: schema.StringType, RejectNumber: true, Pattern: rowsPattern, PatternHint: rowsHint, MaxLen: maxPartitionKey},
				Description: "The partition keys that the profile is for: each a whole key, or the start of some with a * at the end. A#1#* is for A#1#x and not for A#12#x. " +
					"Every row of one batch must be in the rows of one entry. Without it the profile is for the whole table.",
				Example: `["A#*", "ACCTS"]`},
		},
	}
}

// References is the key that encrypts the table.
func (Kind) References(attrs map[string]any) []offer.Reference {
	return encryptionkey.References(attrs)
}

// KeyGrants is nobody: DynamoDB uses the key as whoever calls it, and keeps it by a grant that it makes itself.
func (Kind) KeyGrants(map[string]any) schema.KeyGrants { return schema.KeyGrants{} }

// Outputs lists what other definitions may refer to.
func (Kind) Outputs(map[string]any) []string { return []string{"arn", "name"} }

// Edge says what each profile means.
func (Kind) Edge(_, settings map[string]any) offer.Edge {
	profile, _ := settings["profile"].(string)
	e := offer.Edge{Type: profile, Description: "reads and writes", Data: offer.DataBothWays, Carries: offer.CarriesData}
	if profile == profileReadOnly {
		e.Description, e.Data = "reads", offer.DataToConsumer
	}
	if rows, _ := settings[rowsSetting].([]string); len(rows) > 0 {
		e.Description += " some rows of"
	} else {
		e.Description += " rows of"
	}
	return e
}

// readActions and writeActions are all that a function can be allowed to do with rows. A
// transaction needs the same ones as its parts. Scan is not among them, nor is any PartiQL
// action, as one of its statements can scan:
// https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/ql-iam.html
// The permissions boundary has the same list (internal/bootstrap/static/roles.yaml).
var (
	readActions  = []string{"dynamodb:BatchGetItem", "dynamodb:ConditionCheckItem", "dynamodb:GetItem", "dynamodb:Query"}
	writeActions = []string{"dynamodb:BatchWriteItem", "dynamodb:DeleteItem", "dynamodb:PutItem", "dynamodb:UpdateItem"}
)

const leadingKeys = "dynamodb:LeadingKeys"

// Statements is what a profile allows, for rows with some partition keys or, if there are
// none, in the whole table. The resource refers to the table's output. A connection uses
// it, and so does a limit (DD-37), whose rows can hold ${name}, for a value that is filled in
// when the function runs. They are used as they are, so the caller must have refused any with
// a wildcard but at the end, or a variable of IAM's, as the schema does.
//
// The statement has no index of the table, so it allows no query of one.
func Statements(profile string, rows []string) ([]offer.IdentityPolicy, error) {
	s := offer.IdentityPolicy{Effect: "Allow", Resources: []offer.Value{offer.RefTo("arn", "")}}
	switch profile {
	case profileReadOnly:
		s.Actions = slices.Clone(readActions)
	case profileReadWrite:
		s.Actions = append(slices.Clone(readActions), writeActions...)
	default:
		return nil, fmt.Errorf("dynamodb-table: unknown profile %q (parse should have rejected it)", profile)
	}
	if len(rows) > 0 {
		s.Condition = heldTo(slices.Sorted(slices.Values(rows))...)
	}
	return []offer.IdentityPolicy{s}, nil
}

// heldTo is the condition that every row of a call has one of the partition keys.
func heldTo(rows ...string) []perm.Operator {
	return []perm.Operator{
		{Name: "ForAllValues:StringLike", Keys: []perm.Key{{Name: leadingKeys, Values: rows}}},
		// ForAllValues also holds for a call that has no such key at all:
		// https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_policies_condition-single-vs-multi-valued-context-keys.html
		{Name: "Null", Keys: []perm.Key{{Name: leadingKeys, Values: []string{"false"}}}},
	}
}

// RowTable says how a function with limits finds the ids of a caller (kind.RowKeeper).
func (Kind) RowTable(attrs map[string]any, partition string) offer.RowTable {
	t := offer.RowTable{Name: "name", Writes: slices.Clone(writeActions), Needs: []offer.IdentityPolicy{{
		Effect: "Allow", Actions: []string{"dynamodb:Query"}, Resources: []offer.Value{offer.RefTo("arn", "")}, Condition: heldTo(partition),
	}}}
	t.PartitionKey, _ = attrs[partitionKeyField].(string)
	t.SortKey, _ = attrs[sortKeyField].(string)
	t.Expiry, _ = attrs[expiryField].(string)
	return t
}

// Effects turns one connection into an IAM policy for the consumer's principal and, if the
// consumer can receive key-value data, the table's name and ARN as table_name and
// table_arn.
//
// Whatever it does, the caller needs leave to decrypt with the table's key, if that is the project's own: DynamoDB
// decrypts the table's own key as the caller, and that one encrypts and decrypts the rows:
// https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/encryption.usagenotes.html
func (Kind) Effects(_ string, attrs, settings map[string]any, names []string, consumer []offer.Capability) ([]offer.Effect, error) {
	profile, _ := settings["profile"].(string)
	rows, _ := settings[rowsSetting].([]string)
	statements, err := Statements(profile, rows)
	if err != nil {
		return nil, err
	}
	var effects []offer.Effect
	for _, s := range append(statements, encryptionkey.UseToRead(attrs, "dynamodb", encryptionkey.Decrypt)...) {
		effects = append(effects, offer.PolicyWith(s))
	}
	if offer.Has(consumer, offer.KeyValue) {
		nameLen, arnLen := valueLengths(names)
		effects = append(effects,
			offer.Pair("table_name", offer.RefTo("name", ""), nameLen),
			offer.Pair("table_arn", offer.RefTo("arn", ""), arnLen),
		)
		effects = append(effects, encryptionkey.PairsToRead(attrs)...)
	}
	return effects, nil
}

// valueLengths are the lengths, in bytes, of the table's name and ARN as the consumer
// receives them. The names are what the naming policy chose, one per environment. The rest
// of the ARN varies by partition and region, so the bounds hold in all that rdk might ever
// target. An empty name, or none, is an environment where the name is not known: both
// lengths then have a lower bound only, and the consumer's size check says that it cannot
// be sure.
func valueLengths(names []string) (name, arn offer.Length) {
	if len(names) == 0 || slices.Contains(names, "") {
		return offer.AtLeast(minTableName), offer.AtLeast(shortestARN + minTableName)
	}
	shortest, longest := len(names[0]), len(names[0])
	for _, n := range names {
		shortest, longest = min(shortest, len(n)), max(longest, len(n))
	}
	return offer.Between(shortest, longest), offer.Between(shortestARN+shortest, longestARN+longest)
}

const (
	shortestARN = len("arn:aws:dynamodb:us-east-1:123456789012:table/")
	longestARN  = len("arn:aws-us-gov:dynamodb::123456789012:table/") + naming.MaxRegionLength
)

// DataHandled says that the rows are in the environment's Region. What sends the table's events has a log.
func (k Kind) DataHandled(attrs map[string]any, in schema.DataIn) schema.DataHandled {
	out := schema.DataHandled{Places: []schema.DataPlace{{}}, OldestTLS: schema.TLS12, AtRest: schema.KeyOf(attrs)}
	if k.sends(attrs) {
		out.Logs = in.KeptLog("the log of what sends its events")
	}
	return out
}

// Records: a table that sends events has the log of rdk's function that sends them.
func (k Kind) Records(attrs map[string]any) schema.Records {
	out := schema.Records{Logs: k.sends(attrs), NoTraces: "rdk's function that sends a table's events records no traces"}
	if !out.Logs {
		out.NoLogs = "the table sends no events, so rdk makes no function for it that would have a log"
	}
	return out
}
