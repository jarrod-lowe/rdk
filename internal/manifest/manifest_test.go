package manifest

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// disk simulates the repo working tree outside the managed dir.
func disk(files map[string]string) func(string) ([]byte, bool, error) {
	return func(p string) ([]byte, bool, error) {
		s, ok := files[p]
		return []byte(s), ok, nil
	}
}

func prevOf(files map[string]string) Manifest {
	m := Manifest{OutsideFiles: map[string]string{}}
	for p, c := range files {
		m.OutsideFiles[p] = Hash([]byte(c))
	}
	return m
}

func reconcile(t *testing.T, prev Manifest, planned map[string]string, on map[string]string) (Plan, []Conflict) {
	t.Helper()
	p := map[string][]byte{}
	for k, v := range planned {
		p[k] = []byte(v)
	}
	plan, conflicts, err := Reconcile(prev, p, disk(on))
	if err != nil {
		t.Fatal(err)
	}
	return plan, conflicts
}

// The six rows of DD-14's table, in order.
func TestRowNewFileIsWritten(t *testing.T) {
	plan, conflicts := reconcile(t, Manifest{}, map[string]string{"ci.yml": "a"}, nil)
	if len(conflicts) != 0 || !slices.Equal(plan.Writes, []string{"ci.yml"}) {
		t.Errorf("writes = %v conflicts = %v, want [ci.yml]", plan.Writes, conflicts)
	}
}

func TestRowCollisionWithForeignFile(t *testing.T) {
	_, conflicts := reconcile(t, Manifest{}, map[string]string{"ci.yml": "a"}, map[string]string{"ci.yml": "theirs"})
	if !slices.Equal(conflicts, []Conflict{{"ci.yml", Collision}}) {
		t.Fatalf("conflicts = %v, want a collision", conflicts)
	}
}

func TestRowUntouchedIsRewrittenUnconditionally(t *testing.T) {
	plan, conflicts := reconcile(t, prevOf(map[string]string{"ci.yml": "old"}),
		map[string]string{"ci.yml": "old"}, map[string]string{"ci.yml": "old"})
	if len(conflicts) != 0 || len(plan.Writes) != 1 {
		t.Errorf("writes = %v, want rewrite even when identical", plan.Writes)
	}
	plan, conflicts = reconcile(t, prevOf(map[string]string{"ci.yml": "old"}),
		map[string]string{"ci.yml": "new"}, map[string]string{"ci.yml": "old"})
	if len(conflicts) != 0 || len(plan.Writes) != 1 {
		t.Errorf("an untouched file whose content changed is rewritten: %v %v", plan, conflicts)
	}
}

func TestRowEditedFileIsConflict(t *testing.T) {
	_, conflicts := reconcile(t, prevOf(map[string]string{"ci.yml": "old"}),
		map[string]string{"ci.yml": "new"}, map[string]string{"ci.yml": "edited-by-user"})
	if !slices.Equal(conflicts, []Conflict{{"ci.yml", Edited}}) {
		t.Fatalf("conflicts = %v, want edited", conflicts)
	}
}

func TestRowStaleCleanIsDeleted(t *testing.T) {
	plan, conflicts := reconcile(t, prevOf(map[string]string{"old.yml": "x"}), nil, map[string]string{"old.yml": "x"})
	if len(conflicts) != 0 || !slices.Equal(plan.Deletes, []string{"old.yml"}) {
		t.Errorf("deletes = %v, want [old.yml]", plan.Deletes)
	}
}

func TestRowStaleEditedIsConflict(t *testing.T) {
	_, conflicts := reconcile(t, prevOf(map[string]string{"old.yml": "x"}), nil, map[string]string{"old.yml": "user-changed"})
	if !slices.Equal(conflicts, []Conflict{{"old.yml", StaleEdited}}) {
		t.Fatalf("conflicts = %v, want stale-edited", conflicts)
	}
}

func TestStaleAlreadyGoneIsNoop(t *testing.T) {
	plan, conflicts := reconcile(t, prevOf(map[string]string{"old.yml": "x"}), nil, nil)
	if len(conflicts) != 0 || len(plan.Deletes) != 0 {
		t.Errorf("deletes = %v, want none for already-absent file", plan.Deletes)
	}
}

// Crash recovery (DD-14, Revised 2026-12-23): bytes identical to what is about
// to be written are not a conflict, whatever the manifest says.
func TestIdenticalContentIsAdoptedWithoutAManifestEntryOrWithAStaleHash(t *testing.T) {
	for name, prev := range map[string]Manifest{
		"no entry":         {},
		"previous content": prevOf(map[string]string{"ci.yml": "old"}),
	} {
		plan, conflicts := reconcile(t, prev, map[string]string{"ci.yml": "new"}, map[string]string{"ci.yml": "new"})
		if len(conflicts) != 0 || !slices.Equal(plan.Writes, []string{"ci.yml"}) {
			t.Errorf("%s: writes = %v conflicts = %v, want a write and no conflict", name, plan.Writes, conflicts)
		}
	}
}

// A path the previous apply was part-way through deleting is still tracked.
func TestPendingRemovalIsTrackedLikeAnOutsideFile(t *testing.T) {
	prev := Manifest{StaleOutsideFiles: map[string]string{"old.yml": Hash([]byte("x"))}}
	plan, conflicts := reconcile(t, prev, nil, map[string]string{"old.yml": "x"})
	if len(conflicts) != 0 || !slices.Equal(plan.Deletes, []string{"old.yml"}) {
		t.Errorf("deletes = %v conflicts = %v", plan.Deletes, conflicts)
	}
	_, conflicts = reconcile(t, prev, nil, map[string]string{"old.yml": "edited"})
	if !slices.Equal(conflicts, []Conflict{{"old.yml", StaleEdited}}) {
		t.Errorf("conflicts = %v, want stale-edited", conflicts)
	}
	// Generated again before the deletion finished: an ordinary tracked file.
	plan, conflicts = reconcile(t, prev, map[string]string{"old.yml": "y"}, map[string]string{"old.yml": "x"})
	if len(conflicts) != 0 || !slices.Equal(plan.Writes, []string{"old.yml"}) {
		t.Errorf("writes = %v conflicts = %v", plan.Writes, conflicts)
	}
}

// Every conflict is reported, sorted, and nothing is planned alongside them.
func TestAllConflictsAreReportedTogether(t *testing.T) {
	prev := prevOf(map[string]string{"b.yml": "old", "stale.yml": "x"})
	plan, conflicts := reconcile(t, prev,
		map[string]string{"a.yml": "n", "b.yml": "n", "c.yml": "n"},
		map[string]string{"a.yml": "theirs", "b.yml": "edited", "stale.yml": "edited"})
	want := []Conflict{{"a.yml", Collision}, {"b.yml", Edited}, {"stale.yml", StaleEdited}}
	if !slices.Equal(conflicts, want) {
		t.Errorf("conflicts = %v, want %v", conflicts, want)
	}
	if len(plan.Writes)+len(plan.Deletes) != 0 {
		t.Errorf("plan = %+v, want nothing when there are conflicts", plan)
	}
}

func TestUnreadableFileIsAnErrorNamingIt(t *testing.T) {
	boom := errors.New("boom")
	_, _, err := Reconcile(Manifest{}, map[string][]byte{"ci.yml": nil},
		func(string) ([]byte, bool, error) { return nil, false, boom })
	if !errors.Is(err, boom) || !strings.Contains(err.Error(), "ci.yml") {
		t.Fatalf("err = %v", err)
	}
}

func TestParse(t *testing.T) {
	m, err := Parse([]byte(`{"rdk_version":"v1","outside_files":{"a":"h"},"stale_outside_files":{"b":"i"},"future":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if m.RdkVersion != "v1" || m.OutsideFiles["a"] != "h" || m.StaleOutsideFiles["b"] != "i" {
		t.Errorf("m = %+v", m)
	}
	for _, bad := range []string{"", "not json", "[]", `"x"`, `{"outside_files":[]}`, `{"rdk_version":`} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("Parse(%q) accepted", bad)
		}
	}
}

// Conflicts are sorted by path even when they come from the two passes
// (still-generated files, then stale ones).
func TestConflictsAreSortedByPathAcrossPlannedAndStale(t *testing.T) {
	prev := prevOf(map[string]string{"a-stale.yml": "x"})
	_, conflicts := reconcile(t, prev,
		map[string]string{"z.yml": "n"},
		map[string]string{"z.yml": "theirs", "a-stale.yml": "edited"})
	want := []Conflict{{"a-stale.yml", StaleEdited}, {"z.yml", Collision}}
	if !slices.Equal(conflicts, want) {
		t.Errorf("conflicts = %v, want %v", conflicts, want)
	}
}

func TestTheVersionIsReadFromAManifestOfAnotherFormat(t *testing.T) {
	for in, want := range map[string]string{
		`{"rdk_version": "v1.2.3", "outside_files": {}}`:                   "v1.2.3",
		`{"rdk_version": "v1.2.3", "outside_files": [{"path": "a"}]}`:      "v1.2.3",
		`{"rdk_version": "v1.2.3", "outside_files": 1, "new": {"a": [1]}}`: "v1.2.3",
		`{"outside_files": {}}`: "",
		`{"rdk_version": 2}`:    "",
		`{"rdk_version": null}`: "",
		`["v1.2.3"]`:            "",
		"<<<<<<< HEAD\n":        "",
		"":                      "",
	} {
		if got := Version([]byte(in)); got != want {
			t.Errorf("Version(%s) = %q, want %q", in, got, want)
		}
	}
}
