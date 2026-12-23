package repofs

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// seedBackend lets one test body run against both Store implementations: Mem
// must reject exactly what osStore rejects, so the seed behaviour is asserted
// once and exercised twice rather than written twice and left to drift.
type seedBackend struct {
	name  string
	store Store
	// read returns a file's content and whether it exists.
	read func(t *testing.T, p string) ([]byte, bool)
	// put plants a regular file, creating parents.
	put func(t *testing.T, p string, data []byte)
	// putDir plants a directory (with something inside, as a Mem directory
	// is only the prefix of other files).
	putDir func(t *testing.T, p string)
	// holdLock plants a held lock at .rdk/lock, as `rdk lock` leaves it.
	holdLock func(t *testing.T)
	// replaceApplyLock overwrites the transaction lock with raw, as a
	// --break-lock followed by another run's acquisition would.
	replaceApplyLock func(t *testing.T, raw []byte) error
}

func forEachSeedBackend(t *testing.T, body func(t *testing.T, b seedBackend)) {
	t.Helper()
	t.Run("osStore", func(t *testing.T) {
		s, root := newTestStore(t)
		body(t, seedBackend{
			name:  "osStore",
			store: s,
			read: func(t *testing.T, p string) ([]byte, bool) {
				t.Helper()
				b, err := os.ReadFile(filepath.Join(root, p))
				if os.IsNotExist(err) {
					return nil, false
				}
				if err != nil {
					t.Fatal(err)
				}
				return b, true
			},
			put: func(t *testing.T, p string, data []byte) {
				t.Helper()
				full := filepath.Join(root, p)
				if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(full, data, 0o644); err != nil {
					t.Fatal(err)
				}
			},
			putDir: func(t *testing.T, p string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Join(root, p), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			holdLock: func(t *testing.T) { writeLock(t, root, sampleLock(lockKindHeld)) },
			replaceApplyLock: func(t *testing.T, raw []byte) error {
				return os.WriteFile(filepath.Join(root, ScratchDir, "apply.lock"), raw, 0o644)
			},
		})
	})
	t.Run("Mem", func(t *testing.T) {
		m := NewMem()
		body(t, seedBackend{
			name:  "Mem",
			store: m,
			read: func(t *testing.T, p string) ([]byte, bool) {
				t.Helper()
				b, ok := m.Files()[p]
				return b, ok
			},
			put: func(t *testing.T, p string, data []byte) { m.Files()[p] = data },
			putDir: func(t *testing.T, p string) {
				t.Helper()
				m.Files()[p+"/.keep"] = []byte{}
			},
			holdLock: func(t *testing.T) {
				t.Helper()
				b, err := json.Marshal(sampleLock(lockKindHeld))
				if err != nil {
					t.Fatal(err)
				}
				m.Files()[scratchLock] = b
			},
			replaceApplyLock: func(t *testing.T, raw []byte) error {
				m.Files()[scratchApplyLock] = raw
				return nil
			},
		})
	})
}

func addSeed(t *testing.T, set *FileSet, p string, data string) {
	t.Helper()
	if err := set.Seed(AtRepoRoot(p), []byte(data)); err != nil {
		t.Fatal(err)
	}
}

func managedSet(t *testing.T, content string) *FileSet {
	t.Helper()
	set := NewFileSet()
	add(t, set, Managed("f.txt"), []byte(content))
	return set
}

// Case 1: a seed is created with exactly its content, alongside the tree.
func TestMaterializeCreatesSeeds(t *testing.T) {
	forEachSeedBackend(t, func(t *testing.T, b seedBackend) {
		set := managedSet(t, "new")
		addSeed(t, set, "handlers/x/handler.go", "package x\n")
		if err := b.store.Materialize("managed", set); err != nil {
			t.Fatal(err)
		}
		got, ok := b.read(t, "handlers/x/handler.go")
		if !ok || string(got) != "package x\n" {
			t.Errorf("seed = %q (exists %v), want its content", got, ok)
		}
		if got, ok := b.read(t, "managed/f.txt"); !ok || string(got) != "new" {
			t.Errorf("managed/f.txt = %q (exists %v)", got, ok)
		}
	})
}

// Case 2: create-once. A user's edits must survive every later apply.
func TestMaterializeLeavesAnExistingSeedAlone(t *testing.T) {
	forEachSeedBackend(t, func(t *testing.T, b seedBackend) {
		b.put(t, "handlers/x/handler.go", []byte("the user's edit"))
		set := managedSet(t, "new")
		addSeed(t, set, "handlers/x/handler.go", "package x\n")
		if err := b.store.Materialize("managed", set); err != nil {
			t.Fatalf("an existing seed target is not an error: %v", err)
		}
		if got, _ := b.read(t, "handlers/x/handler.go"); string(got) != "the user's edit" {
			t.Errorf("seed overwritten: %q", got)
		}
	})
}

// Case 3: a directory in the way is ErrSeedTarget, and nothing is published.
func TestMaterializeRejectsADirectoryAtASeedTargetAndPublishesNothing(t *testing.T) {
	forEachSeedBackend(t, func(t *testing.T, b seedBackend) {
		b.put(t, "managed/f.txt", []byte("old"))
		b.putDir(t, "handlers/x/handler.go")
		set := managedSet(t, "new")
		addSeed(t, set, "handlers/x/handler.go", "package x\n")

		err := b.store.Materialize("managed", set)
		if !errors.Is(err, ErrSeedTarget) {
			t.Fatalf("err = %v, want it to wrap ErrSeedTarget", err)
		}
		if p, ok := SeedPath(err); !ok || p != "handlers/x/handler.go" {
			t.Errorf("SeedPath = %q, %v, want the failing seed", p, ok)
		}
		if got, _ := b.read(t, "managed/f.txt"); string(got) != "old" {
			t.Errorf("managed/f.txt = %q, want it unchanged", got)
		}
	})
}

// Case 4: `rdk lock` promises no apply writes. A seed is a write.
func TestMaterializeCreatesNoSeedWhileLocked(t *testing.T) {
	forEachSeedBackend(t, func(t *testing.T, b seedBackend) {
		b.holdLock(t)
		set := managedSet(t, "new")
		addSeed(t, set, "handlers/x/handler.go", "package x\n")
		if err := b.store.Materialize("managed", set); !errors.Is(err, ErrLocked) {
			t.Fatalf("err = %v, want it to wrap ErrLocked", err)
		}
		if _, ok := b.read(t, "handlers/x/handler.go"); ok {
			t.Error("a seed was created while the repository was held")
		}
	})
}

// failSeedAt makes the seed seam fail for one path until the returned func is
// called. The seam is a package-level var, so it is always restored.
func failSeedAt(t *testing.T, target string, order *[]string) (clear func()) {
	t.Helper()
	failing := true
	beforeSeedCreate = func(name string) error {
		if order != nil {
			*order = append(*order, name)
		}
		if failing && name == target {
			return errors.New("injected seed write failure")
		}
		return nil
	}
	t.Cleanup(func() { beforeSeedCreate = nil })
	return func() { failing = false }
}

// Case 5: a seed that fails to write aborts the apply with nothing published;
// seeds already created stay (they are the user's), and a retry succeeds.
func TestMaterializeSeedWriteFailurePublishesNothingAndRetrySucceeds(t *testing.T) {
	forEachSeedBackend(t, func(t *testing.T, b seedBackend) {
		b.put(t, "managed/f.txt", []byte("old"))
		build := func() *FileSet {
			set := managedSet(t, "new")
			addSeed(t, set, "a.go", "a")
			addSeed(t, set, "b.go", "b")
			addSeed(t, set, "c.go", "c")
			return set
		}
		clear := failSeedAt(t, "b.go", nil)

		err := b.store.Materialize("managed", build())
		if err == nil {
			t.Fatal("Materialize succeeded despite a failing seed")
		}
		if p, ok := SeedPath(err); !ok || p != "b.go" {
			t.Errorf("SeedPath = %q, %v, want b.go", p, ok)
		}
		if got, _ := b.read(t, "managed/f.txt"); string(got) != "old" {
			t.Errorf("managed/f.txt = %q, want it unchanged after a failed seed", got)
		}
		if got, ok := b.read(t, "a.go"); !ok || string(got) != "a" {
			t.Errorf("a.go = %q (exists %v), want the earlier seed kept", got, ok)
		}
		if _, ok := b.read(t, "b.go"); ok {
			t.Error("b.go exists after its write failed")
		}
		if _, ok := b.read(t, "c.go"); ok {
			t.Error("c.go was created after b.go failed; seeding should stop at the first failure")
		}
		if _, ok := b.read(t, ScratchDir+"/apply.lock"); ok {
			t.Error("the transaction lock was left behind by a failed seed")
		}

		clear()
		if err := b.store.Materialize("managed", build()); err != nil {
			t.Fatalf("retry after clearing the fault: %v", err)
		}
		for p, want := range map[string]string{"a.go": "a", "b.go": "b", "c.go": "c", "managed/f.txt": "new"} {
			if got, ok := b.read(t, p); !ok || string(got) != want {
				t.Errorf("%s = %q (exists %v), want %q", p, got, ok, want)
			}
		}
	})
}

// Case 6: Seed itself rejects paths a seed may not occupy, via Path.check, and
// a managed-root path (which the next apply would wipe).
func TestFileSetSeedRejectsPathsItMayNotOccupy(t *testing.T) {
	for _, p := range []Path{
		AtRepoRoot("rdk-managed/x.go"),
		AtRepoRoot("rdk-managed"),
		AtRepoRoot(ScratchDir + "/x"),
		AtRepoRoot("../escape.go"),
		AtRepoRoot("/abs.go"),
		AtRepoRoot("a/../b.go"),
		AtRepoRoot(""),
		Managed("handler.go"),
	} {
		if err := NewFileSet().Seed(p, []byte("x")); err == nil {
			t.Errorf("Seed(%+v) was accepted", p)
		}
	}
}

// Seeds are not outside files: Materialize rejects an outside file that is not
// on the allow-list, and a seed must not trip that rejection.
func TestSeedsAreNotOutsideEntries(t *testing.T) {
	set := NewFileSet()
	addSeed(t, set, "handlers/x/handler.go", "x")
	if err := set.checkOutside(); err != nil {
		t.Errorf("a seed counted as an outside entry: %v", err)
	}
	if set.Len() != 0 {
		t.Errorf("Len = %d, want seeds not counted among managed entries", set.Len())
	}
	if err := set.Bytes(AtRepoRoot("ci.yml"), []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := set.checkOutside(); err == nil {
		t.Error("an outside file off the allow-list was accepted")
	}
	set.AllowOutside("ci.yml")
	if err := set.checkOutside(); err != nil {
		t.Errorf("an allowed outside file was rejected: %v", err)
	}
}

// Case 7 (osStore): a symlinked parent is refused, and nothing is written
// through it or published.
func TestMaterializeRefusesASeedBehindASymlinkedParent(t *testing.T) {
	s, root := newTestStore(t)
	if err := os.MkdirAll(filepath.Join(root, "elsewhere"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("elsewhere", filepath.Join(root, "handlers")); err != nil {
		t.Fatal(err)
	}
	set := managedSet(t, "new")
	addSeed(t, set, "handlers/x/handler.go", "x")

	err := s.Materialize("managed", set)
	if !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("err = %v, want it to wrap ErrUnsafePath", err)
	}
	if p, ok := SeedPath(err); !ok || p != "handlers/x/handler.go" {
		t.Errorf("SeedPath = %q, %v, want the failing seed", p, ok)
	}
	if _, statErr := os.Lstat(filepath.Join(root, "elsewhere", "x")); statErr == nil {
		t.Error("the seed was written through the symlink")
	}
	if _, statErr := os.Lstat(filepath.Join(root, "managed")); !os.IsNotExist(statErr) {
		t.Error("the tree was published despite the unsafe seed")
	}
}

// Case 7 (Mem): the nearest thing Mem can express is a file where a parent
// directory must be, which osStore also reports as ErrUnsafePath.
func TestMemMaterializeRefusesASeedBehindAFileParent(t *testing.T) {
	m := NewMem()
	m.Files()["handlers"] = []byte("a file, not a directory")
	set := managedSet(t, "new")
	addSeed(t, set, "handlers/x/handler.go", "x")
	if err := m.Materialize("managed", set); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("err = %v, want it to wrap ErrUnsafePath", err)
	}
	if _, ok := m.Files()["managed/f.txt"]; ok {
		t.Error("published despite the unsafe seed")
	}
}

// Case 8: sorted order, asserted through a recording seam rather than inferred.
func TestMaterializeCreatesSeedsInSortedOrder(t *testing.T) {
	forEachSeedBackend(t, func(t *testing.T, b seedBackend) {
		set := managedSet(t, "new")
		for _, p := range []string{"z.go", "handlers/b/handler.go", "a.go", "handlers/a/handler.go"} {
			addSeed(t, set, p, "x")
		}
		var order []string
		failSeedAt(t, "", &order) // records; never fails
		if err := b.store.Materialize("managed", set); err != nil {
			t.Fatal(err)
		}
		want := []string{"a.go", "handlers/a/handler.go", "handlers/b/handler.go", "z.go"}
		if !reflect.DeepEqual(order, want) {
			t.Errorf("creation order = %v, want %v", order, want)
		}
	})
}

// The same bytes a caller handed in, not an alias of its slice: a later edit to
// the caller's buffer must not change what a retry would write.
func TestMemSeedCopiesItsInput(t *testing.T) {
	m := NewMem()
	data := []byte("abc")
	if err := m.Seed("x.go", data); err != nil {
		t.Fatal(err)
	}
	data[0] = 'z'
	if got := m.Files()["x.go"]; !bytes.Equal(got, []byte("abc")) {
		t.Errorf("Mem aliased the caller's slice: %q", got)
	}
}

// A lock broken before the seed step must stop the seeds: a seed is a write,
// and a run that has lost its claim must not make one. Moving the seed loop
// ahead of the pre-publish re-check would let this through.
func TestMaterializeCreatesNoSeedWhenItsLockIsBrokenBeforeSeeding(t *testing.T) {
	s, root := newTestStore(t)
	afterStaging = func() {
		writeApplyLock(t, root, LockInfo{ID: "beefbeefbeefbeef", Kind: lockKindApply, PID: 99, Host: "other", Since: "2026-08-16T00:00:00Z"})
	}
	t.Cleanup(func() { afterStaging = nil })

	set := managedSet(t, "new")
	addSeed(t, set, "handlers/x/handler.go", "x")
	if err := s.Materialize("managed", set); !errors.Is(err, ErrLockLost) {
		t.Fatalf("err = %v, want ErrLockLost", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "handlers", "x", "handler.go")); !os.IsNotExist(err) {
		t.Error("a seed was created after this run's lock was broken")
	}
}

// A lock broken during seeding must be caught before the renames run, or the
// documented --break-lock window widens from one rename pair to the whole of
// the seed step. The break lands as the last seed is about to be written, so
// only a re-check after the loop can see it.
func TestMaterializeRechecksTheLockAfterSeeding(t *testing.T) {
	forEachSeedBackend(t, func(t *testing.T, b seedBackend) {
		b.put(t, "managed/f.txt", []byte("old"))
		set := managedSet(t, "new")
		addSeed(t, set, "a.go", "a")
		addSeed(t, set, "b.go", "b")
		beforeSeedCreate = func(name string) error {
			if name != "b.go" {
				return nil
			}
			other := LockInfo{ID: "beefbeefbeefbeef", Kind: lockKindApply, PID: 99, Host: "other", Since: "2026-08-16T00:00:00Z"}
			raw, err := json.Marshal(other)
			if err != nil {
				return err
			}
			if err := b.replaceApplyLock(t, raw); err != nil {
				return err
			}
			return nil
		}
		t.Cleanup(func() { beforeSeedCreate = nil })

		if err := b.store.Materialize("managed", set); !errors.Is(err, ErrLockLost) {
			t.Fatalf("err = %v, want ErrLockLost", err)
		}
		if got, _ := b.read(t, "managed/f.txt"); string(got) != "old" {
			t.Errorf("managed/f.txt = %q, want it unchanged", got)
		}
	})
}

// Two seeds where one would have to be a directory of the other can never both
// be created. That is a generator bug, so it is caught when the set is built,
// naming both paths, not later as a confusing unsafe-path error.
func TestFileSetSeedRejectsConflictingSeeds(t *testing.T) {
	for _, order := range [][2]string{{"a", "a/b"}, {"a/b", "a"}, {"x/y", "x/y/z/w"}} {
		set := NewFileSet()
		addSeed(t, set, order[0], "x")
		err := set.Seed(AtRepoRoot(order[1]), []byte("y"))
		if err == nil {
			t.Errorf("Seed(%q) after %q was accepted", order[1], order[0])
			continue
		}
		for _, p := range order {
			if !strings.Contains(err.Error(), p) {
				t.Errorf("error %q does not name %q", err, p)
			}
		}
	}
	// Siblings sharing a name prefix are not conflicts.
	set := NewFileSet()
	addSeed(t, set, "a", "x")
	if err := set.Seed(AtRepoRoot("ab/c"), []byte("y")); err != nil {
		t.Errorf("non-conflicting seeds rejected: %v", err)
	}
}
