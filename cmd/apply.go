package cmd

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/gitremote"
	"github.com/jarrod-lowe/rdk/internal/pipeline"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/spf13/cobra"
)

func (a *app) applyCmd() *cobra.Command {
	// Local rather than an app field: --break-lock and --with-lock are
	// specific to this one command, unlike the persistent log/color flags
	// every command shares, so they don't belong on app.
	var breakLock string
	var withLock string
	var allowOlder, allowRenames bool
	// Captured from UseLock/BreakLock below so each notice can ride with
	// whatever apply.Run produces — a result on success, an error on failure
	// — rather than being announced separately before rdk knows either.
	var lockInfo repofs.LockInfo
	var underLock bool
	var brokenLock repofs.LockInfo
	var brokeLock bool
	cmd := &cobra.Command{
		Use:   "apply",
		Short: "Regenerate all rdk-managed files from the definitions in rdk/",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			// Changed, not != "": --break-lock= is a flag that was given with
			// no id, and treating that as "absent" ran a plain apply — while
			// the error it was answering printed "use --break-lock=<id>". A
			// lock whose id could not be read therefore had a recovery that
			// could not be typed. Empty is now its own, named mistake.
			gaveBreak := cmd.Flags().Changed("break-lock")
			gaveWith := cmd.Flags().Changed("with-lock")
			// --with-lock says "this lock is mine, run under it"; --break-lock
			// says "this lock is stale, destroy it". Together they contradict
			// each other, so this has to fail before either flag does anything
			// rather than let one silently win.
			if gaveBreak && gaveWith {
				return diag.New(diag.Diagnostic{
					Code:    diag.CodeInvalidFlag,
					Summary: "rdk apply: --with-lock and --break-lock are mutually exclusive",
					Hint:    "pick one: --with-lock to run under a lock you hold, or --break-lock to remove one that's stranded",
				})
			}
			if gaveBreak && breakLock == "" {
				return diag.New(diag.Diagnostic{
					Code:    diag.CodeInvalidFlag,
					Summary: "rdk apply: --break-lock needs the id of the lock to remove",
					// There are two lock files (.rdk/lock, the held lock; and
					// .rdk/apply.lock, the transaction lock), and an unreadable
					// id can happen to either — LockedDiagnostic's info.ID == ""
					// branch (internal/apply/apply.go) reports whichever one it
					// actually read, in both its summary text and its lock_path
					// attr. Naming a path here would be a guess right half the
					// time; naming both would read as "delete whichever exists",
					// which could tell someone to remove a live transaction lock
					// out from under a running apply. Deferring to the
					// diagnostic that already did the read is the only way to
					// be right in both cases.
					Hint: "the blocked-apply error prints the id; if it prints none, it names the lock file's path instead (its summary, or the lock_path attr) — remove exactly that path, and only if no rdk is running",
				})
			}
			if gaveWith && withLock == "" {
				return diag.New(diag.Diagnostic{
					Code:    diag.CodeInvalidFlag,
					Summary: "rdk apply: --with-lock needs the id of the lock to run under",
					Hint:    `rdk lock -m "..." prints the id it takes`,
				})
			}
			wd, err := os.Getwd()
			if err != nil {
				return err
			}
			store, err := repofs.New(wd)
			if err != nil {
				return err
			}
			// Gives the signal handler installed in execute a route to this
			// store, so Ctrl-C during Materialize below releases the lock
			// instead of stranding it. Harmless when running under an adopted
			// lock too: ReleaseLock is a no-op unless this process itself
			// acquired an apply lock, which UseLock below deliberately never
			// does.
			a.setStore(store)
			if gaveWith {
				info, err := store.UseLock(withLock)
				if err != nil {
					if d, ok := apply.LockTargetDiagnostic(err); ok {
						return diag.Wrap(err, d)
					}
					// UseLock's own refusals (no lock at all — yours was broken
					// out from under you — or an id that doesn't match) are the
					// user's mistake, not rdk's: exit 1, not 2. This is
					// lock-mismatch, the same code --break-lock and rdk unlock
					// use for "you named a lock and the repository disagreed":
					// nothing is necessarily holding the repository, the id you
					// gave just doesn't check out. Wrap, not New, so the cause
					// above — which already distinguishes the two cases —
					// reaches the user rather than being summarised (or
					// guessed at) a second time.
					return diag.Wrap(err, diag.Diagnostic{
						Code:    diag.CodeLockMismatch,
						Summary: fmt.Sprintf("cannot run under lock %s", withLock),
						Hint:    "read the cause above: if your lock was broken out from under you, it's gone; if the id is wrong, it does not match the lock actually held",
					})
				}
				// This is the safety property, not decoration: rdk cannot tell
				// the legitimate holder from someone who copied the id out of a
				// blocked apply's error, since the token is identical either
				// way. Prevention is impossible, so every run under a lock
				// names whose it is and what they said they were doing — but
				// that notice now rides with whatever apply.Run produces below
				// (a result on success, an error on failure) instead of firing
				// here as its own warning, so it cannot be silenced by
				// --log-level independently of the outcome it qualifies.
				lockInfo = info
				underLock = true
			}
			if gaveBreak {
				info, err := store.BreakLock(breakLock)
				if err != nil {
					if d, ok := apply.LockTargetDiagnostic(err); ok {
						return diag.Wrap(err, d)
					}
					// BreakLock's own error (no lock, or an id that doesn't
					// match) is the user's mistake, not rdk's — it must exit 1,
					// not 2. This is lock-mismatch, not apply-locked: nothing is
					// necessarily holding the repository, you named a lock and
					// the repository disagreed about it. "re-run rdk apply to
					// see the current lock" used to be the hint here, but that
					// describes a diagnostic step that will not happen when no
					// lock exists at all — the next apply just succeeds. The
					// cause above already says which of the two it was.
					return diag.Wrap(err, diag.Diagnostic{
						Code:    diag.CodeLockMismatch,
						Summary: fmt.Sprintf("cannot break lock %s", breakLock),
						Hint:    "read the cause above: if nothing is locked, drop --break-lock and re-run; if the id is wrong, it does not match the lock actually held",
					})
				}
				// Taking someone else's lock is surprising state and rule 6
				// says surprising state announces itself — but destroying it is
				// also destructive, and the apply that follows is the thing
				// that acts on it, so the announcement rides with whatever
				// apply.Run produces (below) instead of firing here as its own
				// warning that --log-level could silence independently of the
				// outcome it explains.
				brokenLock = info
				brokeLock = true
			}
			res, err := apply.RunWith(store, apply.Options{
				Version:      a.rdkVersion(),
				AllowOlder:   allowOlder,
				AllowRenames: allowRenames,
				Origin:       func() (string, bool) { return gitremote.OriginURL(wd) },
			})
			if err != nil {
				if brokeLock {
					// The lock is already gone by the time apply.Run can fail —
					// breaking it was a prerequisite step, not part of Run — so
					// that fact does not get to vanish just because what
					// followed then failed. It rides on the error the same way
					// it would have ridden on the result.
					err = withBrokeLockErr(err, brokenLock)
				}
				if underLock {
					// Adoption succeeding and the apply then failing is exactly
					// the case that loses this notice if it only rides on a
					// successful result: the run did proceed under someone's
					// lock, whether or not what it then tried to do worked. (A
					// blocked-apply error never reaches here at all — this run
					// already got past that by naming a lock UseLock accepted.)
					err = withUnderLockErr(err, lockInfo)
				}
				return err
			}
			// Warnings print before the summary so the summary lands last, and
			// on stderr so stdout stays the answer a script reads.
			for _, w := range res.Warnings {
				a.log.Warn(w)
			}
			for _, w := range ignoredByGit(wd) {
				a.log.Warn(w)
			}
			if res.VersionChanged != nil {
				a.log.Result(*res.VersionChanged)
			}
			// Outside files are reported on every apply (DD-14: loud).
			for _, o := range res.Outside {
				a.log.Result(o)
			}
			for _, c := range res.Created {
				a.log.Result(c)
			}
			d := res.Diagnostic()
			if brokeLock {
				d = withBrokeLockNotice(d, brokenLock)
			}
			if underLock {
				d = withUnderLockNotice(d, lockInfo)
			}
			a.log.Result(d)
			return nil
		},
	}
	cmd.Flags().StringVar(&breakLock, "break-lock", "", "remove a stranded lock with this id before applying")
	cmd.Flags().StringVar(&withLock, "with-lock", "", "run this apply under an existing held lock with this id, without acquiring or releasing it")
	cmd.Flags().BoolVar(&allowOlder, "allow-older", false, "replace files that a newer rdk made")
	cmd.Flags().BoolVar(&allowRenames, "allow-renames", false, "change the project's name, or an environment's account, region or state prefix, and leave behind what is deployed")
	return cmd
}

// ignoredByGit warns of what rdk wrote that a .gitignore hides from git, so that it would
// be missing from the commit. rdk-managed/ has a .gitignore of its own that prevents this
// inside it, but not when the whole directory is ignored. It says nothing without git, or
// outside a repository.
func ignoredByGit(root string) []diag.Diagnostic {
	var ds []diag.Diagnostic
	for _, args := range [][]string{
		// git takes changes to committed files, but in this directory it would miss new ones.
		// Without --no-index it says nothing of a directory with committed files.
		{"--no-index", apply.ManagedDir + "/"},
		{"--no-index", schema.FetchedDir + "/"},
		{pipeline.WorkflowPath},
	} {
		path := args[len(args)-1]
		if _, err := os.Stat(filepath.Join(root, path)); err != nil {
			continue
		}
		cmd := exec.Command("git", append([]string{"check-ignore", "--quiet"}, args...)...) // it succeeds if git ignores the path
		cmd.Dir = root
		if cmd.Run() == nil {
			ds = append(ds, diag.Diagnostic{
				Code:    diag.CodeIgnoredByGit,
				Summary: "git ignores " + path + ", so generated files will be missing from your commit and the pipeline will fail",
				Hint:    "change the line that `git check-ignore -v " + strings.Join(args, " ") + "` shows",
			})
		}
	}
	return ds
}

// withUnderLockNotice folds the under-lock announcement into the apply result
// rather than emitting it as a separate warning: a warning can be silenced by
// --log-level independently of the result it qualifies, which is exactly the
// gap that let an apply run under someone else's lock with no output at all.
// Riding with the result means the notice is exactly as visible as the
// success it describes. Named "under" (rather than left as the only lock
// notice) once withBrokeLockNotice below needed to be told apart from it —
// the two report different facts and must not collide in JSONL.
func withUnderLockNotice(d diag.Diagnostic, info repofs.LockInfo) diag.Diagnostic {
	d.Summary += underLockSuffix(info)
	d.Attrs = append(d.Attrs, underLockAttrs(info)...)
	return d
}

// withUnderLockErr is withUnderLockNotice's counterpart for the path where
// apply.Run fails after this run adopted someone else's lock: adoption
// succeeding and the apply then failing is exactly the case a result-only
// notice cannot cover, since a failure produces no result to ride on — only
// the *diag.Error rendered by Fail, which (like withBrokeLockErr's) is
// always Error level and therefore never filtered by --log-level.
func withUnderLockErr(err error, info repofs.LockInfo) error {
	return withLockErr(err, underLockSuffix(info), underLockAttrs(info))
}

// underLockSuffix and underLockAttrs are shared by the result and error
// paths above so the two can never say the under-lock fact in different
// words depending on whether apply.Run happened to succeed.
func underLockSuffix(info repofs.LockInfo) string {
	s := fmt.Sprintf(" (under lock %s, held by pid %d", info.ID, info.PID)
	if info.Message != "" {
		s += ": " + info.Message
	}
	return s + ")"
}

// underLockAttrs' keys are prefixed under_* for the reason brokeLockAttrs's
// are broke_*: a failure this is folded into may already describe another
// lock under the plain lock_* keys. An --with-lock apply blocked by a running apply's
// transaction lock is the case: the apply-locked diagnostic names the
// blocker, this names the held lock, and with shared keys a last-value-wins
// JSONL consumer read the held lock as the blocker.
func underLockAttrs(info repofs.LockInfo) []diag.Attr {
	return []diag.Attr{
		diag.Str("under_lock_id", info.ID),
		diag.Str("under_lock_kind", info.Kind),
		diag.Str("under_host", info.Host),
		diag.Int("under_pid", info.PID),
		diag.Str("under_since", info.Since),
		diag.Str("under_message", info.Message),
	}
}

// withBrokeLockNotice is a sibling of withUnderLockNotice, not a shared
// branchy helper: the two notices carry different fields (broke names the
// host and since; under does not) and would need a mode flag to merge, which
// is worse than two small functions that each read as one fact.
//
// It carries the same information the removed CodeLockBroken warning did
// (host and since — a stale lock's provenance, useful for judging whether
// breaking it was reasonable), prefixed broke_* on the JSONL attrs so a
// consumer can tell "this apply broke a lock" apart from "this apply ran
// under one" on the same apply-complete record; the two are different facts
// even though at most one can be true of any single run (--with-lock and
// --break-lock are mutually exclusive).
func withBrokeLockNotice(d diag.Diagnostic, info repofs.LockInfo) diag.Diagnostic {
	d.Summary += brokeLockSuffix(info)
	d.Attrs = append(d.Attrs, brokeLockAttrs(info)...)
	return d
}

// withBrokeLockErr is withBrokeLockNotice's counterpart for the path where
// apply.Run fails after the lock was already broken: breaking happens before
// Run and is not undone by Run's failure, so the fact does not get to vanish
// just because what followed then failed.
func withBrokeLockErr(err error, info repofs.LockInfo) error {
	return withLockErr(err, brokeLockSuffix(info), brokeLockAttrs(info))
}

// withLockErr upgrades err's diagnostic with a lock notice's precomputed
// suffix and attrs, or wraps err in plain text if it isn't a *diag.Error at
// all. Shared by withBrokeLockErr and withUnderLockErr: once written out
// twice, the two were identical apart from which suffix/attrs a call
// computed — not a difference in behaviour, so passing those in as data
// avoids the alternative of a mode flag whose only job would be selecting
// between two copies of the same plumbing.
func withLockErr(err error, suffix string, attrs []diag.Attr) error {
	// Every diagnostic of a join gets the notice, not only the first.
	mapped, found := diag.MapDiagnostics(err, func(d diag.Error) diag.Error {
		d.Summary += suffix
		d.Attrs = append(append([]diag.Attr{}, d.Attrs...), attrs...)
		return d
	})
	if !found {
		// apply.Run is documented to return diagnostics, not bare errors, so
		// this is a defensive fallback, not the expected path — mirroring how
		// Fail itself treats an error it cannot upgrade: render it rather than
		// dropping the one fact this function exists to preserve.
		return fmt.Errorf("%w%s", err, suffix)
	}
	return mapped
}

// brokeLockSuffix and brokeLockAttrs are shared by the result and error
// paths above so the two can never say the broke-lock fact in different
// words depending on whether apply.Run happened to succeed.
func brokeLockSuffix(info repofs.LockInfo) string {
	s := fmt.Sprintf(" (broke lock %s, held by pid %d on %s since %s", info.ID, info.PID, info.Host, info.Since)
	if info.Message != "" {
		s += ": " + info.Message
	}
	return s + ")"
}

func brokeLockAttrs(info repofs.LockInfo) []diag.Attr {
	return []diag.Attr{
		diag.Str("broke_lock_id", info.ID),
		diag.Str("broke_lock_kind", info.Kind),
		diag.Str("broke_host", info.Host),
		diag.Int("broke_pid", info.PID),
		diag.Str("broke_since", info.Since),
		diag.Str("broke_message", info.Message),
	}
}
