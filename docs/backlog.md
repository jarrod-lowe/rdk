# Backlog

Future features that have been agreed in principle but not designed. Each
entry says why it matters and what it touches; design happens when it is
picked up.

## Account-local S3 buckets, probably as the default

**Why.** Since March 2026, S3 offers *account regional namespaces*: a bucket
named `<name>-<account>-<region>-an` can be created only by that account, so
no stranger can take the name, and buckets no longer compete in the global
namespace. That is a better default than a globally unique name that anyone
could squat on first.

**What it touches.**

- **Naming policy** (`docs/superpowers/specs/2026-12-22-environments-naming-design.md`):
  the bucket's request is no longer `Global`, and its namespace becomes
  per account and region. The `-<account>-<region>-an` suffix is required by
  AWS, not chosen by a policy, so it is the S3 kind's to add: it asks the
  policy for a name with the suffix's length taken off `MaxLength`, then
  appends the suffix. The suffix counts towards the 63 characters.
- **The S3 module:** check how the AWS Terraform provider creates a bucket in
  the account regional namespace (an argument, or only the name), and whether
  regional endpoints are needed.
- **Availability:** not every region offers it (AWS's pages disagree on which);
  decide what happens in an environment whose region does not, likely falling
  back to a global name with a warning.
- **Existing buckets cannot be renamed** into the namespace: changing the
  default replaces buckets that already exist, so it must arrive with a pin
  (DD-7's improved defaults) or before anyone deploys.
- **Enforcement:** an organisation can require it with the
  `s3:x-amz-bucket-namespace` condition key; a future policy could mandate it.

Sources: [AWS announcement](https://aws.amazon.com/about-aws/whats-new/2026/03/amazon-s3-account-regional-namespaces),
[S3 user guide: namespaces for general purpose buckets](https://docs.aws.amazon.com/AmazonS3/latest/userguide/gpbucketnamespaces.html).

## ISO-partition regions

**Why.** The environment `region` pattern (`^[a-z]{2}(-gov)?-[a-z]+-[0-9]$`)
rejects the ISO partitions' codes (`us-iso-east-1`, `us-isob-east-1`,
`eu-isoe-west-1`). They are out of scope while rdk targets the standard and
GovCloud partitions.

**What it touches.** The pattern in the environment kind, and the partition
prefixes in value lengths (`arn:aws-iso:s3:::` and similar). Widen both
together if and when ISO support is wanted.

## Narrow the GitHub deploy roles to what each repo uses

**Why.** Bootstrap's per-repo apply role starts broad (DD-15: "a broad deploy
policy, documented as such"), and the plan role is read-only across the
account. rdk knows which kinds a repo uses, so it could generate roles that
allow only the actions those kinds' modules need, on resources named by the
repo's naming policy.

**What it touches.** The roles stack's template (bootstrap is CloudFormation),
an action list per kind kept beside each kind's module, and re-bootstrap when a
repo starts using a new kind (the pipeline should detect a role that is too
narrow and say so, rather than fail with a raw `AccessDenied`).
