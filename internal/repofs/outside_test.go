package repofs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/manifest"
)

// Outside files (DD-14) against both Store implementations: Mem must do what
// the real Store does.

type outsideEnv struct {
	store Store
	put   func(name, content string)
	read  func(name string) (string, bool)
	ls    func(dir string) []string
}

func eachStore(t *testing.T, f func(t *testing.T, e outsideEnv)) {
	t.Helper()
	t.Run("store", func(t *testing.T) {
		s, root := newTestStore(t)
		f(t, outsideEnv{
			store: s,
			put: func(name, content string) {
				p := filepath.Join(root, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			read: func(name string) (string, bool) {
				b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
				return string(b), err == nil
			},
			ls: func(dir string) []string {
				entries, _ := os.ReadDir(filepath.Join(root, dir))
				var out []string
				for _, e := range entries {
					out = append(out, e.Name())
				}
				return out
			},
		})
	})
	t.Run("mem", func(t *testing.T) {
		m := NewMem()
		f(t, outsideEnv{
			store: m,
			put:   func(name, content string) { m.Files()[name] = []byte(content) },
			read: func(name string) (string, bool) {
				b, ok := m.Files()[name]
				return string(b), ok
			},
			ls: func(dir string) []string {
				es, _ := m.ReadDir(dir)
				var out []string
				for _, e := range es {
					out = append(out, e.Name)
				}
				return out
			},
		})
	})
}

func outsideSetOf(t *testing.T, content map[string]string, allow ...string) *FileSet {
	t.Helper()
	set := NewFileSet()
	set.AllowOutside(allow...)
	for p, c := range content {
		add(t, set, AtRepoRoot(p), []byte(c))
	}
	add(t, set, Managed("manifest.json"), []byte("{}"))
	return set
}

func TestMaterializeWritesAnAllowedOutsideFileAtomically(t *testing.T) {
	eachStore(t, func(t *testing.T, e outsideEnv) {
		e.put(".github/workflows/rdk.yml", "old")
		set := NewFileSet()
		set.AllowOutside(".github/workflows/rdk.yml", "tool.sh")
		add(t, set, AtRepoRoot(".github/workflows/rdk.yml"), []byte("new"))
		if err := set.Executable(AtRepoRoot("tool.sh"), []byte("#!/bin/sh\n")); err != nil {
			t.Fatal(err)
		}
		add(t, set, Managed("m.txt"), []byte("m"))
		if err := e.store.Materialize("rdk-managed", set); err != nil {
			t.Fatal(err)
		}
		if got, _ := e.read(".github/workflows/rdk.yml"); got != "new" {
			t.Errorf("workflow = %q", got)
		}
		if got := e.ls(".github/workflows"); len(got) != 1 {
			t.Errorf("workflows dir = %v, want no temporary files left behind", got)
		}
		if mem, ok := e.store.(*Mem); ok {
			if m, _ := mem.Mode("tool.sh"); m&0o100 == 0 {
				t.Errorf("tool.sh mode = %o", m)
			}
		}
	})
}

func TestOutsideFileModeIsSetOnTheRealStore(t *testing.T) {
	s, root := newTestStore(t)
	set := NewFileSet()
	set.AllowOutside("tool.sh", "plain.txt")
	if err := set.Executable(AtRepoRoot("tool.sh"), []byte("x")); err != nil {
		t.Fatal(err)
	}
	add(t, set, AtRepoRoot("plain.txt"), []byte("x"))
	add(t, set, Managed("m.txt"), []byte("m"))
	if err := s.Materialize("rdk-managed", set); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"tool.sh": true, "plain.txt": false} {
		info, err := os.Stat(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm()&0o100 != 0; got != want {
			t.Errorf("%s executable = %v, want %v", name, got, want)
		}
	}
}

func TestOutsideFileOffTheAllowListIsRejectedBeforeAnythingIsWritten(t *testing.T) {
	eachStore(t, func(t *testing.T, e outsideEnv) {
		set := outsideSetOf(t, map[string]string{"a.yml": "x", "b.yml": "x"}, "a.yml")
		if err := e.store.Materialize("rdk-managed", set); err == nil || !strings.Contains(err.Error(), "b.yml") {
			t.Fatalf("err = %v, want b.yml refused", err)
		}
		if _, ok := e.read("a.yml"); ok {
			t.Error("an allowed file was written beside a refused one")
		}
		if _, ok := e.read("rdk-managed/manifest.json"); ok {
			t.Error("the managed tree was published")
		}
	})
}

// Content and seeds are separate: one path cannot be both.
func TestOutsideFileAndSeedAtTheSamePathAreRefused(t *testing.T) {
	for _, seed := range []string{"ci.yml", "ci.yml/inner", "dir"} {
		set := NewFileSet()
		set.AllowOutside("ci.yml")
		add(t, set, AtRepoRoot("ci.yml"), []byte("x"))
		if err := set.Seed(AtRepoRoot(seed), []byte("s")); err != nil {
			continue // refused earlier still
		}
		if seed == "dir" {
			continue // unrelated path: fine
		}
		if err := set.checkOutside(); err == nil {
			t.Errorf("an outside file and seed %q were accepted", seed)
		}
	}
}

func TestRemoveOutsideRefusesAPathThatIsAlsoWritten(t *testing.T) {
	set := NewFileSet()
	add(t, set, AtRepoRoot("ci.yml"), []byte("x"))
	if err := set.RemoveOutside("ci.yml", "h"); err == nil {
		t.Error("written and removed accepted")
	}
	if err := set.RemoveOutside("rdk-managed/x", "h"); err == nil {
		t.Error("a path inside the managed dir accepted")
	}
}

func TestMaterializeRemovesStaleOutsideFilesAfterPublishingAndSettlesTheManifest(t *testing.T) {
	eachStore(t, func(t *testing.T, e outsideEnv) {
		e.put("old.yml", "content")
		set := NewFileSet()
		add(t, set, Managed("manifest.json"), []byte("interim"))
		if err := set.RemoveOutside("old.yml", manifest.Hash([]byte("content"))); err != nil {
			t.Fatal(err)
		}
		if err := set.RemoveOutside("already-gone.yml", "anything"); err != nil {
			t.Fatal(err)
		}
		if err := set.SettleJSON("manifest.json", map[string]string{"final": "yes"}); err != nil {
			t.Fatal(err)
		}
		if err := e.store.Materialize("rdk-managed", set); err != nil {
			t.Fatal(err)
		}
		if _, ok := e.read("old.yml"); ok {
			t.Error("the stale file was not removed")
		}
		if got, _ := e.read("rdk-managed/manifest.json"); got != "{\n  \"final\": \"yes\"\n}\n" {
			t.Errorf("manifest = %q, want the settled one", got)
		}
		if got := e.ls("rdk-managed"); len(got) != 1 {
			t.Errorf("rdk-managed = %v", got)
		}
	})
}

// The Store re-checks the hash under the lock: a changed file is never
// deleted; the tree is already published and the failure names the file.
func TestMaterializeNeverRemovesAFileThatChanged(t *testing.T) {
	eachStore(t, func(t *testing.T, e outsideEnv) {
		e.put("old.yml", "edited")
		set := NewFileSet()
		add(t, set, Managed("manifest.json"), []byte("interim"))
		if err := set.RemoveOutside("old.yml", manifest.Hash([]byte("content"))); err != nil {
			t.Fatal(err)
		}
		if err := set.SettleJSON("manifest.json", "final"); err != nil {
			t.Fatal(err)
		}
		err := e.store.Materialize("rdk-managed", set)
		p, removing, ok := OutsideFilePath(err)
		if !ok || !removing || p != "old.yml" {
			t.Fatalf("err = %v, want a removal failure naming old.yml", err)
		}
		if got, _ := e.read("old.yml"); got != "edited" {
			t.Errorf("file = %q", got)
		}
		// Published, with the interim manifest: the pending removal survives.
		if got, _ := e.read("rdk-managed/manifest.json"); got != "interim" {
			t.Errorf("manifest = %q, want the interim one kept", got)
		}
	})
}

// Writes happen before the swap: a write that fails leaves the previous tree.
func TestMaterializeOutsideWriteFailureLeavesThePreviousManagedTree(t *testing.T) {
	eachStore(t, func(t *testing.T, e outsideEnv) {
		e.put("rdk-managed/m.txt", "previous")
		e.put("ci", "a file where a directory must go")
		set := NewFileSet()
		set.AllowOutside("ci/x.yml")
		add(t, set, AtRepoRoot("ci/x.yml"), []byte("x"))
		add(t, set, Managed("m.txt"), []byte("new"))
		err := e.store.Materialize("rdk-managed", set)
		p, removing, ok := OutsideFilePath(err)
		if !ok || removing || p != "ci/x.yml" || !errors.Is(err, ErrUnsafePath) {
			t.Fatalf("err = %v (path %q removing %v)", err, p, removing)
		}
		if got, _ := e.read("rdk-managed/m.txt"); got != "previous" {
			t.Errorf("managed file = %q, want the previous tree", got)
		}
	})
}

func TestMaterializeRefusesToReplaceADirectoryWithAnOutsideFile(t *testing.T) {
	eachStore(t, func(t *testing.T, e outsideEnv) {
		e.put("ci.yml/inner", "x")
		set := outsideSetOf(t, map[string]string{"ci.yml": "x"}, "ci.yml")
		err := e.store.Materialize("rdk-managed", set)
		if _, _, ok := OutsideFilePath(err); !ok || !errors.Is(err, ErrUnsafePath) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestMaterializeRefusesToWriteThroughASymlinkedOutsideFile(t *testing.T) {
	s, root := newTestStore(t)
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(root, "ci.yml")); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	set := outsideSetOf(t, map[string]string{"ci.yml": "x"}, "ci.yml")
	err := s.Materialize("rdk-managed", set)
	if _, _, ok := OutsideFilePath(err); !ok || !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("err = %v", err)
	}
	if b, _ := os.ReadFile(victim); string(b) != "precious" {
		t.Errorf("victim = %q", b)
	}
}

func TestMaterializeRefusesASymlinkedParentOfAnOutsideFile(t *testing.T) {
	s, root := newTestStore(t)
	if err := os.MkdirAll(filepath.Join(root, "elsewhere"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("elsewhere", filepath.Join(root, ".github")); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	set := outsideSetOf(t, map[string]string{".github/rdk.yml": "x"}, ".github/rdk.yml")
	if err := s.Materialize("rdk-managed", set); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "elsewhere", "rdk.yml")); err == nil {
		t.Error("wrote through the symlinked parent")
	}
}
