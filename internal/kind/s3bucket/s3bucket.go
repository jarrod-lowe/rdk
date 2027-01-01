// Package s3bucket is the s3-bucket resource kind: an S3 bucket with safe
// defaults (public access blocked). It owns its schema, its Terraform module
// (embedded below), and its definition->module-input mapping.
package s3bucket

import (
	"embed"
	"fmt"
	"io/fs"
	"maps"
	"slices"

	"github.com/jarrod-lowe/rdk/internal/kind/cors"
	"github.com/jarrod-lowe/rdk/internal/kind/encryptionkey"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

// Kind is the s3-bucket resource kind.
type Kind struct {
	module fs.FS
}

// New returns the s3-bucket kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: sub}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return "s3-bucket" }

// Policies lists the kinds of policy that a bucket accepts.
func (Kind) Policies() []string { return []string{"policy/s3-bucket"} }

// Schema returns the s3-bucket kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name:        "s3-bucket",
		Description: "An S3 bucket with safe defaults: no public access, no plain HTTP, old versions kept for a while, and cheaper storage for larger files.",
		Validate:    validate,
		Data:        schema.HandlesData,
		KeepsData:   true,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the physical bucket name from it, and it is the Terraform module label always.",
				Example:     "assets"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this bucket is for. It is also the bucket's Purpose tag, where a character that S3 does not take in a tag, such as a comma, is a space, and the end is cut at 256 characters.",
				Example:     "Static assets for the public site"},
			schema.DataClassificationField(),
			{Name: accountLocalField, Type: schema.BoolType, LessSafe: schema.LessSafeIf("account-local-off", false), Default: true,
				Description: "Whether the bucket's name is reserved for this AWS account and region " +
					"(S3's account regional namespace), so that no other account can ever take it. " +
					"The name then ends -<account>-<region>-an. Default true. Set it to false for a name " +
					"in S3's global namespace, which leaves 18 more characters for the project, environment " +
					"and resource names. Changing it on a deployed bucket replaces the bucket: an empty " +
					"bucket is deleted and a new one created. If the bucket holds any objects, old versions " +
					"included, S3 refuses to delete it and the apply fails; objects are never moved or deleted.",
				Example: "false"},
			{Name: versionsField, Type: schema.BoolType, LessSafe: schema.LessSafeIf("versions-off", false), OwnDefault: defaultVersions,
				Description: "Whether the bucket keeps the old version of a file that is replaced or deleted. Default true. " +
					"Set to false on a bucket that had versions, it only pauses them, as S3 has no way back: those already kept are still removed on time. S3 refuses it for a bucket that has or had a lock.",
				Example: "false"},
			{Name: retentionField, Type: schema.IdentifierType, Entry: retention,
				Description: "How long files are kept, by a name that a policy of yours defines. The default is a policy's. Without one, files are never removed, and old versions are after 30 days.",
				Example:     "keep"},
			{Name: storageField, Type: schema.IdentifierType, Entry: storage,
				Description: "Where files are stored, by a name that a policy of yours defines. The default is a policy's, or Intelligent-Tiering. It is for the whole bucket.",
				Example:     "archive"},
			{Name: lockField, Type: schema.IdentifierType, Entry: lock,
				Description: "For how many days a new file cannot be deleted for good, by a name that a policy of yours defines. The default is a policy's, or no lock. " +
					"It is for the whole bucket, and not for files that are there already. Once a bucket has had a lock, S3 never lets it turn off versions again.",
				Example: "keep-safe"},
			{Name: foldersField, Type: schema.MapType,
				Description: "Folders whose files are removed sooner than the rest of the bucket's. Each is the start of the files' names, without the last slash: mail is for mail/ and not for mailbox/.",
				Example:     "{ purges: { retention_policy: ninety-days } }",
				KeyPattern:  folderPattern, KeyPatternHint: folderHint,
				Item: &schema.Field{Type: schema.ObjectType,
					Description: "What is different in one folder.",
					Example:     "{ retention_policy: ninety-days }",
					Fields: []schema.Field{
						{Name: retentionField, Type: schema.IdentifierType, Required: true, Entry: retention,
							Description: "How long the folder's files are kept, by a name that a policy of yours defines. What that leaves out is as in the rest of the bucket.",
							Example:     "ninety-days"},
					}}},
			{Name: ServedByField, Type: schema.IdentifierType, Link: schema.LinkNoData,
				Description: "The cdn that serves the bucket's files to everyone who asks. The CDN has to connect to this bucket too. The bucket itself stays closed. A bucket with storage of glacier-instant cannot have one.",
				Example:     "site"},
			schema.EncryptionKeyField("the bucket's files", "New files use the key. Those that are there already keep what they have."),
			schema.OldEncryptionKeysField("Once every file from before is moved to another key or gone, old versions too, remove it from here."),
			cors.OriginsField("upload files to the bucket, and read them, with a signed link that a program of yours gives them"),
		},
	}
}

// ServedByField names the CDN that serves the bucket. The CDN has to connect to this bucket,
// so that one wrong name cannot show a bucket's files to everyone. internal/apply checks that.
const ServedByField = "served_by"

// References is the key that encrypts the files, and the CDN that the bucket's policy lets in.
func (Kind) References(attrs map[string]any) []offer.Reference {
	out := encryptionkey.References(attrs)
	cdn, ok := attrs[ServedByField].(string)
	if !ok {
		return out
	}
	return append(out, offer.Reference{Field: ServedByField, Resource: cdn, Output: "arn", Kind: "cdn", Purpose: "to let that CDN, and no other, read the files", Carries: offer.CarriesNoData})
}

// KeyGrants is the CDN, which reads the files as itself.
func (Kind) KeyGrants(attrs map[string]any) schema.KeyGrants {
	cdn, _ := attrs[ServedByField].(string)
	return schema.KeyGrants{CDN: cdn}
}

// accountLocalField chooses the bucket's namespace; see NameNeeds.
const accountLocalField = "account_local"

// accountLocal reads the option. Parse applies the default, so an absent value
// means a caller that skipped parse, which gets the default too: the name no
// other account can take.
func accountLocal(attrs map[string]any) (bool, error) {
	v, present := attrs[accountLocalField]
	if !present {
		return true, nil
	}
	b, ok := v.(bool)
	if !ok {
		return false, fmt.Errorf("s3-bucket: %s is %T, not a bool (parse should have rejected it)", accountLocalField, v)
	}
	return b, nil
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// ModuleCall maps definition attrs to module inputs. The mapping is identity
// except name, which the root module fills from the naming policy's answer
// (kind.Named), account_local, which is always given so that it agrees with
// NameNeeds, and the names of a policy's entries: internal/settings gives the module
// what those say, served_by, which is the CDN's ARN, and encryption_key and old_encryption_keys, which are the keys'. The module has rdk's own values for what nobody says. It returns a
// fresh map so callers never alias the definition's attrs.
func (Kind) ModuleCall(attrs map[string]any) (map[string]any, error) {
	inputs := make(map[string]any, len(attrs))
	for k, v := range attrs {
		switch k {
		case "name", retentionField, storageField, lockField, foldersField, schema.EncryptionKey, schema.OldEncryptionKeys:
		case ServedByField:
			inputs["cdn_arn"] = fmt.Sprintf("${module.%s.arn}", v)
		case cors.Field:
			if err := cors.Chosen("s3-bucket", v); err != nil {
				return nil, err
			}
			inputs[k] = v
		default:
			inputs[k] = v
		}
	}
	local, err := accountLocal(attrs)
	if err != nil {
		return nil, err
	}
	inputs[accountLocalField] = local
	maps.Copy(inputs, encryptionkey.Inputs(attrs))
	return inputs, nil
}

// Affixes S3 reserves, so a bucket may not start or end with them. The
// Flat grammar already forbids those with a doubled dash (xn--, --ol-s3,
// --x-s3, --table-s3), which are listed anyway so the shape states AWS's rule
// in full. "-an" marks the account regional namespace, so only an account-local
// bucket's name ends with it (see NameNeeds).
var reservedAffixes = []naming.Affix{
	{Prefix: true, Text: "xn--"}, {Prefix: true, Text: "sthree-"}, {Prefix: true, Text: "amzn-s3-demo-"},
	{Text: "-s3alias"}, {Text: "--ol-s3"}, {Text: "--x-s3"}, {Text: "--table-s3"}, {Text: namespaceMark},
}

const (
	// namespaceMark ends every name in S3's account regional namespace, and no
	// other.
	namespaceMark = "-an"
	// accountLocalSuffix is the ending S3 requires of such a name: the account
	// and region it belongs to, then the mark.
	accountLocalSuffix = "-" + naming.AccountPlaceholder + "-" + naming.RegionPlaceholder + namespaceMark
)

// NameInputs lists the inputs NameNeeds fills.
func (Kind) NameInputs() []string { return []string{"name"} }

// NameNeeds is the bucket's name, 3 to 63 characters and without S3's reserved
// affixes. An account-local bucket (the default) is named in S3's account
// regional namespace: S3 requires the account and region at the end, and in
// return no other account can ever have the name, so it need only differ from
// this account's others in the region. Otherwise the name is global: unique
// across every AWS account.
func (Kind) NameNeeds(attrs map[string]any, env naming.Environment) ([]naming.Need, error) {
	local, err := accountLocal(attrs)
	if err != nil {
		return nil, err
	}
	if local {
		ns, err := naming.AWS("s3-bucket", env.Account, env.Region)
		if err != nil {
			return nil, err
		}
		return []naming.Need{{
			Input: "name", Label: "bucket", Namespace: ns, Suffix: accountLocalSuffix,
			LengthHint: "setting " + accountLocalField + ": false on the bucket allows 18 more characters, but its name is then no longer reserved for this account",
			Shape: naming.NameShape{Style: naming.Flat, MinLength: minBucketName, MaxLength: 63,
				Forbidden: slices.DeleteFunc(slices.Clone(reservedAffixes), func(a naming.Affix) bool { return a.Text == namespaceMark })},
		}}, nil
	}
	ns, err := naming.AWS("s3-bucket")
	if err != nil {
		return nil, err
	}
	return []naming.Need{{
		Input: "name", Label: "bucket", Namespace: ns,
		Shape: naming.NameShape{Style: naming.Flat, Global: true, MinLength: minBucketName, MaxLength: 63, Forbidden: slices.Clone(reservedAffixes)},
	}}, nil
}

const (
	// ProfileSetting is the setting of a connection that says what the consumer may do.
	ProfileSetting = "profile"
	// ProfileReadOnly is the one profile that changes nothing in the bucket.
	ProfileReadOnly = "read-only"

	profileAddOnly   = "add-only"
	profileWriteOnly = "write-only"
	profileReadWrite = "read-write"
)

// Offer is what a consumer may ask of a bucket: a profile, which says what the
// consumer may do with the objects in it, and a folder that all of that is held to.
func (Kind) Offer() offer.Offer {
	return offer.Offer{
		Description: "Access to the bucket's objects, and the bucket's name and ARN.",
		Requires:    []offer.Capability{offer.Principal},
		Several:     true,
		Settings: []schema.Field{
			{Name: ProfileSetting, Type: schema.StringType, LessSafe: schema.NoneLessSafe,
				Choices: []string{ProfileReadOnly, profileAddOnly, profileWriteOnly, profileReadWrite},
				Default: profileReadWrite,
				Description: "What the consumer may do: read-only (get and list objects), add-only (put new objects, and never replace or delete one: " +
					"each upload must have the header If-None-Match: *), write-only (put, delete and abort multipart uploads) " +
					"or read-write (read-only and write-only). Default read-write.",
				Example: "read-only"},
			{Name: folderSetting, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Pattern: folderPattern, PatternHint: folderHint, MaxLen: maxFolder, InLimit: true,
				Description: "The folder that the profile is for: mail is for mail/ and not for mailbox/. Without it the profile is for the whole bucket.",
				Example:     "mail"},
		},
	}
}

// Offers is that, but for what serves the files to everyone, as a CDN does. That one can only read, and all of the
// bucket, so there is nothing to say.
func (k Kind) Offers() []offer.Offer {
	return []offer.Offer{{
		Description: "Having the bucket's files served to everyone. The bucket has to name the CDN too, with " + ServedByField + ".",
		Requires:    []offer.Capability{offer.ServesFiles},
	}, k.Offer()}
}

// Outputs lists what other definitions may refer to. The module's `id` is not
// among them: it is the name again.
func (Kind) Outputs(map[string]any) []string { return []string{"arn", "name"} }

// Edge says what each profile means. Only a connection from what serves the files has none.
func (Kind) Edge(_, settings map[string]any) offer.Edge {
	profile, _ := settings[ProfileSetting].(string)
	if profile == "" {
		return offer.Edge{Type: "serve", Description: "serves to everyone the objects in", Data: offer.DataToConsumer, Carries: offer.CarriesData}
	}
	folder, _ := settings[folderSetting].(string)
	e := offer.Edge{Type: profile, Description: "reads and writes objects in", Data: offer.DataBothWays, Carries: offer.CarriesData}
	switch profile {
	case ProfileReadOnly:
		e.Description, e.Data = "reads objects in", offer.DataToConsumer
	case profileWriteOnly:
		e.Description, e.Data = "writes objects to", offer.DataToTarget
	case profileAddOnly:
		e.Description, e.Data = "adds objects to", offer.DataToTarget
	}
	if folder != "" {
		e.Description += " the folder " + folder + "/ of"
	}
	return e
}

// folderSetting is the setting of a connection that holds it to one folder.
const folderSetting = "folder"

// Statements is what a profile allows, in a folder or, if that is empty, in the whole
// bucket. The resources refer to the bucket's outputs. A connection uses it, and it is not
// tied to one: whoever makes a policy when a program runs can fill the folder in then. The
// folder is used as it is, so the caller must have refused one with a wildcard or a
// variable of IAM's in it, as the schema does for a connection's.
//
// There is one statement per resource shape (the objects, then the bucket itself), and
// another for each condition, so the result is stable and readable.
func Statements(profile, folder string) ([]offer.IdentityPolicy, error) {
	under := "/*"
	if folder != "" {
		under = "/" + folder + "/*"
	}
	objects := []offer.Value{offer.RefTo("arn", under)}
	on := func(condition []perm.Operator, actions ...string) offer.IdentityPolicy {
		return offer.IdentityPolicy{Effect: "Allow", Actions: actions, Resources: objects, Condition: condition}
	}
	list := offer.IdentityPolicy{Effect: "Allow", Actions: []string{"s3:ListBucket"}, Resources: []offer.Value{offer.RefTo("arn", "")}}
	if folder != "" {
		list.Condition = condition("StringLike", "s3:prefix", folder+"/*")
	}
	switch profile {
	case ProfileReadOnly:
		return []offer.IdentityPolicy{on(nil, "s3:GetObject"), list}, nil
	case profileAddOnly:
		// S3 refuses an upload with If-None-Match if there is a file of that name. A large
		// file goes in parts, and only the last call, which creates it, has the header.
		return []offer.IdentityPolicy{
			on(condition("Null", "s3:if-none-match", "false"), "s3:PutObject"),
			on(condition("Bool", "s3:ObjectCreationOperation", "false"), "s3:PutObject"),
			on(nil, "s3:AbortMultipartUpload"),
		}, nil
	case profileWriteOnly:
		return []offer.IdentityPolicy{on(nil, "s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload")}, nil
	case profileReadWrite:
		return []offer.IdentityPolicy{on(nil, "s3:GetObject", "s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload"), list}, nil
	}
	return nil, fmt.Errorf("s3-bucket: unknown profile %q (parse should have rejected it)", profile)
}

func condition(operator, key, value string) []perm.Operator {
	return []perm.Operator{{Name: operator, Keys: []perm.Key{{Name: key, Values: []string{value}}}}}
}

// useOfKey is what a profile needs of the bucket's key. To put the parts of a large file together S3 reads
// them, so whoever writes has to have both:
// https://docs.aws.amazon.com/AmazonS3/latest/userguide/mpuoverview.html#mpuAndPermissions
func useOfKey(attrs map[string]any, profile string) []offer.IdentityPolicy {
	switch profile {
	case ProfileReadOnly:
		return encryptionkey.UseToRead(attrs, "s3", encryptionkey.Decrypt)
	case profileReadWrite:
		return encryptionkey.UseToRead(attrs, "s3", encryptionkey.Decrypt, encryptionkey.GenerateDataKey)
	}
	return encryptionkey.Use(attrs, "s3", encryptionkey.Decrypt, encryptionkey.GenerateDataKey)
}

// Effects turns one connection into IAM policies for the consumer's
// principal and, if the consumer can receive key-value data, the bucket's name
// and ARN as bucket_name and bucket_arn, and that of its key. What serves the files gets nothing: the bucket's own policy lets it in, by
// served_by.
func (Kind) Effects(_ string, attrs, settings map[string]any, names []string, consumer []offer.Capability) ([]offer.Effect, error) {
	if offer.Has(consumer, offer.ServesFiles) {
		return nil, nil
	}
	profile, _ := settings[ProfileSetting].(string)
	folder, _ := settings[folderSetting].(string)
	statements, err := Statements(profile, folder)
	if err != nil {
		return nil, err
	}
	var effects []offer.Effect
	for _, s := range append(statements, useOfKey(attrs, profile)...) {
		effects = append(effects, offer.PolicyWith(s))
	}
	if offer.Has(consumer, offer.KeyValue) {
		nameLen, arnLen := valueLengths(names)
		effects = append(effects,
			offer.Pair("bucket_name", offer.RefTo("name", ""), nameLen),
			offer.Pair("bucket_arn", offer.RefTo("arn", ""), arnLen),
		)
		if profile == ProfileReadOnly || profile == profileReadWrite {
			effects = append(effects, encryptionkey.PairsToRead(attrs)...)
		} else {
			effects = append(effects, encryptionkey.Pair(attrs)...)
		}
	}
	return effects, nil
}

// valueLengths are the lengths, in bytes, of the bucket's name and ARN as the
// consumer receives them. The name is what the naming policy chose, one per
// environment, so its length ranges from the shortest to the longest of
// names. The ARN is a partition prefix plus the name, and the prefix varies
// by partition, from "arn:aws:s3:::" (13 bytes) to "arn:aws-us-gov:s3:::"
// (20), so the bounds hold in every partition rdk might one day target.
//
// An empty entry in names is an environment where the name could not be
// chosen, and no environment at all means the policy is opaque. Either way
// nothing is known about the longest name, and the shortest is only what the
// bucket shape allows (an opaque policy may abbreviate): both lengths have a
// lower bound only, and the consumer's size check warns that it cannot be sure
// rather than guessing.
func valueLengths(names []string) (name, arn offer.Length) {
	if len(names) == 0 || slices.Contains(names, "") {
		return offer.AtLeast(minBucketName), offer.AtLeast(len(shortestARNPrefix) + minBucketName)
	}
	shortest, longest := len(names[0]), len(names[0])
	for _, n := range names {
		shortest, longest = min(shortest, len(n)), max(longest, len(n))
	}
	return offer.Between(shortest, longest), offer.Between(len(shortestARNPrefix)+shortest, len(longestARNPrefix)+longest)
}

const (
	// minBucketName is S3's minimum bucket name length, the shape's MinLength.
	minBucketName     = 3
	shortestARNPrefix = "arn:aws:s3:::"
	longestARNPrefix  = "arn:aws-us-gov:s3:::"
)

// DataHandled says that the files are in the environment's Region. The bucket's policy refuses a call without TLS.
func (Kind) DataHandled(attrs map[string]any, _ schema.DataIn) schema.DataHandled {
	return schema.DataHandled{Places: []schema.DataPlace{{}}, OldestTLS: schema.TLS12, AtRest: schema.KeyOf(attrs)}
}
