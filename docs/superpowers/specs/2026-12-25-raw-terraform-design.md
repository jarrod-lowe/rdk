# Raw Terraform (`kind: terraform`)

**Status:** DRAFT (2026-12-25), for review. Nothing here is built. The decisions
for the user are at the end.
Builds on DD-5 (the escape hatch), DD-6 (connections), DD-12 (references), DD-21
and DD-22 (the deploy roles and the boundary). Picks up the backlog item "Narrow
the GitHub deploy roles to what each repo uses".

## In short

- A definition of `kind: terraform` calls a Terraform module that the user owns,
  in `terraform/<name>/`. rdk writes the module's skeleton once and the call to it
  every time.
- Values cross the boundary as references: `{ ref: worker.function_arn }`.
- The definition lists the extra AWS permissions the deploy needs. rdk puts them in
  the repository's own roles template. An administrator reads and deploys them,
  with the bootstrap script that exists already.
- A Lambda connects to a raw resource as it does to a bucket. The definition says
  what access it offers, and rdk writes the role policy, the environment variables
  and the boundary.
- Adding this to rdk changes nothing for a project that does not use it, and
  using it replaces nothing that exists.

## Why now

Nothing in rdk can trigger a Lambda, so nothing real can be built with it. This is
the smallest feature that fixes that for every trigger at once. It is also the
remaining feature most likely to change the base: it makes the roles template
differ between repositories.

## What was checked

| Claim | How |
|---|---|
| The three example modules below work with rdk's Lambda module | Terraform 1.17.3, provider 6.75.0: `validate`, and an apply with a mock provider. Not in AWS |
| A Lambda that connects to a queue whose module refers to that Lambda is not a Terraform cycle | the same run |
| A field added to the `rdk` input later does not break an older module | the same run passed one more field than the modules declare |
| A module may constrain the AWS provider, if 6.75.0 satisfies it | `init -lockfile=readonly` passes and leaves the lock file unchanged |
| Another provider (`random`) cannot be used | `init -lockfile=readonly` fails: "Provider dependency changes detected" |
| An undeclared variable or a missing directory stops the run | `init` fails, naming the module |
| Which condition keys AWS actions support | the service authorization reference |

What only AWS can settle is under *Test plan*. Two of those answers could change
the HTTP API example.

## 1. The definition

```yaml
kind: terraform
name: jobs
description: Queue of jobs for the worker, with a queue for failures
inputs:
  function_arn: { ref: worker.function_arn }
  max_attempts: 5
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
```

| Field | Required | Meaning |
|---|---|---|
| `name`, `description` | yes | As for every kind |
| `inputs` | no | The module's variables. Each value is a string, whole number, boolean or reference |
| `outputs` | no | The module's outputs that others may use, each with a description |
| `access` | no | What a connection to this resource may ask for (section 2) |
| `permissions` | no | What the deploy needs beyond what rdk's roles have (section 3) |

`inputs` may not use the name `rdk`, nor Terraform's reserved variable names
(`source`, `version`, `providers`, `count`, `for_each`, `lifecycle`, `depends_on`,
`locals`).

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

**DD-12 needs one correction.** It says cycle detection must include references.
The queue example is a cycle between definitions (`worker` connects to `jobs`,
`jobs` refers to `worker`) and it is correct: Terraform orders single outputs and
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
  variables.tf   the `rdk` input, and one variable for each of `inputs`
  outputs.tf     one commented-out output for each of `outputs`
```

- **Where.** At the repository's root, beside `handlers/`. The generated call uses
  `source: ../../terraform/jobs`.
- **Owner.** The user, as for handlers (DD-3). rdk writes the three files when the
  directory is absent, and never again.
- **Later changes.** An input added to the definition must be added to
  `variables.tf` by hand. Forgetting is an error at `init`.
- **Outputs.** Each declared output also becomes an output of the root module,
  named `<resource>_<output>`. So a missing one fails `validate`, and useful values such
  as an API's address appear at the end of the apply. An output must not be secret:
  Terraform refuses a sensitive value there, and logs are not for secrets.
- **Removal.** Remove the definition and Terraform destroys everything the module
  made. The directory stays, with a warning (`orphaned-module`), as for handlers.
- **Rename.** A rename is a removal and an addition: **everything in the module is
  destroyed and made again**, including any data in it. This is the same for every
  kind today. The user must also rename the directory; otherwise rdk writes a new
  skeleton and warns about the old one. Support for moving state is not in this
  design.
- A repository that already has an unrelated `terraform/` directory gets an
  orphan warning for each directory in it.

## 2. Connections

There are two directions, and they work differently.

**A raw module acting on a Lambda** needs a reference and nothing else. The module
takes `function_arn` and creates what it needs: an `aws_lambda_permission`, an
event source mapping. The deploy role can already add a permission to the
project's own functions. Referring to `function_arn` also makes the module wait for the
function's role policy, which an event source mapping needs.

**A Lambda using something a raw module made** needs IAM and environment
variables, and rdk owns both. It uses a connection, as for a bucket:

```yaml
kind: lambda
name: worker
# ...
connections:
  jobs:
    - profile: consume
```

The raw definition supplies the offer through `access`. Each entry is a profile:

| Field | Meaning |
|---|---|
| `actions` | IAM actions, each naming its service. `sqs:*` is refused here: a role that runs code should be narrow |
| `resources` | Declared outputs that hold ARNs. `bucket_arn/*` adds a fixed ending |
| `environment` | Declared outputs to pass as environment variables: `queue_url` arrives as `JOBS_QUEUE_URL` |
| `without_tags` | As in section 3 |

rdk then does what it does for a bucket: a policy statement on the Lambda's role,
environment variables, the README's list. It also allows the actions in the boundary
(section 3). rdk still sees nothing inside the module. It trusts the declared ARN.

The offer mechanism needs one change. Today an offer is fixed for its kind; here
it depends on the definition, so an unknown profile must be reported as the
user's error with the profiles that exist.

**Needed in v1:** both directions above.

**Can wait:** references into the built-in kinds' own fields; triggers that rdk
models itself; several entries for one target; a raw module that connects to
something for a role of its own.

## 3. Permissions

### What the deploy role has today

It can change Lambda functions, log groups, buckets and roles that have the
project's names and both of its tags. It has no other service (DD-21). Its denials
apply to every service: no one can remove or change rdk's tags, or touch the
roles, the boundary, the state bucket or any CloudFormation stack.

So a raw module can add a permission or a function URL to a Lambda today, and can
make nothing else that is new.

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
`permissions` form cannot express. These are worth building in, because every queue
and stream needs them:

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
- **Any `access` that a Lambda could use:** the boundary gains one statement for each
  profile.

Everything that varies between environments stays a stack parameter, so there is
still one template for all environments. That follows from rule 4.

**Why a separate policy.** The apply role's inline policies allow 10,240
characters and use 3,600 to 5,900. A managed policy has its own 6,144. A
statement measures 206 to 283 characters, and the event source pair 590 to 667, so
about 19 entries of the longest kind fit. rdk counts, at the longest possible names, and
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
| Swap one for another | do it as an addition, then a removal: two changes |

The last is awkward. In one change, bootstrapping first removes the permission to
destroy the old resource. The apply then fails part way, and restoring the old
entry fixes it. The bootstrap script says when it is about to remove an addition.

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
| rdk's connections are the full list of who can reach what | A module can write a resource policy that rdk does not list |
| Names, log retention and similar policy are applied everywhere | Inside a module they are passed in, not enforced (DD-5) |
| Every environment has the same resources | A module can break this |

These stay: no role without the boundary; no change to the boundary, the deploy
roles, the state bucket or any stack; no removing rdk's tags; nothing granted
without an administrator.

## 4. Narrowing the roles for built-in kinds

The backlog says that limiting each repository's roles to the actions of the kinds
it uses lands in the same pull request. **The recommendation is to split it, and to do
it later or not at all.**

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
| `environment` | `dev` | |
| `environment_type` | `development` | For sizes and retention |
| `role_path` | `/rdk/acme/dev/` | Required on a role the module creates |
| `permissions_boundary_arn` | `arn:aws:iam::…:policy/acme-dev-rdk-boundary` | The same |

One object, so that rdk can add a field without breaking existing modules. Tags
are not in it, because the provider adds them.

`name` is at most 64 characters, like a Lambda's. A module that adds a suffix must
watch the service's limit. rdk checks that no two raw definitions share a name. It
cannot see suffixes: a module `jobs` that makes `acme-dev-jobs-failed` can collide
with a definition called `jobs-failed`.

## 7. A project that is already deployed

| Event | Effect |
|---|---|
| Upgrade rdk, no raw definition | No resource changes. The roles template is the same, so no bootstrap |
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

```hcl
resource "aws_cloudwatch_event_rule" "this" {
  name                = var.rdk.name
  schedule_expression = var.schedule
}

resource "aws_cloudwatch_event_target" "this" {
  rule = aws_cloudwatch_event_rule.this.name
  arn  = var.function_arn
}

resource "aws_lambda_permission" "this" {
  function_name = var.function_arn
  action        = "lambda:InvokeFunction"
  principal     = "events.amazonaws.com"
  source_arn    = aws_cloudwatch_event_rule.this.arn
}
```

**Extra permissions:** the one statement shown in section 3. Rules support names and
tags. The boundary does not change: EventBridge calls the function through the
function's own policy.

**This comes out well, with one catch.** AWS calls scheduled rules a legacy
feature and recommends EventBridge Scheduler. Rules still work, but have no time
zones. Scheduler fits badly: a schedule has no tags of its own (only its group does), and
it needs a role passed to it, which v1 does not allow.

## Example B: an HTTP API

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

```hcl
resource "aws_apigatewayv2_api" "this" {
  name          = var.rdk.name
  protocol_type = "HTTP"
}

resource "aws_apigatewayv2_integration" "this" {
  api_id                 = aws_apigatewayv2_api.this.id
  integration_type       = "AWS_PROXY"
  integration_uri        = var.function_arn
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

resource "aws_lambda_permission" "this" {
  function_name = var.function_arn
  action        = "lambda:InvokeFunction"
  principal     = "apigateway.amazonaws.com"
  source_arn    = "${aws_apigatewayv2_api.this.execution_arn}/*/*"
}
```

**Extra permissions:** `apigateway:*` on `arn:aws:apigateway:*:*:/apis`, `/apis/*`
and `/tags/*`, with both tags. The boundary does not change.

**This is the awkward one.** AWS chooses an API's id, so names cannot limit it and
only tags can. A route and an integration cannot have tags. AWS documents that
child resources take on their API's tags for REST APIs, and does not say so for
HTTP APIs. If they do not, the example needs a second entry:

```yaml
  - actions: ["apigateway:*"]
    ids: ["/apis/*/*"]
    without_tags: Routes and integrations cannot be tagged
```

The deploy role could then change the routes of **every** HTTP API in that account and
region, or any other region. It could not delete an API of another project. In an
account with only one project, this costs nothing.

The awkwardness is AWS's and not the form's: a statement written by hand
has the same choice. Two ways round it:

- **A function URL** needs no `permissions` entry at all. It belongs to the
  function, whose names and tags already limit it. It has no custom domain or
  routes, but is enough for a first real use.
- **Access logs** on an API need log-delivery permissions on `*`. The example leaves
  them out.

## Example C: a queue that feeds a Lambda

The definition is in section 1, less `max_attempts`. The Lambda has
`connections: { jobs: [{ profile: consume }] }`.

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
  function_name    = var.function_arn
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

A function that sends jobs would use a second profile:

```yaml
access:
  send:
    actions: [sqs:SendMessage]
    resources: [queue_arn]
    environment: [queue_url]
```

**This comes out well.** Everything is limited by both name and tag. The two
definitions point at each other, which looks circular, but each line says one
true thing: the mapping needs the function, and the function may read the queue.

## 8. Test plan

### Without AWS

- Golden tests: the three examples; a repository without raw definitions, whose
  output must not change at all.
- Errors for each rule above, each with its file and field.
- The model of IAM in rdk's suite, with the additions: another project's queue,
  rule or function is refused, and each denial still holds.
- `init`, `validate` and a mock apply of the three examples with rdk's real
  provider lock.
- Policy sizes at the longest names.
- The pipeline's scripts against a stack that lacks an addition, has too many, or
  has the wrong fingerprint.

### In the Sandbox account

These questions come first, because an answer could change the design:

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

Then, for each example: create, use it for real, plan again with no changes, update,
destroy, three times; the refused cases; and the account's inventory unchanged at
the end.

Last, an upgrade in place: deploy a Lambda and a bucket with today's rdk, upgrade,
add example C, and check that nothing was replaced.

### Through the workflow

- A pull request that adds a definition: the plan warns that the roles lack it.
- A merge without bootstrapping: the apply stops before Terraform.
- Bootstrap, re-run: it deploys, and a message reaches the function.
- A missing action: the annotation names the definition.
- Removal in the documented order.

### Pull requests

1. **The kind.** References, inputs, outputs, the skeleton, the call. Usable for a
   function URL. Live test: a function URL.
2. **Deploy permissions.** The template for each repository, the fingerprints, the event
   source statements, the README and scripts. Live tests: examples A and B, and
   the questions 1 to 4.
3. **Access.** Offers from a raw definition, and the boundary. Live test: example
   C, question 5 and the upgrade.

Questions 1 to 4 need no rdk code. They should be answered before pull request 2 is
written.

## Changes to earlier decisions

- **DD-5:** settles its open points on inputs and outputs, and on providers.
- **DD-6:** an offer can come from a definition, not only from a kind.
- **DD-12:** built for raw inputs first. Cycles are left to Terraform.
- **DD-21, DD-22:** the roles template is no longer the same for every repository.
- **Backlog:** the narrowing item loses "in the same PR", if decision 1 is agreed.

## Decisions for the user

1. **Split the narrowing out?**
   *Recommended: split it, and leave it in the backlog.* Consequence: the deploy role
   keeps every Lambda, log and bucket action on the project's own resources.
   Keeping it in this work delays first use and makes every new kind need a bootstrap.
2. **A roles template for each repository, approved by running the bootstrap?**
   *Recommended: yes.* Consequence: whoever runs the bootstrap must read the
   additions, and each new permission is a manual step. The alternative is one
   broad template for everyone, which has no such step and gives every repository
   services it does not use.
3. **Allow entries without the tag limit?**
   *Recommended: yes, with a written reason that the bootstrap shows.* Consequence:
   such an entry can reach other projects in the account. Refusing them is safer,
   but rules out some services completely, and perhaps HTTP APIs.
4. **Leave out services that need their own role, for now?**
   *Recommended: yes.* Consequence: schedules use EventBridge rules, which AWS calls
   legacy, and Step Functions must wait. Including them adds two fields and a
   wider boundary to the third pull request.
5. **Only the AWS provider, for now?**
   *Recommended: yes.* Consequence: a module cannot use `random`, `cloudflare` or
   others. Including them means the user supplying lock-file hashes by hand.
