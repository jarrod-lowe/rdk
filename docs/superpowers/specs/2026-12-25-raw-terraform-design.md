# Raw Terraform (`kind: terraform`)

**Status:** agreed (2026-12-25), except one open decision: whether a module may make a
stage of an HTTP API (*Still to decide*). The user's decisions are at the end, and
recorded as DD-23. The permissions for pull requests 2 and 3 were tried in the Sandbox
account; see *What the Sandbox tests found*. Pull request 1 is built; see *What pull
request 1 has*.
Builds on DD-5 (the escape hatch), DD-6 (connections), DD-12 (references), DD-21
and DD-22 (the deploy roles and the boundary). Picks up the backlog item "Narrow
the GitHub deploy roles to what each repo uses".

## In short

- A definition of `kind: terraform` calls a Terraform module that the user owns,
  in `terraform/<name>/`. rdk writes the module's skeleton once and the call to it
  every time.
- **It declares connections, as a Lambda does**, so rdk knows what it does to the
  rest of the project. rdk creates the permission that lets an AWS service call a
  function, and the role policy that lets a function read a queue.
- Plain values cross the boundary as references: `{ ref: photos.name }`.
- The definition lists the extra AWS permissions the deploy needs. rdk puts them in
  the repository's own roles template. An administrator reads and deploys them,
  with the bootstrap script that exists already.
- A Lambda connects to a raw resource as it does to a bucket. The definition says
  what access it offers, and rdk writes the role policy, the environment variables
  and the boundary.
- Adding this to rdk changes no resource of a project that does not use it, and
  using it replaces nothing that exists. One generated file differs for a project with
  a bucket: see *A bucket's outputs wait*.

## Why now

Nothing in rdk can trigger a Lambda, so nothing real can be built with it. This is
the smallest feature that fixes that for every trigger at once. It is also the
remaining feature most likely to change the base: it makes the roles template
differ between repositories.

## What was checked

| Claim | How |
|---|---|
| The three example modules below work with rdk's Lambda module, with rdk creating the permissions | Terraform 1.14.3, provider 6.75.0: `validate`, and an apply with a mock provider. Not in AWS |
| So does an S3 notification on one of rdk's buckets | the same run |
| `jobs` connects to `worker`, whose role policy names the queue in `jobs`: not a Terraform cycle | the same run |
| Two raw modules that connect to each other are not a cycle | the same |
| One input holding every connection would make false cycles. One input for each target does not | both tried: the first fails with "Cycle", the second passes |
| A resource that holds the function's ARN itself cannot wait for its own permission | tried with a CloudWatch alarm: a cycle, and none with `permission_first: false` |
| A plan does not show a policy that names a new resource | `terraform show -json` of an offline plan: the role's policy and a permission's `source_arn` are unknown |
| A field added later to the `rdk` input, or to a connection's, does not break an older module | runs that passed one more field than the modules declare |
| A module may constrain the AWS provider, if 6.75.0 satisfies it | `init -lockfile=readonly` passes and leaves the lock file unchanged |
| Another provider (`random`) cannot be used | `init -lockfile=readonly` fails: "Provider dependency changes detected" |
| An undeclared variable or a missing directory stops the run | `init` fails, naming the module |
| Which condition keys AWS actions support | the service authorization reference |

What only AWS could settle is under *What the Sandbox tests found*.

## 1. The definition

```yaml
kind: terraform
name: jobs
description: Queue of jobs for the worker, with a queue for failures
inputs:
  max_attempts: { value: 5 }
outputs:
  queue_arn: { description: ARN of the queue }
  queue_url: { description: URL of the queue }
access:
  consume:
    description: Take jobs from the queue
    actions: [sqs:ReceiveMessage, sqs:DeleteMessage, sqs:GetQueueAttributes]
    resources: [queue_arn]
connections:
  worker:
    - profile: poll
      access: consume
permissions:
  - actions: ["sqs:*"]
    names: ["*"]
```

| Field | Required | Meaning |
|---|---|---|
| `name`, `description` | yes | As for every kind |
| `inputs` | no | The module's own variables. Each has a `value` (string, whole number or boolean) or a `ref` |
| `outputs` | no | The module's outputs that others may use. Each needs a `description` |
| `connections` | no | What this module does to other resources (section 2) |
| `access` | no | What others may do to this module's resources (section 2). Each entry needs a `description` |
| `permissions` | no | What the deploy needs beyond what rdk's roles have (section 3) |

**Input names.** Lowercase letters, digits and underscores, beginning with a letter.
Not `rdk`, not a connection's variable (section 2), and not one of Terraform's reserved
names (`source`, `version`, `providers`, `count`, `for_each`, `lifecycle`,
`depends_on`, `locals`).

**Inputs and outputs are mappings so that they can grow.** More documentation fields
are planned for every kind. `queue_arn: ARN of the queue` has no room for one, and
nor has `max_attempts: 5`. Accepting both a bare value and a mapping later would be
a second union, which DD-12 rules out. See *What this must not prevent*.

### References

References are designed (DD-12) but **not built**: no field accepts one today. This
builds them for `inputs` only. Fields of the built-in kinds can follow when one
needs it.

A reference names an output of a raw definition, or one that a built-in kind
publishes:

| Kind | Outputs |
|---|---|
| `lambda` | `function_arn`, `function_name` |
| `s3-bucket` | `arn`, `name` |

An unknown resource or output is an error that names the file and field. So is a
reference from a definition to itself.

**A reference carries a value and no meaning.** Use it when the module needs a
name or an address and does nothing that rdk could describe. If the module calls,
feeds, reads or writes the other resource, use a connection. A reference without
one is allowed. It is listed in the README, and later drawn, as "uses a value of,
purpose not declared" (decision 7).

**DD-12 needs one correction.** It says cycle detection must include references.
The queue example needs both directions (the mapping in `jobs` needs the function,
and the function's role policy needs the queue) and it is correct: Terraform orders single outputs and
resources, not modules. rdk cannot see inside the module, so it cannot tell a real
cycle from this one. Terraform can, and reports it at `validate`.

### Values per environment

The definition has none. A module that needs a different size in production
decides by `var.rdk.environment_type`. That keeps computation in modules
(DD-12), and the definition the same everywhere (rule 4).

The cost: a module could also create a resource in only one environment, which
rdk cannot see. That breaks rule 4 inside the module.

### The module directory

```text
terraform/jobs/
  main.tf        the provider requirement, and a comment
  variables.tf   the `rdk` input, and one variable for each input and connection
  outputs.tf     one commented-out output for each of `outputs`
```

- **Where.** At the repository's root, beside `handlers/`. The generated call uses
  `source: ../../terraform/jobs`.
- **Owner.** The user, as for handlers (DD-3). rdk writes the three files when the
  directory is absent, and never again. They appear together or not at all, so an
  interrupted run cannot leave half a module that a later one takes for the user's. A
  symbolic link in the directory's place is refused, as is a directory with no Terraform,
  or one whose name differs only in case. `rdk apply` says when it makes a directory.
- **A lost directory is an error**, not a new skeleton. An empty module would make the next
  deployment destroy what the lost one made. rdk can tell the two apart because the
  `rdk-managed/terraform/main.tf.json` of the last apply, which is committed, calls the
  module. If that file is there and cannot be read, as after a merge conflict, a missing
  directory is an error too: resolve the conflict first, and rdk can again tell a lost
  module from a new one. To start again on purpose, delete that file first.
- **Later changes.** An input or connection added to the definition must be added to
  `variables.tf` by hand. Forgetting is an error at `init`.
- **Outputs.** Each declared output also becomes an output of the root module,
  named `<resource>_<output>`, so useful values such as an API's address appear at the
  end of the apply. An output must not be secret: Terraform refuses a sensitive value
  there, and logs are not for secrets.
- **A missing output** is named by `rdk apply`. Terraform refuses it too, but often as a
  cycle that names neither the output nor the module. rdk reads the module's files with
  HashiCorp's own parser and looks only for `output` blocks, so it needs no provider and
  evaluates nothing. If a file does not parse, it warns that it could not check. The first
  apply, which writes the skeleton, succeeds and lists the outputs to write.
- **Removal.** Remove the definition and Terraform destroys everything the module
  made. The directory stays, with a warning (`orphaned-module`), as for handlers.
- **Rename.** A rename is a removal and an addition: **everything in the module is
  destroyed and made again**, including any data in it. This is the same for every
  kind today. The user must also rename the directory; otherwise rdk writes a new
  skeleton and warns about the old one. Support for moving state is not in this
  design.
- A repository that already has an unrelated `terraform/` directory gets no warning.
  Only a directory whose Terraform declares the `rdk` variable counts as a module that
  was written for rdk.

## 2. Connections

### The rule

`connections:` in a raw definition has the shape it has in a Lambda: a target, and
settings from the target's offer. What a Lambda receives as a role policy and
environment variables, a module receives as an input. **The definition that starts
or feeds the work declares the connection.** So the file that has the schedule, the
API or the queue names the function (decision 6). One declaration covers both ends.

### The Lambda's offer

A Lambda offers nothing today. It gains two profiles:

| | `invoke` | `poll` |
|---|---|---|
| Means | An AWS service calls the function: a rule, an API, a bucket | Lambda reads from the module's queue or stream, and calls the function |
| Settings | `service`: who calls. `source`: the output with the caller's ARN. `permission_first`: below | `access`: which of the module's own `access` profiles the function gets |
| Permission | On the **function**: this service may call it, for this source | On the **function's role**: it may do what the `access` profile says |
| rdk creates | An `aws_lambda_permission` | A statement in the role's policy, and one in the boundary |
| The module creates | The rule, API or notification | The queue and the event source mapping |
| Work flows | module to function | module to function |
| Permission is held by | the module's service | **the function** |

`poll` is the case where work and permission run in opposite directions. The profile
fixes both, so the author writes neither, and one declaration is enough. It has the
same effect as if the function had connected to the module with that `access` profile,
and the README and diagram show it once, as "feeds". The module's mapping waits for
the function, and the function for its role's policy, so the policy is there before the
first poll.

`service` and `source` are the general way to say "an AWS service does this for me".
Later offers can use the same two: a bucket read by a CloudFront distribution needs
exactly them.

### What the module receives

One input for each target, named after it (`web-api` becomes `web_api`):

```hcl
variable "report" {
  type = object({
    function_arn = string
  })
}
```

| Target | Attributes |
|---|---|
| `lambda` | `function_arn`, `function_name` |
| `s3-bucket` | `bucket_name`, `bucket_arn`, `policy_statements` |
| `terraform` | the outputs in the profile's `values` (one may not be called `policy_statements`), and `policy_statements` |

- The module declares the attributes it uses. Terraform drops the rest, so rdk can
  add one later.
- **One input for each target, not one for all.** Terraform makes everything that uses
  an input wait for everything in it. One input for all targets makes cycles that are
  not real.
- `policy_statements` are the same statements that a Lambda's role would get, for a
  module with a role of its own. The skeleton has the few lines that turn them into
  a policy. A module without a role ignores them.
- An input with a target's name is an error, as is connecting to a resource whose
  name Terraform reserves, or that is called `rdk`.

### Who creates the permission

rdk creates it, not the module. Then the permission is what the definition says, and
the author has less to write and to get wrong. It is a small module of rdk's, called once
for each such connection and not from inside the Lambda's module, so that one caller
never waits for another.

`function_arn` arrives **after** the permission exists. S3 refuses a notification for a
function it may not call yet, and with this order nothing is lost in the first seconds
of a schedule. It is impossible when the source itself is made from the function's ARN
**or name**, as an alarm or a Cognito user pool is: Terraform reports a cycle at
`validate`. The name is one too, since both are in one input. For those,
`permission_first: false`.

For S3, in any region or partition, rdk also sets the source account, because a bucket's
ARN does not contain one and a deleted bucket's name can be taken by someone else.

**The source must be an ARN that names an account**, or a bucket's. A null source is not an
error to AWS: it makes a permission with no condition, and then the service may call the
function for a resource in *anyone's* account. A module that makes its rule only in
production, with an output of `one(...[*].arn)`, does exactly that elsewhere. So the
permission's module refuses a source that is null, empty, not an ARN, or without an
account, before anything is made or, if the value is not known until then, during the
deployment. A `*` in the fixed ending cannot reach another account, because IAM compares
an ARN part by part. These checks are preconditions of the permission and not validations
of the variables, which Terraform repeats when it destroys: a deployment that a bad source
stopped half way could then not be removed. If a deployed source turns bad and that is only
known during the apply, Terraform removes the old permission before it refuses, so the
trigger stops until the module is corrected and applied again.

The permission's statement id is `rdk-<consumer>-` and an ending that the provider makes
new for each permission. If something that waits for the permission has `create_before_destroy`,
as an API Gateway deployment often does, Terraform makes the new permission before it
removes the old one, and Lambda refuses two with the same id. A hash of the source would
not be enough: a source that is not known until the apply can turn out not to have
changed. So the id cannot be predicted, and nothing may depend on it. What identifies a
permission, for the README and for the planned diagrams and IAM tests, is what the graph
records: the consumer, the service, the source and whether its account is checked.

**To call the function only in production**, make the source everywhere and turn it off
where it should not run: a rule has a `state`, which `var.rdk.environment_type` can
decide. For a bucket, leave out only the notification, as the bucket's ARN is always
there. This also keeps the same resources in every environment (rule 4). A setting on the
connection for this would be a value per environment, which the definition does not have.

### What a raw module offers: `access`

```yaml
kind: lambda
name: site
# ...
connections:
  jobs:
    - profile: send
```

Each entry of `access` is a profile that a Lambda or another raw module may ask for:

| Field | Meaning |
|---|---|
| `description` | Required. What the access is for |
| `actions` | IAM actions, each naming its service. `sqs:*` is refused here: a role that runs code should be narrow |
| `resources` | Declared outputs that hold ARNs. `bucket_arn/*` adds a fixed ending |
| `values` | Declared outputs to pass. A Lambda gets `queue_url` as `JOBS_QUEUE_URL`; a module gets `var.jobs.queue_url` |
| `without_tags` | As in section 3 |

`actions` and `resources` go together, and may both be left out. The profile then only
passes values, and says that a use exists which IAM does not control, such as calling
a public address.

rdk does what it does for a bucket: a policy statement on the Lambda's role,
environment variables, the README's list. It also allows the actions in the boundary
(section 3).

### Raw to raw

The same shape. The consumer receives the values and statements, and nothing new is
needed. One case is not covered: an AWS service acting for one module on another, such
as a topic that delivers to a queue. The permission is then a policy on the queue,
which only the queue's module can write. In v1 the topic's module connects to the
queue's (`access` with `values` only), and the queue's module takes the topic's ARN by
reference and writes its own policy. rdk draws the edge and creates no
permission. Later, `service` and `source` could be accepted here too, and passed to
the target.

### Outside the project

A third-party service, or the public calling an API, has no definition, so no edge.
Later, a kind that creates nothing (`kind: external`, with a name and a description)
could be a target with a values-only offer, or a consumer that says `connections:`. It
needs no change to anything here. Until then, the module's `description` has to say
that it is public.

### Guaranteed, and claimed

rdk cannot see inside the module.

| Guaranteed by rdk | Only the author's claim |
|---|---|
| The target exists and offers this | The module uses what it receives |
| The function's permission is for this service and this source, and rdk made it | `source` holds the ARN of what really calls, and `service` is right |
| This connection gives the function's role exactly the declared actions, on the declared outputs | Those outputs hold what their descriptions say |
| A role made by the module has the boundary, or IAM refuses it | The module's role has exactly `policy_statements`, and no more |
| Every declared connection is listed | There are no others. A module can add a permission or a policy that it does not declare |

The last line matters most: **the list of connections is complete only if authors are
honest.** What a plan or the deployed resources can show is under *What this must
not prevent*.

### What changes in rdk

- An offer is fixed for its kind today; for a raw definition it depends on the definition.
  An unknown profile is the user's error, reported with the profiles that exist.
- Two new capabilities, which only raw definitions have: acting through an AWS service,
  and being read by Lambda.
- Two new effects: a permission on the target, and a policy statement on the
  target's role.
- An offered value is named without its target (`bucket_name`). The Lambda adds the
  prefix. Its environment variables do not change.
- The graph records for each edge: its type, a description, which way data goes, who
  holds the permission, the actions, and whether rdk or the module creates it. Kinds
  state these in Go. None is a new field for the user.

**Can wait:** references in the built-in kinds' own fields; a Lambda, or a role in a
module, that calls a Lambda (its boundary does not allow that yet); several entries for
one target; built-in triggers.

## 3. Permissions

### What the deploy role has today

It can change Lambda functions, log groups, buckets and roles that have the
project's names and both of its tags. It has no other service (DD-21). Its denials
apply to every service: no one can remove or change rdk's tags, or touch the
roles, the boundary, the state bucket or any CloudFormation stack.

So a raw module can add a bucket's notifications, a log group's subscription filter or a
function URL today, and make functions, log groups, buckets and roles of its own. It can use no other service: no
event source mapping, rule, API, queue, topic, table or alarm.

### Declaring more

```yaml
permissions:
  - actions: ["events:*"]
    names: ["rule/*"]
```

| Field | Meaning |
|---|---|
| `actions` | IAM actions. A wildcard after the service is allowed |
| `names` | Resources the module names. A leading path is kept, and the final `*` stands for this environment's names: `rule/*` becomes `rule/acme-dev-*` |
| `ids` | Resources that AWS names, used as written: `/apis/*` |
| `without_tags` | A reason, in words. Without it, both of the project's tags are required on the resource |

Each entry has `names` or `ids`, not both. The example becomes:

```json
{
  "Sid": "NightlyRules",
  "Effect": "Allow",
  "Action": ["events:*"],
  "Resource": ["arn:aws:events:*:*:rule/acme-dev-*"],
  "Condition": {
    "StringEquals": {
      "aws:ResourceTag/rdk:project": "acme",
      "aws:ResourceTag/rdk:environment": "dev"
    }
  }
}
```

The region is `*` so that a resource in `us-east-1` works. The account is `*`
because some services leave it empty; the role cannot reach another account by its own
policy alone.

The user never writes an ARN, an account id or `${...}` (rule 9). The default is
the safe form, and the unsafe form has to say why.

**Alternatives.**

| Form | Why not |
|---|---|
| Full IAM statements in the YAML | Needs the project's names, account and tags in it, so expressions. Easy to forget the tags |
| A policy file the user owns | The same, and rdk could not check it or explain it |
| A service name only (`sqs`), with patterns kept by rdk | rdk would have to know every service, which the escape hatch exists to avoid |

### What rdk refuses

- Actions in `iam`, `sts`, `organizations`, `account`, `sso`, `cloudformation`, and
  a wildcard service. These could undo the limits.
- `names` or `ids` that are missing. An `ids` entry of `*` needs `without_tags`.

### Names that fit, without the tags

`events:PutRule` creates or overwrites. Its tags are those of the request, so it
**overwrites an existing rule that has no tags, if its name fits** (measured). Another
owner's rule named `acme-dev-...` could be lost that way. The names limit this to what
starts with the project's and environment's, and no condition in this form prevents it.

### Services that cannot be limited

Some actions support neither names nor tags. An entry for one uses
`without_tags`:

```yaml
  - actions: ["example:PutAccountThing"]
    ids: ["*"]
    without_tags: This setting belongs to the account, not to a resource
```

rdk accepts it, and shows it first in the bootstrap README and script, with its
reason. **Such an entry can reach other projects' resources in the same account.**
The denials still hold.

### Event source mappings

A queue or stream feeds a Lambda through an event source mapping. Creating one has
no resource in IAM, but does have the condition `lambda:FunctionArn`. rdk's
own statements can therefore hold it to the project's functions, which the
`permissions` form cannot express. **It needs both tags as well**, because names overlap:
`acme-dev-*` also fits the functions of a project `acme-dev`. With them, another
project's mapping cannot be changed or deleted. Creating one on such an overlapping
function probably stays possible, since the new mapping carries this project's tags. These
are worth building in, because every queue and stream needs them:

```json
[
  {
    "Sid": "EventSources",
    "Effect": "Allow",
    "Action": "lambda:*EventSourceMapping",
    "Resource": "*",
    "Condition": {
      "ArnLike": {
        "lambda:FunctionArn": "arn:aws:lambda:ap-southeast-2:111122223333:function:acme-dev-*"
      },
      "StringEquals": {
        "aws:ResourceTag/rdk:project": "acme",
        "aws:ResourceTag/rdk:environment": "dev"
      }
    }
  },
  {
    "Sid": "TagEventSources",
    "Effect": "Allow",
    "Action": ["lambda:TagResource", "lambda:UntagResource"],
    "Resource": "arn:aws:lambda:ap-southeast-2:111122223333:event-source-mapping:*",
    "Condition": {
      "StringEquals": {
        "aws:ResourceTag/rdk:project": "acme",
        "aws:ResourceTag/rdk:environment": "dev"
      }
    }
  }
]
```

They are included when a repository has any raw definition.

### Where it goes: a template for each repository

`roles.yaml` is one template for everyone today. It becomes a shared base plus
this repository's additions:

- **No raw definition:** the template is the same as today, byte for byte.
- **Any raw definition:** the template also has one managed policy,
  `<project>-<environment>-rdk-modules`, attached to the apply role. It holds the
  event source statements and one statement for each different `permissions` entry.
  The roles' existing denials also cover this policy.
- **Any `access` with actions:** the boundary gains one statement for each profile.

Connections add nothing else. The apply role can already change the permissions of
the project's own functions, so `invoke` needs no addition, and `poll` uses an `access`
profile.

Everything that varies between environments stays a stack parameter, so there is
still one template for all environments. That follows from rule 4.

**Why a separate policy.** The apply role's inline policies allow 10,240
characters and use 3,600 to 5,900. A managed policy has its own 6,144. A
statement measures 206 to 283 characters, and the event source pair 590 to 667 before the
two tags were added to its first statement, which cost about 100 more. So about 19 entries
of the longest kind fit; measure again when it is built. rdk counts, at the longest possible names, and
refuses a policy that is too long. More policies can be attached later.

### What the boundary must allow

An execution role can do only what both its own policy and the boundary allow. The
queue example adds this to the boundary:

```json
{
  "Sid": "JobsConsume",
  "Effect": "Allow",
  "Action": ["sqs:DeleteMessage", "sqs:GetQueueAttributes", "sqs:ReceiveMessage"],
  "Resource": "*",
  "Condition": {
    "StringEquals": {
      "aws:ResourceTag/rdk:project": "acme",
      "aws:ResourceTag/rdk:environment": "dev"
    }
  }
}
```

It says "this project's queues", not which queue. The role's own policy names the
queue. A service whose data actions do not read tags needs `without_tags` on
the profile.

### Roles that a module creates

A module may create a role already, if it uses the path, the boundary, the names
and the tags. IAM refuses it otherwise. Such a role can do no more than the
boundary allows.

It can be passed only to Lambda. So a module cannot, in v1, use a service
that needs a role of its own: EventBridge Scheduler, Step Functions, an API
Gateway authoriser role. Two later fields would open this without changing
anything here: the services a role may be passed to, and what the module's own
roles may do, for the boundary. Attaching managed policies stays refused.

Service-linked roles are not supported in v1: the role cannot create one.

### Reviewing it

1. The pull request shows the definition, the changed `roles.yaml` and the
   bootstrap README, which lists each addition, its definition and any
   `without_tags` reason.
2. An administrator runs `bootstrap.sh`, as now. It prints the same list before
   asking to go ahead.

The pipeline cannot do this itself. It may not touch CloudFormation. **A merged
definition therefore grants nothing.** Only an administrator does.

### Knowing whether the deployed roles are enough

`TemplateSha256` becomes the hash of this repository's rendered template. A
difference stays a warning. `RolesVersion` keeps its meaning, the version of the shared
base, and **does not change**: the base does not change.

Neither says whether an addition is deployed. So the stack also outputs a short
fingerprint of each addition, and `environments.json` lists the ones the
repository needs, with their definitions.

| Deployed roles | Plan | Apply |
|---|---|---|
| Have every addition needed | nothing | goes ahead |
| Lack one | warns | **stops before Terraform**, naming the definition and `bootstrap.sh` |
| Have more than needed | notice | goes ahead |

That gives an order for changes:

| Change | Order |
|---|---|
| Add a permission | open the pull request, run `bootstrap.sh` from it, merge |
| Remove a permission | merge and let the apply destroy the resources, then run `bootstrap.sh` |
| Remove an `access` profile | the same, and **never the bootstrap first**: see below |
| Swap one for another | do it as an addition, then a removal: two changes |

The last is awkward. In one change, bootstrapping first removes the permission to
destroy the old resource. The apply then fails part way, and restoring the old
entry fixes it. The bootstrap script says when it is about to remove an addition.

**Removing an `access` profile from the boundary too early fails in silence.** When it was
tried, the function stopped receiving messages after about four minutes, and the event
source mapping still said `Enabled`. No deployment fails and nothing reports it; messages
wait in the queue until they expire. So `bootstrap.sh` must name the functions that
lose access, and ask, before it removes a profile. The README must give the order.

**After a bootstrap, wait a few minutes.** A changed policy took two to three minutes to
have its effect at API Gateway. An apply straight after may be refused once; a re-run
continues from where it stopped. The script should say so when it finishes.

### When the declaration is too narrow

If a needed permission is not declared at all, rdk cannot know. Terraform fails
part way with an access error. The pipeline already turns each Terraform error into
an annotation with the resource's address. For an access error under a raw
module, the annotation will also say:

> The deploy role may not do `sqs:TagQueue`. If the module needs it, add it to
> `permissions` in `jobs.yaml`, then bootstrap again.

After that, a re-run continues from where it stopped. The plan cannot find this
earlier, because the plan role only reads. The plan role gets no additions, so a
data source that `ReadOnlyAccess` cannot read, such as a secret's value, does not
work in v1.

### Guarantees that weaken

| Today | With a raw definition |
|---|---|
| Every repository has the same roles, so reading them once is enough | An administrator must read each repository's additions |
| The apply role has only services that rdk studied and tested | It has any service the repository declares. rdk checked the form of the entry, not how that service behaves |
| Everything it changes has the project's tags | Not with `without_tags`, which can reach other projects |
| Every execution role can do only what rdk's kinds offer | The boundary also allows what `access` declares |
| rdk's connections are the full list of who can reach what | Declared connections are listed too, but a module can write a policy that it does not declare |
| Names, log retention and similar policy are applied everywhere | Inside a module they are passed in, not enforced (DD-5) |
| Every environment has the same resources | A module can break this |

These stay: no role without the boundary; no change to the boundary, the deploy
roles, the state bucket or any stack; no removing rdk's tags; nothing granted
without an administrator.

## 4. Narrowing the roles for built-in kinds

The backlog says that limiting each repository's roles to the actions of the kinds
it uses lands in the same pull request. **It is split from this work (decision 1), to be done
later or not at all.**

- Its reason was the order: narrow roles must not arrive before there is a way to
  widen them. Building the way to widen first satisfies that.
- Most of the gain has arrived. Since DD-21, a service without a kind is refused.
  What remains is limiting `lambda:*`, `logs:*` and `s3:*` on resources that already
  carry the project's names and tags.
- It costs more than it did. Lists of actions use policy size. A provider upgrade
  can need a new action and so break a deploy. Each first use of a kind would need
  another bootstrap, which is a poor trade for someone starting to use rdk.
- It would touch every existing project's roles. Raw Terraform touches none.

The one part worth having soon is a repository with no buckets losing `s3:*`. The
per-repository template makes that cheap whenever it is wanted.

## 5. Providers

- **AWS only in v1.** The provider version is rdk's exact pin. A module may state a
  constraint, and it must admit the pinned version, or `init` fails. The skeleton
  states none, so an rdk upgrade cannot break it by itself.
- **Another provider fails** at `init -lockfile=readonly`: rdk's lock file has no
  hashes for it. Supporting one means rdk accepting hashes from the user, because
  `rdk apply` is offline. That can be added later.
- **Tags** arrive through the provider's `default_tags`. A module must not set
  `rdk:` tags, and must not have a `provider` block: that would lose the tags and
  the account check. Terraform accepts such a block, so rdk cannot rely on it to
  refuse. Creating most things then fails, because the role needs the tags.
- **Other regions** need no provider alias. Since version 6 of the provider, most
  resources take `region = "us-east-1"`. That covers a CloudFront certificate.
- **What rdk checks** in a user's module: that the directory exists and has a
  `.tf` file. It does not read the Terraform (rule 1 needs no more, and a half
  parser would be wrong). The pipeline's `init`, `validate` and `plan` check the
  rest on every pull request.

Improved Defaults and the version pin do not cover a user's module. An rdk release
that moves to a new major version of the provider may need changes in it. The release
notes must say so.

## 6. What rdk passes in

One input, `rdk`, always:

| Field | Example | Use |
|---|---|---|
| `name` | `acme-dev-jobs` | From the naming policy. Use it, or add a suffix: `"${var.rdk.name}-failed"` |
| `log_group_name` | `/acme/dev/jobs` | The same for a log group, whose name is a path and cannot be made from `name` |
| `environment` | `dev` | |
| `environment_type` | `development` | For sizes and retention |
| `role_path` | `/rdk/acme/dev/` | Required on a role the module creates |
| `permissions_boundary_arn` | `arn:aws:iam::…:policy/acme-dev-rdk-boundary` | The same |

One object, so that rdk can add a field without breaking existing modules: Terraform
drops an attribute that the module's own type does not list. A test runs a module that
lacks `log_group_name`. Tags
are not in it, because the provider adds them.

`name` is at most 64 characters, like a Lambda's. A module that adds a suffix must
watch the service's limit. rdk checks that no two raw definitions share a name. It
cannot see suffixes: a module `jobs` that makes `acme-dev-jobs-failed` can collide
with a definition called `jobs-failed`.

### A bucket's outputs wait

S3 ignores a bucket's tags in permission checks until that is turned on
(`aws_s3_bucket_abac`), and the deploy role may change only what is tagged. A
notification that a raw module adds could run before, or be removed after it is turned
off. In the Sandbox, 2 of 4 replacements of a bucket were refused that way, and running
again did not help. So each output of the bucket's module waits for that setting and for the
public access block; with both, 12 of 12 succeeded. The recovery for a bucket that is
stuck is in `docs/errors.md`, under `AccessDenied`. This
changes the vendored `s3-bucket/outputs.tf` of every project with a bucket, and no
resource: a test plans a deployed bucket, with a policy made from its ARN, and expects
nothing to change. The Lambda's outputs need nothing: a function has its tags from the
moment it is created.

**Replacing a bucket under the same name takes two applies.** The pipeline never does this:
it takes a manual `-replace` or a taint. The new bucket has the name and the ARN of the old
one, and both are known in the plan, so Terraform sees no change in what is set on the
bucket: access by tag, and a raw module's own bucket policy. Those went with the old bucket.
The next plan finds them missing and adds them, so apply again straight afterwards. (Seen in
offline plans, with an imitation of S3 that has no policy; not tried in AWS.)

### A function's first variables

The provider (6.75.0) hides a change from no environment variables to some if **any** of
them is not known until the apply, as when a function's first connection leads to something
new. It means to hide a change to an empty list, and it reads a map with an unknown value as
empty. If nothing else about the function changed, the apply succeeded, the function had no
variables, and a second apply added them. If something else did change, as new code would,
the apply failed with "Provider produced inconsistent final plan". This was so before raw
Terraform too.

From one variable to others there is no such trouble. So a function with no connections has
the variable `RDK_CONNECTIONS`, with the value `none`; one with connections has only theirs.
Upgrading **changes each deployed function that has no connections once, in place**. One that
has connections is not changed, and nothing is replaced.

One case is left, and **it cannot be met yet**. If a function without connections was last
deployed by an older rdk, and its first connection comes in the same deployment as the
upgrade, a value that is not known until the apply would still hide the variables. But a
Lambda can connect only to a bucket today, whose name and ARN are both known in the plan.
Once it can connect to a raw module (`access`), the advice is to deploy the rdk upgrade
first, then add such connections. `docs/errors.md` has both signs of it.

**When a definition can set variables itself** (the future `environment:` field), those count
as some variables: a function that has any needs no `RDK_CONNECTIONS`, whether or not it has
connections. `RDK_CONNECTIONS` is a reserved name, which that field must refuse.

## 7. A project that is already deployed

| Event | Effect |
|---|---|
| Upgrade rdk, no raw definition | Each function with no connections gets the variable `RDK_CONNECTIONS`, once and in place (*A function's first variables*). No other resource changes. The bucket module's outputs wait for one more thing. The roles template is the same, so no bootstrap |
| Add the first raw definition | The roles stack is updated in place: a new policy, and perhaps a wider boundary. Existing functions, roles and buckets are not touched |
| Connect an existing Lambda to it | Its role policy and environment variables change in place |
| Change a permission | The managed policy or the boundary gets a new version, in place |
| Remove a raw definition | Its resources are destroyed. Nothing else changes |
| Rename one | Its resources are destroyed and made again |

Changing the policy's document does not replace it. Changing its description
would, so the description is fixed text.

Adding one raw definition always needs one bootstrap for each environment,
even with no `permissions`, because the event source statements arrive then.

## Example A: a nightly Lambda

**Before** (this document's first draft):

```yaml
kind: terraform
name: nightly
description: Runs the report at 2am New Zealand standard time
inputs:
  function_arn: { ref: report.function_arn }
  schedule: cron(0 14 * * ? *)
permissions:
  - actions: ["events:*"]
    names: ["rule/*"]
```

**After:**

```yaml
kind: terraform
name: nightly
description: Runs the report at 2am New Zealand standard time
inputs:
  schedule: { value: "cron(0 14 * * ? *)" }
outputs:
  rule_arn: { description: ARN of the schedule's rule }
connections:
  report:
    - profile: invoke
      service: events.amazonaws.com
      source: rule_arn
permissions:
  - actions: ["events:*"]
    names: ["rule/*"]
```

```hcl
resource "aws_cloudwatch_event_rule" "this" {
  name                = var.rdk.name
  schedule_expression = var.schedule
}

resource "aws_cloudwatch_event_target" "this" {
  rule = aws_cloudwatch_event_rule.this.name
  arn  = var.report.function_arn
}

output "rule_arn" { value = aws_cloudwatch_event_rule.this.arn }
```

**Is it better?** The YAML is six lines longer. The Terraform loses its permission, also
six lines, and gains an output. The total is about the same. The gain is that rdk makes the
permission, and knows that `nightly` runs `report`. The report's own file still does not
mention the schedule; the README does.

**Extra permissions:** the one statement shown in section 3. Rules support names and
tags. The boundary does not change: EventBridge calls the function through the
function's own policy, which rdk writes.

**One catch.** AWS calls scheduled rules a legacy
feature and recommends EventBridge Scheduler. Rules still work, but have no time
zones. Scheduler fits badly: a schedule has no tags of its own (only its group does), and
it needs a role passed to it, which v1 does not allow.

## Example B: an HTTP API

**Before:**

```yaml
kind: terraform
name: web-api
description: Public HTTP API in front of the site function
inputs:
  function_arn: { ref: site.function_arn }
outputs:
  url: Address of the API
permissions:
  - actions: ["apigateway:*"]
    ids: ["/apis", "/apis/*", "/tags/*"]
```

**After:**

```yaml
kind: terraform
name: web-api
description: Public HTTP API in front of the site function
outputs:
  url: { description: Address of the API }
  execution_arn: { description: ARN that the API calls functions with }
connections:
  site:
    - profile: invoke
      service: apigateway.amazonaws.com
      source: execution_arn/*/*
permissions:
  - actions: ["apigateway:*"]
    ids: ["/apis", "/apis/*", "/tags/*"]
```

```hcl
resource "aws_apigatewayv2_api" "this" {
  name          = var.rdk.name
  protocol_type = "HTTP"
}

resource "aws_apigatewayv2_integration" "this" {
  api_id                 = aws_apigatewayv2_api.this.id
  integration_type       = "AWS_PROXY"
  integration_uri        = var.site.function_arn
  payload_format_version = "2.0"
}

resource "aws_apigatewayv2_route" "this" {
  api_id    = aws_apigatewayv2_api.this.id
  route_key = "$default"
  target    = "integrations/${aws_apigatewayv2_integration.this.id}"
}

resource "aws_apigatewayv2_stage" "this" {
  api_id      = aws_apigatewayv2_api.this.id
  name        = "$default"
  auto_deploy = true
}

output "url" { value = aws_apigatewayv2_api.this.api_endpoint }
output "execution_arn" { value = aws_apigatewayv2_api.this.execution_arn }
```

**Is it better?** Four lines more YAML, five fewer of Terraform. `execution_arn/*/*` is the worst
part: it means "any stage, any method", and the author has to know that. It was the same
in Terraform. That the public can call this API is still only in the description.

**Extra permissions:** `apigateway:*` on `arn:aws:apigateway:*:*:/apis` and `/apis/*`, with
both tags, and on `/tags/*` **without any condition**. With one there, any later change
of a tag on the project's own API is refused. Taking over another API by giving it the
project's tags was still refused without it. rdk should add this statement itself for an
entry with `/tags/*`, and not ask for a `without_tags` reason, as it opens nothing that was
found. The boundary does not change.

**This is the awkward one.** AWS chooses an API's id, so names cannot limit it and
only tags can. Routes, integrations, authorizers and deployments cannot have tags, but
do count their API's (measured; AWS documents it only for REST APIs). So they need no
`without_tags` entry.

**Stages are the hole.** A stage can have tags, and those in the request to create one
override the API's. So the deploy role can create a stage, with the project's tags, on
**any** HTTP API in the account. A stage that deploys automatically can publish an API
that its owner had not deployed yet.

A denial closes it:

```json
{
  "Sid": "NoTaggedStages",
  "Effect": "Deny",
  "Action": "apigateway:POST",
  "Resource": "arn:aws:apigateway:*:*:/apis/*/stages",
  "Condition": { "Null": { "aws:RequestTag/rdk:project": "false" } }
}
```

The provider puts the tags on every stage, so with this the module above cannot make its
own either. It must use *quick create*, where AWS makes the integration, the route and the
stage with the API:

```hcl
resource "aws_apigatewayv2_api" "this" {
  name          = var.rdk.name
  protocol_type = "HTTP"
  target        = var.site.function_arn
}
```

This form was tried in the Sandbox: created, updated, planned again with no changes, and
destroyed. The connection then needs `permission_first: false`, since the API is made from the
function's ARN. The module has no control of the stage: no throttling, logs or settings of
its own. Which of the two rdk should give is the open decision in *Still to decide*.

Two other ways round it:

- **A function URL** needs no `permissions` entry at all. It belongs to the
  function, whose names and tags already limit it. It has no custom domain or
  routes, but is enough for a first real use. It is not a connection: the module
  calls nothing, but changes who may call the function. So it takes the ARN by reference
  and makes its own permission, which rdk cannot describe. If it is used much, it
  should be a field of the `lambda` kind.
- **Access logs** on an API need log-delivery permissions on `*`. The example leaves
  them out.

## Example C: a queue that feeds a Lambda

**Before**, in two files, and still with nothing to say that the queue feeds the function:

```yaml
kind: terraform
name: jobs
description: Queue of jobs for the worker, with a queue for failures
inputs:
  function_arn: { ref: worker.function_arn }
outputs:
  queue_arn: ARN of the queue
  queue_url: URL of the queue
access:
  consume:
    actions: [sqs:ReceiveMessage, sqs:DeleteMessage, sqs:GetQueueAttributes]
    resources: [queue_arn]
permissions:
  - actions: ["sqs:*"]
    names: ["*"]
---
kind: lambda
name: worker
# ...
connections:
  jobs:
    - profile: consume
```

**After**, in one. `worker` needs no change:

```yaml
kind: terraform
name: jobs
description: Queue of jobs for the worker, with a queue for failures
outputs:
  queue_arn: { description: ARN of the queue }
  queue_url: { description: URL of the queue }
access:
  consume:
    description: Take jobs from the queue
    actions: [sqs:ReceiveMessage, sqs:DeleteMessage, sqs:GetQueueAttributes]
    resources: [queue_arn]
connections:
  worker:
    - profile: poll
      access: consume
permissions:
  - actions: ["sqs:*"]
    names: ["*"]
```

```hcl
resource "aws_sqs_queue" "failed" {
  name                      = "${var.rdk.name}-failed"
  message_retention_seconds = 1209600
}

resource "aws_sqs_queue" "this" {
  name                       = var.rdk.name
  visibility_timeout_seconds = 180
  redrive_policy = jsonencode({
    deadLetterTargetArn = aws_sqs_queue.failed.arn
    maxReceiveCount     = 5
  })
}

resource "aws_lambda_event_source_mapping" "this" {
  event_source_arn = aws_sqs_queue.this.arn
  function_name    = var.worker.function_arn
}
```

```hcl
output "queue_arn" { value = aws_sqs_queue.this.arn }
output "queue_url" { value = aws_sqs_queue.this.url }
```

**Extra permissions:**

| Where | What |
|---|---|
| Deploy role, declared | `sqs:*` on `arn:aws:sqs:*:*:acme-dev-*`, with both tags |
| Deploy role, built in | the two event source statements |
| The Lambda's role | the three `consume` actions, on this queue |
| Boundary | the three `consume` actions, on queues with both tags |

A function that sends jobs would connect to a second profile, as it would to a bucket:

```yaml
access:
  send:
    description: Add a job
    actions: [sqs:SendMessage]
    resources: [queue_arn]
    values: [queue_url]
```

**Is it better?** Yes. One declaration in place of two that pointed at each other, and
rdk now knows that jobs flow from the queue to the worker while the permission runs
the other way. The cost: the worker's file no longer mentions the queue that its role
may read. The README lists it under the worker.

## What this must not prevent

Two later features are in the backlog: automatic documentation with diagrams, and
tests of IAM. Neither is built here. This section says what they need from the
definitions, so that no file has to change for them.

### Documentation and diagrams

From the definitions alone, offline and always in the same order, rdk can list every
node (each definition, with its required description) and every declared edge. For
the examples:

| Edge | Type | Data | Permission held by | On | Made by | In words |
|---|---|---|---|---|---|---|
| `nightly` → `report` | invoke | to `report` | `events.amazonaws.com`, for `rule_arn` | the function | rdk | nightly calls report through events.amazonaws.com |
| `web-api` → `site` | invoke | to `site` | `apigateway.amazonaws.com`, for `execution_arn/*/*` | the function | rdk | web-api calls site through apigateway.amazonaws.com |
| `jobs` → `worker` | poll | to `worker` | the role of `worker` | `queue_arn` | rdk | jobs feeds worker: "Take jobs from the queue" |

Missing, and whether it can wait:

| Missing | Can it be added later? |
|---|---|
| Why a connection exists, in the author's words | Yes: an optional `description` on the entry. **Reserve the name now**: no offer may have a setting called `description` |
| Which way data goes for an `access` profile (`send`, `consume`) | Yes: an optional field on the profile. Until then such an edge is drawn from consumer to target, with no claim about data. For `invoke`, `poll` and buckets, rdk knows |
| The public, and third parties | Yes: a new kind |
| What a bare reference is for | Yes: an optional `description` beside `ref`. Until then the edge is drawn as undescribed |
| What is inside a module | No, by design. It is one node |

### More documentation fields

The user plans more fields like `description` on every kind. This was checked against how
rdk reads files today:

- **A newer rdk and an older file:** an optional field that is absent changes nothing.
  So new documentation fields must be optional.
- **An older rdk and a newer file:** it stops with `unknown-field` (or, in a connection,
  the same for a setting), names the field, and writes nothing. It does not say that a
  newer rdk may be needed. It never ignores a field.
- **Room to grow:**

| Place | Shape | Room? |
|---|---|---|
| A definition | mapping | yes |
| A connection entry | mapping of settings | yes, if rdk's own names are kept free of offers' settings |
| An `access` profile | mapping | yes |
| A `permissions` entry | mapping | yes |
| An output | was a string | **no. Changed here to a mapping** |
| An input | was a value or `{ ref: … }` | **no. Changed here to a mapping with `value` or `ref`** |
| A Lambda's `input` and `output` types | mapping with one key | yes |

- `description` exists and is required on `lambda`, `s3-bucket` and `environment`. The
  `config` file has none. Here it is also required on a raw definition, an output and an
  `access` profile, because rdk cannot work out what those are, and a required
  field cannot be added later.
- **A Lambda's `description` is also sent to AWS**, with a limit of 256 characters, and a
  bucket's becomes a tag. So longer documentation needs its own field; changing it then
  deploys nothing.
- Nothing built so far has to change shape. `outputs` and `inputs` above were only in the
  draft. rdk's schema can hold a mapping of mappings already, but its keys may not
  contain `_`, which output names need.

### Tests of IAM

Three ways to decide whether an access is allowed:

| | Access Analyzer custom checks | IAM policy simulator | rdk's own evaluator |
|---|---|---|---|
| Question it answers | Does this policy allow **anything** beyond that one? Does it allow these actions on these resources? Does this resource policy allow the public? | Is **this one** call allowed? | the same |
| Kind of answer | For every possible request | For the request given | For the request given |
| Can show "allowed" | Not directly: it reports only that a policy *might* allow more | yes | yes |
| Boundary | Not combined: each call takes one policy (two, to compare) | yes, one | yes |
| Resource policies | One at a time, by itself | One, with the role's; not for roles. The caller **cannot be an AWS service**, so it cannot test `invoke` | no; it would have to be added |
| Conditions and tags | Compared as part of the policy, when comparing two. The other check has no way to give a condition's value | The test supplies every value. It does not know which services really send a tag | The same, for the operators it knows |
| Credentials | yes | yes | none |
| Network | the Access Analyzer endpoint in a region | the IAM endpoint | none |
| Cost | $0.0020 a check | none listed | none |
| Is it AWS's own answer? | yes | yes, but AWS says it can differ from the real thing | no, a model |

Ten roles, with two checks each in three environments, would cost 12 cents a run.

**Where they would run.** `rdk apply` stays offline. The pipeline has credentials:

- **On the plan's JSON.** It shows the policies inside a raw module too. But **a policy
  that names a new resource is not in it**: the ARN is unknown until apply, so the whole
  policy is. (A bucket of rdk's is the exception, as rdk writes its ARN out.) A test on the plan alone would pass a first deployment without looking, or
  could only report "not known yet". AWS's own validator for Terraform has the
  same limit.
- **After an apply to a development environment.** Everything is known, and every
  environment has the same resources (rule 4), so a fault is found before production.
  This is the one to rely on, with the plan as an earlier warning.
- The plan role's `ReadOnlyAccess` includes the Access Analyzer checks and the simulator.
- **The simulator, as measured.** It applies the boundary, whether attached to the role or
  given to it, and agreed with AWS wherever both were tried. It does not look up a
  resource's tags: the test must give them. It cannot act as an AWS service.

**What would be asserted.** Most can come from the connections:

- *Allowed:* for each edge, each declared action on the declared resource, with the
  role's policy and the boundary together.
- *Refused:* each role's policies allow nothing beyond its declared edges and what its
  kind always needs. That is one Access Analyzer comparison for each policy, and it also finds a
  connection that a module did not declare. Another environment's and another
  project's resources are refused.
- *Permissions on functions:* only the declared services and sources. The simulator
  cannot answer this. Access Analyzer can compare a function's policy with an expected
  one, going by its documentation, but a plan holds the parts of each permission and not
  the finished policy, so rdk would put it together or check the parts itself.
- *Written by the user:* what no declaration says, such as "`site` can never delete
  a photo", so that a later connection which allows it fails a test.

A test derived from the connections cannot find a connection that is itself too
wide. Only the last kind can.

**What must be recorded now:** for each edge, who holds the permission, the actions, the
resources, and who made it. The graph in section 2 has them. Declared outputs are also
outputs of the root module, so the real ARNs can be read after an apply. A module's own
roles are found in the plan or state by the module's address. If it has several, which one a
connection is for is unknown; an optional field can say so later.

## 8. Test plan

### Without AWS

- Golden tests: the three examples; a repository without raw definitions, whose
  output must not change at all.
- One edge list for the three examples, as in the table above.
- Errors for each rule above, each with its file and field.
- The model of IAM in rdk's suite, with the additions: another project's queue,
  rule or function is refused, and each denial still holds.
- `init`, `validate` and a mock apply of the three examples with rdk's real
  provider lock.
- Policy sizes at the longest names.
- The pipeline's scripts against a stack that lacks an addition, has too many, or
  has the wrong fingerprint.

### In the Sandbox account

These questions came first, because an answer could change the design. The next section
has the answers:

1. Do routes and integrations of an HTTP API count their API's tags?
2. When a queue, rule, API or event source mapping is created with tags, does
   `aws:ResourceTag` match in that request? AWS says so in general, and S3 was an
   exception (DD-21). If one does not, rdk adds a creation statement that uses
   `aws:RequestTag`, at a cost in size.
3. Does `arn:aws:apigateway:*:*:/apis` match, when the real ARN has no account?
   The IAM guide says `*` stands for any combination of characters, and its
   examples include none.
4. Do the event source statements refuse another project's function, for update and
   delete as well?
5. Do SQS and Lambda respect the boundary when a mapping is created and polled?
6. Does an S3 notification succeed the first time, with rdk's permission made first?

For each example: create, use it for real, plan again with no changes, update,
destroy, three times; the refused cases; and the account's inventory unchanged at
the end.

Last, an upgrade in place: deploy a Lambda and a bucket with today's rdk, upgrade,
add example C, and check that nothing was replaced.

### What the Sandbox tests found

On 2026-12-25, with policies written by hand in the form of section 3.

| Question | Answer |
|---|---|
| 1. Do an HTTP API's parts count its tags? | Yes: routes, integrations, authorizers and deployments. Not a stage that is created with tags of its own (example B) |
| 2. Do tags count when a resource is created? | Yes, for queues, rules and event source mappings. No separate creation statement is needed |
| 3. Does `*` match the empty account in an API's ARN? | Yes: the policy with `arn:aws:apigateway:*:*:/apis` worked. `/tags/*` must have no condition (example B) |
| 4. Do the event source statements refuse another project's function? | Only with both tags as well as the function's name |
| 5. Is the boundary respected when a mapping polls? | Yes: when the entry was removed, polling stopped after about four minutes, in silence |
| 6. Does a notification succeed the first time? | Yes: 3 of 3 applies, and 10 of 10 tries with the CLI |

Also found:

- **Replacing a bucket that has a notification was refused** in 2 of 4 tries, with
  `s3:PutBucketNotification`, and stayed so on every re-run. Terraform had turned access by
  tag off at the same time. See *A bucket's outputs wait*.
- `events:PutRule` overwrites an untagged rule whose name fits (section 3).
- A changed policy took two to three minutes to have its effect at API Gateway (section 3).
- **`ReadOnlyAccess` includes `sqs:Receive*`.** The plan and apply roles can take messages from
  any queue in the account. That is more than reading: a message that is received is hidden
  from its consumer for a while, and may end in the queue for failures. This is so today,
  without raw Terraform.
- The IAM policy simulator agreed with AWS in every case where both were tried; see *Tests
  of IAM*.

### What the live test of pull request 1 found

On 2026-12-25, in the Sandbox, with the roles as rdk makes them: by hand with the
pipeline's own scripts, and then through the real workflow. There were two rounds: the
second had the fixes for what the first found.

- **It works end to end.** An object put in a bucket ran the function. Creating and
  destroying everything worked five times in a row. A plan afterwards had no changes.
- **Replacing the bucket** worked five times in five in each round, and in the second an
  upload ran the function after each. One replacement needed a second apply, only because the
  test had left an object in the bucket, and a bucket that holds objects is never deleted.
- **One upload was never delivered.** It came about four seconds after a replacement, and there
  was no invocation, error or throttle. Later uploads all ran, 30 of 30 in the first
  minute after the last three replacements. The cause is not proven; S3 may need a moment
  before a new notification takes effect. `docs/errors.md` tells users.
- **A CloudWatch Logs subscription filter** that calls a function was deployed with the apply
  role, as a bucket's notifications were.
- **An upgrade in place** of a deployed project, from the rdk before raw Terraform, made one
  change: the function without connections got its variable. Nothing was replaced, and the
  next plan had no changes.
- **A bad source is refused**: a null one, one that is not an ARN, one with no account, and
  one that is null only once it is applied. Each stack could then be destroyed, or
  corrected and applied.
- **A role without the boundary is refused** by IAM.
- **AWS does refuse a second permission with the same statement id.** With the fixed id that
  rdk had, and `create_before_destroy`, three applies in a row failed. With the ending that
  the provider makes, a change of the source, of the service, and of both each worked the
  first time.
- **A function's first variables were lost** in the first round (*A function's first
  variables*). With the fix, a first connection to a new bucket set them in one apply: alone,
  together with new code, and in the same deployment as the upgrade. So did a value from a
  raw module that was not known until the apply. No definition can make such a connection
  yet, so for that the test edited `connection_values` in the generated `main.tf.json`.
- **A module that was not committed** passed the `check` job in the first round, as rdk was a
  development build, and the plan then failed with only "Unreadable module directory". In
  the second the check job failed, and named the module.

### Through the workflow

- A pull request that adds a definition: the plan warns that the roles lack it.
- A merge without bootstrapping: the apply stops before Terraform.
- Bootstrap, re-run: it deploys, and a message reaches the function.
- A missing action: the annotation names the definition.
- Removal in the documented order.

### Pull requests

1. **The kind, and connections to functions and buckets.** References, inputs, outputs, the
   skeleton, the call, `invoke`, and what the graph records. Usable at once for what the
   deploy role can already do: a bucket's notifications, a CloudWatch Logs subscription
   filter, and a function URL. Live tests: an object put in a bucket runs a function
   (question 6); a subscription filter; a function URL.
2. **Deploy permissions.** The template for each repository, the fingerprints, the event
   source statements, the README and scripts. Live tests: examples A and B, and the refusals
   above, with the statements rdk writes. (Both forms of B, with a stage and with quick
   create, were tried with policies written by hand.)
3. **Access.** Offers from a raw definition, `poll`, and the boundary. Live test: example
   C, the order for removing a profile, and the upgrade.

### What pull request 1 has

Everything in it as above, and these changes to the design:

- **An unbuilt part is refused, not ignored.** `permissions`, `access` and `profile: poll` get
  the error `not-supported-yet`, and a raw definition offers no connections.
- **The deploy role covers only** Lambda functions, log groups, buckets and roles for Lambda,
  so `invoke` can be deployed today for a bucket's notifications and for a CloudWatch Logs
  subscription filter on one of the project's log groups. The README in `rdk-managed/` lists
  what the role covers.
- **The checks after review:** a source must be an ARN with an account; a declared output must
  exist; a lost directory is an error.
- **The orphan warning is narrower**, and a new module's files appear together: see *The
  module directory*.
- **A connection has no `description` field yet**, but no offer may have a setting of that
  name, so it stays free.
- **References and outputs are checked where connections are resolved**, so the graph holds
  them and the README lists them from both ends.
- **A Lambda that connects to a Lambda gets another error**, `connection-capability-missing`
  and not `connection-target-no-offer`, as a Lambda now has an offer that only a raw
  definition can take up.
- An input's value may not be a number with a decimal point, unless quoted. It then arrives
  as text: a variable of type `number` converts it, and one of type `string` keeps it, as a
  version such as `1.10` needs.

The answers to the questions above are for pull requests 2 and 3, except the last, which
is for this one.

## Changes to earlier decisions

- **DD-5:** settles its open points on inputs and outputs, and on providers. A raw
  definition takes part in connections as a consumer and as a target.
- **DD-6:** an offer can come from a definition, not only from a kind. The Lambda gets
  an offer. A connection can put a policy statement on the target's role. "Consumer"
  now means the definition that starts or feeds the work, so a trigger is declared by
  its source. DD-6 and the connections spec had expected the function to declare a
  bucket's notification (decision 6).
- **DD-12:** built for raw inputs first, as a mapping with `value` or `ref`. Cycles are left
  to Terraform. Its rule for choosing between a reference and a connection stands, and
  its hint about a missing connection becomes decision 7.
- **DD-21, DD-22:** the roles template is no longer the same for every repository.
- **DD-11:** its step 6, docs and diagrams, is unchanged. The edges above are its input.
- **Backlog:** the narrowing item is no longer tied to this work (decision 1).

## Still to decide

**May a module make a stage of an HTTP API?** (For the user. Needed for pull request 2.)

| | Closed | Open |
|---|---|---|
| Another project's API in the account | Safe | The deploy role can add a stage to it, and so publish it |
| The module | Quick create only: no control of the stage | Anything |

**Recommended: closed by default, and opened by an explicit entry with a written reason.**
That is what decision 3 does for every other permission that reaches past the project's
tags. An account with one project loses nothing by opening it.

*Can the form say it?* Yes, with no new field, but with a rule of its own. An entry only
allows, and cannot lift a denial. So:

- rdk adds the denial whenever an entry's actions and `ids` cover the creation of a stage, as
  `apigateway:*` on `/apis/*` does.
- This entry removes the denial, and the reason is shown at the bootstrap like any other:

  ```yaml
  - actions: ["apigateway:POST"]
    ids: ["/apis/*/stages"]
    without_tags: The API needs its own throttling, so the module makes the stage
  ```

- For this entry alone, rdk should add no statement. The one for `/apis/*` already allows the
  creation, and an allowance without tags would be wider than needed.
- The reason must be on an entry with exactly that id. A `without_tags` on a wider one must not
  open stages by accident.

## Decisions

All seven are the user's, made on 2026-12-25. Each took the recommendation of the draft.

1. **The narrowing is split out**, and stays in the backlog. The deploy role keeps every
   Lambda, log and bucket action on the project's own resources. Keeping it in this
   work would have delayed first use and made every new kind need a bootstrap.
2. **Each repository has its own roles template, approved by running the bootstrap.**
   Whoever runs it must read the additions, and each new permission is a manual step.
   One broad template for everyone has no such step, but gives every repository
   services it does not use.
3. **Entries without the tag limit are allowed**, with a written reason that the
   bootstrap shows. Such an entry can reach other projects in the account. Refusing
   them is safer, but rules out some services completely.
4. **Services that need their own role are left out, for now.** Schedules use
   EventBridge rules, which AWS calls legacy, and Step Functions must wait. Including
   them would add two fields and a wider boundary to the third pull request.
5. **Only the AWS provider, for now.** A module cannot use `random`, `cloudflare` or
   others. Including them means the user supplying lock-file hashes by hand.
6. **A trigger is declared by its source**: the schedule, API or queue names the
   function. It is one rule for every trigger, and the module needs the function's ARN
   anyway. A function's own file does not say what calls it; the README does. Built-in
   triggers (a bucket's notifications) follow the same rule, so it is hard to change later.
   The alternative was the function naming its triggers. rdk would then pass the
   function's ARN backwards to a module that does not know its name, and each `access`
   profile would have to say which way the work flows.
7. **A reference with no connection is allowed, and listed as undescribed.** Some uses are
   not connections: a dashboard needs a function's name. Someone can still wire a
   trigger by reference, and rdk will neither create the permission nor test it. A
   warning would repeat on every `rdk apply` for the honest cases too, and refusing
   would rule those cases out.
