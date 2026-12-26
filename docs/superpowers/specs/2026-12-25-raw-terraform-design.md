# Raw Terraform (`kind: terraform`)

**Status:** agreed (2026-12-25). The user's decisions are at the end, and recorded as DD-23. Pull requests 1 and 2
are built, tested in AWS and merged (*What pull request 1 has*, *What the live test of pull request 2 found*).
**Pull request 3 is built in part, on branches, and not merged**: `access`, in the parts of sections 2 and 3 that are marked for it, and
*Building pull request 3*. The user approved that design on 2026-12-25. Builds on DD-5 (the escape hatch),
DD-6 (connections), DD-12 (references), DD-21 and DD-22 (the deploy roles and the boundary). Picks up the backlog
item "Narrow the GitHub deploy roles to what each repo uses".

## In short

- A definition of `kind: terraform` calls a Terraform module that the user owns,
  in `terraform/<name>/`. rdk writes the module's skeleton once and the call to it
  every time.
- **It declares connections, as a Lambda does**, so rdk knows what it does to the
  rest of the project. rdk creates the permission that lets an AWS service call a
  function, and the role policy that lets a function use what the module makes.
- Plain values cross the boundary as references: `{ ref: photos.name }`.
- The definition lists the extra AWS permissions the deploy needs. rdk puts them in
  the repository's own roles template. An administrator reads and deploys them,
  with the bootstrap script that exists already.
- A Lambda connects to a raw resource as it does to a bucket (pull request 3). The definition says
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
  send:
    description: Add a job
    statements:
      - Effect: Allow
        Action: sqs:SendMessage
        Resource: "${outputs.queue_arn}"
    values: [queue_url]
permissions:
  - Effect: Allow
    Action: "sqs:*"
    Resource: "arn:aws:sqs:*:*:${prefix}-*"
```

| Field | Required | Meaning |
|---|---|---|
| `name`, `description` | yes | As for every kind |
| `inputs` | no | The module's own variables. Each has a `value` (string, whole number or boolean) or a `ref` |
| `outputs` | no | The module's outputs that others may use. Each needs a `description` |
| `connections` | no | What this module does to other resources (section 2) |
| `access` | no | What functions, and the module's own roles, may do when they run (section 2). Each entry needs a `description` |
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

References are designed (DD-12), and were not built before this: no field accepted one. Pull request 1
built them for `inputs` only. Fields of the built-in kinds can follow when one
needs it.

A reference names an output of a raw definition, or one that a built-in kind
publishes:

| Kind | Outputs |
|---|---|
| `lambda` | `function_arn`, `function_name`; from pull request 3 also `role_arn`, `role_name` |
| `s3-bucket` | `arn`, `name` |

An unknown resource or output is an error that names the file and field. So is a
reference from a definition to itself.

**A reference carries a value and no meaning.** Use it when the module needs a
name or an address and does nothing that rdk could describe. If the module calls,
feeds, reads or writes the other resource, use a connection. A reference without
one is allowed. It is listed in the README, and later drawn, as "uses a value of,
purpose not declared" (decision 7).

**DD-12 needs one correction.** It says cycle detection must include references. A queue that feeds a function needs
both directions (the mapping in the module needs the function, and the function's role policy needs the queue) and
it is correct: Terraform orders single outputs and resources, not modules. rdk cannot see inside the module, so it
cannot tell a real cycle from this one. Terraform can, and reports it at `validate`.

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

### What crosses the border

A module can hold anything, so rdk starts from what must pass between a module that it knows nothing about and the
rest of the project. **rdk's code for custom Terraform knows no service**, but for what the merged parts must know
to keep a limit sound (section 3).

| What | Today | Missing | The mechanism |
|---|---|---|---|
| Values out of the module, to other modules | `outputs`, and `ref` | nothing | |
| Values out of the module, to a function | nothing | all of it | `access`, with `values`: environment variables |
| Values into the module: its own settings, rdk's, our functions and buckets | `inputs`, `var.rdk`, `ref` to a function's ARN and name or a bucket's | who a function *is* | two more outputs of a Lambda: `role_arn`, `role_name` |
| Rights for our functions on what the module makes, or on anything else in AWS | nothing: the boundary has only logs, traces and buckets | all of it | `access`, with `statements` |
| Rights for a role inside the module | on buckets, by a connection | everything else: the same boundary holds that role | the same `access`, which the module uses itself |
| Rights for an AWS service to call our function | `invoke` | nothing | |
| Rights for an AWS service on our bucket | nothing | a bucket's policy is rdk's | not in this pull request (*One general rule for what rdk cannot limit*) |
| The deployment's right to make it all | `permissions` | `lambda` is refused | allowed with the project's tags, and event source mappings only to this environment's functions |
| The order | Terraform finds it from the values. A function's ARN is ready only after its role's policy | a function that uses the very thing that holds its ARN is a cycle | the module attaches the policy itself, by `role_name` (*When the resource holds the function's ARN*) |
| The administrator's approval | for `permissions` | for `access` | the same script, list and check |

So pull request 3 is **one new field, `access`**, two outputs of a Lambda, and one refusal lifted. There is no
profile `poll`, no event source mapping of rdk's, and no list of services or actions that may be used.

### The rule

`connections:` in a raw definition has the shape it has in a Lambda: a target, and
settings from the target's offer. What a Lambda receives as a role policy and
environment variables, a module receives as an input. **The definition that
holds the permission declares the connection.** A schedule or an API calls a function, so its file
names the function (decision 6). A function that reads or writes something names that. One
declaration covers both ends.

### The Lambda's offer

A Lambda offers one profile, `invoke`: an AWS service calls the function, for a rule, an API or a notification that
the module makes. `service` is who calls, and `source` the module's output with the caller's ARN. rdk creates an
`aws_lambda_permission` on the function.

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
| `terraform` | the outputs in the profile's `values` (none may be called `policy_json` or `policy_statements`), and `policy_json` if it has statements |

- The module declares the attributes it uses. Terraform drops the rest, so rdk can
  add one later.
- **One input for each target, not one for all.** Terraform makes everything that uses
  an input wait for everything in it. One input for all targets makes cycles that are
  not real.
- `policy_statements` are the same statements that a Lambda's role would get, for a
  module with a role of its own. The skeleton has the few lines that turn them into
  a policy. A module without a role ignores them. `policy_json` is a finished policy.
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

(Pull request 3.) What our code may do in AWS, declared by the module that knows about it.

```yaml
kind: terraform
name: news
# ...
outputs:
  topic_arn: { description: ARN of the topic }
access:
  publish:
    description: Announce something
    statements:
      - Effect: Allow
        Action: sns:Publish
        Resource: "${outputs.topic_arn}"
    values: [topic_arn]
---
kind: lambda
name: site
# ...
connections:
  news:
    - profile: publish       # the address arrives in NEWS_TOPIC_ARN
```

| Field | Meaning |
|---|---|
| `description` | Required, one line. The administrator reads it too |
| `statements` | IAM statements, in the form of `permissions` (section 3), with `Condition` and `without_tags` |
| `values` | Declared outputs to pass. A Lambda gets `topic_arn` as `NEWS_TOPIC_ARN`; a module gets `var.news.topic_arn` |

At least one of `statements` and `values` is needed. With only `values`, a profile says that a use exists which IAM
does not control.

**Two steps, for two people:**

- **To declare a profile** puts its statements in the *boundary*: the most that any role in the environment may be
  given. An administrator approves it, once.
- **To connect to it** gives them to one function: on the output's own resource, or on whatever ARN the statement
  has by hand, wildcards included. That is an ordinary merge.

So a profile that nothing connects to still counts. That is on purpose: **it is how a module gives rights to a role
of its own.** The module writes that role's policy itself, and the profile makes room for it in the boundary. Its
description says so.

#### `Resource`: an output, or an ARN by hand

| Written | In the function's policy | In the boundary |
|---|---|---|
| `"${outputs.topic_arn}"`, also with an ending: `"${outputs.table_arn}/index/*"` | the real ARN | `"*"`, held to the project by both tags, as the ARN is not known to the bootstrap |
| An ARN by hand, with the six placeholders | the same ARN | the same ARN, and both tags |
| An ARN by hand or `"*"`, with `without_tags: <reason>` | the same | the same, and no tags |

The third is for what has no tags, or does not show them to IAM: a model in Bedrock, a mail address, another
account's bucket, a parameter that someone else made. The thing need not be the module's own. **Which services judge
by tags, rdk does not know.** If one does not, the function is refused when it runs, and the statement needs
`without_tags` and a name.

`${outputs…}` cannot stand with `without_tags`: the boundary would have to say `"*"` with nothing to hold it. Write
the names by hand: `"arn:aws:dynamodb:${region}:${account}:table/${prefix}-*/stream/*"`.

**A function may connect to several profiles of one module**, as entries of the list that a connection is today: `-
profile: read` and `- profile: publish`. The statements and the values are joined. The same profile twice is an
error. For other targets one entry stays the limit. In the graph each is an edge.

**A `Condition` goes to both places**, as it is written. So it holds whatever a later merge does, and what the
administrator reads is what stands. `${outputs…}` in a condition is refused for now: the boundary could not hold it,
and the approval would not be true. (`a2669e9`, an earlier draft, had conditions in the function's policy only. That
was for a boundary made of a fixed list of actions.)

#### What is refused, and what is only shown

**One rule decides: an approval must mean what it says.** What an administrator can read and judge is shown, not
refused. rdk refuses only what would let a later merge go past what was approved, or that the approver could not
see.

| Refused in `access` | The harm that approval does not cover |
|---|---|
| `iam`, `cloudformation`, `servicecatalog`, `rolesanywhere`, `organizations`, `account`, `controltower`, and the services that give people access; but not actions of the first two that begin with `Get`, `List` or `Describe` | A function with these can make a role with no boundary, or change rdk's stacks. Every other line of the approval would then limit nothing |
| With `without_tags`: an action that changes tags | It could put the project's tags on anyone's resource, and every line that is held by tags would then reach it |
| With `without_tags`: a wildcard in an action | It could hide one of the two above. With tags, wildcards are allowed |
| `NotAction`, `NotResource` | They allow services that do not exist yet when the administrator reads them |
| `Deny` | It is for every role in the environment, so one module could stop another. Make the `Allow` narrower |
| `${outputs…}` in a condition or with `without_tags`; `{{`; characters that cannot be seen | The text that was approved would not be the text that stands |

All of these but the first and the outputs are `internal/perm`'s own checks, unchanged. The state bucket needs no
rule: the boundary denies it already.

**Refused for the deployment, and allowed here:**

| | In the approval |
|---|---|
| Starting something that runs with its own role (`states:StartExecution`, `ecs:RunTask`, `lambda:InvokeFunction`), or changing it (`lambda:UpdateFunctionCode`) | "starts something that has a role of its own, which this does not limit" |
| Actions that give credentials or a way in (`cognito-identity:GetCredentialsForIdentity`) | the same words as for the list in `refuse.go` |
| `sts:AssumeRole`, on a role by hand | "acts as another role". Another account's role must also let ours in |
| With `without_tags`, opening a function (`lambda:AddPermission`, `PutResourcePolicy`, `CreateFunctionUrlConfig`, `PutFunctionEventInvokeConfig`) | "can open a function to others, or send its results elsewhere, and it may be another project's" |
| `s3`, the rest of `lambda` | shown as any other |
| `sqs:ReceiveMessage` | shown as any other. It is only the deploy role that must not |
| Managing a thing, or changing who may use it (`sns:SetTopicAttributes`, `kms:CreateGrant`) | the actions, and the words that `permissions` has for some |

The lists of `internal/perm` that refuse such actions for the deploy role become words for the approver here. **A
wildcard that fits one gets the words too, with the names**: `states:*` "includes StartExecution, StartSyncExecution
and RedriveExecution, which start something that has a role of its own". They need not be complete for the approval
to be true, since what is written is always shown. Lambda's few are added, for `access` alone: `InvokeFunction`,
`InvokeAsync`, `InvokeFunctionUrl`, `UpdateFunctionCode`, `UpdateFunctionConfiguration`, `UpdateAlias`, and creating
or updating an event source mapping. In the list for the deploy role they would take away what it can do to the
project's own functions today.

*Considered: AWS marks some actions as "Permissions management" in its published service reference, which would be a
rule for all services.* It is not complete: `kinesis:PutResourcePolicy` is not marked, and `sqs:SetQueueAttributes`
is. As the actions are shown in any case, it would add little, and rdk would carry a list to keep up to date.

**Dropped from the last draft**, as each prevented no harm that the approval leaves open: the six SQS actions; the
check that an output is a queue in this account, with no `*`; the ban on wildcards in actions; the ban on `s3` and
`lambda`; the refusal of conditions for modules; the function's required output type.

#### Only for functions

Any role in the environment may be given what an entry allows. To limit one to functions, add a condition. Lambda
sends the function's ARN with every call that a function makes, to any service:

```yaml
Condition:
  ArnLike: { "lambda:SourceFunctionArn": "arn:${partition}:lambda:${region}:${account}:function:${prefix}-*" }
```

As conditions go into the boundary too, a role that something else assumes is then refused, even if it is a
function's role (measured).

**It breaks what Lambda or another service does with the role outside a function.** An event source mapping, which
reads a queue or a stream for the function, could not be created: the role "does not have permissions to call
ReceiveMessage". A module's roles for other services are shut out as well. rdk cannot know which entry one of those
will use, so it never adds the condition by itself, and gives no warning if it is there.

#### What is delivered

- **The Lambda's module** gets a variable `access_policies`, one finished policy document for each module that it
  connects to, by the module's name, and puts each in the role as it is. There is nothing to translate, so no key can
  be dropped on the way. (By name and not in a list, so that removing one connection does not replace another's policy.)
- **A raw module** gets the same document as `policy_json`, beside the values: `policy = var.news.policy_json`.
  (Buckets keep `policy_statements`.) If it leaves the document out, its role has no right.
- One statement for each action, whose `Sid` is the id of the boundary's entry (*Taking access away*). If two
  profiles of a module that a function connects to have the same id, their resources are joined.
- IAM's `${aws:...}` is written `$${aws:...}` in the generated Terraform.
- An output's length is not known, so `environment-size-unchecked` would appear on every run. It appears only if 512
  bytes for each such value would pass the limit. This holds for every value of unknown length, a bucket's too when a
  project has no environment yet.

### More that a Lambda tells: two outputs

| Output | For example |
|---|---|
| `role_arn` | The policy of a key, a search domain or a table inside the module, which must name who may use it |
| `role_name` | A policy that the module attaches itself. The deploy role allows it, and the boundary still holds |

Both are ready before the function's policy. So **a module can use them for the very thing that the function gets
access to**, with no cycle, if each is an input of its own, as a `ref` always is.

### When the resource holds the function's ARN, and the function uses it

A Cognito user pool names the function that checks a sign-up, and that function reads the pool. A connection cannot
do both: the pool waits for the function, the function for its policy, and the policy for the pool. Terraform says
"Cycle" (tried offline). **The way out:**

1. Declare the profile in `access`, so that the boundary allows it. Its description says who it is for.
2. Do not connect the function to it.
3. In the module, take `role_name` and `function_arn` by `ref`, and attach the policy: an `aws_iam_role_policy` on
   that role, for the pool. (Tried offline: no cycle.)
4. For Cognito to call the function, `invoke` needs `permission_first: false`, as today.

The costs: the first calls after a deployment can come before the policy; no value arrives in the function's
environment, so it takes the pool's id from the event; rdk does not list who has the profile; and when it is taken
away, the script only asks and does not stop. The error's advice cannot name this case, so the README does.

### When a function reads from the module

An event source mapping (queues, streams, Kafka), and whatever AWS adds later, is **the module's own resource**. It
needs three things, and each is there without a word about mappings:

| Needs | From |
|---|---|
| The function's right to read | the function connects to an `access` profile |
| The function's ARN, after that right exists | `ref: worker.function_arn`: the function waits for its policy, and so does its ARN |
| The deployment's right to make a mapping | `permissions`, now that `lambda` is allowed there (section 3) |

The draft that the user saw had `profile: poll` on the module's connection for this, in place of the first two. **It
is dropped**: it meant only what two ordinary connections mean, and had one use. The cost: two files name each
other, and rdk knows that `worker` uses `jobs` ("Take jobs") but not that `jobs` starts `worker`. A diagram can say
so later, by an optional field on the profile. This is decision 9.

The rule for who declares a connection stays simple: **whoever holds the permission**. An AWS service that calls a
function has a permission for the module's rule or API, so the module declares `invoke`. A function that reads or
writes holds it itself.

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
- One new capability, which only raw definitions have: acting through an AWS service.
- Two new effects: a permission on the target, and a policy document for the consumer.
- An offered value is named without its target (`bucket_name`). The Lambda adds the
  prefix. Its environment variables do not change.
- The graph records for each edge: its type, a description, which way data goes, who
  holds the permission, the actions, and whether rdk or the module creates it. Kinds
  state these in Go. None is a new field for the user.

**Can wait:** references in the built-in kinds' own fields; a Lambda as the target of another Lambda's connection (a
module's `access` can allow the call, with the ARN by hand); several entries for a target that is not a raw module;
built-in triggers.

## 3. Permissions

**Built in pull request 2**, except where it says pull request 3.
The statements come from policies tried by hand in the Sandbox. The text that rdk writes was then
tried there too; see *What the live test of pull request 2 found*.

### What the deploy role has today

It can change Lambda functions, log groups, buckets and roles that have the
project's names and both of its tags. It has no other service (DD-21). Its denials
apply to every service: no one can remove or change rdk's tags, or touch the
roles, the boundary, the state bucket or any CloudFormation stack.

So a raw module can add a bucket's notifications, a log group's subscription filter or a
function URL today, and make functions, log groups, buckets and roles of its own. It can use
no other service: no rule, API, queue, topic, table or alarm.

### What the user writes

`permissions` is a list of IAM policy statements, in IAM's own spelling (the user's decision,
2026-12-25). What can be written in IAM as a string or a list can be here too. One key is not
IAM's: `without_tags`.

| Key | Meaning |
|---|---|
| `Effect` | `Allow`. Required, as in IAM |
| `Action` | IAM actions: `sqs:*`, `sqs:Get*`, `[sqs:SendMessage, sns:Publish]` |
| `Resource` | ARNs, or `"*"` |
| `Condition` | Optional. IAM's own, with every operator |
| `Sid` | Optional. A label: rdk shows it to the approver, and writes an id of its own in the policy |
| `without_tags` | A reason, in words. **Without it, rdk adds both of the project's tags to `Condition`** |

These get a clear error, each with what to do instead:

| Written | Error says |
|---|---|
| `Effect: Deny` | One deny applies to every module and to rdk's own work. Make the `Allow` narrower |
| `NotAction`, `NotResource` | They allow what no one listed, new AWS services included. List what is needed |
| `Principal`, `NotPrincipal` | They belong in a policy on a resource. This one is on the deploy role |
| `Version`, `Statement`, or a mapping in place of the list | Give only the list of statements |
| `action`, or any other key | The nearest right spelling |

**A statement is for the environment, not for the module.** The deploy role runs all the
Terraform and the hooks, so what `jobs` declares, `nightly` can use.

#### Placeholders

An ARN and a condition may hold these. The bootstrap stack fills them in for each environment.

| Placeholder | Example | Why it is needed |
|---|---|---|
| `${prefix}` | `acme-dev` | This environment's names |
| `${project}`, `${environment}` | `acme`, `dev` | Conditions on tags, and names that are paths |
| `${account}`, `${region}` | of the environment | Definitions hold no account number (DD-19), and environments differ in both |
| `${partition}` | `aws`, `aws-cn` | A project in China or GovCloud. Others write `arn:aws:` |

- **They cannot be confused with IAM's own variables.** Those always have a colon
  (`${aws:PrincipalTag/team}`) or are one of `${*}`, `${?}` and `${$}`. rdk passes them on as
  written. In a `Condition` IAM takes them only with the string and ARN operators, so anywhere
  else is an error.
- **Any other `${...}` is an error** that lists the six, `${Prefix}` and `$${prefix}` included.
  None is allowed in `Action`.
- **After `${prefix}` must come `-`, `/`, `:` or the end.** `${prefix}*` also fits
  `acme-development-...`, so it is an error.
- A name written out, such as `acme-dev-*`, is a warning: it means the same thing in production.
- `arn:aws:` with a deployment in another partition is an error that names the deployment.
- In the template, CloudFormation reads `${...}` too. So rdk writes IAM's as `${!aws:...}`,
  which CloudFormation turns back.

This is an exception to philosophy rule 9 and DD-12, which keep `${...}` out of definitions. It is
narrow: only in these statements, only six names, and each *names* a value. Nothing is computed.
IAM's language has variables of the same form, so another form would look less like IAM.
Rule 9 also says that no feature may need `${...}`. Its text now names this exception.

#### What limits a statement

rdk works this out from the ARN, not from a setting. A statement with several resources has the
limit of its weakest.

| Limit | When | The approver sees |
|---|---|---|
| Names and tags | No reason, and the resource part starts with `${prefix}`, or has it after the sort of thing, as in `table/` or `alarm:`; with no wildcard as its region or account, except for SQS and EventBridge | "this project's tags and names" |
| Tags | No reason, any other resource: `/apis/*`, `key/*`, `"*"` | "this project's tags" |
| Names | A reason, and a resource as in the first row, with no wildcard as its region or account | "names that fit, whoever owns them" |
| None | A reason, and anything else | "**reaches past this project**" |

- `Resource: "*"` without a reason is allowed, except for `events`. The tags still hold it. An
  action that has no resource in AWS then never matches, and needs a reason.
- **Tags alone count as a limit only where they were tested in AWS**: `/apis` and `/apis/*`. For
  any other service or sort of resource the approver sees "**may reach past this project: held by
  tags alone, not tried**", in the same group as the last row. An action can be judged by the tags in
  its own request, or be checked on one resource and work on another; rdk cannot know which. REST
  APIs, but for their stages, and the other parts of API Gateway are among the ones not tried.
- **`events` needs `${prefix}` in every resource** when there is no reason. `events:PutRule` on an
  existing rule without tags is judged by the request's tags, so tags alone would let it change
  anyone's untagged rule.
- **A name inside something of another project's is not ours.** `rule/other-bus/${prefix}-*` is a rule on someone
  else's event bus, and `log-group:shared:log-stream:${prefix}-*` a stream in someone else's log group. So
  `${prefix}` must be in the name of the first thing, right after its sort. A few names are paths, or have a sort of
  two words, and count too: `parameter/shared/${prefix}`, `log-group:/aws/lambda/${prefix}-*`, `secret:`,
  `repository/` (ECR), `alias/` (KMS), `loadbalancer/app/` and the like, and `regional/webacl/`. For anything else
  rdk cannot tell, and shows that it may reach past the project.
- **A rule on an event bus that is not this project's is refused**, for the reason above and one more: a
  new rule there would see that project's events. With a reason it is allowed, and shown as reaching past the project.
- **A wildcard in the region or account can undo the name**, because IAM lets the `*` run on past the
  colon. Measured: with `arn:aws:cloudwatch:*:*:alarm:${prefix}-*`, the deploy role made an alarm called
  `other:alarm:acme-dev-x`, and changed and deleted another project's alarm with such a name. So names count
  only with the region and account written out, as `${region}:${account}`, with the tags or without.
  The exception is SQS and EventBridge with the tags, whose queue and rule names cannot have a
  colon. Others are like that too, such as DynamoDB's tables, but rdk has no list of them, and
  treats them as if the name were no limit.
- An ARN must have six parts, a known partition or `${partition}`, and a service without
  wildcards. If its service is none of the actions', that is a warning. It is right for a few,
  such as a web firewall on an API, and otherwise a mistake.

#### A queue

```yaml
permissions:
  - Effect: Allow
    Action: "sqs:*"
    Resource: "arn:aws:sqs:*:*:${prefix}-*"
```

```json
{
  "Sid": "Sqs2d5ea5c1",
  "Effect": "Allow",
  "Action": "sqs:*",
  "Resource": "arn:aws:sqs:*:*:acme-dev-*",
  "Condition": {
    "StringEquals": {
      "aws:ResourceTag/rdk:project": "acme",
      "aws:ResourceTag/rdk:environment": "dev"
    }
  }
}
```

After pull request 2 a module can make this queue, and a bucket or a rule can send to it. **A
Lambda cannot read from it or send to it until pull request 3**, because the boundary does not
allow that yet.

#### A schedule

```yaml
permissions:
  - Effect: Allow
    Action: "events:*"
    Resource: "arn:aws:events:*:*:rule/${prefix}-*"
```

```json
{
  "Sid": "Events83f6668c",
  "Effect": "Allow",
  "Action": "events:*",
  "Resource": "arn:aws:events:*:*:rule/acme-dev-*",
  "Condition": {
    "StringEquals": {
      "aws:ResourceTag/rdk:project": "acme",
      "aws:ResourceTag/rdk:environment": "dev"
    }
  }
}
```

#### An HTTP API

```yaml
permissions:
  - Effect: Allow
    Action: "apigateway:*"
    Resource:
      - "arn:aws:apigateway:*::/apis"
      - "arn:aws:apigateway:*::/apis/*"
```

```json
[
  {
    "Sid": "Apigatewayc7a8c175",
    "Effect": "Allow",
    "Action": "apigateway:*",
    "Resource": ["arn:aws:apigateway:*::/apis", "arn:aws:apigateway:*::/apis/*"],
    "Condition": {
      "StringEquals": {
        "aws:ResourceTag/rdk:project": "acme",
        "aws:ResourceTag/rdk:environment": "dev"
      }
    }
  },
  {
    "Sid": "ApiTags",
    "Effect": "Allow",
    "Action": ["apigateway:DELETE", "apigateway:POST", "apigateway:PUT"],
    "Resource": "arn:aws:apigateway:*:*:/tags/*"
  },
  {
    "Sid": "NoTaggedStages",
    "Effect": "Deny",
    "Action": "apigateway:POST",
    "Resource": "arn:aws:apigateway:*:*:/apis/*/stages",
    "Condition": { "Null": { "aws:RequestTag/rdk:project": "false" } }
  }
]
```

An API's ARN has no account, so its place is empty (`*::`). The Sandbox tests used `*:*:`, which
works as well; the shorter form was not tried. rdk adds the last two statements. The user writes
neither.

- **`ApiTags`** comes when a statement allows changes to an API, and the approver sees it. It has the
  three methods that change tags. **Is it safe with no condition?**
  Yes, as measured. API Gateway checks a change of
  tags twice: on `/tags/...` and, as `PATCH`, on the API or stage itself. The second is held to
  the project's tags. Tagging, changing and untagging were refused on the APIs and stages of
  another project, of another environment and of no one, and on a REST API, an API key and a
  client certificate. With a condition here, later changes to the project's own API failed.
  A resource that starts with `/tags` is refused, with "rdk adds this".
- **`NoTaggedStages`** closes the hole in example B: a stage created with tags is judged by its
  own and not by its API's. The provider tags every stage, so a module cannot make one either. It
  uses *quick create*, where AWS makes the `$default` stage with the API. The denial comes with
  any statement, tagged or not, whose `Action` can match `apigateway:POST` and whose `Resource`
  can match a stage's: `"*"`, `apigateway:P*` and `APIGATEWAY:post` do.
- **The user's `Condition` goes into neither.** In a denial it would *loosen*, by denying less.
  In `ApiTags` it would break changes of tags, and it is not needed: the second check is made
  against the user's own statement, with its condition.

**To open stages**, for a module that needs throttling, logs, several stages or a WebSocket API
(quick create is for HTTP APIs only):

```yaml
permissions:
  - Effect: Allow
    Action: "apigateway:*"
    Resource:
      - "arn:aws:apigateway:*::/apis"
      - "arn:aws:apigateway:*::/apis/*"
  - Effect: Allow
    Action: "apigateway:POST"
    Resource: "arn:aws:apigateway:*::/apis/*/stages"
    without_tags: The API needs its own throttling, so the module makes the stage
```

This removes `NoTaggedStages` and adds no statement, since the first one allows the creation
already. The other two stay as they are.

- The second statement must have exactly that action and that one resource (the region may be `*`
  or `${region}`, and the account empty or `*`), beside a tagged one in the same definition that
  reaches `/apis/*`. Any other statement that spells out a path ending in `/stages` is an error. A
  reason on a wider one does not open stages.
- **It may have no `Condition`.** It lifts a denial and does not grant, so rdk could not keep to
  one. That is an error, not something ignored.
- **It opens stages for the whole environment**, in every module, until the last definition
  that asks for it is removed. The deploy role can then add a stage to any HTTP API in the
  account, and so publish what its owner had not. An account with one project loses nothing.
- **REST APIs (`/restapis`) have a smaller hole** (measured). With stages open, a tagged stage on
  another project's REST API is refused, and one on a REST API with no tags is allowed. So a statement
  that reaches them gets the same denial for `/restapis/*/stages`, with an opening of its own, and the
  approver reads "any REST API in this account that has no tags, whoever's it is".

Example B has the module for each form.

#### An alarm

AWS does not look at the request's tags when it creates a CloudWatch alarm (measured). A statement
that requires the tags can change and delete the project's alarms, and never make one. So the
creation has a statement of its own, held by the name:

```yaml
permissions:
  - Effect: Allow
    Action: "cloudwatch:PutMetricAlarm"
    Resource: "arn:aws:cloudwatch:${region}:${account}:alarm:${prefix}-*"
    without_tags: AWS does not count the tags of a new alarm
  - Effect: Allow
    Action: "cloudwatch:*"
    Resource: "arn:aws:cloudwatch:${region}:${account}:alarm:${prefix}-*"
```

- **The region and account must be written out**, as they are here. With `*:*` the name does not hold
  (*What the limits do not cover*), and the approver is told so.
- `PutMetricAlarm` also changes an alarm that exists, whoever owns it, if its name fits. It ignores the
  request's tags then, so it does not take the alarm's tags over (measured).
- `codebuild:CreateReportGroup` is the same, with `report-group/${prefix}-*`. `rdk apply` warns of a statement for
  either action, `cloudwatch:*` on alarms included, when no statement of any definition allows the creation of what
  it names (`permission-cannot-create`), and of one that asks for a tag in the request. It knows only these two,
  from measurement.
- **This pair works through Terraform** (measured): an alarm was created, changed, given another tag and destroyed,
  and it had both of rdk's tags. AWS documents that creating one with tags also needs `cloudwatch:TagResource`;
  the second statement allows that.
- A condition on the request's tags does not help: AWS does not send them for `PutMetricAlarm` (measured).

#### A permission with no names or tags

```yaml
permissions:
  - Effect: Allow
    Action:
      - logs:CreateLogDelivery
      - logs:GetLogDelivery
      - logs:UpdateLogDelivery
      - logs:DeleteLogDelivery
      - logs:ListLogDeliveries
    Resource: "*"
    without_tags: Access logs of the API. AWS has no resource to name for log delivery
```

**With a reason, every action is written in full, and none may change tags** (*What is always refused*). `logs:*` or
`logs:Create*` is refused here. What reaches past the project is then a list that a person can read, and that a new
AWS action does not join by itself.

#### A condition with a reason

Here the condition matters most, as nothing else limits the statement. A module subscribes its own
queue to a topic that another team owns:

```yaml
permissions:
  - Effect: Allow
    Action: "sns:Subscribe"
    Resource: "arn:aws:sns:${region}:${account}:platform-alerts"
    Condition:
      StringEquals:
        "sns:Protocol": sqs
      StringLike:
        "sns:Endpoint": "arn:aws:sqs:${region}:${account}:${prefix}-*"
    without_tags: The platform team owns the alerts topic. We subscribe our queue to it
  - Effect: Allow
    Action: "sns:Unsubscribe"
    Resource: "arn:aws:sns:${region}:${account}:platform-alerts"
    without_tags: Removes our subscription. SNS has no condition to hold this to ours
```

```json
[
  {
    "Sid": "Sns0fa926c4",
    "Effect": "Allow",
    "Action": "sns:Subscribe",
    "Resource": "arn:aws:sns:ap-southeast-2:111122223333:platform-alerts",
    "Condition": {
      "StringEquals": { "sns:Protocol": "sqs" },
      "StringLike": { "sns:Endpoint": "arn:aws:sqs:ap-southeast-2:111122223333:acme-dev-*" }
    }
  },
  {
    "Sid": "Sns4afa0b1f",
    "Effect": "Allow",
    "Action": "sns:Unsubscribe",
    "Resource": "arn:aws:sns:ap-southeast-2:111122223333:platform-alerts"
  }
]
```

Two statements are needed. AWS's list of keys has `sns:Protocol` and `sns:Endpoint` for
`Subscribe` only, so in one statement `Unsubscribe` would never be allowed. (Not tried in AWS.)

- **A condition changes nothing about what is refused.** `iam:PassRole` with `iam:PassedToService`,
  or `ssm:SendCommand` held to a tag, is refused as it is without. rdk cannot judge what a
  condition leaves open, and one that is wrong would open the most dangerous actions.
- **Nor does it take the place of a reason**, or allow a wildcard in `Action`.
- **The approver sees it**, under "only if", and a line that says when it may not limit anything:
  operators that also match when the key is missing (`...IfExists`, `StringNotEquals` and the
  other `Not` ones, `ForAllValues`, and `Null` with `true`).

### Conditions

**The syntax is IAM's.** Every operator of the string, numeric, date, boolean, binary, IP address
and ARN families, `Null`, the ending `IfExists` (not on `Null`), and the beginnings `ForAllValues:`
and `ForAnyValue:`. A value is one or a list.

**rdk only adds, so a user's condition can narrow and never loosen.** IAM requires every operator,
and every key in it, to hold. Only the *values of one key* are alternatives. So the danger is one
place: adding a value to a key that rdk also uses.

1. Without `without_tags`, a key for a tag whose name starts with `rdk:` is an error, whatever the
   operator: `aws:ResourceTag/rdk:project`, `aws:RequestTag/rdk:environment`, and a service's own
   (`ec2:ResourceTag/rdk:project`). Letter case is ignored, as IAM does for keys. The error says
   that rdk adds them.
2. So the user's keys and rdk's are never the same. rdk puts its two keys in the user's
   `StringEquals`, or makes one. All other operators are copied as they are.
3. The same key twice under one operator, in any letter case, is an error, since JSON would keep
   one of them.
4. With `without_tags` rdk adds nothing, so there is nothing to clash with, and `rdk:` keys may be
   used.

What a naive merge would do, and does not happen:

```json
{ "StringEquals": { "aws:ResourceTag/rdk:project": ["acme", "other"] } }
```

An example with a condition:

```yaml
permissions:
  - Effect: Allow
    Action: "sqs:*"
    Resource: "arn:aws:sqs:*:*:${prefix}-*"
    Condition: { StringEquals: { "aws:RequestedRegion": "ap-southeast-2" } }
```

```json
{
  "Sid": "Sqs4d723c54",
  "Effect": "Allow",
  "Action": "sqs:*",
  "Resource": "arn:aws:sqs:*:*:acme-dev-*",
  "Condition": {
    "StringEquals": {
      "aws:ResourceTag/rdk:project": "acme",
      "aws:ResourceTag/rdk:environment": "dev",
      "aws:RequestedRegion": "ap-southeast-2"
    }
  }
}
```

#### Creating, and changing what exists

**rdk never splits a statement: one in, one out.** The tag condition on the resource is enough for
both. When a queue, a rule or an API is created, AWS counts the tags in the request as the
new resource's (measured). A split would need to know which actions create, for every service.

But **a condition of the user's may exist for only some of the actions**. Then the others are
refused, always and without a word. Tags in the request are the usual case:

```yaml
# Wrong: DeleteQueue and SetQueueAttributes send no tags, so they are never allowed
- Effect: Allow
  Action: [sqs:CreateQueue, sqs:TagQueue, sqs:SetQueueAttributes, sqs:DeleteQueue]
  Resource: "arn:aws:sqs:*:*:${prefix}-*"
  Condition: { StringEquals: { "aws:RequestTag/team": [payments, orders] } }
```

The author splits it, and rdk carries each condition into its own statement:

```yaml
- Effect: Allow
  Action: [sqs:CreateQueue, sqs:TagQueue]
  Resource: "arn:aws:sqs:*:*:${prefix}-*"
  Condition: { StringEquals: { "aws:RequestTag/team": [payments, orders] } }
- Effect: Allow
  Action: [sqs:SetQueueAttributes, sqs:DeleteQueue]
  Resource: "arn:aws:sqs:*:*:${prefix}-*"
  Condition: { StringEquals: { "aws:ResourceTag/team": [payments, orders] } }
```

```json
[
  {
    "Sid": "Sqs686fa804",
    "Effect": "Allow",
    "Action": ["sqs:DeleteQueue", "sqs:SetQueueAttributes"],
    "Resource": "arn:aws:sqs:*:*:acme-dev-*",
    "Condition": {
      "StringEquals": {
        "aws:ResourceTag/rdk:project": "acme",
        "aws:ResourceTag/rdk:environment": "dev",
        "aws:ResourceTag/team": ["orders", "payments"]
      }
    }
  },
  {
    "Sid": "Sqs68e05d1d",
    "Effect": "Allow",
    "Action": ["sqs:CreateQueue", "sqs:TagQueue"],
    "Resource": "arn:aws:sqs:*:*:acme-dev-*",
    "Condition": {
      "StringEquals": {
        "aws:ResourceTag/rdk:project": "acme",
        "aws:ResourceTag/rdk:environment": "dev",
        "aws:RequestTag/team": ["orders", "payments"]
      }
    }
  }
]
```

(Reading the queue is in `ReadOnlyAccess`.) `...IfExists` would also make the first form work,
but it then allows a queue with no `team` tag at all.

**rdk warns** when a key that a call may lack is used with more than one action, or with a
wildcard, unless the operator matches a missing key. It knows AWS's own `aws:` keys that are
always there, such as `aws:RequestedRegion` and `aws:CurrentTime`, and treats all others as ones
that may be missing. It cannot say *which* action lacks the key: that needs AWS's list for every
service, which is large and changes weekly.

A service that does **not** count a new resource's tags may still send them, as `aws:RequestTag`. (Alarms and
report groups do not: see *An alarm*.) Then the creating action has a statement of its own, with a reason:

```yaml
- Effect: Allow
  Action: "example:CreateThing"
  Resource: "arn:aws:example:*:*:thing/*"
  Condition:
    StringEquals:
      "aws:RequestTag/rdk:project": "${project}"
      "aws:RequestTag/rdk:environment": "${environment}"
  without_tags: This service does not count a new thing's tags, so this asks for them in the request
```

The approver still sees it as reaching past the project. For a creating action it does not, but
the same condition on an action that tags would allow taking over someone else's resource, and rdk
cannot tell the two apart.

#### What is checked, and where

| Mistake | Found by |
|---|---|
| An operator that IAM does not have, or in other letter case | `rdk apply`: an error with the nearest one |
| An unknown `aws:` key | `rdk apply`: an error with the nearest one. rdk has the list, and a new key needs a new rdk |
| A service's key whose service is none of the actions' | `rdk apply`: a warning. A few are right |
| A mistyped service key (`sqs:Protocal`) or action (`sqs:SendMesage`) | **AWS**, below. rdk has no list, and says nothing: a warning on every correct key would teach people to ignore it |
| A key no action sends, or only some do | The warning above, for the general case |
| No operator, no key, an empty list, an empty value, or no value | `rdk apply`: an error |

**AWS checks the rest.** IAM Access Analyzer has a policy validator, `ValidatePolicy`, with checks
for unknown actions, keys, operators and value types. AWS documents it as free of charge, unlike
the custom policy checks. It runs in two places, when there are `permissions`: in the plan job,
where an error fails the job and names the definition; and in `bootstrap.sh`, before it asks,
where an error stops it. Its warnings are shown. rdk writes the policy with its blanks to
`rdk-managed/bootstrap/permissions.json` for this, with the list that the approval shows. If the
call itself fails, both say so and go on.

Measured: the plan role may call it. It has only suggestions for the policy that rdk writes itself. A mistyped
service key gives `INVALID_SERVICE_CONDITION_KEY`. **A real key on an action that does not send it is
not found**, so the warning about missing keys is all there is for that.

**A mistyped key usually fails safe**: the statement never matches and the deployment is refused.
The bad case is an operator that matches a missing key, where the mistake limits nothing. The
error for unknown `aws:` keys and AWS's check are both for that.

**Values and YAML.** rdk takes the text as written, and writes strings:

| Written | Becomes |
|---|---|
| `true`, `false` | `"true"`, `"false"`. With `Bool` and `Null` nothing else is accepted, `yes` included |
| `10`, `1.10` | `"10"`, `"1.10"`. No digit is lost |
| `012345678901`, an account id with a leading zero | `"012345678901"` |
| `2026-12-25T00:00:00Z` | itself |
| `0x10`, `1_000`, `~`, nothing | an error: put it in quotes if it is meant |

With a numeric, date, IP address or ARN operator, the value must have that form. A `StringLike`
or `ArnLike` value of `*` alone gets a warning: it limits nothing but that the key is there.

**Every text** (a resource, a condition's keys and values, a `Sid`, a reason) follows one rule: one
line, with no control, invisible or bidirectional character. IAM takes only Latin letters and
symbols, so all but the reason are held to those as well. **`{{` is refused in all of them**:
CloudFormation reads `{{resolve:...}}` in a template and puts a secret's value there. Each file and
message escapes what it shows for itself.

**Quotes, in `{...}` and `[...]`.** The YAML parser that rdk uses reads `{aws:SecureTransport:
true}` as a key `aws` (tried). It also stops at `[${prefix}-x]` and at an unquoted `*`. On lines
of their own, keys with colons need no quotes. rdk recognises each, and the error says "put it in
quotes". A key called `Null` is read as such, though YAML has another meaning for the word.

### What is always refused

As built. *One general rule for what rdk cannot limit* replaces most of this section, and lists what stays.

`rdk apply` stops, whatever the reason or condition given. No field turns these off.

| Refused | Why |
|---|---|
| `Action: "*"`, `*:*`, `sq?:Get`, or a `${...}` in an action | The service must be written out |
| `iam`, `sts`, `rolesanywhere` | Roles, policies, boundaries, the OIDC provider, and becoming another role |
| `cloudformation`, `servicecatalog` | Stacks, rdk's included. Both can act with a role other than the caller's. Cloud Control's actions are in `cloudformation` too |
| `organizations`, `account`, `controltower`, and those that give people access: `sso`, `sso-directory`, `sso-oauth`, `identitystore`, `identitystore-auth`, `identity-sync`, `signin` | The whole account or organisation |
| `s3` | The state is in a bucket, and the role's denials leave reading and writing objects open. The role can already do everything to the project's own buckets |
| `lambda` | Changing another project's function is running code as its role. The role can already do everything to the project's own functions. Pull request 3 allows it with the project's tags |
| An action that **starts** code under a role that already exists, with a reason or without | The first list below |
| `without_tags` on an action that **changes** what runs under one | The second list below |
| An action that gives another role's credentials, or a way into a machine that has a role, with a reason or without | `eks-auth:AssumeRoleForPodIdentity`, `ssm:GetAccessToken` and others found in AWS's list |
| `without_tags` on an action that changes tags, or, unless the names hold it, on an update that takes tags (`cognito-idp:UpdateUserPool`); or on `apigateway:POST`, `PUT` or `PATCH` (but for opening stages) | It could put this project's tags on someone else's resource, and then every other statement reaches it |
| `sqs:ReceiveMessage` written out | The role is refused it anyway (DD-24) |
| `without_tags` with a wildcard in an action | A person must be able to read what it allows |

**So that nothing slips past:**

- **The service decides, and it cannot be hidden.** It is everything before the first colon,
  compared in lower case, with no wildcard. So `IAM:PassRole` and `Iam:*` are refused as `iam`.
  rdk writes it in lower case.
- An action is a service, a colon, and ASCII letters, digits, `-`, `*` and `?`. Nothing else.
- After the colon, `*` and `?` may be anywhere, as in IAM. The rules for stages ask whether the
  pattern *can* match, in any letter case, not whether it is the same text.
- For those questions a `*` in an ARN may match anything, colons included, and so may an IAM
  variable. That can add a denial that is not needed. It cannot miss one.
- One refused action refuses the statement. `[sqs:*, iam:*]` is not narrowed to what would be
  safe, because the author would not know.

**Code that runs under another role** is the way round every limit here. `iam:PassRole` is
held to the project's own path and to Lambda, so a module cannot make something with a
role of its choice. It could start or change something that already has one. The two are not alike:

- **Actions that start code are refused, with the tags or without.** The tags are asked only of
  what IAM checks, and what runs can be something else, named in a parameter.
  `ssm:RegisterTaskWithMaintenanceWindow` is checked on the window alone, so in a window of its own
  a module could run a command on any managed instance. `ecs:RunTask` is checked on the task
  definition, and runs on any cluster. `eks:CreateAccessEntry` takes tags in the request, and opens
  someone's cluster. (All from AWS's published list of what each action is checked on.) Terraform
  rarely needs one. The list has the ways to start code that were found in `ssm`, `ssm-incidents`,
  `ecs`, `eks`, `batch`, `states`, `glue`, `codebuild`, `codedeploy`, `codepipeline`, `athena`,
  the EMR and Airflow services, `sagemaker` and others.
- **Actions that change what runs** (`codebuild:UpdateProject`, `states:UpdateStateMachine`,
  `ssm:UpdateDocument`, `ec2:CreateLaunchTemplateVersion`, `ecr:PutImage`) are checked on the
  thing that is changed. With the tags required, that is the project's own. So these are refused only
  with `without_tags`.

**Tags in an update.** Some actions change a thing and its tags in one call. rdk has a table of those that begin
with `Put`, `Update`, `Modify` or `Alter` and have a condition key for tags in the request, taken from AWS's
published list of 2026-12-25, less four that were measured (below). With `without_tags` they are refused unless
every resource has this environment's names, with the region and account written as placeholders. With the names
they are allowed, as a service that does not count a new thing's tags would otherwise have no way to make one. The
approver then sees that names alone hold it, and that they can fit another project: `acme-dev-*` fits a project
called `acme-dev`. Whether each really changes the tags of a thing that exists was tried for six:

| Action, on a thing that exists | What it does with the request's tags |
|---|---|
| `codebuild:UpdateReportGroup` | Replaces the thing's tags, and needs no other permission: a real takeover. In the table |
| `cognito-idp:UpdateUserPool` | Replaces them, if `cognito-idp:TagResource` is allowed too. In the table |
| `cloudwatch:PutMetricAlarm`, `events:PutRule` | Ignores them. Not in the table |
| `ssm:PutParameter`, with overwrite | Refuses the call (`ValidationException`). Not in the table |
| `logs:PutDeliverySource` | Refuses the call (`ConflictException`). Not in the table |

Actions that give a way into a service's data, such as `redshift:GetClusterCredentials`, have the same rule.

**A wildcard that fits an action of the first list, or one that gives credentials, is allowed, and a denial takes
those actions out again**: `ssm:*` works for parameters and cannot run a command. The denial, `NoCode`, names each
action that the repository's statements could reach, and the approver sees it. **It matters for ECS** (measured):
without it, `ecs:CreateService` with the project's tags succeeded on another project's cluster. With it,
`ecs:ExecuteCommand`, `ssm:UpdateMaintenanceWindowTask`, `ssm:UpdateAssociation` and `codebuild:StartBuildBatch`
were refused as explicit denials, and so were `ecs:StartTask` and `ecs:CreateTaskSet`. That policy's `NoCode` had 23
actions: 14 were called, and all refused; 9 were not tried.

**ECS is not supported yet.** Its cluster can be required by name, with the condition `ecs:cluster` on
`RunTask` and `StartTask`. That was considered and is not enough: AWS's list does not have the key for
`CreateService`; a name such as `acme-dev-*` also fits a cluster of a project `acme-dev`; and a
useful task needs a role of its own, which rdk cannot pass to ECS (*Roles that a module creates*).
It belongs with that.

**The lists cannot be complete, and the design does not pretend that they are.** AWS has hundreds
of services. Every name was checked against AWS's published list on 2026-12-25; which actions
belong was judged from their names and from what they are checked on. So where rdk has not tried a
service, the approver is the last guard, and sees it at the top. The direct ways (`iam`, `sts`,
`cloudformation`, `s3`) are closed completely, because rdk refuses the statement. The denials that
the role has today also still hold, for rdk's own roles, the boundary, the state bucket's
settings and every stack.

### What the limits do not cover

- **A service that does not count a new resource's tags, and wants a second permission to tag it,
  cannot be used.** The tagging action needs a reason there, and with one it is refused. S3 needs this, and
  has a kind. CloudWatch alarms may (*An alarm*).
- **A name that fits, without tags, can be overwritten.** `events:PutRule` creates or
  changes, and is judged by the tags in the request (measured). The schedule of another owner's untagged rule
  called `acme-dev-...` could be changed. The rule stays untagged.
- **Not every service counts a new resource's tags**, as queues, rules and APIs do. SSM, ECS, Cognito
  user pools and log delivery sources do too (measured). S3 did not
  (DD-21), and CloudWatch alarms and CodeBuild report groups do not (measured). For such a service an ordinary statement
  does not allow the creation. The creating action needs one with a reason, held by the name; see *An alarm*.
- **A part of a resource may be judged by its own tags**, as a stage is. rdk knows this only of
  API Gateway. Another service may have the same hole.

- **What a merged module can open to others.** With `sqs:*` it can give its queue a policy that lets another account
  in, and with rdk's own rights on buckets it can do the same there. It can also make a role that another account
  may assume (*Roles that a module creates*). No statement or boundary prevents either: the review of the pull
  request does.

So each statement is shown to the approver as **tried** or **not tried** by rdk. Tried
means that this section's limits were tested in AWS for that service *and* sort of resource: today
SQS queues with this project's names, EventBridge rules with them, and HTTP APIs.

### Where it goes: a template for each repository

`roles.yaml` is one template for everyone today. It becomes a base plus this
repository's additions.

- **No `permissions` in any definition:** the template is the same as today, byte for byte. This
  holds for a project that has raw definitions from pull request 1 too. (An earlier draft
  added statements for any raw definition. That is dropped.)
- **Any `permissions`:** the template also has one managed policy, `Permissions`, attached to the
  apply role, and outputs with the ids of its
  statements, `Permissions1` and on.

```yaml
  Permissions:
    Type: AWS::IAM::ManagedPolicy
    Properties:
      Description: What the raw Terraform of this repository needs. Generated by rdk.
      Roles:
        - !Ref ApplyRole
      PolicyDocument:
        Version: "2012-10-17"
        Statement:
          # jobs (rdk/jobs.yaml)
          - Sid: Sqs2d5ea5c1
            Effect: Allow
            Action: sqs:*
            Resource: !Sub arn:aws:sqs:*:*:${Project}-${Environment}-*
            Condition:
              StringEquals:
                aws:ResourceTag/rdk:project: !Sub ${Project}
                aws:ResourceTag/rdk:environment: !Sub ${Environment}
          # The apply role may read this policy and never change it.
          - Sid: KeepPermissions
            Effect: Deny
            NotAction: [iam:Get*, iam:List*]
            Resource: !Sub arn:${AWS::Partition}:iam::${AWS::AccountId}:policy/${AWS::StackName}-Permissions-*
```

- **The apply role's own text does not change**, since the policy names the role and not the
  reverse. So `RolesVersion` stays 3.
- **`KeepPermissions`.** The role's denials name the boundary but not this policy. Nothing
  allows the role to change it, so this is a second lock, as the boundary has.
- **The policy has no name of its own.** CloudFormation makes one from the stack's, which the
  naming policy chose. That saves a stack parameter, which would have changed every
  deployment's file. It relies on the stack's name being short enough not to be cut; rdk
  refuses `permissions` with a stack name over 90 characters (the default's is 43 at most).
- **The boundary is deleted before this policy**, by one more line under its `DependsOn`.
  Otherwise, deleting the stack too early could take the permissions away while the role that
  must clean up is still there.
- **The author chooses the region and account in the ARN.** The examples have `*` for both, so
  that a resource in `us-east-1` works. The role cannot reach another account by its own policy
  alone. `${region}` and `${account}` are narrower.
- Reasons are text from a definition, and end up in a comment, a shell script and a README. They
  must be one line of 10 to 200 printable characters, and each file escapes them. A test tries
  quotes, backticks, `$(...)`, `#` and terminal escape codes.

**Several modules that ask for the same thing** get one statement. Statements are compared after
sorting their lists, so order does not matter, nor does one value against a list of one. The
comment names every definition and has every reason. Statements that overlap but differ (`sqs:*`
in one, `sqs:SendMessage` in another, or the same with another condition) are both written; IAM
adds them together. **So a condition in one module does not narrow what another module asks for.**
Removing one of two that agree changes no permission.

**Several environments and accounts.** A definition has no values per environment (rule 4), so
every environment asks for the same. The template is one, and the names and tags come from each
stack's parameters. Each environment's stack gets the policy when its account's `bootstrap.sh`
is run: once for each account, for all of its environments. A production account that has not
been done stops only production's apply.

### Size

Measured offline, in characters as IAM counts them. "Longest" is a project of 20 characters, an
environment of 8, and the longest partition.

| Repository asks for | Usual names | Longest |
|---|---|---|
| A queue | 404 | 521 |
| A schedule | 418 | 535 |
| An HTTP API, stages closed | 777 | 887 |
| An HTTP API, stages open | 598 | 701 |
| The two for another team's topic | 603 | 699 |
| Queue, schedule and API, closed | 1,199 | 1,393 |

Before the review's changes, and with a shorter longest name, thirteen services took 3,367 and
3,969, or 3,874 and 4,476 with a condition on the region in each.

`KeepPermissions` is 160 to 190 of each. A statement costs about 200 to 300, and a condition on the
region 39 more. A long condition can cost much more, and rdk sets no limit but the policy's.

| Limit | How near |
|---|---|
| 6,144 for a managed policy | About 18 different statements at the longest names, or 16 with a condition on the region: the three above, and others made up to be long |
| 10,240 for the apply role's inline policies | **Not used.** They stay at about 3,600, or 4,630 at the longest. Inline, thirteen services would have left about 1,650 |
| 51,200 bytes for a template that the CLI sends directly | 21,665 today. Thirteen services with 200-character reasons: 30,344. Twenty long ones: 35,868. (Those two were measured on a template of 21,036, before the form changed, without conditions) |

rdk counts at the longest names, and refuses a policy over 6,144 with the size of each statement. A
second policy could hold more; it is not built until someone needs it.

### Approving it

The person approving runs `bootstrap.sh`, as now. Before it changes a roles stack, it compares
what the stack has with what the branch asks for, and asks:

```text
acme-dev-rdk-bootstrap: what the repository's own Terraform may do in environment dev

  REACHES, OR MAY REACH, PAST THIS PROJECT
  + Snse470c826  sns:Subscribe   (NOT tried by rdk)
      on arn:aws:sns:ap-southeast-2:111122223333:platform-alerts
      only if StringEquals "sns:Protocol" = "sqs"
      only if StringLikeIfExists "sns:Endpont" =
        | "arn:aws:sqs:ap-southeast-2:111122223333:acme-dev-*"
      THE CONDITION ABOVE MAY LIMIT NOTHING: a call without the key is allowed too, so all
        | of them are if the key is mistyped or never sent
      whoever's it is: this project's tags are not required
      for alerts: "The platform team owns the alerts topic. We subscribe our queue to it"

  THIS PROJECT'S TAGS AND NAMES
  = Sqs2d5ea5c1  sqs:*   (tried by rdk)
      on arn:aws:sqs:*:*:acme-dev-*
      for jobs

  RDK ADDS
    KeepPermissions: The apply role may read this policy and never change it.

  NO LONGER ASKED FOR
  - Events83f6668c  events:*
      on arn:aws:events:*:*:rule/acme-dev-*
      if anything still uses it, the next deployment cannot remove it

Allow what is marked + in the account workloads-dev (111122223333)? Type yes:
```

- **No line is the author's.** Each begins with rdk's own words, what the author wrote is in quotes, and the
  script folds long lines itself, with a mark, so that a terminal does not. Two spaces together are refused
  in every text, and a condition key may have a space or `=` only in the name of a tag.
- **A condition that may limit nothing has a line that says so**: an operator that also holds without the
  key, unless every call sends it, and a value that everything fits, the key's own variable included.
- **What AWS or its CLI says** is shown in the same way, on one line of visible characters, folded.
- **`TAKE CARE`** is before what lets others in: `kms:PutKeyPolicy`, `kms:CreateGrant` and
  `cognito-identity:SetIdentityPoolRoles`.
- `+` is new, `=` is there already, `-` would go. What reaches furthest comes first.
- **What is there already is decided by the whole statement**, through a full SHA-256 of it, and
  never by the short id, which is a label. Eight digits can be made to collide on purpose: a new
  statement would then be shown as `=`.
- What rdk adds (`ApiTags`, the denials) is listed below the rest, in words.
- **A removal has a question of its own**, because it can also mean that the branch is behind
  another one that was bootstrapped first (below). Its action and resource come from the deployed policy, as
  the branch no longer has them, and are cleaned and folded like the rest. If AWS does not show the policy,
  the script says so and shows the ids.
- **With both an addition and a removal**, it says first that they may have to be two pull requests (below).
- With nothing new and nothing gone it does not ask. A repository with no `permissions` never
  sees any of this.
- Without a terminal it stops, unless it is given `--allow-new`, and `--allow-removal` for the
  second. So a script does not approve by accident.
- The same list, with the statements in full, is in each account's bootstrap README, so the pull request
  shows it. People who deploy `roles.yaml` in another way read it there.
- **The script checks `roles.yaml`, in every project, and `permissions.json` against the hashes in `roles.yaml`**,
  before it does anything, and stops if they differ. That finds a file changed by hand or by a merge. It does not
  find one that was changed on purpose with its hash.
- **Nothing in the branch can prove the branch.** It can change the script, the files and the pipeline together. The
  check job compares the files with what rdk generates, but not for a development build, and the branch
  can change that job. So the script and the README say what does work: run your own copy of rdk on the
  branch, see that nothing changes, and read what the branch changes. With a development build it warns.

The pipeline cannot do this itself. It may not touch CloudFormation. **A merged definition
therefore grants nothing.** Only an administrator does.

### Knowing whether the deployed roles are enough

Four things are compared, each for one question:

| What | Question | If not |
|---|---|---|
| `RolesVersion` (3, unchanged) | Is the shared base new enough? | Apply stops |
| `Permissions`, new: the ids of the statements in the deployed stack | Is every statement that this repository needs there? | Apply stops |
| `TemplateSha256`: now the hash of this repository's template | Is anything different at all? | A warning, if the same statements are in both |
| `BaseSha256`, new: the hash of the template without the permissions, only in a stack that has some | Is the rest different, while the stack has statements that the branch does not ask for? | A warning, to update after the removal is deployed |

**An id** is the service and the SHA-256 of what the statement asks for. People see the first eight digits, as in
`Sqs2d5ea5c1`; the stack, `environments.json` and every comparison have all 64. It covers `Action`, `Resource`,
`Condition`, and whether the tags are required, with lists sorted and the letter case of actions and keys ignored.
So a changed condition is a new id, and stops the apply until it is approved. It leaves out the reason, the `Sid`,
the definition's name and rdk's own additions. So a new reason or a renamed definition only warns, and a later rdk
that words a policy better does not stop anyone's deployment. `bootstrap.sh` then prints the list without asking,
and says that a reason may be new: the stack's hash tells it that something is, but not what. The hash starts with a
number for the form, which is raised only if older statements would not work, as `RolesVersion` is. An output holds
at most 1,024 characters, so the ids are in as many as they need: `Permissions1`, `Permissions2` and so on.

`environments.json` lists the ids with their definitions. The field is left out when there are
none.

```json
"permissions": [{ "id": "Sqs2d5ea5c1<56 more digits>", "definitions": ["jobs"] }]
```

**A pull request that adds a permission before the bootstrap:**

| Step | What happens |
|---|---|
| The pull request opens | The plan runs as usual, as it only reads. A warning says that `jobs` needs `sqs:*`, that the deployed roles lack it, and what to run |
| Merged without the bootstrap | The apply **stops before Terraform**. Nothing is half made. The message names the definition, the statement and `bootstrap.sh` |
| The bootstrap is run, then the job again | It deploys |
| The bootstrap is run from the branch, before the merge | No warning on the next run, and the merge deploys. This is the usual order |
| The pull request is closed without merging | The roles have more than `main` needs. Every run says so, as a notice, until the script is run from `main`, once `main` is deployed to every environment in the account |

**Two pull requests at once.** Each branch's script deploys only what that branch asks for. If one
is bootstrapped after the other, it would take the first one's permission away. The script
shows that as a removal and asks. If the answer is yes, the first pull request's apply stops
before Terraform and says why. Merging the first, and updating the second from `main`,
avoids it.

**A removal is the other way round: merge, let the apply destroy in every environment in the account, then bootstrap
from `main`.** `bootstrap.sh` does all of an account's environments in one run. If development and production share an
account and production waits for a reviewer, a green development job is not enough: production's apply would then
be refused. So each message, the script's question and the README say "every environment in this account". The live test
found three things that went wrong here, and they are changed:

- The plan of such a pull request also warned that the roles were out of date and should be updated. Someone who
  did that at once would take the permission away before the apply that needs it. While the stack has a permission
  that the branch does not ask for, no message says to update the roles now, whatever else differs. The one
  notice says to do it from `main`, once the merge is deployed to every environment in the account. If the rest of the template is out of date too
  (`BaseSha256`), a warning says that, with the same time to do it. If the stack also lacks a permission, the
  message about that one says when, and the others point to it.
- If it is done too early, the apply shows AWS's refusal. An annotation now says that the permissions were probably
  taken away too early, and what to do. **Terraform gives no address** for a resource that is in no configuration,
  so the first form of this, which looked for one, never appeared in AWS. It now takes what Terraform began to
  destroy and did not finish, in modules that the Terraform no longer calls, and only if AWS refused something
  without an address. The refusal can still be about something else, so it says "if". It says nothing for a plan, an
  explicit denial, or a refusal by another sort of policy.
- CloudWatch's refusal is in the error's details ("api error AccessDenied: UnknownError") and names no action. The
  annotation now has AWS's own words from there. Only text in the form that AWS's SDK writes is kept, as the details
  can hold a value, or all of a provisioner's command with a secret in it. EventBridge leaves out "api error", so that is
  needed only where the text does not begin with the operation.
- **The README of a repository without permissions has no steps for this**, and the last definition that had some may
  be the one that is gone. So the annotation has a `git show` command for the README from before it went. The other
  way, the steps in every README, would change files in projects that never had permissions.
- The apply now waits for IAM also when the only recent change is a permission given back in that way.

**A pull request that adds one permission and removes another cannot follow either order.** Before the merge, the
bootstrap takes away what the apply needs to destroy; without it, the apply stops. Going back to the older commit
takes the new permission away, and the apply stops again. So it is two pull requests: **add first, then remove**.
The plan's check and `bootstrap.sh` say so when they see both. They cannot refuse it, as a statement that was
only changed looks the same, and is right if the new one allows what the old one did. A branch that was bootstrapped
after another looks the same too, so they name all three.

**The way out for someone already there** needs no older commit: put the old statements back, in the `permissions`
of a definition that remains and beside the new ones, bootstrap from that branch and merge. That apply destroys what
is left. Then remove them. The id of a statement does not depend on its definition, so this gives back just what was
there. The bootstrap README has the steps, and they worked in AWS.

`bootstrap.sh` does not keep the old statements by itself. It would have to write a template that no
commit has, with the denials that the old statements needed, such as `NoCode`; see the backlog.

**After a bootstrap, IAM needs a few minutes.** A changed policy took two to three to have its
effect at API Gateway, and answers changed back and forth meanwhile. So when the stack finished
changing a short while ago and the repository has `permissions`, the apply job waits and says so.
The stack tells when its last change **began**, and not when it ended, so the job waits until six minutes
after that: a change of the roles takes a minute or so. Reading the end would need the stack's
events. If an update takes longer than that, the wait is too short.

Later, with rdk's own policy, new role sessions had the change within 35 to 41 seconds of the
update's start. Those are upper limits, as the first try was at about 33 seconds. The slowest case seen was
105 seconds, in a session from before the change. Six minutes stays, because of the earlier measurement.

### When the declaration is too narrow

If a needed permission is not declared at all, rdk cannot know. Terraform fails
part way with an access error. The pipeline already turns each Terraform error into
an annotation with the resource's address. For an access error under a raw
module, the annotation will also say:

> The deploy role may not do `sqs:TagQueue`. If the module needs it, add it to
> `permissions` in the definition `jobs`, for example (a statement to copy), then bootstrap again.

For what rdk refuses in any definition, it says so instead, from the same lists that `rdk apply` uses. For
`iam:PassRole` it says that a role can be passed only to Lambda for now. The statement has this environment's names, if the resource that AWS refused has them, and otherwise a
place for the ARN.

When the plan role is refused something, the annotation says that `permissions` cannot help, as
they are for the apply role only. When rdk denies the action, it says that too.

A refused stage gets its own: "Stages are closed. Use `target` on the API, or open them", with the
statement that opens them. After a bootstrap, a re-run continues from where it stopped.

### Order of changes

| Change | Order |
|---|---|
| Add a permission, or a module with one | Open the pull request, run `bootstrap.sh` from it, merge |
| Remove a permission, or a module with one | Merge, and let the apply destroy the resources in every environment in the account. Then run `bootstrap.sh` from `main` |
| Close stages again | The same as a removal: replace the stage with quick create first, in every environment in the account, then bootstrap |
| Change a statement, such as its condition | Its id is new. Run `bootstrap.sh` from the pull request and merge soon after: until then an apply of `main` stops, before Terraform, as its statement is gone |
| Swap a statement that the old resources still need for another | An addition, then a removal: two changes, and the second one's bootstrap once it is deployed to every environment in the account |
| Declare an `access` profile, or another action in one | As an addition: bootstrap from the pull request, then merge |
| Connect another function to a declared profile | Merge. No bootstrap |
| Remove a profile, or an action of one | As a removal, once it is deployed to every environment in the account, and **never the bootstrap first**: `bootstrap.sh` stops while a function in any of them still has it (*Taking access away*) |
| Change a condition or a resource by hand in `access` | An addition, then a removal: two changes, and the second one's bootstrap once it is deployed to every environment in the account |
| Any bootstrap from a branch that is behind `main` | Merge `main` into it first. An older rdk's script on such a branch can take live access away with only a question, or none |
| Rename, replace or remove what holds data | Make the new one beside the old, move the data, then remove the old (*What is lost when a module's resources go*) |

If the bootstrap comes first in a removal, the apply cannot destroy the resources and fails part
way. Nothing is lost: bootstrap again from the commit that had the statement, and re-run.

### Reading: the plan role

The plan role gets **no additions**. A plan reads every resource that a module has, and
`ReadOnlyAccess` is expected to cover that for most services, queues, rules and APIs
included. Not measured with the plan role itself: the live test must.

- If a service's read action is not in `ReadOnlyAccess`, the plan of a deployed module fails, and
  the annotation says that this cannot be fixed by `permissions` in v1. A secret's value, read by a
  data source, is one. A later key on a statement could give it to the plan role as well.
- The first plan of a new resource reads nothing, so such a gap shows only after the first apply.

**`ReadOnlyAccess` allows too much for queues.** It includes `sqs:Receive*`, so both roles could
take messages from any queue in the account. A mistake in a hook could swallow the project's own
jobs. Both roles are now refused `sqs:ReceiveMessage` on every queue (DD-24). A module's `sqs:*`
does not undo that, as a denial wins. It changed the shared base, so it was a separate small pull
request, before this one. This one then stays invisible to a project with no `permissions`.

### Upgrading

**A project with no `permissions`:** nothing changes in AWS, no bootstrap is needed and no warning
appears. `roles.yaml` and its hash, `account.yaml`, `environments.json`, the bootstrap
README and all Terraform are the same, byte for byte, which a golden test holds. Three generated
scripts have new code that does nothing there: `check-bootstrap.sh`, `lib.sh` and `bootstrap.sh`.

**The first `permissions` statement** needs one bootstrap for each account. The stack is updated in
place, with one new policy. Nothing is replaced.

**An older rdk** refuses the field, as pull request 1's does (`not-supported-yet`), and
writes nothing.

### For documentation, diagrams and tests of IAM

The graph gets a list of what the deployment may do, beside its nodes and edges:

| Recorded | For |
|---|---|
| The id, and every definition that asks, each with its reason | Documentation: "what may the deployment do, and who asked" |
| `Action`, `Resource` and `Condition`, and which of the four limits in *What limits a statement* applies | Diagrams: a mark on a module that reaches past the project |
| The statements rdk wrote, with the project, environment and account left as named blanks | Tests: the policy as it will be, for any environment |
| Whether rdk adds or removes a denial for it | The same |

These are **not edges**. An edge says what one resource does to another when it runs; this is
what the deployment may do. A diagram must not draw it as a connection.

From that list the future tests can make their cases by themselves, for the policy simulator:
allowed with the project's tags, refused with another project's, another environment's and none.
The simulator does not look tags up, so the test supplies them. **It must supply every other key
in a `Condition` too**, with a value that matches, and then leave each out or change it and expect
a refusal. The record has the keys, operators and values for this. For an operator such as
`StringLike` or `NumericLessThan` rdk can make a value that fits; for a key that it cannot, the
test says "not tested" and does not pass. A statement with a reason cannot be tested as "refused
elsewhere". The record says which those are, so the test can report them rather than pass in
silence.

**For `access`** (pull request 3) the graph also has:

| Recorded | For |
|---|---|
| For each connection to a raw module: the profile, its description, the actions, the real resources, the condition, and the values passed | Documentation, and the words on an edge: "site: Announce something" |
| For each entry of the boundary: its id, its form, its reason, and every function that has it | "What any role here may be given, and who has it"; tests of what must be refused |
| Which profiles nothing connects to | Documentation: these are for the module's own roles, or for nothing |

- **Room for description fields:** a profile, a connection entry, an output, an input and a statement are all mappings.
- **Which way data goes for a profile** is not said. Until an optional field says it, the edge makes no claim.
- **IAM tests** can take three cases from each connection: allowed on the real ARN with the role's policy and the
  boundary together; refused for each action that the role has not; refused on a resource with another project's
  tags.

### Guarantees that weaken

| Today | With `permissions` |
|---|---|
| Every repository has the same roles, so reading them once is enough | An administrator must read each repository's additions |
| The apply role has only services that rdk studied and tested | It has any service the repository declares. rdk checked the form of the statement, not how that service behaves |
| Everything it changes has the project's tags | Not with `without_tags`, which can reach other projects |
| Every role that a deployment makes can do only what rdk's kinds offer | The boundary also allows what `access` declares (pull request 3), to any such role, and in later merges too |
| rdk's connections are the full list of who can reach what | Declared connections are listed too, but a module can write a policy that it does not declare |
| Names, log retention and similar policy are applied everywhere | Inside a module they are passed in, not enforced (DD-5) |
| Every environment has the same resources | A module can break this |

These stay: no role without the boundary; no change to the boundary, the deploy roles, the state bucket or any
stack; the deployment cannot remove rdk's tags (a function could, if an approved profile lets it change tags);
nothing granted without an administrator.

### Alternatives

| Form | Why not |
|---|---|
| `actions`, with `names` or `ids`, and rdk builds the ARN | The first draft. It had no conditions, and its terms had to be learned. The user chose IAM's form. Its two objections are met: rdk still adds the tags, and the names come from six placeholders |
| Every IAM element, `Deny` included | A denial is for the whole role, so one module could stop another, or rdk |
| A policy file the user owns | The same, and rdk could not check it or explain it |
| A service name only (`sqs`), with patterns kept by rdk | rdk would have to know every service, which the escape hatch exists to avoid |
| Additions to the apply role's inline policy | It would change the base, and the space is wanted for new kinds |
| `RolesVersion` raised for each addition | One number for everyone cannot say what one repository lacks |
| The union of what is deployed and what the branch asks for | Nothing would ever be removed |

### Roles that a module creates

A module may create a role already, if it uses the path, the boundary, the names
and the tags. IAM refuses it otherwise. Such a role can do no more than the
boundary allows.

It can be passed only to Lambda. So a module cannot, in v1, use a service that needs a role of its own: EventBridge
Scheduler, Step Functions, an API Gateway authoriser role. Two later fields would open this without changing
anything here: the services a role may be passed to, and what the module's own roles may do, for the boundary.
`access` is the second (pull request 3). The first needs no field: *One general rule for what rdk cannot limit*.

**Such a role can also have managed policies attached**, AWS's or the account's: the apply role's `iam:*RolePolicy`
includes `iam:AttachRolePolicy`, held to roles with the boundary, and rdk's own Lambda module uses it. (An earlier
version of this section said that it is refused. That was wrong.) The boundary limits them as it does every other
policy.

**Who may use the role is not limited.** The module writes the role's trust, when it creates the role and later
(`iam:*RolePolicy` also fits `iam:UpdateAssumeRolePolicy`), and the template cannot check what is in it. It may name
another AWS account, which could then do whatever the role's policy and the boundary allow: today, read and write
the objects in the project's buckets.

Service-linked roles are not supported in v1: the role cannot create one.

### `lambda` in `permissions` (pull request 3)

**Built (D).** The denial was measured in AWS by hand (measurement 4), and not yet as rdk writes it.

`permissions` refused every `lambda` action before. The reason was that to change another project's function is to
run code as its role. **With the project's tags that cannot happen**, and the role may do everything to its own
functions already. So `lambda` is allowed there unless the statement has `without_tags`. That opens event source
mappings, and whatever else in Lambda has tags. A module that makes a mapping has

```yaml
permissions:
  - Effect: Allow
    Action: ["lambda:*EventSourceMapping", "lambda:TagResource", "lambda:UntagResource"]
    Resource: "*"
```

**The tags are not enough for a mapping.** IAM checks them on the mapping, and not on the function that it calls. So
a merged module could connect a queue of its own to *another project's* function, if that function's role may read
any queue, and send it whatever it likes. **rdk closes this by itself**: if a statement can match creating or
updating a mapping, wildcards included, the policy also gets

```json
{
  "Sid": "OwnFunctionsOnly",
  "Effect": "Deny",
  "Action": ["lambda:CreateEventSourceMapping", "lambda:UpdateEventSourceMapping"],
  "Resource": "*",
  "Condition": {
    "ArnNotLike": {
      "lambda:FunctionArn": "arn:aws:lambda:ap-southeast-2:111122223333:function:acme-dev-*"
    }
  }
}
```

- The author writes nothing for it, and the approver sees it, as with `NoCode`. A denial fits any wildcard, and also
  refuses a call that does not name the function to IAM.
- **`access` gets the same denial in the boundary**, for a function that makes mappings when it runs.
- What is left: names overlap, so `acme-dev-*` also fits the functions of a project called `acme-dev`.
- **An update is held on both functions** (measurement 4, by hand, for SQS and the deploy role): the one that the mapping
  has, and the one that it is to get. A move to a decoy was refused in all six ways tried. A new batch size, and moves
  between our own functions, their aliases and versions, work, also when the call names no function: AWS then uses the
  one that the mapping has. The tags refused another project's mapping and an untagged one.
- **A mapping with our tags that calls another project's function can be deleted, and not repaired**: any change of it is
  refused, a move to our own function included. Someone else must have made it. Terraform deletes it and makes a new one.
- **Not measured**: the denial in the boundary, and sources other than SQS.
- **Micro VMs** are newer than this design. Their images have tags, but running one starts code with a role, and
  another action gives a shell in it. Both sorts are refused by name, and denied where a wildcard has them, as
  for other services (*What is always refused*).

### What the boundary must allow (pull request 3)

An execution role can do only what both its own policy and the boundary allow. The boundary is one policy for every
role that a deployment makes in the environment. `roles.yaml` gets, at the end of `Boundary`, the statements of
every declared profile, as `internal/perm` writes them for `Permissions`: placeholders filled, tags added unless
there is a reason, conditions as they are. For the topic:

```json
{
  "Sid": "AccessSns3f9a1c20",
  "Effect": "Allow",
  "Action": "sns:Publish",
  "Resource": "*",
  "Condition": {
    "StringEquals": {
      "aws:ResourceTag/rdk:project": "acme",
      "aws:ResourceTag/rdk:environment": "dev"
    }
  }
}
```

**An entry is one action of one statement**, and its id is `Access`, the service, and the SHA-256 that `permissions`
uses, of that one action with its resource, its condition and whether tags hold it. Entries that differ only in the
action stand in one statement of the boundary. So an action more in a profile is an entry more, and takes none away.
The name of the profile, the module and the output are not in the id: a rename needs no approval.

The ids go in the same outputs and the same list in `environments.json` as those of `permissions`, so what compares
them today works for these too. `RolesVersion` stays 3. The boundary gets a new version, in place. A repository
without `access` has the same `roles.yaml`, byte for byte.

**The tags hold there** (measured). A function's role had `*` on `*` in its own policy, and the boundary had
`Resource: "*"` with both tags. The project's own topic, parameter, table and queue could be used. Another
project's, another environment's and untagged ones were refused, and each refusal named the boundary.

**Size.** rdk's own statements are 922 characters (1,085 at the longest names) of the 6,144 that IAM takes for the
boundary. rdk counts, and refuses more.

### Approving `access`

The same script, list and question as for `permissions`, with a group of its own:

```text
  WHAT ANY ROLE DEPLOYED IN THIS ENVIRONMENT MAY BE GIVEN, FROM NOW ON
  Later merges can use this without asking you: for other functions, or for a role that someone
  outside this account may use.
  + AccessSns3f9a1c20      sns:Publish   (tried by rdk)
      on anything with this project's and environment's tags
      for news, publish: "Announce something"
  + AccessBedrock77b0e4d1  bedrock:InvokeModel   (NOT tried by rdk)
      on arn:aws:bedrock:eu-west-1::foundation-model/example
      whoever's it is: this project's tags are not required
      for models, summarise: "Summarise a text"
      without the tags, because: "Models are AWS's, and have no tags"
```

"Tried" is for SNS, SQS, SSM and DynamoDB, where the tags were seen to hold a role by its boundary.

**It is wide, and it lasts.** The apply role can make a role only with the boundary and in the path, but nothing
checks who may use the role: IAM has no condition for that. A merged module can make a role that another account may
assume, and give it anything in this list. That is so today for the objects in the project's buckets. The review of
pull requests is what guards it. (A warning in the plan is in the backlog.)

**One run of the script is for one account, and does all of its environments.** Today it approves and deploys one
stack after another, so a "no" at the second leaves the first changed. With pull request B it **checks every stack, and asks every
question, before it changes any**.

**No new bootstrap is needed for** another function that connects to a declared profile, another resource with the
same statement, a rename or a description. **One is needed for** a new action, resource by hand, or condition.

### Taking access away

**Removing an entry from the boundary too early fails in silence.** When it was tried with a queue, the function
stopped receiving after about four minutes, the event source mapping still said `Enabled`, and nothing reported it.
For `permissions`, too early only stops the next deployment. So before an `Access` entry goes, `bootstrap.sh` reads
the deployed roles of **every environment of the account**, with their inline and attached policies. So a
production that still waits for a reviewer stops it too. A role is an environment's if it has that environment's
boundary, whatever its path:

| Found | What the script does |
|---|---|
| A statement with the entry's id as its `Sid`, so one that rdk wrote | **Stops**, names the roles, and changes nothing. `--allow-removal` does not pass this |
| Another statement that can match the action, or has `NotAction`, or a policy that it cannot read | Names the roles in the ordinary question about a removal: "these may still need it" |
| Neither | The ordinary question |

One call, `get-account-authorization-details`, gives every role with its boundary and policies, and the account's own
policies. It took 2.6 seconds for 81 roles, where one role at a time took 162 seconds for 50 (measured). The CLI joins
the pages of a large account. AWS's own policies are not in it, so the script reads each one that these roles have,
once. If the roles cannot be read, it stops. The script also shows what the boundary would no longer allow, and looks
for the first row again after the last question, as a deployment can happen while one is open.

A policy that a module writes itself is in the second row, as rdk cannot say what it is for. A module's role with
`policy_json` is in the first. The first row has no way
through in the script. Whoever deploys `roles.yaml` in another way has no guard, and that is also the way out in an
emergency.

*What is left:* a deployment in the moments between the last look and the change.

**A changed statement is a new entry and an old one that goes.** For a condition or a resource by hand, that takes
two changes, as for `permissions`: add the new statement beside the old, bootstrap and deploy. Then remove the old, and
bootstrap again once that is deployed to every environment in the account.

**One change that removes an entry in use and adds another has the same way out, and no other.** "Merge the removal
and let it deploy" cannot work there: every apply stops, as the roles lack the new entry, so the old one never leaves
the functions' roles. Two merges are the same while production still waits for the first. So when something is also
new, the script says to declare the old statement again beside the new one, in the `access` of a raw definition that
remains: the entry's id does not depend on the definition, the profile or the output, so `Resource: "*"` with the same
action and condition is the same entry. Then bootstrap, deploy, and remove it in another pull request.

**A role left by a destroy that failed** keeps the stop, and no deployment changes it any more. An administrator must
delete it. The message and the README say so.

### In the wrong order

| What was done | What happens |
|---|---|
| Added, and merged without the bootstrap | The apply stops before Terraform and names the entry and the module. Nothing is half made |
| Bootstrapped for one account only | Its environments deploy. Another account's apply stops before Terraform |
| Bootstrapped from the pull request, and the request is closed | The boundary allows more than `main` needs. No role has it. Each run says so |
| Removed, and bootstrapped **before** the merge, or before it is deployed to every environment in the account | `bootstrap.sh` stops and names the roles |
| The same, by another way than the script | Silence, as above. The next plan or apply **of `main`** says that the roles lack the entry, and an apply stops. Bootstrap from the commit that had the entry, or from `main` if it has it |
| Bootstrapped from a branch that is **behind `main`**, with this rdk | `bootstrap.sh` stops, if a function has the entry. Merge `main` into the branch |
| The same, from a branch whose rdk is older than this pull request | **No stop.** That branch's own script asks its ordinary question, or none if it is from before `permissions`. So: bootstrap only from a branch that has the current `main` in it |
| Removed, merged, and never bootstrapped after | Works. The boundary allows more than is used, and each run says so |
| Bootstrapped and merged within minutes | The apply waits until six minutes after the stack changed, as for `permissions`. (A running function got an addition to the boundary after 29 to 38 seconds, and a removal after about 60, for SNS) |

### What is lost when a module's resources go

Remove or rename a definition, or change something that Terraform can only replace, and **what was inside goes with
it**: rows, messages, files, keys. rdk does not know which resources hold data. So the comment on the pull request
names the types that will be deleted or replaced **in a custom module**:

> **Warning:** this deletes or replaces resources of your own Terraform: `aws_dynamodb_table`, `aws_kms_key`. If they hold data, it is lost unless you have moved it.

**Types that hold nothing and are often replaced are left out**, so that people go on reading it: those whose names
end in `_policy`, `_attachment`, `_association`, `_permission`, `_deployment`, `_target`, `_mapping`, `_rule` or
`_record`, or begin with `random_`, and a list of exact types: `terraform_data`, `null_resource`, roles, functions,
alarms, the parts of an HTTP API and of a network. They stay in the list of changes below it. A type that rdk has never
heard of is named. An S3 bucket has its own warning, which now also says if the plan has `force_destroy` for it, with
which its objects go too.

**A plan does not say what a definition that is gone was.** If all that goes is what rdk's own modules make, by type and
name, the script takes it for a function or a bucket of rdk's. The same test is used when the name still exists as a
definition of another kind. A custom module with only an `aws_lambda_function.this` and
an `aws_cloudwatch_log_group.this` looks the same, and is not named.


The pipeline reads the plan's list of changes for that comment already, and warns of a bucket today. To move the
data first, make the new resource beside the old, move over, and remove the old in a later merge. `prevent_destroy`
in the module stops the plan.

### What `rdk apply` checks (pull request 3)

Every message names the file and the field. An error stops before anything is written.

| Case | Code | Message, and hint |
|---|---|---|
| A connection's profile is not in the target's `access` | `field-not-in-choices` | `"connections.news[0].profile" is "publihs"; "news" offers: publish`. Hint: did you mean publish? |
| A raw target with no `access` | `connection-target-no-offer` | `"connections.news" connects to "news", which offers no access`. Hint: add `access` to `rdk/news.yaml`, for example … |
| A profile with neither `statements` nor `values` | `access-empty`, new | `"access.publish" gives nothing`. Hint: add statements, or values |
| An output that is not declared | `reference-output-unknown` | `"access.publish.statements[0].Resource" names the output "topic_am", which "news" does not declare`. Hint: did you mean topic_arn? |
| `${outputs…}` with `without_tags`, in a `Condition`, or in `permissions` | `permission-bad-placeholder` | `… : the administrator could not see what it stands for`. Hint: write the ARN by hand, as in … |
| What is refused | `permission-refused` | as for `permissions`, with the harm from the table above |
| Too much for the boundary | `permissions-too-large` | as for `permissions` |
| Too much for one consumer | `permissions-too-large` | IAM takes 10,240 characters in all of a role's own policies, and there each action has a statement, about 200 characters. For a function, all of its connections count together, rdk's own too. For a module, each `policy_json` alone, as each may be for another role. An output counts as 120. Hint: a wildcard in the action |

An output that a policy names has a precondition in the root module: if it is null or empty, the plan, or the apply
when it is known only then, names the output and the module. AWS would only refuse `"Resource": null`.

In the plan job, AWS's free `ValidatePolicy` gets the boundary too, and finds a mistyped action or key.

**What no check finds:** a service that does not judge by tags; an output that holds something else than its
description says; a role that someone outside the account may use; anything about how the module's own resources
work together. The README lists them under "What rdk cannot see or limit".

### One general rule for what rdk cannot limit

**Designed, not built. This replaces E to H** and everything else that was planned for custom Terraform. Custom Terraform
is the escape hatch: rdk makes it possible and honest, and does not support each service. What a service needs, its own
kind will do later.

**The rule.** Without `without_tags`, rdk adds the project's tags to a statement, as today. With it and a written reason,
an author may ask for **any action on any resource**, wildcards included. rdk no longer refuses by service or action, but
for the table below. The administrator reads the statement, the reason and one plain warning, and decides. So a VPC,
containers, a layer or a shared bucket need no words in rdk.

**The warning**, in place of all the special ones, on a statement that nothing limits:

> NOT LIMITED TO THIS PROJECT. Any later merge can use this on everything that the line fits. If it can run or change
> code, or gives credentials, that code can act as another role, which nothing here limits. If it can set tags, it can put
> this project's tags on what is not its own, and then lines that say "this project's tags" reach that too.

A statement that is held by tags alone, and that rdk has not tried, keeps "may reach past this project" and gets the
sentence on code. In `access`, the group's heading says both sentences that begin with "If", once for all its entries. (A
new stage is not held by its API's tags. `access` refuses that today; then it has only the words on what is not tried.)

**What stays refused, even with a reason.** These are the direct ways for a merge to get what no administrator approved:

| Refused in `permissions` and `access` | Why |
|---|---|
| A service that is not written out (`*:*`), `NotAction`, `NotResource` | It would include the services below |
| `iam`, but for `iam:CreateServiceLinkedRole` and instance profiles; `access` may also read | A role without the boundary, a change to the boundary or the deploy roles, or passing a role from outside the environment's path |
| `cloudformation`; `access` may read | It makes and changes stacks, rdk's own included. The deploy role is denied every stack in any case |
| `sso`, `sso-directory`, `identitystore` | IAM by another way: they make roles without the boundary, and give them to people |
| `sts`, in `permissions` only | The deployment would become another role. Nothing approved here would hold it. (`access` allows it, as built: a function can become a role that trusts it, and the approver gets the warning) |

These need no new code, as AWS denies them to the deploy role already, whatever is approved: changing the state bucket's
settings or another project's state, the two deploy roles, the boundary, `Permissions` and any stack; setting or removing
a boundary; the OIDC provider; a wrong or removed project tag; `sqs:ReceiveMessage`. The boundary denies the state bucket
to every other role.

The denials for a stage and for an event source mapping stay too. Both are built and measured, and need no long list. Any
statement with a reason that can make a stage opens stages. A mapping to a function without the environment's names stays
denied even with a reason.

**What is not closed, and only said.** A list of actions that run code or give credentials cannot be complete, and an
approval that depends on one promises too much. So `ssm:SendCommand`, `ecs:RunTask`, `lambda:UpdateFunctionCode` on
someone's function, or a policy on someone's key, may be approved. If the account has a role with more rights that they
can reach, a merge can use it, for rdk's own stacks too. With `s3` and a reason, it can also change the settings of a
state bucket of rdk's in another region.

**`iam:PassRole` needs no statement at all.** The least code is to delete the condition `iam:PassedToService:
lambda.amazonaws.com` from `PassOwnRoles` in `roles.yaml`. The deploy role could then pass the environment's own roles,
by path and name, to any service. Every role that a deployment can make there has the boundary, and the module already
chooses who may use it, another AWS account included. So naming the service protects little, and using the service still
needs its own statement. A form for authors, as built on `role-passing`, does the same with a rule, a placeholder and a
group in the approval: **that branch is not merged.** The cost: this one change is in every project's roles template,
with no line of its own to approve. Logs and S3, which the deploy role has already, could then be given such a role
without a statement, within the boundary. A *function* still
cannot pass a role.

**What goes**, by estimate 500 lines of Go before tests. `role-passing` (about 100 more), and what F to H would have
added, never arrive:

| Goes | Stays |
|---|---|
| In `refuse.go`: `startsCode`, `givesCredentials`, `changesCode`, `opensData`, `uncounted` with `Creations`, `widens`, the tag words, all of `reaches`, and most services | The rows above |
| `requesttags.go`, the table of 2026-12-25 | |
| The denial `NoCode`, which was made from those lists | `KeepPermissions`, `OwnFunctionsOnly`, the denials of stages |
| In `stages.go`: the exact form that opens a stage, and its checks | The denial, and one question: does a statement with a reason fit it? |
| `Words()` and `Widens()` with their lists, and the "TAKE CARE" lines | "Tried", which for SSM must then mean parameters only |
| In `lib.sh`: the advice for layers, `iam:PassRole`, a mapping's tags and Lambda functions | The general advice; the two for a denied stage and a denied mapping |
| The tests of all these | |

**Messages.** `permission-stages` and `permission-cannot-create` go. `permission-refused` has the reasons above only, and
no longer says that a wildcard, `s3`, `lambda`, ECS, or a change of tags cannot have a reason. "TAKE CARE" and `NoCode`
leave the approval, and the warning comes. `errors.md`, the two READMEs and DD-23 get shorter with them.

**Who needs a bootstrap.** Every project with `permissions`, **once**. `NoCode` leaves its policy, so a line such as
`ssm:*` allows more than was approved, and must be approved again: `idForm` goes up for `permissions`, and an apply stops
until then. The run shows each statement as new and the old one as gone. `access` keeps its ids, as what it allows does not
change, and a raised id there would stop the script. The same run brings the new `PassOwnRoles`, so whoever has another
service's statement has that too. A project without `permissions` needs no bootstrap: its template differs by that one
condition, and nothing changes in AWS until someone next runs the script. The queue, schedule, HTTP API and topic examples
keep their definitions. It is best done before the first release, while there are hardly any projects.

**Live test, small:** a schedule of EventBridge Scheduler whose role the module makes; that a role outside the path is
refused; one statement with a reason and a wildcard; a stage, closed and then opened; the bootstrap of a project that has
`permissions` from before.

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
  hashes for it. Supporting any provider means rdk accepting hashes from the user, because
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
| Add a raw definition with no `permissions` and no `access` | Its resources. No bootstrap |
| Add the first `permissions` statement | One bootstrap for each account. The roles stack is updated in place: a new policy. Existing functions, roles and buckets are not touched |
| Declare something new in `access` (pull request 3) | One bootstrap for each account, the same one as for the module's `permissions`. The boundary gets a new version, in place |
| Upgrade to pull request 3, and use neither | Nothing in AWS, and no bootstrap. The copied Lambda module and three scripts have new text |
| Connect an existing Lambda to it | Its role policy and environment variables change in place |
| Change a permission | The managed policy or the boundary gets a new version, in place |
| Remove a raw definition | Its resources are destroyed, with the data in them. Nothing else changes |
| Rename one | Its resources are destroyed and made again, empty |

Changing the policy's document does not replace it. Changing its description
would, so the description is fixed text.

An earlier draft needed a bootstrap for any raw definition. That is dropped: a project without `permissions` and
`access` sees no change.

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
  - Effect: Allow
    Action: "events:*"
    Resource: "arn:aws:events:*:*:rule/${prefix}-*"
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
  - Effect: Allow
    Action: "events:*"
    Resource: "arn:aws:events:*:*:rule/${prefix}-*"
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
  - Effect: Allow
    Action: "apigateway:*"
    Resource: ["arn:aws:apigateway:*::/apis", "arn:aws:apigateway:*::/apis/*"]
```

**After, with stages closed.** This is the default. AWS makes the integration, the route and
the stage with the API (*quick create*):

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
      permission_first: false
permissions:
  - Effect: Allow
    Action: "apigateway:*"
    Resource: ["arn:aws:apigateway:*::/apis", "arn:aws:apigateway:*::/apis/*"]
```

```hcl
resource "aws_apigatewayv2_api" "this" {
  name          = var.rdk.name
  protocol_type = "HTTP"
  target        = var.site.function_arn
}

output "url" { value = aws_apigatewayv2_api.this.api_endpoint }
output "execution_arn" { value = aws_apigatewayv2_api.this.execution_arn }
```

`permission_first: false` is needed because the API is made from the function's ARN. This form
was tried in the Sandbox: created, updated, planned again with no changes, and destroyed. No
test called its address. The module has one route and one stage, with no throttling, logs or
settings of its own.

**After, with stages opened** by the second statement. The module makes each part itself:

```yaml
connections:
  site:
    - profile: invoke
      service: apigateway.amazonaws.com
      source: execution_arn/*/*
permissions:
  - Effect: Allow
    Action: "apigateway:*"
    Resource: ["arn:aws:apigateway:*::/apis", "arn:aws:apigateway:*::/apis/*"]
  - Effect: Allow
    Action: "apigateway:POST"
    Resource: "arn:aws:apigateway:*::/apis/*/stages"
    without_tags: The API needs its own throttling, so the module makes the stage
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

  default_route_settings {
    throttling_burst_limit = 20
    throttling_rate_limit  = 10
  }
}

output "url" { value = aws_apigatewayv2_api.this.api_endpoint }
output "execution_arn" { value = aws_apigatewayv2_api.this.execution_arn }
```

**Is it better?** The closed form is much shorter than the draft; the open one is about the same.
`execution_arn/*/*` is the worst part: it means "any stage, any method", and the author has to
know that. It was the same in Terraform. That the public can call this API is still only in the
description.

**Extra permissions:** the three statements in section 3. The boundary does not change.

**This is the awkward one.** AWS chooses an API's id, so names cannot limit it and
only tags can. Routes, integrations, authorizers and deployments cannot have tags, but
do count their API's (measured; AWS documents it only for REST APIs). So they need no
`without_tags` statement.

**Stages are the hole.** A stage can have tags, and those in the request to create one
override the API's. So without a denial the deploy role can create a stage, with the project's
tags, on **any** HTTP API in the account. A stage that deploys automatically can publish an API
that its owner had not deployed yet. That is why stages are closed until a module asks, with a
reason.

Also:

- **A function URL** needs no `permissions` at all. It belongs to the
  function, whose names and tags already limit it. It has no custom domain or
  routes, but is enough for a first real use. It is not a connection: the module
  calls nothing, but changes who may call the function. So it takes the ARN by reference
  and makes its own permission, which rdk cannot describe. If it is used much, it
  should be a field of the `lambda` kind.
- **Access logs** on an API need log-delivery permissions on `*`. The example leaves
  them out.

## Example C: a queue that feeds a Lambda

The same three mechanisms as for anything else.

```yaml
kind: terraform
name: jobs
description: Queue of jobs for the worker, with a queue for failures
inputs:
  worker_arn: { ref: worker.function_arn }
outputs:
  queue_arn: { description: ARN of the queue }
access:
  take:
    description: Take jobs from the queue
    statements:
      - Effect: Allow
        Action: [sqs:ReceiveMessage, sqs:DeleteMessage, sqs:GetQueueAttributes]
        Resource: "${outputs.queue_arn}"
permissions:
  - Effect: Allow
    Action: "sqs:*"
    Resource: "arn:aws:sqs:*:*:${prefix}-*"
  - Effect: Allow
    Action: ["lambda:*EventSourceMapping", "lambda:TagResource", "lambda:UntagResource"]
    Resource: "*"
---
kind: lambda
name: worker
description: Does the jobs
input: { aws: SQSEvent }
timeout_seconds: 30
connections:
  jobs:
    - profile: take
```

(Two files; one here to save space.) The module, but for its variables and output:

```hcl
resource "aws_sqs_queue" "failed" {
  name = "${var.rdk.name}-failed"
}

resource "aws_sqs_queue" "this" {
  name                       = var.rdk.name
  visibility_timeout_seconds = 180 # 6 times the worker's timeout
  redrive_policy = jsonencode({
    deadLetterTargetArn = aws_sqs_queue.failed.arn
    maxReceiveCount     = 5
  })
}

resource "aws_lambda_event_source_mapping" "this" {
  event_source_arn = aws_sqs_queue.this.arn
  function_name    = var.worker_arn
}
```

**Extra permissions**, all approved in one run of `bootstrap.sh`:

| Where | What |
|---|---|
| Deploy role, declared | `sqs:*` on the project's names, and event source mappings, both with both tags. rdk adds that a mapping is only to this environment's functions |
| Boundary | the three actions of `take`, on anything with both tags |
| The role of `worker` | the three actions, on this queue |

What a queue wants from its author (the timeout, the queue for failures, reporting which messages failed) is
ordinary knowledge of SQS. rdk does not check it. What was learned is in the backlog, for the README's example and
for a kind of its own, if one comes.

## Three more, to test that it is general

Written after the design, and run offline with example C: Terraform's `validate`, and a plan and an apply with a
mock of the provider, in one project. Nothing in rdk is for any of them.

**A table's stream that feeds a function.** The same shape: `ref: audit.function_arn`, a mapping in the module, and
a profile. By AWS's documentation, a stream does not have its table's tags, and counts its own only if the account
has turned that on. So its statement is held by name:

```yaml
access:
  follow:
    description: See each change of an order
    statements:
      - Effect: Allow
        Action: [dynamodb:DescribeStream, dynamodb:GetRecords, dynamodb:GetShardIterator]
        Resource: "arn:aws:dynamodb:${region}:${account}:table/${prefix}-orders/stream/*"
        without_tags: A stream does not have its table's tags
      - Effect: Allow
        Action: dynamodb:ListStreams
        Resource: "*"
        without_tags: It has no resource to name in IAM
```

**A topic, a parameter and a model, for one function.** Nothing feeds anything. The parameter is encrypted with a
key of the module's own, whose policy names the function's role: `ref: site.role_arn`. That is the case that would
be a cycle with the function's ARN, and is none with the role's.

```yaml
access:
  use:
    description: Announce news, with a greeting and a summary
    statements:
      - Effect: Allow
        Action: sns:Publish
        Resource: "${outputs.topic_arn}"
        Condition: { Bool: { "aws:SecureTransport": true } }
      - Effect: Allow
        Action: ssm:GetParameter
        Resource: "${outputs.parameter_arn}"
      - Effect: Allow
        Action: bedrock:InvokeModel
        Resource: "arn:aws:bedrock:${region}::foundation-model/example"
        without_tags: Models are AWS's, and have no tags
    values: [topic_arn, parameter_name]
```

**A state machine that a function starts.** `states:StartExecution` on `"${outputs.machine_arn}"` is an ordinary
statement. **But the module cannot make the state machine yet**: it needs a role that is passed to Step Functions, and
the merged part refuses that. *One general rule for what rdk cannot limit* opens it.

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
| `worker` → `jobs` | take | not said | the role of `worker` | `queue_arn` | rdk | worker uses jobs: "Take jobs from the queue" |

Missing, and whether it can wait:

| Missing | Can it be added later? |
|---|---|
| Why a connection exists, in the author's words | Yes: an optional `description` on the entry. **Reserve the name now**: no offer may have a setting called `description` |
| Which way data goes for an `access` profile, and whether it starts the function | Yes: an optional field on the profile. Until then such an edge is drawn from consumer to target, with no claim about data. For `invoke` and buckets, rdk knows |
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
| A `permissions` statement | mapping | yes. IAM's keys begin with a capital letter, so a lower-case name such as `description` can never clash with one |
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

- **On the plan's JSON.** It shows the policies inside a raw module too. But **a policy that names
  a new resource is not in it**: the ARN is unknown until apply, so the whole policy is. (A bucket
  of rdk's is the exception, as rdk writes its ARN out.) A test on the plan alone would pass a
  first deployment without looking, or could only report "not known yet". AWS's own validator for
  Terraform has the same limit.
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
- The model of IAM in rdk's suite, with the additions: another project's queue, rule or API is
  refused, and each denial still holds. (Done by hand for this design: 21 cases each with stages
  closed and open, for the first form's statements, which say the same; and 12 for conditions, the
  topic example and the API. All as expected.) Each new statement is
  also removed in turn, and a case must then fail, as for today's.
- Each refusal in *What the user writes* and *What is always refused*, with its own error, file and
  field: letter case, wildcards in each place, every service listed, `/tags/*`, a stage's path in a
  wider statement, a condition on the opening.
- **A condition never loosens.** For many made-up conditions, each call that the statement with
  the condition allows, the one without it allows too. `rdk:` keys are tried under every operator,
  in odd letter case, and as a service's own tag key.
- Every operator with each beginning and ending; every row of *Values and YAML*; the quoting traps.
- Placeholders beside IAM's variables, with the template put through CloudFormation's rules for
  `!Sub`, for `aws-cn` and two environments.
- Whether two patterns can match the same thing, against a slow and simple version of the same.
- **Nothing changes without `permissions`:** the template's hash is pinned to today's, and golden
  files cover a project with raw definitions and none.
- Two modules with the same statement in another order give one statement; the ids do not change
  with a reason, a rename or the order of the files.
- Reasons with quotes, backticks, `$(...)`, `#` and escape codes, in all three files, with the
  script run and the template parsed.
- `bootstrap.sh` against an imitation of the CLI: new, unchanged and removed statements, the answer
  no, no terminal, and each flag.
- `cfn-lint` on the template with one statement, thirteen, and the most that fit.
- `init`, `validate` and a mock apply of the three examples with rdk's real
  provider lock.
- Policy sizes at the longest names.
- The pipeline's scripts against a stack that lacks a statement, has too many, has no `Permissions`
  output, or has a malformed one; and the wait after a recent bootstrap.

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

#### For pull request 2

With the roles that rdk writes, not by hand. **The decoys belong to another project**: a queue, a
rule, an HTTP API with a stage, and a REST API, each of a project whose names and tags are its
own; the same with a name that overlaps (`<project>-<environment>-x`); the same of this project
in another environment; and one of each with no tags.

1. **`ValidatePolicy`** as the plan role and as an administrator: is it allowed, what does it say
   to rdk's own statements, and does it find a mistyped action, key, operator and value? Then the
   **policy simulator**, on the deployed apply role: for every statement, each of the cases above
   with the tags supplied, each condition met, not met and with its key missing, and the direct
   ways out: `iam:CreatePolicyVersion` on the new policy, `iam:PassRole`,
   `cloudformation:UpdateStack`, writing another project's state.
2. **The same calls for real**, as the apply role, against the decoys. The simulator does not
   know which services send a tag. The inventory of decoys must be the same afterwards.
3. **Use**: a schedule runs a function; an API in each form answers a real request, which has
   not been tried; an object put in a bucket reaches a queue; an alarm is made with the two statements
   of *An alarm*, and Terraform's next plan has no changes.
   And conditions: a queue in the wrong region is refused; a subscription to a topic of the
   decoy project works, and one with another protocol is refused.
   **Tags in the request**, for each tried service: put this project's tags on a decoy's queue, rule and
   API, tagged and untagged. `events:PutRule` on an untagged rule outside the prefix.
   `cloudwatch:PutMetricAlarm` on an untagged alarm. Creating with tags in SSM (a window, an
   association) and ECS (a service on another cluster): do the request's tags count, and for what?
   Is each refused by rdk's denial with `ssm:*` and `ecs:*`?
4. **Stages**: refused when closed, made when opened, refused again after closing. A stage of a
   REST API, tagged, on the decoy: does the hole exist there?
5. Create, plan with no changes **as the plan role**, update, destroy, three times each.
6. **The stack**: seven bootstraps in a row that change the policy (IAM keeps five versions);
   a change to the role itself while the policy is attached; the policy's generated name fits
   `KeepPermissions`; deleting the stack too early leaves the role with its permissions.
   Does CloudFormation accept `${!*}`, `${!?}` and `${!$}` in `!Sub`, and give IAM `${*}` and the others?
   Is six minutes from the start of the stack's update long enough for IAM?
7. **Upgrade**: a project from pull request 1, with a raw definition and no `permissions`: no
   warning, and no change. Then its first statement: one policy more, and nothing replaced.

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
  from its consumer for a while, and may end in the queue for failures. Both are now refused it
  (DD-24).
- The IAM policy simulator agreed with AWS in every case where both were tried; see *Tests
  of IAM*.

### What the live test of pull request 2 found

On 2026-12-25, in the Sandbox, with statements as rdk generates them, by hand with the pipeline's scripts and
through the real workflow. **No hole was found in the generated statements.**

- **The four examples together**, a queue, a schedule, an HTTP API and a topic's subscription, were deployed, and the API
  answered real requests with 200.
- **The two statements for an alarm** work through Terraform (*An alarm*).
- **An upgrade from `main`** changed nothing in AWS.
- **The cases of the real workflow** worked. Its applies waited 310 and 230 seconds for IAM.
- **A mistyped condition key** was found in the plan job.
- **Removing a permission** had messages that led the wrong way, which are changed since (*Knowing whether the
  deployed roles are enough*).
- **Not tried**: a message through the subscribed topic, the drift check of a release build, and a production
  environment with reviewers.

- **CloudFormation accepts `${!*}`, `${!?}` and `${!$}`** in `!Sub`. `KeepPermissions` matches the policy of a stack
  with a name of 90 characters.
- **IAM used a changed policy within 41 seconds** in most cases, and 105 at the slowest (*After a
  bootstrap, IAM needs a few minutes*).
- **`ValidatePolicy`** works for the plan role (*AWS checks the rest*).
- The ARN form `arn:aws:apigateway:*::/apis` works, and so do conditions that the user writes: allowed when met, refused
  when not.
- **Which services count tags at creation**: SSM, ECS, Cognito user pools and delivery sources do. Alarms
  and report groups do not (*An alarm*).
  The policy tried for those two asked for the tags in the request.
- **Which updates change tags**: see *Tags in an update*.
- **A name after `*:*` is no limit** for alarms (*What limits a statement*, below its table).
- **Stages of REST APIs** can be added to an API with no tags, and not to another project's.
- **The denial of code that starts** is needed for ECS, and refused each action that was tried (*What is
  always refused*): 14 of the 23 in that policy's `NoCode`.
- **Seven changes of the policy in a row** worked. (IAM keeps five versions.)
- **Closing the stages again strands nothing.**
- `ecs:CreateCluster` on `"*"`, given the name of an untagged cluster that exists, returns it and changes nothing.
- **`events:PutRule` changes an untagged rule whose name fits**: its schedule went from `rate(2 days)` to
  `rate(9 days)`, and it stayed untagged. Untagged rules with other names were refused.
- **The plan role's plan** over 20 resources had no changes.

Later rounds, on the same day:

- **A bucket that tells a queue about uploads**: the module `uploads` wrote the queue's policy and the bucket's
  notification itself, and an upload arrived in the queue.
- **An API with its own stage**, opened by a statement, answered requests with 200. The stage had the throttling that the
  module gave it. (That it limits requests was not tried.)
- **Two branches in turn**: each was bootstrapped, and the second took the first's permission away. The first one's
  apply stopped before Terraform ran. With the main branch merged into the second and the roles deployed from it, both
  were there, and its apply worked.
- **Adding and removing at once**: the apply was refused `sqs:deletequeue`. The steps of the bootstrap README then
  worked: the old statement put back beside the new one, bootstrap, merge, and later its removal.
- **A removal bootstrapped too early**, with nothing added since: the older commit's roles, and the
  deployment run again, destroyed what was left.
- **The advice in the annotations did not appear** in those two, as Terraform gave no address (*Knowing whether the
  deployed roles are enough*). The new form did, in the tests below.

With commit `78921c0`, in the real workflow:

- **Two modules removed at once, after bootstrapping too early**: a queue and an alarm. One annotation named both.
  Following it worked: the apply waited 305 seconds for IAM and destroyed 3 resources, and the next plan had no
  changes.

With commit `f8d46eb`, in the real workflow:

- **The only raw module removed, after bootstrapping too early.** The current README then has no steps for it. The
  `git show` command in the annotation found them, from a fresh clone, also in its subdirectories, in bash and in
  dash. The recovery worked, after a wait of 306 seconds.
- **The statements in the annotations**, pasted unchanged, worked after a bootstrap: the one for an SNS topic, beside a
  second statement for reading, tagging, changing and deleting it, and the one that opens an API's stages.
  `iam:PassRole` gets no example.
- **Two branches in turn**: the apply that stopped names that case, and the steps in the README work.
- **Ordinary deployments** show none of this advice.

**Still not tried in AWS**: a message through the subscribed topic, the drift check of a release build, a production
environment with reviewers, and the README's second way to recover, for when a permission was added since, as it is
written now (its steps in an earlier wording worked, as above). Two changes in `f8d46eb` have only tests: a line of a
provisioner's output that begins with "Error: ", and the form that an account's name must have.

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

- A pull request that adds a permission: the plan warns that the roles lack it.
- A merge without bootstrapping: the apply stops before Terraform.
- Bootstrap, re-run at once: the job waits, then deploys, and the function runs.
- A missing action, and a refused stage: the annotation names the definition and the way out.
- Two pull requests, each with a permission, bootstrapped one after the other: the script warns.
- Removal in the documented order, and in the wrong one, with the recovery.
- A reason edited, and a definition renamed: a warning, and the deployment goes on.

### Pull requests

1. **The kind, and connections to functions and buckets.** References, inputs, outputs, the
   skeleton, the call, `invoke`, and what the graph records. Usable at once for what the
   deploy role can already do: a bucket's notifications, a CloudWatch Logs subscription
   filter, and a function URL. Live tests: an object put in a bucket runs a function
   (question 6); a subscription filter; a function URL.
2. **Deploy permissions.** Everything in section 3 that is not marked for pull request 3. Usable
   afterwards: schedules and HTTP APIs that call functions, and queues that buckets and rules send
   to. In the code: a new package with no I/O that turns what is declared into statements, ids and
   sizes, with IAM's operators, the `aws:` keys and the pattern matching; the field in the
   `terraform` kind; the template, script and README in `internal/bootstrap`; the check in
   `internal/pipeline`; and the graph's list.
3. **Access.** `access`, for functions and for a module's own roles, and the boundary; two outputs of a Lambda;
   `lambda` in `permissions`. It is now several small pull requests: *Building pull request 3*. Elsewhere "pull
   request 3" means any of them.

### Building pull request 3

As small pull requests, in this order. Each is useful by itself, has its own tests and live test, and changes
nothing in AWS for a project that does not use it.

| | Pull request | Useful alone because | Measure first |
|---|---|---|---|
| A | **The repairs** from the last live test (below) | Better advice when AWS refuses something | nothing |
| B | **Safer bootstrap and plans**: `bootstrap.sh` checks every stack and asks every question before it changes any; the plan's warning of what is lost | Both serve `permissions` and modules as they are now | nothing |
| C | **`access`**: the field, the boundary, the approval, the stop, several profiles, `role_arn` and `role_name` | Functions and modules can use what a module makes, and anything else in AWS | 1, 2, 3 |
| D | **`lambda` in `permissions`**, with the denial | Queues and streams can feed functions. Needs C, for the right to read | 4 |
| E | **One general rule** in place of what was E to H: with a reason, any permission that rdk cannot limit | Whatever AWS has, with less code than today. Its page is *One general rule for what rdk cannot limit* | nothing |

**A, the repairs:**

- **A refusal without "api error"** gets the advice when it is only in an error's later lines. API Gateway,
  EventBridge and SNS answer `operation error EventBridge: PutTargets, https response error StatusCode: 400, …,
  AccessDeniedException: User: … is not authorized to perform: …`. `refusal_words` in `lib.sh` requires `api
  error`, so nothing is found. It becomes optional **only after "operation error …"**. Without either, a word
  such as `AccessDeniedException` in a command or an output would begin a match. (The changed expression was
  tried on the three forms: both of AWS's match in full, and a command that holds the word does not.)
- **Four wordings** from the backlog: the advice for `iam:PassRole` says that rdk cannot let a definition pass a
  role to another service yet; a `without_tags` reason in angle brackets is refused; the `git show` advice says
  that it needs the full history; and the notice of a permission that the branch does not ask for gives the steps
  itself when the README has no section for them. If the last is more than a few lines, it stays in the backlog.

**C, in steps:** `internal/perm` (the rules as a value that the caller chooses, so that both fields share one
parser; `${outputs…}`; an entry for each action; the words for wildcards); an offer that depends on the definition,
and several entries for a raw target; the Lambda's `access_policies` and two outputs; the field and `policy_json` in
`rawterraform`; the boundary, the group in the list and the stop in `internal/bootstrap`; `errors.md`, DD-6, DD-22,
DD-23. The planned choice `poll` and the planned setting `access` of the Lambda's offer go. All tests of
`permissions` must pass unchanged.

#### To measure in AWS

1 to 3 are done, and each answer is yes. The results are in *What the boundary must allow*, *In the wrong order* and
*Taking access away*.

| # | For | Question | If the answer is no |
|---|---|---|---|
| 1 | C | With `Resource: "*"` and both tags in the boundary, and a role's own policy that allows all: is a role refused on another project's, another environment's and an untagged resource? With two services that have tags | Entries by output need a name by hand too |
| 2 | C | How long until a running function gets what was added to its boundary? | The wait of six minutes changes |
| 3 | C | Can the administrator's script read the inline and attached policies of the roles in the path? How long for fifty? | The stop needs another way to know |
| 4 | D | With the statement and the denial above: a mapping to our function is made, changed (its batch size, and to another function of ours), tagged and deleted; one to another project's function is refused at creation **and by an update that moves it there** | **Done: yes**, by hand, for SQS and the deploy role. The boundary is in the live test |
| 4b | D | **Layers.** With `lambda:*` on `*` and the project's tags: can `PublishLayerVersion` ever pass, for a new layer and for a new version of one that has our tags? | Layers need the names and `without_tags`, which `lambda` may not have today, or stay closed |
| 4c | D | **Taking over.** With the same statement: is `lambda:TagResource` refused on an untagged layer, function, mapping and code signing configuration, and on another project's, with our tags in the request? | It is a takeover: tagging needs a denial, or leaves the statement |

#### The live tests

With the roles that rdk writes, by hand and then through the workflow, with decoys as for pull request 2.

- **A:** a refusal by EventBridge that is only in the details gives the advice.
- **B:** a "no" at the second of two stacks changes neither; a table that is replaced is named, and a policy that is
  replaced is not.
- **C:** a function with a topic, a parameter and a model, used for real, planned again with no changes as the plan
  role, updated and destroyed, three times; each action on the decoys, refused; a module with a function of its own,
  which reads the module's table with a profile that nothing connects to; the user pool that holds its function's
  ARN; two profiles of one module; a condition that is met and one that is not; `lambda:SourceFunctionArn`; every row of *In the wrong order*
  and of *Taking access away*; what needs no bootstrap; and an upgrade, with and without `permissions`, with no
  change in AWS.
- **D:** with the roles that rdk writes, through the workflow: example C and the stream, three times, with a clean plan;
  a changed batch size; a move between our own functions, then to a decoy's, whose role may read any queue, for the
  refusal and its advice; `lambda:*` in place of the three actions. **The denial in the boundary**: a function that makes
  a mapping when it runs, by `access`, and changes it, to ours and to the decoy's. AWS's free check of both policies.
  With the roles as they are then: 4b and 4c, on decoys.
  An upgrade of a project that has no `lambda` in `permissions`, with no change in AWS.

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

### What the review changed

An independent review of section 3, on 2026-12-25, before it was built. Each claim was checked against
AWS's published list of actions. Nothing that the user was shown as working was lost: the queue, the
schedule, the HTTP API in both forms, the topic and log delivery are as they were.

1. Starting code is refused with the tags too, and a wildcard gets a denial.
2. `events` needs the prefix. Tags alone count as a limit only where they were tried.
3. `{{` is refused, and an action has a strict form.
4. Approval and the pipeline compare whole statements, not eight digits.
5. One rule for every text that is shown.
6. Changing tags with `without_tags` is refused.
7. `access` with `without_tags` needs its own ARN for the boundary.

#### The same points, for `access`

| Point | Answer in pull request 3 |
|---|---|
| 1. Starting code | Shown, not refused: a function may well start something. The approval says that the thing has a role of its own |
| 2. `events`, and what was not tried | Allowed, and shown as not tried |
| 3. `{{`, and the form of an action | The same parser and rules |
| 4. Whole statements | The same ids, 64 digits, compared in the same places |
| 5. One rule for shown text | It now covers a profile's `description` too |
| 6. Changing tags | Refused with `without_tags`, by the same rule |
| 7. `without_tags` needs its own ARN | It takes only an ARN by hand, which stands in both policies. No key `boundary` |

Pull request 3 had two more designs before this one. The first had rdk make event source mappings. An independent
review of it, on 2026-12-25, led to a second with six SQS actions. The user pointed out that both were made for the
test case and not for a way out. What stays from the review: "any role" in the approval, that it lasts, ids in the
roles' statements with the stop in `bootstrap.sh`, every stack checked first, and the loss of data.

## Changes to earlier decisions

- **DD-5:** settles its open points on inputs and outputs, and on providers. A raw
  definition takes part in connections as a consumer and as a target.
- **DD-6:** an offer can come from a definition, not only from a kind. The Lambda gets an offer.  "Consumer" now
  means the definition that holds the permission, so a trigger is declared by its source. DD-6 and the connections
  spec had expected the function to declare a bucket's notification (decision 6).
- **DD-12 and philosophy rule 9:** definitions hold no `${...}`, with one exception, the IAM
  statements in `permissions` and `access` (*Placeholders*). Rule 9's text now has it.
- **DD-12:** built for raw inputs first, as a mapping with `value` or `ref`. Cycles are left
  to Terraform. Its rule for choosing between a reference and a connection stands, and
  its hint about a missing connection becomes decision 7.
- **DD-21, DD-22:** the roles template is no longer the same for every repository.
- **DD-11:** its step 6, docs and diagrams, is unchanged. The edges above are its input.
- **Backlog:** the narrowing item is no longer tied to this work (decision 1).

## Still to decide

Two points of *One general rule for what rdk cannot limit*:

1. **May an administrator approve what can run code as another role?** Recommended: yes, with the warning. The other way
   keeps lists of such actions, which AWS outgrows, and refuses ECS, builds and commands for ever.
2. **May every project's deploy role pass the environment's own roles to any AWS service, and not only to Lambda?**
   Recommended: yes. It changes the template of projects without `permissions` too, though nothing in AWS until their
   next bootstrap. The other way is the statement on `role-passing`: each service is approved by name, for more code.

Settled since the first draft:

- Both deploy roles are refused `sqs:ReceiveMessage`, in a pull request of its own (DD-24).
- A module may make a stage of an HTTP API only with an explicit entry and a reason. That follows
  decision 3.
- The user approved the `${...}` in `permissions` and `access`, an exception to philosophy rule 9.

## Decisions

All are the user's, made on 2026-12-25. The first seven took the recommendation of the draft. The
eighth changed it.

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
6. **A trigger is declared by its source**: the schedule, API or queue names the function. (For what a function
   reads itself, such as a queue, decision 9 changes this.) It is one rule for every
   trigger, and the module needs the function's ARN anyway. A function's own file does not say what calls it; the
   README does. Built-in triggers (a bucket's notifications) follow the same rule, so it is hard to change later.
   The alternative was the function naming its triggers. rdk would then pass the function's ARN backwards to a
   module that does not know its name, and each `access` profile would have to say which way the work flows.
7. **A reference with no connection is allowed, and listed as undescribed.** Some uses are
   not connections: a dashboard needs a function's name. Someone can still wire a
   trigger by reference, and rdk will neither create the permission nor test it. A
   warning would repeat on every `rdk apply` for the honest cases too, and refusing
   would rule those cases out.
8. **`permissions` look like IAM policy statements, and take conditions.** `without_tags` is the
   only key that is not IAM's. Anyone who knows IAM can read and write them. The cost is ARNs in
   the definitions, placeholders for the names, and more for rdk to check.
9. **`profile: poll` is dropped.** The function connects to what it reads, as it would to a bucket, and the module
   takes the function's ARN by `ref`. It serves streams, Kafka and what comes later with nothing new to learn. The
   cost: two files name each other, and rdk cannot yet draw that the queue starts the function.
10. **Roles for other AWS services come right after `access` and `lambda` in `permissions`** (E in *Building pull
    request 3*): the environment's own roles only, with the services named. This opens what decision 4 left out.
    (Changed on 2026-12-26 by decision 11; how is still to decide.)
11. **Custom Terraform is the escape hatch, and never the preferred way** (2026-12-26). It does not get what kinds get.
    `access` and `lambda` in `permissions` ship as they are, and one general rule replaces E to H.
