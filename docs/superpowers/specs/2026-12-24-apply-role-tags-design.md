# Tag conditions on the apply role

**Status:** decided (2026-12-24), implemented and tested in AWS. The path and the
boundary that it leaves out were added since: see DD-22 and
`2026-12-25-execution-role-boundary-design.md`, which replaces what is said here
about roles, the statements and their size, `RolesVersion`, adopting untagged resources (now possible only for
buckets) and the log group that came back.
Picks up the backlog items "Tag conditions on the apply role", "Drop the plan
role's lock-file permissions" and "Role names are hard-coded in the scripts".
Builds on bootstrap (DD-15, `2026-12-22-deployment-design.md`), deployment data
(DD-19) and account-local buckets (DD-20). Recorded as DD-21.

**What was decided** (the first three by the user):

- `AdministratorAccess` goes; `ReadOnlyAccess` and a scoped policy replace it.
  Hooks in the apply job lose administrator access with it.
- An IAM path for rdk's roles and a permissions boundary are **left for later**,
  and are in the backlog. So the limits here stop mistakes, not deliberate
  misuse: the role can still give a role it creates more power than itself.
- Nothing deployed needs upgrading, so there is no migration support.
- Access control by tag is on for every bucket, with no option.
- An apply with roles that are too old fails before Terraform runs.

## Problem

The apply role has `AdministratorAccess` minus a few denials. A mistake in one
repository, or code run in its deploy job, can change anything in the account,
including resources of other projects and of nobody's project. It can also
undo its own limits: create a role that has none, or update the CloudFormation
stack that defines it, which `guard-rdk` does not deny.

The aim: everything rdk creates carries `rdk:project` and `rdk:environment`;
the apply role can create only with those tags, and can change or delete only
what already carries them. It is protection against mistakes.

## Design in brief

1. The generated provider sets both tags with `default_tags`.
2. The apply role loses `AdministratorAccess`. It gets `ReadOnlyAccess` and an
   inline policy that **allows** the services of rdk's kinds, on resources with
   this project's and environment's tags. Explicit denials stay as a second
   layer.
3. S3 honours bucket tags only after attribute-based access control (ABAC) is
   turned on for the bucket, so the bucket module turns it on. Five actions
   before and after that are limited by name.
4. Roles are held to a name prefix and tags; passing one, to the prefix and to
   Lambda. rdk's own two roles match both, so an explicit denial protects them.
5. The plan role loses its unused lock-file permissions.
6. The pipeline refuses to apply with a roles stack too old for the Terraform.

## What AWS supports

From the [service reference][sar-s3] ([lambda][sar-lambda], [iam][sar-iam],
[logs][sar-logs]), read 2026-12-24. "Request tags" means `aws:RequestTag` and
`aws:TagKeys`; "resource tags" means `aws:ResourceTag`.

| Action | Used for | Request tags | Resource tags | So |
| --- | --- | --- | --- | --- |
| `s3:CreateBucket` | create | yes | nothing exists yet | tags required, and own name |
| `s3:TagResource` | create, tag change | yes | once ABAC is on | **exception: own name**; wrong project or environment tags denied |
| `s3:UntagResource` | tag removal | keys only | once ABAC is on | own tags; rdk's keys denied |
| `s3:PutBucketTagging` (also authorises `DeleteBucketTagging`) | provider's fallback | **no** | once ABAC is on | **denied** |
| `s3:PutBucketAbac` | create, destroy | no | once ABAC is on | **exception: own name** |
| `s3:PutBucketPublicAccessBlock` | create, update | no | once ABAC is on | **exception: own name** |
| `s3:DeleteBucket` | destroy | no | once ABAC is on | **exception: own name** |
| other bucket and object writes | later features | no | once ABAC is on | own tags and name |
| `lambda:CreateFunction` | create | yes | nothing exists yet | tags required, and own name |
| `lambda:TagResource` / `UntagResource` | tag change | yes / keys only | yes | own name; request tags required, or own tags; removal: own tags, rdk's keys denied |
| `lambda:UpdateFunctionCode`, `UpdateFunctionConfiguration`, `DeleteFunction` | update, destroy | no | yes | own tags and name |
| `lambda:GetLayerVersion` | the ADOT layer, another account's | no | no | read: `ReadOnlyAccess` |
| `logs:CreateLogGroup` | create | yes | nothing exists yet | tags required, and own name |
| `logs:TagResource` / `UntagResource` (and the older `TagLogGroup`, `UntagLogGroup`) | tag change | yes / keys only | yes | as Lambda's; the older `TagLogGroup` only on own tags |
| `logs:PutRetentionPolicy`, `DeleteLogGroup` | create, update, destroy | no | yes | own tags and name |
| `iam:CreateRole` | create | yes | nothing exists yet | tags required, and own name |
| `iam:TagRole` / `UntagRole` | create, tag change | yes / keys only | yes | as Lambda's |
| `iam:PutRolePolicy`, `AttachRolePolicy`, `UpdateAssumeRolePolicy` | create, update | no | yes | own tags and name |
| `iam:DeleteRolePolicy`, `DetachRolePolicy`, `UpdateRole`, `UpdateRoleDescription`, `DeleteRole` | update, destroy | no | yes | own tags and name |
| `iam:PassRole` | create, update function | no | **no** | **exception: own name**, and only to Lambda |
| `s3:GetObject`, `PutObject`, `DeleteObject` on state | every run | no | not on the state bucket | **exception: exact keys** |
| all reads | refresh | mostly no | varies | `ReadOnlyAccess` |

`iam:PassRole` is the one that surprises: AWS says a tag condition on it does
[not have reliable results][passrole].

### S3's tag conditions

| Fact | Source |
| --- | --- |
| Off by default on general purpose buckets. Until `PutBucketAbac` enables it on a bucket, `aws:ResourceTag` and `s3:BucketTag` never match there. | [Enabling ABAC][abac] |
| Once on, the bucket's tags apply to actions on its objects too. | [Service reference][sar-s3] (the object resource has the keys) |
| Once on, `PutBucketTagging` and `DeleteBucketTagging` stop working; `TagResource` and `UntagResource` replace them. | [Enabling ABAC][abac] |
| Tags can be sent, and required, in `CreateBucket`. The caller also needs `s3:TagResource`. | [Announcement][abac-new], [CreateBucket][createbucket] |
| Available in all regions, at no cost. | [Announcement][abac-new] |

## What the provider does (6.75.0)

| Behaviour | Consequence |
| --- | --- |
| `aws_s3_bucket` sends its tags in `CreateBucket`. If that fails for want of `s3:TagResource`, it **retries with no tags** and tags the bucket afterwards. | The tag condition is on `CreateBucket` itself, so the retry is refused and no untagged bucket is left. |
| On a tag change it calls `TagResource`, and falls back to `PutBucketTagging` when denied. | `PutBucketTagging` cannot be checked, so it is denied. |
| Tag updates send only the **changed** tags. | Tagging one's own resource cannot demand rdk's tags in the request. It is allowed, and a separate denial stops a *wrong* rdk tag. |
| After `CreateLogGroup` it calls `PutRetentionPolicy`, and retries only the error "no identity-based policy allows". | The tag condition must be on an **Allow**. An explicit Deny gives another message and the first delay in tag propagation fails the apply. |
| `aws_iam_role` sends its tags in `CreateRole`. `PutRolePolicy` and `AttachRolePolicy` do not retry an access denial. | A new role's tags may not be visible at once. See "Not confirmed". |
| Destroying `aws_s3_bucket_abac` turns ABAC off, before the bucket itself is deleted. It has no `skip_destroy`. | `DeleteBucket` cannot depend on tags. |
| `default_tags` can be overridden by a resource's own `tags`. | A test checks that no module sets an `rdk:` tag. The role would refuse a wrong one anyway. |

## Tags

`providersDoc` gains:

```hcl
default_tags {
  tags = {
    "rdk:project"     = "acme"                    # written by rdk
    "rdk:environment" = "${var.environment.name}"
  }
}
```

The roles and the state bucket's policy already use these two keys. A function's
execution role now carries them as well, so the state bucket's policy starts to
apply to it; that only restricts it further.

## The apply role

### Why replace AdministratorAccess

| Option | Result |
| --- | --- |
| **Allow by tag, per service (recommended)** | Fails closed: a service rdk has no kind for is refused. |
| Keep `AdministratorAccess` and add denials by tag | Fails open wherever a service has no tag support, and "deny unless tagged" then breaks what it should allow. Explicit denials defeat the provider's retry on log groups. |
| `Allow *` on condition of the tags | Any service's tagging action could adopt any untagged resource in the account, and then change it. |

This is not the backlog's action narrowing. The role still has `lambda:*`,
`logs:*` and `s3:*` on what it owns, for every repository alike.

### Statements

Two inline policies, `deploy-rdk` and `guard-rdk`. "Own name" is
`<project>-<env>-*` for functions, buckets and roles, and `/<project>/<env>/*`
for log groups. A test holds the default naming policy to these shapes.

| Allow | On | Condition |
| --- | --- | --- |
| `lambda:CreateFunction`, `logs:CreateLogGroup`, `s3:CreateBucket`, `lambda:TagResource`, `logs:TagResource` | own name | both request tags right; resource tags right **if present** |
| `lambda:*`, `logs:*`, `s3:*` | own name | both resource tags right |
| `s3:PutBucketAbac`, `s3:PutBucketPublicAccessBlock`, `s3:DeleteBucket`, `s3:TagResource` | own name | resource tags right **if present** |
| `iam:CreateRole` | own name | both request tags |
| `iam:TagRole` | own name | both request tags; resource tags right **if present** |
| `iam:PutRolePolicy`, `AttachRolePolicy`, `UpdateAssumeRolePolicy`, `TagRole`, `UntagRole`, `UpdateRole`, `UpdateRoleDescription`, `DeleteRole`, `DeleteRolePolicy`, `DetachRolePolicy` | own name | both resource tags |
| `iam:PassRole` | own name | `iam:PassedToService` is `lambda.amazonaws.com` |
| `s3:GetObject`, `s3:PutObject` | own state file and its lock | |
| `s3:DeleteObject` | own lock file | |

| Deny | On |
| --- | --- |
| everything except `s3:Get*`, `s3:List*`, `s3:PutObject`, `s3:DeleteObject` | the state bucket |
| every IAM write, and `iam:PassRole` | the plan role and the apply role of this environment |
| every change to a stack | every CloudFormation stack in the account |
| every change | the GitHub OIDC provider |
| tagging with an `rdk:project` that is present and wrong; the same for `rdk:environment` | everything |
| removing either tag | everything |
| `s3:PutBucketTagging` | everything |

Nothing allows a write to CloudFormation, or to IAM users, groups, policies or
instance profiles, and the denial on stacks closes the way round through the
bootstrap stacks whatever else the role is given. It covers every stack, because
the roles template does not know the account stack's name and rdk's pipeline
deploys none.

"If present" is `StringEqualsIfExists`: a missing tag passes and a wrong one
does not. It is what lets the exceptions work before a bucket's tags count
while still refusing another project's bucket.

Traps for whoever writes the YAML:

- Two keys in one `StringNotEquals` are ANDed, so a Deny on "either tag wrong"
  needs [one statement for each key][multikey].
- `StringNotEquals` is true when the key is missing. "Present and wrong" also
  needs `"Null": {key: "false"}`. Unquoted, `Null` is YAML's null, and cfn-lint
  reports only "Null key".
- IAM role tag keys ignore case, so the Deny on tag removal uses
  `ForAnyValue:StringEqualsIgnoreCase`.
- `*:TagResource` is not a valid action; list each service's.

### Size

With the longest project, environment, state bucket and partition names (a test
keeps both under these limits, with room to spare):

| | Characters | Limit |
| --- | --- | --- |
| `deploy-rdk` and `guard-rdk` together | about 5,700 | [10,240][quotas] for a role's inline policies, whitespace not counted |
| `roles.yaml`, comments included | about 17,500 bytes | [51,200][cfnquotas] for a template sent inline |

There is room for a few more kinds. After that, services move into a managed
policy of their own.

## What is left out: the path and the boundary

Tags do not stop escalation. The apply role can create a correctly tagged role,
give it an administrator policy, pass it to a Lambda and invoke that. Denying
particular policies does not help, as an inline policy can say anything. Two
things together would stop it, and are in the backlog as one item:

- **A permissions boundary** on every role rdk creates: the most the role may
  do, whatever is attached to it. The role would be able to create or change
  only roles that have it.
- **An IAM path,** `/rdk/<project>/<env>/`, for those roles. A name prefix
  overlaps: `acme-dev-*` also matches the roles of a project named `acme-dev`,
  and `acme-dev-rdk-apply` itself. A path does not.

A role's path cannot be changed, so adding it later **replaces every execution
role** that is deployed by then.

What the overlap means without the path:

| Role that `acme-dev-*` also matches | Kept apart by |
| --- | --- |
| this environment's plan and apply roles, which carry the same tags | the explicit denial |
| another project's or environment's, for every change | its tags |
| the same, for `iam:PassRole` | **nothing**, but only to Lambda, and only a role that trusts Lambda is of any use there |

### The log group that came back

After `terraform destroy` of a recently used Lambda, its log group reappeared
with no retention. The likely cause is late log delivery: the function's role
has `AWSLambdaBasicExecutionRole`, which allows `logs:CreateLogGroup` on
everything, and Lambda [creates a missing log group][loggroups]. This is
unconfirmed, and **this design does not change it**. A boundary without
`logs:CreateLogGroup` would probably prevent it, as would an inline policy in
place of the managed one. It has its own backlog entry.

## Changes to the modules

- **s3-bucket:** `aws_s3_bucket_abac`, enabled. Anything added to the bucket
  later (policy, lifecycle, versioning) needs `depends_on` that resource, since
  the role may not touch it before.
- **lambda:** no change. Its function, role and log group get the tags from the
  provider.

## The plan role

Drop `TakeTheLock`, and the lock file from `ReadState`. Plans use
`-lock=false`, so neither is used. The role then has no write permission.

## Script names

`lib.sh` and the VALIDATE step of `bootstrap.sh` build the plan and apply role
names themselves. They now come from the naming table: `plan_role` and
`apply_role` in `environments.json` for the pipeline, and `ROLE_NAMES`, written
into each `bootstrap.sh`. This closes the backlog item.

## Stacks that are out of date

Today the check warns when the template hash or the parameters differ. That is
not enough once roles are narrow: Terraform that needs a permission the deployed
roles lack fails half way.

The roles stack gains an output, `RolesVersion` (now `2`; a stack without it is
1). It goes up only when older roles **cannot** deploy the new Terraform, or
must no longer be used. This first version is the second case: the old roles
could deploy it, but as an administrator, with only a warning to say so.

| Stack | Plan job | Apply job |
| --- | --- | --- |
| older `RolesVersion` | warns: the apply will fail until an administrator runs `bootstrap.sh` | **fails before Terraform runs**, with the same instruction |
| same version, other hash or parameters | warns, as today | warns, as today |
| newer `RolesVersion` | notice | notice |

`check-bootstrap.sh` is told which job it is in. A test pins the template's
hash to the version, so a change to the template forces the question.

**Order for an upgrade:** open the PR, re-run `bootstrap.sh` for each account,
then merge. Between the last two, `main`'s old Terraform cannot create anything
with the new role, so keep that time short.

**Resources deployed before this** have no tags. No support is given for them:
nothing deployed needs keeping. (The role may adopt an untagged resource with its
own name, below, but an existing execution role is not tested.)

## What this does and does not protect

It stops this repository's deploy job from changing, by mistake, another
project's or environment's resources, untagged resources outside its own names,
its own permissions, and the bootstrap stacks. The limits:

- **It does not stop deliberate misuse.** The role can still give a role it
  creates more power than it has itself, and act through a Lambda with that
  role. Whoever can change `main`, or a hook, can do that.
- **Own resources are unprotected.** The deploy job can still delete or expose
  everything in its environment.
- **Untagged resources with a matching name can be adopted.** Tagging at
  creation and tagging something that exists look the same to IAM.
- **Name prefixes can overlap.** Project `acme`, environment `dev`, matches the
  names of project `acme-dev`. The tags tell them apart, except when passing
  a role to Lambda, and on a bucket whose ABAC is off.
- **A bucket whose ABAC is off has no protection but its name.** S3 ignores its
  tags, even another project's. If the name fits, the role can tag it as its
  own, turn ABAC on, and then do anything to it, including deleting its objects.
  rdk turns ABAC on for every bucket it makes. It is off while one is created or
  deleted, after either fails part way, and on buckets that something else made.
- **Reads are not limited.** `ReadOnlyAccess` reads every bucket's objects, SSM parameters and
  DynamoDB's items, including other projects' state. AWS also changes that
  policy over time.
- **Tags are only as good as who can set them.** Any other administrator in the
  account can retag.
- **Two repositories with one project name** in one account are the same
  project here, as they are for state.

DD-15's "guardrails, not boundaries" therefore stays, for the reason it gives:
the role can create a role that these limits do not bind.

## Later kinds, and Terraform of one's own

- **DynamoDB** fits: `CreateTable` takes request tags and tables have resource
  tags. It needs `dynamodb:*` in the second statement, `CreateTable` and
  `TagResource` in the first.
- **CloudFront** partly fits. Distributions and functions support both. Origin
  access controls and cache policies have **no tags**, and creating one names no
  resource, so they need an exception for the whole account.
- **Each new service raises `RolesVersion`**, so accounts re-bootstrap when rdk
  gains a kind.
- **The escape hatch (DD-5):** a module gets the tags from the provider without
  asking. Its roles must use the name prefix. Other services wait for the
  definition field for extra permissions, in the same PR as the escape hatch, as
  the backlog has agreed.

**Still a separate item:** narrowing the role to the actions of the kinds one
repository uses. This design limits *which resources*; that one limits *which
actions*. Its backlog entry stays, less the part about `AdministratorAccess`.

## Tests

**Unit.**

- bootstrap: the apply role has no `AdministratorAccess`; the policies are
  evaluated, as IAM's rules say, for every call the modules make and for each
  thing they must refuse; no action can be dropped from a statement without a
  case failing; every Allow has a tag condition or is in a short list
  of exceptions in the test, with reasons; one key per "wrong tag" statement;
  the plan role has no write action; the default policy's names match; sizes
  with the longest names; `RolesVersion` pinned to the template hash.
- generate: `default_tags`; no module sets an `rdk:` tag.
- pipeline: `check-bootstrap.sh` with a missing, older, equal and newer version,
  in plan and in apply, and with a needed version that is not a plain whole
  number of at most nine digits; names come from `environments.json`.
- `terraform test` with the mocked provider: ABAC is enabled.

**Golden.** Every case changes: provider, the bucket module, bootstrap files,
scripts, hooks, READMEs. **cfn-lint** on both templates, as CI does now.

**Live, before the PR leaves draft.** The real workflow, from a private test
repository under jarrod-lowe, deploying to Sandbox with the generated roles. Two
buckets (one `account_local: false`) and a Lambda connected to both.

1. Bootstrap with the previous rdk's roles stack, and check that the plan job
   warns and the apply job stops before Terraform. Then re-bootstrap.
2. Merge a change to each resource, a new Lambda and a new bucket. Watch for a
   failure that a second run fixes: that is tag propagation. Record how often.
3. Plan again: no changes. Invoke the Lambdas; check logs, traces and buckets.
4. Remove one Lambda and one empty bucket through the pipeline.
5. **Negative tests,** from a `post-apply` hook, so they run as the real apply
   role. An administrator first creates the targets: untagged and
   other-project functions, log groups, roles and buckets, some with names
   inside this project's prefix. Each of these must give `AccessDenied`:
   - update, delete and retag another project's function, log group and role;
     change its bucket, with ABAC on, inside the name prefix;
   - the same on untagged ones outside the prefix;
   - create a function, log group, bucket and role without tags, or with a
     wrong one;
   - remove `rdk:project` from an own resource, or change it;
   - create a role outside the name prefix; pass the apply role to a function;
     pass an own role to another service;
   - change the apply role, plan role, OIDC provider, either bootstrap stack and
     the state bucket; write another environment's state;
   - write to a service rdk has no kind for (an SSM parameter).

   Two must **succeed**, to record the known limits: adopting an untagged
   function inside the prefix; and adopting a bucket of another project whose
   name is inside the prefix and whose ABAC is off, then turning ABAC on and
   deleting an object in it.
6. Turn ABAC off on an own bucket, as a failed delete would leave it, change its
   `purpose` and deploy. It must work, and leave ABAC on.
7. Clean up, with read-only checks that nothing is left.

A target that does not exist can also give an error, so each negative test
checks the message and that the target is unchanged.

### GitHub plans

From GitHub's docs source ([environments][gh-env], [plans][gh-gate]):

| | Public | Private, Free | Private, Pro or Team | Private, Enterprise |
| --- | --- | --- | --- | --- |
| environments, branch policies | yes | **no** | yes | yes |
| required reviewers | yes | **no** | **no** | yes |

The pipeline works from a private repository. The deployment PR's live test
([results][pipeline-results]) used one of jarrod-lowe's: environments and `main`
branch policies were created and all three environments deployed, while GitHub
rejected reviewer settings. So the account appears to have Pro. This PR changes
nothing about reviewers, which that work tested on a public repository.

On **Free**, a private repository is not safe to deploy from: GitHub ignores
protection rules, so a workflow on any branch that names the environment should
get the apply role's OIDC subject. This follows from the docs and is not tested.
`github.sh` should fail there, which is the right result. Worth a line in the
README.

## Documents to update

- `docs/design-decisions.md`: DD-21 (this design); DD-15's "guardrails" and
  failure UX; the scorecard line that still says "per-env bootstrap TF".
- `docs/backlog.md`: remove the three items; edit "Narrow the GitHub deploy
  roles"; add the path and boundary; correct the log group entry.
- `docs/errors.md`: the refusal to apply with roles that are too old.
- Deployment spec: the role table (it says plans take the lock), and the
  pipeline's warnings.
- `internal/bootstrap/readme.go`, `internal/generate/readme.go`, the hook
  descriptions in `internal/pipeline/hooks.go`, and the comments in `roles.yaml`
  and `check-bootstrap.sh`.

## Implementation steps

One PR, opened as a draft. Each step is test-first and leaves the suite green.

1. Tags: `default_tags`, and the test on modules.
2. S3 module: ABAC.
3. Names in `environments.json` and `bootstrap.sh`; the scripts read them.
4. `check-bootstrap.sh`: the version, and which job it is in.
5. `roles.yaml`: plan role, apply role, `RolesVersion`.
6. READMEs, hooks text, documents, golden files.
7. Full suite, cfn-lint, Codex review.
8. The live test. Record results in the PR, then mark it ready.

The account stack does not change, so the state profile stays `standard@1`.

## Not confirmed

Each is covered by the live test unless it says otherwise.

- How long tags on a new role, function or log group take to count, and ABAC on
  a new bucket. IAM says ABAC tags are [eventually consistent][eventual] and
  gives no time. The provider does not retry a refused `PutRolePolicy` or
  `AttachRolePolicy`, so a first apply that creates a Lambda could fail and
  succeed when run again. If it often does, the fix is a wait in the module, or
  the name alone as the condition there.
- That AWS evaluates `TagResource` at creation with no resource tags, as the
  `IfExists` conditions assume.
- That late log delivery is what recreated the log group. Not covered.
- That S3 ABAC is in every region: AWS says "all", and no list was found. Not
  covered; only Sandbox's region is tested.
- China and GovCloud: not covered.
- jarrod-lowe's GitHub plan: inferred from the earlier results, not looked up.

[sar-s3]: https://servicereference.us-east-1.amazonaws.com/v1/s3/s3.json
[sar-lambda]: https://servicereference.us-east-1.amazonaws.com/v1/lambda/lambda.json
[sar-iam]: https://servicereference.us-east-1.amazonaws.com/v1/iam/iam.json
[sar-logs]: https://servicereference.us-east-1.amazonaws.com/v1/logs/logs.json
[passrole]: https://docs.aws.amazon.com/IAM/latest/UserGuide/id_roles_use_passrole.html
[abac]: https://docs.aws.amazon.com/AmazonS3/latest/userguide/buckets-tagging-enable-abac.html
[abac-new]: https://aws.amazon.com/about-aws/whats-new/2025/11/amazon-s3-attribute-based-access-control/
[createbucket]: https://docs.aws.amazon.com/AmazonS3/latest/API/API_CreateBucket.html
[multikey]: https://repost.aws/knowledge-center/iam-policy-tags-deny
[quotas]: https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_iam-quotas.html
[cfnquotas]: https://docs.aws.amazon.com/AWSCloudFormation/latest/UserGuide/cloudformation-limits.html
[loggroups]: https://docs.aws.amazon.com/lambda/latest/dg/monitoring-cloudwatchlogs-loggroups.html
[eventual]: https://docs.aws.amazon.com/IAM/latest/UserGuide/troubleshoot.html
[gh-env]: https://github.com/github/docs/blob/main/content/actions/reference/workflows-and-actions/deployments-and-environments.md
[gh-gate]: https://github.com/github/docs/blob/main/data/reusables/gated-features/environments.md
[pipeline-results]: ../plans/2026-12-22-deployment-pipeline.md
