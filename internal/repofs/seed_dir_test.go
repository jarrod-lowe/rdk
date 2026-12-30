package repofs

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func addSeedDir(t *testing.T, set *FileSet, p string, files map[string]string) {
	t.Helper()
	b := map[string][]byte{}
	for name, s := range files {
		b[name] = []byte(s)
	}
	if err := set.SeedDir(AtRepoRoot(p), b); err != nil {
		t.Fatal(err)
	}
}

func TestMaterializeCreatesASeedDirectoryWhole(t *testing.T) {
	forEachSeedBackend(t, func(t *testing.T, b seedBackend) {
		set := managedSet(t, "new")
		addSeedDir(t, set, "terraform/x", map[string]string{"main.tf": "m", "outputs.tf": "o", "src/deep/.x": "d"})
		if err := b.store.Materialize("managed", set); err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]string{"main.tf": "m", "outputs.tf": "o", "src/deep/.x": "d"} {
			if got, ok := b.read(t, "terraform/x/"+name); !ok || string(got) != want {
				t.Errorf("%s = %q (exists %v)", name, got, ok)
			}
		}
	})
}

// The unit is the directory: a file the user removed from it, or never had, is
// not put back.
func TestMaterializeLeavesAnExistingSeedDirectoryAlone(t *testing.T) {
	forEachSeedBackend(t, func(t *testing.T, b seedBackend) {
		b.put(t, "terraform/x/mine.tf", []byte("mine"))
		set := managedSet(t, "new")
		addSeedDir(t, set, "terraform/x", map[string]string{"main.tf": "m"})
		if err := b.store.Materialize("managed", set); err != nil {
			t.Fatal(err)
		}
		if _, ok := b.read(t, "terraform/x/main.tf"); ok {
			t.Error("a file was added to a directory the user owns")
		}
		if got, _ := b.read(t, "terraform/x/mine.tf"); string(got) != "mine" {
			t.Errorf("mine.tf = %q", got)
		}
	})
}

func TestMaterializeRefusesASeedDirectoryBehindAFile(t *testing.T) {
	for planted, want := range map[string]error{"terraform": ErrUnsafePath, "terraform/x": ErrSeedTarget} {
		forEachSeedBackend(t, func(t *testing.T, b seedBackend) {
			b.put(t, planted, []byte("a file"))
			set := managedSet(t, "new")
			addSeedDir(t, set, "terraform/x", map[string]string{"main.tf": "m"})
			err := b.store.Materialize("managed", set)
			if !errors.Is(err, want) {
				t.Errorf("%s: err = %v, want %v", planted, err, want)
			}
			if p, ok := SeedPath(err); !ok || p != "terraform/x" {
				t.Errorf("SeedPath = %q, %v", p, ok)
			}
			if _, ok := b.read(t, "managed/f.txt"); ok {
				t.Error("the managed tree was published")
			}
		})
	}
}

// A symbolic link is never written through, whether it is the directory, the one
// above it, or points inside the repository or out of it.
func TestSeedDirectoryIsNeverWrittenThroughASymlink(t *testing.T) {
	for _, link := range []string{"terraform", "terraform/x"} {
		for _, outside := range []bool{false, true} {
			s, root := newTestStore(t)
			dest := filepath.Join(root, "elsewhere")
			if outside {
				dest = t.TempDir()
			} else if err := os.Mkdir(dest, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(root, filepath.Dir(link)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(dest, filepath.Join(root, link)); err != nil {
				t.Fatal(err)
			}
			set := managedSet(t, "new")
			addSeedDir(t, set, "terraform/x", map[string]string{"main.tf": "m"})
			if err := s.Materialize("managed", set); err == nil {
				t.Errorf("%s (outside %v): accepted", link, outside)
			}
			if entries, err := os.ReadDir(dest); err != nil || len(entries) != 0 {
				t.Errorf("%s (outside %v): wrote %v through the link (%v)", link, outside, entries, err)
			}
		}
	}
}

// A run that dies while the directory is being made leaves none, and the next
// makes it whole. Half a module that looks like the user's would stay for ever.
func TestAnInterruptedSeedDirectoryIsMadeWholeLater(t *testing.T) {
	s, root := newTestStore(t)
	debris := filepath.Join(root, ScratchDir, "seed-dir")
	if err := os.MkdirAll(debris, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(debris, "half.tf"), []byte("h"), 0o644); err != nil {
		t.Fatal(err)
	}
	beforeSeedCreate = func(string) error { return errors.New("boom") }
	t.Cleanup(func() { beforeSeedCreate = nil })
	set := managedSet(t, "new")
	addSeedDir(t, set, "terraform/x", map[string]string{"main.tf": "m"})
	if err := s.Materialize("managed", set); err == nil {
		t.Fatal("no error")
	}
	if _, err := os.Lstat(filepath.Join(root, "terraform/x")); !os.IsNotExist(err) {
		t.Errorf("terraform/x exists: %v", err)
	}
	beforeSeedCreate = nil
	if err := s.Materialize("managed", set); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(root, "terraform/x"))
	if err != nil || len(entries) != 1 || entries[0].Name() != "main.tf" {
		t.Errorf("entries = %v, %v", entries, err)
	}
	// Another apply may be using what is there, so it is left, and this run leaves
	// nothing of its own.
	entries, err = os.ReadDir(filepath.Join(root, ScratchDir))
	if err != nil {
		t.Fatal(err)
	}
	var staged []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "seed-dir") {
			staged = append(staged, e.Name())
		}
	}
	if len(staged) != 1 || staged[0] != "seed-dir" {
		t.Errorf("staging directories = %v, want only the one that was there", staged)
	}
	if b, err := os.ReadFile(filepath.Join(debris, "half.tf")); err != nil || string(b) != "h" {
		t.Errorf("another run's staging directory was changed: %q, %v", b, err)
	}
}

// After --break-lock another apply may be running, so a run that lost its lock
// makes no directory, and says what happened and not that the directory failed.
func TestARunThatLostItsLockMakesNoSeedDirectory(t *testing.T) {
	s, root := newTestStore(t)
	beforeSeedCreate = func(string) error { return os.Remove(filepath.Join(root, scratchApplyLock)) }
	t.Cleanup(func() { beforeSeedCreate = nil })
	set := managedSet(t, "new")
	addSeedDir(t, set, "terraform/x", map[string]string{"main.tf": "m"})
	err := s.Materialize("managed", set)
	if !errors.Is(err, ErrLockLost) {
		t.Errorf("err = %v, want ErrLockLost", err)
	}
	if p, ok := SeedPath(err); ok {
		t.Errorf("reported as the failure of %s", p)
	}
	if _, err := os.Lstat(filepath.Join(root, "terraform", "x")); !os.IsNotExist(err) {
		t.Errorf("terraform/x exists: %v", err)
	}
}

func TestSeedDirRefusesBadPathsAndConflicts(t *testing.T) {
	ok := map[string][]byte{"main.tf": nil}
	for name, tc := range map[string]struct {
		p     Path
		files map[string][]byte
		want  string
	}{
		"managed":          {Managed("terraform/x"), ok, "repo root"},
		"inside managed":   {AtRepoRoot("rdk-managed/x"), ok, "managed dir"},
		"scratch":          {AtRepoRoot(".rdk/x"), ok, "scratch"},
		"climbs":           {AtRepoRoot("../x"), ok, "escapes"},
		"climbing inside":  {AtRepoRoot("terraform/../../x"), ok, "clean"},
		"nested file":      {AtRepoRoot("terraform/x"), map[string][]byte{"a/b.tf": nil}, ""},
		"climbing file":    {AtRepoRoot("terraform/x"), map[string][]byte{"..": nil}, "not a path inside"},
		"climbing path":    {AtRepoRoot("terraform/x"), map[string][]byte{"a/../../b": nil}, "not a path inside"},
		"rooted file":      {AtRepoRoot("terraform/x"), map[string][]byte{"/a": nil}, "not a path inside"},
		"file and dir":     {AtRepoRoot("terraform/x"), map[string][]byte{"a": nil, "a/b/c": nil}, "a file and a directory"},
		"no files":         {AtRepoRoot("terraform/x"), nil, "no files"},
		"over a seed":      {AtRepoRoot("handlers"), ok, "conflict"},
		"under a seed":     {AtRepoRoot("handlers/a.go/x"), ok, "conflict"},
		"the same twice":   {AtRepoRoot("terraform/taken"), ok, "conflict"},
		"inside another":   {AtRepoRoot("terraform/taken/x"), ok, "conflict"},
		"a similar prefix": {AtRepoRoot("terraform/taken-2"), ok, ""},
	} {
		t.Run(name, func(t *testing.T) {
			set := NewFileSet()
			addSeed(t, set, "handlers/a.go", "x")
			addSeedDir(t, set, "terraform/taken", map[string]string{"main.tf": ""})
			err := set.SeedDir(tc.p, tc.files)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
	set := NewFileSet()
	addSeedDir(t, set, "terraform/x", map[string]string{"main.tf": ""})
	if err := set.Seed(AtRepoRoot("terraform/x/main.tf"), nil); err == nil {
		t.Error("a file seed inside a directory seed was accepted")
	}
	if err := set.Bytes(AtRepoRoot("terraform/x/y"), nil); err != nil {
		t.Fatal(err)
	}
	set.AllowOutside("terraform/x/y")
	if err := set.checkOutside(); err == nil {
		t.Error("an outside file inside a directory seed was accepted")
	}
}

// What interrupted runs left is removed by a run that has the lock, and nothing
// else in the scratch directory is.
func TestLeftoverSeedDirectoriesAreRemoved(t *testing.T) {
	s, root := newTestStore(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "theirs"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	scratch := filepath.Join(root, ScratchDir)
	left := []string{"seed-dir.0123456789abcdef.tmp", "seed-dir.fedcba9876543210.tmp"}
	kept := []string{"seed-dir.tmp", "seed-dir.0123456789ABCDEF.tmp", "seed-dir.0123456789abcdef.tmp.x", "build", "my.seed-dir.0123456789abcdef.tmp"}
	for _, n := range append(slices.Clone(left), kept...) {
		if err := errors.Join(os.MkdirAll(filepath.Join(scratch, n, "sub"), 0o755), os.WriteFile(filepath.Join(scratch, n, "main.tf"), []byte("h"), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(scratch, "seed-dir.aaaaaaaaaaaaaaaa.tmp")); err != nil {
		t.Fatal(err)
	}
	set := managedSet(t, "new")
	addSeedDir(t, set, "terraform/x", map[string]string{"main.tf": "m"})
	if err := s.Materialize("managed", set); err != nil {
		t.Fatal(err)
	}
	for _, n := range left {
		if _, err := os.Lstat(filepath.Join(scratch, n)); !os.IsNotExist(err) {
			t.Errorf("%s was left: %v", n, err)
		}
	}
	for _, n := range kept {
		if _, err := os.Lstat(filepath.Join(scratch, n, "main.tf")); err != nil {
			t.Errorf("%s was removed: %v", n, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(outside, "theirs")); err != nil {
		t.Errorf("removed through a link: %v", err)
	}
}

// A run that lost its lock to --break-lock may still be about to rename its
// directory into place. Another run may take that directory, but only whole: a
// half-removed one must never become the user's module.
func TestALeftoverIsTakenWholeOrNotAtAll(t *testing.T) {
	s, root := newTestStore(t)
	name := "seed-dir.0123456789abcdef.tmp"
	staged := filepath.Join(root, ScratchDir, name)
	if err := errors.Join(os.MkdirAll(staged, 0o755), os.WriteFile(filepath.Join(staged, "main.tf"), nil, 0o644)); err != nil {
		t.Fatal(err)
	}
	called := false
	beforeSeedDirRemoved = func() {
		called = true
		if _, err := os.Lstat(staged); !os.IsNotExist(err) {
			t.Errorf("its owner could still rename it while it is being removed: %v", err)
		}
	}
	t.Cleanup(func() { beforeSeedDirRemoved = nil })
	set := managedSet(t, "new")
	addSeedDir(t, set, "terraform/x", map[string]string{"main.tf": "m"})
	if err := s.Materialize("managed", set); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Error("nothing was removed")
	}
}
