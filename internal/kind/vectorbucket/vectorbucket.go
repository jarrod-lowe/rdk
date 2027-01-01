// Package vectorbucket is the vector-bucket resource kind: an Amazon S3 Vectors bucket, whose
// indexes the project's functions make, fill, search and delete (DD-67). It owns its schema,
// its Terraform module (embedded below), and its definition->module-input mapping.
package vectorbucket

import (
	"embed"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

//go:embed module
var moduleFS embed.FS

// Kind is the vector-bucket resource kind.
type Kind struct {
	module fs.FS
}

// New returns the vector-bucket kind with its module subtree rooted for vendoring.
func New() Kind {
	sub, err := fs.Sub(moduleFS, "module")
	if err != nil {
		panic(err) // unreachable: "module" is a valid path and //go:embed guarantees the subtree at compile time
	}
	return Kind{module: sub}
}

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return "vector-bucket" }

// Schema returns the vector-bucket kind's field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: "vector-bucket",
		Description: "An Amazon S3 Vectors bucket, for searches by meaning. Functions make, fill, search and delete the indexes in it, and a deployment never touches one. " +
			"AWS refuses to delete the bucket while it has an index.",
		Data:      schema.HandlesData,
		KeepsData: true,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "Resource name; the naming policy builds the bucket's name in AWS from it, and it is the Terraform module label always.",
				Example:     "search"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What this vector bucket is for. It is also the bucket's Purpose tag, where a character that AWS does not take in a tag, such as a comma, is a space, and the end is cut at 256 characters.",
				Example:     "Finds notes by their meaning"},
			schema.DataClassificationField(),
		},
	}
}

// ModuleFS returns the embedded HCL module, rooted at its top-level files.
func (k Kind) ModuleFS() fs.FS { return k.module }

// ModuleCall maps definition attrs to module inputs. The mapping is identity except for the
// name, which the root module fills from the naming policy's answer (kind.Named).
func (Kind) ModuleCall(attrs map[string]any) (map[string]any, error) {
	return map[string]any{"description": attrs["description"]}, nil
}

// NameInputs lists the inputs NameNeeds fills.
func (Kind) NameInputs() []string { return []string{"name"} }

// The limits of S3 Vectors on the length of a name, of a bucket and of an index:
// https://docs.aws.amazon.com/AmazonS3/latest/API/API_S3VectorBuckets_CreateVectorBucket.html
// https://docs.aws.amazon.com/AmazonS3/latest/API/API_S3VectorBuckets_CreateIndex.html
const (
	minName = 3
	maxName = 63
)

// NameNeeds is the bucket's name, which only has to differ from those of the account's other
// vector buckets in the region. Nobody outside the account can take it.
func (Kind) NameNeeds(_ map[string]any, env naming.Environment) ([]naming.Need, error) {
	ns, err := naming.AWS("vector-bucket", env.Account, env.Region)
	if err != nil {
		return nil, err
	}
	return []naming.Need{{
		Input: "name", Label: "vector bucket", Namespace: ns,
		Shape: naming.NameShape{Style: naming.Flat, MinLength: minName, MaxLength: maxName},
	}}, nil
}

const (
	profileSetting = "profile"

	profileSearch        = "search"
	profileFill          = "fill"
	profileMakeIndexes   = "make-indexes"
	profileDeleteIndexes = "delete-indexes"
	profileListIndexes   = "list-indexes"

	// indexSetting is the setting of a connection that holds it to some indexes.
	indexSetting = "index"

	// indexPattern is the name of an index, or the start of some and a *. It has none of the
	// characters that mean something else in an IAM policy, and no slash.
	indexPattern = `^[a-z0-9]([a-z0-9.-]*[a-z0-9*])?$`
	indexHint    = "an index such as notes-2026, or the start of some and a * at the end, such as notes-*. " +
		"It has lowercase letters, digits, . and -, and begins with a letter or a digit. So does an index's whole name end. For every index, leave out index"
)

// actions are what each profile allows, and all that a function can be allowed to do with a
// vector bucket. The permissions boundary has the same list (internal/bootstrap/static/roles.yaml).
//
// A search that has a filter or a text, or returns what is stored with a vector, needs
// GetVectors too. GetIndex shows an index's settings and none of its vectors, so all but one of
// the profiles have it: code can see that an index is there, and has the right vector size.
// https://docs.aws.amazon.com/AmazonS3/latest/userguide/s3-vectors-access-management.html
var actions = map[string][]string{
	profileSearch:        {"s3vectors:GetIndex", "s3vectors:GetVectors", "s3vectors:ListVectors", "s3vectors:QueryVectors"},
	profileFill:          {"s3vectors:DeleteVectors", "s3vectors:GetIndex", "s3vectors:PutVectors"},
	profileMakeIndexes:   {"s3vectors:CreateIndex", "s3vectors:GetIndex", "s3vectors:UpdateMetadataConfiguration"},
	profileDeleteIndexes: {"s3vectors:DeleteIndex", "s3vectors:GetIndex"},
	profileListIndexes:   {"s3vectors:ListIndexes"},
}

// Offer is what a consumer may ask of a vector bucket: a profile, which says what the consumer
// may do, and the indexes that it is held to. No profile is the default, as none is the obvious
// one: the author says which.
func (Kind) Offer() offer.Offer {
	return offer.Offer{
		Description: "Access to the bucket's indexes and the vectors in them, and the bucket's name and ARN.",
		Requires:    []offer.Capability{offer.Principal},
		Several:     true,
		Settings: []schema.Field{
			{Name: profileSetting, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Required: true,
				Choices: []string{profileSearch, profileFill, profileMakeIndexes, profileDeleteIndexes, profileListIndexes},
				Description: "What the consumer may do: search (search an index, and read and list its vectors), fill (add, replace and remove vectors, and not read them), " +
					"make-indexes (make an index, and change which of its fields are for text search), delete-indexes (delete an index with all its vectors) " +
					"or list-indexes (see the names of all indexes in the bucket). For more than one, write an entry for each.",
				Example: profileSearch},
			{Name: indexSetting, Type: schema.StringType, LessSafe: schema.NoneLessSafe, RejectNumber: true, Pattern: indexPattern, PatternHint: indexHint, MaxLen: maxName, InLimit: true,
				Description: "The indexes that the profile is for: a whole name, or the start of some with a * at the end. Without it the profile is for every index in the bucket. " +
					"Not for list-indexes, which AWS cannot limit to some of them.",
				Example: "notes-*"},
		},
	}
}

// Outputs lists what other definitions may refer to.
func (Kind) Outputs(map[string]any) []string { return []string{"arn", "name"} }

// Edge says what each profile means.
func (Kind) Edge(_, settings map[string]any) offer.Edge {
	profile, _ := settings[profileSetting].(string)
	index, _ := settings[indexSetting].(string)
	e := offer.Edge{Type: profile, Description: "searches", Data: offer.DataToConsumer, Carries: offer.CarriesData}
	some, all := " some indexes of", " the indexes of"
	switch profile {
	case profileFill:
		e.Description, e.Data = "adds and removes vectors in", offer.DataToTarget
	case profileMakeIndexes:
		e.Description, e.Data, all = "makes", offer.DataToTarget, " indexes in"
		some = " some indexes in"
	case profileDeleteIndexes:
		e.Description, e.Data = "deletes", offer.DataToTarget
	case profileListIndexes:
		e.Description = "lists"
	}
	if index != "" {
		e.Description += some
	} else {
		e.Description += all
	}
	return e
}

// CheckConnection refuses an index that would do nothing: AWS asks for the permission to list
// indexes on the bucket, and so for all of them. It also refuses a name too short for any index.
func (Kind) CheckConnection(_ string, _, settings map[string]any, _ []offer.Capability) *schema.FieldError {
	index, given := settings[indexSetting].(string)
	if !given {
		return nil
	}
	if settings[profileSetting] == profileListIndexes {
		return &schema.FieldError{Code: diag.CodeConnectionIndexRefused, Field: indexSetting,
			Summary: "is not for the profile " + profileListIndexes + ", which shows the names of all indexes in the bucket: AWS cannot limit it to some",
			Hint:    "remove index, or use another profile. A function that knows the names of its indexes does not need " + profileListIndexes}
	}
	if len(index) < minName && !strings.HasSuffix(index, "*") {
		return &schema.FieldError{Code: diag.CodeFieldBadFormat, Field: indexSetting,
			Summary: fmt.Sprintf("is %q, and an index's name has %d to %d characters", index, minName, maxName),
			Hint:    "write the whole name, or put a * at the end for every index whose name starts so"}
	}
	return nil
}

// CheckLimitEntry refuses, in a function's limits, the profile that shows every caller's indexes.
func (Kind) CheckLimitEntry(settings map[string]any) *schema.FieldError {
	if settings[profileSetting] != profileListIndexes {
		return nil
	}
	return &schema.FieldError{Code: diag.CodeLimitTargetCannotNarrow, Field: profileSetting,
		Summary: "cannot be " + profileListIndexes + " in a limit: AWS cannot limit it to some indexes, so each caller would see the names of all callers' indexes",
		Hint:    "remove this entry. Name the caller's own index with another profile, or list indexes in a function without limits"}
}

// Statements is what a profile allows, on some indexes or, if index is empty, on all of the
// bucket's. The resource refers to the bucket's output. A connection uses it, and so does a limit
// (DD-37), whose index can hold ${name}, for a value that is filled in when the function runs. The
// index is used as it is, so the caller must have refused one with a wildcard but at the end, or a
// variable of IAM's, as the schema does.
//
// AWS checks list-indexes on the bucket itself, so an index changes nothing there. CheckConnection
// and CheckLimitEntry refuse the two together.
func Statements(profile, index string) ([]offer.IdentityPolicy, error) {
	allowed, ok := actions[profile]
	if !ok {
		return nil, fmt.Errorf("vector-bucket: unknown profile %q (parse should have rejected it)", profile)
	}
	on := "/index/*"
	if index != "" {
		on = "/index/" + index
	}
	if profile == profileListIndexes {
		on = ""
	}
	return []offer.IdentityPolicy{{Effect: "Allow", Actions: slices.Clone(allowed), Resources: []offer.Value{offer.RefTo("arn", on)}}}, nil
}

// Effects turns one connection into an IAM policy for the consumer's principal and, if the
// consumer can receive key-value data, the bucket's name and ARN as vector_bucket_name and
// vector_bucket_arn.
func (Kind) Effects(_ string, _, settings map[string]any, names []string, consumer []offer.Capability) ([]offer.Effect, error) {
	profile, _ := settings[profileSetting].(string)
	index, _ := settings[indexSetting].(string)
	statements, err := Statements(profile, index)
	if err != nil {
		return nil, err
	}
	var effects []offer.Effect
	for _, s := range statements {
		effects = append(effects, offer.PolicyWith(s))
	}
	if offer.Has(consumer, offer.KeyValue) {
		nameLen, arnLen := valueLengths(names)
		effects = append(effects,
			offer.Pair("vector_bucket_name", offer.RefTo("name", ""), nameLen),
			offer.Pair("vector_bucket_arn", offer.RefTo("arn", ""), arnLen),
		)
	}
	return effects, nil
}

// valueLengths are the lengths, in bytes, of the bucket's name and ARN as the consumer receives
// them. The names are what the naming policy chose, one per environment. The rest of the ARN
// varies by partition and region, so the bounds hold in all that rdk might ever target. An empty
// name, or none, is an environment where the name is not known: both lengths then have a lower
// bound only, and the consumer's size check says that it cannot be sure.
func valueLengths(names []string) (name, arn offer.Length) {
	if len(names) == 0 || slices.Contains(names, "") {
		return offer.AtLeast(minName), offer.AtLeast(shortestARN + minName)
	}
	shortest, longest := len(names[0]), len(names[0])
	for _, n := range names {
		shortest, longest = min(shortest, len(n)), max(longest, len(n))
	}
	return offer.Between(shortest, longest), offer.Between(shortestARN+shortest, longestARN+longest)
}

const (
	shortestARN = len("arn:aws:s3vectors:us-east-1:123456789012:bucket/")
	longestARN  = len("arn:aws-us-gov:s3vectors::123456789012:bucket/") + naming.MaxRegionLength
)

// DataHandled says that the vectors are in the environment's Region.
func (Kind) DataHandled(map[string]any, schema.DataIn) schema.DataHandled {
	return schema.DataHandled{Places: []schema.DataPlace{{}}, OldestTLS: schema.TLS12, AtRest: schema.AtRestOnlyAWSKey}
}
