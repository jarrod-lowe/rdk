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
- **The S3 module:** the AWS provider supports it from version 6.37 with
  `bucket_namespace = "account-regional"` on `aws_s3_bucket` (the pin is
  exactly `6.75.0` today, so it already qualifies). Bootstrap's state bucket already uses
  the namespace, through CloudFormation's `BucketNamespace`.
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

**Scope, agreed.** Restrict the roles to the services and actions of the kinds
rdk understands, and let a definition declare additional permissions for what
rdk does not model. That second part belongs with generic Terraform support
(the `kind: terraform` escape hatch, DD-5), whose modules can create anything:
the narrowing lands in the same PR as generic Terraform support, so the escape
hatch is never blocked by a role that cannot deploy it.

**What it touches.** The roles stack's template (bootstrap is CloudFormation);
an action list per kind kept beside each kind's module; a definition field for
extra permissions (validated, and shown in the README, since it widens the
deploy role); and re-bootstrap when a repo starts using a new kind or adds
permissions (the pipeline should detect a role that is too narrow and say so,
rather than fail with a raw `AccessDenied`).

## Tag conditions on the apply role

**Why.** The apply role is broad. Tag conditions would bound it without
listing actions: everything the repo creates **must** carry rdk's tags (for
example `rdk:project` and `rdk:environment`, set by the generated provider's
`default_tags`), and the role may modify or delete only resources carrying this
repo's and this environment's tags (`aws:RequestTag`, `aws:ResourceTag`,
`aws:TagKeys` conditions).

**What it touches.** The roles stack's template; the generated provider's
`default_tags`; services or actions that do not support tag conditions, which
need explicit, documented exceptions. Agreed as a separate PR after the
deployment step (bootstrap and pipeline).

## Drop the plan role's lock-file permissions

**Why.** Plans run with `-lock=false` so that a pull request's plan never waits
on, or blocks, an apply. The plan role's permissions to write and delete the
state's lock file are therefore unused.

**What it touches.** The roles stack's template. Drop the permissions at the
next roles-template change: narrowing them alone would make every account
re-bootstrap.

## Deployment data: what is left

Separating per-deployment data from the shared definitions is done (DD-19; spec:
`docs/superpowers/specs/2026-12-24-deployment-data-design.md`). Deferred from it:

- **An instance name**, a suffix for role names and state keys, so two copies can
  share one AWS account. Until then `deployment-account-shared` refuses it.
- **Option D**, deployment values that reference GitHub variables, for anyone who
  wants account numbers out of git. It would sit on top of the deployment file.
- **A region override** in the definitions, for a kind that needs a fixed region
  (a CloudFront certificate in `us-east-1` is the kind's own requirement, not the
  environment's); it is not needed until such a kind exists.
- **Hosts other than github.com.** GitHub Enterprise Server's OIDC issuer differs
  from the account stack's provider, `gitremote` recognises only github.com and
  `gh` needs the host; `rdk apply` refuses such a file with
  `deployment-host-unsupported`.

## Role names are hard-coded in the scripts

`deployment_roles_bad` in the pipeline's `lib.sh` and the VALIDATE step of
`bootstrap.sh` hard-code the role names `<project>-<env>-rdk-plan` and
`-apply`, while the Go side takes them from the naming policy. A replaceable
naming policy would need the names passed in to the scripts (for example in
`environments.json`) instead.

## Check the pipeline's Terraform download

The AWS provider is checked against hashes rdk ships
(`rdk-managed/terraform/.terraform.lock.hcl`), but Terraform itself is pinned
only by version: `setup-terraform` downloads it without checking a hash, so a
substituted release would be run with the deploy role's credentials.

**What it touches.** The pipeline's plan and apply actions: verify the download
against a hash held in Go beside `TerraformVersion`, or against HashiCorp's
signed SHA256SUMS.

## OpenTofu as an option

**Why.** The generated Terraform is valid for OpenTofu too (rdk's CI validates it
with `tofu`), but a repo can only be deployed with Terraform. Someone who prefers
OpenTofu has to give up the provider check: the generated lock file covers only
`registry.terraform.io`, so `tofu init -lockfile=readonly` refuses it, and a
plain `tofu init` rewrites the entry for `registry.opentofu.org` and drops rdk's
hashes.

**What it touches.**

- **The lock file:** OpenTofu's registry serves its own builds of the provider,
  so it needs its own hashes, held beside `awsProviderHashes` and raised with
  them.
- **The pipeline:** its actions install Terraform with `setup-terraform`, and
  its scripts call `terraform`; so do the README's by-hand commands.
- **rdk's CI:** it runs `tofu init` without the lock check today, and would run
  it with the check, as it does for Terraform.

**Open question.** How a repo chooses. One lock file cannot serve both tools:
given an entry for each registry, the read-only init of each (Terraform 1.17.3,
OpenTofu 1.13.13) fails with "Provider dependency changes detected". So it is
likely one choice of tool for the repo, in its definitions, which decides the
lock file, the pipeline and the README together.
