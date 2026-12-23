package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// internal/repofs exports typed error sentinels (ErrScratchTarget, ErrLocked,
// and so on) so a consumer can classify a failure with errors.Is and map it to
// a diag.Diagnostic instead of the generic fallback. Adding a sentinel in
// repofs and adding its branch in the consumer are two separate acts, and
// nothing before this test forced the second: on this branch alone,
// ErrLockTarget, ErrLockNotReleased, ErrScratchTarget, and ErrShuttingDown (in
// both internal/apply.Run and rdk lock) each shipped with correct control flow
// and a false message — a permissions error printed for a Ctrl-C, or exit 2
// ("an rdk bug. Report it") for a filesystem state the user could fix
// themselves.
//
// Whether a given sentinel can actually reach a given consumer is a judgement
// this test cannot make: ErrSeedTarget reaches internal/initialize.Run, not
// apply.Run, because Store.Seed's only caller is rdk init; ErrLockNotDurable
// reaches cmd/lock.go, not apply.Run, because only HoldLock and Unlock call
// syncHeldLockDir. sentinelHandlers below is that judgement, recorded once by
// reading the current call graph. What this test enforces is that the
// judgement exists and stays true — not that it is correct on day one.

// sentinelDecision is the declared decision for one repofs sentinel: either
// the files that must classify it with errors.Is, or a stated reason it can
// never reach a user-facing diagnostic. Exactly one of the two is set;
// TestEveryRepofsSentinelHasADeclaredDecision rejects an entry that sets both
// or neither.
type sentinelDecision struct {
	// Consumers names every file that must contain a call
	// errors.Is(err, repofs.<Sentinel>). Not merely a mention of the
	// sentinel's name — see fileCallsErrorsIsOn's doc comment for why a
	// literal errors.Is call is what this test looks for.
	Consumers []string
	// Exempt states why this sentinel is judged never to reach a user-facing
	// diagnostic. Left empty for every sentinel that does reach one.
	Exempt string
}

// sentinelHandlers is the one place that decides, for every sentinel
// internal/repofs exports today, which files are responsible for turning it
// into a diag.Diagnostic. Whoever adds a twelfth sentinel adds its entry here
// in the same change, or TestEveryRepofsSentinelHasADeclaredDecision fails the
// build — that failure, not a passing test, is this file's actual job.
var sentinelHandlers = map[string]sentinelDecision{
	"ErrScratchTarget": {
		// Reached two ways: apply.Run via Store.Materialize's own
		// ensureScratchDir call, and rdk lock via Store.HoldLock's identical
		// call (HoldLock's doc comment: "Shared by Materialize and HoldLock").
		// Both were broken independently before cmd/lock.go's lockHoldError
		// grew this branch: a `.rdk` regular file made rdk apply report exit 1
		// with a fix, and made rdk lock fall through to exit 2 ("an rdk bug")
		// for the identical, user-fixable state (see lockHoldError's own doc
		// comment, which still records the repro).
		Consumers: []string{"internal/apply/apply.go", "cmd/lock.go"},
	},
	"ErrSweep": {
		// Only Materialize's final RemoveAll, or checkStillLocked's
		// after-publish branch, produces it — and only apply.Run calls
		// Materialize for the managed tree. HoldLock never sweeps anything.
		Consumers: []string{"internal/apply/apply.go"},
	},
	"ErrManifestChanged": {
		// Produced by Materialize's under-the-lock manifest check, which only
		// apply.Run's plan (FileSet.ExpectManifest) asks for.
		Consumers: []string{"internal/apply/apply.go"},
	},
	"ErrOutsideEdited": {
		// Produced by Materialize's under-the-lock recheck of an outside file
		// apply.Run's plan (FileSet.ExpectOutside) reconciled.
		Consumers: []string{"internal/apply/apply.go"},
	},
	"ErrOutsideCollision": {
		// As ErrOutsideEdited, for a file that appeared after reconcile.
		Consumers: []string{"internal/apply/apply.go"},
	},
	"ErrPublishNotDurable": {
		// Produced by Materialize's directory flush after the publish rename;
		// HoldLock flushes its own directory and reports ErrLockNotDurable.
		Consumers: []string{"internal/apply/apply.go"},
	},
	"ErrPublish": {
		// Only Materialize's publish rename produces it. HoldLock never
		// renames the managed tree.
		Consumers: []string{"internal/apply/apply.go"},
	},
	"ErrSeedTarget": {
		// Two producers: Store.Seed, whose caller is internal/initialize.Run
		// (rdk init), and Materialize's seed step (seeds now live in the
		// FileSet and are created under the lock), whose caller is apply.Run.
		// HoldLock never seeds, so cmd/lock.go cannot see it.
		Consumers: []string{"internal/initialize/initialize.go", "internal/apply/apply.go"},
	},
	"ErrUnsafePath": {
		// checkPathComponents is called by Materialize (on managedDir's parent
		// and, through seedOne, on each seed's parent: both reach apply.Run)
		// and by Seed (rdk init via internal/initialize.Run). HoldLock never
		// calls it.
		Consumers: []string{"internal/apply/apply.go", "internal/initialize/initialize.go"},
	},
	"ErrLocked": {
		// Also reachable from HoldLock (acquireLock's EEXIST branch, when no
		// held lock is found — see HoldLock's doc comment on the
		// held-lock-takes-precedence substitution), but HoldLock's caller,
		// cmd/lock.go's lockHoldError, classifies that case by calling
		// apply.LockedDiagnostic, which recognises the error by type
		// (errors.As on the unexported *lockedError, via
		// repofs.LockInfoFromError) rather than by its own
		// errors.Is(err, repofs.ErrLocked) call. Requiring that literal call
		// in cmd/lock.go too would demand a second, redundant classification
		// of the same error shape LockedDiagnostic already exists to share
		// (rule 7) — so only apply.Run's own direct classification is
		// required here. Verified: grep -n "repofs.ErrLocked" cmd/lock.go
		// matches nothing.
		Consumers: []string{"internal/apply/apply.go"},
	},
	"ErrLockTarget": {
		// Every call site that can reach this — apply.Run, cmd/apply.go's
		// UseLock/BreakLock handling, cmd/lock.go's HoldLock/Unlock
		// handling — goes through the shared apply.LockTargetDiagnostic
		// constructor (its own doc comment names all five). That
		// constructor's errors.Is(err, repofs.ErrLockTarget) call is the one
		// classification every caller relies on; requiring each caller to
		// also spell it out directly would be requiring rule 7's shared code
		// to be duplicated, not requiring it to be used.
		Consumers: []string{"internal/apply/apply.go"},
	},
	"ErrLockLost": {
		// Only Materialize's checkStillLocked revalidation produces it, and
		// only apply.Run calls Materialize for the managed tree. HoldLock has
		// no equivalent revalidation (HoldLock's own doc comment states this
		// task's fix does not extend one to it).
		Consumers: []string{"internal/apply/apply.go"},
	},
	"ErrLockNotReleased": {
		// Both Materialize's deferred release (apply.Run) and HoldLock's
		// explicit-then-deferred releases (rdk lock, via cmd/lock.go's
		// lockHoldError) can produce it.
		Consumers: []string{"internal/apply/apply.go", "cmd/lock.go"},
	},
	"ErrLockNotDurable": {
		// Only syncHeldLockDir's two callers, HoldLock and Unlock, produce
		// it, and both call sites live in cmd/lock.go. Materialize never
		// calls syncHeldLockDir — its own doc comment states it is "Scoped to
		// the held lock only, never called for the transaction lock" — so
		// apply.Run can never observe this one.
		Consumers: []string{"cmd/lock.go"},
	},
	"ErrShuttingDown": {
		// acquireLock returns it bare from two call sites: Materialize's own
		// acquireLock(scratchApplyLock, ...) (apply.Run), and HoldLock's two
		// acquireLock calls, for scratchApplyLock and scratchLock alike (rdk
		// lock, via cmd/lock.go's lockHoldError).
		Consumers: []string{"internal/apply/apply.go", "cmd/lock.go"},
	},
}

// TestEveryRepofsSentinelHasADeclaredDecision discovers every exported Err*
// sentinel internal/repofs declares today and checks sentinelHandlers has an
// entry for it, that the entry is well formed, and that no entry survives for
// a sentinel that no longer exists. This is the arm that matters: a sentinel
// added to repofs with no matching entry here fails the build immediately,
// rather than compiling cleanly and leaving whoever hits it with a silently
// generic error message — the exact shape of the five bugs described above
// this file's var block.
func TestEveryRepofsSentinelHasADeclaredDecision(t *testing.T) {
	discovered := discoverRepofsSentinels(t)

	for name, pos := range discovered {
		decision, ok := sentinelHandlers[name]
		if !ok {
			t.Errorf("internal/repofs declares %s at %s with no entry in sentinelHandlers (sentinels_test.go). "+
				"Decide whether a real call path carries it to a diag.Diagnostic. If one exists, add "+
				`sentinelHandlers[%q] = sentinelDecision{Consumers: []string{...}} naming every file that `+
				"must errors.Is it. If none exists, add "+
				`sentinelHandlers[%q] = sentinelDecision{Exempt: "<why, citing the code path that makes it true>"}.`,
				name, pos, name, name)
			continue
		}
		switch {
		case len(decision.Consumers) > 0 && decision.Exempt != "":
			t.Errorf("sentinelHandlers[%q] (sentinels_test.go) sets both Consumers and Exempt; exactly one must be set", name)
		case len(decision.Consumers) == 0 && decision.Exempt == "":
			t.Errorf("sentinelHandlers[%q] (sentinels_test.go) sets neither Consumers nor Exempt; declare one", name)
		}
	}

	for name := range sentinelHandlers {
		if _, ok := discovered[name]; !ok {
			t.Errorf("sentinelHandlers[%q] (sentinels_test.go) names a sentinel internal/repofs no longer "+
				"declares; remove the entry so the table cannot describe a decision about code that isn't there", name)
		}
	}
}

// TestDeclaredConsumersActuallyHandleTheirSentinel checks that every file
// sentinelHandlers names for a sentinel really does contain a call
// errors.Is(err, repofs.<Sentinel>) — not a mention of the sentinel's name in
// a comment (go/ast excludes comments from the parsed tree entirely, so one
// can never satisfy this by accident) and not a call to some other function
// that classifies the error indirectly (see the ErrLocked and ErrLockTarget
// entries above, where that indirection is deliberate and the declared
// Consumers list is short on purpose — this test would be wrong to demand a
// second, redundant errors.Is there).
func TestDeclaredConsumersActuallyHandleTheirSentinel(t *testing.T) {
	fset := token.NewFileSet()
	files := map[string]*ast.File{}

	for name, decision := range sentinelHandlers {
		for _, path := range decision.Consumers {
			f, ok := files[path]
			if !ok {
				var err error
				f, err = parser.ParseFile(fset, path, nil, 0)
				if err != nil {
					t.Fatalf("parsing declared consumer %s for sentinel %s: %v", path, name, err)
				}
				files[path] = f
			}
			if !fileCallsErrorsIsOn(f, name) {
				t.Errorf("sentinelHandlers[%q] (sentinels_test.go) says %s must handle repofs.%s, but that file "+
					"has no errors.Is(err, repofs.%s) call. Either add a branch there mapping it to a "+
					"diag.Diagnostic (the neighbouring repofs.Err* branches in that file show the shape), or, "+
					"if %s can no longer observe %s, remove it from that sentinel's Consumers list.",
					name, path, name, name, path, name)
			}
		}
	}
}

// discoverRepofsSentinels parses every non-test .go file in internal/repofs
// and returns the source position of every exported package-level var whose
// name begins with "Err" — this codebase's own naming convention for a typed
// error sentinel (ErrScratchTarget, ErrLocked, and so on, all declared this
// way in store.go). Parsing rather than grepping means a name that only
// appears in a doc comment, or one that is commented out, can never be
// discovered: go/parser's AST does not carry comments as declarations at all.
func discoverRepofsSentinels(t *testing.T) map[string]string {
	t.Helper()
	const dir = "internal/repofs"
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("reading %s: %v", dir, err)
	}

	fset := token.NewFileSet()
	found := map[string]string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", path, err)
		}
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.VAR {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for _, name := range vs.Names {
					if name.IsExported() && strings.HasPrefix(name.Name, "Err") {
						found[name.Name] = fset.Position(name.Pos()).String()
					}
				}
			}
		}
	}
	return found
}

// fileCallsErrorsIsOn reports whether f contains a call of the shape
// errors.Is(<any>, repofs.<sentinel>) (in either argument position, so a
// caller that writes the sentinel first still counts). Matched by AST
// shape — a CallExpr whose function is a selector named "Is" on an identifier
// named "errors", with a two-element argument list where one argument is a
// selector ending in the sentinel's name — not by rendering source text and
// searching it, so a match can never be produced by a substring landing
// inside a comment or a string literal.
//
// Specifically errors.Is, not any reference to the identifier: every existing
// repofs.Err* branch in this codebase (internal/apply/apply.go,
// cmd/lock.go, internal/initialize/initialize.go) uses that call to classify
// the error, and it is the only shape that actually branches on what the
// error wraps. A bare mention of the sentinel — assigning it to a variable,
// passing it to a log call, or comparing with == (which breaks the moment the
// error is wrapped, exactly the failure errors.Is exists to avoid) — would
// satisfy a looser "any reference" check while still leaving the error
// unclassified: the false-message failure this test exists to catch.
func fileCallsErrorsIsOn(f *ast.File, sentinel string) bool {
	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		if found {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 2 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Is" {
			return true
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok || pkg.Name != "errors" {
			return true
		}
		for _, arg := range call.Args {
			if argSel, ok := arg.(*ast.SelectorExpr); ok && argSel.Sel.Name == sentinel {
				found = true
				return false
			}
		}
		return true
	})
	return found
}
