// Package apply orchestrates one rdk apply: parse definitions, build the file
// set, materialize the managed dir. All filesystem access is via repofs.
package apply

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	pathpkg "path"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/classification"
	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/generate"
	"github.com/jarrod-lowe/rdk/internal/gomod"
	"github.com/jarrod-lowe/rdk/internal/kind/browsertests"
	"github.com/jarrod-lowe/rdk/internal/kind/deploytests"
	"github.com/jarrod-lowe/rdk/internal/kind/liveupdates"
	"github.com/jarrod-lowe/rdk/internal/kind/scheduledtests"
	"github.com/jarrod-lowe/rdk/internal/kind/stepfunction"
	"github.com/jarrod-lowe/rdk/internal/kind/typescript"
	"github.com/jarrod-lowe/rdk/internal/manifest"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schemas"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

const (
	// DefsDir is the user-owned definitions directory (repo-relative).
	DefsDir = "rdk"
	// ManagedDir is wholly rdk-owned: replaced atomically every apply.
	ManagedDir = "rdk-managed"
)

// Result summarises an apply for the CLI (rule 6: loud).
type Result struct {
	FilesWritten int
	// Warnings names entries in the definitions dir that were ignored. An
	// ignored file is a resource that does not get generated, so the CLI
	// reports these even though the apply succeeded.
	Warnings []diag.Diagnostic
	// Outside lists the files written and removed outside ManagedDir (DD-14:
	// apply is loud about them, because removing a CI workflow changes deploy
	// behaviour). Written files come first, then removed ones, each sorted.
	Outside []diag.Diagnostic
	// Created names each directory rdk made for a module that the user is to
	// write, which the CLI reports: what is in it is not finished.
	Created []diag.Diagnostic
	// VersionChanged says which rdk made the files before, and what to do, if it
	// was not this one. Nil when nothing changed, and on a first apply.
	VersionChanged *diag.Diagnostic
}

// needsGoModule returns the first definition whose kind generates Go code,
// and so needs the module path from go.mod. Returning the definition, not just
// a bool, lets the go-mod-missing error name what asked for it.
func needsGoModule(defs []parse.Definition) (parse.Definition, bool) {
	for _, d := range defs {
		if generate.GeneratesCode(d) {
			return d, true
		}
	}
	return parse.Definition{}, false
}

// generateContext builds what generate.Build needs besides the definitions.
// go.mod is the user's file and a repo with nothing that generates code need
// not have one, so it is read only when gen, the definition that needs it, is
// non-nil.
func generateContext(store repofs.Store, gen *parse.Definition) (generate.Context, error) {
	var gctx generate.Context
	if gen == nil {
		return gctx, nil
	}
	path, err := gomod.ModulePath(store)
	if err != nil {
		var de *diag.Error
		if errors.As(err, &de) && de.Code == diag.CodeGoModMissing {
			// gomod does not know why it was asked; say which definition needs
			// go.mod, since a reader with several would otherwise have to guess.
			d := de.Diagnostic
			d.Summary = fmt.Sprintf("%s (kind: %s) generates Go code, which needs go.mod's module path, and this repository has no go.mod",
				pathpkg.Join(DefsDir, gen.File), gen.Kind)
			return generate.Context{}, diag.New(d)
		}
		return generate.Context{}, err
	}
	gctx.ModulePath = path
	return gctx, nil
}

// Run performs apply against the repo the store is rooted at. Pure generation:
// definitions in, repo content out — no network, no cloud (rules 1-2).
func Run(store repofs.Store, version string) (Result, error) {
	return RunWith(store, Options{Version: version})
}

// Options is what the command line decides about an apply.
type Options struct {
	// Version is the running rdk's.
	Version string
	// AllowOlder lets it replace what a newer rdk generated.
	AllowOlder bool
	// AllowRenames lets it leave behind what may be deployed (checkMoves).
	AllowRenames bool
	// Origin returns the origin remote's URL and whether there is one, to compare
	// the deployment files with. It is injected so a test needs no git, and nil
	// compares nothing. The URL may hold credentials and is never printed.
	Origin func() (string, bool)
}

// RunWith is Run with all its options.
func RunWith(store repofs.Store, opts Options) (Result, error) {
	return run(store, opts, connect.Resolve, naming.Default{}, defaultOutside())
}

// resolver is connect.Resolve, passed in so a test can supply warnings no
// registered kind produces yet.
type resolver func([]parse.Definition, connect.Names) (connect.Graph, []diag.Diagnostic)

func run(store repofs.Store, opts Options, resolve resolver, policy naming.Policy, outside outsideSpec) (res Result, err error) {
	// Checked before parsing, not only once something fails: a hard kill or
	// power loss between Materialize's two renames (see Store.Materialize's
	// doc comment — displace the current tree to .rdk/old, then publish the
	// new one in its place) can leave ManagedDir absent with the last good
	// tree sitting at .rdk/old. If the definitions are also broken — mid-edit
	// when the machine died — the very next step, parse.Dir, fails with an
	// error that only ever talks about a YAML field, and the reader has no
	// way to learn their managed tree is gone and safe rather than gone for
	// good. Detecting it now and carrying the fact through the defer below is
	// what lets whatever failure Run ultimately returns say that too.
	//
	// Detected, not failed on: a run that goes on to succeed republishes
	// ManagedDir and sweeps .rdk/old unconditionally (Materialize's final
	// step, on every path including this one), healing the state completely.
	// Failing here outright would block the very re-run that fixes it.
	hadInterruptedSwap := interruptedSwapPending(store)
	defer func() {
		if err == nil || !hadInterruptedSwap {
			return
		}
		// Re-checked, not trusted to still be true: if this run's own
		// Materialize got as far as publishing before failing on something
		// after that — ErrSweep, ErrLockNotReleased, or the after-publish
		// half of ErrLockLost (see their own doc comments in repofs) —
		// ManagedDir exists again and those diagnostics already say the tree
		// is correct. Claiming it's still absent here would be false.
		if _, statErr := store.ReadDir(ManagedDir); !errors.Is(statErr, fs.ErrNotExist) {
			return
		}
		err = withInterruptedSwapNotice(err)
	}()

	// Before the definitions: an older rdk may not know a field in them, and would
	// blame the file and not itself.
	prev := readPreviousManifest(store, outside)
	versionChanged, err := checkVersion(prev, opts)
	if err != nil {
		return Result{}, err
	}

	defs, warnings, err := parse.Dir(store, DefsDir)
	if err != nil {
		return Result{}, err
	}
	defs, wrong := readDocuments(store, defs)
	defs, missing := readFetched(store, defs)
	schemaSet, schemaDiags := schemas.Load(store)
	if err := connect.Error(slices.Concat(wrong, missing, schemaDiags)); err != nil {
		return Result{}, err
	}
	warnings = append(warnings, schemaDiags...)
	// Before anything reads the connections, which have the schemas' fixed values from here on.
	defs, schemaDiags = withSchemas(defs, schemaSet)
	defs, tds := giveTypes(withUses(defs))
	// The deployment files say where the definitions run. Each is validated
	// as it is read; how they fit the definitions, and one another, is
	// checked below with every other error, so one run shows them all.
	files, loadWarnings, err := deployment.Load(store, deployment.DefaultDir)
	if err != nil {
		return Result{}, err
	}

	warnings = append(warnings, loadWarnings...)

	// Every error in one run: naming and connection errors are gathered
	// together and reported as one set, so fixing one never uncovers another
	// that was already there. Physical names are made first because checks
	// that read them (value lengths) need them: a target that could not be
	// named reports lengths with no maximum, and everything else in connection
	// resolution still runs. A broken definition is still reported
	// ahead of both, and both ahead of a missing go.mod.
	names, nds := NameTable(defs, policy)
	var envNames []string
	for _, e := range environments(defs) {
		envNames = append(envNames, e.Name)
	}
	graph, cds := resolve(defs, connect.Names{Table: names, Environments: envNames})
	// Naming first, then the resolver's own order (sorted by file and field);
	// a stable sort by file and field merges them, so the result does not
	// depend on definition order.
	zones := zonesIn(defs, graph)
	deps, dds := resolveDeployments(defs, files, zones)
	dds = append(dds, checkZones(defs, deps, zones, names)...)
	dds = append(dds, checkDeployment(defs, deps)...)
	all := append(append(slices.Clone(nds), cds...), dds...)
	// Clashes that only a deployment's real account numbers and regions show.
	all = append(all, NameClashes(defs, deps, policy)...)
	moves := checkMoves(store, defs, deps, opts.AllowRenames)
	all = append(all, moves...)
	given, sds := settings.Resolve(defs)
	all = append(all, sds...)
	classes, clds := classification.Resolve(defs)
	clds = append(clds, classes.Connections(defs, graph)...)
	clds = append(clds, classes.Handling(defs, given, deps)...)
	clds = append(clds, classes.Keys(defs)...)
	all = append(all, clds...)
	all = append(all, tds...)
	all = append(all, schemaDiags...)
	all = append(all, checkCalledFunctions(defs, given, environments(defs))...)
	all = append(all, checkTokens(defs)...)
	all = append(all, checkAlarms(defs, given, environments(defs))...)
	deps = giveAlarmTopics(defs, given, deps)
	all = append(all, checkAlarmTopics(defs, given, deps)...)
	tests := checkScheduledTests(defs, graph, given, environments(defs))
	all = append(all, tests...)
	all = append(all, checkCDNs(defs)...)
	all = append(all, checkDashboards(defs)...)
	all = append(all, checkAppBuckets(defs, graph, given, environments(defs))...)
	all = append(all, checkAppSamples(store, defs)...)
	mds, created, err := checkUserModules(store, defs)
	if err != nil {
		return Result{}, err
	}
	all = append(all, mds...)
	pds, err := checkPermissions(defs, deps)
	if err != nil {
		return Result{}, err
	}
	all = append(all, pds...)
	ids, err := checkInlinePolicies(defs, graph, classes)
	if err != nil {
		return Result{}, err
	}
	all = append(all, ids...)
	slices.SortStableFunc(all, func(a, b diag.Diagnostic) int {
		return cmp.Or(strings.Compare(a.File, b.File), cmp.Compare(a.At, b.At), strings.Compare(a.Field, b.Field))
	})
	if err := connect.Error(all); err != nil {
		return Result{}, err
	}
	// Warnings (a size rdk could not fully check) ride on the result like the
	// ignorable-file warnings, so a failed apply shows none of them.
	_, connWarnings := connect.Split(cds)
	if len(envNames) == 0 {
		// No environment means no names to measure; no-environments says so,
		// and a size warning for every connection would only repeat it.
		connWarnings = slices.DeleteFunc(connWarnings, func(d diag.Diagnostic) bool {
			return d.Code == diag.CodeEnvironmentSizeUnchecked || d.Code == diag.CodeLimitPolicyUnchecked
		})
	}
	warnings = append(warnings, connWarnings...)
	_, deployWarnings := connect.Split(dds)
	warnings = append(warnings, deployWarnings...)
	_, moduleWarnings := connect.Split(mds)
	warnings = append(warnings, moduleWarnings...)
	_, moveWarnings := connect.Split(moves)
	warnings = append(warnings, moveWarnings...)
	_, permissionWarnings := connect.Split(pds)
	warnings = append(warnings, permissionWarnings...)
	warnings = append(warnings, tests...)
	_, settingWarnings := connect.Split(sds)
	warnings = append(warnings, settingWarnings...)
	_, classWarnings := connect.Split(clds)
	warnings = append(warnings, classWarnings...)
	if len(envNames) == 0 {
		warnings = append(warnings, noEnvironments())
	}
	warnings = append(warnings, originWarning(files, len(envNames), opts.Origin)...)

	// After parsing, so a broken definition is reported first. Like a parse
	// error, a go.mod failure returns before anything is written, and flows
	// through the interrupted-swap notice defer above.
	var gen *parse.Definition
	if d, ok := needsGoModule(defs); ok {
		gen = &d
	}
	gctx, err := generateContext(store, gen)
	if err != nil {
		return Result{}, err
	}
	if gen != nil {
		w, err := goModGaps(store, defs)
		if err != nil {
			return Result{}, err
		}
		warnings = append(warnings, w...)
	}

	gctx.Schemas, gctx.ToldApart = schemaSet.GoFiles(), schemaSet.ToldApart
	set, err := generate.Build(defs, deps, graph, names, gctx)
	if err != nil {
		return Result{}, err
	}
	// Dependabot reads .yaml too, but .yml first, so the seed would hide the user's file.
	if _, err := store.ReadFile(".github/dependabot.yaml"); err == nil {
		set.DropSeed(repofs.AtRepoRoot(generate.DependabotFile))
	}

	warnings = append(warnings, unwantedWarnings(store, defs)...)
	dropBrowserSeeds(store, set, defs)
	warnings = append(warnings, checkHandlers(store, set, defs, gctx.ModulePath)...)

	// Before anything is published: replacing the managed dir would delete
	// state that Terraform left there.
	if err := stateInManagedDir(store); err != nil {
		return Result{}, err
	}

	outsidePlan, err := planOutside(store, set, outside, prev, opts.Version)
	if err != nil {
		return Result{}, err
	}

	warnings = append(warnings, outsidePlan.warnings()...)

	if err := store.Materialize(ManagedDir, set); err != nil {
		if errors.Is(err, repofs.ErrPublishNotDurable) {
			return Result{}, diag.Wrap(err, diag.Diagnostic{
				Code:    diag.CodeWriteManagedDir,
				Summary: fmt.Sprintf("wrote %s/, but could not flush it to disk", ManagedDir),
				Hint:    "the generated tree is in place; fix the cause above, then re-run, which finishes the apply",
			})
		}
		if errors.Is(err, repofs.ErrManifestChanged) {
			return Result{}, diag.Wrap(err, diag.Diagnostic{
				Code:    diag.CodeManagedDirChanged,
				File:    manifestPath,
				Summary: "another rdk apply changed " + ManagedDir + "/ while this one was planning; re-run",
				Hint:    "nothing was written; this apply planned against a manifest that is no longer the current one. Re-run rdk apply",
			})
		}
		if p, _, ok := repofs.OutsideFilePath(err); ok {
			// Changed after reconcile: the same conflicts, found later, under
			// the lock, and before the managed tree was touched.
			kind := manifest.Kind(-1)
			switch {
			case errors.Is(err, repofs.ErrOutsideEdited):
				kind = manifest.Edited
			case errors.Is(err, repofs.ErrOutsideCollision):
				kind = manifest.Collision
			}
			if kind >= 0 {
				var errs []error
				for _, d := range outsideDiagnostics([]manifest.Conflict{{Path: p, Kind: kind}}, outside) {
					d.Hint += "; it changed while this apply was running, so nothing further was written and " + ManagedDir + "/ was not changed"
					errs = append(errs, diag.New(d))
				}
				return Result{}, errors.Join(errs...)
			}
			return Result{}, outsideFileFailure(err)
		}
		if seedPath, ok := repofs.SeedPath(err); ok {
			// Checked first: a seed failure can wrap ErrUnsafePath, which the
			// branch below would name as ManagedDir's problem. Seeds are
			// created under the lock, before anything is published, so the
			// hint can promise rdk-managed/ is as it was; seeds created before
			// the failing one are the user's and stay, and a re-run skips them.
			d := diag.Diagnostic{
				File:    seedPath,
				Summary: "cannot create this file",
				Hint:    "check permissions and free space, then re-run; " + ManagedDir + "/ was not changed",
			}
			switch {
			case errors.Is(err, repofs.ErrUnsafePath):
				d.Code = diag.CodeUnsafePath
				// A symlink or a plain file in a parent position: both are
				// ErrUnsafePath, so the hint cannot say only "symlink".
				d.Hint = "remove or rename the path named above, then re-run; " + ManagedDir + "/ was not changed"
			case errors.Is(err, repofs.ErrScratchTarget):
				// Not expected here (Materialize checks the scratch dir
				// first), but a seed's temp file lives in it, so it can be
				// reached; classified as the non-seed branch below would.
				d.Code = diag.CodeScratchTarget
				d.File = repofs.ScratchDir
				d.Summary = "cannot use it as rdk's scratch space"
				d.Hint = "remove " + repofs.ScratchDir + ", then re-run"
			case errors.Is(err, repofs.ErrSeedTarget):
				d.Code = diag.CodeSeedNotAFile
				if slices.Contains(slices.Collect(maps.Values(userModuleDirs(defs))), seedPath) {
					d.Code = diag.CodeModuleDirUnusable // it appeared since checkUserModules looked
				}
				d.Hint = "remove or rename it, then re-run; " + ManagedDir + "/ was not changed"
			default:
				d.Code = diag.CodeSeedFailed
			}
			return Result{}, diag.Wrap(err, d)
		}
		if errors.Is(err, repofs.ErrUnsafePath) {
			// Named for completeness with Store's contract: ManagedDir is a
			// constant single path component today, so this cannot actually
			// fire, but Materialize's signature takes an arbitrary
			// repo-relative managedDir, and a caller that ever nests it hits
			// this instead of a silent write through a symlinked parent.
			return Result{}, diag.Wrap(err, diag.Diagnostic{
				Code:    diag.CodeUnsafePath,
				File:    ManagedDir,
				Summary: "cannot write it",
				Hint:    "remove the symlink named above, then re-run",
			})
		}
		if errors.Is(err, repofs.ErrScratchTarget) {
			// The generic write-managed-dir hint ("check permissions and free
			// space") would send the reader nowhere useful here: the fix is
			// not a permission or disk problem, it's a specific path that has
			// to be removed. Naming it is the whole point of a separate code.
			return Result{}, diag.Wrap(err, diag.Diagnostic{
				Code:    diag.CodeScratchTarget,
				File:    repofs.ScratchDir,
				Summary: "cannot use it as rdk's scratch space",
				Hint:    "remove " + repofs.ScratchDir + ", then re-run",
			})
		}
		if errors.Is(err, repofs.ErrSweep) {
			// The tree is already correct here, so the summary leads with that.
			// Swallowing this would only move the problem: the same locked file
			// blocks the next apply's mandatory scratch clear, far from its cause.
			return Result{}, diag.Wrap(err, diag.Diagnostic{
				Code: diag.CodeScratchNotRemoved,
				Summary: fmt.Sprintf("rdk apply: wrote %d files to %s/, but could not remove the displaced copy",
					set.ManagedLen(), ManagedDir),
				Hint: "the generated tree is correct; clear " + repofs.ScratchDir + "/old, then re-run",
			})
		}
		if errors.Is(err, repofs.ErrLockNotReleased) {
			// Checked before LockTargetDiagnostic, deliberately: a release
			// that fails because the lock path itself is now unusable (a
			// directory where .rdk/apply.lock was, say) wraps both
			// ErrLockNotReleased and ErrLockTarget — readLockFile's guard is
			// what ReleaseLock's own read failure runs into. Checking
			// LockTargetDiagnostic first would report "cannot use rdk's
			// lock files" and never say the apply itself succeeded, which is
			// the one obligation this whole diagnostic exists to meet (rule
			// 11). Same shape as ErrSweep otherwise, and reaches here for
			// the same reason: Materialize's own body only ever returns this
			// from its deferred release, which can only override a nil
			// result (see Materialize's named return), so the tree really
			// was written — and swept, if there was a previous one — before
			// this fired.
			return Result{}, diag.Wrap(err, diag.Diagnostic{
				Code: diag.CodeLockNotReleased,
				Summary: fmt.Sprintf("rdk apply: wrote %d files to %s/, but could not release its lock",
					set.ManagedLen(), ManagedDir),
				Hint: "the generated tree is correct; this apply has already finished — read the cause above for what's blocking " + repofs.ScratchDir + "/apply.lock, clear it, then re-run",
			})
		}
		if d, ok := LockTargetDiagnostic(err); ok {
			return Result{}, diag.Wrap(err, d)
		}
		if errors.Is(err, repofs.ErrLockLost) {
			// Not apply-locked: this run was not refused a lock, it held one
			// and had it taken away mid-flight. Saying "another apply is
			// running" would send the reader looking for a queue to wait in,
			// when what actually happened is that something destroyed this
			// run's claim. The hint does not say "nothing was written": the
			// revalidation this wraps fires at two different points, and at
			// the later one the tree has already been published — the cause
			// below says which, so the hint only needs to point there.
			return Result{}, diag.Wrap(err, diag.Diagnostic{
				Code:    diag.CodeLockLost,
				Summary: "this apply's lock was broken while it was running",
				Hint:    "read the cause above for what, if anything, was published (seed files already created, such as under handlers/, are yours and are kept), then re-run — and check who is using --break-lock on a live lock",
			})
		}
		if errors.Is(err, repofs.ErrLocked) {
			// No Cause here (diag.New, not diag.Wrap): the wrapped error's own
			// text is the same holder details in a different shape, and setting
			// it as Cause would print them twice.
			d, _ := LockedDiagnostic(err)
			return Result{}, diag.New(d)
		}
		if errors.Is(err, repofs.ErrPublish) {
			// rdk-managed/ is absent right now, which is alarming to look at.
			// Both trees are still on disk under the scratch, so the honest
			// reassurance is that nothing is lost — without sending the reader
			// into rdk's own working directory to verify it.
			return Result{}, diag.Wrap(err, diag.Diagnostic{
				Code:    diag.CodePublishFailed,
				Summary: fmt.Sprintf("built the tree but could not move it into %s/", ManagedDir),
				Hint:    "nothing is lost; clear the cause above, then re-run to publish it",
			})
		}
		if errors.Is(err, repofs.ErrShuttingDown) {
			// Reachable, not hypothetical: acquireLock's shutdown check runs
			// only after writeScratchTemp's own write-and-fsync — a real I/O
			// window — so a SIGINT/SIGTERM landing there lets the signal
			// handler's PrepareShutdown (cmd/root.go's handleSignals) win the
			// race and foreclose this acquisition instead of the acquisition
			// winning and the handler cleaning up afterward. See
			// acquireLock's and PrepareShutdown's own doc comments in
			// repofs/store.go for the mechanism this relies on.
			//
			// This is also Materialize's very first possible failure —
			// ensureScratchDir, then this acquireLock, before a single byte
			// of the new tree is written and before ManagedDir is touched at
			// all — so unlike every other branch above, there is no tree
			// state to reassure the reader about: it was never approached,
			// not merely left correct. The generic write-managed-dir hint
			// would be doubly false here: there is no permissions or disk
			// problem to check, and the run did not fail — the user pressed
			// Ctrl-C (or something sent SIGTERM), and rdk did exactly what
			// that asked.
			return Result{}, diag.Wrap(err, diag.Diagnostic{
				Code:    diag.CodeInterrupted,
				Summary: fmt.Sprintf("rdk apply: interrupted before writing to %s/", ManagedDir),
				Hint:    fmt.Sprintf("nothing is wrong and nothing was written: %s/ is exactly as it was before this run — rdk was asked to shut down before this apply began; re-run rdk apply if you still want it applied", ManagedDir),
			})
		}
		return Result{}, diag.Wrap(err, diag.Diagnostic{
			Code:    diag.CodeWriteManagedDir,
			Summary: fmt.Sprintf("cannot write %s/", ManagedDir),
			Hint:    "check permissions and free space",
		})
	}
	// After Materialize, deliberately: a failed apply returns no Result, so
	// warnings about a tree that was never published would be lost or, worse,
	// shown beside an error. Read-only, and the seeds this run created under
	// the lock already exist by now, so a new lambda's directory is never
	// mistaken for an orphan.
	warnings = append(warnings, orphanedHandlers(store, defs)...)
	warnings = append(warnings, orphanedDeployTests(store, defs)...)
	warnings = append(warnings, orphans(store, defs, browsertests.Dir, []string{browsertests.Name}, diag.CodeOrphanedBrowserTest, "directories of browser tests")...)
	warnings = append(warnings, orphans(store, defs, scheduledtests.Dir, []string{scheduledtests.Name}, diag.CodeOrphanedScheduledTest, "directories of tests that run on a schedule")...)
	warnings = append(warnings, orphanedTypeScript(store, defs)...)
	warnings = append(warnings, orphanedModules(store, defs)...)
	return Result{FilesWritten: set.ManagedLen(), Warnings: warnings, Outside: outsidePlan.notices(), Created: created, VersionChanged: versionChanged}, nil
}

// HandlersDir holds user-owned handler code, one directory per lambda.
const HandlersDir = "handlers"

// orphanedHandlers warns about directories directly under handlers/ that no
// kind: lambda definition names, or live-updates or stepfunction, whose messages and answers have their types there (DD-3: user code is never rewritten or
// deleted, so the user is told rather than the directory removed). Names
// starting with "." or "_" are skipped, as Go's tooling skips them and editors
// create them. Entries come back sorted by name, so output is deterministic.
//
// It never fails the apply. By this point the tree is published; failing now
// would report a failed run for a successful one. A handlers/ that cannot be
// listed (permissions, or a file or escaping symlink in its place) is
// therefore a warning, so the user still hears the check did not happen. A
// missing handlers/ is normal and silent. A symlink to a directory is read
// through by the Store, but symlinked entries inside handlers/ are not
// counted as handler directories.
func orphanedHandlers(store repofs.Store, defs []parse.Definition) []diag.Diagnostic {
	return orphans(store, defs, HandlersDir, []string{"lambda", liveupdates.Name, stepfunction.Name}, diag.CodeOrphanedHandler, "handler directories")
}

// orphanedDeployTests is the same for the tests of a deployment.
func orphanedDeployTests(store repofs.Store, defs []parse.Definition) []diag.Diagnostic {
	return orphans(store, defs, deploytests.Dir, []string{deploytests.Name}, diag.CodeOrphanedDeployTest, "directories of tests")
}

// orphanedTypeScript is the same for the TypeScript apps.
func orphanedTypeScript(store repofs.Store, defs []parse.Definition) []diag.Diagnostic {
	return orphans(store, defs, typescript.Dir, []string{typescript.Name}, diag.CodeOrphanedTypeScript, "directories of apps")
}

func orphans(store repofs.Store, defs []parse.Definition, top string, kinds []string, code, what string) []diag.Diagnostic {
	entries, err := store.ReadDir(top)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return []diag.Diagnostic{{
			Code:    diag.CodeHandlersUnreadable,
			File:    top,
			Summary: "cannot list it, so orphaned " + what + " were not checked: " + err.Error(),
			Hint:    "fix the problem named above, then re-run; the apply itself succeeded",
		}}
	}
	named := map[string]bool{}
	for _, d := range defs {
		if slices.Contains(kinds, d.Kind) {
			named[d.Name] = true
		}
	}
	var out []diag.Diagnostic
	for _, e := range entries {
		if !e.IsDir || strings.HasPrefix(e.Name, ".") || strings.HasPrefix(e.Name, "_") || named[e.Name] {
			continue
		}
		// Trailing slash: Line() renders "File: Summary", so the line reads
		// "handlers/old/: no kind: lambda ...", naming a directory.
		dir := pathpkg.Join(top, e.Name) + "/"
		out = append(out, diag.Diagnostic{
			Code:    code,
			File:    dir,
			Summary: fmt.Sprintf("no kind: %s definition is named %q", strings.Join(kinds, " or "), e.Name),
			Hint:    "delete it if you no longer need it; rdk never deletes your code",
		})
	}
	return out
}

// interruptedSwapPending reports whether ManagedDir is absent while
// repofs.ScratchDir+"/old" holds a tree — the state Store.Materialize's own
// doc comment describes as reachable only by a hard kill or power loss
// between its two renames (the current tree displaced to .rdk/old, then the
// new one published in its place).
//
// A read error other than "not found" on either path is treated as "not this
// state" rather than guessed at: this function only ever adds a fact to a
// failure that already has its own cause (see withInterruptedSwapNotice), so
// understating is the safe direction. In particular a fresh repository —
// nothing at ManagedDir, nothing at .rdk/old — must not trip it: the first
// ReadDir there returns not-exist, which is also what this function itself
// returns for, so both checks report "not this state" and it correctly stays
// silent on the very first apply anyone ever runs.
func interruptedSwapPending(store repofs.Store) bool {
	if _, err := store.ReadDir(ManagedDir); !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	_, err := store.ReadDir(repofs.ScratchDir + "/old")
	return err == nil
}

// interruptedSwapHintSuffix and interruptedSwapAttrs carry the interrupted-
// swap fact appended by withInterruptedSwapNotice. Appended to Hint, not
// Summary: this is what to do about a fact separate from whatever the
// diagnostic's own cause names, not a restatement of what went wrong — the
// existing Summary and Code still say why the run actually failed (rule 11:
// that is the one obligation a report of this fact must not crowd out).
//
// Deliberately does not say "restore .rdk/old" or offer any way to do so:
// that tree was generated from the definitions as they stood before this
// failure, not whatever is in rdk/ now, and rule 1 (the managed tree is a
// pure function of the definitions) makes publishing it exactly the hazard
// the locking work exists to prevent, reached from the recovery side instead
// of the concurrency side. The only correct recovery is fixing the cause
// above and re-running, which republishes it under today's definitions and
// clears .rdk/old on its own.
const interruptedSwapHintSuffix = ". Separately: " + ManagedDir + "/ is currently absent — an earlier apply was interrupted after displacing it to " + repofs.ScratchDir + "/old but before publishing a replacement. That copy is untouched and safe; fix the cause above and re-run, which republishes it under the current definitions and clears " + repofs.ScratchDir + "/old automatically. Do not copy " + repofs.ScratchDir + "/old into " + ManagedDir + "/ by hand — it reflects the definitions as they stood before this failure, not what's in " + DefsDir + "/ now."

func interruptedSwapAttrs() []diag.Attr {
	// prev_tree_path alone is the detection signal for a JSONL consumer —
	// mirroring how apply-complete's own doc comment says a consumer detects
	// an under-lock apply by lock_id's presence rather than a dedicated code
	// (see withInterruptedSwapNotice's doc comment for why this stays a
	// suffix/attrs addition rather than a new diag code).
	return []diag.Attr{diag.Str("prev_tree_path", repofs.ScratchDir+"/old")}
}

// withInterruptedSwapNotice folds the interrupted-swap fact detected at the
// top of Run into whatever diagnostic its failure produced — the same shape
// cmd/apply.go's withLockErr uses for the under-lock and broke-lock notices:
// a fact discovered outside the failure that ultimately fires still has to
// ride on it, since the failure is the only thing the CLI prints, and Run has
// no access to cmd/apply.go's helper (this fact has to be settled before
// apply.Run returns, not after).
//
// No new diag code for this: the code the caller already picked
// (invalid-yaml, missing-field, publish-failed, whatever actually broke this
// run) is what tells the reader why the run failed, and replacing it here
// with one meaning "the previous tree wants reporting" would answer a
// different question than the one they are asking. A JSONL consumer that
// wants this fact specifically can match on prev_tree_path's presence, the
// same way apply-complete's lock_id already works.
func withInterruptedSwapNotice(err error) error {
	// Every diagnostic of a join gets the notice, not only the first.
	mapped, found := diag.MapDiagnostics(err, func(d diag.Error) diag.Error {
		d.Hint += interruptedSwapHintSuffix
		d.Attrs = append(append([]diag.Attr{}, d.Attrs...), interruptedSwapAttrs()...)
		return d
	})
	if !found {
		// Not every path through Run upgrades its error to *diag.Error: the
		// manifest write (FileSet.JSON) and a few of generate.Build's own
		// internal-consistency checks return a plain error instead. Mirrors
		// cmd/apply.go's withLockErr, which keeps the same fallback.
		return fmt.Errorf("%w%s", err, interruptedSwapHintSuffix)
	}
	return mapped
}

// LockedDiagnostic builds the apply-locked diagnostic from an error wrapping
// repofs.ErrLocked, naming the holder the way a blocked apply does. `rdk lock`
// failing to acquire because something already holds the repository is the
// identical condition — not a second, differently-worded message — so it
// calls this too rather than growing its own copy. Since the storage split
// (docs/superpowers/specs/2026-08-02-apply-lock-design.md), that call site
// covers a case it could not before: HoldLock now also fails this way when a
// transaction lock is in flight, so `rdk lock` never claims the repository
// held while an apply is genuinely running.
//
// The wording is keyed off info.Kind: a "held" lock is nothing applying at
// all, and calling it an apply would be false; an "apply" lock is
// transient — someone else's Materialize is mid-flight right now — so its
// summary says "is running", not "holds", to avoid the word "held" reading
// as if it were the same durable thing rdk lock leaves behind. Neither
// branch explains how to use --with-lock, even though a held lock's id is
// exactly what it needs — that instruction belongs only in rdk lock's own
// success output (cmd/lock.go), the one place only the holder sees it.
// Whoever is blocked here is very often not the holder, and warning them off
// the wrong door (held case only — an apply lock is never a door
// --with-lock could open) costs a clause; explaining the right one to a
// reader who may not be entitled to it would not be reversible once it ships.
func LockedDiagnostic(err error) (diag.Diagnostic, bool) {
	info, ok := repofs.LockInfoFromError(err)
	if !ok {
		return diag.Diagnostic{}, false
	}

	// The holder's details go in the summary, not the hint, so the hint stays
	// short and single-purpose regardless of how much there is to say about
	// the holder. The Message tail is only present for a kind "held" lock, so
	// it's appended rather than baked into a fixed format — leaving a
	// dangling colon for kind "apply" (no message) would be its own small
	// lie.
	//
	// info.Kind is now the file the lock was read from rather than the field
	// inside it (repofs.readLockFile), so this can no longer describe a held
	// lock as an apply because someone hand-edited a JSON field.
	var summary, hint string
	switch {
	case info.ID == "":
		// No id means no --break-lock: naming the lock is the whole
		// mechanism, and printing "use --break-lock=" would be printing a
		// command that cannot work — which is exactly what it used to do. The
		// path is the only handle left, so the recovery names that instead.
		// Reachable from a lock file truncated by a power loss or written by
		// a binary older than the complete-or-absent creation in repofs.
		summary = fmt.Sprintf("this repository is locked by %s, and the lock file carries no readable id", info.Path)
		hint = fmt.Sprintf("nothing can name that lock, so --break-lock cannot remove it: if no rdk is running, delete %s", info.Path)
	case info.Kind == "held":
		summary = fmt.Sprintf("this repository is locked (lock %s, pid %d on %s since %s)",
			info.ID, info.PID, info.Host, info.Since)
		hint = fmt.Sprintf("wait for it to be unlocked; if it is stranded use --break-lock=%s — do not use --with-lock unless this lock is yours",
			info.ID)
	default:
		summary = fmt.Sprintf("another rdk apply is running (lock %s, pid %d on %s since %s)",
			info.ID, info.PID, info.Host, info.Since)
		hint = fmt.Sprintf("wait for it; if it is stranded use --break-lock=%s", info.ID)
	}
	if info.Message != "" {
		summary += ": " + info.Message
	}

	// lock_kind and lock_path are always known: Kind comes from the file the
	// lock was read from, never from the record's own JSON (see
	// repofs.readLockFile), and Path is a property of where the read
	// happened — neither depends on the record parsing at all. The rest
	// (lock_id, host, pid, since) come from the record itself, so they are
	// only included when info.ID != "": in the no-id branch above nothing
	// was actually read successfully, and emitting them as zero values
	// (`"pid":0`, `"host":""`) would have rdk asserting facts it does not
	// have — worse, an empty lock_id invites exactly the broken
	// --break-lock= a JSONL consumer might build from it.
	attrs := []diag.Attr{diag.Str("lock_kind", info.Kind), diag.Str("lock_path", info.Path)}
	if info.ID != "" {
		attrs = append(attrs,
			diag.Str("lock_id", info.ID),
			diag.Str("host", info.Host),
			diag.Int("pid", info.PID),
			diag.Str("since", info.Since),
		)
	}

	return diag.Diagnostic{
		Code:    diag.CodeApplyLocked,
		Summary: summary,
		Hint:    hint,
		Attrs:   attrs,
	}, true
}

// LockTargetDiagnostic builds the lock-target diagnostic from an error
// wrapping repofs.ErrLockTarget — a lock path occupied by something other
// than a regular file. Three call sites (rdk apply's own Materialize, rdk
// lock, rdk unlock) already special-cased it correctly, each carrying its own
// copy of the same three-line Diagnostic; two more (rdk apply --with-lock and
// --break-lock, via UseLock and BreakLock) had no case for it at all and fell
// through to lock-mismatch, sending the reader hunting for an id to fix when
// the actual fix is a path to remove and there is no lock to name. One shared
// constructor for all five, reused the way LockedDiagnostic already is by rdk
// lock, so the fix is one definition rather than three copies that happened
// to agree and two call sites that silently didn't.
//
// False if err doesn't wrap ErrLockTarget, so a caller can chain it before
// its own fallback handling the same way it already chains a LockedDiagnostic
// check. Unlike LockedDiagnostic, this never bakes the holder's details into
// the summary — lockTargetError carries only a formatted message, no
// structured LockInfo, since nothing is actually holding the repository for
// there to be a holder to describe (see ErrLockTarget's doc comment) — so the
// caller is expected to wrap err as Cause (diag.Wrap, not diag.New) so the
// path lockTargetError names still reaches the reader.
func LockTargetDiagnostic(err error) (diag.Diagnostic, bool) {
	if !errors.Is(err, repofs.ErrLockTarget) {
		return diag.Diagnostic{}, false
	}
	return diag.Diagnostic{
		Code:    diag.CodeLockTarget,
		Summary: "cannot use rdk's lock files",
		Hint:    "remove the path named above, then re-run",
	}, true
}

// Diagnostic renders the loud one-line apply report (rule 6). The counts are
// repeated as attrs so a JSONL consumer does not have to read the sentence.
func (r Result) Diagnostic() diag.Diagnostic {
	return diag.Diagnostic{
		Code:    diag.CodeApplyComplete,
		Summary: fmt.Sprintf("rdk apply: wrote %d files to %s/", r.FilesWritten, ManagedDir),
		Attrs:   []diag.Attr{diag.Int("files", r.FilesWritten), diag.Str("dir", ManagedDir)},
	}
}

// goModGaps warns when go.mod lacks modules the generated code needs, or has too old a version. go.mod
// is the user's and go.sum needs the network, so apply cannot complete them
// (it is offline, and never edits go.mod); it says exactly what to run. The
// build program checks the same list and prints the same commands.
func goModGaps(store repofs.Store, defs []parse.Definition) ([]diag.Diagnostic, error) {
	unmet, err := gomod.Unmet(store, generate.GoRequires(defs))
	if err != nil {
		return nil, err
	}
	if len(unmet) == 0 {
		return nil, nil
	}
	get := "go get"
	var names []string
	for _, r := range unmet {
		get += " " + r.Path + "@" + r.Version
		names = append(names, r.Path)
	}
	return []diag.Diagnostic{{
		Code: diag.CodeGoModIncomplete,
		File: "go.mod",
		Summary: "go.mod lacks modules that the generated code needs, or has versions that are too old: " + strings.Join(names, ", ") +
			". `go run ./rdk-managed/build`, and so the pipeline, will refuse to build the Lambdas until you run the commands below",
		Hint: "run, in the repository root:\n  " + get + "\n  go mod tidy",
	}}, nil
}
