# Backlog

Future features that have been agreed in principle but not designed. Each
entry says why it matters and what it touches; design happens when it is
picked up.

## Requiring account-local buckets by policy

**Why.** Buckets are account-local by default (DD-20), but any definition can opt
out. An organisation can enforce the namespace in AWS with the
`s3:x-amz-bucket-namespace` condition key; `account_local: false` then fails at
apply with `AccessDenied`. A policy (DD-7) could refuse it in `rdk apply`.

**What it touches.** DD-7's policy layer, which does not exist yet.

## ISO-partition regions

**Why.** The environment `region` pattern (`^[a-z]{2}(-gov)?-[a-z]+-[0-9]$`)
rejects the ISO partitions' codes (`us-iso-east-1`, `us-isob-east-1`,
`eu-isoe-west-1`). They are out of scope while rdk targets the standard and
GovCloud partitions.

**What it touches.** The pattern in the environment kind, and the partition
prefixes in value lengths (`arn:aws-iso:s3:::` and similar). Widen both
together if and when ISO support is wanted. A code longer than 14 characters
also needs `naming.MaxRegionLength` raised, which shortens every account-local
bucket's room for a name.

## Narrow the GitHub deploy roles to what each repo uses

**Why.** The apply role is held to its own tagged resources (DD-21), but has
every Lambda, CloudWatch Logs and S3 action on them, the same for every
repository, and both roles read the whole account (`ReadOnlyAccess`). rdk knows
which kinds a repo uses, so it could generate roles that allow only the actions
those kinds' modules need.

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
rather than fail with a raw `AccessDenied`; `RolesVersion` does that only for the
one template every repository shares). Until then a hook in the apply job can
change nothing outside rdk's kinds.

## An IAM path and a permissions boundary for rdk's roles

**Why.** The apply role can create only tagged roles with this environment's
names (DD-21), but it can give one any permissions, more than it has itself, and
act through a Lambda that uses it. So its limits stop mistakes, not deliberate
misuse. A permissions boundary that every such role must carry would close that.
An IAM path, `/rdk/<project>/<env>/`, would also separate names that overlap: the
prefix `acme-dev-*` matches the roles of a project named `acme-dev`, which today
only tags tell apart, and nothing does for `iam:PassRole`.

**What it touches.** The roles stack's template (the boundary policy, and its
conditions on the apply role; a new `RolesVersion`); the naming policy (the
boundary's name); the Lambda module's role. A role's path cannot be changed, so
this **replaces every execution role** already deployed. A connection type that
grants more must add to the boundary. If it leaves out `logs:CreateLogGroup`, it
probably prevents the next entry's problem too.

## A destroyed Lambda's log group can come back

**Why.** After `terraform destroy` of a recently used Lambda, its log group
reappeared with no retention, so it is kept, and paid for, for ever. Probably
late log delivery while the execution role could still create log groups
(`AWSLambdaBasicExecutionRole` allows it); this is unconfirmed.

**What it touches.** The Lambda's role: without `logs:CreateLogGroup` it cannot
happen that way. Nothing has changed that yet. The permissions boundary above
would, and so would an inline policy in place of the managed one. To confirm the
cause, invoke a Lambda repeatedly, destroy it at once, and look for its log group
an hour later, with and without the permission.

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
