# What a bucket keeps, and narrower access to it

**Status:** approved and built on 29 December 2026 (DD-36). The live tests below passed the same day. It builds on policies
(`2026-12-27-policies-design.md`) and on connections (`2026-12-21-connections-offers-design.md`).

Every bucket keeps old versions for 30 days, moves larger files to cheaper storage, and refuses plain HTTP. Policies change
how long files are kept and where. A function can be limited to adding files, to one folder, or both.

## What a bucket does by default

| | Default | Changed by |
| --- | --- | --- |
| Versions | On | `versions: false` on the bucket |
| Current files | Never removed | A retention policy |
| Old versions | Removed 30 days after being replaced or deleted | A retention policy |
| Unfinished uploads | Removed after 7 days | Nothing |
| Storage | Intelligent-Tiering from the first day, for files of 128 KB or more | A storage policy |
| Plain HTTP | Refused | Nothing |

Turning versions off on a bucket that had them only pauses them, because S3 has no way back. Versions already kept are still
removed on time.

## Policies

A policy names each choice, and a bucket picks one by name:

```yaml
# rdk/files.yaml
kind: policy/s3-bucket
name: files
description: How long files are kept, and where
retention:
  keep:
    remove_after_days: { default: never }
    remove_old_versions_after_days: { default: 7, prod: 30 }
  ninety-days:
    remove_after_days: { default: 90 }
storage:
  archive:
    class: { default: glacier-instant }
defaults:
  retention: { default: keep }
```

```yaml
# rdk/originals.yaml
kind: s3-bucket
name: originals
description: Original mail and its parts
retention_policy: keep
folders:
  purges: { retention_policy: ninety-days }
```

Each kind of resource has a kind of policy of its own, and says which it accepts. What was `kind: policy` had only settings for
functions, so it is `policy/lambda`, without the level for `lambda`. No project outside rdk's tests used it, so there is no
code to migrate one.

A field that names what a policy has ends in `_policy`, in a definition of any kind. So a function's `size` is now `size_policy`.

- **Values go by type of environment,** as sizes do: `dev`, `stage`, `prod` or `default`. An entry with no value for a type in use
  is refused.
- **The first choice found holds:** the bucket's own, then a policy's `defaults`, then the table above.
- **`never` means that the files are kept.** A bucket's entry that leaves out a setting gets the built-in value from the table.
  A folder's entry gets the bucket's.
- **Storage classes are `intelligent-tiering` and `glacier-instant`.** S3 cannot move a file back from Glacier Instant
  Retrieval, so changing the policy affects only files that have not moved.

### Folders

A folder can have its own retention, but only to remove things sooner than the rest of the bucket. S3 applies both rules and
[the shorter time wins](https://docs.aws.amazon.com/AmazonS3/latest/userguide/lifecycle-conflicts.html), so `rdk apply` refuses
a longer one, in any environment. Storage is for the whole bucket.

A folder inside another gets what that one has, for what it leaves out, and may not keep files longer than it. A folder's name is
fixed text of at most 200 characters: letters, digits, spaces and the punctuation that S3 has no advice against. It has no
slash at either end, and no part that is empty, `.` or `..`.

### When a removed file is really gone

In a bucket with versions, removing a file turns it into an old version first. So its real life is the two numbers added
together, plus a day or so, because S3 runs these rules daily. For files that must be gone in days, use `versions: false`
with `remove_after_days: 3`.

## In Terraform

The bucket's module has rdk's own values as the defaults of its variables. Only what a policy says is in `main.tf.json`, as the
objects `retention`, `storage` and `folders`. A value that differs between environments is in the variables files, as for sizes,
under its whole name:

```json
"settings": { "originals": { "retention.remove_old_versions_after_days": 30 } }
```

Every number is known in the plan, which is where a reviewer sees it. The rules are one set for the bucket and one for each
folder. The removal of the markers that deleted files leave is a rule of its own, as S3 does not take it together with a number
of days.

Everything that is added to a bucket waits for its access by tag (`aws_s3_bucket_abac`), as the deploy role may change it only
then. The module's outputs wait for the versions and the bucket policy, so on the way out whatever writes to the bucket is
removed before its versions are paused.

## Access for functions

A connection can have a `folder`, and a function can list the same bucket more than once:

```yaml
connections:
  originals:
    - { profile: add-only, folder: mail }
    - { profile: read-only, folder: settings }
```

| Profile | Read and list | Add | Replace | Delete |
| --- | --- | --- | --- | --- |
| `read-only` | Yes | No | No | No |
| `add-only` | No | Yes | No | No |
| `write-only` | No | Yes | Yes | Yes |
| `read-write` (default) | Yes | Yes | Yes | Yes |

- **`add-only` needs the header `If-None-Match: *` on each upload.** S3 refuses an upload without it, or one whose name is taken.
  This is [AWS's own pattern](https://docs.aws.amazon.com/AmazonS3/latest/userguide/conditional-writes-enforce.html), and it
  covers large uploads in parts too.
- **With a `folder`, everything is held to it,** listing included. `folder: mail` covers `mail/…` and not `mailbox/…`.
- **Entries add up.** A function has everything that any of its entries allows. The same entry twice is refused.
- **No profile can remove an old version for good.**

The code that turns a profile and folder into permissions (`s3bucket.Statements`) stands alone, for a later use in which the
folder is filled in when the function runs.

**A module of the user's** gets these as one finished policy, `policy_json`, if any statement of the connection has a condition.
Terraform drops an attribute that a variable's type does not list. So with a condition inside `policy_statements`, a module
from before this would make a role that may do more than the connection says, and nothing would show it. Such a module now
fails, as it does not get the statements that it asks for.

## Warnings

| Where | Warns when |
| --- | --- |
| The plan in a pull request | Files or old versions would be removed sooner than now, or versions would be paused |
| `rdk apply` | Files stored in Glacier Instant Retrieval are removed before 90 days, as AWS charges for 90 anyway |

The plan's warning compares, for each folder and for the bucket, the shortest time of all the rules that apply there. A bucket that
is new in the same plan is left out. Values that the plan does not know are said to be so.

For the 90 days, the time as an old version counts, as the file is stored for that long.

## What changes when a project upgrades

- **No bucket is replaced and no file is removed.** Each existing bucket gets versions, the rules above and the refusal of plain
  HTTP.
- **A bucket that has held files becomes harder to delete.** S3 refuses while any old version is left, even if the bucket looks
  empty.
- **A failed delete leaves versions paused.** If a definition is removed while its bucket still holds files, S3 refuses to
  delete it, but Terraform has already paused versions. Putting the definition back turns them on again. The plan already
  warns before any bucket is deleted.
- **No bootstrap is needed.** The deploy roles already have the permissions.
- **Terraform of the user's own that sets one of these on an rdk bucket would clash.** That covers versions, lifecycle rules and
  the bucket policy.

## How it will be tested in AWS

1. An `add-only` function with a folder can add a file there, in one piece and in parts. It is refused a delete, a
   replacement, an upload without the header, and an upload to another folder.
2. A `read-only` function with a folder can list and read there, and nowhere else. This also shows what S3 answers for a
   missing file: it was `404 NoSuchKey`, as for a function that can read the whole bucket.
3. A replaced file still has its old version, and plain HTTP is refused.
4. A bucket deployed by the rdk before this takes the upgrade with its files in place, and the next plan shows no change.
5. The rules are on the real buckets, and S3 gives the right date for a file that a one-day rule removes. The user decided not
   to wait two days to see it go.

## Left for later

- Different storage for one folder. S3 cannot make an exception to the bucket's rule.
- Locked files (since done: DD-74), and deleting old or locked files for good.
