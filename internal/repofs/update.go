package repofs

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
)

// checkUpdate checks that every file of an Update is inside dir, whoever chose the names.
func checkUpdate(dir string, write map[string][]byte, remove []string) error {
	for _, name := range append(slices.Collect(maps.Keys(write)), remove...) {
		if !fs.ValidPath(name) || !strings.HasPrefix(name, dir+"/") {
			return fmt.Errorf("%q is not a file in %s/", name, dir)
		}
	}
	return nil
}

// Update takes the locks as Materialize does, whose comments say why each read is where it is.
func (s *osStore) Update(dir string, write map[string][]byte, remove []string) (err error) {
	if err := checkUpdate(dir, write, remove); err != nil {
		return err
	}
	if err := s.ensureScratchDir(); err != nil {
		return err
	}
	unlocked := func() error {
		switch held, err := s.readLockFile(scratchLock); {
		case err == nil:
			return lockedErrorFor(held)
		case !os.IsNotExist(err):
			return err
		}
		return nil
	}
	if err := unlocked(); err != nil {
		return err
	}
	if _, err := s.acquireLock(scratchApplyLock, ""); err != nil {
		return err
	}
	defer func() {
		if relErr := s.ReleaseLock(); relErr != nil && err == nil {
			err = relErr
		}
	}()
	if err := unlocked(); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(write)) {
		if err := s.writeOutside(name, write[name], modeFile); err != nil {
			return &outsideFileError{path: name, err: err}
		}
	}
	for _, name := range slices.Sorted(slices.Values(remove)) {
		if err := s.removeRegular(name); err != nil {
			return &outsideFileError{path: name, removing: true, err: err}
		}
		if parent := path.Dir(name); parent != dir {
			_ = s.root.Remove(parent) // which only works if nothing is left in it
		}
	}
	return nil
}

func (s *osStore) removeRegular(name string) error {
	if err := s.checkPathComponents(path.Dir(name)); err != nil {
		return err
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
	return s.root.Remove(name)
}

// Update mirrors osStore's.
func (m *Mem) Update(dir string, write map[string][]byte, remove []string) (err error) {
	if err := checkUpdate(dir, write, remove); err != nil {
		return err
	}
	if held, err := m.readLockFile(scratchLock); err == nil {
		return lockedErrorFor(held)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if _, err := m.acquireLock(scratchApplyLock, ""); err != nil {
		return err
	}
	defer func() {
		if relErr := m.ReleaseLock(); relErr != nil && err == nil {
			err = relErr
		}
	}()
	for _, name := range slices.Sorted(maps.Keys(write)) {
		if err := m.writeOutside(name, write[name], false); err != nil {
			return &outsideFileError{path: name, err: err}
		}
	}
	for _, name := range remove {
		delete(m.files, name)
		delete(m.executable, name)
	}
	return nil
}
