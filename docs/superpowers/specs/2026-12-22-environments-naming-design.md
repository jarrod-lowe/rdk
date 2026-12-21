# Environments and the naming policy

**Status:** draft 2026-12-22, for review. Completes DD-11 step 3 after the
connections slice.

## Problem

`rdk apply` generates one Terraform root, and every resource's physical name is
its logical name: the bucket `photos` is created as an S3 bucket called
`photos`. That has three consequences:

- **Only one environment can exist.** Deploying the same root to a second
  account creates a second Lambda called `thumbnailer`, which is fine, and a
  second bucket called `photos`, which is not: S3 bucket names are global
  across every AWS account.
- **Common names collide with strangers.** Any other AWS customer can already
  own `photos`.
- **Provider rules are unchecked.** DD-7's residual risk: a bucket named `a`
  passes rdk and fails at deploy time. DD-7 says the naming policy must own
  this check, because the policy owns the mapping from logical to physical
  name.

The two halves depend on each other. Naming needs the environment to make
names unique, and a second environment cannot be deployed until names differ.
So they are designed together.

## Decisions taken in review

| Question | Decision |
| --- | --- |
| Where environments are declared | One definition file each, `kind: environment`, flat in `rdk/` beside the resources. |
| Name space | Shared with resources: an environment and a resource cannot have the same name. |
| Environment name | The resource-name rule, at most **8** characters (`prod`, `stage`, `dev`, `sandbox`). |
| Environment type | A closed set: `development`, `stage`, `production`. It drives policy resolution and, later, pipeline gating. Labels are deferred until a policy needs them. |
| Physical name | `<project>-<env>-<name>`; for an S3 bucket, `<project>-<env>-<name>-<account>`. |
| How Terraform gets the environment | One root. rdk generates a variables file per environment; the provider refuses any other account. |
| No environments | `rdk apply` still generates everything, with a warning. `rdk init` does not seed one, because it cannot know the account. |

## The definition

```yaml
# rdk/stage.yaml
kind: environment
name: stage
description: Pre-production; deploys on merge
type: stage
account: "123456789012"
region: ap-southeast-2
```

| Field | Rule |
| --- | --- |
| `name` | Resource-name rule, 1–8 characters. |
| `description` | Required, as for every definition. |
| `type` | `development`, `stage` or `production`. |
| `account` | Exactly 12 digits, as a **string**. YAML reads an unquoted `012345678901` as a number and drops the leading zero, so a number is an error whose hint shows the quoted form. |
| `region` | An AWS region code, checked by pattern (`^[a-z]{2}(-gov)?-[a-z]+-[0-9]$`) rather than a list, so new regions work without an rdk release. |

`environment` is a kind that is not a `Resource`, like `config`: it is never a
module call, never vendored, and cannot be connected to or from. The
`connections` field on it is the existing `connections-not-accepted` error.

Two environments may share an account and region: their names still differ.

## The naming policy

The naming policy is a Go function at generate time, not a Terraform
expression. For each environment and each resource it computes the physical
name from values that are all literals (`KnownAt` generate time): the project
name, the environment name, the resource name and the account id.

| Kind | Physical name | AWS limit | Longest legal logical name |
| --- | --- | --- | --- |
| lambda (function, role, log group) | `<project>-<env>-<name>` | 64 | 32, the kind's own cap: 20 + 1 + 8 + 1 + 32 = 62 |
| s3-bucket | `<project>-<env>-<name>-<account>` | 3–63 | 63 − (project + env + account + 3 dashes); at worst 63 − 43 = **20** |

The policy owns the provider rules (DD-7). Each kind declares its physical
limits and forbidden forms; the policy checks every resource **in every
environment** and reports each failure with the environment, the resource, the
physical name, its length and the limit. For S3 that is the length and AWS's
reserved prefixes and suffixes (`xn--`, `sthree-`, `amzn-s3-demo-`, `-s3alias`,
`--ol-s3`, `--x-s3`, `--table-s3`). Our character rule already excludes upper
case, dots and IP-address forms.

With no environments, nothing is checked against provider rules, and the
`no-environments` warning says nothing can be deployed yet.

## How Terraform receives the environment

```text
rdk-managed/terraform/
  main.tf.json              module calls; name = var.names["photos"]
  variables.tf.json         variable "environment", variable "names"
  providers.tf.json         provider "aws" { region, allowed_account_ids }
  environments/
    stage.tfvars.json       { environment: {name, type, account, region},
    prod.tfvars.json          names: {photos: "acme-prod-photos-1234…", …} }
```

- Module **labels** stay logical (`module.photos`), so Terraform addresses do
  not depend on the environment (DD-1).
- The **names map is computed by rdk** and written into each environment's
  file. Terraform only looks names up; it never builds them. The rule lives in
  one place, is checked at generate time, and appears literally in the file a
  reviewer reads.
- `allowed_account_ids = [var.environment.account]` makes applying one
  environment's file with another account's credentials fail before any change.
- State: one root deployed many times needs one state per environment. The
  backend comes with bootstrap (DD-15) and the pipeline (step 4). Until then a
  person deploys by hand with a workspace or `-state` per environment; the
  generated README says how.

## Effect on connections

A connected value that is a physical name now varies by environment. The
Terraform reference does not change (`${module.photos.name}`), but its length
does, and `ValueLength` already describes a range: the S3 offer reports
`Between(shortest, longest)` over the declared environments, and the Lambda's
4 KB check uses it unchanged. With no environments, the offer uses the bounds
of the formula itself (environment 1–8 characters, account 12).

The offer therefore needs the naming policy's answer for its target. `Effects`
gains an argument carrying the target's physical-name lengths, so the offer
never computes names itself.

## Generated README

- An **Environments** section: name, type, account, region, description.
- Each resource lists its physical name per environment.

Account ids appear in the README. They are identifiers, not secrets (AWS's own
guidance), and they are already in the committed variables files.

## New and changed diagnostics

| Code | When |
| --- | --- |
| `no-environments` (warning) | No `kind: environment` definition exists. |
| `account-not-string` | `account` was written as a YAML number. |
| `physical-name-invalid` | A resource's physical name breaks its provider's rule in some environment; one diagnostic per resource and environment. |

Bad `type`, `region` or name length use the existing field errors.

## Changes to existing decisions

- **DD-7:** the residual "provider naming rules are unvalidated until the
  policy exists" is closed by this design.
- **DD-9:** environments exist and are declared; the graph is identical in
  each by construction, because there is one root.
- **DD-11 step 3:** complete once this lands.
- **goal.md "Environments":** type is a closed set; labels deferred.

## Verification

In the sandbox account: two environments, `dev` (development) and `stage`
(stage), both in the same account and region. Apply both by hand with
separate workspaces; both stacks coexist, each Lambda lists its own bucket, and
`terraform plan` is empty for each afterwards. Applying `dev`'s variables in a
workspace whose credentials name a different account is refused by the
provider. Then destroy both and clean up.

## Out of scope

- Backend configuration, bootstrap and the pipeline (step 4, DD-8, DD-15).
- Policies, feature flags and selectors (DD-7, DD-9).
- Per-environment settings on resources: by DD-9, those arrive through
  policies.
- Renaming an environment or project after deploying: it replaces every
  resource. A later `rdk` check should warn; recorded here as known.
