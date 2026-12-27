# One apply at a time, per repository

**Status:** implemented. Landed in eight steps — see "Sequencing" — the third
of which split one lock file into two (see "Two kinds, two files" and
"Migration"), the fourth of which closed a P1 in the split's own
`--with-lock` path (step 6 of "Where the lock sits in the sequence"), the
fifth of which hardened the mechanism against a full audit of it against its
own goals, the sixth of which closed the mirror of a race the fifth step's
own `HoldLock` fix left open (step 5 of "Where the lock sits in the
sequence") — see "Stated limits" for what that closed and what it left
open — the seventh of which closed four more review-driven gaps, including a
signal/acquisition race this document used to state as permanently open —
and the eighth of which found that the seventh's own fix reached only half
of that race: it closed the window on the transaction lock's own
acquisition, but not on `HoldLock`'s second acquisition, the one that
actually publishes the held lock, which a signal landing between the two
could still slip past entirely (see "Stated limits" for exactly what the
eighth step closes and what a signal handler that calls `os.Exit` leaves
permanently outside any code's reach).

## Problem

`Materialize` uses fixed scratch names, `.rdk/new` and `.rdk/old`, and nothing
serialises two runs. Two `rdk apply` processes in one checkout interleave:

- A clears `.rdk/new` and starts staging.
- B clears `.rdk/new` mid-write, destroying A's partial staging, and stages its
  own files into the same directory.
- Whichever publishes first renames a **mixture** into place — some of A's
  files, some of B's — and can exit 0.

The result is a managed tree that no single run generated. That breaks rule 13
outright (the state after apply is defined by generation alone) and it is
silent, which rule 6 refuses.

A second, related need: a developer or agent working on the tree wants to stop
anything else applying while they work. That is the same exclusion, held for
longer and released deliberately, so it is the same mechanism (rule 7).

## Goals

- Two concurrent applies in one checkout cannot produce a tree that no run
  generated.
- A human or agent can hold the repository against applies, saying why.
- Every way past a lock requires having *observed* that specific lock.
- No reliance on filesystem lock propagation, which varies by mount option.
- Nothing is left behind under any ordinary exit, including Ctrl-C.

## Non-goals

- Serialising two checkouts of the same repository on different storage. Nothing
  could, and it is not the reported failure.
- Making the loser wait. Failing fast is louder, and an apply that appears to
  hang is its own support burden. A waiting mode stays available later.
- Any check on whether the working tree is dirty. See "No tree-state policy".

## Design

### Why not `flock`

`flock` was the obvious choice, because the kernel releases it when the process
dies. It was rejected because it degrades **silently** on shared storage:

- On Linux, `flock` over NFS is emulated as a whole-file POSIX lock and does
  reach the server — unless the mount uses `local_lock=flock` or
  `local_lock=all`, in which case it is purely local and two hosts exclude
  nothing. No error.
- NFSv3 needs `lockd`/`statd` running at all.
- macOS's NFS client behaves differently again, and this project is developed on
  darwin.
- Release stops being immediate: a killed process's lock persists until the
  NFSv4 lease expires.

A lock that silently does not lock is worse than no lock, because it
manufactures confidence.

`O_CREAT|O_EXCL` is atomic on NFSv3 and later and depends on no mount option or
lock daemon. It is the classic NFS-safe lock for exactly this reason.

Unique per-run scratch names were also considered — they remove the mixture
without any lock, since each run stages in its own directory. Rejected because a
hard kill then leaves arbitrarily-named directories behind, and sweeping them
safely needs a staleness heuristic. One known path left behind is recoverable; a
growing pile of unknown ones is not.

### The lock files

Two files, same JSON shape, created exclusively:

```json
{
  "id": "9f3a1c4e7b2d8a05",
  "kind": "apply",
  "host": "builder-3",
  "pid": 4127,
  "since": "2026-08-02T10:04:11Z",
  "message": "agent refactoring the s3-bucket module"
}
```

`message` is set only for `kind: held`. `kind` itself is written by whichever
call created the file and is never consulted to decide what a file *is* —
which file it's in decides that now (see "Two kinds, two files" below). It
survives in the JSON anyway: a human or agent reading either file's raw
content sees a self-describing record without knowing the filename
convention, and it is already the shape JSONL attrs (`lock_kind`) are keyed
on.

**This must not go through `FileSet.JSON`**, whose comment claims it is the
single owner of rdk's JSON output format (DD-1). It is — for *generated output*,
where determinism is load-bearing. The lock is coordination state: gitignored,
never read by generation, never part of the tree. Plain `encoding/json`.

The same distinction answers an objection this would otherwise attract: rule 1
bans clocks and randomness. It bans them **in generation**. A timestamp and a
random id in a gitignored coordination file never touch the pure function.

The contents are **displayed, never acted on**. rdk must not decide a lock is
stale because a pid looks dead — on shared storage the pid is not even
meaningful. Any staleness heuristic is the cleverness rule 12 refuses; the human
decides, and the id is how they say which lock they decided about.

### Two kinds, two files

| Kind | File | Taken by | Released by |
|---|---|---|---|
| `apply` | `.rdk/apply.lock` | `rdk apply`, for the duration of `Materialize` | defer, and the signal handler |
| `held` | `.rdk/lock` | `rdk lock -m "…"`, which exits leaving it | `rdk unlock <id>`, or `--break-lock` |

They started as one file, and that was a bug. `--with-lock` asserts "I hold
the repository" and is meant to leave the held lock untouched while still
letting Materialize run — but with one file, "leave the held lock untouched"
and "don't take a transaction lock" were the same instruction, because
acquiring anything would have collided with the very lock `--with-lock` was
adopting. So Materialize, running under `--with-lock`, skipped lock
acquisition entirely. Two `rdk apply --with-lock=<same id>` runs then both
observed "I hold this" and both proceeded straight to staging, unserialised —
the original two-runs-collide corruption, reached through the flag meant to
be safe from it. Splitting the storage lets `--with-lock` keep its promise
(the held lock survives, untouched) while still contending for the
transaction lock like every other apply, including another `--with-lock` run
under the same id: one wins, the other is told another apply is running.

ids are unique across both files — `acquireLock` draws its 8 random bytes the
same way regardless of which file it's writing — so `--break-lock=<id>` and
`rdk unlock <id>`'s diagnosis (below) can treat "which file" as an
implementation detail the id resolves on its own, never something the caller
has to know or say.

The consequence to get right, unchanged by the split: **the signal handler
must release only an `apply` lock this process took.** `rdk lock`'s entire
purpose is to leave one behind, so "release on Ctrl-C" must not mean "remove
whatever is there" — an agent's lock evaporating because someone pressed
Ctrl-C in another terminal would be a silent failure of the whole feature.
Before the split this was a check (`ReleaseLock` looked at `kind` before
touching the file); after it, `ReleaseLock` is hardcoded to
`.rdk/apply.lock` and a held lock is never written under that name, so
nothing automatic can reach one — the exclusion is structural, not a rule
every future caller has to remember. The same reasoning drops the equivalent
checks in `UseLock` (a running apply's lock can't appear in `.rdk/lock` to
adopt by accident) and, for the routine case, `Unlock` (anything found in
`.rdk/lock` already is a held lock). `Unlock` still reads `.rdk/apply.lock`,
though — not to act on it, but to diagnose: naming a running apply's id gets
the "use --break-lock" message instead of a bare "no lock is held". Read both
to explain; write to one.

### Every way past a lock names the lock

The user-visible surface is exactly the pre-split one; only the storage
underneath it changed:

```text
rdk apply                        .rdk/lock must be absent; takes .rdk/apply.lock, releases on exit, defer and signal
rdk apply --with-lock=<id>       .rdk/lock must match <id> now and again once .rdk/apply.lock is held, left untouched; takes .rdk/apply.lock, releases on exit
rdk apply --break-lock=<id>      removes a stranded lock (either file, by id), warns whose it was, then applies
rdk lock -m "…"                  .rdk/apply.lock must be absent; takes .rdk/lock, prints the id, exits leaving it
rdk unlock <id>                  releases a held lock (.rdk/lock only) — the routine end of your own
```

The id is **required**, not optional, on both flags. The safety property is
compare-and-swap, and it is stronger than "do not break the wrong lock": between
reading an error and typing the recovery, the stranded lock may have been
released and a *live* apply started. A blind `--break-lock` would kill that live
one and reinstate the corruption the lock exists to prevent. Requiring the id
means you cannot get past a lock you never observed.

`--with-lock` and `--break-lock` together are an error; they are contradictory.

`--with-lock` semantics:

- id matches → apply proceeds and **does not release the held lock
  afterwards** (it still takes and releases its own transaction lock, same as
  any other apply). The held lock has to survive; that is the point.
- id does not match → error. Someone else's lock, or yours was broken and
  replaced.
- no lock at all → **also an error**. You asserted you hold a lock and you do
  not, which means it was broken out from under you. Proceeding would hide that.

The match is checked twice, not once: `UseLock` checks it up front (that's
where the messages above are worded from the CLI's point of view), and
`Materialize` checks it again after acquiring `.rdk/apply.lock` — see "Where
the lock sits in the sequence" below. `UseLock` runs before any transaction
lock exists, so its check alone leaves a window between that read and step
4's acquisition of `.rdk/apply.lock` — narrow (a read followed by an
exclusive create), not zero, the same shape as every other read-then-act gap
this design accepts rather than closes (see "Stated limits"): wide enough for
the held lock to be released, or replaced by a different one, before this run
ever contends for `.rdk/apply.lock`. The second check is what makes "id
matches" a fact this run can act on rather than a fact it merely observed
once.

Everyone without the id stays blocked, which is what the holder wanted — and
two runs both holding the id are no longer everyone: they contend for the
transaction lock exactly like two ordinary applies would.

`rdk lock` twice is an error, which falls out of exclusive creation for free: the
second gets the same "already locked" error, showing the first's message.
`rdk lock` while an apply is genuinely running is also an error, for a
different reason: without the check, it would return success while claiming
the repository is held, which is false — a Materialize is mid-flight, not
waiting on `rdk unlock`. The two are told apart in the message: "another rdk
apply is running" (transient — wait) versus "this repository is locked"
(held — wait, or `--with-lock` if it's yours).

### Visibility, not prevention, is the guarantee against misuse

The blocked-apply error **hands over the key**: it must print the id so
`--break-lock` is usable, and that same id is what `--with-lock` needs. An agent
that reads "another apply is running, lock 9f3a…" has everything required to
bypass.

rdk fundamentally cannot tell a legitimate holder from a hijacker — the id is
the same token either way. So the guarantee is visibility.

**The blocked-apply error warns off the wrong door.** The hint stays one line,
because the text handler indents only a hint's first line, so the holder's
details go in the summary:

```text
error: another rdk apply is running (lock 9f3a1c4e7b2d8a05, pid 4127 on builder-3 since 2026-08-02T10:04:11Z)
  wait for it; if it is stranded use --break-lock=9f3a1c4e7b2d8a05
```

**Running under a lock announces itself**, which is what wording alone cannot
achieve. Without it the two bypasses are backwards in loudness: `--break-lock`
warns, while `--with-lock` would proceed in silence — the more dangerous misuse
being the quieter one.

```text
warning: running under lock 9f3a1c4e7b2d8a05, held by pid 4127 on builder-3: agent refactoring the s3-bucket module
rdk apply: wrote 6 files to rdk-managed/
```

A hijacker now leaves a trace naming whose lock it was and what they said they
were doing, and the legitimate holder sees their own message echoed back, which
confirms it is theirs.

rdk deliberately does **not** warn when the lock's host differs from the current
one. A legitimate holder may well apply from another host, so that is a
judgement rdk should not make. Printing the facts and letting the reader see a
mismatch is better than rdk guessing — and it keeps the no-heuristics line
intact.

In JSONL every field is separate, so an agent matching on `code: apply-locked`
never parses prose. That is the case that matters most, since the misuse being
guarded against is an agent's.

### No tree-state policy

`rdk lock` does not check whether the working tree is dirty, because **apply
does not either**. `git` appears only in `internal/initialize`; apply never
shells out to it and reads no prior state, overwriting the managed dir wholesale
by rule 13, which DD-14 exempts explicitly.

Gating a coordination primitive on tree cleanliness would give it a policy apply
itself lacks (rule 7). Edit detection belongs where DD-14 already designs it —
the per-file manifest hash check for outside files — when that lands.

### Where the lock sits in the sequence

```text
1. reject outside entries
2. check and create .rdk/, write .rdk/.gitignore   ← must precede the lock; the dir must exist
3. check .rdk/lock is absent (skipped if this run adopted it via UseLock)
4. ACQUIRE .rdk/apply.lock                         ← defer release
5. on the non-adopted path only: re-check .rdk/lock is still absent
6. on the --with-lock path only: re-check .rdk/lock still carries the adopted id
7. Stat the managed dir (drives two later decisions)
8. clear new (and old, when the managed dir exists)
9. stage into .rdk/new
10. re-check this run still holds .rdk/apply.lock  ← last point before anything visible
11. check the managed dir's parent components
11a. create the seeds, in sorted path order (each checks its own parents)
11b. re-check this run still holds .rdk/apply.lock  ← again, so the renames stay guarded
12. displace by rename, publish by rename
13. re-check this run still holds .rdk/apply.lock
14. sweep .rdk/old
15. RELEASE .rdk/apply.lock, and report a release that fails
```

Steps 10 and 13 exist because `--break-lock` does not ask whether the lock it
removes is live, and the blocked-apply error tells the reader to use it when
they judge the lock stranded — a judgement rdk declines to make for them, and
which they make with less information than rdk has. Nothing here makes
breaking a live lock safe. What these two re-reads do is stop the victim from
completing a tree that would otherwise be interleaved with the breaker's:
everything before step 10 lives in `.rdk` and is discarded by the next run
regardless, so a run that has lost its claim by step 10 aborts with nothing
published (`ErrLockLost`). Step 13 guards the sweep for the mirror reason:
`.rdk/old` may be the only remaining copy of a tree if another run has since
failed to publish — and by step 13 this run's own tree is already published,
so the abort there says so instead of claiming nothing was written. Neither
check closes the window *between* them: a break landing after step 10 and
before step 13 still lets the displacing and publishing renames run
unguarded — see "Stated limits" for that window stated rather than hidden.

Step 11a creates the seeds: user-owned files, such as a Lambda's handler
package, that rdk writes once and never touches again (`FileSet.Seed`; see the
Lambda design's "Seeding happens under the transaction lock"). A seed is a
write to the user's tree, and `rdk lock` promises that nothing writes while the
repository is held, so it cannot happen before step 10: a run that has lost its
claim must not create one. It sits before step 12 for the opposite reason: a
seed that fails (a directory in its way, a symlinked parent, a full disk)
aborts with the managed directory exactly as it was, whereas the same failure
after the displacing rename would leave a half-published tree to explain.
Seeds already created stay, because they are the user's files from the moment
they exist, and a re-run skips them.

Step 11b exists because step 11a sits between step 10 and the renames. A
`--break-lock` landing while seeds are being written would otherwise let every
remaining seed through and then let both renames run unguarded for as long as
the whole seed step took, widening the window "Stated limits" describes from
one displace-and-publish rename pair to however many seed writes there are.
The second re-check keeps that window exactly as "Stated limits" describes it.
What a break during step 11a can still do is let the remaining seeds be
created, which is harmless: they are user files that create-once never
overwrites, so no later run is affected. (Step 11b only runs when the set has
seeds; without any it would repeat step 10's read for nothing.) The 11a and 11b
labels, rather than renumbering, keep the many references in this document to
later step numbers meaning what they say.

Step 2 sits outside the lock and is safe there: `MkdirAll` is idempotent and
the symlink check is a read. Writing `.gitignore` is part of step 2 and also
sits outside the lock. It was briefly moved inside, on the reasoning that its
remove-then-create shape would otherwise let two concurrent runs collide on
`O_EXCL`; that shape is gone — it writes a temp name and renames it into
place, so concurrent runs cannot collide and the loser cannot observe a
half-written file. The write has to happen wherever the scratch directory is
created, which includes `rdk lock` in a repository that has never been
applied, so it belongs to `ensureScratchDir` rather than to the locked span.

Step 5 exists for the mirror reason on the *non-adopted* path — the ordinary
case, no `--with-lock` involved. Step 3's read, when it runs, executes before
this call holds `.rdk/apply.lock`, so a concurrent `HoldLock` has the whole
gap between that read and step 4's acquisition to run its entire
acquire-create-release cycle to completion and return success: acquire
`.rdk/apply.lock`, create `.rdk/lock`, release, done. Without step 5, this
call would then acquire the now-free `.rdk/apply.lock` none the wiser and go
on to stage and publish — `rdk lock` having told its caller the repository is
held, and an apply having run and published after that promise, the same lie
goal 2 exists to prevent, reached from the opposite direction to the one
step 6 below guards against. Step 5 re-reads `.rdk/lock` immediately after
step 4 and refuses with `ErrLocked` if one is there.

This closes that race rather than only narrowing it, for exactly the
interleaving just described — not for every way `.rdk/lock` could change
underneath this run. `HoldLock` only ever creates `.rdk/lock` while it itself
holds `.rdk/apply.lock`, for the whole span of that create (the same guarantee
step 6's own paragraphs below establish and rely on), and step 4's acquisition
gives at most one caller — of any number of concurrent callers, in this
process or another, since the exclusion is the exclusive-create's, not
anything in-process — possession of `.rdk/apply.lock` at a time. So once step
4 has this run holding `.rdk/apply.lock`, nothing anywhere can begin creating
`.rdk/lock` before this run releases it, which does not happen until
`Materialize` itself returns: a read at step 5 that finds `.rdk/lock` absent
is therefore a fact that stays true through publish, the same reasoning step
6 relies on one lock later and step 7 relies on for a different fact. What
step 5 does not cover, because it is a different failure entirely: a
`--break-lock` against *this run's own* `.rdk/apply.lock`, landing after step
5, followed by a fresh `HoldLock` or `Materialize` racing in behind it, is the
already-open window steps 10 and 13 exist to catch (see below and "Stated
limits"), not something step 5 has any way to see — it runs once, right after
step 4, and never again.

Step 6 exists because step 3 alone is not enough on the `--with-lock` path.
`UseLock` (step 3's check, when it runs at all) executes in `cmd`, before
`Materialize` is even called — there is no transaction lock yet at that
point, so nothing stops `.rdk/lock` from being released or replaced between
that read and step 4 acquiring `.rdk/apply.lock`. A stale adopter that
skipped straight to staging on the strength of `UseLock`'s answer could
publish while a *different* held lock's owner believed applies were
excluded — the same shape of corruption the rest of this design exists to
prevent, just reached through `--with-lock` instead of two ordinary applies.

Step 6 narrows it, and since `HoldLock` began acquiring `.rdk/apply.lock`
before creating `.rdk/lock` it also closes the gap this paragraph used to
claim the file layout alone had already closed: two mutually-checking
creates — `HoldLock` checking `.rdk/apply.lock` is absent, `Materialize`
checking `.rdk/lock` is absent — can no longer interleave, because `HoldLock`
now performs its own create under the very lock `Materialize` checks for.
A re-read taken right here, once that guarantee exists, is a fact that stays
true for the rest of the run — the same reasoning as step 7 below, just one
lock earlier. Checking any earlier (e.g. folding it into step 3) would leave
the same window open, only narrower.

That property is worth stating carefully, because the first version of this
paragraph asserted it while it was false: `HoldLock` used to read
`.rdk/apply.lock`, find it absent, and create `.rdk/lock` as two separate
operations, so the re-read at step 6 was a narrowing and nothing more, and
the argument for its sufficiency rested on a guarantee that did not exist.
It holds now because `HoldLock` was changed to make it hold, not because the
file layout implied it — and even now it is scoped to *this* run's lock, not
unconditional: `HoldLock`'s own hold on `.rdk/apply.lock` is an ordinary
transaction lock, breakable exactly like any other once its id has been
observed, and `HoldLock` does not re-verify it between acquiring and
creating the held lock the way `Materialize` re-verifies before its own
destructive steps below. See "Stated limits" for what that leaves open.

If the id no longer matches — the lock was replaced — the error is
`ErrLocked` naming the new holder, identical in shape to any other run
colliding with a held lock. If the lock is simply gone, it's a distinct
plain error: nothing currently holds the repository, so `ErrLocked`'s claim
would not be true.

Step 7 — Stat-ing the managed dir — sits *after* every lock step, not before,
and that ordering is itself load-bearing, not incidental: the answer drives
whether `.rdk/old` needs clearing and whether there is a tree to displace once
staging succeeds, and both are only safe to act on once nothing else can be
changing the managed dir underneath this run. Reading it any earlier is
exactly the bug this design fixes — stat sees the tree, block on the lock,
another run displaces it and dies before publishing, this run then acquires
the lock still believing the tree exists and clears `.rdk/old`, destroying the
only remaining copy. This still holds on the `--with-lock` path, where step 3
is skipped rather than step 4: an adopted lock, once step 6 has confirmed it
still stands, is just as much a lock as one acquired here, so the state it
protects is exactly as settled.

### Release on every exit

Deferred release covers every `return err` path and a panic. Errors before
materialising — a parse failure, a bad definition — never reach the lock.

`SIGINT` and `SIGTERM` do not run defers, and Ctrl-C during a slow apply is not
exotic: it is the ordinary way a developer changes their mind. Without handling
it, breaking a lock becomes routine rather than rare. So the CLI installs a
handler that releases the lock and exits.

That is safe precisely because of the atomic-materialize work: every intermediate
state either self-heals on the next run or fails loudly, so the handler removes
the lock and unwinds nothing.

Exit status follows the shell convention of 128 + signal: 130 for `SIGINT`, 143
for `SIGTERM`, so a script can tell an interruption from a definition error (1)
or an rdk bug (2).

Only `SIGKILL`, a power loss, or an OOM kill now leave a lock behind, and
`--break-lock=<id>` is the stated recovery — with one correction to that claim,
found in review and closed by a later step (see "Stated limits" and step 7 in
"Sequencing"): an ordinary `SIGINT`/`SIGTERM` *could* also leave one behind,
through a window this section's own earlier wording did not admit. A handler
that only called `ReleaseLock` could correctly observe "nothing held" and
return, and a concurrent `acquireLock` that had not yet started when it did so
could still go on to complete and publish a lock afterward, with no second
release ever running before `os.Exit`. `cmd/root.go`'s `handleSignals` now
calls `Store.PrepareShutdown` instead, which closes that by foreclosing the
acquisition rather than only reacting to one that already happened — see
`acquireLock`'s own doc comment in `internal/repofs/store.go` for the
mechanism and the same "Stated limits" entry below for the full history.

## Stated limits (rule 12)

- A hard kill strands a lock. The recovery is manual and the message says so.
- **Neither `BreakLock` nor `ReleaseLock` is atomic between checking the id and
  removing the file.** If the observed holder releases in that window and a
  third run acquires a fresh lock, the removal deletes the newcomer's. There is
  no portable atomic compare-and-delete for a file, so closing this would mean
  a second lock guarding the first — turtles down. The window is two syscalls
  wide, against a `--break-lock` window that spans a human reading an error and
  typing a command, so the id check remains worth having even though it is not
  airtight. Accepted, not overlooked. `HoldLock` no longer has a window of
  this shape: it acquires `.rdk/apply.lock` and creates `.rdk/lock` under it,
  so the two creates that used to check each other's file cannot interleave.
  It used to, and did — 3 of 3000 trials had `rdk lock` and an apply both
  return success, the tree published and `.rdk/lock` left standing.
- **Breaking a live transaction lock still corrupts, in a window one
  displace-and-publish rename pair wide.** `--break-lock` cannot tell live
  from stranded, because rdk refuses to guess and the design has no third
  source of truth. The re-reads at steps 10 and 13 of "Where the lock sits in
  the sequence" shrink the exposure from "the whole apply" to "between a
  re-read and the rename pair that follows it" and turn every wider case into
  a loud abort (`ErrLockLost`) instead of a silent mixture. Closing it
  entirely would need an atomic compare-and-rename, which does not exist, or
  the staleness heuristic this design already rules out. Accepted, and the
  reason `--break-lock`'s own output is louder than `--with-lock`'s: it is
  the more dangerous of the two.
- **A lock file with no readable id cannot be broken by `--break-lock`**, and
  is not meant to be: naming the lock is the whole mechanism, and a command
  built from an id nobody could read would be a command that cannot work. A
  lock file is now written to a scratch name, flushed, closed, and only then
  linked into its visible name, so it is complete the instant it exists; an
  id-less lock file can now only be reached by one left over from before that
  guarantee existed, or one truncated by something outside rdk's control (a
  full disk, a power loss, a hand edit). The diagnostic names the path to
  delete instead of a command that could not work.
- **The held lock's directory entry is now made durable before `rdk lock`
  reports success; the transaction lock's is not, and that asymmetry is
  deliberate, not an oversight.** The write-then-link above makes a lock
  file's *contents* durable before any name points at them — that is what
  stops a crash from leaving a zero-length lock — but flushing a file's data
  and flushing the directory entry that names it are two different
  operations; a crash between them can leave a directory entry that never
  reached durable storage even though the bytes it would point to did. For
  the transaction lock this is harmless and stays as it is: whatever crashed
  also killed the process that took it, so a vanished `.rdk/apply.lock` is
  the wanted outcome, and the alternative — a stranded lock needing
  `--break-lock` — is strictly worse; `Materialize` also pays this lock's
  cost on every single apply, not once. For the held lock it is not
  harmless: `rdk lock` exits 0 and hands its id to a person or agent who then
  works on the tree, often long after the process that ran `rdk lock` has
  exited, believing applies are excluded. If the directory entry never
  reached durable storage, a crash can make that promise false with nobody
  told — the repository reports itself unlocked and the id belongs to
  nothing, the same broken-promise shape `flock` was rejected for above.
  `HoldLock` now opens `.rdk` — through `os.Root`, the same confinement
  every other operation here uses, since a directory is an ordinary entry to
  it and needs no exception — and syncs it after linking `.rdk/lock` into
  place and before reporting success, closing that gap where it can be
  closed. This protects against a power loss or a kernel panic; it does not,
  and cannot, protect against a filesystem that lies about a completed sync,
  or a crash inside the sync call itself on storage that reorders write-backs
  beneath the OS. A sync failure is reported as `ErrLockNotDurable` rather
  than swallowed: the lock is genuinely on disk either way, so the error
  carries its id instead of pretending nothing happened.
- **The sync above used to run before `HoldLock` released the transaction
  lock it took to protect the held lock's creation, which undermined its own
  guarantee; it now runs after.** Found in review: `HoldLock` acquires
  `.rdk/apply.lock`, creates `.rdk/lock` under it, and used to sync `.rdk`'s
  directory *before* its own deferred release of `.rdk/apply.lock` had run —
  so the state actually made durable still included the transaction lock,
  and the unsynced `unlink` that removed it afterward could be undone by
  exactly the crash this feature exists to guard against, restoring
  `.rdk/apply.lock` on the next boot even though `rdk lock` had already
  reported success and no apply had run at all — blocking every apply,
  including one run with `--with-lock`, on a lock nothing held. `HoldLock`
  now releases the transaction lock explicitly, checks that release
  succeeded, and only then syncs — so the directory state the sync captures
  matches the one `rdk lock` is about to promise. The same durability
  guarantee was also extended to the removal side, which had none at all:
  `rdk unlock` now syncs `.rdk`'s directory after removing `.rdk/lock` and
  before reporting success, for the mirror-image reason — without it, a
  crash after `rdk unlock` reports success could restore `.rdk/lock`, and the
  caller who was just told the repository is free has no reason to have kept
  the id needed to remove it a second time. Both share `ErrLockNotDurable`
  and the directory-sync call itself (`syncHeldLockDir`) rather than each
  getting their own — the underlying fact reported is the same in both
  directions, just opposite in which change might not survive. `BreakLock`
  does not get the same treatment when it removes a held lock: its only
  caller treats any error from it as "nothing was removed," and that caller
  is unchanged by this fix, so adding a sync here without a way to report its
  failure correctly would risk misreporting a successful break as a no-op —
  worse than the gap it would claim to close. See `BreakLock`'s own doc
  comment in `internal/repofs/store.go`.
- **The directory-entry sync above only runs on Unix.** Directory `fsync` is
  POSIX behaviour; Windows's `FlushFileBuffers` is not supported on a
  directory handle, so there is no call available there that could tell the
  truth about durability. `HoldLock` does not attempt one and discard the
  result — that would report success while confirming nothing — and does not
  fail the call over an operation that was never going to succeed on that
  platform. It simply does not run: on Windows, `rdk lock` returning success
  means only that `.rdk/lock` exists right now, with none of the
  crash-durability guarantee described above.
- **A `rdk lock` that loses the race to another `rdk lock`'s transient window
  reports "another rdk apply is running", naming the *transaction* lock's id
  rather than the held lock about to exist.** `HoldLock` holds
  `.rdk/apply.lock` only for the span of its own create; a second `HoldLock`
  whose read of `.rdk/lock` lands inside that span sees the winner's
  transaction lock instead and describes it exactly as it would a genuinely
  running apply. Misleading — it is rdk's own plumbing, not an apply — but not
  unsafe: by the time anyone reads the message and acts on that id, the
  transaction lock is already gone (`HoldLock` has released it), so
  `--break-lock` against it finds nothing to remove in either file and
  reports a clean "no lock is held" rather than destroying something live.
- **Breaking a held lock under a running `--with-lock` apply is not noticed
  by that apply.** The adopted held lock is verified twice — once by
  `UseLock`, before any transaction lock exists, and once by `Materialize`
  itself right after acquiring the transaction lock (step 6) — and never
  again. The revalidation at steps 10 and 13 only re-reads the transaction
  lock, not the held one. This is not corruption and not a loss of exclusion:
  the running apply holds the transaction lock for its whole span, and since
  `HoldLock` now runs under that same lock, no new held lock and no second
  apply can start while it does. What is lost is notification — "the
  repository is held" quietly stops being true partway through the run, and
  the apply completes and publishes with nobody told. Not corruption; not
  harmless either — a false promise outlives the run that broke it.
- **`Materialize`'s non-adopted path used to have a mirror-image version of
  the same window the `HoldLock` fix above closed — `rdk lock` reporting the
  repository held while an apply ran and published after that promise — and
  it is now closed too, not merely narrowed.** Step 3's read runs before this
  call holds `.rdk/apply.lock`, so a concurrent `HoldLock` used to have the
  entire gap between that read and step 4's acquisition to run its whole
  acquire-create-release cycle to completion and return success, after which
  this call would acquire the freed `.rdk/apply.lock` none the wiser and
  publish. Step 5 re-reads `.rdk/lock` immediately after step 4 and refuses
  with `ErrLocked` if one appeared. This is airtight against exactly that
  interleaving: `HoldLock` only ever creates `.rdk/lock` while it itself
  holds `.rdk/apply.lock`, so once step 4 has this run holding
  `.rdk/apply.lock`, nothing — no `HoldLock`, anywhere — can create
  `.rdk/lock` before this run releases it, and a step-5 read that finds it
  absent stays true through publish. It is not airtight against a different
  failure: a `--break-lock` against *this run's own* transaction lock,
  landing after step 5, is the already-stated window steps 10 and 13 exist
  to catch above, not something step 5 has any way to see, since it runs
  once and never again.
  `TestMaterializeExcludesAHoldLockThatCompletesInTheGapBeforeAcquire` in
  `internal/repofs/store_test.go` demonstrates the closed race directly,
  using the `afterHeldLockConfirmedAbsent` seam to run a `HoldLock` to
  completion inside step 3's own window.
- **A run that fails at the sweep (`ErrSweep`) and then also fails to release
  its lock reports only the sweep.** `Materialize`'s deferred release only
  overrides a *nil* result (see "Where the lock sits in the sequence", step
  15); an error already being returned keeps priority, on the reasoning that
  the first failure is the cause and a second one is at most its consequence.
  A stranded lock in that specific combination is not silent forever — the
  tree is already correct and a human reads `ErrSweep`'s own message — but
  the next apply is the first thing to notice the lock itself, far from where
  the release actually failed.
- **`HoldLock`'s own hold on `.rdk/apply.lock` has the same unguarded window
  `Materialize` closes for itself, and does not close it the same way.**
  Between acquiring the transaction lock and creating the held lock,
  `HoldLock` does not re-verify it — there is no `checkStillLocked`
  equivalent here. A `--break-lock` against the id `HoldLock` is holding, if
  it lands in that narrow span, frees `.rdk/apply.lock` for a fresh
  `Materialize` to acquire and run genuinely concurrently with `HoldLock`'s
  own create of `.rdk/lock` — the same shape of race the revalidation above
  closes for `Materialize`'s own destructive steps, left open here because
  nothing plays that role for `HoldLock`. What is at risk is narrower than a
  mixed managed tree, though: the two locks are independent files, so the
  worst case is the held lock and a fresh apply both existing at once, not a
  corrupted `rdk-managed/`.
- **A signal handler whose `ReleaseLock` call correctly finds nothing to
  release could still be followed by a concurrent `acquireLock` publishing a
  lock nothing ever releases — this section used to document that as a
  residual the design accepted, and step 7 closed it for the transaction
  lock. It did not, on its own, close it for the held lock, even though the
  fix was written to look file-agnostic; step 8 found and closed that
  remaining half, and this entry is corrected to say so rather than repeat
  the earlier, too-broad claim.**
  `acquireLock` already holds `lockMu` across recording ownership and the
  `Link` call that makes a lock visible (see "Two kinds, two files" and
  `acquireLock`'s own doc comment); that closed a narrower window where a
  racing `ReleaseLock` could withdraw a claim about to exist. What it left
  open: a handler's `ReleaseLock` running and returning — correctly, since
  nothing was held yet — *before* a concurrent `acquireLock` had even
  started, followed by that call completing normally and `os.Exit` ending the
  process with no second release ever running. Holding `lockMu` longer inside
  `acquireLock` cannot fix this, because the handler was not wrong about the
  state at the instant it ran; the problem is a *future* acquisition, not a
  stale read of a past one. The fix is `Store.PrepareShutdown`, which
  `cmd/root.go`'s `handleSignals` now calls in place of the bare `ReleaseLock`
  it used to: it records, under `lockMu`, that no further lock may be
  published, then releases whatever transaction lock is already held.

  Step 7's own version of `acquireLock` checked that flag only on the path
  that also records ownership — `scratchApplyLock`, the transaction lock —
  reasoning that a refusal there already stops `HoldLock` before it ever
  reaches its second acquisition. That reasoning is correct for a shutdown
  recorded *before* `HoldLock`'s first acquisition, and wrong for one
  recorded *between* `HoldLock`'s two acquisitions: after the transaction
  lock is taken but before the held lock is published, nothing checked
  `shuttingDown` at all, and `HoldLock` would link `.rdk/lock` regardless of
  whether `PrepareShutdown` had already run and removed `.rdk/apply.lock` out
  from under it. `os.Exit` could then end the process before `rdk lock` ever
  returned to print the id — a held lock left on disk, genuinely in effect,
  that nobody was told about, blocking every later apply until someone finds
  it by other means (a blocked apply's own error, or a second `rdk lock`).

  Step 8 makes `acquireLock` check `shuttingDown` inside the same critical
  section as `Link` for *every* acquisition, not only the one recording
  ownership — see `acquireLock`'s own doc comment for the `recordsOwnership`
  /`shuttingDown` split this required, and the field's own doc comment on
  `osStore`. For a single `acquireLock` call the mutex's total order still
  settles the outcome completely, exactly as step 7 established: either
  `PrepareShutdown`'s flag-write runs first and the acquisition is refused
  before `Link` ever runs, or the acquisition's critical section runs first
  and `Link` completes. There is no third outcome for that one call — but
  what "completes" leads to next is not the same for the two files, and
  treating it as if it were is the mistake this entry now avoids repeating:

  - For `scratchApplyLock`, "completes" is followed by `PrepareShutdown`'s
    own call to `ReleaseLock`, which finds what was just recorded and removes
    it. Across the pair of calls the outcome really is binary — refused
    before anything is created, or created-and-then-released — and nothing of
    this call's is ever left stranded by a concurrent `PrepareShutdown`.
  - For `scratchLock` (`HoldLock`'s second acquisition), there is no
    equivalent second call: `ReleaseLock` is hardcoded to `scratchApplyLock`
    and structurally cannot reach the held lock (see `ReleaseLock`'s own doc
    comment). So "completes" here means the held lock is genuinely created
    and *stays* created — correctly, not as a stranding, since nothing but
    `rdk unlock` or `--break-lock` is ever supposed to remove one. What step 8
    buys for this file is narrower than for the transaction lock: it turns an
    *unconditional* hole — the held lock used to be created regardless of
    `shuttingDown`, no matter how long after the flag was set — into the same
    mutex-decided race already accepted above, where the outcome depends on
    which of the two critical sections the scheduler runs first. It does not,
    and cannot, guarantee that `HoldLock`'s caller ever *sees* that id: a
    creation that wins its race against `PrepareShutdown` still has to return
    through `HoldLock`, past its transaction-lock release and directory sync,
    and back up to `cmd/lock.go`'s print statement, and `os.Exit` in the
    handler can end the process at any point before that returns — whether or
    not this check ran at all. That window — a signal landing after `HoldLock`
    has already committed the held lock but before its id reaches the
    terminal — is not narrowed by anything in `internal/repofs`: it lives
    entirely in the time between a successful return from `HoldLock` and a
    `Result` log line in `cmd/lock.go`, code this fix does not touch and, by
    the nature of `os.Exit`, no amount of locking inside `acquireLock` can
    reach. It is accepted, not overlooked, for the same reason the
    hard-kill residual above is: nothing short of the held lock's id being
    discoverable by someone else — which it already is, the moment
    `--break-lock` or a second `rdk lock` reads `.rdk/lock` — mitigates it, and
    that discoverability was already true before step 8 and is unchanged by
    it.

  `TestPrepareShutdownRefusesAHeldLockAcquisitionBetweenTheTwoLocks` in
  `internal/repofs/store_test.go` demonstrates the newly closed window: it
  fires `PrepareShutdown` from the `afterApplyLockHeldByHoldLock` seam, which
  marks exactly the gap between `HoldLock`'s two acquisitions, and asserts
  `.rdk/lock` does not exist afterward. See `PrepareShutdown`'s own doc
  comment in `internal/repofs/store.go` for the mechanism from the `Store`
  side, and `HoldLock`'s own doc comment for what its error path guarantees
  when the second acquisition is refused this way.

## Migration

A `.rdk/lock` written by a pre-split binary always has `kind: "apply"` — that
binary never had a second file to put it in. Read by the post-split binary,
it is found at the held lock's path, so it is treated as a held lock
regardless of what its `kind` field says: `rdk apply` reports the repository
locked rather than another apply running, and `--break-lock=<id>` clears it
the same way it always could. The consequence is mild — a slightly misleading
message, not a wrong outcome — and `.rdk/` is gitignored, so a stale file
never travels between checkouts; it is local to whichever repository was
mid-apply when the binary changed underneath it. No migration code; the next
apply or `rdk lock`/`rdk unlock`/`--break-lock` in that repository simply
sees a held lock.

That the file's location wins over its own `kind` field is not incidental to
this one migration case — it is what `readLockFile` guarantees structurally
for every read, not a rule this call site has to remember: `Kind` and `Path`
are set from which file was opened, after unmarshalling, overriding whatever
the JSON claims (see "Two kinds, two files" above).

## Sequencing

Eight steps. The first two share one file format designed for both, so the
second was a command and a warning rather than a format migration; the third
splits that one file into two without changing the format or the
user-visible surface at all; the fourth closes a gap the split itself opened;
the fifth is a full audit of the mechanism against its own goals, closing
what it found a fix for and stating what it could not; the sixth closes a
gap found in review of the fifth's own `HoldLock` fix; the seventh closes
three more gaps found in review of the sixth's own change plus one this
design had documented as permanent; the eighth, found in live review after
the seventh had shipped, is the correction that the seventh's own fix for
that "permanent" gap covered only the transaction lock's own acquisition,
leaving `HoldLock`'s second acquisition — the one that actually publishes
the held lock — checking nothing at all:

1. **The apply lock** — the JSON file, acquire/release in `Materialize`,
   `--break-lock=<id>`, and the signal handler. This was the original P1.
2. **Held locks** — `rdk lock -m`, `rdk unlock <id>`, `--with-lock=<id>` and its
   announcement.
3. **Split the storage** — `.rdk/lock` (held) and `.rdk/apply.lock`
   (transaction), so `--with-lock` can leave the held lock untouched while
   still contending for the transaction lock like every other apply. This
   closed a second P1: two `--with-lock` runs under the same id used to both
   proceed, reintroducing the original corruption through the flag meant to
   be safe from it — see "Two kinds, two files".
4. **Revalidate the adopted lock under the transaction lock** — a third P1,
   found in review of the split itself: `UseLock` (step 3 of "Where the lock
   sits in the sequence") runs in `cmd`, before any transaction lock exists,
   so between that check and `Materialize` acquiring `.rdk/apply.lock` the
   held lock could be released and replaced by a different one, and the
   stale adopter would publish none the wiser. `Materialize` now re-reads
   `.rdk/lock` immediately after acquiring `.rdk/apply.lock` (step 6) and
   refuses unless it still carries the id `UseLock` verified — see that
   step's explanation above.
5. **Audit hardening** — six defects found by reviewing the mechanism against
   its own goals: lock paths a symlink could neutralise (`ErrLockTarget`), a
   lock file observable while empty (write-then-link), an apply able to
   publish a mixed tree after its lock was broken out from under it
   (`ErrLockLost`), `rdk lock` succeeding underneath a genuinely running
   apply (`HoldLock` now runs under the transaction lock), `--break-lock=`
   with no id silently running a plain apply, and a failed release reported
   as a success (`ErrLockNotReleased`). Goals 2 and 5 failed outright before
   this landed. Goal 1 could also be violated — through `--break-lock` on a
   live lock, which is exactly what the third defect above made possible —
   so it is not accurate to say goal 1 held throughout; what is accurate is
   narrower: the revalidation this step added turns that violation from a
   silent mixed tree into a loud abort in most cases, not into an
   impossibility. See "Stated limits" for exactly what of that gap is closed
   and what remains.
6. **Close the mirror of the audit-hardening step's own race, on the
   non-adopted path** — a fourth P1, found in review of that step's
   `HoldLock` fix itself: that fix made `HoldLock` acquire `.rdk/apply.lock`,
   create `.rdk/lock` under it, then release, which closed the risk of its
   create interleaving with a concurrent `Materialize`'s create. It did not
   touch `Materialize`'s own pre-acquire read of `.rdk/lock` (step 3 of
   "Where the lock sits in the sequence"), which still runs before
   `Materialize` holds `.rdk/apply.lock` — so a concurrent `HoldLock` could
   run its entire acquire-create-release cycle to completion inside that
   gap, and `Materialize` would then acquire the freed transaction lock and
   publish, none the wiser that `rdk lock` had already told its caller the
   repository was held. `Materialize` now re-reads `.rdk/lock` a second time
   on the non-adopted path too, immediately after acquiring `.rdk/apply.lock`
   (the new step 5), and refuses with `ErrLocked` if one has appeared — see
   that step's explanation above and "Stated limits" for precisely what
   closes and what does not.
7. **Four review-driven fixes: two on `HoldLock`'s own durability ordering
   and its removal-side mirror, one on `rdk lock`'s exit classification, and
   one closing the last signal/acquisition race stated as permanent above.**
   First, `HoldLock` used to sync `.rdk`'s directory before releasing the
   transaction lock that protected the held lock's creation, so the state
   made durable still contained that transaction lock and its later,
   unsynced removal could be undone by the exact crash the sync exists to
   guard against — release now runs first. Second, `rdk unlock` gained the
   same durability sync on removal that `rdk lock` already had on creation,
   which it should have had from the moment the creation side landed; see
   the durability bullet in "Stated limits" for both. Third, `rdk lock`
   reporting an unusable `.rdk` (`ErrScratchTarget`) fell through to an
   unclassified error and exited 2 as an rdk bug, where `rdk apply` already
   correctly exits 1 for the identical, user-fixable condition;
   `cmd/lock.go`'s `lockHoldError` now has the matching branch. Fourth, the
   signal-handler race stated as permanent in "Release on every exit" and in
   "Stated limits" is closed via `Store.PrepareShutdown`, now wired into
   `cmd/root.go`'s `handleSignals` in place of the bare `ReleaseLock` it used
   to call — see that "Stated limits" entry for the mechanism. That entry
   turned out to describe less than it claimed; see item 8.
8. **Close the mirror of the seventh step's own `PrepareShutdown` fix, on
   `HoldLock`'s second acquisition.** Found in live review of that fix, on
   the same reasoning that caught step 6's gap in step 5's own `HoldLock`
   fix: `acquireLock`'s `shuttingDown` check ran only on the `scratchApplyLock`
   (transaction-lock) path, gated by an `owned` boolean that conflated two
   different questions — which file's id belongs in `lockHeld`/`lockID` for
   `ReleaseLock` to find later, and whether this acquisition has to respect a
   shutdown already recorded on the Store. The first is genuinely about the
   file; the second is not, and `HoldLock`'s second `acquireLock` call — the
   one that actually creates `.rdk/lock` — was exempted from it entirely, on
   the reasoning that a refusal at the *first* call already stops `HoldLock`
   before it gets there. That reasoning proved only the ordering where a
   shutdown is recorded before `HoldLock` starts; it does not hold for one
   recorded *between* `HoldLock`'s two acquisitions — after the transaction
   lock is taken but before the held lock is published — which is exactly
   the ordering a `SIGINT`/`SIGTERM` lands in most easily, since that span is
   `HoldLock`'s longest uninterrupted stretch of work. In that ordering the
   old code let `PrepareShutdown` remove `.rdk/apply.lock` and then linked
   `.rdk/lock` anyway, with `os.Exit` free to end the process before `rdk
   lock` ever printed the id it had just created — a held lock on disk that
   nobody was told about, blocking every later apply. `acquireLock` now
   checks `shuttingDown` inside the same critical section as `Link` for
   *every* acquisition, not just the one that records ownership, closing the
   unconditional version of that hole down to the same mutex-decided race
   already accepted for the transaction lock. See "Stated limits" for what
   that race resolves to for the held lock specifically — it is not the same
   shape as the transaction lock's, because nothing automatically releases a
   held lock by design — and for the one ordering (a signal after `HoldLock`
   has already returned) that no amount of locking here can reach at all.
   `TestPrepareShutdownRefusesAHeldLockAcquisitionBetweenTheTwoLocks` in
   `internal/repofs/store_test.go` demonstrates the closed window directly,
   firing `PrepareShutdown` from the `afterApplyLockHeldByHoldLock` seam.

## Consequences

`Store` grows lock methods, including an idempotent release so the deferred call
and the signal handler can both use it. The store owns the lock state; `cmd`
owns the signal.

`cmd` gains signal handling, which it has not had before. It stays confined to
releasing the lock and exiting — it must not grow into general cleanup.
