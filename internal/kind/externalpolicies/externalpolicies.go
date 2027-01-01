// Package externalpolicies is the external-policies kind: policies that several repositories take
// from one git repository, each at a version that it chooses (DD-79). Like config it has a schema
// and no module. `rdk fetch` keeps copies of the policies, and internal/sharedpolicies reads them.
package externalpolicies

import (
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/ghrepo"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Name is the kind's name.
const Name = "external-policies"

const (
	repositoryField = "repository"
	// VersionField is the field with the tag.
	VersionField = "version"

	host = "https://github.com/"
	// maxVersion is more than any version needs, so that a message stays short.
	maxVersion = 50
)

// Kind is the external-policies kind.
type Kind struct{}

// New returns the external-policies kind.
func New() Kind { return Kind{} }

// Name is the kind's name as written in a definition file's `kind:` field.
func (Kind) Name() string { return Name }

// Schema returns the field metadata.
func (Kind) Schema() schema.Kind {
	return schema.Kind{
		Name: Name,
		Description: "Policies that several repositories share, from one git repository with version tags. `rdk fetch` keeps copies of them in rdk-fetched/, and `rdk apply` uses the copies beside the policies in rdk/. " +
			"A default in rdk/ comes before a shared one. The source has them in its own rdk/, where every file has to be a policy: only config.yaml and deployments/ are passed over.",
		Data:     schema.HandlesNoData,
		Validate: validate,
		Fields: []schema.Field{
			{Name: "name", Type: schema.IdentifierType, Required: true,
				Description: "What this source is called here, a resource name. It is the directory of the copies in rdk-fetched/, and is in no name in AWS.",
				Example:     "house-rules"},
			{Name: "description", Type: schema.StringType, Required: true,
				Description: "What the policies are for; feeds generated documentation.",
				Example:     "What all our repositories share"},
			{Name: repositoryField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Required: true, MaxLen: 200,
				Description: "The address of the repository with the policies, on github.com. `rdk fetch` reads a private one as you, with gh.",
				Example:     "https://github.com/acme/rdk-policies"},
			{Name: VersionField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Required: true, MaxLen: maxVersion,
				Pattern: `^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`, PatternHint: "a tag of that repository such as v1.2.0, and not a branch, whose content changes",
				Description: "Which version to take: a tag of the repository, of the form v1.2.0. After a change, run `rdk fetch` and `rdk apply`.",
				Example:     "v1.2.0"},
		},
	}
}

func validate(attrs map[string]any) *schema.FieldError {
	s := FromAttrs(attrs)
	if !strings.HasPrefix(s.URL, host) || !ghrepo.ValidRepository(s.Repository()) || strings.HasSuffix(s.URL, ".git") {
		return &schema.FieldError{Code: diag.CodeFieldBadFormat, Field: repositoryField,
			Summary: `"` + repositoryField + `" is not the address of a repository on github.com`,
			Hint:    "write it as " + host + "<owner>/<name>, with nothing after the name. Other git hosts are not supported"}
	}
	return nil
}

// Source is what a definition asks for.
type Source struct {
	URL     string // https://github.com/<owner>/<name>
	Version string
}

// FromAttrs reads a definition's attributes.
func FromAttrs(attrs map[string]any) Source {
	var s Source
	s.URL, _ = attrs[repositoryField].(string)
	s.Version, _ = attrs[VersionField].(string)
	return s
}

// Repository is the owner and the name.
func (s Source) Repository() string { return strings.TrimPrefix(s.URL, host) }

// Archive is the address of everything in the repository at the version, as a tar file with gzip.
func (s Source) Archive() string {
	return "https://codeload.github.com/" + s.Repository() + "/tar.gz/refs/tags/" + s.Version
}

// String is the source for a message.
func (s Source) String() string { return s.URL + " at " + s.Version }
