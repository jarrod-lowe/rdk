# Locked files in buckets

**Status:** approved on 31 December 2026 (DD-74), and built. It has not been tested in AWS yet. It builds on what a bucket
keeps (`2026-12-29-bucket-retention-design.md`).

A bucket can lock every new file for a number of days, with S3 Object Lock. A named policy gives the mode and the days, by type of
environment. Nothing changes for a bucket that does not ask for it.

```yaml
kind: policy/s3-bucket
name: files
description: How long files are kept, and for how long they are locked
retention:
  keep:
    remove_after_days: { default: never }
    remove_old_versions_after_days: { default: 7, prod: 30 }
lock:
  keep-safe:
    mode: { default: governance }
    days: { default: 1, prod: 30 }
```

```yaml
kind: s3-bucket
name: originals
description: Original mail and its parts
retention_policy: keep
lock_policy: keep-safe
```

| Setting | Values | If left out |
| --- | --- | --- |
| `mode` | `disabled`, `governance` or `compliance` | `disabled` |
| `days` | 1 to 36,500, which is S3's limit | An error wherever the mode locks files |

The default policy is `mode: disabled`. `defaults: { lock: { default: keep-safe } }` locks every bucket of the project, and one bucket can
opt out with an entry of the project's that has `mode: { default: disabled }`. The same word is for one type of environment, as in
`mode: { default: governance, dev: disabled }`.

## Who can delete a locked file for good

| Who | `governance` | `compliance` |
| --- | --- | --- |
| A function | No | No |
| The deploy role | No | No |
| A script or the command line, with every permission | Only if it asks for the bypass | No |
| A person with every permission, in the S3 console | Yes, as the console asks for the bypass by itself | No |

- **A plain delete works, and loses nothing.** S3 hides the file behind a marker. To remove the marker brings the file back.
- **The roles' template refuses the deploy role `s3:BypassGovernanceRetention`.** It had it, with the rest of `s3:*` on the project's buckets. So
  `RolesVersion` goes up.
- **One function that may delete locked files is a later step.** It needs the bypass in its connection and in the permissions boundary, and a bucket in `governance` mode.

## What cannot be undone

- A bucket that has had a lock can never pause its versions.
- A lock that is dropped or made shorter only changes for files that are written afterwards.
- In `compliance` mode nobody can delete a file early, and the bucket cannot be deleted before its last file's days are over.

## What rdk checks

`rdk apply` refuses:

- a lock on a bucket with `versions: false` (`lock-without-versions`);
- an entry whose mode locks files but has no `days` (`policy-entry-incomplete`);
- an entry with `days` that never locks anything, such as when `mode` was forgotten (`policy-entry-unused`).

It warns (`lock-outlasts-retention`) where old versions should go before their lock ends. With 7 days for old versions and a lock of 30, a file that is
deleted on its first day stays for 30 days, and not 7. A file that is removed by its age is an old version first, so the days for old versions
decide for it too. The same goes for a folder with fewer days of its own.

The plan in a pull request warns when a bucket:

- gets a lock, as that is permanent;
- gets `compliance`, or more days in it, with the number;
- loses its lock, gets a shorter one, or goes from `compliance` to `governance`.

## Buckets in use, and links for uploads

- **The lock is added in place.** The bucket is not replaced, and its files stay without a lock.
- **It is for the whole bucket**, as S3 has no default for a folder.
- **Links for uploads should sign a checksum.** S3 refuses an upload to a bucket with a lock that has neither `Content-MD5` nor a checksum, also of a part (seen in the live test). The plan of a new lock warns of it.
- **The profiles of connections stay as they are**, and none can change a file's lock.

## The live test

The project is `r27a1231`, in an account for tests, deployed from a developer's machine. Every lock is one day, the shortest that S3 has as a bucket's default. The checks
do not wait for it to pass.

1. A bucket in use gets a lock in `governance` mode. It is the same bucket. The file from before has no lock, and a new one has.
2. The deploy role with the bypass, and an administrator without it, are refused. A file that is deleted can be brought back.
3. Links for uploads with a checksum, without one, with `If-None-Match`, and in parts.
4. A bucket in `compliance` mode, with one small file: an administrator is refused even with the bypass.
5. An environment of the type prod gets its own number of days.
6. The lock is removed: a new file has none, and the old one keeps it.

An administrator then deletes the locked files with the bypass, and the deploy role deletes the buckets. The bucket in `compliance` mode waits until its day is over.

## Not in this

- A function that may delete locked files.
- Locks for files that are there already, or for one file.
- Legal holds and event holds.
