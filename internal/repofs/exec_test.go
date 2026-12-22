package repofs

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// modeBackend lets one body check modes on both Store implementations: Mem
// must report the modes osStore writes, or a component test could pass
// against the fake while the real tree lost the executable bit.
type modeBackend struct {
	name  string
	store Store
	// mode returns a file's permission bits and whether it exists.
	mode func(t *testing.T, p string) (fs.FileMode, bool)
}

func forEachModeBackend(t *testing.T, body func(t *testing.T, b modeBackend)) {
	t.Helper()
	t.Run("osStore", func(t *testing.T) {
		s, root := newTestStore(t)
		body(t, modeBackend{name: "osStore", store: s, mode: func(t *testing.T, p string) (fs.FileMode, bool) {
			t.Helper()
			info, err := os.Lstat(filepath.Join(root, p))
			if os.IsNotExist(err) {
				return 0, false
			}
			if err != nil {
				t.Fatal(err)
			}
			return info.Mode().Perm(), true
		}})
	})
	t.Run("Mem", func(t *testing.T) {
		m := NewMem()
		body(t, modeBackend{name: "Mem", store: m, mode: func(t *testing.T, p string) (fs.FileMode, bool) {
			t.Helper()
			return m.Mode(p)
		}})
	})
}

func wantMode(t *testing.T, b modeBackend, p string, want fs.FileMode) {
	t.Helper()
	got, ok := b.mode(t, p)
	if !ok {
		t.Errorf("%s: %s does not exist", b.name, p)
		return
	}
	if got != want {
		t.Errorf("%s: %s mode = %04o, want %04o", b.name, p, got, want)
	}
}

func TestExecutableManagedFileIsWrittenExecutable(t *testing.T) {
	forEachModeBackend(t, func(t *testing.T, b modeBackend) {
		set := NewFileSet()
		if err := set.Executable(Managed("bootstrap/run.sh"), []byte("#!/bin/sh\n")); err != nil {
			t.Fatal(err)
		}
		add(t, set, Managed("bootstrap/README.md"), []byte("hi"))
		if err := b.store.Materialize("rdk-managed", set); err != nil {
			t.Fatal(err)
		}
		wantMode(t, b, "rdk-managed/bootstrap/run.sh", 0o755)
		wantMode(t, b, "rdk-managed/bootstrap/README.md", 0o644)
	})
}

func TestExecutableSeedIsWrittenExecutableAndLeftAlone(t *testing.T) {
	forEachModeBackend(t, func(t *testing.T, b modeBackend) {
		set := NewFileSet()
		add(t, set, Managed("keep.txt"), []byte("k"))
		if err := set.SeedExecutable(AtRepoRoot("hooks/pre-commit"), []byte("#!/bin/sh\n")); err != nil {
			t.Fatal(err)
		}
		if err := set.Seed(AtRepoRoot("rdk/plain.txt"), []byte("x")); err != nil {
			t.Fatal(err)
		}
		if err := b.store.Materialize("rdk-managed", set); err != nil {
			t.Fatal(err)
		}
		wantMode(t, b, "hooks/pre-commit", 0o755)
		wantMode(t, b, "rdk/plain.txt", 0o644)

		// A seed is the user's once written (DD-3): a second run with a
		// different mode or content must not touch it.
		again := NewFileSet()
		add(t, again, Managed("keep.txt"), []byte("k"))
		if err := again.Seed(AtRepoRoot("hooks/pre-commit"), []byte("changed")); err != nil {
			t.Fatal(err)
		}
		if err := again.SeedExecutable(AtRepoRoot("rdk/plain.txt"), []byte("changed")); err != nil {
			t.Fatal(err)
		}
		if err := b.store.Materialize("rdk-managed", again); err != nil {
			t.Fatal(err)
		}
		wantMode(t, b, "hooks/pre-commit", 0o755)
		wantMode(t, b, "rdk/plain.txt", 0o644)
	})
}

func TestExecutableModeSurvivesTheSwapAndASecondApply(t *testing.T) {
	forEachModeBackend(t, func(t *testing.T, b modeBackend) {
		build := func(content string) *FileSet {
			set := NewFileSet()
			if err := set.Executable(Managed("bootstrap/run.sh"), []byte(content)); err != nil {
				t.Fatal(err)
			}
			return set
		}
		for i, content := range []string{"one", "one", "two"} {
			if err := b.store.Materialize("rdk-managed", build(content)); err != nil {
				t.Fatalf("apply %d: %v", i, err)
			}
			wantMode(t, b, "rdk-managed/bootstrap/run.sh", 0o755)
		}
	})
}

// Last writer wins, mode included: re-adding a path as a plain file must not
// leave a stale executable flag behind.
func TestReaddingAPathAsPlainClearsExecutable(t *testing.T) {
	forEachModeBackend(t, func(t *testing.T, b modeBackend) {
		set := NewFileSet()
		if err := set.Executable(Managed("x.sh"), []byte("a")); err != nil {
			t.Fatal(err)
		}
		add(t, set, Managed("x.sh"), []byte("b"))
		if err := b.store.Materialize("rdk-managed", set); err != nil {
			t.Fatal(err)
		}
		wantMode(t, b, "rdk-managed/x.sh", 0o644)
	})
}

func TestExecutableValidatesItsPath(t *testing.T) {
	set := NewFileSet()
	if err := set.Executable(Managed("../escape.sh"), []byte("x")); err == nil {
		t.Error("Executable accepted an escaping path")
	}
	if err := set.SeedExecutable(Managed("inside.sh"), []byte("x")); err == nil {
		t.Error("SeedExecutable accepted a managed-directory path")
	}
}

// The mode is not part of the bytes, but it is part of the output: two sets
// differing only in the bit must not look alike, and equal sets must agree.
func TestExecutableDoesNotChangeContentOrOrdering(t *testing.T) {
	a, b := NewFileSet(), NewFileSet()
	if err := a.Executable(Managed("z.sh"), []byte("x")); err != nil {
		t.Fatal(err)
	}
	add(t, b, Managed("z.sh"), []byte("x"))
	if string(a.managedBytes("z.sh")) != string(b.managedBytes("z.sh")) {
		t.Error("content differs")
	}
	if !a.isExecutable(Managed("z.sh")) || b.isExecutable(Managed("z.sh")) {
		t.Error("executable flag wrong")
	}
}

// A private umask is the user's to set: files are created with their final
// permission and the OS applies the umask, so 077 gives 0700/0600 and an
// executable keeps its owner x bit. Not parallel: the umask is process-wide.
func TestPrivateUmaskIsRespected(t *testing.T) {
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	s, root := newTestStore(t)
	set := NewFileSet()
	if err := set.Executable(Managed("run.sh"), []byte("#!/bin/sh\n")); err != nil {
		t.Fatal(err)
	}
	add(t, set, Managed("plain.txt"), []byte("p"))
	if err := set.SeedExecutable(AtRepoRoot("hook.sh"), []byte("#!/bin/sh\n")); err != nil {
		t.Fatal(err)
	}
	if err := set.Seed(AtRepoRoot("seed.txt"), []byte("s")); err != nil {
		t.Fatal(err)
	}
	if err := s.Materialize("rdk-managed", set); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]fs.FileMode{
		"rdk-managed/run.sh":    0o700,
		"rdk-managed/plain.txt": 0o600,
		"hook.sh":               0o700,
		"seed.txt":              0o600,
	} {
		info, err := os.Lstat(filepath.Join(root, p))
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s mode = %04o under umask 077, want %04o", p, got, want)
		}
	}
}

// The executable flag of a content entry and of a seed at the same path are
// independent, so neither can leak onto or clear the other.
func TestContentAndSeedExecutableFlagsAreIndependent(t *testing.T) {
	set := NewFileSet()
	if err := set.SeedExecutable(AtRepoRoot("tool.sh"), []byte("s")); err != nil {
		t.Fatal(err)
	}
	if err := set.Bytes(AtRepoRoot("tool.sh"), []byte("c")); err != nil {
		t.Fatal(err)
	}
	if !set.isSeedExecutable(AtRepoRoot("tool.sh")) || set.isExecutable(AtRepoRoot("tool.sh")) {
		t.Errorf("after Bytes: seed executable = %v, content executable = %v; want true, false",
			set.isSeedExecutable(AtRepoRoot("tool.sh")), set.isExecutable(AtRepoRoot("tool.sh")))
	}
	if err := set.Executable(AtRepoRoot("other.sh"), []byte("c")); err != nil {
		t.Fatal(err)
	}
	if err := set.Seed(AtRepoRoot("other.sh"), []byte("s")); err != nil {
		t.Fatal(err)
	}
	if !set.isExecutable(AtRepoRoot("other.sh")) || set.isSeedExecutable(AtRepoRoot("other.sh")) {
		t.Error("a plain seed changed the content entry's flag, or inherited it")
	}
}
