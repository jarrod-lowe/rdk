// Package repofs is the only path through which rdk touches the filesystem.
// Components describe desired files in a FileSet and hand it to a Store; the
// Store owns security (rooted at the repo), directory creation, permissions,
// deterministic serialization, and atomic replacement.
package repofs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
)

// managedDirName mirrors apply.ManagedDir. repofs cannot import apply — apply
// already imports repofs, and the reverse would cycle — so the name is
// duplicated here rather than shared. A test in internal/apply asserts the two
// stay equal; if they ever drift, AtRepoRoot would silently accept a path that
// collides with the managed dir.
const managedDirName = "rdk-managed"

// Root is what a Path resolves against.
type Root int

const (
	rootManaged Root = iota
	rootRepo
)

// Path is a FileSet entry's location: a repo-relative path plus what it
// resolves against. It is opaque so that a bare string cannot become one —
// escaping the managed directory has to be a word someone typed, not a path
// that happened to climb.
type Path struct {
	p    string
	root Root
}

// Managed resolves under the directory being materialized. This is the
// ordinary case: everything rdk generates lives there and is replaced wholesale
// every apply.
func Managed(p string) Path { return Path{p: p, root: rootManaged} }

// AtRepoRoot resolves from the repository root, for the few files that cannot
// live in a directory rdk deletes and regenerates — CI workflows,
// agent-discovery files. DD-14 calls these outside files and requires manifest
// accounting for them, so they are an exception requiring justification
// (rule 12), not a convenience.
func AtRepoRoot(p string) Path { return Path{p: p, root: rootRepo} }

// check rejects anything that could resolve somewhere the caller did not name.
// Unclean paths are rejected rather than cleaned so that what a reader sees in
// the source is what lands on disk, with no normalization step in between to
// reason about.
func (p Path) check() error {
	if p.p == "" || p.p == "." {
		return fmt.Errorf("repofs: empty path")
	}
	if path.IsAbs(p.p) {
		return fmt.Errorf("repofs: %q is absolute", p.p)
	}
	if clean := path.Clean(p.p); clean != p.p {
		return fmt.Errorf("repofs: %q is not clean (want %q)", p.p, clean)
	}
	if p.p == ".." || strings.HasPrefix(p.p, "../") {
		return fmt.Errorf("repofs: %q escapes the directory it resolves against", p.p)
	}
	if p.root == rootRepo {
		// Two names for one location: the manifest would end up tracking a
		// file that gets wiped every apply (DD-14's scope decision).
		if p.p == managedDirName || strings.HasPrefix(p.p, managedDirName+"/") {
			return fmt.Errorf("repofs: %q is inside the managed dir %s", p.p, managedDirName)
		}
		if p.p == ScratchDir || strings.HasPrefix(p.p, ScratchDir+"/") {
			return fmt.Errorf("repofs: %q is inside rdk's scratch dir %s", p.p, ScratchDir)
		}
	}
	return nil
}

// FileSet is an in-memory description of files to write. Content is resolved
// to bytes at add time.
type FileSet struct {
	content map[Path][]byte

	// seeds are user-owned files rdk creates once and never touches again.
	// They are a separate list from content, not repo-root entries in it:
	// outside files (DD-14) are rdk's own, reconciled against a manifest, so
	// checkNoOutsideEntries keeps rejecting them, whereas a seed is the
	// opposite — created if absent, left alone for ever after. Mixing the two
	// would make "is this repo-root entry rdk's or the user's?" depend on
	// which caller added it.
	seeds map[Path][]byte

	// executable and seedExecutable record which content entries and which
	// seeds are written 0o755. They are separate maps because content and
	// seeds are separate namespaces that may come to share a Path (a repo-root
	// outside file and a seed at the same place): one flag per path would let
	// one's bit leak onto, or be cleared from, the other, with nothing but
	// checkNoOutsideEntries keeping them apart. Each is a flag per path, not a
	// mode, so no caller can ask for an odd permission: rdk writes exactly two
	// shapes of file, and the Store owns both.
	executable     map[Path]bool
	seedExecutable map[Path]bool
}

// NewFileSet returns an empty FileSet.
func NewFileSet() *FileSet {
	return &FileSet{content: map[Path][]byte{}, seeds: map[Path][]byte{}, executable: map[Path]bool{}, seedExecutable: map[Path]bool{}}
}

// Bytes adds a file from raw bytes. The constructors that build p (Managed,
// AtRepoRoot) do not validate; this is the first point that can return an
// error, so this is where validation happens.
func (s *FileSet) Bytes(p Path, data []byte) error {
	if err := p.check(); err != nil {
		return err
	}
	s.content[p] = data
	delete(s.executable, p)
	return nil
}

// Executable adds a file like Bytes and marks it executable (0o755). It is a
// separate method rather than a flag on Bytes so that the mode is a word
// someone typed at the call site: a plain Bytes call can never become
// executable by accident, and an executable one cannot lose the bit by an
// argument being left at its default. Scripts need this because git records
// the bit and a script that is not executable fails only when someone runs it.
func (s *FileSet) Executable(p Path, data []byte) error {
	if err := s.Bytes(p, data); err != nil {
		return err
	}
	s.executable[p] = true
	return nil
}

// JSON adds a file whose content is v serialized as deterministic JSON:
// two-space indent, sorted map keys (encoding/json), stdlib default escaping
// (so < > & appear as \uXXXX), trailing newline. This is the single owner of
// rdk's JSON output format (DD-1).
func (s *FileSet) JSON(p Path, v any) error {
	if err := p.check(); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return err
	}
	s.content[p] = buf.Bytes()
	delete(s.executable, p)
	return nil
}

// Seed adds a user-owned file for Materialize to create once, under the
// transaction lock, and never overwrite. Only repo-root paths are accepted: a
// seed inside the managed directory would be wiped by the very next apply,
// which is the opposite of "created once, then the user's". Path.check
// already refuses repo-root paths inside rdk-managed/ or .rdk/, so those are
// rejected here too, by the same rule as any outside file.
func (s *FileSet) Seed(p Path, data []byte) error {
	if p.root != rootRepo {
		return fmt.Errorf("repofs: seed %q must be at the repo root, not inside the managed directory", p.p)
	}
	if err := p.check(); err != nil {
		return err
	}
	// One seed cannot be a directory of another: the file would have to be
	// both. That is a generator bug, so it is refused here, naming both
	// paths, rather than surfacing at Materialize as an ErrUnsafePath that
	// blames the user's tree for something rdk asked for.
	for q := range s.seeds {
		if strings.HasPrefix(q.p, p.p+"/") || strings.HasPrefix(p.p, q.p+"/") {
			return fmt.Errorf("repofs: seeds %q and %q conflict: one would have to be a directory of the other", q.p, p.p)
		}
	}
	s.seeds[p] = data
	delete(s.seedExecutable, p)
	return nil
}

// SeedExecutable is Seed for a file that must be created executable (0o755),
// such as a hook the user is expected to edit. Like Seed it is written once
// and never touched again, mode included: if the user later clears the bit,
// that is their decision, and rdk does not restore it (DD-3).
func (s *FileSet) SeedExecutable(p Path, data []byte) error {
	if err := s.Seed(p, data); err != nil {
		return err
	}
	s.seedExecutable[p] = true
	return nil
}

// isExecutable reports whether the content entry at p was added through
// Executable; isSeedExecutable whether the seed at p was added through
// SeedExecutable.
func (s *FileSet) isExecutable(p Path) bool     { return s.executable[p] }
func (s *FileSet) isSeedExecutable(p Path) bool { return s.seedExecutable[p] }

// Permissions of the two shapes of file rdk writes. Windows is not a target
// (the spec and the generated scripts assume a POSIX shell), so these are
// plain POSIX bits and there is no attempt to model ACLs or the lack of an
// executable bit there. They are the permissions asked for: the OS applies
// the process umask, which rdk never overrides.
const (
	modeFile       fs.FileMode = 0o644
	modeExecutable fs.FileMode = 0o755
)

// modeFor is the one place a flag becomes a permission, shared by both Store
// implementations so they cannot disagree.
func modeFor(executable bool) fs.FileMode {
	if executable {
		return modeExecutable
	}
	return modeFile
}

// sortedSeeds returns the seeds' repo-relative paths in deterministic order,
// so that which seed fails first (and therefore which already exist after a
// failure) is the same on every run.
func (s *FileSet) sortedSeeds() []string {
	paths := make([]string, 0, len(s.seeds))
	for p := range s.seeds {
		paths = append(paths, p.p)
	}
	sort.Strings(paths)
	return paths
}

// seedBytes returns the content for a seed path added via Seed.
func (s *FileSet) seedBytes(p string) []byte {
	return s.seeds[Path{p: p, root: rootRepo}]
}

// Has reports whether a file is already in the set at p. It lets a generator
// that writes through a wrapper notice a path something else has claimed.
func (s *FileSet) Has(p Path) bool {
	_, ok := s.content[p]
	return ok
}

// Len reports the number of entries.
func (s *FileSet) Len() int { return len(s.content) }

// sortedPaths returns the managed entries' paths, in deterministic order.
// Repo-root entries are surfaced separately via outsideEntries: a Store
// materializing the managed tree must not see them mixed in with what it's
// about to write.
func (s *FileSet) sortedPaths() []string {
	paths := make([]string, 0, len(s.content))
	for p := range s.content {
		if p.root == rootManaged {
			paths = append(paths, p.p)
		}
	}
	sort.Strings(paths)
	return paths
}

// managedBytes returns the content for a managed-root path added via Bytes or
// JSON.
func (s *FileSet) managedBytes(p string) []byte {
	return s.content[Path{p: p, root: rootManaged}]
}

// outsideEntries returns the repo-relative paths of every repo-root entry, in
// deterministic order. A non-empty result means the set cannot be
// materialized yet: writing these needs DD-14's manifest reconcile, which
// isn't wired.
func (s *FileSet) outsideEntries() []string {
	var paths []string
	for p := range s.content {
		if p.root == rootRepo {
			paths = append(paths, p.p)
		}
	}
	sort.Strings(paths)
	return paths
}

// checkNoOutsideEntries rejects a set containing any repo-root entry. Outside
// files need DD-14's manifest reconcile — hard error on a pre-existing unknown
// file, hash comparison against the manifest, the stale-file delete. None of
// that is wired, and writing them blindly is how apply clobbers files the user
// owns.
func (s *FileSet) checkNoOutsideEntries() error {
	outside := s.outsideEntries()
	if len(outside) == 0 {
		return nil
	}
	return fmt.Errorf("repofs: %s: outside files are not yet supported (needs DD-14's manifest reconcile)", outside[0])
}
