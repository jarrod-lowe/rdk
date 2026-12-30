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

// Check validates p as Bytes would, without adding anything, so a caller can
// vet a path it did not build (one read from the manifest, say) by exactly the
// rules that govern one it did.
func (p Path) Check() error { return p.check() }

// FileSet is an in-memory description of files to write. Content is resolved
// to bytes at add time.
type FileSet struct {
	content map[Path][]byte

	// seeds are user-owned files rdk creates once and never touches again.
	// They are a separate list from content, not repo-root entries in it:
	// outside files (DD-14) are rdk's own, reconciled against a manifest, so
	// checkOutside keeps rejecting them, whereas a seed is the
	// opposite — created if absent, left alone for ever after. Mixing the two
	// would make "is this repo-root entry rdk's or the user's?" depend on
	// which caller added it.
	seeds map[Path][]byte

	// seedDirs are user-owned directories rdk creates once, by repo-relative
	// path, each with its files by name (see SeedDir).
	seedDirs map[string]map[string][]byte

	// executable and seedExecutable record which content entries and which
	// seeds are written 0o755. They are separate maps because content and
	// seeds are separate namespaces that may come to share a Path (a repo-root
	// outside file and a seed at the same place): one flag per path would let
	// one's bit leak onto, or be cleared from, the other, with nothing but
	// checkOutside keeping them apart. Each is a flag per path, not a
	// mode, so no caller can ask for an odd permission: rdk writes exactly two
	// shapes of file, and the Store owns both.
	executable     map[Path]bool
	seedExecutable map[Path]bool

	// outsideAllowed is the allow-list of repo-root content entries (DD-14
	// outside files). The caller that owns the list (apply) declares it with
	// AllowOutside; a repo-root content entry not on it is a generator bug,
	// refused by the Store. Empty by default, so a FileSet that never calls
	// AllowOutside cannot write outside the managed dir.
	outsideAllowed map[string]bool

	// removals are outside files to delete once the new managed tree is
	// published: repo-relative path to the sha256 the file must still have.
	// afterRemovals, if set, replaces a managed file once they have all been
	// done (see SettleAfterRemovals).
	removals map[string]string
	// outsideExpect is, per outside file to be written, the on-disk state the
	// plan was made against (see ExpectOutside).
	outsideExpect map[string]outsideState
	settleName    string
	settleContent []byte

	// expectManifest, when set, is the manifest the caller planned against
	// (see ExpectManifest): Materialize re-reads it under the lock.
	expectManifest        bool
	expectManifestName    string
	expectManifestContent []byte
	expectManifestPresent bool
}

// ExpectManifest records the managed file name (the manifest) as the caller
// read it when planning: its bytes, or that it was absent. Materialize re-reads
// it under the apply lock and refuses with ErrManifestChanged if it differs,
// because planning happens before the lock, so another apply may have
// published since and this plan (what to write, what to delete) is then built
// on a stale picture.
func (s *FileSet) ExpectManifest(name string, content []byte, present bool) {
	s.expectManifest = true
	s.expectManifestName = name
	s.expectManifestContent = append([]byte(nil), content...)
	s.expectManifestPresent = present
}

// NewFileSet returns an empty FileSet.
func NewFileSet() *FileSet {
	return &FileSet{content: map[Path][]byte{}, seeds: map[Path][]byte{}, seedDirs: map[string]map[string][]byte{}, executable: map[Path]bool{}, seedExecutable: map[Path]bool{},
		outsideAllowed: map[string]bool{}, removals: map[string]string{}, outsideExpect: map[string]outsideState{}}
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
	b, err := EncodeJSON(v)
	if err != nil {
		return err
	}
	s.content[p] = b
	delete(s.executable, p)
	return nil
}

// EncodeJSON is the text that JSON writes, for a caller that needs its hash. It is the
// single owner of the format JSON describes.
func EncodeJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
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
	for dir := range s.seedDirs {
		if overlap(dir, p.p) {
			return fmt.Errorf("repofs: seeds %q and %q conflict: one holds the other", dir, p.p)
		}
	}
	s.seeds[p] = data
	delete(s.seedExecutable, p)
	return nil
}

// DropSeed takes a seed out again, for a caller that finds the user has the same thing
// under another name. A path that is not a seed is left as it is.
func (s *FileSet) DropSeed(p Path) {
	delete(s.seeds, p)
	delete(s.seedExecutable, p)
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

// SeedDir adds a user-owned directory, with these files by their paths in it, for
// Materialize to create once. The unit is the directory, not the file: if anything is there,
// nothing is added to it, because in a directory of the user's a missing file is
// a decision; and it appears whole or not at all, so a run that is interrupted
// cannot leave half of it for the next to mistake for the user's.
func (s *FileSet) SeedDir(p Path, files map[string][]byte) error {
	if p.root != rootRepo {
		return fmt.Errorf("repofs: seed %q must be at the repo root, not inside the managed directory", p.p)
	}
	if err := p.check(); err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("repofs: seed directory %q has no files", p.p)
	}
	for name := range files {
		if name == "." || !fs.ValidPath(name) || strings.Contains(name, "\\") {
			return fmt.Errorf("repofs: %q in the seed directory %q is not a path inside it", name, p.p)
		}
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			if _, file := files[dir]; file {
				return fmt.Errorf("repofs: %q in the seed directory %q would be a file and a directory", dir, p.p)
			}
		}
	}
	for q := range s.seeds {
		if overlap(q.p, p.p) {
			return fmt.Errorf("repofs: seeds %q and %q conflict: one holds the other", q.p, p.p)
		}
	}
	for dir := range s.seedDirs {
		if overlap(dir, p.p) {
			return fmt.Errorf("repofs: seeds %q and %q conflict: one holds the other", dir, p.p)
		}
	}
	s.seedDirs[p.p] = files
	return nil
}

// overlap reports whether two clean paths are one, or one is inside the other.
func overlap(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// sortedNames returns a map's keys in deterministic order.
func sortedNames[V any](m map[string]V) []string {
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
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

// outsideEntries returns the repo-relative paths of every repo-root content
// entry, in deterministic order: DD-14's outside files.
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

// OutsideFiles returns a copy of the repo-root content entries, keyed by
// repo-relative path: what apply reconciles against the manifest.
func (s *FileSet) OutsideFiles() map[string][]byte {
	out := map[string][]byte{}
	for p, b := range s.content {
		if p.root == rootRepo {
			out[p.p] = append([]byte(nil), b...)
		}
	}
	return out
}

// ManagedFiles returns a copy of what will be in the managed directory, by path in it.
func (s *FileSet) ManagedFiles() map[string][]byte {
	out := map[string][]byte{}
	for _, p := range s.sortedPaths() {
		out[p] = bytes.Clone(s.managedBytes(p))
	}
	return out
}

// Seeds returns a copy of the files that Seed added, by repo-relative path.
func (s *FileSet) Seeds() map[string][]byte {
	out := map[string][]byte{}
	for _, p := range s.sortedSeeds() {
		out[p] = bytes.Clone(s.seedBytes(p))
	}
	return out
}

// ManagedLen reports the number of entries inside the managed dir, which is
// what an apply says it wrote there.
func (s *FileSet) ManagedLen() int { return len(s.sortedPaths()) }

// AllowOutside declares which repo-root content entries are legitimate outside
// files. The list is a parameter, not a constant of this package, because
// which files rdk may own outside rdk-managed/ is apply's decision (DD-14's
// rule 12), not the file layer's.
func (s *FileSet) AllowOutside(paths ...string) {
	for _, p := range paths {
		s.outsideAllowed[p] = true
	}
}

// RemoveOutside schedules the deletion of an outside file rdk wrote earlier,
// to happen after the new managed tree is published. wantHash is the sha256
// (hex) the file must still have: the Store re-checks it under the lock and
// refuses to delete anything else, so an edit made after apply reconciled is
// never destroyed. A file already gone is not an error.
func (s *FileSet) RemoveOutside(p, wantHash string) error {
	if err := AtRepoRoot(p).check(); err != nil {
		return err
	}
	if _, ok := s.content[AtRepoRoot(p)]; ok {
		return fmt.Errorf("repofs: %q is both written and removed", p)
	}
	s.removals[p] = wantHash
	return nil
}

// SettleJSON schedules the replacement of the managed file name with v,
// serialized exactly as JSON would, once every outside removal has been done.
// It exists for one thing: the manifest published with the new tree still
// names the files being removed (so a crash before they are gone loses
// nothing), and this swaps in the final manifest that does not.
func (s *FileSet) SettleJSON(name string, v any) error {
	b, err := EncodeJSON(v)
	if err != nil {
		return err
	}
	s.settleName = name
	s.settleContent = b
	return nil
}

// sortedRemovals returns the paths to remove, in deterministic order.
func (s *FileSet) sortedRemovals() []string {
	paths := make([]string, 0, len(s.removals))
	for p := range s.removals {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	return paths
}

// checkOutside rejects a set whose repo-root content entries are not all on
// the allow-list (writing anything else outside the managed dir is how apply
// clobbers files the user owns) or that name a path as both content and seed
// (content is rdk's, a seed the user's: one path cannot be both).
func (s *FileSet) checkOutside() error {
	for _, p := range s.outsideEntries() {
		if !s.outsideAllowed[p] {
			return fmt.Errorf("repofs: %s: not on the outside-file allow-list (DD-14)", p)
		}
		for q := range s.seeds {
			if q.p == p || strings.HasPrefix(q.p, p+"/") || strings.HasPrefix(p, q.p+"/") {
				return fmt.Errorf("repofs: %s: an outside file cannot also be, or sit under or over, the seed %s", p, q.p)
			}
		}
		for dir := range s.seedDirs {
			if overlap(dir, p) {
				return fmt.Errorf("repofs: %s: an outside file cannot also be, or sit under or over, the seed %s", p, dir)
			}
		}
	}
	return nil
}

// outsideState is what an outside file was when apply reconciled it: absent,
// or present with this sha256 (hex).
type outsideState struct {
	present bool
	hash    string
}

// ExpectOutside records the state p, an outside file to be written, had when
// the caller reconciled it: absent (present false), or present with content
// hashing to hash. Materialize re-reads it under the lock, before anything is
// written, and again just before writing it, and refuses with ErrOutsideEdited
// or ErrOutsideCollision if it changed, so an edit made after reconcile is
// never overwritten. Content already identical to what is to be written is
// accepted (overwriting it destroys nothing), as is a file that has vanished.
// A path with no expectation is written without the check.
func (s *FileSet) ExpectOutside(p string, present bool, hash string) {
	s.outsideExpect[p] = outsideState{present: present, hash: hash}
}
