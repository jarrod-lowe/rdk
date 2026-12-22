# Error and warning codes

Every diagnostic rdk emits carries a stable `code`. In JSONL output
(`--log-format=jsonl`) it is the `code` field; matching on it is reliable in a
way that matching on message text is not. The codes are defined in
`internal/diag/codes.go`, and a test fails if one is missing from this page.

Codes never change meaning. A code may be retired, but it is never reused for
something else.

Exit status is a property of the run, not of a code: a failure exits 1, an
unanticipated error exits 2, and warnings and results do not affect the exit
status on their own — a run that warns and then fails still exits 1.
`SIGINT` and `SIGTERM` follow the shell convention of 128 + signal instead —
130 and 143 — so a script can tell an interruption apart from either of those.
An interrupted `rdk apply` releases `.rdk/apply.lock` before exiting; only a
`SIGKILL`, a power loss, or an OOM kill leaves it stranded, and
`--break-lock=<id>` is the recovery. `.rdk/lock` is the separate, longer-lived
lock `rdk lock` leaves behind on purpose; see
docs/superpowers/specs/2026-08-02-apply-lock-design.md for why the two are
different files.

The same kind of interruption — a hard kill or power loss, this time between
`Materialize`'s two renames (`rdk-managed` to `.rdk/old`, then `.rdk/new` to
`rdk-managed`) — can leave `rdk-managed/` absent with the last good tree
sitting untouched at `.rdk/old`. rdk detects this before parsing and, if the
run then fails for any reason, appends a note to that failure's own `hint`
saying so — the failure's own `code` is unchanged, since that is still what
tells you why the run actually failed; a JSONL consumer looking for this
specific fact matches on the `prev_tree_path` attr instead. rdk never
restores `.rdk/old` on your behalf: it was built from the definitions as they
stood before, and publishing it would put a tree in place that no current run
would generate. A run whose definitions parse republishes `rdk-managed/` and
clears `.rdk/old` on its own, so nothing needs saying once that happens.

## Failures

| Code | Means | Fix |
|---|---|---|
| `invalid-yaml` | The file is not a YAML mapping — either malformed, or a list or scalar where a single definition was expected. | Read the cause; it names the line. |
| `empty-file` | A `.yaml` file in `rdk/` has no content, or no fields. | Add a definition, or delete the file. |
| `missing-kind` | The definition has no `kind` field. | Add one, e.g. `kind: s3-bucket`. |
| `kind-not-string` | `kind` is present but is not a string. | Quote it or remove the stray type, e.g. `kind: s3-bucket`. |
| `empty-kind` | `kind` is an empty string. | Name a kind, e.g. `kind: s3-bucket`. |
| `unknown-kind` | The named kind is not registered. | Use one of the kinds the message lists. |
| `unknown-field` | A field is not valid for the definition's kind. | Remove it, or use one of the fields the message lists. |
| `missing-field` | A required field is absent. | Add the field the message names. |
| `field-not-string` | A string field holds another YAML type. | Quote the value. |
| `field-bad-format` | A string field must follow a fixed shape (the account id, the region code) and does not. The message says what is accepted. | Write it in the form the hint shows. |
| `number-not-string` | A field that must be a string of digits, such as an environment's `account`, was written as a YAML number (`account: 123456789012`). YAML reads an unquoted number as a number and drops leading zeros, so the value may already differ from what was typed. | Quote it: `account: "012345678901"`. |
| `name-not-possible` | The naming policy cannot produce a physical name that meets a resource's needs in some environment: too long (or short) for the provider's limit, or otherwise unacceptable. One diagnostic per resource, label and environment; the message gives the environment, the label, the name the policy would have produced, its length and the limit. rdk never truncates a name. | Shorten the resource name, the project name or the environment name, as the hint says. |
| `name-clash` | Two physical names are equal in one namespace, so the provider would refuse the second (or one resource would overwrite the other). The message names both requests: resource, label and environment. The default policy joins parts with dashes, so different definitions can collide, for example environment `prod` with resource `eu-api` and environment `prod-eu` with resource `api`. If both requests come from the same resource in the same environment it is an rdk bug and reported as `internal` instead. | Rename one of the resources or environments. |
| `empty-field` | A required string field is blank. | Give it a value. |
| `field-not-identifier` | A resource name (or another name-typed field, such as a connection target or the config's project name) breaks the name rule. Names feed S3 bucket names, IAM, DNS labels, environment-variable keys and Go packages, so the rule is narrower than Terraform's. | Use lowercase letters, digits and dashes, starting with a letter and not ending with a dash, e.g. `photo-store`. |
| `template-syntax` | A string field contains `${` or `%{`, which Terraform would evaluate as an expression rather than keep as text (DD-12: definitions name values, they never compute them). | Reword the value without `${` or `%{`. |
| `field-not-int` | An integer field holds something that is not a whole number: a string, a boolean, a list, or a number with a fractional part. | Write a plain whole number, such as `256`, without quotes. |
| `field-not-object` | A field that groups settings (for example `state` in `config.yaml`) holds something other than a mapping. | Write it as a mapping, such as `state: { prefix: rdk-terraform-state }`. |
| `field-not-list` | A field that takes a list (for example an environment's `reviewers`) holds something other than a list. | Write a list, such as `reviewers: [acme-org/platform]`. |
| `repository-missing` | An environment exists but `config.yaml` has no `repository`. The deployment roles' trust policies name the repository, so they cannot be generated without it. | Add `repository: <owner>/<name>` to `rdk/config.yaml`, the GitHub repository that will deploy. |
| `state-prefix-too-long` | The `state.prefix` leaves no valid state bucket name for an environment's account and region: `<prefix>-<account>-<region>-an` must fit in 63 characters. The message names the environments that share the bucket (one error per account and region) and the region and says how many characters the prefix may have there. | Shorten `state.prefix` to the stated length or less. |
| `state-prefix-reserved` | The `state.prefix` starts with a prefix S3 reserves for bucket names (`xn--`, `sthree-` or `amzn-s3-demo-`), so the state bucket `<prefix>-<account>-<region>-an` cannot be created. S3's reserved suffixes cannot apply: the name always ends `-an`. | Choose a `state.prefix` that does not start with a reserved prefix. |
| `list-duplicate` | A list that must not repeat a value (for example an environment's `reviewers`) names the same value twice. The message names the repeated item. | Remove the repeat. |
| `list-too-long` | A list has more items than its kind allows; the message states the limit. | Shorten the list. |
| `reserved-name` | A definition (a resource or an environment) is named `rdk`, which rdk uses for the names of its own deployment roles and stacks; or an environment is named `default`, which is Terraform's default workspace, whose state lies outside the state bucket's per-project paths. | Rename the definition. |
| `int-out-of-range` | An integer field is outside the range its kind allows; the message states the bounds. | Use a value within the stated bounds. |
| `bad-type-ref` | A type field is not a mapping with exactly one of `aws` or `type`, or `type` is not an exported Go identifier (it must start with a capital letter and not be a Go keyword). | Write `{ aws: <Name> }` for an AWS type, or `{ type: <ExportedName> }` for your own. |
| `field-not-in-choices` | A string field that takes one of a fixed set of values holds something else, for example a connection `profile` that is not one the target offers. The message lists the allowed values. | Use one of the listed values. |
| `connections-not-accepted` | A definition has a `connections` field but its kind cannot make connections (for example `s3-bucket`). | Remove `connections`, or move it to a kind that connects, such as `lambda`. |
| `bad-connections` | `connections` is not a mapping of target names to lists of mappings, or a target name is not a valid resource name. The message gives the path, such as `connections.photos[0]`. | Write `connections: { <target>: [ { ...settings } ] }`. |
| `connection-empty` | A target under `connections` has an empty list. | Write `- {}` to take the offer's defaults, or remove the target. |
| `connection-multiple-entries` | A target under `connections` has more than one entry. Several entries per target are planned but not yet supported. | Keep one entry per target. |
| `connection-self` | A definition connects to its own name. | Connect to a different resource, or remove the entry. |
| `connection-target-unknown` | A target under `connections` names no resource. The hint suggests the nearest name. | Fix the spelling, or add the resource. |
| `connection-target-no-offer` | A target exists but its kind offers no connections (for example `lambda`). The message names the kind. | Connect to a resource whose kind offers connections, such as `s3-bucket`. |
| `connection-capability-missing` | The target's offer needs something the connecting kind cannot receive. The message names the capability and both kinds. | Connect from a kind that has the capability, or to a different target. |
| `connection-key-collision` | Two connections of one definition would deliver the same key-value key. The message names both targets and lists every key they clash on. | Remove one of the connections, or connect only one of the colliding targets. |
| `connection-bad-key` | A connection would give the receiving kind a key-value key it cannot take: a Lambda environment variable name must be ASCII letters, digits and underscores, start with a letter, and not be one Lambda reserves (such as `AWS_REGION`). The key is built from the target's name, which is always lowercase ASCII, so what can still go wrong is a name Lambda reserves: a target named `aws-lambda-x` gives `AWS_LAMBDA_X_BUCKET_NAME`, under the reserved `AWS_LAMBDA_` prefix. The message names the target and the key. | Rename the target to one that gives an acceptable key. |
| `environment-too-large` | The environment a Lambda would receive could exceed Lambda's 4096 byte quota on all environment variables together (every name plus every value's longest possible length). Connection values count towards it, as will any variables the definition sets. The message says whether it will exceed the limit (even the minimum is over) or could (only the maximum is), gives the bytes or range, and each source's share, largest first. | Remove connections or variables; start with the largest. |
| `string-too-long` | A string field is longer than its kind allows; the message states the limit in characters. | Shorten the value. |
| `bad-lambda-name` | A lambda's `name` is not 1 to 32 characters of lowercase letters, digits and dashes starting with a letter, or it is a Go keyword or `main` once the dashes are removed. The name becomes the function and IAM role name, the Go package and the `handlers/<name>/` directory. | Pick a shorter lowercase name, e.g. `thumbnailer` or `resize-images`. |
| `unknown-aws-type` | The name under `aws:` is not one rdk knows. | Pick one of the names listed in the hint, or use `type:` for your own type. |
| `multi-document` | One file holds several `---`-separated documents. | Split them into one definition per file. |
| `duplicate-name` | Two definitions (resources or environments) share a name. | Rename one; the message names the other file. |
| `config-cardinality` | The definitions dir does not hold exactly one `kind: config`. | Add the missing one, or remove the extras. |
| `dir-in-defs` | `rdk/` contains a subdirectory. | Move the definitions up into `rdk/`, or move the directory out of `rdk/` if it holds none. |
| `wrong-extension` | A definition uses `.yml`. | Rename it to `.yaml`. |
| `unprocessable-file` | A file in `rdk/` is not a definition. | Move it out, or park it with `.disabled`. |
| `read-defs-dir` | The definitions directory could not be read. | Check it exists and is readable; run `rdk init` if not. |
| `read-file` | A definition file could not be read; or `go.mod`, needed because a definition generates code, exists but is not a readable file inside the repository (a directory, a symlink to somewhere outside it, or a permissions failure). | Check its permissions. For `go.mod`, check it is a readable file inside the repository, not a directory and not a symlink pointing outside it. |
| `git-init` | `git init` failed while initialising the repository. | Read the cause; check git is installed. |
| `git-unusable` | `git init` reported success but git still cannot use the directory — most often "detected dubious ownership". | Read the cause; git names the command to run, then re-run `rdk init`. |
| `write-managed-dir` | The generated tree could not be written or published. | Read the cause; check permissions and free space, then re-run. |
| `publish-failed` | The generated tree was built but could not be moved into place, so `rdk-managed/` is currently absent. | Nothing is lost. Clear the cause, then re-run — a successful apply publishes it. |
| `scratch-not-removed` | The tree was written correctly, but its displaced copy under `.rdk/old` was not cleared — either the removal itself failed, or an unexpected failure re-checking this apply's lock afterward stopped rdk from attempting it. | The generated tree is correct. Clear `.rdk/old` — a locked file is the common cause — then re-run. |
| `lock-not-released` | Two distinct causes share this code, worded differently: `rdk apply` finished — the tree was written and, if there was a previous tree, swept — but `.rdk/apply.lock` could not be removed afterward; or `rdk lock` created its held lock (`.rdk/lock`, id in the message above) but then could not remove the transaction lock it briefly took to do so. Either way the cause above names what's blocking `.rdk/apply.lock`, most often a permission change under `.rdk/` since the command started. | Read the cause and clear whatever is blocking `.rdk/apply.lock`. For `rdk apply`, the generated tree is already correct; re-run once it's clear. For `rdk lock`, the held lock above is already in effect and needs no re-run — use its id with `rdk apply --with-lock=<id>` or `rdk unlock <id>` once `.rdk/apply.lock` is clear. |
| `lock-not-durable` | `rdk lock` created its held lock (`.rdk/lock`, id in the message above) and it is in force right now — but on this platform rdk could not confirm the directory entry pointing at it had reached durable storage before returning (the cause above names why that confirmation itself failed; this code never fires on Windows, where rdk does not attempt the confirmation at all — see docs/superpowers/specs/2026-08-02-apply-lock-design.md). Only a power loss or kernel panic between the lock being linked and the filesystem flushing that directory entry on its own could then lose it, leaving the repository reading as unlocked while you still believe it is held; an ordinary crash, `SIGKILL`, or a normal process exit does not. | Nothing to fix and nothing to retry — the lock already exists and works exactly like any other: use its id with `rdk apply --with-lock=<id>` or `rdk unlock <id>` as usual. If you want to be sure it would survive a crash right now, check whether `.rdk/lock` still exists. |
| `scratch-target` | `.rdk` exists but is not a directory — a symlink, a file, or something else occupies its path, so rdk refuses to use it as scratch space rather than write or delete through it. | Remove `.rdk`, then re-run. |
| `state-in-managed-dir` | Terraform state exists under `rdk-managed/terraform/` (`terraform.tfstate`, a backup, or `terraform.tfstate.d/`). Every apply replaces `rdk-managed/` wholesale, so applying would delete it; rdk refuses before writing anything. Generated Terraform keeps its state in the S3 backend that bootstrap creates, so this is state from a Terraform run with a different backend (for example, run without `-backend-config`). | Move it outside `rdk-managed/`, then re-run `rdk apply`. rdk never deletes state. |
| `unsafe-path` | A directory component of a path rdk needs to write through is a symlink (or something else that isn't a real directory), so rdk refuses to write through it rather than following it to wherever it points. | Read the cause; it names the offending path. Remove the symlink, then re-run. |
| `seed-not-a-file` | The path a seeded file would occupy exists but is not a file — most often a directory of the same name. | Remove or rename it, then re-run `rdk init`. |
| `seed-failed` | A seeded file could not be created. | Read the cause; check permissions and free space. |
| `manifest-unreadable` | `rdk-managed/manifest.json`, which records what rdk wrote outside `rdk-managed/`, exists but could not be read or is not a valid manifest. The most common cause is a git merge conflict in it (two branches both ran `rdk apply`). Nothing was written. | If git left conflict markers, resolve them (either side will do; apply regenerates it) and re-run. Otherwise restore it with `git checkout -- rdk-managed/manifest.json`. Deleting it makes rdk refuse the files it wrote earlier, until you move them aside. |
| `outside-file-collision` | rdk wants to write a file outside `rdk-managed/` (the generated workflow, `.github/workflows/rdk.yml`) and something is already there that rdk did not write. rdk never adopts or overwrites a file it does not own. (A file whose content is exactly what rdk is about to write is not a collision: it is taken as rdk's own earlier output.) Every such file is reported together and nothing is written. | Move the file aside or delete it, then re-run. To change what rdk generates there, use the sanctioned door the message names (for the workflow, the hooks in `hooks/`). |
| `outside-file-edited` | A file rdk wrote outside `rdk-managed/` and still generates was edited since: its content no longer matches what the manifest recorded. rdk owns it and rewrites it on every apply, so a hand edit would be lost. Reported with every other such file; nothing is written. | Revert the edit (`git checkout -- <file>`) and re-run. Put the change where the message says instead (for the workflow, the hooks in `hooks/`). |
| `outside-file-stale-edited` | A file rdk wrote outside `rdk-managed/` is no longer generated (for example the last environment was removed, so the workflow is gone) and rdk would delete it, but it was edited since, so rdk will not destroy the edit. Nothing is written. | Delete the file yourself, or revert the edit so rdk can delete it, then re-run. |
| `outside-file-failed` | A file rdk owns outside `rdk-managed/` could not be read, written or removed. When it could not be written, `rdk-managed/` was not changed. When it could not be removed, `rdk-managed/` is correct and the apply stopped before clearing `.rdk/old`. The file is named, and the cause printed above it. | Fix what the cause names (permissions, a directory or symlink in the way, or, for a removal, an edit made while apply ran), then re-run: the removal is retried. |
| `go-mod-missing` | A definition needs generated Go code, which imports the repository's own packages, but there is no `go.mod` to name the module path. | Run `rdk init --module <path>`, or `go mod init <path>`, then re-run. |
| `go-mod-invalid` | `go.mod` exists but does not parse, has no `module` line, or its module path is not a valid Go import path (for example it contains a space or a `..` element). The cause names the problem. | Fix `go.mod`, or replace it with `go mod init <path>`, then re-run. |
| `interrupted` | `rdk apply` was asked to shut down (`SIGINT`/`SIGTERM`) while acquiring its transaction lock — the very first step `Materialize` takes, before anything in `rdk-managed/` is touched — and lost the race: the signal handler's foreclosure of new locks (see above) won before this apply's own acquisition finished. Reachable because that acquisition writes and fsyncs the lock's own record before it checks whether a shutdown was requested, a real span of I/O time, not only a pathological delay. Almost always invisible in practice — the far more common outcome is the process exiting via the signal handler (128 + signal) before this is ever constructed — but when it is seen, nothing is wrong and nothing needs fixing. | Nothing to fix. Re-run `rdk apply` if you still want it applied. |
| `invalid-flag` | A flag, command, or flag value on the command line was not recognised. | Check the message; run `rdk --help` for the accepted commands and flags. |
| `apply-locked` | Something else holds this repository, and you did not name any lock yourself. Two distinct causes share this code, worded differently: "another rdk apply is running" (`.rdk/apply.lock` — transient, a Materialize is genuinely in flight, from a blocked `rdk apply` or a blocked `rdk lock`) and "this repository is locked" (`.rdk/lock` — held, `rdk lock` is out until someone runs `rdk unlock`). | Wait for it. If it is stranded — the process is gone — `--break-lock=<id>` removes it, naming the id the message gives. If the holder is a held lock rather than a running apply, do not try `--with-lock` unless it's yours. If the message says the lock file carries no readable id, no `--break-lock` can name it: check nothing is running and delete the path the message gives. |
| `lock-mismatch` | You named a lock (`--break-lock=<id>`, or `rdk unlock <id>`), and the repository disagrees: no lock exists, the id doesn't match the one held, or (for `rdk unlock`) the named lock belongs to a running apply rather than to `rdk lock`. An empty id (`--break-lock=`, `--with-lock=`) is rejected as `invalid-flag` rather than treated as absent: it can name no lock, and a break that names nothing would remove whatever it found. | Read the cause; it says which of the three happened. If no lock exists, drop the flag and re-run — there is nothing to break or unlock. If the id is stale, re-run without it to see the current lock and its real id. If `rdk unlock` named an apply lock, use `--break-lock=<id>` instead. |
| `lock-target` | A lock path (`.rdk/lock` or `.rdk/apply.lock`) is occupied by something other than a regular file — the cause above names which path and what is actually there, almost always a symlink. Nothing is holding the repository: there is no id to read, so there is nothing `--break-lock` could name. | Remove the path the cause names, then re-run. |
| `lock-lost` | This apply held `.rdk/apply.lock` and something removed or replaced it before the apply finished — almost always `--break-lock` used on a lock that was live rather than stranded. rdk refuses to guess whether a lock is stale, so that judgement is the user's, and this is what it looks like when it goes the wrong way. | Read the cause: most often nothing was published and the tree is exactly as it was, but this can also fire just after this apply's own tree was published (that tree is correct; only the sweep of `.rdk/old` was skipped, which may have had nothing in it to begin with). Re-run either way. If this recurs, the cause is a `--break-lock` habit rather than a stranded lock: wait for the running apply instead. |
| `output-failed` | The command itself completed, but writing its result to stdout failed partway — most often a full disk or a broken pipe on a redirected stdout. | Check the destination (redirect target, disk space). The command already ran: for one with a side effect (`rdk lock`, for instance), re-running reports that it's already done, and still names the id you need. |

## Warnings

| Code | Means | Fix |
|---|---|---|
| `set-aside` | A file is parked with `.disabled` or `.example`, so nothing is generated for it. | Intentional — rename to `.yaml` to enable it. |
| `editor-artifact` | An editor or merge leftover (`.orig`, `.rej`, `.bak`, `~`) sits in `rdk/`. | Delete it, or move it out of the definitions dir. |
| `machine-file` | A file nobody chose to create (`.DS_Store`, `Thumbs.db`, a vim swap file) or a git housekeeping file (`.gitignore`, `.gitkeep`) sits in `rdk/`. | Delete it, or move it out of the definitions dir. |
| `module-path-unknown` | `rdk init` could not seed `go.mod`: `--module` was not given and the `origin` git remote is absent or has no usable URL (a fresh repository, or a local `file://` remote). `rdk init` still succeeded and `rdk/config.yaml` is seeded; only `go.mod` is missing. A repository with no Lambda does not need it. | Run `rdk init --module <path>`, for example `rdk init --module github.com/acme/svc`. |
| `orphaned-handler` | A directory under `handlers/` has no `kind: lambda` definition of that name, typically after a rename or removal. The directory is named in the warning. Names starting with `.` or `_`, and plain files, are ignored. rdk never deletes or rewrites your code. | Delete the directory if you no longer need it, or restore the definition. |
| `environment-size-unchecked` | A Lambda's environment is within its 4096 byte limit as far as rdk can tell, but some value has no known maximum length (for example a connection's target could not say how long its value is), so the limit cannot be fully checked. The message names the sources. | Nothing, unless a deploy fails for size; if it does, remove connections or variables. |
| `no-environments` | No `kind: environment` definition exists. `rdk apply` still generates everything, but no physical names or variables files exist, so nothing can be deployed yet. | Add an environment, for example `rdk/dev.yaml` with `kind: environment`, `name`, `description`, `type`, `account` and `region`. |
| `production-unreviewed` | A `type: production` environment lists no `reviewers`, so the only gate on deploying to it is the branch rule. | Add `reviewers: [<user or org/team>]` to the environment, or accept the risk. |
| `repository-differs-from-origin` | `repository` in `rdk/config.yaml` differs from the GitHub repository that the `origin` git remote names. The deployment roles trust the configured value, and IAM compares it exactly, so a repository that differs only in capitalisation does not match either; the message says when that is all it is. Nothing is said when there is no `origin`, when it is not on github.com, or when no environment is defined. | Make `repository` the repository's name exactly as GitHub shows it, or ignore the warning if the config is right (a fork, a mirror, a renamed repository). |
| `handlers-unreadable` | `handlers/` exists but could not be listed, so orphaned handler directories could not be checked. The apply itself succeeded. | Fix the permissions or the path the cause names, then re-run. |

## Results

| Code | Means |
|---|---|
| `apply-complete` | `rdk apply` finished; carries `files` and `dir`. Run with `--with-lock=<id>`, it also carries `under_lock_id`, `under_lock_kind`, `under_host`, `under_pid`, `under_since`, and `under_message` — a JSONL consumer detects an under-lock apply by `under_lock_id`'s presence, and the summary names the holder in the same line as the result: rdk cannot tell the legitimate holder from someone who copied the id out of a blocked apply's error, so this is the only guarantee, and it cannot be silenced by `--log-level` independently of the result it qualifies. If such an apply fails, the same `under_*` facts and summary suffix are folded into the failure's own diagnostic; the prefix keeps them apart from the `lock_*` keys a failure such as `apply-locked` uses for the lock that blocked it. Run with `--break-lock=<id>`, it instead carries `broke_lock_id`, `broke_lock_kind`, `broke_host`, `broke_pid`, `broke_since`, and `broke_message`, prefixed so the two facts — ran under a lock, broke one — are never ambiguous on the same record; the summary names what was broken and its provenance the same way. If the apply that follows a broken lock then fails, the same `broke_*` facts and summary suffix are folded into the failure's own diagnostic instead, since breaking already happened and is not undone by what came after. |
| `outside-file-written` | `rdk apply` wrote a file outside `rdk-managed/`; carries `path`. Reported on every apply that writes one, because a CI workflow changes what deploys. |
| `outside-file-removed` | `rdk apply` deleted a file outside `rdk-managed/` that it no longer generates; carries `path`. |
| `init-complete` | `rdk init` finished. |
| `module-ignored` | `--module` was given to `rdk init` but `go.mod` already exists, so it was left alone. Nothing to fix; edit `go.mod` yourself to change the module path. |
| `version` | `rdk version` output; carries `version`. |
| `lock-held` | `rdk lock` took a held lock; carries `lock_id`. It outlives this process — only `rdk unlock` or `--break-lock` ends it. |
| `unlocked` | `rdk unlock` released a held lock; carries `lock_id`. |

## Internal

| Code | Means | Fix |
|---|---|---|
| `internal` | A failure rdk did not anticipate; it reached the top without being upgraded to a diagnostic. Exits 2. | This is an rdk bug. Report it with the message. |
