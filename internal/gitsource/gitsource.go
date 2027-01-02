// Package gitsource is a repository on github.com that a definition takes files from, at a version that it chooses: the
// fields of such a definition, the copies that rdk fetch keeps of the files, and the record of what those are copies of.
// external-policies (DD-79) and external-schemas (DD-89) are such definitions. What the files are is theirs to say.
package gitsource

import (
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/ghrepo"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

const (
	repositoryField = "repository"
	// VersionField is the field with the tag.
	VersionField = "version"

	host = "https://github.com/"
	// maxVersion is more than any version needs, so that a message stays short.
	maxVersion = 50
)

// Fields are those that say what to take. what is in the repository, such as the policies.
func Fields(what, example string) []schema.Field {
	return []schema.Field{
		{Name: repositoryField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Required: true, MaxLen: 200,
			Description: "The address of the repository with the " + what + ", on github.com. `rdk fetch` reads a private one as you, with gh.",
			Example:     example},
		{Name: VersionField, Type: schema.StringType, LessSafe: schema.NoneLessSafe, Required: true, MaxLen: maxVersion,
			Pattern: `^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`, PatternHint: "a tag of that repository such as v1.2.0, and not a branch, whose content changes",
			Description: "Which version to take: a tag of the repository, of the form v1.2.0. After a change, run `rdk fetch` and `rdk apply`.",
			Example:     "v1.2.0"},
	}
}

// Validate is what is wrong with the address of a repository.
func Validate(attrs map[string]any) *schema.FieldError {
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
