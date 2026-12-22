package repofs

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/manifest"
)

// outsideFileError is a failure writing or removing one of DD-14's outside
// files during Materialize. It is a wrapper like seedPathError: errors.Is sees
// straight through it to the cause (ErrUnsafePath, say), and OutsideFilePath
// names the file, which the caller cannot otherwise know.
type outsideFileError struct {
	path     string
	removing bool
	err      error
}

func (e *outsideFileError) Error() string {
	verb := "writing"
	if e.removing {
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
	if manifest.Hash(b) != wantHash {
		return errOutsideEdited(name)
	}
	return s.root.Remove(name)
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
	return nil
}

// writeOutsideFiles and removeOutsideFiles run the outside-file steps of
// Materialize. Writes come first, before the managed tree is published;
// removals after. See DD-14's note on ordering.
func (s *osStore) writeOutsideFiles(set *FileSet) error {
	for _, p := range set.outsideEntries() {
		mode := modeFor(set.isExecutable(AtRepoRoot(p)))
		if err := s.writeOutside(p, set.content[AtRepoRoot(p)], mode); err != nil {
			return &outsideFileError{path: p, err: err}
		}
	}
	return nil
}

func (s *osStore) removeOutsideFiles(managedDir string, set *FileSet) error {
	for _, p := range set.sortedRemovals() {
		if err := s.removeOutside(p, set.removals[p]); err != nil {
			return &outsideFileError{path: p, removing: true, err: err}
		}
	}
	if set.settleName != "" {
		if err := s.settleManifest(managedDir, set.settleName, set.settleContent); err != nil {
			return &outsideFileError{path: path.Join(managedDir, set.settleName), removing: true, err: err}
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
	if manifest.Hash(b) != wantHash {
		return errOutsideEdited(name)
	}
	delete(m.files, name)
	delete(m.executable, name)
	return nil
}
