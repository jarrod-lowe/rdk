package apply

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"syscall"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/manifest"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// manifestPath is where the manifest lives, repo-relative.
const manifestPath = ManagedDir + "/manifest.json"

// outsideSpec is what apply knows about files rdk owns outside ManagedDir
// (DD-14): the allow-list, each with the sanctioned way for a user to change
// what it does, and a hook for adding them to the file set. The hook is how a
// test supplies an outside file before any generator does; generate.Build adds
// the real ones itself.
type outsideSpec struct {
	// doors maps each allowed repo-relative path to where the user goes
	// instead of editing it ("the hooks in hooks/ (DD-10)"). A path not here
	// cannot be written outside ManagedDir.
	doors map[string]string
	// ever lists, besides doors, every path rdk has ever generated outside
	// ManagedDir that it may still find in a manifest: only these are ever
	// deleted as stale. See everWrittenOutside.
	ever []string
	add  func(*repofs.FileSet) error
}

// everWrittenOutside is every outside path any rdk release has generated.
// APPEND-ONLY: when a path leaves the allow-list (so no longer generated) it
// stays here, so that the rdk which dropped it can still delete the file it
// wrote earlier, and nothing else can: the manifest is a file anyone can edit
// (a merge, a hand edit, a malicious pull request), so a path in it that is not
// here is refused, never deleted, however clean it looks.
var everWrittenOutside = []string{
	".github/workflows/rdk.yml",
	".github/workflows/rdk-security.yml",
}

// defaultOutside is the allow-list: DD-14's rule 12, kept deliberately tiny.
func defaultOutside() outsideSpec {
	return outsideSpec{
		doors: map[string]string{
			".github/workflows/rdk.yml":          "the hooks in hooks/ (DD-10)",
			".github/workflows/rdk-security.yml": "a workflow of your own beside it, on another schedule",
		},
		ever: everWrittenOutside,
	}
}

// door is where the user goes for p instead of editing it. A path that is no
// longer on the allow-list (a file an older rdk wrote) has no door of its own.
// knows reports whether rdk has ever generated p outside ManagedDir (or does
// now): the only paths a manifest may name.
func (o outsideSpec) knows(p string) bool {
	if _, ok := o.doors[p]; ok {
		return true
	}
	return slices.Contains(o.ever, p)
}

func (o outsideSpec) door(p string) string {
	if d, ok := o.doors[p]; ok {
		return d
	}
	return "the customisation point its documentation names"
}

// outsideChanges is what apply decided about the outside files.
type outsideChanges struct {
	writes, deletes []string
	// pipelineRemoved: the last apply left the pipeline's workflow, and this one does
	// not generate it. The file itself may be gone already.
	pipelineRemoved bool
}

// workflowPath is the pipeline's workflow, whose last job main can require.
const workflowPath = ".github/workflows/rdk.yml"

// warnings is what the user has to do because of the changes. A required check that
// never reports stops every merge, and GitHub does not say why.
func (c outsideChanges) warnings() []diag.Diagnostic {
	if !c.pipelineRemoved {
		return nil
	}
	return []diag.Diagnostic{{
		Code:    diag.CodePipelineRemoved,
		File:    workflowPath,
		Summary: "the pipeline is no longer generated, as no environment is defined. If github.sh protected main, GitHub still waits for its check rdk-checks, and nothing can be merged",
		Hint: "before you merge this, an administrator opens the repository on GitHub, then Settings, Rules, Rulesets, \"rdk: main\", " +
			"and deletes it, or sets its enforcement status to Disabled. main is then not protected",
	}}
}

// notices renders the loud part: one line per file written and removed.
func (c outsideChanges) notices() []diag.Diagnostic {
	var out []diag.Diagnostic
	for _, p := range c.writes {
		out = append(out, diag.Diagnostic{
			Code:    diag.CodeOutsideFileWritten,
			Summary: fmt.Sprintf("wrote %s (outside %s/)", p, ManagedDir),
			Attrs:   []diag.Attr{diag.Str("path", p)},
		})
	}
	for _, p := range c.deletes {
		out = append(out, diag.Diagnostic{
			Code:    diag.CodeOutsideFileRemoved,
			Summary: fmt.Sprintf("removed %s (outside %s/), which rdk no longer generates", p, ManagedDir),
			Attrs:   []diag.Attr{diag.Str("path", p)},
		})
	}
	return out
}

// previousManifest is the manifest that the last apply left. A repository without
// one has never been applied: present is false. err is why it could not be read; it
// is returned only once everything that comes before planning has been checked.
type previousManifest struct {
	manifest.Manifest
	raw     []byte
	present bool
	err     error
}

// readPreviousManifest reads the manifest of the last apply, before the
// managed dir is replaced. Absent is the first apply and means no history;
// unreadable, malformed or naming a path it must not is the user's to fix,
// since guessing would either forget files rdk owns or claim ones it does not.
// The raw bytes and whether the file existed are what Materialize compares against
// under the lock. The version is kept, if it could be read, even when the rest is
// refused: a newer rdk may write a manifest, or name a file, that this one does not
// know.
func readPreviousManifest(store repofs.Store, o outsideSpec) previousManifest {
	var m manifest.Manifest
	raw, err := store.ReadFile(manifestPath)
	if errors.Is(err, fs.ErrNotExist) {
		return previousManifest{}
	}
	if err == nil {
		if m, err = manifest.Parse(raw); err == nil {
			err = validateManifestPaths(m, o)
		}
	}
	if err != nil {
		return previousManifest{Manifest: manifest.Manifest{RdkVersion: manifest.Version(raw)}, err: diag.Wrap(err, diag.Diagnostic{
			Code:    diag.CodeManifestUnreadable,
			File:    manifestPath,
			Summary: "cannot read rdk's manifest of the files it owns outside " + ManagedDir + "/",
			Hint: "if git left merge-conflict markers in it, resolve them (either side will do) and re-run; " +
				"otherwise restore it with git checkout -- " + manifestPath + ". Deleting it makes rdk refuse only those files it wrote earlier " +
				"whose content differs from what rdk would now write, until you move them aside",
		})}
	}
	return previousManifest{Manifest: m, raw: raw, present: true}
}

// validateManifestPaths refuses a manifest naming a path rdk could never have
// written there. The manifest is read from the working tree, so it is input:
// without this, a key like "go.mod" with go.mod's own hash would make apply
// delete the user's file. Every key must be a clean repo-relative path that is
// not under ManagedDir, the scratch dir or .git, and must be a path rdk has
// ever generated outside ManagedDir (everWrittenOutside). Keys are checked in
// sorted order so the same bad manifest names the same key every time.
func validateManifestPaths(m manifest.Manifest, o outsideSpec) error {
	var keys []string
	for p := range m.OutsideFiles {
		keys = append(keys, p)
	}
	for p := range m.StaleOutsideFiles {
		keys = append(keys, p)
	}
	slices.Sort(keys)
	for _, p := range keys {
		if err := repofs.AtRepoRoot(p).Check(); err != nil {
			return fmt.Errorf("it names %q, which is not a path rdk writes: %w", p, err)
		}
		if p == ".git" || strings.HasPrefix(p, ".git/") {
			return fmt.Errorf("it names %q, which is inside .git/", p)
		}
		if !o.knows(p) {
			return fmt.Errorf("it names %q, which rdk has never written outside %s/", p, ManagedDir)
		}
	}
	return nil
}

// outsideDiagnostics turns Reconcile's conflicts into diagnostics, each naming
// the file and the way to change it that is not editing it.
func outsideDiagnostics(cs []manifest.Conflict, o outsideSpec) []diag.Diagnostic {
	var out []diag.Diagnostic
	for _, c := range cs {
		d := diag.Diagnostic{File: c.Path}
		door := o.door(c.Path)
		switch c.Kind {
		case manifest.Collision:
			d.Code = diag.CodeOutsideFileCollision
			d.Summary = "already exists, but rdk did not write it; rdk never adopts or overwrites a file it does not own"
			d.Hint = "move it aside or delete it, then re-run; to change what rdk generates here, use " + door
		case manifest.Edited:
			d.Code = diag.CodeOutsideFileEdited
			d.Summary = "was edited since rdk last wrote it; rdk owns this file and regenerates it on every apply"
			d.Hint = "revert your edit (git checkout -- " + c.Path + ") and re-run; to change what it does, use " + door
		default:
			d.Code = diag.CodeOutsideFileStaleEdited
			d.Summary = "is no longer generated, but was edited since rdk last wrote it, so rdk will not delete it"
			d.Hint = "delete it yourself, or revert your edit (git checkout -- " + c.Path + ") so rdk can delete it, then re-run; " +
				"anything of yours belongs in " + door
		}
		out = append(out, d)
	}
	return out
}

// planOutside is DD-14's per-file algorithm for this apply. It adds the
// outside files to set (allow-list, removals, the manifest) and returns what
// will be written and removed, or every conflict at once with nothing
// written.
//
// Ordering, which Store.Materialize implements (DD-14, Revised 2026-12-23):
//
//  1. outside files are written atomically, before the managed tree;
//  2. the managed tree, whose manifest names every hash, is published;
//  3. stale outside files are deleted, then a final manifest replaces the one
//     that still listed them.
//
// So the manifest never claims a hash for content that is not on disk, and a
// crash anywhere leaves the next apply able to finish: a written file the
// manifest has not caught up with is recognised by its content; a pending
// deletion is remembered in the published manifest.
func planOutside(store repofs.Store, set *repofs.FileSet, o outsideSpec, prev previousManifest, version string) (outsideChanges, error) {
	if o.add != nil {
		if err := o.add(set); err != nil {
			return outsideChanges{}, err
		}
	}
	for p := range o.doors {
		set.AllowOutside(p)
	}
	planned := set.OutsideFiles()
	for p := range planned {
		if _, ok := o.doors[p]; !ok {
			return outsideChanges{}, fmt.Errorf("%s was generated outside %s/ but is not on the outside-file allow-list", p, ManagedDir)
		}
	}

	if prev.err != nil {
		return outsideChanges{}, prev.err
	}
	// Planned against this manifest; Materialize re-reads it under the lock.
	set.ExpectManifest(path.Base(manifestPath), prev.raw, prev.present)
	seen := map[string][]byte{}
	seenPresent := map[string]bool{}
	readDisk := func(p string) ([]byte, bool, error) {
		b, err := store.ReadFile(p)
		// A file where a parent directory should be means nothing is at p;
		// writing it then fails, naming the obstruction.
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			seen[p], seenPresent[p] = nil, false
			return nil, false, nil
		}
		b = manifest.LF(b)
		seen[p], seenPresent[p] = b, err == nil
		return b, err == nil, err
	}
	plan, conflicts, err := manifest.Reconcile(prev.Manifest, planned, readDisk)
	if err != nil {
		return outsideChanges{}, diag.Wrap(err, diag.Diagnostic{
			Code:    diag.CodeOutsideFileFailed,
			Summary: "cannot read a file rdk owns outside " + ManagedDir + "/",
			Hint:    "read the cause above, fix it, then re-run; nothing was written",
		})
	}
	if len(conflicts) > 0 {
		var errs []error
		for _, d := range outsideDiagnostics(conflicts, o) {
			errs = append(errs, diag.New(d))
		}
		return outsideChanges{}, errors.Join(errs...)
	}

	// Reconcile approved each write against the state it just read; Materialize
	// holds the lock and refuses if that state has since changed.
	for p := range planned {
		set.ExpectOutside(p, seenPresent[p], manifest.Hash(seen[p]))
	}

	final := manifest.Manifest{RdkVersion: version, OutsideFiles: map[string]string{}}
	for p, b := range planned {
		final.OutsideFiles[p] = manifest.Hash(b)
	}
	published := final
	if len(plan.Deletes) > 0 {
		tracked := prev.Tracked()
		published.StaleOutsideFiles = map[string]string{}
		for _, p := range plan.Deletes {
			published.StaleOutsideFiles[p] = tracked[p]
			if err := set.RemoveOutside(p, tracked[p]); err != nil {
				return outsideChanges{}, err
			}
		}
		if err := set.SettleJSON("manifest.json", final); err != nil {
			return outsideChanges{}, err
		}
	}
	if err := set.JSON(repofs.Managed("manifest.json"), published); err != nil {
		return outsideChanges{}, err
	}
	_, had := prev.Tracked()[workflowPath]
	_, has := planned[workflowPath]
	return outsideChanges{writes: slices.Clone(plan.Writes), deletes: slices.Clone(plan.Deletes), pipelineRemoved: had && !has}, nil
}

// outsideFileFailure is the diagnostic for a Materialize failure on an outside
// file (err carries which, via repofs.OutsideFilePath). A write fails before the managed tree is touched; a removal after it
// is published, when the tree is correct and a re-run retries the removal.
func outsideFileFailure(err error) error {
	p, removing, _ := repofs.OutsideFilePath(err)
	d := diag.Diagnostic{File: p, Code: diag.CodeOutsideFileFailed}
	if repofs.OutsideFileSettle(err) {
		d.Summary = "removed stale outside files but could not write the final manifest; re-run apply"
		d.Hint = "the generated tree in " + ManagedDir + "/ is correct and the stale files are gone, but " + manifestPath +
			" still lists them as pending; fix the cause above, then re-run, which settles it"
	} else if removing {
		d.Summary = "cannot remove this file, which rdk no longer generates"
		d.Hint = "the generated tree in " + ManagedDir + "/ is correct; fix the cause above, then re-run, which retries the removal"
	} else {
		d.Summary = "cannot write this file, which rdk owns outside " + ManagedDir + "/"
		d.Hint = "check permissions and that no symlink or directory is in the way, then re-run; " + ManagedDir + "/ was not changed"
	}
	if errors.Is(err, repofs.ErrUnsafePath) {
		d.Code = diag.CodeUnsafePath
	}
	return diag.Wrap(err, d)
}
