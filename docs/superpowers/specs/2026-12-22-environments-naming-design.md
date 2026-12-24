# Environments and the naming policy

**Status:** implemented on branch `naming-environments` (2026-12-22). Completes DD-11 step 3 after the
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
| Physical name | Decided by the **naming policy**, not by kinds. A kind asks for a name, stating what the name must satisfy; the policy answers. The default policy is described below; a different policy changes the format without changing any kind. |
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

Kinds never build physical names. A kind that needs one **asks the naming
policy**; the policy returns a name, or an error saying why it cannot.

A request has three separate groups of values, each with one job:

| Group | Values | Controls |
| --- | --- | --- |
| **Data** | project, environment (name, type, account, region), resource, qualifier | what the name is made *from* |
| **Shape** | style, global, minimum and maximum length, forbidden affixes | what the name must *look like* |
| **Uniqueness** | namespace | which other names it must *differ from* |

The groups do not reach into each other. In particular, "global" is a shape
value: it asks the policy for a name unique across **everything**, not only
within this repo: other repos, other organisations, and other providers when
rdk supports them. No policy can promise that outright, since a stranger may
choose any string; it must make a collision implausible (the default policy
adds the environment's account id). It has nothing to do with clash detection,
which uses the namespace alone.

The policy knows nothing about resource types. It never sees "bucket", "role"
or "log group", and the same request from two different kinds gets the same
treatment.

```go
// Data: what the name is made from. All generate-time literals.
type NameData struct {
    Project     string      // config name
    Environment Environment // name, type, account, region
    Resource    string      // the definition's logical name
    Qualifier   string      // optional; tells apart two names one resource
                            // needs in the same namespace ("reader", "writer")
}

// Shape: what the name must look like.
type NameShape struct {
    Style     Style    // Flat: lowercase letters, digits, dashes.
                       // Path: "/"-separated segments of those.
    Global    bool     // must be unique across everything, not just this repo
    MinLength int
    MaxLength int
    Forbidden []Affix  // prefixes and suffixes the provider reserves
}

type NameRequest struct {
    Data      NameData
    Shape     NameShape
    Namespace string   // Uniqueness: opaque, only compared
    Tag       string   // For the caller's messages only: never read by the
                       // policy; carried into a Clash to say which request
                       // (for example "function") each side was
}

// A Namer is one naming run: one per rdk apply.
type Namer interface {
    // Name answers one request at once, so a caller can use the name straight
    // away; nothing needs collecting first.
    Name(req NameRequest) (string, error)
    // Clashes is called once, after every request, and reports every pair of
    // equal names in one namespace, sorted, naming both requests.
    Clashes() []Clash
    // RolePath is the IAM path of every role that rdk's Terraform creates in
    // the environment (added 2026-12-24; see "The path of IAM roles").
    RolePath(project string, env Environment) (string, error)
}

type Policy interface {
    NewNamer() Namer
}
```

- **Namespaces carry the whole uniqueness rule.** Two names clash only when
  their namespaces are equal strings. The kind, which knows the provider,
  builds a namespace that includes whatever AWS's own uniqueness depends on:

  | Kind | Label | Namespace (illustrative) |
  | --- | --- | --- |
  | lambda | function | `aws/lambda-function/<account>/<region>` |
  | lambda | execution role | `aws/iam-role/<account>` |
  | lambda | log group | `aws/log-group/<account>/<region>` |
  | s3-bucket | bucket, account-local (the default) | `aws/s3-bucket/<account>/<region>` |
  | s3-bucket | bucket, `account_local: false` | `aws/s3-bucket` |

  So `stage` and `dev` in one account share the role namespace and are
  compared, exactly when AWS would refuse the second. Helpers in one package
  build these strings, so two kinds that create roles produce the same one.
- **Shape per kind:**

  | Kind | Label | Style | Global | Length |
  | --- | --- | --- | --- | --- |
  | lambda | function | Flat | no | 1–64 |
  | lambda | execution role | Flat | no | 1–64 |
  | lambda | log group | Path | no | 1–512 |
  | s3-bucket | bucket, account-local (the default) | Flat | no | 3–63, including the suffix S3 requires, `-<account>-<region>-an` |
  | s3-bucket | bucket, `account_local: false` | Flat | yes | 3–63 |

  The bucket also forbids AWS's reserved affixes (`xn--`, `sthree-`,
  `amzn-s3-demo-`, `-s3alias`, `--ol-s3`, `--x-s3`, `--table-s3`, and, for
  a global name, `-an`, which marks the account regional namespace). See
  `2026-12-24-account-local-buckets-design.md` for account-local names.
- **Qualifiers.** Names in different namespaces may be equal: a Lambda's
  function and role can both be `acme-prod-thumbnailer`. A kind that needs two
  names in one namespace asks with two qualifiers; otherwise they clash.
- **Why an object.** Names are answered one at a time, as each kind needs
  them, and the namer remembers what it has handed out. Clashes are reported
  once at the end rather than on the second request, because "the second"
  depends on the order of requests, and the report must not.
- **Clash handling is the policy's choice**: report it, or make names differ.
  A policy that makes names differ must do it **stably**: the name it gives a
  request may depend only on that request, never on what came before, or
  adding a resource could rename another and replace it. In practice that
  means a hash of the request's own data, never a counter.
- **No silent fixes.** A policy that cannot meet a shape returns an error; it
  never truncates.
- **rdk checks every answer** independently of the policy (style, length,
  affixes, and clashes in each namespace), so a faulty policy produces an
  internal error, not a bad deploy.
- Requests are made for every resource **in every environment** at generate
  time, and each failure is reported with the environment, the resource, the
  label, the name the policy would have produced (when it has one), its length
  and the limit.
- The Lambda's log group stops being `/aws/lambda/<function>`, which the module
  hard-codes today, and comes from the policy like every other name. The module
  already passes it to `logging_config`, and the basic-execution policy allows
  any log group, so nothing else changes in AWS.

### The default policy

The only policy in this slice. Not configurable yet; DD-7's policy layer will
make it replaceable.

| Shape | Name | Example |
| --- | --- | --- |
| Flat | `<project>-<env>-<resource>` | `acme-prod-thumbnailer` |
| Flat, global | `<project>-<env>-<resource>-<account>` | `acme-prod-photos-123456789012` |
| Path | `/<project>/<env>/<resource>` | `/acme/prod/thumbnailer` |

A qualifier, when given, is appended: `-<qualifier>` for Flat, `/<qualifier>`
for Path. The default policy ignores the namespace when building names, and
uses environment type and region not at all.

The path of an environment's IAM roles is `/rdk/<project>/<env>/`, for example
`/rdk/acme/prod/`.

The account id is added for global names because the project, environment and
resource names are only unique within this repo, while no one else can own
resources in this account. A future provider's environments will carry their
own identifier, and the default policy will use that instead.

The default policy **reports** clashes and never renames. Parts are joined with
`-` and may contain `-`, so different definitions can collide: environment
`prod` with resource `eu-api`, and environment `prod-eu` with resource `api`,
both give `acme-prod-eu-api`; resource `photos-reader` and resource `photos`
with qualifier `reader` likewise. That is allowed and reported as `name-clash`
(the user's to fix, by renaming one). Only a clash between two requests from
the **same resource in the same environment** is an rdk bug (a kind asked twice
in one namespace without qualifiers), reported as internal.

The default policy also checks its data before building: the project,
environment name and resource must be non-empty and Flat (so a `/` in one
cannot pass as a path separator), as must the qualifier when given and, for a
global name, the account.

What this means for logical name lengths under the default policy:

| Kind and label | Limit | Room for the resource name, worst case |
| --- | --- | --- |
| lambda function, role | 64 | 64 − 20 − 8 − 2 = 34; the kind's own cap of 32 is lower |
| lambda log group | 512 | ample |
| s3-bucket bucket, account-local (the default) | 63 | 63 − 31 (the suffix, with the longest region) − 20 − 8 − 2 = **2** |
| s3-bucket bucket, `account_local: false` | 63 | 63 − 20 − 8 − 12 − 3 = **20** |

These are worst cases. rdk asks with the real project and environment names, so
most repos have more room.

### The path of IAM roles

**Added 2026-12-24, by the user's decision** (DD-22;
`2026-12-25-execution-role-boundary-design.md`). The IAM path of every role that
rdk's Terraform creates, for any kind, is the policy's to decide, like a physical
name. Nothing else in rdk builds one. The plan and apply roles are not in it.

It is a method of its own and not a name request, because it belongs to an
environment and not to a resource, and because permissions are built on it: what
matters is not that two paths differ but that neither holds the other. The policy
is told the project and the environment's name and type. It is not told the
account or region, as the path is the same in every deployment.

rdk checks the answer. It must begin and end with `/`, be at most 128 characters,
have only letters, digits and `+=,.@_-` between slashes, not be `/`, and not be
under a path that AWS keeps. No environment's path may be, or begin, another's.
rdk also asks for another project's path, and refuses a policy that gives an
overlapping one. It cannot see the real projects that share an account. A bad
answer is an `internal` error, since the policy is at fault; a policy that
returns an error gives `name-not-possible`.

rdk also checks that each deployed resource's name begins with
`<project>-<env>-` (`/<project>/<env>/` for a Path name), because the roles
stack's permissions are written for those (`docs/backlog.md`).

The permissions boundary of those roles is an ordinary name request (Flat, 1–128,
namespace `aws/iam-policy/<account>`).

With no environments, no names are requested, and the `no-environments`
warning says nothing can be deployed yet.

## How Terraform receives the environment

```text
rdk-managed/terraform/
  main.tf.json              module calls; each name input =
                            var.names["photos"]["name"]
  variables.tf.json         variable "environment", variable "names"
  providers.tf.json         provider "aws" { region, allowed_account_ids }
  environments/
    stage.tfvars.json       { environment: {name, type, account, region},
    prod.tfvars.json          names: {photos: {name: "acme-prod-…"}, …} }
```

- The inputs a module call takes from `var.names` come from the kind's
  `NameInputs()`, which is the same in every environment (a module call cannot
  differ per environment) and needs no environment, so it works when none is
  defined. A test per kind checks it against `NameNeeds`. A name input that the
  kind's `ModuleCall` also sets is an internal error.
- Every environment definition gets a file, even one with no named resource.
- Module **labels** stay logical (`module.photos`), so Terraform addresses do
  not depend on the environment (DD-1).
- The **names map is computed by rdk** and written into each environment's
  file. Terraform only looks names up; it never builds them. The rule lives in
  one place, is checked at generate time, and appears literally in the file a
  reviewer reads.
- `allowed_account_ids = [var.environment.account]` makes applying one
  environment's file with another account's credentials fail before any change.
- State: one root deployed many times needs one state per environment. Until
  bootstrap (DD-15) and the pipeline (step 4) bring the S3 backend, the root
  declares a **local backend** with `path = "../../.rdk/state/default.tfstate"`
  and `workspace_dir = "../../.rdk/state"` (Terraform resolves both against its
  working directory, `rdk-managed/terraform`). Each environment's workspace
  state is then `.rdk/state/<env>/terraform.tfstate`, outside `rdk-managed/`
  (which every apply replaces) and out of git (`.rdk/` ignores itself). Without
  this, hand-run state would sit in the managed dir and the next `rdk apply`
  would delete it. As a safeguard, `rdk apply` refuses with
  `state-in-managed-dir`, before writing anything, if `terraform.tfstate*` or
  `terraform.tfstate.d/` exists there, and the hint gives the `mv` commands:
  rdk never deletes state. The S3 backend replaces the local one.
- `required_version = ">= 1.4"`, for `terraform workspace select -or-create`.
- **Workspace guard.** A `terraform_data.workspace_guard` resource has a
  `lifecycle` precondition that `terraform.workspace == var.environment.name`.
  A precondition fails the plan (a `check` block would only warn), so one
  environment's variables file cannot be applied in another's workspace and
  write its names into the wrong state.

## Effect on connections

A connected value that is a physical name now varies by environment. The
Terraform reference does not change (`${module.photos.name}`), but its length
does, and `ValueLength` already describes a range: the S3 offer reports
`Between(shortest, longest)` over the declared environments (and, for a name
that holds the region, the shortest and longest region codes), and the Lambda's
4 KB check uses it unchanged. With no environments there is no physical name
and the policy is opaque, so there is no formula to take bounds from: the offer
reports only a lower bound (the definition's own name length, and the ARN
prefix on top), and the Lambda's check warns that it cannot be sure
(`environment-size-unchecked`) rather than guessing.

The offer therefore needs the naming policy's answers for its target. `Effects`
gains an argument carrying the target's physical primary names (its `name`
input in each environment that has one, sorted), as the policy returned them,
so the offer never builds or guesses a name. Only the primary name: an offer
describes the values it delivers, which are that name and values derived from
it, not a secondary name such as a role or log group.

Naming can fail for a target in some environment. There is no global switch
for that: the failure is per target. `Effects` receives the target's primary
names with an empty entry for each environment where it has none, and the offer
then reports lengths with no known maximum and only the bucket shape's minimum
(3 characters; ARN prefix on top), since an opaque policy may abbreviate. The
same minimum is used when there are no environments. The consumer's size check
always runs: a "will exceed" error stands on the lower bound, and a "could
exceed" error on the known ranges. Only the `environment-size-unchecked`
warning is held back, for a consumer with an unnamed target, because the naming
error already says why the maximum is unknown. With no environments at all
`apply` drops that warning too, as `no-environments` covers it. Resolution
errors are reported with the naming errors in one set.

## Generated README

- An **Environments** section: name, type, account, region, description.
- Each resource lists its physical names per environment, with their labels.
- A **Deploying by hand** section: the `terraform workspace` and
  `-var-file` commands per environment, until the pipeline exists.
- With no environment, the Environments section is one line and an example.

Account ids appear in the README. They are identifiers, not secrets (AWS's own
guidance), and they are already in the committed variables files.

## New and changed diagnostics

| Code | When |
| --- | --- |
| `no-environments` (warning) | No `kind: environment` definition exists. |
| `number-not-string` | `account` was written as a YAML number. |
| `name-not-possible` | The naming policy cannot produce a name meeting a kind's request in some environment; one diagnostic per resource, label and environment. |
| `name-clash` | Two physical names are equal in one namespace; names both requests (resource, label, environment) and suggests renaming one. Between different resources or environments it is the user's; between two requests of one resource in one environment it is an internal error. |
| `field-bad-format` | A string field with a fixed shape (the account's 12 digits, the region code) does not match it. The message says what is accepted. |

Bad `type` and name length use the existing field errors
(`field-not-in-choices`, `string-too-long`). `number-not-string` is generic: any
string field that is flagged to reject numbers reports it, and `account` is
the first.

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
