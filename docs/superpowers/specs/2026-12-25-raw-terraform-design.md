# Raw Terraform (`kind: terraform`)

**Status:** agreed (2026-12-25). The user's decisions are at the end, and recorded as DD-23. Pull requests 1 and 2
are built, tested in AWS and merged (*What pull request 1 has*, *What the live test of pull request 2 found*).
**Pull request 3 is designed and not built**: `access` and `poll`, in the parts of sections 2 and 3 that are marked
for it, and *Building pull request 3*. Two questions wait for the user (*Still to decide*). Builds on DD-5 (the
escape hatch), DD-6 (connections), DD-12 (references), DD-21 and DD-22 (the deploy roles and the boundary). Picks up
the backlog item "Narrow the GitHub deploy roles to what each repo uses".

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
connections:
  worker:
    - profile: poll
      source: queue_arn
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

References are designed (DD-12), and were not built before this: no field accepted one. Pull request 1
built them for `inputs` only. Fields of the built-in kinds can follow when one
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

**DD-12 needs one correction.** It says cycle detection must include references. The queue example
needs both directions (the mapping in `jobs` needs the function, and the function's role policy
needs the queue) and it is correct: Terraform orders single outputs and resources, not modules.
rdk cannot see inside the module, so it cannot tell a real cycle from this one. Terraform can, and
reports it at `validate`.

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

A Lambda has two profiles. `invoke` is built; `poll` is pull request 3's:

| | `invoke` | `poll` |
|---|---|---|
| Means | An AWS service calls the function: a rule, an API, a bucket | Lambda reads from the module's queue, and calls the function with what it read |
| Settings | `service`: who calls. `source`: the output with the caller's ARN. `permission_first`: below | `source`: the output with the queue's ARN. `batch_size`, `batch_window_seconds`, `max_concurrency` (*`poll`: a queue that feeds a function*) |
| Permission | On the **function**: this service may call it, for this source | On the **function's role**: it may take messages from this queue |
| rdk creates | An `aws_lambda_permission` | The event source mapping, a statement in the role's policy, and one in the boundary |
| The module creates | The rule, API or notification | The queue, and its queue for failures |
| Work flows | module to function | module to function |
| Permission is held by | the module's service | **the function** |

`poll` is the case where work and permission run in opposite directions. The profile
fixes both, so the author writes neither, and one declaration is enough. The README and
diagram show it once, as "feeds".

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
| `lambda`, by `invoke` | `function_arn`, `function_name` |
| `lambda`, by `poll` | none: `var.report` does not exist. The module gets a number of its own, `var.report_visibility_timeout_seconds` (*The number for the queue*) |
| `s3-bucket` | `bucket_name`, `bucket_arn`, `policy_statements` |
| `terraform` | the outputs in the profile's `values` (one may not be called `policy_statements`), and `policy_statements` if it has statements |

- The module declares the attributes it uses. Terraform drops the rest, so rdk can
  add one later.
- **One input for each target, not one for all.** Terraform makes everything that uses
  an input wait for everything in it. One input for all targets makes cycles that are
  not real.
- `policy_statements` are the same statements that a Lambda's role would get, for a
  module with a role of its own. The skeleton has the few lines that turn them into
  a policy. A module without a role ignores them. From a raw module each statement also has a `sid`. None has a
  `Condition`, since a raw module may not connect to such a profile (*What a raw module offers*).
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

(Pull request 3.) What a function, or another raw module, may do with what the module makes. **The first version is for
standard SQS queues only.**

```yaml
kind: terraform
name: jobs
# ...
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
---
kind: lambda
name: site
# ...
connections:
  jobs:
    - profile: send
```

Each entry of `access` is a profile, named as an input is (lowercase letters, digits, underscores):

| Field | Meaning |
|---|---|
| `description` | Required, one line. What the access is for. The administrator reads it too |
| `statements` | IAM statements: `Effect`, `Action`, `Resource`, and optionally `Condition` and `Sid` |
| `values` | Declared outputs to pass. A Lambda gets `queue_url` as `JOBS_QUEUE_URL`; a module gets `var.jobs.queue_url` |

At least one of `statements` and `values` is needed. With only `values`, a profile says that a use exists
which IAM does not control, such as calling a public address. **A profile that no connection uses changes nothing.**

#### The same as `permissions`, and different

The parser and its checks are `internal/perm`'s, which today are written for one field. They become a set of rules
that the caller chooses, so that a check cannot be right in one and forgotten in the other.

| | `permissions` | `access` |
|---|---|---|
| Goes to | the deploy role | the function's role, and the boundary of every role in the environment |
| `Effect`, `Sid`, the quoting, one visible line | the same | the same |
| `Action` | anything but what is refused | **only what is on a list**, written in full |
| `Resource` | an ARN written by hand, or `*` | `${outputs.<name>}`, alone. Or a list of them |
| `Condition` | in the policy that the administrator approves | **in the function's own policy only** (below) |
| Placeholders in a `Condition` | the six | the six. `${outputs...}` is refused |
| `without_tags` | with a reason | refused. No action on the list needs it |

**The list of actions**, in `internal/perm`, with every name in one place:

| Service | Actions |
|---|---|
| `sqs` | `SendMessage`, `ReceiveMessage`, `DeleteMessage`, `ChangeMessageVisibility`, `GetQueueAttributes`, `GetQueueUrl` |

These use a queue. The rest of SQS's 20 actions manage one or empty it, and are refused by not being there:
`SetQueueAttributes` and `AddPermission` could open the queue to another account, `PurgeQueue` and `DeleteQueue`
lose every message. An earlier draft refused what was known to be bad, and let those four through. **An action joins
the list only when it was tried in AWS**: that the tags in the boundary hold it (question 1 of *To measure in AWS*).
One that fails is left out. Another service is a new row, with the form of its ARN and the same test.

**`Condition` stands in the function's policy alone.** The user wants to be able to write conditions, and IAM asks
the function's policy on every call, so there it does its work. The boundary does not have it, and the approval says
so. Three reasons: the boundary is shared, so another connection without the condition would widen it anyway; a
changed condition needs no new approval; and the boundary's entries stay few and simple. The price is that **a later
merge can change or remove a condition without an administrator**.

**A condition can never be dropped in silence:**

- The Lambda's module takes these statements in a variable of their own, `access_statements`, whose type *requires*
  `conditions` and `sid`. A caller that leaves them out, or an older module without the variable, is an error from
  Terraform. `policy_statements`, for buckets, is not touched.
- A raw module that takes a statement declares its variable's type itself, and Terraform drops what the type does
  not list. So **a raw module cannot connect to a profile that has a `Condition`**: `rdk apply` refuses it. In rdk's
  code this is a capability that the consumer has or has not, so a later kind of consumer is refused until it says
  that it can.
- A test compares each condition in the definitions with the policy that Terraform makes from the generated files.

**The ARN is checked where it is known.** Each output that a `Resource` or a `source` names goes through a small
module of rdk's, called `rdk_queue_<definition>_<output>`, which has no resource: one output with a precondition. It
must be the ARN of an SQS queue in **this partition and this account**, with a name of letters, digits, `-` and `_`.
So an output with `*`, `?` or `$` in it, a null, a URL, another account's queue, a topic, or a FIFO queue stops the
deployment, in the plan or, if it is not known by then, before anything uses it. The function's policy, the mapping
and a raw consumer all get the ARN from there. (Tried offline: `*`, `$`, another account and FIFO are refused, and a
deployment with a bad value can still be destroyed. Null and a topic were tried on an earlier form of the check.)

**The rest:**

- The six placeholders are filled for the function's policy by the root module, from `var.environment`,
  `var.deployment` and the partition.
- IAM's `${aws:...}` is written `$${aws:...}` in the generated Terraform.
- **The size of the environment.** An output's length is not known, and today that gives the warning
  `environment-size-unchecked` on every run. A function that sends to one queue would warn for ever. So the
  warning appears only if 512 bytes for each such value would pass the limit. Lambda refuses a larger environment anyway.

**Not in the first version:** other services; FIFO queues; `without_tags`; and **a queue with a KMS key of the
module's own**. A function that sends to one needs `kms:GenerateDataKey`, and one that reads needs `kms:Decrypt`.
Neither can be given, so the function would be refused when it runs, and rdk cannot see the key. SQS encrypts by
default with a key that needs nothing: keep that. The README and the new module's comments say so.

### `poll`: a queue that feeds a function

(Pull request 3.)

```yaml
kind: terraform
name: jobs
# ...
connections:
  worker:
    - profile: poll
      source: queue_arn
```

| Setting | Default | Meaning |
|---|---|---|
| `source` | required | The module's output with the ARN of the queue. No ending is allowed |
| `batch_size` | 10 | The most messages in one call, 1 to 10,000. Above 10 AWS needs `batch_window_seconds` of 1 or more |
| `batch_window_seconds` | 0 | How long to wait for a fuller batch, 0 to 300 |
| `max_concurrency` | none | The most calls at once for this queue, 2 to 1,000 |

#### rdk makes the event source mapping (a change from the approved draft)

In the draft, the module made the mapping, and `poll` named an `access` profile with the three SQS actions. This
design has rdk make it, for three reasons:

1. **The report of failures cannot be left out.** A function can report which messages of a batch failed. If the
   mapping does not have `ReportBatchItemFailures`, Lambda takes the call for a success and deletes the whole batch,
   the failed messages too. rdk sees one half of that agreement, the function's output type; the module's author
   would have to write the other.
2. **The actions are always right.** They are the same three every time, and an author could leave one out.
3. **There is less to write**, and `poll` has the same shape as `invoke`: rdk makes the link, the module makes the
   thing at its end.

(A first version of this section also said that the queue could not follow the function's timeout if the module made
the mapping. That is wrong. It can, either way, because rdk passes the number separately; see below.)

It goes into a small module of rdk's beside the one for permissions, called `rdk_poll_<consumer>_<target>`:

```hcl
resource "aws_lambda_event_source_mapping" "this" {
  event_source_arn                   = var.queue_arn    # already checked
  function_name                      = var.function_arn
  batch_size                         = var.batch_size
  maximum_batching_window_in_seconds = var.batch_window_seconds
  function_response_types            = ["ReportBatchItemFailures"]
  # scaling_config, if max_concurrency is given
}
```

(Tried with the provider's 6.75.0 and a mock, with and without `max_concurrency`.) The cost: a setting that rdk does
not offer, such as a filter, cannot be used until it does. This is question 1 of *Still to decide*. If the answer is
no, the module writes this resource, `poll` also gives it the function's ARN, and the three reasons above become
advice in the README.

#### The number for the queue is an input of its own

rdk passes `var.worker_visibility_timeout_seconds`: 6 times the function's timeout, plus the batch window, as AWS
advises. It is a number in the generated Terraform and waits for nothing. **It must not be in `var.worker`** beside
the function's ARN: Terraform makes whatever uses an input wait for all of it, and the queue would then wait for the
function, which waits for its policy, which waits for the queue. (Both tried offline: a cycle, and none.)

- Its name is the target's and `_visibility_timeout_seconds`. If an input in the definition, or another connection,
  has that name, `rdk apply` says so.
- **`poll` and `invoke` from one module to one function.** Today a target can have only one entry, so this is
  refused, as any two entries are. With the number apart, there is no cycle in it (tried offline), so it can come
  with several entries per target. Until then the message says: "make the schedule and the queue two modules".

#### Order, and waiting

- **To create:** queue, function's policy, function, mapping. **To destroy:** the reverse. (Tried offline, with
  stand-ins.)
- **The queue is changed before the function**, since the function waits for its policy, which has the queue's ARN. So
  a longer function timeout reaches the queue first, as AWS advises.
- **IAM may not know the new policy yet** when the mapping is made. By its source, the provider (6.75.0) retries
  that refusal for ten minutes (read, not measured). If so, a right that is really missing makes the apply hang for
  ten minutes before it fails, so the check of the bootstrap, which stops before Terraform, matters more here.
- **A change of `source` replaces the mapping.** The batch settings change in place.

#### What the function must be

- **`input: { aws: SQSEvent }`**, or a type of its own. Another AWS type is an error, since the function would get
  something else.
- **`output: { aws: SQSEventResponse }`**, a new choice (`events.SQSEventResponse` in `aws-lambda-go` 1.55.1).
  Anything else is an error. An error from the handler fails the whole batch, as always. A list of message ids fails
  only those. An empty list means that all succeeded.

Requiring the output type, and not only supporting it, leaves one way to do it: the mapping always asks for the
report and the function always gives one. An output of the author's own type is refused because Lambda takes some
reports that it does not recognise for success, by AWS's documentation, and then deletes the messages. (Question 7
of *To measure in AWS* tries them.) This is question 2 of *Still to decide*.

#### What the module must provide

| What | Who makes sure |
|---|---|
| A standard queue, in every environment | The check of the ARN stops the deployment |
| `visibility_timeout_seconds = var.worker_visibility_timeout_seconds` | rdk gives the number. AWS refuses a mapping if the queue's is under the function's timeout. **rdk cannot see a value in between**, or that the input is unused |
| A queue for failures: a `redrive_policy`, with a `maxReceiveCount` of 5 or more | **Only the author.** Without one, a message that always fails comes back until it expires, four days by default. The new module's comments, the README and the example say so |
| SQS's own encryption, which is the default | Only the author (above) |

**Queues only.** A stream (Kinesis, DynamoDB) needs other actions and settings, and a different
answer to failure. A later `service` setting, with SQS as its default, can add them.

**Turning it off in one environment** is not offered: the queue is fed and read everywhere. If it is needed, an
`enabled` setting would be a value per environment, which definitions do not have.

#### Waiting messages are lost when a queue goes

**Terraform deletes a queue with everything in it, and says nothing about it.** That happens to the queue *and* its
queue for failures when the definition is removed or **renamed**, when the queue's name changes, and when a change
makes Terraform replace it. AWS has no copy.

- **The plan warns.** The pipeline already reads the plan's list of changes for the comment on the pull request, and
  warns of a deleted bucket. It gets the same for a queue: "**Warning:** this deletes an SQS queue, and every
  message in it. Another queue made in its place starts empty." It is for any queue in the plan, fed to a function
  or not. No new data is read. (It cannot say how many messages there are.)
- **To replace or rename one without loss**, in the README:
  1. Add a second definition with its own queue, which feeds the same function, and connect the senders to it in
     place of the first. Merge. If the actions are the same, no bootstrap is needed. (The senders' variable changes
     its name with the definition's: `JOBS_QUEUE_URL` becomes `JOBS2_QUEUE_URL`.)
  2. Wait until the old queue is empty: `aws sqs get-queue-attributes` with `ApproximateNumberOfMessages`,
     `…NotVisible` and `…Delayed`, all 0, a few times over some minutes. Look at its queue for failures too, and
     send back what is wanted (a redrive in the console).
  3. Remove the first definition. The plan's warning is then expected.
- **To remove one for good:** first the senders, then steps 2 and 3.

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
- Two new effects: a permission on the target, and a feed, which is an event source mapping and a
  policy statement on the target's role.
- An offered value is named without its target (`bucket_name`). The Lambda adds the
  prefix. Its environment variables do not change.
- The graph records for each edge: its type, a description, which way data goes, who
  holds the permission, the actions, and whether rdk or the module creates it. Kinds
  state these in Go. None is a new field for the user.

**Can wait:** references in the built-in kinds' own fields; a Lambda, or a role in a
module, that calls a Lambda (its boundary does not allow that yet); several entries for
one target; built-in triggers.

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

`rdk apply` stops, whatever the reason or condition given. No field turns these off.

| Refused | Why |
|---|---|
| `Action: "*"`, `*:*`, `sq?:Get`, or a `${...}` in an action | The service must be written out |
| `iam`, `sts`, `rolesanywhere` | Roles, policies, boundaries, the OIDC provider, and becoming another role |
| `cloudformation`, `servicecatalog` | Stacks, rdk's included. Both can act with a role other than the caller's. Cloud Control's actions are in `cloudformation` too |
| `organizations`, `account`, `controltower`, and those that give people access: `sso`, `sso-directory`, `sso-oauth`, `identitystore`, `identitystore-auth`, `identity-sync`, `signin` | The whole account or organisation |
| `s3` | The state is in a bucket, and the role's denials leave reading and writing objects open. The role can already do everything to the project's own buckets |
| `lambda` | Changing another project's function is running code as its role. The role can already do everything to the project's own functions. Event source mappings come with `poll` (pull request 3) |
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
| The pull request is closed without merging | The roles have more than `main` needs. Every run says so, as a notice, until the script is run from `main` |

**Two pull requests at once.** Each branch's script deploys only what that branch asks for. If one
is bootstrapped after the other, it would take the first one's permission away. The script
shows that as a removal and asks. If the answer is yes, the first pull request's apply stops
before Terraform and says why. Merging the first, and updating the second from `main`,
avoids it.

**A removal is the other way round: merge, let the apply destroy, then bootstrap from `main`.** The live test
found three things that went wrong here, and they are changed:

- The plan of such a pull request also warned that the roles were out of date and should be updated. Someone who
  did that at once would take the permission away before the apply that needs it. While the stack has a permission
  that the branch does not ask for, no message says to update the roles now, whatever else differs. The one
  notice says to do it after the merge, from `main`. If the rest of the template is out of date too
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
  can hold a value, or all of a provisioner's command with a secret in it.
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

For what rdk refuses in any definition, such as `iam:PassRole`, it says so instead, from the same lists that
`rdk apply` uses. The statement has this environment's names, if the resource that AWS refused has them, and otherwise a
place for the ARN.

When the plan role is refused something, the annotation says that `permissions` cannot help, as
they are for the apply role only. When rdk denies the action, it says that too.

A refused stage gets its own: "Stages are closed. Use `target` on the API, or open them", with the
statement that opens them. After a bootstrap, a re-run continues from where it stopped.

### Order of changes

| Change | Order |
|---|---|
| Add a permission, or a module with one | Open the pull request, run `bootstrap.sh` from it, merge |
| Remove a permission, or a module with one | Merge, and let the apply destroy the resources. Then run `bootstrap.sh` from `main` |
| Close stages again | The same as a removal: replace the stage with quick create first, then bootstrap |
| Change a statement, such as its condition | Its id is new. Run `bootstrap.sh` from the pull request and merge soon after: until then an apply of `main` stops, before Terraform, as its statement is gone |
| Swap a statement that the old resources still need for another | An addition, then a removal: two changes |
| Use an `access` profile or `poll` for the first time | As an addition: bootstrap from the pull request, then merge |
| Add, change or remove a condition in `access` | Merge. No bootstrap |
| Stop using one, or take an action out of one | As a removal, and **never the bootstrap first**: `bootstrap.sh` stops while a role still has it (*Taking access away*) |
| Replace an action of a profile | An addition, then a removal: two changes |
| Any bootstrap from a branch that is behind `main` | Merge `main` into it first. An older rdk's script on such a branch can take live access away with only a question, or none |
| Rename, replace or remove a queue | A second queue first, let the old one run empty, then remove it (*Waiting messages are lost when a queue goes*) |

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

**For `access` and `poll`** (pull request 3) the graph also has:

| Recorded | For |
|---|---|
| For each connection to a raw module: the profile, its description, the actions, the real resources, the condition, and the values passed | Documentation, and the words on an edge: "site: Add a job" |
| For `poll`: the edge `feeds`, data to the function, the permission held by the function's role, the batch settings and the visibility timeout | Diagrams: one arrow, with the data, not two |
| For each entry of the boundary: its id, its form, and every function that has it, through which profile, with the condition that only the function's policy has | "What any role here may be given, and who has it"; tests of what must be refused |
| Which profiles no one uses | Documentation |

- **Room for description fields:** a profile, a connection entry, an output and a statement are all mappings.
  `description` on an entry stays reserved, and the settings of `poll` do not use it.
- **Which way data goes for a profile** (`send`, `consume`) is still not said. Until an optional field says it, the
  edge makes no claim.
- **IAM tests** can take three cases from each connection: allowed on the real ARN with the role's policy and the
  boundary together; refused for each action that the role has not; refused on a resource with another project's
  tags. `poll`'s actions are in the same list as any other.

### Guarantees that weaken

| Today | With `permissions` |
|---|---|
| Every repository has the same roles, so reading them once is enough | An administrator must read each repository's additions |
| The apply role has only services that rdk studied and tested | It has any service the repository declares. rdk checked the form of the statement, not how that service behaves |
| Everything it changes has the project's tags | Not with `without_tags`, which can reach other projects |
| Every role that a deployment makes can do only what rdk's kinds offer | The boundary also allows the SQS actions that `access` and `poll` use (pull request 3), to any such role, and in later merges too |
| rdk's connections are the full list of who can reach what | Declared connections are listed too, but a module can write a policy that it does not declare |
| Names, log retention and similar policy are applied everywhere | Inside a module they are passed in, not enforced (DD-5) |
| Every environment has the same resources | A module can break this |

These stay: no role without the boundary; no change to the boundary, the deploy
roles, the state bucket or any stack; no removing rdk's tags; nothing granted
without an administrator.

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

It can be passed only to Lambda. So a module cannot, in v1, use a service
that needs a role of its own: EventBridge Scheduler, Step Functions, an API
Gateway authoriser role. Two later fields would open this without changing
anything here: the services a role may be passed to, and what the module's own
roles may do, for the boundary.

**Such a role can also have managed policies attached**, AWS's or the account's: the apply role's `iam:*RolePolicy`
includes `iam:AttachRolePolicy`, held to roles with the boundary, and rdk's own Lambda module uses it. (An earlier
version of this section said that it is refused. That was wrong.) The boundary limits them as it does every other
policy.

**Who may use the role is not limited.** The module writes the role's trust when it creates it, and the template
cannot check that. (Changing it later is not allowed: the apply role has `iam:UpdateRole*`, which does not fit
`iam:UpdateAssumeRolePolicy`.) It may name another AWS account, which could then do whatever the role's policy and
the boundary allow: today, read and write the objects in the project's buckets.

Service-linked roles are not supported in v1: the role cannot create one.

### Event source mappings (pull request 3)

A queue or stream feeds a Lambda through an event source mapping. Creating one has no resource in IAM, but does have
the condition `lambda:FunctionArn`. rdk's own statements can therefore hold it to the project's functions. A
`permissions` statement could say this now, but `lambda` stays refused there, so that rdk always has it right. **It
needs both tags as well**, because names overlap: `acme-dev-*` also fits the functions of a project `acme-dev`. With
them, another project's mapping cannot be changed or deleted. Creating one on such an overlapping function probably
stays possible, since the new mapping carries this project's tags. The mapping is rdk's, but any other that the
module makes is held by the same statements.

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

**They come with the first `poll` connection**, in the `Permissions` policy, as one entry of the approval with one
id, `EventSources1`. A second `poll` adds nothing. The digit is the form of the two statements, as for the
boundary's entries below. The approver sees:

```text
  THIS PROJECT'S TAGS AND NAMES
  + EventSources1  lambda:*EventSourceMapping, and tagging one   (tried by rdk)
      lets the deployment connect a queue to this project's functions
      for jobs
```

### What the boundary must allow (pull request 3)

An execution role can do only what both its own policy and the boundary allow. The boundary is one policy for every
role that a deployment makes in the environment. `roles.yaml` gets one statement at the end of `Boundary`, with the
actions that connections use:

```yaml
          - Sid: AccessSqs
            Effect: Allow
            Action:
              - sqs:DeleteMessage
              - sqs:GetQueueAttributes
              - sqs:ReceiveMessage
              - sqs:SendMessage
            Resource: !Sub arn:${AWS::Partition}:sqs:*:${AWS::AccountId}:*
            Condition:
              StringEquals:
                aws:ResourceTag/rdk:project: !Sub ${Project}
                aws:ResourceTag/rdk:environment: !Sub ${Environment}
```

**The service and the account are written out**, so a queue in another account is not reached even if it has the
same tags. The name is not required, as a module may name its queue as it likes.

**What an administrator approves is wide, and it lasts:**

- **"Any role that a deployment of this repository makes in this environment may be given this, on any of this
  project's queues there."** Not only functions. The apply role can make a role only with the boundary and in the
  path, but **nothing checks who may use the role**: IAM has no condition for that. A raw module that is merged can
  make a role that another AWS account may assume, and give it these actions.
- **Later merges use it without an administrator.** A second function, a second queue, a changed or removed
  condition and such a role need no new approval.
- It is not a new kind of hole. The boundary's rights on the project's buckets have it today. And with `permissions`
  for `sqs:*`, which a queue needs, a merged module can already open its queue to another account by the queue's own
  policy. The review of pull requests is what guards both.

**It can probably be narrowed to functions**, which would close the role that an outsider assumes. By AWS's
documentation, `lambda:SourceFunctionArn` is in every call that a function's code makes, and in Lambda's own when it
reads a queue for an event source mapping; another page of theirs says only the first. A role assumed in another way
does not have it. So the statement would also ask for

```yaml
              ArnLike:
                lambda:SourceFunctionArn: !Sub arn:${AWS::Partition}:lambda:${AWS::Region}:${AWS::AccountId}:function:${Project}-${Environment}-*
```

It is one line, in an entry that no one has yet, so it costs nothing to have from the start. **It goes in if
question 2 of *To measure in AWS* is answered yes for all four uses**, and the words above, the approval's and the
brief's become "any function". Until then every text says "any role". If it holds for sending and not for reading,
only sending gets it, and the texts say which. It does not stop a function that itself gives the messages to
someone.

Two more items follow from this, both **separate from pull request 3** and in the backlog: the same condition for
bucket objects, which changes the shared base and so asks everyone for a bootstrap; and a warning in the plan of a
role that anything but Lambda may assume.

**The ids** are the action's name and a digit: `AccessSqsSendMessage1`. There are at most six. They go in the same
outputs (`Permissions1` and on) and the same list in `environments.json` as those of `permissions`, so what compares
them today works for these too. **The digit is the form of the statement.** A test holds the statement's text to the
digit, so nobody can change the text without deciding: if the new form allows anything more, the digit goes up and
an administrator must approve it. If it allows less or the same, it stays.

**What changes in the stack:** the boundary's document gets a new version, in place. Its name and its description
stay, so nothing is replaced. `RolesVersion` stays 3. `BaseSha256` is the hash of the template without the
additions, as now. A repository without `access` and `poll` in use has the same `roles.yaml`, byte for byte.

**Size** is no question while there is one service: rdk's own statements are 922 characters (1,085 at the longest
names) of the 6,144 that IAM takes, and all six actions about 400. The event source statements are 584 (661) of the
other policy. rdk counts, and refuses more.

### Approving `access` and `poll`

The same script, list and question, with a group of its own:

```text
  WHAT ANY ROLE DEPLOYED IN THIS ENVIRONMENT MAY BE GIVEN, FROM NOW ON
  Later merges can use this without asking you: for other functions, or for a role that someone
  outside this account may use. Only queues of this project and environment, in this account.
  + AccessSqsReceiveMessage1   sqs:ReceiveMessage   (tried by rdk)
      for worker, which jobs feeds
  + AccessSqsSendMessage1      sqs:SendMessage   (tried by rdk)
      for site, by the access send of jobs: "Add a job"
      its condition is only in the function's own policy, and a later merge can change it
```

(The last line only if there is one.) The same run shows and approves the module's `permissions`, such as `sqs:*` on
the project's queues.

**One run of the script is for one account, and does all of the environments in it**, each with its own stack and
its own list.

**It checks every stack before it changes any.** Today it approves and deploys one stack after another, so a "no" at
the second leaves the first changed. With the stop below that would be common. So: first every list, check and
question, for every environment; then the account's stack and the roles stacks.

**No new bootstrap is needed for:** another function or queue with the same actions, a condition, a description, a
rename, or batch settings. **One is needed for:** the first `poll`, and the first use of an action.

### Taking access away

**Removing an entry from the boundary too early fails in silence.** When it was tried, the function stopped
receiving messages after about four minutes, and the event source mapping still said `Enabled`. No deployment fails
and nothing reports it; messages wait in the queue until they expire. A function that sends would get an access
error at run time, which only its own log shows. For `permissions`, too early only stops the next deployment. So
here a question is not enough.

**`bootstrap.sh` looks at what is deployed, and stops.** Every statement that rdk writes into a function's role for
`access` or `poll` has **one action, and the entry's id as its `Sid`**, with an ending `u1`, `u2` where one policy
needs the same id twice. Before an `Access` entry goes, the script reads each role in the environment's IAM path
that has the boundary: its inline policies, and the policies attached to it. An entry is **in use** if any of them

- has a statement with the entry's id;
- allows something that can match the entry's action, in any letter case and with wildcards (`sqs:*`, `*`);
- has `NotAction` in an `Allow`; or
- cannot be read, or is in a form that the script does not know.

`Deny` statements are passed over. The resources and conditions of a statement are not weighed: that can stop the
script when it need not, and never the reverse. An id with a higher digit for the same action replaces the lower
one, and is not a removal.

```text
error: AccessSqsReceiveMessage1 would go, and these roles still have it: acme-dev-worker.
        | They would stop working, and nothing would report it. Nothing was changed. Merge and deploy
        | the change that stops using it, then run this from an up-to-date main branch. If this branch
        | is only behind main, merge main into it.
```

If no role uses it, the usual question about a removal follows. `--allow-removal` answers that question and does not
pass the stop.

**Why this does not stop the ordinary steps.** One entry is one action, so a profile that gets another action adds
an entry and takes none away. A new condition is no entry at all. After a removal is merged and deployed, the
functions' policies no longer have it. If two environments share the account, both must be deployed first; the
script stops until then.

**What it cannot see:** a role whose right comes from the queue's own policy. rdk does not write one, but a module
can. Whoever deploys `roles.yaml` in another way than by the script has no guard at all. That is also the way out in
an emergency, when the access must go now. The README gives the order for both.

### In the wrong order

| What was done | What happens |
|---|---|
| Added, and merged without the bootstrap | The apply stops before Terraform and names the entry, the module and the function. Nothing is half made |
| Bootstrapped for one account only | Its environments deploy. Another account's apply stops before Terraform |
| Bootstrapped from the pull request, and the request is closed | The boundary allows more than `main` needs. No function has it. Each run says so |
| Use of an entry removed, and bootstrapped **before** the merge | `bootstrap.sh` stops and names the roles |
| The same, by another way than the script | Silence, as above. The next plan or apply **of `main`** says that the roles lack the entry, and an apply stops. The recovery is a bootstrap from `main`; whether the mapping then goes on by itself is to be measured |
| Bootstrapped from a branch that is **behind `main`**, with this rdk | `bootstrap.sh` stops, if a deployed function has the entry. Merge `main` into the branch |
| The same, from a branch whose rdk is older than this pull request | **No stop.** That branch's own script asks its ordinary question about a removal. A branch from before `permissions` does not even ask. So: bootstrap only from a branch that has the current `main` in it |
| Removed, merged, and never bootstrapped after | Works. The boundary allows more than is used, and each run says so |
| A profile's action replaced by another | Bootstrapping before the merge is stopped, as the function still has the old one. Two changes: add the new action beside the old and deploy, then remove the old |
| A queue's definition renamed, or its queue replaced | Nothing about permissions. **The waiting messages are gone** (*Waiting messages are lost when a queue goes*) |
| Bootstrapped and merged within minutes | The apply waits until six minutes after the stack changed, as for `permissions`. It now also does so if there are only `Access` entries |

### What `rdk apply` checks (pull request 3)

Every message names the file and the field. An error stops before anything is written.

| Case | Code | Message, and hint |
|---|---|---|
| A connection's profile is not in the target's `access` | `field-not-in-choices` | `"connections.jobs[0].profile" is "sned"; "jobs" offers: read, send`. Hint: did you mean send? |
| A raw target with no `access` | `connection-target-no-offer` | `"connections.jobs" connects to "jobs", which offers no access`. Hint: add `access` to `rdk/jobs.yaml`, for example … |
| A profile with neither `statements` nor `values` | `access-empty`, new | `"access.send" gives nothing`. Hint: add statements, or values |
| An output in `Resource`, `values` or `source` that is not declared | `reference-output-unknown` | `"access.send.statements[0].Resource" names the output "queue_am", which "jobs" does not declare`. Hint: did you mean queue_arn? |
| A `Resource` that is not one of the outputs | `permission-bad-resource` | `… has "arn:aws:sqs:…": access is only to what this module makes`. Hint: declare an output with its ARN, and write `"${outputs.queue_arn}"` |
| An action that is not on the list, or has a wildcard | `permission-refused` | `… has the action "sqs:PurgeQueue", which access does not offer`. Hint: access has sqs:ChangeMessageVisibility, sqs:DeleteMessage, … ; what manages the queue belongs in the module, with `permissions` |
| Another service | `permission-refused` | `… has the action "sns:Publish": access has only SQS queues so far` |
| `without_tags` | `permission-bad-statement` | `… has without_tags, which access does not take` |
| `${outputs…}` in `permissions`, or in a `Condition` | `permission-bad-placeholder` | `… is only for Resource in access` |
| A raw module connects to a profile with a `Condition` | `access-condition-module`, new | `"report" is a Terraform module, and the profile "send" of "jobs" has a Condition, which rdk cannot be sure that the module keeps`. Hint: connect a lambda, or offer a profile without the condition |
| `poll` with `access`, `service` or `permission_first` | `unknown-field` | `"access" is not a setting of poll`. Hint: poll gives the function what it needs |
| Two entries for one function | `connection-multiple-entries` | as today, and for `poll` with `invoke`: "make the queue and what else calls the function two modules" |
| The function's types | `poll-types`, new | `"jobs" feeds "worker" from a queue, and "worker" has the output APIGatewayV2HTTPResponse`. Hint: write `output: { aws: SQSEventResponse }` in `rdk/worker.yaml`, and return the ids of the messages that failed |
| `batch_size` over 10 with no window | `poll-batch`, new | `a batch of 100 needs batch_window_seconds of 1 or more, as AWS has it` |
| Two functions fed from one output | `poll-shared`, new | `"worker" and "audit" would share the queue of "queue_arn": each message would reach only one of them`. Hint: a queue for each |
| The input for the visibility timeout has a name that is taken | `input-name-clash` | as today |

**In Terraform**, in the plan if the value is known and otherwise in the apply: the check of each queue's ARN
(section 2).

**In the plan job:** AWS's free `ValidatePolicy` also gets the boundary. A queue that would be deleted gets a
warning in the comment. And the check of the bootstrap says, for what is lacking:

> the roles stack acme-dev-rdk-bootstrap does not allow all that this repository's own Terraform asks for: jobs needs
> AccessSqsReceiveMessage1, sqs:ReceiveMessage, for the function worker. …

**In the apply**, a refused mapping gets advice of its own. AWS's words are that the function's execution role does
not have permissions to call ReceiveMessage on SQS, which is not the form of other refusals. The exact text, and so
the advice, is to be taken from the measurements.

**What no check finds:** a queue without a queue for failures; a visibility timeout between the function's timeout
and six times that; an output that holds the ARN of another queue with the project's tags; a queue with its own KMS
key; a role that someone outside the account may use. The README lists them under "What rdk cannot see or limit".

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
| Add a raw definition with no `permissions` and no `access` | Its resources. No bootstrap |
| Add the first `permissions` statement | One bootstrap for each account. The roles stack is updated in place: a new policy. Existing functions, roles and buckets are not touched |
| Use an action through `access` or `poll` for the first time (pull request 3) | One bootstrap for each account, the same one as for the module's `permissions`. The boundary gets a new version, in place |
| Upgrade to pull request 3, and use neither | Nothing in AWS, and no bootstrap. The copied Lambda module and three scripts have new text |
| Connect an existing Lambda to it | Its role policy and environment variables change in place |
| Change a permission | The managed policy or the boundary gets a new version, in place |
| Remove a raw definition | Its resources are destroyed, waiting messages included. Nothing else changes |
| Rename one | Its resources are destroyed and made again, empty |

Changing the policy's document does not replace it. Changing its description
would, so the description is fixed text.

An earlier draft needed a bootstrap for any raw definition. That is dropped: the event source
statements come with the first `poll`, so a project without `permissions` sees no change.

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

## Example C: a queue that feeds a Lambda, and a Lambda that fills it

```yaml
kind: terraform
name: jobs
description: Queue of jobs for the worker, with a queue for failures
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
connections:
  worker:
    - profile: poll
      source: queue_arn
permissions:
  - Effect: Allow
    Action: "sqs:*"
    Resource: "arn:aws:sqs:*:*:${prefix}-*"
---
kind: lambda
name: worker
description: Does the jobs
input: { aws: SQSEvent }
output: { aws: SQSEventResponse }
timeout_seconds: 30
---
kind: lambda
name: site
description: Answers the website, and adds jobs
input: { aws: APIGatewayV2HTTPRequest }
output: { aws: APIGatewayV2HTTPResponse }
connections:
  jobs:
    - profile: send
```

(Three files; one here to save space.) The module:

```hcl
variable "worker_visibility_timeout_seconds" { type = number } # 6 times the worker's timeout: 180

resource "aws_sqs_queue" "failed" {
  name                      = "${var.rdk.name}-failed"
  message_retention_seconds = 1209600
}

resource "aws_sqs_queue" "this" {
  name                       = var.rdk.name
  visibility_timeout_seconds = var.worker_visibility_timeout_seconds
  redrive_policy = jsonencode({
    deadLetterTargetArn = aws_sqs_queue.failed.arn
    maxReceiveCount     = 5
  })
}

output "queue_arn" { value = aws_sqs_queue.this.arn }
output "queue_url" { value = aws_sqs_queue.this.url }
```

In the worker, a message that fails is reported, and the others are not done again:

```go
func (h *Handler) Handle(ctx context.Context, in events.SQSEvent) (events.SQSEventResponse, error) {
	var out events.SQSEventResponse
	for _, m := range in.Records {
		if err := h.do(ctx, m.Body); err != nil {
			slog.ErrorContext(ctx, "job failed", "message", m.MessageId, "error", err)
			out.BatchItemFailures = append(out.BatchItemFailures, events.SQSBatchItemFailure{ItemIdentifier: m.MessageId})
		}
	}
	return out, nil
}
```

`site` sends to the address in `JOBS_QUEUE_URL`. This example needs pull request 3, for `access` and `poll`. After pull
request 2, the queues can be made, without those two.

**Extra permissions**, all approved in one run of `bootstrap.sh`:

| Where | What |
|---|---|
| Deploy role, declared | `sqs:*` on `arn:aws:sqs:*:*:acme-dev-*`, with both tags |
| Deploy role, with `poll` | the two event source statements |
| The role of `worker` | the three actions to read a queue, on this queue |
| The role of `site` | `sqs:SendMessage`, on this queue |
| Boundary | the three, and `sqs:SendMessage`, on queues in this account with both tags, for any role that a deployment makes |

One declaration says that jobs flow from the queue to the worker while the permission runs
the other way. The cost: the worker's file does not mention the queue that its role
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
| `jobs` → `worker` | poll | to `worker` | the role of `worker` | `queue_arn` | rdk | jobs feeds worker from a queue |
| `site` → `jobs` | send | not said | the role of `site` | `queue_arn` | rdk | site uses jobs: "Add a job" |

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
3. **Access.** `access`, `poll` with rdk's event source mapping, the event source statements, and the boundary. A
   Lambda can then read a standard SQS queue and send to it. The order of the work is in *Building pull request 3*.

### Building pull request 3

One pull request, in this order. Each step has its tests, and leaves `main`'s behaviour as it is for a project that
does not use the new fields.

1. **Two repairs from the last live test**, small and first:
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
2. **`internal/perm`:** the rules as a value that the caller chooses; `ParseAccess`; the list of actions; the
   boundary's statement, its form and ids. The tests of `permissions` must pass unchanged.
3. **`internal/offer`, `kind`, `connect`:** an offer that depends on the definition (an optional `OfferOf(attrs)`,
   beside the fixed `Offer`); settings that depend on the profile, by a check like a kind's `Validate`; a statement
   for access, one action each, with its id and condition, and the capability to receive one with a condition; one
   new effect, `Feed`, for `poll`. The resolver gives the statement that a feed makes to its **target**, so a node
   also has what others give it, and the Lambda's `ConnectionInputs` needs no change.
4. **The Lambda:** `SQSEventResponse`; the profile `poll` and its checks; `access_statements` in the module; the
   warning about size. The settings `access` and `poll` that answer `not-supported-yet` today go.
5. **`rawterraform`:** the field, the number's input, the skeleton's variables and comments, the graph.
6. **`internal/generate`:** the modules for the mapping and for the check of an ARN, and the root's calls. Each is
   copied only into a repository that needs it.
7. **`internal/bootstrap` and `internal/pipeline`:** every stack checked before any is changed (this changes the
   script for all, so it is a commit of its own); the boundary; the group in the list; the look at deployed roles;
   the texts of the check; the wait; the plan's warning of a deleted queue; the README and its orders.
8. The docs: `errors.md`, DD-6, DD-22 and DD-23, the backlog.

#### To measure in AWS before step 2

Each could change the design. They need only policies written by hand, some queues, a few functions and roles, and a
second account for question 3.

| # | Question | If the answer is no, or bad |
|---|---|---|
| 1 | Do the six actions on the list each respect both tags in the **boundary**: allowed on the project's queue, refused on another project's, another environment's and an untagged one, when the role's own policy allows all? (Taking the whole entry away was tried; the tags were not tried against other queues.) | The action leaves the list. If it is one of `poll`'s, the boundary needs names instead |
| 2 | Is `lambda:SourceFunctionArn` in the calls of (a) a function that sends, (b) one that receives and deletes by itself, (c) Lambda when it creates a mapping, and (d) Lambda when it reads for one? And is a role refused that something other than Lambda assumed? | The condition stays out where it is missing, and the texts say "any role" |
| 3 | A queue in **another account** with the same two tags, whose own policy lets our role in: is it refused by the account in the boundary's ARN? What do its tags count for without that? | The function's own policy is then the only limit |
| 4 | When the role has the right and the boundary does not, what does AWS answer to the mapping's creation, and does the provider retry for its ten minutes? | The words for the advice, and how much the early check matters |
| 5 | How long until a **running** function gets what was added to its boundary, and to its own policy? After an early removal, does polling go on by itself once the entry is back? | The wait of six minutes; a step more in the recovery |
| 6 | A queue whose visibility timeout is under the function's: is the mapping refused at creation, and at an update? What if only the function's timeout is raised later? | How strongly the text warns |
| 7 | **What wrong reports do.** With `ReportBatchItemFailures`: an empty response, a list of one, an unknown message id, an empty id, `batchItemFailures` and `itemIdentifier` misspelt, some other object, and an error. Which messages come back, and which are deleted? And without the setting, a report of one? | The rule about the output type, and reason 1 for rdk's mapping |
| 8 | `ValidatePolicy` on the boundary with the entry, with and without the condition of question 2, and on the event source statements | The wording of the policies |
| 9 | Can the administrator's script read the inline and the attached policies of the roles in the path, with the `Sid`s and actions as written? How long for fifty roles? | The stop needs another way to know |

#### The live test

With the roles that rdk writes, by hand and then through the workflow. Decoys as for pull request 2, and functions
of the other projects too.

1. **Example C, complete**: `site` sends, `worker` reads, a batch with one failure repeats only that message, and a
   message that always fails is in the queue for failures after five tries. No message is lost: count them. Then
   plan with no changes as the plan role, update, destroy, three times each.
2. **The refusals**: as `worker` and as `site`, each action on each decoy's queue, on the queue for failures, and
   each other's action.
3. **Settings**: a batch of 100 with a window; `max_concurrency`. **What must be refused**: an output with a FIFO
   queue, another account's queue, `*`, and nothing.
4. **Changes**: a longer and a shorter function timeout, while messages are waiting; a renamed function; `poll`
   removed and the queue kept. **A queue replaced in the three steps of the README**, with messages waiting: none is
   lost, by count. Then one renamed at once: the plan warns, and they are gone.
5. **A condition** in a profile: one that is met (`aws:SecureTransport`) and one that is not; then changed and
   removed without a bootstrap.
6. **A raw module with a role of its own** that connects to `jobs`; the same with a condition, which `rdk apply`
   refuses. A role that another account may assume, as far as question 2 decided.
7. **Orders**: every row of *In the wrong order*. For the removal: `bootstrap.sh` stops while `worker` has the
   right, also with `--allow-removal` and with no terminal, and changes nothing in any stack of the account; it goes
   on after the merge; a second branch that is behind `main`. It also stops for a module's role that has `sqs:*`,
   `NotAction`, or an attached policy with the right.
8. **What needs no bootstrap**: a second queue, a second function, a condition, a new description, a rename.
9. **Upgrade**: a project from pull request 2 with raw definitions and `permissions`, and one with neither. No
   warning, no change in AWS, no bootstrap. Then the first `access`: nothing replaced. And a function without
   connections that was last deployed by an rdk from before raw Terraform, with the upgrade first and in the same
   deployment (*A function's first variables*).
10. **The two repairs**: a refusal by EventBridge that is only in the details, removed from the configuration, gives
    the advice.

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

#### The same points, for `access` and `poll`

| Point | Answer in pull request 3 |
|---|---|
| 1. Starting code | Not on the list of what `access` offers. There are no wildcards, so no denial is needed. `poll` starts only the function that it names; the mapping's statements hold to the project's functions by name and both tags |
| 2. `events`, and what was not tried | Neither can be asked for. An action joins the list only when it was tried |
| 3. `{{`, and the form of an action | The same parser and rules |
| 4. Whole statements | An entry is one action in rdk's own words, so its id is the action's name and the number of the form. No definition can change what an id stands for |
| 5. One rule for shown text | It now covers a profile's `description` too, as the approval shows it. A profile's and an output's name can hold only lowercase letters, digits and `_` |
| 6. Changing tags | Not on the list. A function's role has no denial that keeps rdk's tags. Nor is anything that manages a queue |
| 7. `without_tags` needs its own ARN | `access` does not take `without_tags` in the first version. The boundary's ARN is rdk's, with the service and the account written out |

An independent review of the design of pull request 3, on 2026-12-25, changed the following: "any function" became
"any role"; a list of what is allowed, in place of a list of what is refused; one entry for each action, by which
`bootstrap.sh` sees what is in use; the number for the queue in an input of its own; the reasons for rdk's mapping;
the loss of waiting messages; conditions in the function's policy only; and SQS standard queues only.

## Changes to earlier decisions

- **DD-5:** settles its open points on inputs and outputs, and on providers. A raw
  definition takes part in connections as a consumer and as a target.
- **DD-6:** an offer can come from a definition, not only from a kind. The Lambda gets
  an offer. A connection can put a policy statement on the target's role. "Consumer"
  now means the definition that starts or feeds the work, so a trigger is declared by
  its source. DD-6 and the connections spec had expected the function to declare a
  bucket's notification (decision 6).
- **DD-12 and philosophy rule 9:** definitions hold no `${...}`, with one exception, the IAM
  statements in `permissions` and `access` (*Placeholders*). Rule 9's text now has it.
- **DD-12:** built for raw inputs first, as a mapping with `value` or `ref`. Cycles are left
  to Terraform. Its rule for choosing between a reference and a connection stands, and
  its hint about a missing connection becomes decision 7.
- **DD-21, DD-22:** the roles template is no longer the same for every repository.
- **DD-11:** its step 6, docs and diagrams, is unchanged. The edges above are its input.
- **Backlog:** the narrowing item is no longer tied to this work (decision 1).

## Still to decide

Two questions for the user, both about `poll` (pull request 3). The design above has the recommended answers.

1. **rdk makes the link between the queue and the function, and not the module.** This changes the example that was
   approved. The report of failures cannot be left out, the actions are always right, and there is less to write.
   The cost: only the settings that rdk offers.
2. **A function that a queue feeds must report which messages failed** (`output: { aws: SQSEventResponse }`). Every
   such function then works the same way, and a message that it reports does not repeat the others. The cost: a few
   lines in each, even with a batch of one. The alternative is to allow any output and repeat the whole batch for
   each failure.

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
8. **`permissions` look like IAM policy statements, and take conditions.** `without_tags` is the
   only key that is not IAM's. Anyone who knows IAM can read and write them. The cost is ARNs in
   the definitions, placeholders for the names, and more for rdk to check.
