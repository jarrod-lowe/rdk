// Package ghrepo holds the rules for a GitHub repository's identity: its
// owner/name and its numeric ids. They are shared by the deployment file's
// schema and path, by the remote parser and by the checks that tell an author
// where a moved field went, so they are spelt once, in a package that imports
// nothing of rdk.
package ghrepo

import (
	"regexp"
	"strings"
)

// MaxOwnerLen is the longest GitHub user or organisation name. The repository
// pattern cannot bound it (RE2 has no lookahead, and a pattern that allows
// single hyphens between runs of characters has no fixed length), so
// ValidRepository checks it.
const MaxOwnerLen = 39

// RepositoryPattern matches owner/name. Owner: alphanumerics with single
// hyphens between them, never leading or trailing (ValidRepository bounds its
// length). Name: letters, digits, dot, dash and underscore, 1 to 100
// characters, and not "." or ".." (the three alternatives are "starts with a
// non-dot", "starts with one dot and has more", and "starts with two dots and
// has more").
const RepositoryPattern = `^[A-Za-z0-9](?:-?[A-Za-z0-9])*/(?:[A-Za-z0-9_-][A-Za-z0-9._-]{0,99}|\.[A-Za-z0-9_-][A-Za-z0-9._-]{0,98}|\.\.[A-Za-z0-9._-]{1,98})$`

// IDPattern is a GitHub numeric id: digits, no leading zero (YAML would have
// dropped it, and GitHub's ids have none).
const IDPattern = `^[1-9][0-9]{0,19}$`

var (
	idRE         = regexp.MustCompile(IDPattern)
	repositoryRE = regexp.MustCompile(RepositoryPattern)
)

// ValidID reports whether s is a GitHub numeric id.
func ValidID(s string) bool { return idRE.MatchString(s) }

// ValidRepository reports whether s is an owner/name GitHub could have: the
// pattern, and an owner of at most MaxOwnerLen characters.
func ValidRepository(s string) bool {
	if !repositoryRE.MatchString(s) {
		return false
	}
	owner, _, _ := strings.Cut(s, "/")
	return len(owner) <= MaxOwnerLen
}
