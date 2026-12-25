package repofs

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"runtime"
	"strings"
	"syscall"

	"github.com/jarrod-lowe/rdk/internal/manifest"
)

// outsideFileError is a failure writing or removing one of DD-14's outside
// files during Materialize. It is a wrapper like seedPathError: errors.Is sees
// straight through it to the cause (ErrUnsafePath, say), and OutsideFilePath
// names the file, which the caller cannot otherwise know.
type outsideFileError struct {
	path     string
	removing bool
	settling bool // the final manifest write, after the removals
	err      error
}

func (e *outsideFileError) Error() string {
	verb := "writing"
	switch {
	case e.settling:
		verb = "writing the final manifest"
	case e.removing:
		verb = "removing"
	}
	return fmt.Sprintf("%s %s: %v", verb, e.path, e.err)
}
func (e *outsideFileError) Unwrap() error { return e.err }

// OutsideFilePath reports the repo-relative path of the outside file that made
// Materialize fail, and whether it was being removed rather than written, if
// err (or anything it wraps) is such a failure. Writes happen before the
// managed tree is published (which is then untouched); removals after it
// (which is then correct), so the caller's advice differs.
func OutsideFilePath(err error) (p string, removing bool, ok bool) {
	var e *outsideFileError
	if errors.As(err, &e) {
		return e.path, e.removing, true
	}
	return "", false, false
}

// OutsideOp is what a failed outside-file step was doing.
type OutsideOp int

const (
	OutsideWrite  OutsideOp = iota // writing a file before the managed tree is published
	OutsideRemove                  // removing a stale file after it is
	OutsideSettle                  // replacing the manifest once the removals are done
)

// NewOutsideFileError builds the error Materialize returns for a failed
// outside-file step, for Store wrappers and tests that need to produce one.
func NewOutsideFileError(p string, op OutsideOp, err error) error {
	return &outsideFileError{path: p, removing: op != OutsideWrite, settling: op == OutsideSettle, err: err}
}

// OutsideFileSettle reports whether err is the failure to write the final
// manifest after stale outside files were removed: the files are gone, but the
// published manifest still names them, so a re-run is needed to settle it.
func OutsideFileSettle(err error) bool {
	var e *outsideFileError
	return errors.As(err, &e) && e.settling
}

// ErrOutsideEdited and ErrOutsideCollision are why a write is refused under the
// lock: the file was edited, or appeared, after apply reconciled it.
var (
	ErrOutsideEdited    = errors.New("outside file edited since it was checked")
	ErrOutsideCollision = errors.New("outside file appeared since it was checked")
)

// errOutsideEdited is why a removal is refused: the file no longer has the
// content rdk wrote, so it is the user's work now.
func errOutsideEdited(p string) error {
	return fmt.Errorf("%s changed since rdk checked it; not deleting it", p)
}

// writeOutside writes one outside file atomically: the complete content goes
// to a temporary name in the target's own directory (created with its final
// mode, so no window shows it with another), then is renamed over the target.
// A reader of the target sees the old file or the new one, never a partial.
// The temporary lives beside the target, not in ScratchDir, so the rename
// stays inside one directory and cannot cross a filesystem boundary.
//
// A target that is not a regular file (a symlink would be replaced, a
// directory cannot be) is refused, and so is a symlinked parent.
func (s *osStore) writeOutside(name string, data []byte, mode fs.FileMode) error {
	dir := path.Dir(name)
	if dir != "." {
		if err := s.checkPathComponents(dir); err != nil {
			return err
		}
		if err := s.root.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	switch info, err := s.root.Lstat(name); {
	case err == nil && !info.Mode().IsRegular():
		return &unsafePathError{err: fmt.Errorf("%s is a %s, not a file", name, modeKind(info.Mode()))}
	case err != nil && !os.IsNotExist(err):
		return err
	}
	s.removeOutsideTemps(name)
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return err
	}
	tmp := name + "." + hex.EncodeToString(suffix) + ".tmp"
	f, err := s.root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		_ = s.root.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		_ = s.root.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = s.root.Remove(tmp)
		return err
	}
	if err := s.root.Rename(tmp, name); err != nil {
		_ = s.root.Remove(tmp)
		return err
	}
	// Until the directory entry is flushed, a power loss can lose the rename
	// while a manifest published later survives and names its content. The
	// chain is synced too: MkdirAll may have just created the parents.
	return s.syncDirChain(dir)
}

// outsideTempPattern is rdk's own temporary naming in writeOutside: the
// target's base name, ".", sixteen lower-case hex digits, ".tmp".
func outsideTempPattern(base string) *regexp.Regexp {
	return regexp.MustCompile("^" + regexp.QuoteMeta(base) + `\.[0-9a-f]{16}\.tmp$`)
}

// removeOutsideTemps deletes leftovers of a crashed writeOutside of name: only
// regular files in name's own directory matching rdk's temporary naming for
// that name. Called under the apply lock, so none is in use; best effort,
// since a stray temp is garbage, not a hazard, and must not fail an apply.
func (s *osStore) removeOutsideTemps(name string) {
	dir := path.Dir(name)
	entries, err := fs.ReadDir(s.root.FS(), dir)
	if err != nil {
		return
	}
	re := outsideTempPattern(path.Base(name))
	for _, e := range entries {
		if e.Type().IsRegular() && re.MatchString(e.Name()) {
			_ = s.root.Remove(path.Join(dir, e.Name()))
		}
	}
}

// syncDir flushes the directory dir (repo-relative) so entries created,
// renamed or removed in it survive a power loss. Windows has no equivalent, as
// HoldLock's doc comment says, so it does nothing there.
func (s *osStore) syncDir(dir string) error {
	if onDirSync != nil {
		if err := onDirSync(dir); err != nil {
			return err
		}
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	f, err := s.root.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// syncDirChain syncs dir and each ancestor up to the repo root, which is what
// makes a directory created on the way durable as well as the entry in it.
func (s *osStore) syncDirChain(dir string) error {
	for {
		if err := s.syncDir(dir); err != nil {
			return err
		}
		if dir == "." || dir == "" {
			return nil
		}
		dir = path.Dir(dir)
	}
}

// syncPublish flushes what the displace and publish renames changed: the
// parent of managedDir (where it was displaced from and published to) and the
// scratch dir (which took the old tree and gave up the new one).
func (s *osStore) syncPublish(managedDir string) error {
	if err := s.syncDir(path.Dir(managedDir)); err != nil {
		return err
	}
	return s.syncDir(ScratchDir)
}

// notDurableError is ErrPublishNotDurable with its cause.
type notDurableError struct{ err error }

func (e *notDurableError) Error() string        { return "flushing the published tree: " + e.err.Error() }
func (e *notDurableError) Unwrap() error        { return e.err }
func (e *notDurableError) Is(target error) bool { return target == ErrPublishNotDurable }

// checkManifestUnchanged is FileSet.ExpectManifest's check, under the lock.
func (s *osStore) checkManifestUnchanged(managedDir string, set *FileSet) error {
	if !set.expectManifest {
		return nil
	}
	b, err := s.root.ReadFile(path.Join(managedDir, set.expectManifestName))
	present := err == nil
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return compareManifest(set, b, present)
}

func compareManifest(set *FileSet, b []byte, present bool) error {
	if present != set.expectManifestPresent || !bytes.Equal(b, set.expectManifestContent) {
		return fmt.Errorf("%w: another rdk apply changed %s/ while this one was planning; re-run", ErrManifestChanged, managedDirName)
	}
	return nil
}

// removeOutside deletes an outside file rdk wrote, but only while it still has
// the content rdk wrote. Already gone is fine.
func (s *osStore) removeOutside(name, wantHash string) error {
	if dir := path.Dir(name); dir != "." {
		if err := s.checkPathComponents(dir); err != nil {
			return err
		}
	}
	info, err := s.root.Lstat(name)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return &unsafePathError{err: fmt.Errorf("%s is a %s, not a file", name, modeKind(info.Mode()))}
	}
	b, err := s.root.ReadFile(name)
	if err != nil {
		return err
	}
	if manifest.Hash(manifest.LF(b)) != wantHash {
		return errOutsideEdited(name)
	}
	if err := s.root.Remove(name); err != nil {
		return err
	}
	s.removeOutsideTemps(name)
	return s.syncDir(path.Dir(name))
}

// settleManifest atomically replaces the managed file name with data: the
// complete file is written in ScratchDir, then renamed over the published one.
func (s *osStore) settleManifest(managedDir, name string, data []byte) error {
	tmp, err := s.writeScratchTemp("settle", data, true, modeFile)
	if err != nil {
		return err
	}
	if err := s.root.Rename(tmp, path.Join(managedDir, name)); err != nil {
		_ = s.root.Remove(tmp)
		return err
	}
	return s.syncDir(managedDir)
}

// writeOutsideFiles and removeOutsideFiles run the outside-file steps of
// Materialize. Writes come first, before the managed tree is published;
// removals after. See DD-14's note on ordering.
func (s *osStore) writeOutsideFiles(set *FileSet) error {
	// Every expectation is checked before the first write, so a file changed
	// since reconcile aborts the apply before it has touched any other.
	for _, p := range set.outsideEntries() {
		if err := s.recheckOutside(set, p); err != nil {
			return &outsideFileError{path: p, err: err}
		}
	}
	for _, p := range set.outsideEntries() {
		if beforeOutsideWrite != nil {
			beforeOutsideWrite(p)
		}
		// Again, immediately before the write, narrowing the window to the
		// read and the rename.
		if err := s.recheckOutside(set, p); err != nil {
			return &outsideFileError{path: p, err: err}
		}
		mode := modeFor(set.isExecutable(AtRepoRoot(p)))
		if err := s.writeOutside(p, set.content[AtRepoRoot(p)], mode); err != nil {
			return &outsideFileError{path: p, err: err}
		}
	}
	return nil
}

// recheckOutside refuses to overwrite p if it is not in the state the plan
// expected. Not a regular file is left for writeOutside to refuse.
func (s *osStore) recheckOutside(set *FileSet, p string) error {
	want, ok := set.outsideExpect[p]
	if !ok {
		return nil
	}
	if dir := path.Dir(p); dir != "." {
		if err := s.checkPathComponents(dir); err != nil {
			return err
		}
	}
	info, err := s.root.Lstat(p)
	if os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR) {
		return checkOutsideState(p, want, nil, false, set.content[AtRepoRoot(p)])
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	b, err := s.root.ReadFile(p)
	if err != nil {
		return err
	}
	return checkOutsideState(p, want, b, true, set.content[AtRepoRoot(p)])
}

// checkOutsideState compares what is on disk with what the plan expected. Windows line
// endings are not a change.
func checkOutsideState(p string, want outsideState, b []byte, present bool, planned []byte) error {
	if !present || bytes.Equal(manifest.LF(b), planned) {
		return nil
	}
	if !want.present {
		return fmt.Errorf("%w: %s appeared after rdk checked it", ErrOutsideCollision, p)
	}
	if manifest.Hash(manifest.LF(b)) != want.hash {
		return fmt.Errorf("%w: %s changed after rdk checked it", ErrOutsideEdited, p)
	}
	return nil
}

// mem version of recheckOutside.
func (m *Mem) recheckOutside(set *FileSet, p string) error {
	want, ok := set.outsideExpect[p]
	if !ok {
		return nil
	}
	b, present := m.files[p]
	return checkOutsideState(p, want, b, present, set.content[AtRepoRoot(p)])
}

func (s *osStore) removeOutsideFiles(managedDir string, set *FileSet) error {
	for _, p := range set.sortedRemovals() {
		if err := s.removeOutside(p, set.removals[p]); err != nil {
			return &outsideFileError{path: p, removing: true, err: err}
		}
	}
	if set.settleName != "" {
		if err := s.settleManifest(managedDir, set.settleName, set.settleContent); err != nil {
			return &outsideFileError{path: path.Join(managedDir, set.settleName), removing: true, settling: true, err: err}
		}
	}
	return nil
}

// memWriteOutside, memRemoveOutside mirror the osStore versions over Mem's map.
func (m *Mem) writeOutside(name string, data []byte, executable bool) error {
	parts := strings.Split(name, "/")
	for i := 1; i < len(parts); i++ {
		parent := strings.Join(parts[:i], "/")
		if _, ok := m.files[parent]; ok {
			return &unsafePathError{err: fmt.Errorf("%s is a file, not a directory", parent)}
		}
	}
	if _, ok := m.files[name]; !ok {
		for p := range m.files {
			if strings.HasPrefix(p, name+"/") {
				return &unsafePathError{err: fmt.Errorf("%s is a directory, not a file", name)}
			}
		}
	}
	m.files[name] = append([]byte(nil), data...)
	m.executable[name] = executable
	return nil
}

func (m *Mem) removeOutside(name, wantHash string) error {
	parts := strings.Split(name, "/")
	for i := 1; i < len(parts); i++ {
		parent := strings.Join(parts[:i], "/")
		if _, ok := m.files[parent]; ok {
			return &unsafePathError{err: fmt.Errorf("%s is a file, not a directory", parent)}
		}
	}
	b, ok := m.files[name]
	if !ok {
		for p := range m.files {
			if strings.HasPrefix(p, name+"/") {
				return &unsafePathError{err: fmt.Errorf("%s is a directory, not a file", name)}
			}
		}
		return nil
	}
	if manifest.Hash(manifest.LF(b)) != wantHash {
		return errOutsideEdited(name)
	}
	delete(m.files, name)
	delete(m.executable, name)
	return nil
}
