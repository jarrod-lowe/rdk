# The queue kind

**Status:** approved on 29 December 2026 (DD-44), and built. The live test below passed the same day. It builds on policies
(`2026-12-27-policies-design.md`), connections (`2026-12-21-connections-offers-design.md`), limits
(`2026-12-29-limited-credentials-design.md`) and what the HTTP API made for kinds that call functions
(`2026-12-29-http-api-design.md`).

**Changed on 31 December 2026 (DD-71):** the queue names its function under `connections`, and the settings that need a function are in that
connection: `message`, `retry_policy`, `max_concurrent`, `messages_per_call` and `alarm_policy` (DD-47). What each means, its default, the policy and what is deployed did not
change. The rest of this page has the first form. The definition below is now:

```yaml
kind: queue
name: received
description: Emails that ses-mail has handed over
connections:
  receive:
    - message: { type: Delivery }
      retry_policy: patient
senders:
  - rule: { default: ses-mail-test-to-jmail, prod: ses-mail-prod-to-jmail }
```

**Added on 31 December 2026 (DD-73):** an administrator can stop and start a queue with AWS's own switch on its trigger, deployments leave that, and a third alarm
says that the queue is stopped. See `2026-12-31-stopped-queue-design.md`.

A kind, `queue`, holds messages and gives them to a function one at a time. A message that keeps failing is set aside alone.

## The definition

```yaml
kind: queue
name: received
description: Emails that ses-mail has handed over
function: receive
message: { type: Delivery }
retry_policy: patient
senders:
  - rule: { default: ses-mail-test-to-jmail, prod: ses-mail-prod-to-jmail }
```

| Field | Default | What it is |
| --- | --- | --- |
| `function` | None | The function that handles the messages. Without one, the queue only holds them |
| `message` | Needed with a function | The Go type of a message, which you write. Messages are JSON |
| `retry_policy` | The default policy's, below | The name of a set of waits in your policy |
| `max_concurrent` | 5 | The most copies of the function that this queue runs at once, 2 to 1,000 |
| `messages_per_call` | 1 | How many messages AWS may send in one call, 1 to 10 |
| `senders` | None | Rules and roles outside the project that may send |
| `deletion_protection` | `true` | Whether the deploy is refused when it would delete the queue |

- The function's own definition has no `input` or `output`, as the queue says what they are. Giving them is an error.
- One function can serve several queues, but not a queue and an HTTP API.
- Messages can arrive out of order, and sometimes twice. Your code has to cope with both.
- Messages are encrypted with SQS's own key, which is free.

## The policy: tries and waits

The retry numbers live in a policy, and a queue names the set it wants.

```yaml
kind: policy/queue
name: queues
description: How queues try again
retries:
  patient:
    waits_seconds: { default: [60, 300, 900, 3600] }
  quick:
    waits_seconds: { default: [10, 10], prod: [10, 60, 60, 60] }
defaults:
  retry: { default: patient }
  max_concurrent: { default: 2, prod: 5 }
```

- **The list also sets the number of tries:** one, and then one more after each wait. Four waits make five tries.
- Each wait is up to 11 hours, because SQS can hide a message for 12 hours at most. There are 28 waits at most, as more, with 15 minutes
  for each try, could pass 14 days. No waits (`[]`) means one try.
- **A policy always applies.** The default policy has the numbers in `patient`: 1, 5, 15 and 60 minutes. A policy of yours replaces them.
- Values can differ by type of environment, as in other policies.

## Your code

rdk calls one method for each message. The method has the queue's name, so a function with two queues has two methods.
A queue and its function have different names, as all definitions do.

```go
func (h *Handler) Index(ctx context.Context, m queue.Message[IndexJob]) error
func (h *Handler) Summarise(ctx context.Context, m queue.Message[SummaryJob]) error
```

- `m.Body` is your type. `m.ID`, `m.SentAt` and `m.Try` say which message it is, when it was sent, and which try this is.
- `nil` means that the message is done. An error means that it failed. A panic counts as an error.
- rdk makes each method's file once, and it is then yours. The first version returns an error, so no message is lost before you write it.
- A message that isn't JSON of your type counts as failed. The log names the field, never what was in it. Fields that your type doesn't know are ignored.

### Whose data a message can reach

`limits:` works as it does for other functions, but for **each message** and not each call:

```yaml
limits:
  one-account:
    description: The account that the message is about
    values:
      account: { from: input.account }
    allow:
      core-table:
        - { profile: read-write, rows: ["A#${account}#*"] }
```

The method then gets the limits as one more argument. If the value is missing or unsafe, the method doesn't run and the message counts as failed. **The value is only as true as whoever sent the message.**

## What happens to a message

| What happens | Result |
| --- | --- |
| The method returns `nil` | SQS deletes the message |
| It returns an error | The message waits for the next time in the list, then is tried again |
| The function crashes or runs out of time | The message comes back after 6 times the function's timeout, as rdk's code had no chance to set the wait. That is AWS's recommended setting. It counts as a try |
| The last try fails | SQS moves the message to a second queue, `<name>-set-aside` |
| Nobody handles it for 14 days | SQS deletes it, from either queue |

- **With one message in a call, nothing can affect the others.** With more, an error still affects only its own message, but a crash or timeout repeats the whole batch.
- **The 14 days count from when the message was sent.** One that waited 10 days is kept aside for 4.
- An administrator can send set-aside messages back with SQS's own redrive, in the console or the command line. The README has the steps. SQS sees
  them as new messages, so each has a new ID, all its tries, and 14 days again.
- **A message is set aside at once after its last try fails**, as rdk's code then sets its wait to 0. After a crash or a timeout it takes 6 times
  the function's timeout.
- A queue without a function has no set-aside queue, as nothing can fail.

## Who may send

- **A function in the project** connects with `profile: send`. It gets the queue's address in a variable such as `INDEX_QUEUE_URL`, and can't read or delete messages.
- **Something outside the project** is named under `senders`: an EventBridge rule (`rule:`, with `bus:` if it isn't the default one) or an IAM role (`role:`). Both are in the same account and Region.

A rule that isn't named is refused. A role in the account that already has broad SQS rights, such as an administrator's, can still send. A function that rdk made in another project or environment can't, because its permissions boundary stops it.

A project can publish a queue's `url` and `arn` (DD-43), so that `ses-mail` can find it. A rule needs the ARN.

## Removing a queue

SQS has no deletion protection of its own, so the deploy role provides it. The role may delete only a queue with the tag `rdk:deletable`.

1. Set `deletion_protection: false`, and deploy. This adds the tag.
2. Remove the definition, and deploy again. Any messages go with it.

If someone removes or renames the definition without step 1, the deploy fails and both queues stay, with their messages. **The function is already disconnected by then.** Messages wait until the definition is put back and deployed. The plan in the pull request warns first.

**Taking `function` away from a queue** (now its connection to the function) deletes its set-aside queue, so it needs step 1 first too.

## Permissions

Every environment needs a new bootstrap (`RolesVersion` 11).

| Role | Gets | Never |
| --- | --- | --- |
| Plan role | Reads the settings and tags of the project's queues and triggers | Reads messages |
| Apply role | Also creates, changes and tags them. Deletes a queue only with the tag | Sends, reads, moves or purges messages. Connects a queue to another project's function |
| A function that handles a queue | Receives and deletes messages, and changes their wait, on that queue | Sends to it, unless connected |
| A function that sends | Sends to that queue | Anything else |

"The project's queues" are those with this project's and environment's name and both tags. The statements are in
`internal/bootstrap/static/roles.yaml`:

- **`ReadOwnSettings`** has `sqs:Get*` and `sqs:List*`, and covers triggers for Lambda's reads.
- **`ReadGoneMappings`** has `lambda:GetEventSourceMapping` on `*`. Terraform looks for a trigger that it has just deleted, and AWS checks
  that on `*`, as there is no trigger to name. One with another project's or environment's tags is still refused.
- **`ChangeOwn`** has `sqs:CreateQueue`, `sqs:SetQueueAttributes`, `sqs:TagQueue` and `sqs:UntagQueue`, and covers triggers for Lambda's changes.
- **`DeleteOwnQueues`** has `sqs:DeleteQueue`, and also wants the tag `rdk:deletable`.
- **`OwnMappingsOnly`** denies making or changing a trigger for a function outside the environment.
- **`UseOwnQueues`**, in the boundary (a part of `UseOwnTagged` since DD-64), has what functions may do: send, receive, delete, change the wait, and read the settings.

AWS limits how long the policies may be. At the longest names that rdk allows:

| Policy | Characters | Before | AWS's limit |
| --- | --- | --- | --- |
| The apply role's inline policies | 9,626 | 8,806 | 10,240 |
| What both deploy roles may read | 5,136 | 4,721 | 6,144 |
| The boundary of functions | 2,803 | 2,417 | 6,144 |

**The first gap:** the apply role has to be able to set a queue's policy, and AWS can't limit what that policy says. So merged Terraform could open a queue to someone else, and reviewing the pull request is what guards against it.

**The second:** if a module of your own is given `sqs:DeleteQueue` or `sqs:*` on the project's names, the tag no longer protects any queue.

## Cost

In Sydney, SQS costs US$0.40 for a million requests, after a free million each month. AWS also checks a queue for messages when it is empty. About 650,000 requests a month for each queue with a function (an estimate).

**For jmail that is about US$1.70 a month:** four queues with functions, in test and prod. This assumes that nothing else in the account uses the free million.

## The live test

Two environments in one account on 29 December 2026, with made-up messages, short waits and a timeout of 5 seconds. Terraform ran as the
real deploy roles, from a computer and not through GitHub Actions. It cost about US$0.33, almost all of it AWS Config's records.

1. **One bad message among good ones was set aside alone** after five tries, with one message in a call and with up to five. The good ones were
   done at the first try.
2. **The waits were the policy's**, and differed between `dev` and `prod`: at most 1.7 seconds late. A message was set aside
   about a second after its last try.
3. **A crash and a timeout repeated only their own message**, 30 seconds later, with one message in a call. A panic counted as an error.
   With more in a call, a crash repeated another message too, which was then done.
4. **A named rule and a named role could send.** A rule and a role that were not named were refused.
5. **A message for one account was refused another account's rows.** Without the field, or with a `*` in it, the method did not run. The waits
   were still set.
6. **`dev`'s function was refused `prod`'s queue**, also with a policy that allowed everything in SQS: the boundary stopped it. The
   deploy roles were refused messages, `prod`'s queues and functions, names and tags of others, and deleting without the tag.
7. **Removing the definition failed the deployment, and both queues kept their messages.** The function was disconnected first. With the definition
   back, the waiting messages were handled. The two steps deleted both queues.
8. **Both queues keep messages for 14 days**, are encrypted, and have the tags. The concurrency limit was set, and the next plan had no change.
9. **Set-aside messages were sent back** as the README says. They had new IDs and all their tries.
10. **The logs had nothing of what was in a message.**

**It found one fault:** the deploy roles could not look for a trigger that was gone, so no queue with a function could be deleted (`ReadGoneMappings`,
above). With that, the environment that was stuck went on by itself, and a trigger deleted by hand was made again.

Not tested: a real 14 days, the default waits of up to an hour, `max_concurrent` under load, a rule on a bus that is not the default one, and a
sender in EventBridge that found the queue by its published address.

## Left for later

- Events from the table (R20). (Alarms, R15, came with DD-47, the delay, R24, with DD-72, and stopping a queue by hand, R25, with DD-73.) Each can be added to a queue that exists.
- Strict order (FIFO queues), an encryption key of your own, and senders in other accounts.
- A way for code to set a message aside at once, without using up its tries.
- One function that serves both a queue and something else, such as a schedule. R23 will need to decide this, as jmail's `jobs` wants it.

## Sources

From AWS's documentation, read on 29 December 2026:

- [Limits on how many run at once](https://docs.aws.amazon.com/lambda/latest/dg/services-sqs-scaling.html)
- [Failures reported one by one](https://docs.aws.amazon.com/lambda/latest/dg/services-sqs-errorhandling.html)
- [Set-aside queues, and how the 14 days count](https://docs.aws.amazon.com/AWSSimpleQueueService/latest/SQSDeveloperGuide/sqs-dead-letter-queues.html)
- [Waits, and their 12-hour limit](https://docs.aws.amazon.com/AWSSimpleQueueService/latest/SQSDeveloperGuide/sqs-visibility-timeout.html)
- [Permissions and tags](https://docs.aws.amazon.com/service-authorization/latest/reference/list_sqs.html)
- [Rules that send to a queue](https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-use-resource-based.html)
- [SQS prices for Sydney](https://pricing.us-east-1.amazonaws.com/offers/v1.0/aws/AWSQueueService/current/ap-southeast-2/index.json), AWS's price list of 10 December 2026
