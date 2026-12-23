package apply

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// The previous manifest is read from a file a user (or a merge, or an attacker
// with a pull request) can edit, so its keys are trusted for nothing: a key
// that is not a path rdk has ever written outside rdk-managed/ must never
// reach a delete.
func TestOutsideManifestKeysAreValidatedBeforeAnythingIsDeleted(t *testing.T) {
	keys := []string{"go.mod", ".git/config", "rdk-managed/x", "./x", "../escape", "docs/unknown.md", "/etc/passwd", ".rdk/new", "a//b"}
	for _, section := range []string{"outside_files", "stale_outside_files"} {
		for _, key := range keys {
			t.Run(section+"/"+key, func(t *testing.T) {
				eachStore(t, func(t *testing.T, r outsideRepo) {
					if _, err := applyWith(r, outsideSet{}); err != nil {
						t.Fatal(err)
					}
					// go.mod and the git config are the user's; the hash is
					// the file's real one, so only the key can save them.
					r.put("go.mod", "module x\n")
					r.put(".git/config", "[core]\n")
					r.put("docs/unknown.md", "mine\n")
					r.put("x", "mine\n")
					bad := fmt.Sprintf(`{"rdk_version":"v","%s":{%q:%q}}`, section, key, hashOf("module x\n"))
					r.put(manifestPath, bad)
					_, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "a"}})
					wantCodes(t, err, diag.CodeManifestUnreadable)
					if got := diag.ExitCode(err); got != 1 {
						t.Errorf("exit code = %d, want 1", got)
					}
					if !strings.Contains(textOf(err), key) {
						t.Errorf("diagnostic does not name %q: %v", key, textOf(err))
					}
					for _, p := range []string{"go.mod", ".git/config", "docs/unknown.md", "x"} {
						if _, ok := r.read(p); !ok {
							t.Errorf("%s was deleted", p)
						}
					}
					if _, ok := r.read(wfPath); ok {
						t.Error("an outside file was written beside the error")
					}
					if got, _ := r.read(manifestPath); got != bad {
						t.Error("the manifest was replaced by a failed apply")
					}
				})
			})
		}
	}
}

// A path rdk did write once, and no longer generates, is still deletable.
func TestOutsideManifestKeyRdkEverWroteIsStillDeleted(t *testing.T) {
	eachStore(t, func(t *testing.T, r outsideRepo) {
		if _, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "name: a\n"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := applyWith(r, outsideSet{}); err != nil {
			t.Fatal(err)
		}
		if _, ok := r.read(wfPath); ok {
			t.Error("stale file was not deleted")
		}
	})
}

func TestEveryPathRdkEverWroteOutsideIsKnown(t *testing.T) {
	if !defaultOutside().knows(".github/workflows/rdk.yml") {
		t.Error("the workflow is not on the ever-written list")
	}
	if defaultOutside().knows("go.mod") {
		t.Error("go.mod is on the ever-written list")
	}
}

// A manifest that changes between planning and the lock is another apply's
// work: this one planned against a stale picture and must stop.
func TestOutsideManifestChangedBetweenPlanningAndLockIsRefused(t *testing.T) {
	for name, change := range map[string]func(r outsideRepo){
		"changed": func(r outsideRepo) {
			r.put(manifestPath, `{"rdk_version":"other","outside_files":{}}`+"\n")
		},
		"removed": func(r outsideRepo) { r.del(manifestPath) },
	} {
		t.Run(name, func(t *testing.T) {
			eachStore(t, func(t *testing.T, r outsideRepo) {
				if _, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "name: a\n"}}); err != nil {
					t.Fatal(err)
				}
				before, _ := r.read(manifestPath)
				racy := r
				racy.store = editingStore{Store: r.store, edit: func() { change(r) }}
				_, err := applyWith(racy, outsideSet{files: map[string]string{wfPath: "name: b\n"}})
				wantCodes(t, err, diag.CodeManagedDirChanged)
				if got := diag.ExitCode(err); got != 1 {
					t.Errorf("exit code = %d, want 1", got)
				}
				if !strings.Contains(textOf(err), "another rdk apply changed rdk-managed/ while this one was planning; re-run") {
					t.Errorf("message = %v", textOf(err))
				}
				if got, _ := r.read(wfPath); got != "name: a\n" {
					t.Errorf("an outside file was written: %q", got)
				}
				if name == "changed" {
					if got, _ := r.read(manifestPath); got == before {
						t.Error("test did not change the manifest")
					}
				}
			})
		})
	}
}

func TestOutsideManifestAppearingAfterPlanningOnAFirstApplyIsRefused(t *testing.T) {
	eachStore(t, func(t *testing.T, r outsideRepo) {
		racy := r
		racy.store = editingStore{Store: r.store, edit: func() { r.put(manifestPath, "{}") }}
		_, err := applyWith(racy, outsideSet{files: map[string]string{wfPath: "a"}})
		wantCodes(t, err, diag.CodeManagedDirChanged)
		if _, ok := r.read(wfPath); ok {
			t.Error("an outside file was written")
		}
	})
}

// A failed final-manifest write is its own failure: the stale files are gone
// but the published manifest still names them.
func TestOutsideFailedFinalManifestWriteHasItsOwnMessage(t *testing.T) {
	err := outsideFileFailure(repofs.NewOutsideFileError(manifestPath, repofs.OutsideSettle, errors.New("disk full")))
	wantCodes(t, err, diag.CodeOutsideFileFailed)
	text := textOf(err)
	if !strings.Contains(text, "removed stale outside files but could not write the final manifest; re-run apply") {
		t.Errorf("message = %v", text)
	}
	if strings.Contains(text, "cannot remove") {
		t.Errorf("still reported as a failed removal: %v", text)
	}
	if !strings.Contains(text, "disk full") {
		t.Errorf("cause lost: %v", text)
	}
}

// The hint must not overstate what deleting the manifest does.
func TestManifestUnreadableHintSaysWhichFilesAreRefused(t *testing.T) {
	eachStore(t, func(t *testing.T, r outsideRepo) {
		r.put(manifestPath, "garbage")
		_, err := applyWith(r, outsideSet{})
		if !strings.Contains(textOf(err), "whose content differs from what rdk would now write") {
			t.Errorf("hint = %v", textOf(err))
		}
	})
}

// Conflicts come out sorted by path across both kinds (planned and stale).
func TestOutsideConflictsAreSortedByPathAcrossKinds(t *testing.T) {
	eachStore(t, func(t *testing.T, r outsideRepo) {
		if _, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "a", otherPath: "b"}}); err != nil {
			t.Fatal(err)
		}
		r.put(wfPath, "edited")
		r.put(otherPath, "edited")
		// wfPath is still generated (Edited); otherPath is stale (StaleEdited).
		// ".github/..." sorts before "agent/...".
		_, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "c"}})
		wantCodes(t, err, diag.CodeOutsideFileEdited, diag.CodeOutsideFileStaleEdited)
		// And the other way round.
		_, err = applyWith(r, outsideSet{files: map[string]string{otherPath: "c"}})
		wantCodes(t, err, diag.CodeOutsideFileStaleEdited, diag.CodeOutsideFileEdited)
	})
}

// A user's edit made between reconcile and the write must survive: the
// manifest is unchanged by it, so only a recheck of the file itself, under
// the lock, can see it.
func TestOutsideFileChangedBetweenReconcileAndWriteIsRefused(t *testing.T) {
	cases := map[string]struct {
		first string // applied beforehand, if non-empty
		race  string // the user's bytes, appearing as Materialize begins
		code  string
	}{
		"edited":  {first: "name: a\n", race: "mine: edited\n", code: diag.CodeOutsideFileEdited},
		"created": {race: "mine: created\n", code: diag.CodeOutsideFileCollision},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			eachStore(t, func(t *testing.T, r outsideRepo) {
				if tc.first != "" {
					if _, err := applyWith(r, outsideSet{files: map[string]string{wfPath: tc.first}}); err != nil {
						t.Fatal(err)
					}
				}
				beforeManifest, hadManifest := r.read(manifestPath)
				racy := r
				racy.store = editingStore{Store: r.store, edit: func() { r.put(wfPath, tc.race) }}
				_, err := applyWith(racy, outsideSet{files: map[string]string{wfPath: "name: b\n", otherPath: "x\n"}})
				wantCodes(t, err, tc.code)
				if got := diag.ExitCode(err); got != 1 {
					t.Errorf("exit code = %d, want 1", got)
				}
				if !strings.Contains(textOf(err), wfPath) {
					t.Errorf("diagnostic does not name %s: %v", wfPath, textOf(err))
				}
				if got, _ := r.read(wfPath); got != tc.race {
					t.Errorf("the user's bytes were destroyed: %q", got)
				}
				if _, ok := r.read(otherPath); ok {
					t.Error("another outside file was written beside the refusal")
				}
				if got, ok := r.read(manifestPath); got != beforeManifest || ok != hadManifest {
					t.Error("the managed tree was published beside the refusal")
				}
			})
		})
	}
}
