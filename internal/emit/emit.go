// Package emit is the contract between code-generating kinds and the generator.
// It is a leaf package because kind imports each kind's package, and a kind's
// Generate method must name these types in its signature; defining them in
// kind, or in generate, would be an import cycle.
package emit

import (
	"encoding/json"

	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Context is everything a generating kind needs besides its own definition.
// A struct so that a later addition does not change every Generate signature.
type Context struct {
	// ModulePath is the repository's Go module path, from go.mod. Empty when
	// no definition generates code: apply does not read go.mod then.
	ModulePath string
	// Limits is the definition's own limits, resolved.
	Limits []offer.Limit
	// Callers says how other definitions call this one, a function. There are none if it says
	// itself what it takes. Several differ only in their name, and in Message, Method and Tells.
	Callers []schema.Caller
	// Limited has the names of the project's functions that have limits.
	Limited map[string]bool
	// TokenScopes is every scope that a login token of the project can have, as the token has
	// it, by the definition that issues it and the scope's name there.
	TokenScopes map[string]map[string]string
	// GoRequires is what the generated code of the whole project needs, sorted by path. The
	// files that all definitions share have to be the same for each.
	GoRequires []GoRequire
	// Connected is what the definition connects to, one for each entry, in the graph's order.
	Connected []Connected
	// Schemas is the Go package with the types of the project's schemas, by the files' names.
	Schemas map[string][]byte
	// ToldApart finds what tells messages of several schemas apart: a field, and its value in each, as text.
	ToldApart func(schemas []string) (field string, values []string, ok bool)
	// Bundled gives schemas for a JSON file that other projects read, by their names: each of uses, and what goes in $defs at
	// the top of that file, where every $ref leads.
	Bundled func(uses []string) (used, defs map[string]json.RawMessage, err error)
	// Classification is that of the definition's data, or policy.Unclassified. It is empty in a project
	// with no data classifications.
	Classification string
}

// Connected is the other end of a connection, as the resolver checked it.
type Connected struct {
	Target, Kind string
	// Entry is which of the entries for the target it is, from 0.
	Entry int
	// Attrs are the target's, with what its document says, and Settings the connection's.
	Attrs, Settings map[string]any
}

// Emitter receives the files a definition generates. Every method refuses to
// silently overwrite: two definitions that produce different content for one
// path are a generator bug, and last-write-wins would make the output depend
// on definition order.
type Emitter interface {
	// Managed adds a file under rdk-managed/, owned by this definition alone.
	// Emitting the same path twice is an error, even with identical content.
	Managed(path string, data []byte) error
	// Shared adds a file under rdk-managed/ that several definitions need,
	// such as the runtime package every Lambda imports. Emitting identical
	// content again is a no-op; different content for the same path is an
	// error.
	Shared(path string, data []byte) error
	// Seed adds a user-owned file at path, relative to the repository root.
	// It is created once and never overwritten. Emitting the same path twice
	// is an error.
	Seed(path string, data []byte) error
	// SeedExecutable is Seed for a file created executable (0o755), such as a
	// script the user is meant to edit. The mode is set once, at creation: if
	// the user later clears the bit, rdk does not restore it. Seed and
	// SeedExecutable share one namespace, so the same path through either is
	// an error.
	SeedExecutable(path string, data []byte) error
	// SeedDir adds a user-owned directory with its files, by their paths in it. The unit is
	// the directory: if one is there, whatever it holds, nothing is added to it.
	SeedDir(path string, files map[string][]byte) error
}

// GoRequire is a module the generated Go code imports, and the lowest version
// of it that code is tested against.
type GoRequire struct{ Path, Version string }
