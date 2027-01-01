# External policies

**Status:** approved on 1 January 2027 (DD-79). Both parts are built. Part 1 has not been tried in AWS, and the weekly issue (part 2) has not been
tried on GitHub. It supersedes parts of DD-16.

Several repositories can take the same policies from one git repository, at a version that each chooses. `rdk fetch` copies them in,
and `rdk apply` reads only the copies.

## Using it

The shared repository has ordinary policy files in its `rdk/` directory:

```yaml
# rdk/functions.yaml, in github.com/acme/rdk-policies
kind: policy/lambda
name: functions
description: What all our functions get
sizes:
  large: { memory_mb: { default: 384, prod: 512 } }
defaults:
  log_retention_days: { default: 30, prod: 365 }
```

A repository that wants them has one definition:

```yaml
# rdk/house-rules.yaml
kind: external-policies
name: house-rules
description: What all our repositories share
repository: https://github.com/acme/rdk-policies
version: v1.2.0
```

1. `rdk fetch` gets that version and writes the policy files to `rdk-fetched/house-rules/`.
2. `rdk apply` uses them beside the repository's own policies.
3. You commit both. A function can then say `size_policy: large`.

To take a new version, change `version` and do the same again. `rdk fetch` lists each value that was added, changed or removed.

## Which value holds

For each setting and each type of environment, the first of these that says something:

1. the definition: its own value, or the policy entry that it names
2. a default in the repository's own policies
3. a default in a shared policy
4. rdk's own default

| Case | What happens |
| --- | --- |
| The repository says `{ dev: 3 }`, and the source `{ default: 30, prod: 365 }` | dev gets 3, stage 30 and prod 365 |
| The repository says `{ default: 7 }`, and the source `{ prod: 365 }` | Every type gets 7, prod too. `rdk explain` shows that 365 was replaced |
| Both define a size called `large` | An error that names both files |
| Two sources define the same name | An error that names both sources |
| Two sources give a default for the same setting and type | An error, unless the repository's own policy gives that value |

`rdk explain` names the source, its version and the file for each value. The generated README lists the sources, and every shared default that the
repository replaced.

This order is for defaults. A kind of policy that is a rule has to say in its own design what two files mean. The
[data classifications](2027-01-01-data-classification-design.md#shared-between-repositories) (DD-78) do.

## What a source can hold

- **Every file in `rdk/` has to be a policy** (`kind: policy/…`). A new kind of policy can be shared as soon as rdk has it, with nothing to add here.
- **`config.yaml` and `deployments/` are skipped.** `rdk init` writes both, so a source can be made with `rdk init`, and checked with `rdk apply`.
  Anything else in `rdk/` is refused.
- **A named entry needs a value for every type:** `default`, or all of dev, stage and prod. The source can't know which types its users have.
- **A shared default can name only an entry in the same source.** Otherwise it would work in some repositories and fail in others.
- **The names of shared policy files don't clash with yours.** They are shown as `house-rules/functions`.
- **An older rdk may not know a setting that a source uses.** The error then suggests upgrading rdk.

## Fetching, and keeping the copies honest

- **`version` is a tag such as `v1.2.0`.** A branch isn't accepted, as its content changes.
- **Sources are on github.com at first.** A private one is read with your login of `gh`, as `rdk fetch` does for documents.
- **All or nothing.** If one file is wrong, nothing is written.
- **A small record is kept beside the copies:** the repository, version, commit and a hash of each file. `rdk apply` stops if `version` was changed
  without a fetch, or if a copy was edited by hand.
- **On a pull request, the pipeline compares the copies with the tag.** It fails if they differ, because the tag was moved or the copies were
  changed. If it can't read the source, it warns.
- **The pipeline deploys from the committed copies,** so it needs no login for a private source.
- **The weekly run opens an issue when a source has a newer version,** with the steps to take it. It closes the issue
  afterwards. For a private source it only warns that it can't look.

rdk doesn't check what a version number promises. The README suggests a new major version when an existing value changes or goes.

## Rules that a repository can't override

These aren't part of this work. A repository can always remove its shared source, so rdk can't hold it to anything by itself. An audit report, which is
planned and goes to a place outside the repository, may be able to stop a deployment, so it is the better place. This design gives it what it needs:

- A policy with the place for reports can come from a shared source, like any other policy.
- The sources, their versions and the replaced defaults come from one place in the code, so a report can include them.

**Account numbers:** the copies are committed, so a place for reports or alarms with an AWS account number in it would be public in a public
repository. Those designs should let a policy name the place without the number.

## What changes in DD-16

| DD-16 said | Now |
| --- | --- |
| `rdk policy update` | `rdk fetch` |
| `rdk/vendor/<set>/` and `rdk/policy.lock` | `rdk-fetched/<name>/`, with the record in it |
| Warn when a version number promises less than what changed | List what changed, and leave the number to people |
| Shared rules beat the repository's own | Left to the audit report |
| Local defaults beat shared ones, and nothing is fetched by `rdk apply` | The same |

## How part 1 is built

| What | How |
| --- | --- |
| The kind | `internal/kind/externalpolicies`: a schema, and no module. The address is `https://github.com/<owner>/<name>`, with nothing after it. The version is three numbers after a `v`, and no `-rc1` |
| Getting it | One request, for the archive of the tag: `gh api repos/<owner>/<name>/tarball/refs/tags/<version>` first, and then `codeload.github.com` without a login. The limits are 30 seconds and 32 MiB |
| Reading it | `internal/fetch/archive.go`, in memory. At most 256 MiB unpacked, 100 policies, and 256 KiB for each. The commit is in the archive's first header |
| What is refused | Links in `rdk/`, directories but `deployments/`, unsafe paths anywhere, names with other than letters, digits, dots, dashes and underscores, and two names that differ only in capital letters. A link outside `rdk/` is passed over, as everything there is |
| What a copy is | The file as it is, but with Git's line endings. The hash is of that too, as Git can check a file out with others |
| The record | `rdk-fetched/<name>/record.json` |
| Checking a source | `internal/sharedpolicies` and `settings.CheckShared`: `rdk fetch` does it before it writes, and `rdk apply` again, as another version of rdk may have made the copies |
| The order | `internal/settings`. Types are compared, and not keys: a shared `{ default: 30 }` and another source's `{ prod: 365 }` clash for prod |
| What was replaced | `settings.Table.Replaced`: a shared default for a type where the repository's own says another value. The same value counts as followed |
| A tag that moved | If the policies are the same, `rdk fetch --check` warns. If not, it fails. `rdk fetch` takes the new content, and says that the tag moved |
| A file that is not in the record | A warning, and it is not used. `rdk fetch` deletes it |
| The check on a pull request | `check.sh` runs `rdk fetch --check` as it did. `environments.json` lists these definitions too |

## How part 2 is built

| What | How |
| --- | --- |
| The job | `policy-versions`, in `rdk-security.yml`. It can read the repository and write issues, and nothing else. A project without `external-policies` gets neither the job nor its script |
| What it asks about | `policy_sources` in `environments.json`: the name, file, repository and version of each definition, which `rdk apply` writes |
| What is newer | A tag that is exactly `v1.2.0` in form, with a higher number. It reads all pages of tags. Every other tag is passed over |
| The issue | One for all sources, so that a definition that is removed or renamed leaves none behind |
| A repository that GitHub doesn't show it | A warning, and the source is left out. It doesn't keep the issue open |
| No answer from GitHub for another reason | A warning. The issue isn't closed, as it may be about that source |
| The last definition is removed | The job goes too, so a person closes the issue. The issue says so |

## Testing

Part 2 was tried on GitHub on 1 January 2027, with the generated job in a private repository. With a public source, one issue opened, stayed as it was,
changed and closed. A private source gave only a warning.

The live test of part 1 passed on 1 January 2027 (US$0.19). It used a private repository as the source, and a small project in an account for tests with
a dev and a prod environment. A shared size and a shared default arrived in AWS, the repository's own default replaced one, and a new version changed
only what it should. No new permissions were needed.

**Not included:** other git hosts, fetching from a branch, and sharing anything but policies.
