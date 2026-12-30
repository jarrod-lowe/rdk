package schema

import (
	"path"
	"strings"
)

// FetchedDir is where rdk fetch keeps its copies of files that are somewhere else, a directory for
// each definition that wants some (DD-48). It is not in rdk-managed/, which rdk apply makes anew
// from what is in the repository.
const FetchedDir = "rdk-fetched"

// FetchedPath is where the copy of a definition's file is, from the root of the repository.
func FetchedPath(definition, file string) string { return path.Join(FetchedDir, definition, file) }

// FetchedFile is one file from somewhere else that a definition needs a copy of.
type FetchedFile struct {
	Name    string // of the copy, in the definition's directory
	Address string // https, without a user or a password
	Field   string // of the definition, that has the address
}

// Shown is the address for a message, without what is after a ?, which can be a key.
func (f FetchedFile) Shown() string {
	if before, _, ok := strings.Cut(f.Address, "?"); ok {
		return before + "?..."
	}
	return f.Address
}

// FetchedChange is what differs between a copy and the file as it is now, in sentences. All text
// from the file is quoted.
type FetchedChange struct {
	// Breaks is what the project's own connections use, and that has changed.
	Breaks []string
	// Others is the rest.
	Others []string
	// Before and After are the versions that the two say they are, or "".
	Before, After string
}

// Same reports whether nothing differs.
func (c FetchedChange) Same() bool { return len(c.Breaks)+len(c.Others) == 0 }
