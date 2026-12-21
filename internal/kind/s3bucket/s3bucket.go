// Package s3bucket is the s3-bucket resource kind: an S3 bucket with safe
// defaults (public access blocked). It owns its schema, its Terraform module
// (embedded below), and its definition->module-input mapping.
package s3bucket

import (
	"embed"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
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

// Schema returns the s3-bucket kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name:        "s3-bucket",
		Description: "An S3 bucket with safe defaults (public access blocked).",
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the physical bucket name from it, and it is the Terraform module label always.",
				Example:     "assets"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this bucket is for; feeds generated documentation.",
				Example:     "Static assets for the public site"},
		},
	}
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// ModuleCall maps definition attrs to module inputs. The mapping is identity
// today (every attr is a module input) except name, which the root module
// fills from the naming policy's answer (kind.Named). It is the home for
// future structured transforms (e.g. S3 lifecycle rules). It returns a fresh
// map so callers never alias the definition's attrs. The error return is
// always nil today but is kept deliberately and must be checked by callers.
func (Kind) ModuleCall(attrs map[string]any) (map[string]any, error) {
	inputs := make(map[string]any, len(attrs))
	for k, v := range attrs {
		if k != "name" {
			inputs[k] = v
		}
	}
	return inputs, nil
}

// Affixes S3 reserves, so a bucket may not start or end with them. The
// Flat grammar already forbids those with a doubled dash (xn--, --ol-s3,
// --x-s3, --table-s3), which are listed anyway so the shape states AWS's rule
// in full. "-an" marks the account regional namespace (docs/backlog.md).
var reservedAffixes = []naming.Affix{
	{Prefix: true, Text: "xn--"}, {Prefix: true, Text: "sthree-"}, {Prefix: true, Text: "amzn-s3-demo-"},
	{Text: "-s3alias"}, {Text: "--ol-s3"}, {Text: "--x-s3"}, {Text: "--table-s3"}, {Text: "-an"},
}

// NameInputs lists the inputs NameNeeds fills.
func (Kind) NameInputs() []string { return []string{"name"} }

// NameNeeds is the bucket's name: global, because bucket names are unique
// across every AWS account, 3 to 63 characters, and without S3's reserved
// affixes.
func (Kind) NameNeeds(_ map[string]any, _ naming.Environment) ([]naming.Need, error) {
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
	profileReadOnly  = "read-only"
	profileWriteOnly = "write-only"
	profileReadWrite = "read-write"
)

// Offer is what a consumer may ask of a bucket: a profile, which says what the
// consumer may do with the objects in it. Further settings (a key prefix, say)
// can be added here later without touching any consumer.
func (Kind) Offer() offer.Offer {
	return offer.Offer{
		Description: "Access to the bucket's objects, and the bucket's name and ARN.",
		Requires:    []offer.Capability{offer.Principal},
		Settings: []schema.Field{
			{Name: "profile", Type: schema.StringType,
				Choices: []string{profileReadOnly, profileWriteOnly, profileReadWrite},
				Default: profileReadWrite,
				Description: "What the consumer may do: read-only (get and list objects), write-only (put, delete and abort multipart uploads) " +
					"or read-write (both). Default read-write.",
				Example: "read-only"},
		},
	}
}

// Effects turns one connection into an IAM policy for the consumer's
// principal and, if the consumer can receive key-value data, the bucket's name
// and ARN as <TARGET>_BUCKET_NAME and <TARGET>_BUCKET_ARN. There is one
// statement per resource shape (the objects, then the bucket itself) so the
// result is stable and readable.
func (Kind) Effects(target string, _, settings map[string]any, names []string, consumer []offer.Capability) ([]offer.Effect, error) {
	profile, _ := settings["profile"].(string)
	var objectActions []string
	var canList bool
	switch profile {
	case profileReadOnly:
		objectActions, canList = []string{"s3:GetObject"}, true
	case profileWriteOnly:
		objectActions = []string{"s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload"}
	case profileReadWrite:
		objectActions, canList = []string{"s3:GetObject", "s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload"}, true
	default:
		return nil, fmt.Errorf("s3-bucket: unknown profile %q (parse should have rejected it)", profile)
	}
	effects := []offer.Effect{offer.Policy("Allow", objectActions, []offer.Value{offer.RefTo("arn", "/*")})}
	if canList {
		effects = append(effects, offer.Policy("Allow", []string{"s3:ListBucket"}, []offer.Value{offer.RefTo("arn", "")}))
	}
	if offer.Has(consumer, offer.KeyValue) {
		prefix := strings.ToUpper(strings.ReplaceAll(target, "-", "_")) + "_BUCKET_"
		nameLen, arnLen := valueLengths(names)
		effects = append(effects,
			offer.Pair(prefix+"NAME", offer.RefTo("name", ""), nameLen),
			offer.Pair(prefix+"ARN", offer.RefTo("arn", ""), arnLen),
		)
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
