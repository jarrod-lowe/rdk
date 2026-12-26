package apply

import (
	"errors"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/manifest"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// Nothing generates an outside file yet, so these tests give apply a test
// allow-list and generator, and run every case against both Store
// implementations: the real one on a temporary directory and Mem.

const (
	wfPath    = ".github/workflows/rdk.yml"
	otherPath = "agent/rdk.md"
	wfDoor    = "the test door for the workflow"
)

type outsideRepo struct {
	store repofs.Store
	put   func(name, content string)
	read  func(name string) (string, bool)
	mode  func(name string) (fs.FileMode, bool)
	del   func(name string)
}

func eachStore(t *testing.T, f func(t *testing.T, r outsideRepo)) {
	t.Helper()
	t.Run("store", func(t *testing.T) {
		root := t.TempDir()
		s, err := repofs.New(root)
		if err != nil {
			t.Fatal(err)
		}
		r := outsideRepo{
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
			del: func(name string) {
				if err := os.Remove(filepath.Join(root, filepath.FromSlash(name))); err != nil {
					t.Fatal(err)
				}
			},
			mode: func(name string) (fs.FileMode, bool) {
				info, err := os.Stat(filepath.Join(root, filepath.FromSlash(name)))
				if err != nil {
					return 0, false
				}
				return info.Mode().Perm(), true
			},
		}
		seedConfig(t, r)
		f(t, r)
	})
	t.Run("mem", func(t *testing.T) {
		m := repofs.NewMem()
		r := outsideRepo{
			store: m,
			put:   func(name, content string) { m.Files()[name] = []byte(content) },
			read: func(name string) (string, bool) {
				b, ok := m.Files()[name]
				return string(b), ok
			},
			mode: m.Mode,
			del:  func(name string) { delete(m.Files(), name) },
		}
		seedConfig(t, r)
		f(t, r)
	})
}

func seedConfig(t *testing.T, r outsideRepo) {
	t.Helper()
	if err := r.store.Seed("rdk/config.yaml", []byte("kind: config\nname: demo\n")); err != nil {
		t.Fatal(err)
	}
}

// outsideSet is the outside files a test wants generated; a nil content map
// generates none.
type outsideSet struct {
	files map[string]string
	exec  map[string]bool
	order []string // add order; default sorted
}

func (o outsideSet) spec() outsideSpec {
	return outsideSpec{
		doors: map[string]string{wfPath: wfDoor, otherPath: "the other door"},
		add: func(set *repofs.FileSet) error {
			order := o.order
			if order == nil {
				for p := range o.files {
					order = append(order, p)
				}
				slices.Sort(order)
			}
			for _, p := range order {
				add := set.Bytes
				if o.exec[p] {
					add = set.Executable
				}
				if err := add(repofs.AtRepoRoot(p), []byte(o.files[p])); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

func applyWith(r outsideRepo, o outsideSet) (Result, error) {
	return run(r.store, Options{Version: "v"}, connect.Resolve, naming.Default{}, o.spec())
}

func prevManifest(t *testing.T, r outsideRepo) manifest.Manifest {
	t.Helper()
	s, ok := r.read(manifestPath)
	if !ok {
		t.Fatal("no manifest")
	}
	m, err := manifest.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// textOf is every message and hint joined into err, as the CLI prints them.
func textOf(err error) string {
	var out []string
	var walk func(error)
	walk = func(e error) {
		if j, ok := e.(interface{ Unwrap() []error }); ok {
			for _, x := range j.Unwrap() {
				walk(x)
			}
			return
		}
		out = append(out, e.Error())
		var de *diag.Error
		if errors.As(e, &de) {
			out = append(out, de.Hint)
		}
	}
	walk(err)
	return strings.Join(out, "\n")
}

func hashOf(s string) string { return manifest.Hash([]byte(s)) }

// DD-14 row 1: no manifest entry, absent, generated: write.
func TestOutsideNewFileIsWrittenAndRecorded(t *testing.T) {
	eachStore(t, func(t *testing.T, r outsideRepo) {
		res, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "name: a\n"}})
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := r.read(wfPath); got != "name: a\n" {
			t.Errorf("workflow = %q", got)
		}
		if m := prevManifest(t, r); m.OutsideFiles[wfPath] != hashOf("name: a\n") || len(m.StaleOutsideFiles) != 0 {
			t.Errorf("manifest = %+v", m)
		}
		// Loud: the summary lists the write, and the managed count is not inflated.
		if len(res.Outside) != 1 || res.Outside[0].Code != diag.CodeOutsideFileWritten ||
			res.Outside[0].Summary != "wrote .github/workflows/rdk.yml (outside rdk-managed/)" {
			t.Errorf("Outside = %+v", res.Outside)
		}
		without := outsideRepo{store: repofs.NewMem()}
		seedConfig(t, without)
		base, err := applyWith(without, outsideSet{})
		if err != nil || res.FilesWritten != base.FilesWritten {
			t.Errorf("FilesWritten = %d, want %d: only managed files are counted (%v)", res.FilesWritten, base.FilesWritten, err)
		}
	})
}

// DD-14 row 2: no entry, present, generated: hard error, never adopted.
func TestOutsideForeignFileIsACollisionAndNothingIsWritten(t *testing.T) {
	eachStore(t, func(t *testing.T, r outsideRepo) {
		r.put(wfPath, "theirs\n")
		_, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "name: a\n"}})
		wantCodes(t, err, diag.CodeOutsideFileCollision)
		for _, want := range []string{wfPath, wfDoor, "never adopts"} {
			if !strings.Contains(textOf(err), want) {
				t.Errorf("message lacks %q: %v", want, err)
			}
		}
		if got, _ := r.read(wfPath); got != "theirs\n" {
			t.Errorf("the foreign file was touched: %q", got)
		}
		if _, ok := r.read(manifestPath); ok {
			t.Error("a managed tree was published beside the error")
		}
	})
}

// DD-14 row 3: entry matches the disk, generated: written unconditionally.
func TestOutsideUntouchedFileIsRewritten(t *testing.T) {
	eachStore(t, func(t *testing.T, r outsideRepo) {
		if _, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "name: a\n"}}); err != nil {
			t.Fatal(err)
		}
		res, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "name: a\n"}})
		if err != nil || len(res.Outside) != 1 {
			t.Fatalf("an unchanged file is still written and reported: %v %+v", err, res.Outside)
		}
		if _, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "name: b\n"}}); err != nil {
			t.Fatal(err)
		}
		if got, _ := r.read(wfPath); got != "name: b\n" {
			t.Errorf("workflow = %q, want the new content", got)
		}
		if m := prevManifest(t, r); m.OutsideFiles[wfPath] != hashOf("name: b\n") {
			t.Errorf("manifest = %+v", m)
		}
	})
}

// DD-14 row 4: entry differs from the disk, generated: hard error naming the door.
func TestOutsideEditedFileIsRefused(t *testing.T) {
	eachStore(t, func(t *testing.T, r outsideRepo) {
		if _, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "name: a\n"}}); err != nil {
			t.Fatal(err)
		}
		r.put(wfPath, "name: a\n# mine\n")
		_, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "name: b\n"}})
		wantCodes(t, err, diag.CodeOutsideFileEdited)
		for _, want := range []string{wfPath, wfDoor} {
			if !strings.Contains(textOf(err), want) {
				t.Errorf("message lacks %q: %v", want, err)
			}
		}
		if got, _ := r.read(wfPath); got != "name: a\n# mine\n" {
			t.Errorf("the edit was overwritten: %q", got)
		}
		if m := prevManifest(t, r); m.OutsideFiles[wfPath] != hashOf("name: a\n") {
			t.Errorf("the failed apply replaced the manifest: %+v", m)
		}
	})
}

// Git on Windows can check the file out with other line endings. That is no edit.
func TestOutsideWindowsLineEndingsAreNoEdit(t *testing.T) {
	const a, crlf = "name: a\non: push\n", "name: a\r\non: push\r\n"
	start := func(t *testing.T, r outsideRepo) {
		t.Helper()
		if _, err := applyWith(r, outsideSet{files: map[string]string{wfPath: a}}); err != nil {
			t.Fatal(err)
		}
		r.put(wfPath, crlf)
	}
	for name, next := range map[string]string{"the same": a, "new content": "name: b\n"} {
		t.Run(name, func(t *testing.T) {
			eachStore(t, func(t *testing.T, r outsideRepo) {
				start(t, r)
				if _, err := applyWith(r, outsideSet{files: map[string]string{wfPath: next}}); err != nil {
					t.Fatal(err)
				}
				if got, _ := r.read(wfPath); got != next {
					t.Errorf("workflow = %q", got)
				}
			})
		})
	}
	t.Run("no longer generated", func(t *testing.T) {
		eachStore(t, func(t *testing.T, r outsideRepo) {
			start(t, r)
			if _, err := applyWith(r, outsideSet{}); err != nil {
				t.Fatal(err)
			}
			if _, there := r.read(wfPath); there {
				t.Error("the file is still there")
			}
		})
	})
	t.Run("and an edit", func(t *testing.T) {
		eachStore(t, func(t *testing.T, r outsideRepo) {
			start(t, r)
			r.put(wfPath, crlf+"# mine\r\n")
			_, err := applyWith(r, outsideSet{files: map[string]string{wfPath: a}})
			wantCodes(t, err, diag.CodeOutsideFileEdited)
		})
	})
}

// DD-14 row 5: entry matches the disk, no longer generated: deleted, loudly.
func TestOutsideStaleCleanFileIsDeleted(t *testing.T) {
	eachStore(t, func(t *testing.T, r outsideRepo) {
		if _, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "name: a\n", otherPath: "x"}}); err != nil {
			t.Fatal(err)
		}
		res, err := applyWith(r, outsideSet{files: map[string]string{otherPath: "x"}})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := r.read(wfPath); ok {
			t.Error("the stale workflow was not deleted")
		}
		if got, _ := r.read(otherPath); got != "x" {
			t.Errorf("an unrelated outside file changed: %q", got)
		}
		var removed []string
		for _, n := range res.Outside {
			if n.Code == diag.CodeOutsideFileRemoved {
				removed = append(removed, n.Summary)
			}
		}
		if want := []string{"removed .github/workflows/rdk.yml (outside rdk-managed/), which rdk no longer generates"}; !slices.Equal(removed, want) {
			t.Errorf("removed notices = %q", removed)
		}
		// The final manifest does not carry the pending removal.
		if m := prevManifest(t, r); len(m.StaleOutsideFiles) != 0 || len(m.OutsideFiles) != 1 {
			t.Errorf("manifest = %+v", m)
		}
	})
}

// DD-14 row 6: entry differs from the disk, no longer generated: hard error.
func TestOutsideStaleEditedFileIsRefusedAndKept(t *testing.T) {
	eachStore(t, func(t *testing.T, r outsideRepo) {
		if _, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "name: a\n"}}); err != nil {
			t.Fatal(err)
		}
		r.put(wfPath, "mine\n")
		_, err := applyWith(r, outsideSet{})
		wantCodes(t, err, diag.CodeOutsideFileStaleEdited)
		if !strings.Contains(err.Error(), wfPath) {
			t.Errorf("message does not name the file: %v", err)
		}
		if got, _ := r.read(wfPath); got != "mine\n" {
			t.Errorf("the edited file was removed or changed: %q", got)
		}
		// The user deletes it; the next apply succeeds and forgets it.
		r.del(wfPath)
		if _, err := applyWith(r, outsideSet{}); err != nil {
			t.Fatalf("after deleting it: %v", err)
		}
		if m := prevManifest(t, r); len(m.OutsideFiles) != 0 {
			t.Errorf("manifest = %+v", m)
		}
	})
}

// All conflicts are reported together, in path order, and nothing is written.
func TestOutsideConflictsAreReportedTogetherAndNothingIsWritten(t *testing.T) {
	eachStore(t, func(t *testing.T, r outsideRepo) {
		if _, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "a"}}); err != nil {
			t.Fatal(err)
		}
		r.put(wfPath, "edited")
		r.put(otherPath, "foreign")
		_, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "b", otherPath: "c"}})
		// ".github/..." sorts before "agent/..." ('.' < 'a').
		wantCodes(t, err, diag.CodeOutsideFileEdited, diag.CodeOutsideFileCollision)
		if got, _ := r.read(otherPath); got != "foreign" {
			t.Errorf("foreign file = %q", got)
		}
	})
}

// A file on disk that is not on the allow-list is an internal error, written nowhere.
func TestOutsideFileOffTheAllowListIsAnInternalError(t *testing.T) {
	eachStore(t, func(t *testing.T, r outsideRepo) {
		spec := outsideSet{files: map[string]string{"elsewhere.yml": "x"}}.spec()
		spec.doors = map[string]string{wfPath: wfDoor}
		_, err := run(r.store, Options{Version: "v"}, connect.Resolve, naming.Default{}, spec)
		if err == nil || diag.ExitCode(err) != 2 {
			t.Fatalf("err = %v (exit %d), want an internal error", err, diag.ExitCode(err))
		}
		if _, ok := r.read("elsewhere.yml"); ok {
			t.Error("a file off the allow-list was written")
		}
	})
}

// The previous manifest, absent, means a first apply; malformed or unreadable
// is a user error naming the file, and nothing is written.
func TestOutsideManifestAbsentMalformedOrUnreadable(t *testing.T) {
	eachStore(t, func(t *testing.T, r outsideRepo) {
		// absent: covered by every first apply above; and with no outside files at all.
		if _, err := applyWith(r, outsideSet{}); err != nil {
			t.Fatalf("first apply: %v", err)
		}
		for name, content := range map[string]string{
			"garbage":           "<<<<<<< HEAD\n{}\n=======\n{}\n>>>>>>> branch\n",
			"empty":             "",
			"not an object":     "[]",
			"wrong field shape": `{"outside_files": []}`,
		} {
			r.put(manifestPath, content)
			_, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "a"}})
			wantCodes(t, err, diag.CodeManifestUnreadable)
			if !strings.Contains(err.Error(), manifestPath) {
				t.Errorf("%s: message does not name the file: %v", name, err)
			}
			if _, ok := r.read(wfPath); ok {
				t.Errorf("%s: an outside file was written beside the error", name)
			}
			if got, _ := r.read(manifestPath); got != content {
				t.Errorf("%s: the manifest was replaced by a failed apply", name)
			}
		}
	})
}

func TestOutsideManifestThatIsADirectoryIsUnreadable(t *testing.T) {
	t.Run("store", func(t *testing.T) {
		root := t.TempDir()
		s, err := repofs.New(root)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root, manifestPath), 0o755); err != nil {
			t.Fatal(err)
		}
		r := outsideRepo{store: s}
		seedConfig(t, r)
		_, err = applyWith(r, outsideSet{})
		wantCodes(t, err, diag.CodeManifestUnreadable)
	})
}

// The executable bit travels, atomically replaced files included.
func TestOutsideFileModeFollowsTheFileSet(t *testing.T) {
	eachStore(t, func(t *testing.T, r outsideRepo) {
		o := outsideSet{files: map[string]string{wfPath: "a", otherPath: "b"}, exec: map[string]bool{otherPath: true}}
		if _, err := applyWith(r, o); err != nil {
			t.Fatal(err)
		}
		if _, err := applyWith(r, o); err != nil { // replaced over an existing file
			t.Fatal(err)
		}
		if m, _ := r.mode(wfPath); m&0o111 != 0 {
			t.Errorf("workflow mode = %o, want not executable", m)
		}
		if m, _ := r.mode(otherPath); m&0o100 == 0 {
			t.Errorf("executable mode = %o", m)
		}
	})
}

// A write that cannot happen leaves the managed tree and manifest as they
// were, so the manifest never claims a hash for content that is not on disk.
func TestOutsideWriteFailureLeavesTheManagedTreeAndManifestAlone(t *testing.T) {
	eachStore(t, func(t *testing.T, r outsideRepo) {
		if _, err := applyWith(r, outsideSet{files: map[string]string{otherPath: "x"}}); err != nil {
			t.Fatal(err)
		}
		before, _ := r.read(manifestPath)
		r.put(".github", "a file where the directory must go")
		_, err := applyWith(r, outsideSet{files: map[string]string{otherPath: "x", wfPath: "new"}})
		wantCodes(t, err, diag.CodeUnsafePath)
		if !strings.Contains(err.Error(), wfPath) {
			t.Errorf("message does not name the file: %v", err)
		}
		if after, _ := r.read(manifestPath); after != before {
			t.Errorf("manifest changed:\n%s\n->\n%s", before, after)
		}
		if got, _ := r.read(".github"); got != "a file where the directory must go" {
			t.Errorf(".github was touched: %q", got)
		}
	})
}

// Crash recovery, part 1. A previous apply wrote the outside file and died
// before publishing the manifest. The disk then holds exactly what rdk is about
// to write, which is safe to take as rdk's own: no false collision.
func TestOutsideRecoversWhenTheFileWasWrittenButTheManifestNeverPublished(t *testing.T) {
	eachStore(t, func(t *testing.T, r outsideRepo) {
		r.put(wfPath, "name: a\n") // written, no manifest at all
		if _, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "name: a\n"}}); err != nil {
			t.Fatalf("first-apply crash: %v", err)
		}
		if m := prevManifest(t, r); m.OutsideFiles[wfPath] != hashOf("name: a\n") {
			t.Errorf("manifest = %+v", m)
		}

		// A rewrite of a tracked file that died before the manifest: the
		// manifest still has the old hash, the disk the new content.
		r.put(wfPath, "name: b\n")
		if _, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "name: b\n"}}); err != nil {
			t.Fatalf("rewrite crash: %v", err)
		}
		if m := prevManifest(t, r); m.OutsideFiles[wfPath] != hashOf("name: b\n") {
			t.Errorf("manifest = %+v", m)
		}
	})
}

// The residue, which DD-14 documents: if the generated content moved on before
// the re-run, the half-written file is indistinguishable from an edit, and the
// message says how to resolve it.
func TestOutsideCrashResidueWithChangedContentIsAnEditWithAWayOut(t *testing.T) {
	eachStore(t, func(t *testing.T, r outsideRepo) {
		if _, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "name: a\n"}}); err != nil {
			t.Fatal(err)
		}
		r.put(wfPath, "name: b\n") // the crashed apply's write
		_, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "name: c\n"}})
		wantCodes(t, err, diag.CodeOutsideFileEdited)
		if !strings.Contains(textOf(err), "git checkout -- "+wfPath) {
			t.Errorf("no way out in the message: %v", err)
		}
	})
}

// Crash recovery, part 2. The managed tree was published, with a manifest that
// still lists the file being deleted as pending; the crash came before the
// delete. The next apply finishes the job, and the file is not orphaned.
func TestOutsideFinishesADeletionThatWasInterrupted(t *testing.T) {
	eachStore(t, func(t *testing.T, r outsideRepo) {
		if _, err := applyWith(r, outsideSet{}); err != nil {
			t.Fatal(err)
		}
		r.put(wfPath, "name: a\n")
		interim := `{"rdk_version":"v","outside_files":{},"stale_outside_files":{"` + wfPath + `":"` + hashOf("name: a\n") + `"}}`
		r.put(manifestPath, interim)

		res, err := applyWith(r, outsideSet{})
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := r.read(wfPath); ok {
			t.Error("the pending deletion was not completed")
		}
		if len(res.Outside) != 1 || res.Outside[0].Code != diag.CodeOutsideFileRemoved {
			t.Errorf("Outside = %+v", res.Outside)
		}
		if m := prevManifest(t, r); len(m.StaleOutsideFiles) != 0 || len(m.OutsideFiles) != 0 {
			t.Errorf("manifest = %+v", m)
		}

		// Edited in the meantime: still refused, still kept.
		r.put(wfPath, "mine")
		r.put(manifestPath, interim)
		_, err = applyWith(r, outsideSet{})
		wantCodes(t, err, diag.CodeOutsideFileStaleEdited)
		if got, _ := r.read(wfPath); got != "mine" {
			t.Errorf("file = %q", got)
		}

		// Generated again before the deletion happened: an ordinary tracked file.
		r.put(wfPath, "name: a\n")
		r.put(manifestPath, interim)
		if _, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "name: z\n"}}); err != nil {
			t.Fatal(err)
		}
		if got, _ := r.read(wfPath); got != "name: z\n" {
			t.Errorf("file = %q", got)
		}
	})
}

// editingStore edits a file just as Materialize begins, which is how an edit
// made after reconcile (but before the delete) looks to the Store.
type editingStore struct {
	repofs.Store
	edit func()
}

func (e editingStore) Materialize(dir string, set *repofs.FileSet) error {
	e.edit()
	return e.Store.Materialize(dir, set)
}

// A deletion that fails after the swap leaves the published manifest naming
// the pending removal, so the next apply finishes it instead of orphaning the
// file; the Store never deletes a file whose content is not what rdk wrote.
func TestOutsideFailedDeletionIsRememberedByThePublishedManifest(t *testing.T) {
	eachStore(t, func(t *testing.T, r outsideRepo) {
		if _, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "name: a\n"}}); err != nil {
			t.Fatal(err)
		}
		racy := r
		racy.store = editingStore{Store: r.store, edit: func() { r.put(wfPath, "edited meanwhile\n") }}
		_, err := applyWith(racy, outsideSet{})
		wantCodes(t, err, diag.CodeOutsideFileFailed)
		if !strings.Contains(textOf(err), "is correct") {
			t.Errorf("the failure does not say the tree is correct: %v", textOf(err))
		}
		if got, _ := r.read(wfPath); got != "edited meanwhile\n" {
			t.Errorf("an edited file was deleted: %q", got)
		}
		m := prevManifest(t, r)
		if m.StaleOutsideFiles[wfPath] != hashOf("name: a\n") || len(m.OutsideFiles) != 0 {
			t.Fatalf("published manifest = %+v, want the pending removal named", m)
		}
		// The next apply sees the edit and refuses to destroy it; once it is
		// reverted, the removal is finished.
		_, err = applyWith(r, outsideSet{})
		wantCodes(t, err, diag.CodeOutsideFileStaleEdited)
		r.put(wfPath, "name: a\n")
		if _, err := applyWith(r, outsideSet{}); err != nil {
			t.Fatal(err)
		}
		if _, ok := r.read(wfPath); ok {
			t.Error("the pending removal was never finished")
		}
		if m := prevManifest(t, r); len(m.StaleOutsideFiles) != 0 {
			t.Errorf("manifest = %+v", m)
		}
	})
}

// Two applies: write, unchanged, edited (error), stale removed.
func TestOutsideEvolutionAcrossApplies(t *testing.T) {
	eachStore(t, func(t *testing.T, r outsideRepo) {
		v1 := outsideSet{files: map[string]string{wfPath: "name: a\n"}}
		for i := 0; i < 2; i++ { // write, then unchanged
			if _, err := applyWith(r, v1); err != nil {
				t.Fatalf("apply %d: %v", i+1, err)
			}
		}
		r.put(wfPath, "name: a\n# mine\n")
		_, err := applyWith(r, v1)
		wantCodes(t, err, diag.CodeOutsideFileEdited)

		r.put(wfPath, "name: a\n") // reverted
		if _, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "name: b\n"}}); err != nil {
			t.Fatal(err)
		}
		if got, _ := r.read(wfPath); got != "name: b\n" {
			t.Errorf("workflow = %q", got)
		}
		if _, err := applyWith(r, outsideSet{}); err != nil {
			t.Fatal(err)
		}
		if _, ok := r.read(wfPath); ok {
			t.Error("a file rdk no longer generates was kept")
		}
	})
}

// The result does not depend on the order the generator added the files in.
func TestOutsideResultIsIndependentOfAddOrder(t *testing.T) {
	files := map[string]string{wfPath: "a", otherPath: "b"}
	var manifests []string
	var conflictCodes [][]string
	for _, order := range [][]string{{wfPath, otherPath}, {otherPath, wfPath}} {
		eachStoreOnce(t, func(r outsideRepo) {
			res, err := applyWith(r, outsideSet{files: files, order: order})
			if err != nil {
				t.Fatal(err)
			}
			var notices []string
			for _, n := range res.Outside {
				notices = append(notices, n.Summary)
			}
			m, _ := r.read(manifestPath)
			manifests = append(manifests, m+strings.Join(notices, "|"))

			r.put(wfPath, "edited")
			r.put(otherPath, "edited")
			_, err = applyWith(r, outsideSet{files: map[string]string{wfPath: "c", otherPath: "d"}, order: order})
			conflictCodes = append(conflictCodes, codesOf(err))
		})
	}
	for i := range manifests {
		if manifests[i] != manifests[0] || !slices.Equal(conflictCodes[i], conflictCodes[0]) {
			t.Fatalf("order changed the result: %q vs %q; %v vs %v", manifests[i], manifests[0], conflictCodes[i], conflictCodes[0])
		}
	}
}

func eachStoreOnce(t *testing.T, f func(r outsideRepo)) {
	t.Helper()
	m := repofs.NewMem()
	r := outsideRepo{
		store: m,
		put:   func(name, content string) { m.Files()[name] = []byte(content) },
		read: func(name string) (string, bool) {
			b, ok := m.Files()[name]
			return string(b), ok
		},
		mode: m.Mode,
	}
	seedConfig(t, r)
	f(r)
}

// Shuffled add orders of many files, all producing one manifest.
func TestOutsideManifestIsIndependentOfShuffledAddOrder(t *testing.T) {
	paths := []string{wfPath, otherPath}
	rng := rand.New(rand.NewPCG(1, 2))
	var want string
	for i := 0; i < 20; i++ {
		order := slices.Clone(paths)
		rng.Shuffle(len(order), func(a, b int) { order[a], order[b] = order[b], order[a] })
		eachStoreOnce(t, func(r outsideRepo) {
			if _, err := applyWith(r, outsideSet{files: map[string]string{wfPath: "a", otherPath: "b"}, order: order}); err != nil {
				t.Fatal(err)
			}
			got, _ := r.read(manifestPath)
			if i == 0 {
				want = got
			} else if got != want {
				t.Fatalf("manifest differs for order %v", order)
			}
		})
	}
}

// A removal failure after publishing is reported against the file, with the
// tree already correct. Here the file is edited between reconcile and delete,
// which the Store's own hash check catches.
func TestOutsideFileFailureDiagnosticsNameTheFileAndWhatState(t *testing.T) {
	cause := errors.New("boom")
	w := outsideFileFailure(repofs.NewOutsideFileError(wfPath, repofs.OutsideWrite, cause))
	r := outsideFileFailure(repofs.NewOutsideFileError(wfPath, repofs.OutsideRemove, cause))
	for _, e := range []error{w, r} {
		wantCodes(t, e, diag.CodeOutsideFileFailed)
		if !strings.Contains(e.Error(), wfPath) || !strings.Contains(e.Error(), "boom") {
			t.Errorf("message = %v", e)
		}
	}
	if !strings.Contains(textOf(w), "was not changed") || !strings.Contains(textOf(r), "is correct") {
		t.Errorf("hints do not say what state the tree is in: %v / %v", w, r)
	}
}

// GitHub may require a check of the workflow, and then nothing can be merged without it.
func TestRemovingThePipelineWarns(t *testing.T) {
	workflow := outsideSet{files: map[string]string{wfPath: "name: a\n"}}
	eachStore(t, func(t *testing.T, r outsideRepo) {
		apply := func(o outsideSet, want bool, what string) {
			t.Helper()
			res, err := applyWith(r, o)
			if err != nil {
				t.Fatal(err)
			}
			got := slices.ContainsFunc(res.Warnings, func(d diag.Diagnostic) bool { return d.Code == diag.CodePipelineRemoved })
			if got != want {
				t.Errorf("%s: warned: %v, want %v", what, got, want)
			}
		}
		apply(outsideSet{}, false, "never there")
		apply(workflow, false, "new")
		apply(workflow, false, "still there")
		apply(outsideSet{}, true, "gone")
		apply(outsideSet{}, false, "gone before")
		apply(workflow, false, "back")
		r.del(wfPath)
		apply(outsideSet{}, true, "gone, and the file was deleted by hand")
	})
}
