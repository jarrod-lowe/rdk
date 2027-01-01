# The stepfunction kind

**Status:** approved on 1 January 2027 (DD-80). **All three parts are built, and their live tests in AWS passed** on 1 and 2 January. It
builds on how a queue and an API call their functions (DD-71), policies (`2026-12-27-policies-design.md`), alarms (DD-47) and schedules (`2026-12-31-schedule-design.md`).

`kind: stepfunction` runs a job in steps with AWS Step Functions. The author writes the steps in a file, in AWS's own language, and the definition says what they may use. rdk fills in the
real names, writes the permissions, and adds retries and alarms.

| Part | What it has |
| --- | --- |
| 1, built | The kind, functions as steps, retries, waiting for answers, alarms, and starting from functions and schedules. All the new permissions of the deploy roles |
| 2, built | Steps that use the other connections without a function, and `extra_permissions` |
| 3, built | Event buses, in both directions, and `starters` |

## The definition and the steps file

```yaml
kind: stepfunction
name: close-account
description: Erases an account after a week's grace
steps: workflows/close-account.yaml
connections:
  ask-owner: [{}]
  erase-files: [{ retry_policy: patient }]
```

```yaml
StartAt: Grace
States:
  Grace:
    Type: Wait
    Seconds: 604800
    Next: AskOwner
  AskOwner:
    Type: Task
    Resource: arn:aws:states:::lambda:invoke.waitForTaskToken
    x-rdk-function: ask-owner
    x-rdk-input: Question
    x-rdk-output: Answer
    TimeoutSeconds: 1209600        # two weeks to answer
    Next: EraseFiles
  EraseFiles:
    Type: Task
    x-rdk-function: erase-files
    x-rdk-input: EraseJob
    x-rdk-output: Erased
    End: true
```

| Field | Default | What it is |
| --- | --- | --- |
| `steps` | Needed | The steps file, by its path in the repository |
| `type` | `standard` | `standard` runs for up to a year, `express` for up to 5 minutes. A change replaces the step function |
| `connections` | None | What the steps may use: functions, each with a `retry_policy` if it wants one, and other things, each with its `profile` |
| `alarm_policy` | The default policy's | When the alarm goes off |
| `deletion_protection` | `true` | Whether a deployment that would delete it is refused |
| `starters` | None | Roles and rules outside the project that may start a job |
| `extra_permissions` | None | IAM statements for things that rdk does not manage |

- **The file is the author's.** rdk reads it, and never changes it. What AWS gets is written in the Terraform, without the `x-rdk-*` words.
- **It can use all of AWS's language,** with its choices, loops, parallel steps and waits. JSONata is the default. What rdk refuses is under [Checks](#what-rdk-apply-checks).
- **`x-rdk-function` makes a step call a function.** `Resource` can be left out, unless the step waits for an answer.
- **`x-rdk-connection` makes a step use anything else** that the definition connects to. See [Steps without a function](#steps-without-a-function).

## The function's code

```go
func (h *Handler) EraseFiles(ctx context.Context, input EraseJob) (Erased, error)
```

Each step has a method, named after the step. rdk makes its file once. One function can serve several steps, and several step functions, but not also a queue, a schedule or an API.

- rdk sends the function the step function's name, the step's, the method's, the input, and the token if the step waits.
- `rdk-managed/steps/<function>/` has the interface that the handler must fit, and hands each step to its method. What a function returns is the step's result.
- **An error or a panic goes to Lambda as an error,** so Step Functions tries again, and the function's own alarm sees it too.
- **A job keeps the steps that it started with.** If a deployment takes a step away, the function still finds that step's method by the name in the call, for as long as the method is there. `rdk apply` warns that no step uses it now (`handler-outdated`).

## Steps without a function

```yaml
  Remember:
    Type: Task
    x-rdk-connection: answers
    Resource: arn:aws:states:::dynamodb:putItem
    Arguments: { Item: { id: { S: "{% $account %}" } } }
```

- **The role gets what a function's would** from the same connection and profile. So nothing new has to be approved.
- **rdk fills in which table or bucket it is,** and refuses an argument that says it too. It adds `IfNoneMatch` for a file that only a profile `add-only` covers. If an expression makes the `Key`, and other profiles let the step replace files in some folders, rdk cannot know: it warns, and the author writes it.
- **AWS checks the steps in the plan only if nothing in them is still unknown.** So a queue's address is made of its name, as a function's ARN is. The addresses of an `http-api` and of an AI model have an id of AWS's, so steps with these are checked when they are made.
- **Some kinds of thing can answer:** a step that waits can send its token to a queue, or to another step function's job. It names the answer's type with `x-rdk-output`.
- **A custom Terraform module has the values that its profile gives,** as `${outputs.<name>}` in the arguments.

| Kind | What a step can do |
| --- | --- |
| `dynamodb-table` | Get, query, put, update and delete rows |
| `s3-bucket` | Get and put files |
| `queue` | Send a message, and wait for an answer |
| `vector-bucket` | Search, get, list, put and delete vectors |
| `ai-model` | `bedrock:invokeModel` and `converse`, for a model in the project's own Region |
| `http-api` | Call it |
| `stepfunction` | Start a job, and wait for an answer |
| `terraform` | What its profile lets it do |

**Not taken,** each with an error that says what to do in its place:

- **What reads a secret:** Secrets Manager, and `http:invoke`, whose login is in a secret. AWS would keep the value in the job's history.
- **`startSyncExecution`.** AWS calls the step a success even if the job failed.
- **Waiting for the end of a job (`.sync`) with a connection.** It needs a rule that the whole account shares. `.waitForTaskToken` does the same.
- **Deleting and listing files, and batches and transactions of rows.** A function can do them.

### Things that rdk does not manage

A step with neither `x-rdk-function` nor `x-rdk-connection` can use anything. Its author writes what the role may do in `extra_permissions`.

- **An administrator approves them,** as the `access` of a custom Terraform module, with the same checks and in the same room of the boundary. The entry has the name `extra_permissions` of that step function, with its description.
- **rdk checks only that there is a statement for the step's service.** It is for the author to know what AWS asks for.
- **`.sync` is allowed here,** as the author writes the statements. For another step function those are `states:StartExecution`, `DescribeExecution` and `StopExecution`, and `events:PutTargets`, `PutRule` and `DescribeRule` on AWS's own rule, which the whole account shares in that Region.
- **`iam` stays refused,** so what needs `iam:PassRole`, such as a task of ECS, cannot be started.
- **A statement that no step needs gets a warning** (`steps-permission-unused`).

## Starting a job

| What starts it | How |
| --- | --- |
| A function | `close-account: [{ profile: start }]` in its connections. The address is in `CLOSE_ACCOUNT_STATE_MACHINE_ARN` |
| A schedule | A connection with a `message`, which becomes the job's input |
| An `http-api` or a queue | Through a function. A direct route of an API would check nothing, and its reply would show the account's number |
| An event bus | A connection with `events`. See [Events](#events) |
| Another step function | A step with `x-rdk-connection` and `states:startExecution` |
| Something outside rdk | `starters`. See [Starters](#starters) |

**A job can start twice,** as schedules and events come at least once. A function can prevent it with a name for the job (`StartOnce`): AWS starts no second standard job of that name until
90 days after the first ended. Express has no such check. `Start` gives each job a random name, so that the SDK's own second try cannot start two.

## Events

```yaml
connections:
  events:
    - events: [order-needs-review]   # starts a job
      filter: { country: [NZ] }
      retry_policy: brief
    - event: order-checked           # the steps send this one
```

The one connection has two sorts of entry, told apart by `event` and `events`. An entry with both or neither is refused (`event-entry-unclear`).

**An event starts a job.** The settings, the role, the queue of undelivered records and the two alarms are those of a queue, from the same module (`internal/kind/listening`). All the subscribers of a bus are in one chain.

- **The job's input is an object:** `event`, `change`, `id` and `time`, which are beside the event on the bus, and `data`, which is the event.
- **AWS's own target for a step function always gives a list,** and its documentation has no way to take the event out of it. So rdk uses a [universal target](https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-custom-bus-universal-targets.html),
  which calls `StartExecution` and writes its input with an expression. Batches have one event. AWS takes that call's fields as `StateMachineArn` and `Input`, and not with a small letter first as the service's own API has them.
- **The name of the job is AWS's.** With the event's ID as the name, a repeat after the job ended would be refused, tried again for a day, and then set off a false alarm. So a job can start twice, and the `id` in its input lets the author guard against that.
- **The subscriber has the step function's ARN made of its name.** With the real one there is a cycle: a step function that sends to a bus waits for the bus's last subscriber, and its own subscriber, or that of one further on, would wait for it. So the
  subscriber can be there a moment earlier than the step function, and AWS tries again until it is there.

**A step sends an event** with `aws-sdk:eventbridgev2:putRawEvents`, `x-rdk-connection` and `x-rdk-event`. The author writes only what is in the event.

- **rdk writes what the relay of a table writes beside it:** the name, a change, an ID and a time. The change is `sent`, as nothing happened to a row. None may be missing, as AWS then cannot deliver the event to a queue.
- **The ID is a hash** of the job, the step, the time at which it began, and its input. All of these are the same for each try of a step. Its place in a `Map` is not there, as AWS refuses a step function with a step that reads it. The ID was the same after a redrive too, but AWS does not say that it always is.
- **AWS's call succeeds even if the bus refused the event.** Its answer has `FailedEntryCount`. rdk puts a test of that in the step's `Output`, where an error is one that `Retry` and `Catch` take (`States.QueryEvaluationError`).
- **Such a step is in JSONata,** as JSONPath has no hash of several things and no test in an output.
- **One name has one sender on a bus,** a table or a step function. `rdk apply` refuses an event that nothing sends. It cannot compare a filter with the fields of an event that a step makes.

## Starters

```yaml
starters:
  - rule: { default: account-closed-test, prod: account-closed }
  - role: arn:aws:iam::${account}:role/billing
```

- **rdk makes one role for each,** which can start this step function and do nothing else. For the type `express` the one for a `role` can also wait for the result.
- **The trust is exact.** For a rule it is `events.amazonaws.com` with the ARN of that rule and this account. For a role it is its ARN. No wildcard, no user and no account root is taken.
- **The name of the role has a hash of the rule or the role in it,** so another order of the list changes nothing.
- **No administrator approves a starter.** The review of the definition is all there is, and the README says so. The role can only do what rdk's other roles can do already, so the boundary does not change.
- **rdk cannot know the classification of what they send** (DD-78). The README says that too.

## Retries

Without a retry, AWS ends the job at a step's first error. So each step gets those of a policy, unless it has a `Retry` of its own.

| Default policy | Standard | Express |
| --- | --- | --- |
| AWS was briefly unavailable | 6 more tries, from 2 seconds | 3 more tries, from 1 second |
| Any other error | 4 more tries, after 1, 4, 16 and 60 minutes | 3 more tries, from 1 second |
| Nobody answered in time | No more tries | Cannot wait for answers |

```yaml
kind: policy/stepfunction
name: jobs
description: How jobs try again
retries:
  patient:
    first_wait_seconds: { default: 300 }
    times_longer: { default: 2 }
    longest_wait_seconds: { default: 3600 }
    more_tries: { default: 8 }
```

A step without a function has the default policy, and its connection takes no `retry_policy`. What would be the same at each try is not tried again: a condition of a row that is not met, a request that is wrong, or an API's answer
such as 403 or 404. A file that is there already is tried again, but only soon: AWS gives it the same name, `S3.S3Exception`, as it gives a busy S3. A step's own `Retry` replaces all this.

AWS takes a first wait and a multiplier, so this cannot list each wait as a queue's policy does. The policy is for the row "any other error". After the last try the job fails, unless the step has a `Catch`.
An administrator can carry on a failed standard job from that step for 14 days (AWS's "redrive").

## Waiting for an answer

A step whose `Resource` ends in `.waitForTaskToken` pauses the job, for free, until someone answers.

- **It needs `TimeoutSeconds`.**
- **Its function gets a token,** `AskOwner(ctx, question, token) error`, and passes it on. What it returns is not the step's result.
- **Another function answers,** with `profile: answer`. rdk makes `rdk-managed/step-functions/<name>/`, with one Go function for each step that waits, one for a failure, and one for a sign that the work goes on.
- **The answer's Go type is in `handlers/<step function>/`,** as it belongs to no one function.
- **A failure that is sent as the answer is tried again like any other,** and the step asks again with a new token. A no is an answer, and not a failure.
- **AWS cannot limit the permission to one step function.** A function with it can answer any waiting step in the account whose token it has.

## Alarms

One failed or timed-out job in 5 minutes sets off the alarm. `policy/stepfunction` changes the number (`failed`). Jobs that someone stops do not count. The dashboard shows jobs started, failed and out of time, and how long they took.

## Permissions and privacy

Each step function has a role, which may do what its connections allow and no more. Only that step function can use it (`aws:SourceArn`). For an express one, any step function of the same account and Region can, as AWS does not give the name there (the live test found that).

- **A standard job's history has every input and output,** for 90 days after it ends. AWS also sends the job's input and output to the account's default event bus. rdk cannot turn either off, so the README and the comments in new files say to pass IDs, and not content.
- **rdk's deploy roles cannot read any of it.**
- **Standard jobs write no log,** as the history has more. Express jobs log errors, without inputs and outputs.

Every environment needs a new bootstrap (`RolesVersion` 40), which has what all three parts need.

| Role | Gets | Never |
| --- | --- | --- |
| Plan role | Reads the step functions and tags with the environment's names, and lets AWS check steps | Changes them, or reads a job |
| Apply role | Also makes, changes and tags them, and gives a role of this environment to Step Functions. It deletes one only with the tag `rdk:deletable` | Starts, stops or reads a job |
| Boundary | Start jobs of step functions with the environment's tags, answer steps, and deliver an express step function's log | Reads a job |

At the longest names that rdk allows:

| Policy | Characters | Before | AWS's limit |
| --- | --- | --- | --- |
| Events | 3,852 | 3,238 | 6,144 |
| Read | 5,285 | 5,245 | 6,144 |
| The apply role's inline policies | 9,591 | 9,568 | 10,240 |
| The plan role's inline policies | 4,868 | 4,683 | 10,240 |
| The boundary | 5,062 | 4,632 | 6,144 |

`roles.yaml` has 54,064 bytes without a repository's own statements, where it had 52,458.

## Deploying and deleting

- **Deleting takes two steps, as for a queue:** set `deletion_protection: false` and deploy, then remove the definition and deploy.
- **Running jobs hold up a deletion.** AWS is done only when all have ended. With one that waited, the deployment gave up after 5 minutes (measured). With the job stopped, the same deployment went well. So stop the jobs first.
- **The steps have each function's ARN made of its name,** and since DD-83 with the name of its alias at the end, `:live`. Nothing in them is then unknown in the plan, so AWS checks them there, on the first deployment too. It also keeps Terraform from finding a loop when a function both does a step and starts a job.

## What `rdk apply` checks

There is no official checker that works without AWS, so rdk has its own (`internal/asl`). Each error has the file and the line. It refuses:

- a step that leads nowhere, or that nothing leads to, also inside `Map` and `Parallel`
- a type or field that AWS does not have
- a function or another thing that is not in the definition's connections, and a connection that no step uses
- something that a step cannot do with the kind of thing, or that the connection's profile does not let it do
- an argument that rdk fills in, or a fixed text that names a file, an index or a call that the connection is not for
- a step without a connection for which there is no statement in `extra_permissions`
- an event that nothing sends, one that no step sends though the definition has it, and a step that does not say which of several it sends
- a starter that is none or two, or that is there twice in one type of environment
- a step that waits for an answer without a time limit, or in an express step function
- waits of a policy that do not fit the job

AWS checks the finished steps again when Terraform plans. Neither can check everything inside an expression, so a wrong one fails when the job runs.

## Where part 1 differs from the approved design

- **The boundary leaves 1,082 characters for `access`,** and not about 1,290: an express step function's log delivery needs eight actions on everything.
- **A step that calls a function has to be in JSONata.** In a file in JSONPath, such a step says `QueryLanguage: JSONata`, also inside a `Map` or `Parallel` that says so: AWS gives a step without the word the language of the whole file.
- **A `Map` that runs each item as a job of its own is refused,** as its role would have to read and stop jobs. So is `Credentials`, a step with a role of its own.
- **A `retry_policy` is for one function's steps,** as it is in the connection. A step that needs others has a `Retry`. If each has one, rdk warns that the policy does nothing (`steps-retry-unused`).
- **Waits that cannot fit are refused** (`steps-retry`): those of a policy whose longest is less than its first, or that come to 300 seconds or more in an express step function. So is a `Wait` of that length there.
- **Two steps whose method, or whose file, would be the same in one function are refused** (`steps-function`), such as `Erase-Files` and `EraseFiles`. That holds across step functions too, so one of them needs another name or a function of its own.
- **A failure that is sent as the answer is tried again like any other error,** and the answer's Go type is in `handlers/<step function>/`. The design said neither.
- **A function that does steps has no `limits`,** and one for an express step function may run for 5 minutes at most.

## Cost

US$0.025 for 1,000 steps of the type standard in Sydney, and the first 4,000 in a month are free. A try counts as a step. Waiting is free. The alarm is US$0.20 a month for each step function in each environment.

## What a live test has to show

1. The real deploy roles can make, change and delete both types, and are refused another environment's. A plan role reads, and changes nothing. AWS's documentation leaves three things open:
   - whether the tag conditions hold when a step function is made, for `CreateStateMachine` and `TagResource`
   - whether the deploying role needs log delivery permissions of its own for an express log, or only the step function's role does
   - whether a function that starts a job needs `DescribeExecution` as well as `StartExecution`. No role gets it now
2. AWS checks the steps in the first plan, and refuses wrong ones there.
3. The role's trust, with `aws:SourceArn`, works for both types, on the first deployment too, and for the delivery of an express log.
4. A function starts a job, `StartOnce` starts no second one, and `Run` gives the result of an express one. A schedule's `message` is the first step's input.
5. A step waits, is answered, fails, and runs out of time without another try. Other errors are tried again after the waits of the policy.
6. The alarm goes off for a job that failed and for one that ran out of time, though AWS has only one of the two numbers then, and ends.
7. A job waits in one step while a deployment takes away a later step, whose method stays in the code. The job then still gets that method, and ends well. With the method gone too, the step fails with an error that names it.
8. Deletion is refused with `deletion_protection`, and works without it. It is tried with a job that still runs: how long AWS takes to end it, and whether the deployment waits or gives up. A change of the type makes a new step function with the old one's name, so it is also tried
   while AWS still deletes the old one.
9. A job that failed in a step goes on from there after a redrive, by an administrator in the console, with the steps as they were when it started and the newest code of the function. If it then ends well, there is no new alarm.

### What it showed

The test ran on 2027-01-01, in the Sandbox account, with the real deploy roles.

- **A bug, now fixed: AWS refused each step of an express job the use of its role.** For an express job, `aws:SourceArn` has the form of a step function's ARN, but not its name. Of eleven express step functions with different trusts, only those
  that allow every step function of the account and Region worked. A standard job works with the exact ARN, also seconds after the role was made.
- **A job that waits holds up the deletion.** A change of the type with such a job gave up after 306 seconds. With the job stopped, the same deployment took 46 seconds, and made the new step function with the old one's name.
- **The tag conditions hold when a step function is made.** The deploying role needs nothing of its own for an express log. AWS added no line to the account's policies for logs.
- **A function that starts a job needs only `StartExecution`,** and a second start with the same name does nothing.
- **Retries wait somewhat longer than the policy says:** 4 and 4 seconds, where it says 2 and 4.
- **The alarm goes off with only one of its two numbers,** and ends by itself.
- **A redrive goes on from the step that failed,** with the function's new code, and ends well. A job whose step lost its method fails with an error that names the step.
- **AWS refuses wrong steps in the plan.**

For part 3, AWS's check takes a step that sends to the newer kind of event bus in Sydney.

### What part 2's has to show

1. Each `Resource` in the table of kinds works with the real role, and is refused for rows, files and calls that the connection is not for.
2. With `add-only` a file is written once, and refused the second time without another try. The names of AWS's errors are those in `internal/kind/stepfunction/retries.go`.
3. An AI model takes rdk's kind of address, with `invokeModel` and with `converse`. AWS's check of the steps takes it, and only a run shows whether it works.
4. `apigateway:invoke` reaches an `http-api` with the role's signature.
5. A function that a queue starts answers a step that waits, and so does another step function's job.
6. A step with `extra_permissions` is stopped before they are approved, and works after that. `.sync` works for a step function outside rdk.
7. What the first plan does with an API or a model whose address is not known yet.

### What part 2's showed

The test ran on 2027-01-01, in the Sandbox account, with the real deploy roles and the real roles of the step functions.

- **All seven passed but for one of the names.** Every kind of step in the table worked, and a row, a file and a call that the connection is not for were refused.
- **S3's refusal to replace a file is called `S3.S3Exception`,** and not `S3.PreconditionFailedException`. AWS uses that name for whatever S3 has no name for in its SDK, so a step cannot tell it from a busy S3. So it is now tried again, but only soon, which takes a
  minute or two. There was one version of the file.
- **AWS calls an API's refusal `ApiGateway.403`,** a row's condition `DynamoDB.ConditionalCheckFailedException`, and a name that a job has already `StepFunctions.ExecutionAlreadyExistsException`, as rdk had them.
- **A file comes as a text,** also one that is JSON.
- **Both ways to ask a model work** with the address of rdk's own profile. That was with Nemotron Nano 3 30B, as the account may not use Claude. Changing the model made the profile anew, and the steps got its new address in the same deployment.
- **The first plan refuses wrong steps if everything in them is known.** With an API or a model that does not exist yet, the plan goes through, and AWS would look at the steps only when it makes them.
- **The pipeline stops before `extra_permissions` are approved,** and `bootstrap.sh` does nothing without a person who says yes. After that, `.sync` waited for another step function's job. AWS keeps one rule for that in the account, which stays after the project is gone.

Not tried: the pipeline on GitHub, and the errors that AWS has only when it is busy.

### What part 3's has to show

1. **The universal target starts a job,** and its input is the object above, with `data` as an object and not as a text. **If it does not work,** the way out is AWS's own target for a step function, with a `Transformer` for the same object. The job's input is then a list
   with that one object in it, and the README has to say so. All that depends on the target is in one place, `local.deliveries` in `internal/kind/listening/module/subscriber/main.tf`. An expression that is wrong shows only when an event comes, as AWS checks no more than its form before.
2. An event that is there before its step function starts a job all the same, once it is there. The real deploy roles can make the subscriber, and change its filter.
3. An event that cannot start a job leaves a record, with the alarm, and the commands in the README send it again, with one job for each.
4. A step sends an event, and a queue and a step function both get it, with all four values beside it. AWS's page does not say how the SDK call takes `Data`. rdk gives it as JSON, as S3's `Body` is given.
5. The test in `Output` fails the step when `FailedEntryCount` is not 0, and `Retry` tries it again. An event of more than 1 MB may show it. The names of AWS's errors are those in `internal/kind/stepfunction/retries.go`.
6. The ID is the same for each try of a step. A step inside a `Map` cannot read its place there (`Map.Item.Index`): only the `ItemSelector` can, and AWS refuses a step function with a step that does. So the README has authors give each item its number there. Without that, two items with the same input that begin in the same millisecond have the same ID. Whether the ID is another after a redrive.
7. What the first plan does with steps that send to a bus: its ARN is not known yet, so AWS should check them when they are made.
8. A rule on the default bus and one on another classic bus start a job with their roles, and another rule cannot use them. A role does, in the same account and from another one. For the type `express` it gets the result.
9. Two step functions that start each other can be deployed, and deleted.

### What part 3's showed

The test ran on 2 January 2027 (New Zealand's time), in the Sandbox account, with the real deploy roles. It found two mistakes of rdk's, which are fixed:

- **No event started a job at first.** The universal target wants `StateMachineArn` and `Input`. AWS made the subscriber all the same, and the record of the first event said what was missing. AWS's own target, with and without a `Transformer`, also worked, and gave a list.
- **AWS refused every step that sends an event,** as rdk's expression for the ID read `$states.context.Map.Item.Index`, which only an `ItemSelector` may.

With those fixed:

1. An event starts one job, with the input above and `data` as an object.
2. An event that came before its step function started a job by itself once that was there. The apply role made the subscribers and changed a filter.
3. Two events that could start no job left records, and the alarm went off within a minute. The README's commands then started one job for each. For a step function that is not there, AWS's reason is that the role may not call it.
4. A queue's function and a job both got the event of a step, and that of a table, with the same four values.
5. An error in a step's `Output` is one that `Retry` takes. Of two events in one call the bus took one and refused the other, and the call was a success with a `FailedEntryCount` of 1. AWS's test of the real step, with a made-up refusal of the bus, gave `States.QueryEvaluationError` with the bus's reason in it, and another try.
6. Each try of a step has the same ID, and so has a redrive. Two items of a `Map` that are the same have one ID, and two with a number each, as the README has it.
7. The first plan goes through, as the steps are not known yet, and AWS checks them when it makes them.
8. Rules on the default bus and on a classic one started jobs, and a role of the same account started one and got an express job's result. Another rule and another role could not use rdk's roles, and a starter's role could do nothing else.
9. Two step functions that start each other can be deployed, and deleted.

Also: **an event of 300 KB leaves a record with the code `REACTIVE_THROTTLING` and no message,** so nothing there says that it was too large. A step calls a function through its alias `live`, and the role's limit on Regions does not stop an express step function with a log (the denial of other Regions was checked with AWS's simulator only).

Not tried: a role in another account, an event that waits for hours, the alarm for events without a record, and the pipeline on GitHub.

## Sources

- [Quotas](https://docs.aws.amazon.com/step-functions/latest/dg/service-quotas.html) and [prices](https://aws.amazon.com/step-functions/pricing/)
- [Errors and retries](https://docs.aws.amazon.com/step-functions/latest/dg/concepts-error-handling.html) and [redrive](https://docs.aws.amazon.com/step-functions/latest/dg/redrive-executions.html)
- [Waiting for an answer](https://docs.aws.amazon.com/step-functions/latest/dg/connect-to-resource.html)
- [Status events](https://docs.aws.amazon.com/step-functions/latest/dg/eventbridge-integration.html) and [logs](https://docs.aws.amazon.com/step-functions/latest/dg/cw-logs.html)
- [Access to step functions](https://docs.aws.amazon.com/step-functions/latest/dg/security_iam_service-with-iam.html)
