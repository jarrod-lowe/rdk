package repofs

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/manifest"
)

const wf = ".github/workflows/rdk.yml"

// A power loss cannot be simulated, so the test asserts the steps that make a
// rename survive one: the target's directory and its ancestors are flushed
// after each outside write, then the publish renames' directories.
func TestOutsideWriteAndPublishFlushTheirDirectories(t *testing.T) {
	var got []string
	onDirSync = func(dir string) error { got = append(got, dir); return nil }
	defer func() { onDirSync = nil }()
	s, _ := newTestStore(t)
	set := outsideSetOf(t, map[string]string{wf: "x"}, wf)
	if err := s.Materialize("rdk-managed", set); err != nil {
		t.Fatal(err)
	}
	want := []string{".github/workflows", ".github", ".", ".", ScratchDir}
	if !slices.Equal(got, want) {
		t.Errorf("flushed %v, want %v", got, want)
	}
}

func TestStaleRemovalAndSettleFlushTheirDirectories(t *testing.T) {
	var got []string
	onDirSync = func(dir string) error { got = append(got, dir); return nil }
	defer func() { onDirSync = nil }()
	s, root := newTestStore(t)
	if err := os.WriteFile(filepath.Join(root, "old.yml"), []byte("c"), 0o644); err != nil {
		t.Fatal(err)
	}
	set := NewFileSet()
	add(t, set, Managed("manifest.json"), []byte("interim"))
	if err := set.RemoveOutside("old.yml", manifest.Hash([]byte("c"))); err != nil {
		t.Fatal(err)
	}
	if err := set.SettleJSON("manifest.json", map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if err := s.Materialize("rdk-managed", set); err != nil {
		t.Fatal(err)
	}
	want := []string{".", ScratchDir, ".", "rdk-managed"}
	if !slices.Equal(got, want) {
		t.Errorf("flushed %v, want %v", got, want)
	}
}

// A failed flush of the published tree is reported as such, and the removals
// that depend on it do not run.
func TestFailedFlushAfterPublishIsReportedAndStopsTheRemovals(t *testing.T) {
	boom := errors.New("fsync: input/output error")
	onDirSync = func(dir string) error {
		if dir == ScratchDir {
			return boom
		}
		return nil
	}
	defer func() { onDirSync = nil }()
	s, root := newTestStore(t)
	if err := os.WriteFile(filepath.Join(root, "old.yml"), []byte("c"), 0o644); err != nil {
		t.Fatal(err)
	}
	set := NewFileSet()
	add(t, set, Managed("manifest.json"), []byte("interim"))
	if err := set.RemoveOutside("old.yml", manifest.Hash([]byte("c"))); err != nil {
		t.Fatal(err)
	}
	err := s.Materialize("rdk-managed", set)
	if !errors.Is(err, ErrPublishNotDurable) || !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "old.yml")); err != nil {
		t.Errorf("a stale file was removed after a failed flush: %v", err)
	}
}

// A failed flush of an outside write fails before the managed tree is touched.
func TestFailedFlushOfAnOutsideWriteLeavesTheManagedTreeAlone(t *testing.T) {
	onDirSync = func(dir string) error {
		if dir == ".github" {
			return errors.New("fsync failed")
		}
		return nil
	}
	defer func() { onDirSync = nil }()
	s, root := newTestStore(t)
	err := s.Materialize("rdk-managed", outsideSetOf(t, map[string]string{wf: "x"}, wf))
	if p, removing, ok := OutsideFilePath(err); !ok || p != wf || removing {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "rdk-managed")); !os.IsNotExist(err) {
		t.Errorf("the managed tree was published: %v", err)
	}
}

// Leftovers of a crashed outside write, in rdk's own naming and beside the
// target only, are cleaned up; anything else near it is left alone.
func TestCrashedOutsideWriteTempsAreCleanedUpAndNothingElse(t *testing.T) {
	s, root := newTestStore(t)
	dir := filepath.Join(root, ".github", "workflows")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mine := "rdk.yml.0123456789abcdef.tmp"
	keep := []string{"rdk.yml.tmp", "other.yml.0123456789abcdef.tmp", "rdk.yml.zzzzzzzzzzzzzzzz.tmp", "rdk.yml.0123456789abcde.tmp"}
	for _, n := range append(keep, mine) {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("t"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "rdk.yml.fedcba9876543210.tmp"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := s.Materialize("rdk-managed", outsideSetOf(t, map[string]string{wf: "x"}, wf)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, mine)); !os.IsNotExist(err) {
		t.Errorf("the stale temp survived: %v", err)
	}
	for _, n := range append(keep, "rdk.yml.fedcba9876543210.tmp", "rdk.yml") {
		if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
			t.Errorf("%s: %v", n, err)
		}
	}
}

// The final-manifest write failing is distinguishable from a failed removal.
func TestFailedSettleIsReportedAsSuch(t *testing.T) {
	s, root := newTestStore(t)
	if err := os.WriteFile(filepath.Join(root, "old.yml"), []byte("c"), 0o644); err != nil {
		t.Fatal(err)
	}
	afterPublish = func() {
		m := filepath.Join(root, "rdk-managed", "manifest.json")
		if err := os.Remove(m); err != nil {
			t.Error(err)
		}
		if err := os.MkdirAll(filepath.Join(m, "x"), 0o755); err != nil {
			t.Error(err)
		}
	}
	defer func() { afterPublish = nil }()
	set := NewFileSet()
	add(t, set, Managed("manifest.json"), []byte("interim"))
	if err := set.RemoveOutside("old.yml", manifest.Hash([]byte("c"))); err != nil {
		t.Fatal(err)
	}
	if err := set.SettleJSON("manifest.json", map[string]string{}); err != nil {
		t.Fatal(err)
	}
	err := s.Materialize("rdk-managed", set)
	if !OutsideFileSettle(err) {
		t.Fatalf("err = %v", err)
	}
	if _, ok, _ := func() (string, bool, bool) { p, r, ok := OutsideFilePath(err); return p, r, ok }(); !ok {
		t.Error("the failure names no file")
	}
	if _, err := os.Stat(filepath.Join(root, "old.yml")); !os.IsNotExist(err) {
		t.Errorf("the removal did not happen first: %v", err)
	}
}

// Under the lock, a manifest that is not the one planned against is refused
// before anything is written: seeds, outside files, the managed tree.
func TestMaterializeRefusesAManifestThatChangedSincePlanning(t *testing.T) {
	for name, tc := range map[string]struct {
		planned        string
		plannedPresent bool
		onDisk         *string
		wantRefused    bool
	}{
		"same":              {"m1", true, ptr("m1"), false},
		"changed":           {"m1", true, ptr("m2"), true},
		"removed":           {"m1", true, nil, true},
		"appeared":          {"", false, ptr("m1"), true},
		"still absent":      {"", false, nil, false},
		"empty vs absent":   {"", false, ptr(""), true},
		"empty vs not-yet":  {"", true, nil, true},
		"empty equals same": {"", true, ptr(""), false},
	} {
		t.Run(name, func(t *testing.T) {
			eachStore(t, func(t *testing.T, e outsideEnv) {
				if tc.onDisk != nil {
					e.put("rdk-managed/manifest.json", *tc.onDisk)
				}
				set := outsideSetOf(t, map[string]string{wf: "x"}, wf)
				if err := set.Seed(AtRepoRoot("hooks/pre"), []byte("s")); err != nil {
					t.Fatal(err)
				}
				set.ExpectManifest("manifest.json", []byte(tc.planned), tc.plannedPresent)
				err := e.store.Materialize("rdk-managed", set)
				if tc.wantRefused != errors.Is(err, ErrManifestChanged) {
					t.Fatalf("err = %v, want refused = %v", err, tc.wantRefused)
				}
				if tc.wantRefused {
					for _, p := range []string{wf, "hooks/pre"} {
						if _, ok := e.read(p); ok {
							t.Errorf("%s was written", p)
						}
					}
					if tc.onDisk != nil {
						if got, _ := e.read("rdk-managed/manifest.json"); got != *tc.onDisk {
							t.Errorf("manifest = %q", got)
						}
					}
				} else if err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}

func ptr(s string) *string { return &s }

// Mem re-checks the lock after publishing, like Store, before the removals.
func TestMemRechecksTheLockAfterPublishingBeforeRemovals(t *testing.T) {
	m := NewMem()
	m.Files()["old.yml"] = []byte("c")
	memAfterPublish = func(m *Mem) { delete(m.Files(), scratchApplyLock) }
	defer func() { memAfterPublish = nil }()
	set := NewFileSet()
	add(t, set, Managed("manifest.json"), []byte("interim"))
	if err := set.RemoveOutside("old.yml", manifest.Hash([]byte("c"))); err != nil {
		t.Fatal(err)
	}
	err := m.Materialize("rdk-managed", set)
	if !errors.Is(err, ErrLockLost) {
		t.Fatalf("err = %v", err)
	}
	if _, ok := m.Files()["old.yml"]; !ok {
		t.Error("a stale file was removed by a run that lost its lock")
	}
}

// The file is rechecked immediately before its own write as well as up front:
// a change in that gap (the seam) is refused, the user's bytes survive, and no
// later file is written.
func TestOutsideFileChangedJustBeforeItsWriteIsRefused(t *testing.T) {
	const other = ".github/workflows/z.yml"
	for name, tc := range map[string]struct {
		expectPresent bool
		hash          string
		race          string
		want          error
	}{
		"edited":  {true, manifest.Hash([]byte("old")), "mine", ErrOutsideEdited},
		"created": {false, "", "mine", ErrOutsideCollision},
	} {
		t.Run(name, func(t *testing.T) {
			eachStore(t, func(t *testing.T, e outsideEnv) {
				if tc.expectPresent {
					e.put(wf, "old")
				}
				set := outsideSetOf(t, map[string]string{wf: "new", other: "z"}, wf, other)
				set.ExpectOutside(wf, tc.expectPresent, tc.hash)
				beforeOutsideWrite = func(n string) {
					if n == wf {
						e.put(wf, tc.race)
					}
				}
				t.Cleanup(func() { beforeOutsideWrite = nil })
				err := e.store.Materialize("rdk-managed", set)
				if !errors.Is(err, tc.want) {
					t.Fatalf("err = %v, want %v", err, tc.want)
				}
				if p, _, ok := OutsideFilePath(err); !ok || p != wf {
					t.Errorf("OutsideFilePath = %q, %v", p, ok)
				}
				if got, _ := e.read(wf); got != tc.race {
					t.Errorf("user's bytes lost: %q", got)
				}
				if _, ok := e.read(other); ok {
					t.Error("a later file was written")
				}
				if _, ok := e.read("rdk-managed/x"); ok {
					t.Error("managed tree published")
				}
			})
		})
	}
}
