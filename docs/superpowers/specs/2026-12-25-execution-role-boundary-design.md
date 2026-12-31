# An IAM path and a permissions boundary for execution roles

**Status:** decided (2026-12-24), implemented, and tested in AWS (2026-12-25, see
Testing).
Picks up the backlog item "An IAM path and a permissions boundary for rdk's
roles". Builds on the scoped apply role (DD-21,
`2026-12-24-apply-role-tags-design.md`) and changes the naming policy
(`2026-12-22-environments-naming-design.md`). Recorded as DD-22.

**What the user decided:**

- To do it now, before the next kind, and to replace every Lambda role. Nothing
  deployed needs keeping, so there is no migration support.
- **The path belongs to the naming policy.** The policy decides it as it decides
  physical names, `/rdk/<project>/<env>/` is only the default policy's answer,
  and everything else takes it from there. It covers every IAM role the pipeline
  creates, for any kind; the plan and apply roles stay outside it.

## Problem

The apply role can create only tagged roles with this environment's names, but
can give one an administrator policy, pass it to a Lambda and run code with it.
So its limits stop mistakes, and nothing else. Also, `acme-dev-*` matches the
roles of a project named `acme-dev`, and nothing tells them apart when a role is
passed to a service.

## Design

### The path and the boundary's name

`naming.Namer` gains a method:

```go
RolePath(project string, env Environment) (string, error)
```

The default policy gives `/rdk/<project>/<env>/`. It is told only the
environment's name and type: the path is the same in every deployment, so the
account and region are left out. The boundary is a managed policy, so its name
is an ordinary name request: `<project>-<env>-rdk-boundary` by default, flat, at
most 128 characters.

Both go into the naming table, and from there to:

| Where | How |
| --- | --- |
| the roles stack | its parameters `RolePath` and `BoundaryPolicyName` |
| Terraform | the variable `roles`, in `environments/<env>.tfvars.json` |
| the kinds' modules | the inputs `role_path` and `role_boundary_name`, which the generator adds to the module of every kind that says it creates roles |
| the pipeline and `bootstrap.sh` | `environments.json` and `ROLE_NAMES`, to check what is deployed against |
| the READMEs | listed with the other names |

Nothing else builds a path. A test runs `rdk apply` with another policy and
looks for the default policy's path anywhere in the result.

**Parameters, not generated text.** `roles.yaml` stays one template for every
repository, and its hash means one thing. A change of path is then a change of
parameters, which the bootstrap check already compares. That check only warns,
so for these two it now goes further: an apply stops before Terraform when the
stack has another path or boundary, since IAM would refuse every new role.

### What rdk checks

The permissions are built on the path, so rdk does not trust the policy with it:

- valid IAM syntax: begins and ends with `/`, no empty segment, at most 128
  characters (IAM takes 512, but each counts several times in the apply role's
  policies). rdk allows only letters, digits and `+=,.@_-` between slashes, less
  than IAM does: `*`, `?` and `$` would mean something in a permission;
- not `/`, which holds every role in the account;
- not under `/aws-service-role/` or `/aws-reserved/`, which AWS keeps;
- no environment's path equal to, or the start of, another's, in any account.

The bootstrap roles and the boundary policy have no path (they are at `/`) and
their names have no `/`, so no path that passes can hold them.

**What rdk cannot see** is the other projects in a shared account. It asks the
policy for a second, made-up project's path, and refuses the policy if the two
overlap. That catches a policy that ignores the project. It does not prove that
every pair of projects is distinct, and it says nothing about a repository that
uses another policy or the same project name. (`bootstrap.sh` refuses a roles
stack that belongs to another repository, which catches the same project name
with the same policy.) If two paths do overlap, the tags still protect every
change to a role; passing one to Lambda has no such second check.

### The apply role

| May | On | Only with |
| --- | --- | --- |
| `iam:CreateRole` | the path and name | both tags, and exactly this boundary |
| change policies, trust or description; delete | the path and name | both tags on the role, and exactly this boundary on it |
| `iam:TagRole`, `iam:UntagRole` | the path and name | the tags, as before |
| `iam:PassRole` | the path and name | to Lambda |

"The path and name" is `<path><project>-<env>-*`. The path alone is not enough: a
role's name is unique in the account whatever its path. Without the name, one
project could take a name that another needs, or make again a deleted role whose
sessions a policy somewhere still trusts by name.

That prefix is also in the permissions for functions and buckets, and
`/<project>/<env>/` for log groups. Unlike the path, it is written in the
template and does not come from the naming policy. So `rdk apply` refuses a
policy that gives a deployed resource a name without it. Taking the prefix from
the policy too is in the backlog.

Whatever else allows it, it may not:

- put or delete the boundary of any role or user, even to set the right one
  (creation sets it, and nothing needs to later);
- change, delete, tag or add a version to the boundary policy.

It has no statement that creates or changes users, groups, managed policies,
instance profiles, or roles elsewhere, so those are refused as before.

IAM has no boundary condition for tagging or passing a role.

### Creating, and not taking over

The conditions for creating a function, log group or role now ask for both tags
**on the resource**. AWS counts the tags in a request
that creates one of these as the new resource's own, so creating works. An
untagged one that something else made has none, so it cannot be tagged, and so
cannot be taken over. Before, the condition was "if the resource has the tag",
which an untagged one passed.

This matters most for a function: its code could be replaced, and would run with
that function's own role, which no boundary limits.

The condition on the resource is enough by itself, so nothing asks for the tags in
the request as well: without them a new resource has none, and is refused. AWS
documents this (`aws:ResourceTag` is there "in requests that create a resource
with an attached tag"), and the live test showed it.

Buckets keep the old condition. S3 ignores a bucket's tags until access control
by tag is on, so nothing tells a new bucket from an untagged one.

### The boundary

The boundary grants nothing by itself. It is the most a role may do, whatever is
attached to it:

| Statement | Allows |
| --- | --- |
| `WriteOwnLogs` | `CreateLogStream` and `PutLogEvents`, in this environment's log groups |
| `NoResourceToName` | what AWS has no resource for: the five actions of `AWSXRayDaemonWriteAccess`; `sts:GetScopedCredentials`, which can only narrow, for functions with `limits` (DD-37); and `cloudwatch:GetMetricStatistics`, for the alarms of CDNs (DD-65) |
| `UseOwnBuckets` | the five object actions that bucket connections grant, on buckets with this environment's names, and not one with another project's or environment's tags, **if access control by tag is on** for that bucket (rdk turns it on for its own; S3 ignores the tags otherwise) |
| `NeverTheState` | (a denial) nothing on this environment's state bucket, whose name is the deployment's choice and could fit the pattern above. It does not name the state buckets of other regions: with a state prefix that begins `<project>-<env>-`, those would fit too |

It lists actions, not `s3:*`: **a kind that grants something new must add it here
and raise `RolesVersion`**. A test compares the boundary with what every
registered connection grants, so forgetting fails the build. Another requires
every role in every kind's module to have the path and the boundary.

It depends on the plan and apply roles, so that CloudFormation deletes it first.
If execution roles still use it, that fails, and the plan and apply roles are
kept. The pipeline still stops, since the stack is then `DELETE_FAILED`; the README
says how to recover.

The policy's description can never be edited. CloudFormation would have to
replace the policy, and it cannot replace one that has a name. A test pins it.

### The log group that comes back

The boundary leaves out `logs:CreateLogGroup`. `AWSLambdaBasicExecutionRole`
still grants it, but the role can no longer use it. So late logs from a destroyed
function cannot create its log group again by that role. In the live test, no log
group had come back more than 30 minutes after functions in use were destroyed.
That fits, but does not prove, the suspected cause: it was only ever seen once.
Lambda needs only the other two actions when the group exists, and Terraform
creates the group before the function.

### Modules

`lambda` sets `path` and `permissions_boundary`. The boundary's ARN is built in
the module from the partition, the account and the name. `s3-bucket` has no role.

## The policy's size

IAM takes 10,240 characters for all of a role's inline policies, and many more
kinds are coming. So each thing is said once, and a kind's cost is small:

- **One statement, `ChangeOwn`**, creates, changes and tags whatever counts its
  tags at creation, for every kind. The tagging of roles is in it too. Pairs such
  as `lambda:*` on a role's ARN mean nothing, so sharing a statement allows
  nothing more.
- **Creating a role is with the other changes to roles**, as the conditions are
  the same. Tagging one is not: IAM gives no boundary to compare for it.
- **The denials for the tags name no service.** They refuse a wrong value of either
  tag in any request that sends one, and any request that names either key and
  gives a value for neither, which is what removing a tag looks like. So a kind
  usually needs nothing here. They have three limits:
  - They see only what the service shows IAM, in `aws:RequestTag` and `aws:TagKeys`.
    Not every action does: AWS lists neither for `route53:ChangeTagsForResource`
    on a hosted zone. Such a kind's tags would not be protected.
  - A request that removes one of the two and gives the other its right value is not
    refused. No action allowed today can do both in one call.
  - Some actions show the keys but not the values, and remove nothing, such as
    `redshift:RestoreFromClusterSnapshot`. With these keys they are refused, though
    they need not be. Objects in S3 are the same, and are left out for that reason.
- **rdk's own things are in one denial, `KeepRdk`**: they may be read, and the state
  used, and nothing else. It lists what is not denied, which is shorter and also
  refuses actions that AWS adds later.
- Wildcards in what is *allowed* are used only where they match nothing more.
  `iam:*RolePolicy` and `iam:UpdateRole*` stand for seven actions, and also match
  `GetRolePolicy`, which `ReadOnlyAccess` allows anyway. A test lists them.

| | Characters | Before |
| --- | --- | --- |
| usual names (`photos`, `dev`) | about 3,600 | 6,240 |
| everything at its longest (128-character path and boundary name, GovCloud) | about 4,750 | 9,950, with a 512-character path |
| each more kind, usual | about 80 | 520 |
| each more kind, longest | about 105 | 610 |

(Of 10,240. A test fails at 4,900, so that growth is noticed.)

**The cost of a kind**, with DynamoDB as the example, which is not added:
`dynamodb:*` and `arn:…:dynamodb:<region>:<account>:table/<project>-<env>-*`, both
in `ChangeOwn`. A kind whose service takes a role adds about 25 to `PassOwnRoles`.
The steps for a new kind:

1. Look up its service in AWS's service authorization reference. Each action that
   creates or tags must list `aws:RequestTag` and `aws:TagKeys` for the kind's type
   of resource, and each that removes tags must list `aws:TagKeys`. If one does not,
   the denials for the tags do not cover it, so the kind needs its own answer
   (leaving that action out, for one). Look too for the other two limits above.
2. Add the action and the ARN, the boundary's part if its connections grant
   something, and cases to the tests, and raise `RolesVersion`.
3. Show in AWS that the service counts a new resource's tags, and that a wrong tag
   and the removal of one are refused. A service that does not count them needs
   statements of its own, as S3 does; S3's two are about 620 characters more, or 725
   at the longest.

So at the longest there is room for about 50 more kinds like DynamoDB. Kinds like
S3 use it eight times as fast: five of each fit, and ten of each do not.
The boundary has its own limit, 6,144, of which it uses under 1,000; what a kind's
connections grant goes there.

**When it is full**, the services move to customer managed policies: 6,144
characters each, 20 to a role, and not counted with the inline ones. The apply role
must not be able to change those, so each would be in `KeepRdk` beside the
boundary, which costs one ARN. (Built on 2026-12-30, as `DeployPolicy`: see DD-22.)

**What was not done, as it would allow more or refuse less:** the state's two objects
are not `terraform.tfstate*`; both tags are not in one `StringNotEquals`, which
would refuse only when both are wrong; `iam:TagRole` is not in `ChangeOwnRoles`
with "if exists", which would let roles without the boundary be changed; and the
OIDC provider is not in `KeepRdk`, which would allow reading it.

### Denials that nothing needs today

These refuse what no statement here, nor `ReadOnlyAccess`, allows (but for reading
the OIDC providers). They matter only if someone attaches another policy, or a
later change here allows too much. They are kept, as they are cheap:

| Denial | Characters, usual / longest |
| --- | --- |
| changing the plan role, the apply role or the boundary policy | 220 / 440 |
| changing any CloudFormation stack | 145 / 150 |
| OIDC providers | 30 / 30 |
| changing the boundary of any role or user | 27 / 27 |

The others refuse something that is otherwise allowed: the wrong or removed tags,
`s3:PutBucketTagging`, and, where the state bucket's name begins
`<project>-<env>-`, changes to it.

## Other sizes

| | Size | Limit |
| --- | --- | --- |
| the boundary | under 1,000 characters | 6,144 |
| `roles.yaml` | about 20,500 bytes | 51,200 |
| the default path | at most 35 characters | 128, which is rdk's own; IAM's is 512 |

Role names keep their limit of 64: the path does not count, and role names are
unique in an account whatever their path, so clashes are found as before.

## Ways round it

What the apply role could try, for more power than it has:

| Route | |
| --- | --- |
| Create a role with an administrator policy | **Closed**: the boundary limits it |
| Create a role with no boundary, or another | **Closed** |
| Attach a policy to a role without the boundary | **Closed** |
| Remove or replace a role's boundary | **Closed**, explicitly denied |
| Change what the boundary allows | **Closed**, explicitly denied |
| Create a role, user, policy or instance profile elsewhere | **Closed** |
| Change the trust of a role without the boundary, and assume it | **Closed** |
| `sts:AssumeRole` of another role | **Closed**, unless that role's own trust names this one directly |
| Point a function at a role outside the path | **Closed**: that is passing a role |
| Pass a role of a project whose names overlap | **Closed**, if both use the default policy |
| Pass a role to a service other than Lambda | **Closed** |
| Shared layers, event source mappings, account-wide log policies | **Closed**: not this environment's resources |
| Take a role name that belongs to another project | **Closed**, unless the names overlap |
| Read or change the state with an execution role | **Closed** for this environment's state bucket, whatever its name. **Open** for one in another region, if the state prefix begins `<project>-<env>-` |
| Make a role that **trusts someone else**, even another account | **Open**, within the boundary. A way to keep access after losing the pipeline |
| Put any code or public layer in its own functions | **Open**, within the boundary. It is the role's job |
| Give its own functions and buckets public policies | **Open** |
| Take over an **untagged function**, log group or role whose name fits | **Closed** |
| Pass a role without the boundary that someone else put in the path | **Open** |
| Use what a resource's policy grants straight to a role's session | **Open**: AWS does not apply a boundary there |
| Take over a bucket with access control by tag off, whose name fits | **Open**, as before (DD-21) |
| Read a secret with `ReadOnlyAccess` (state, parameters, function settings) and use it | **Open**, as before |
| Assume another role that trusts this repository | **Open**: these limits do not reach it |

So it is a real limit on the roles that rdk creates. It is not a complete wall
between a repository and the rest of its account. The generated READMEs say both.

## Deployed environments

`RolesVersion` is 3: older roles may not create a role in the path, so they
cannot deploy this Terraform. An apply with them stops before it.

A role's path cannot be changed, so Terraform replaces each execution role. **The
new apply role cannot delete the old ones**, as they are outside the path. There
is no support for this (nothing is deployed that needs it). Anyone who does have
an environment must destroy its Lambdas before updating the roles stack, or have
an administrator delete the old roles.

The roles stack cannot be deleted while a role still uses its boundary, so
destroy what Terraform made first. The READMEs say so.

**A new boundary name** has the same problem, for another reason: Terraform would
change the boundary of each role in place, which the apply role is never allowed
to do. Destroy the Lambdas before updating the stack, or have an administrator
change the roles' boundary.

## Two small additions

- **Deploying by hand** now says to build with the Go version in `go.mod`: the
  live test found that another version makes a different zip.
- **A failed Terraform command** now gives an annotation for each error: its
  first line and the resource's address. The rest can quote values, so it stays
  in the log (but a line of it that itself begins `Error: ` cannot be told from <!-- rumdl-disable-line MD038 -->
  another error). The text is escaped, so it cannot be a workflow command. The log
  and the exit code do not change. A provider's first line can hold resource
  names and AWS's own message, as the log always has; AWS's request ids and
  encoded authorization messages, and its links to the details of a refusal, are
  taken out.

## Testing

- The model of IAM in rdk's suite now knows boundaries: a request by an execution
  role needs both its policy and the boundary.
- Every statement, condition, action and resource of the policies was removed or
  widened in turn, to see a test fail. The few that did not are ones that the
  model shows to be repeated elsewhere, or a denial made wider.
- The Lambda module is applied against a mocked provider, on Terraform and on
  OpenTofu.
- **In AWS**, in the Sandbox account, from a workstation: the roles stack with its
  trust changed to let an administrator assume the apply role, and nothing else
  changed.

**What the live test showed:**

1. The generated Terraform creates, changes and destroys functions, buckets, log
   groups and roles with no more access than this.
2. `iam:PermissionsBoundary` is present for all eight actions that need it,
   `DeleteRole`, `UpdateAssumeRolePolicy`, `UpdateRole` and
   `UpdateRoleDescription` included: each is allowed on a role with the boundary,
   and refused without it or with another.
3. `CreateRole` with a boundary needs no `PutRolePermissionsBoundary`, which is
   denied.
4. A new role's tags and boundary counted at once, every time. (The provider does
   not retry a refused `AttachRolePolicy` or `PutRolePolicy`, so a delay would
   fail the apply; running it again would finish it.)
5. Untagged functions, log groups and roles cannot be tagged or changed, and new
   ones can be made.
6. The refusals for roles, the boundary, passing and `sts:AssumeRole` in the table
   above. Passing a role to another service was tried through a CloudWatch Logs
   subscription filter: the apply role was refused `iam:PassRole`, and an
   administrator got past that check.
7. Deleting the roles stack while execution roles use the boundary fails and keeps
   the plan and apply roles.
8. The GitHub workflow deploys with these roles through OIDC, and recovers from a
   roles stack whose deletion failed.

All of that was with the longer policies that the ones under "The policy's size"
replaced. rdk's model compared the two, over the actions, resources and tag
conditions that AWS lists for these services, and found nothing newly allowed.
Newly refused are: reading or changing any OIDC provider, not only GitHub's;
creating something with a wrong tag on or over what this environment owns; and, on
rdk's own roles, the boundary policy and the stacks, every action that does not
read, where there was a list.

**What the live test of the shorter policies showed**, in the same account and from
a workstation as before:

1. Three cycles of creating and destroying passed, with an update, a plan with no
   changes, the state lock and the bootstrap check. The one refused call was a known
   one, `PutRetentionPolicy` on a new log group, which the provider retried.
2. The tags on the resource are enough by themselves when a function, log group or
   role is created. Every creation, change to a role and takeover that should be
   refused was.
3. Removing or changing either tag was refused in Lambda, CloudWatch Logs (by its
   older and newer calls), IAM and S3, for a bucket with access control by tag on
   and off. So a request to remove a tag does look as `KeepTags` assumes, and
   `KeepTags` stopped nothing that should be created.
4. A real refusal by IAM gave an annotation without its link or id.

**Known, and accepted:** on a bucket with access control by tag off, removing an
unrelated tag, such as `Purpose`, is refused too. rdk's Terraform never does that.

**The workflow** ran with the shorter policies, with sign-in through OIDC and the
roles' own trust, and passed.
[Pull request 14](https://github.com/jarrod-lowe/rdk/pull/14) records the result.
