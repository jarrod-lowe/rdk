# Alarms

**Status:** approved on 30 December 2026 (DD-47), and built. Its live test passed the same day. It builds on policies
(`2026-12-27-policies-design.md`), queues (`2026-12-29-queue-design.md`) and HTTP APIs (`2026-12-29-http-api-design.md`).

**Superseded in part by DD-58:** rdk makes no topic `rdk-alarms` any more. Each environment names its own, and `rdk apply` stops if one is missing. The
points about `rdk-alarms` below, and `RolesVersion` 13, are how it was, and so is what the live test showed of them.

rdk makes alarms for every queue, function and API by itself, and sends them to one SNS topic for each environment. Users add alarms of their
own with `kind: alarms`.

## The alarms that rdk makes

| For | Goes off when | Default |
| --- | --- | --- |
| Queue with a function | A message is in its set-aside queue | 1 message |
| Queue with a function | A message has waited too long to be handled | 15 minutes |
| API | It gives answers in the 500s | 1 in 5 minutes |
| Function | It crashes, runs out of time or returns an error to AWS | 1 in 5 minutes |
| CDN (since DD-65) | It gives answers in the 500s | 5 within 5 minutes |

*(Since DD-73 a queue with a function has a third, for a queue that is stopped: `2026-12-31-stopped-queue-design.md`.)*

- **A failure behind an API or a queue isn't an error of the function to AWS**, because rdk's code catches it. The API's alarm and the set-aside
  alarm report those.
- **A message that fails, and works on a later try, sends nothing.** A crash does.
- **A queue without a function has no alarms**, as nothing handles its messages.
- **The names say what and where**, such as `jmail-core-prod-index-set-aside`. The naming policy makes them, and `rdk apply` refuses two that are equal.
- **The alarms of a kind are in its own module**, so they come and go with what they are about. A module of the user's own (`kind: terraform`) gets none.
- **The two alarms of a queue go off at the first bad minute, and are over after five good ones.** Looking at a message in the set-aside
  queue hides it for a moment, which would else end the alarm and set it off again.
- **No numbers count as nothing wrong**, as a function that is not called gives none. The alarm for set-aside messages is the exception: it stays as it
  is. SQS gives no numbers for a queue that nothing touches, and the messages are still there. What empties the queue makes SQS give numbers again.

## Other limits

A policy gives limits a name, as it does for sizes, and a definition asks for one with `alarm_policy`:

```yaml
kind: policy/queue
name: queues
description: What each limit means
alarms:
  relaxed:
    set_aside: { default: 1 }
    oldest_minutes: { default: 60, prod: 30 }
defaults:
  alarm: { default: relaxed }
```

- In a `policy/lambda` and a `policy/http-api` the limit is `errors`, how many in 5 minutes.
- **An alarm can't be removed, but its limit can be raised.**
- **`rdk apply` refuses an `oldest_minutes` that an ordinary message would reach.** AWS counts a message's age until it has been tried three times. So
  the limit has to be longer than the first two waits and three runs of the function, at its full timeout. With the default waits and 15 minutes, a
  `timeout_seconds` of 180 or more is refused.
- After a crash or a timeout a message comes back after 6 times the timeout. The check doesn't count that, as such a message sets off an alarm anyway.

## Alarms of your own

```yaml
kind: alarms
name: spending
description: Says when the AI costs more than planned
logs:
  ai-month:
    description: AI spending so far this month, in US$
    function: enrich
    message: monthly AI spending
    field: cost_usd
    highest_over: { default: 5, prod: 20 }
    within: day
  sign-in-refused:
    description: Many refused sign-ins
    function: api
    message: sign-in refused
    count_over: 50
    within: hour
```

A project can have several of these. Each entry makes a metric filter on the log of one function, and an alarm on its number.

| Limit | Goes off when |
| --- | --- |
| `count_over` | There are more such lines than this |
| `total_over` | The numbers in `field` add up to more than this |
| `highest_over` | The highest number in `field` is more than this |

- **`hour` and `day` are the last 60 minutes and 24 hours**, always moving, and not a calendar day.
- **Such an alarm is over once the hour or day has passed and the function has logged another line.** Without a newer number, AWS keeps to the last one
  that it has, so the filter gives a 0 for each minute with other lines only. While a function logs nothing at all, the alarm stays on for longer.
- **A month is too long for AWS**, which looks back 7 days at most. So jmail logs its running total, and `highest_over` watches that.
- **`message` is the whole message of a line.** rdk can't check that the code logs it. The README says to log it once, and to look for the number in AWS.
- **`message` and `field` can't have what means something in a filter pattern**, such as a quote or a `*`.
- **A limit can't be negative.** A fraction needs quotes, as in other fields.
- **The limits are in the definition, by type of environment**, and not in a policy. This widens DD-38, as such a limit means something for one alarm only.
- **The alarm sends names and numbers only**, and never a line of the log.

## Where alarms go

- **A topic of your own** is `alarm_topic` of an environment in the deployment file:
  `prod: { region: ap-southeast-2, alarm_topic: "arn:aws:sns:ap-southeast-2:111111111111:on-call" }`. It is in the environment's Region, and can be
  in another account. Its owner has to let CloudWatch in this account publish. If it is encrypted, it needs a key of its owner's, as AWS's default key for SNS
  doesn't work with alarms.
- *(Superseded by DD-58.)* **Otherwise it is `rdk-alarms`**, which `bootstrap.sh` makes. CloudWatch may send to it for alarms of the same account only. There is one for each account and Region, which every rdk project there shares, so people
  subscribe once.
- *(Superseded by DD-58.)* **The topic is in a CloudFormation stack of its own**, so an older rdk in another repository can't remove it. If the stack is deleted, the topic and its
  subscribers stay, and `bootstrap.sh` takes the topic into a new stack.
- **No deployment can change the topic, or see who subscribes.** The README has the commands to subscribe by email. They also stop anyone who gets a forwarded alarm
  from ending the subscription with the link in it.
- **The pipeline looks at the topic before each deployment**, and sees how many subscribers it has, not who. If `rdk-alarms` is missing, the deployment fails, and a plan warns. *(Since DD-58 a missing topic is only a warning.)* If nobody
  subscribes, both warn. If it may not look at a topic of your own, it says that it couldn't check.

## What you are sent

- **One message when an alarm goes off, and one when it is over.** Nothing new while it stays on: later set-aside messages are covered by the first alarm, until that
  queue is empty.
- **A new alarm should also send one "OK"** when it is first made, or for set-aside messages when SQS first gives a number for that queue. That is about 15 messages for each environment of jmail.
- **`policy/alarms` can stop the messages** by type of environment: `send: { default: true, dev: false }`. The alarms still show in AWS.

## Permissions

Every environment needs a new bootstrap (`RolesVersion` 13).

| Role | Gets | Never |
| --- | --- | --- |
| Plan role | Reads the project's alarms, and the settings of `rdk-alarms` | Reads who subscribes |
| Apply role | Also makes, changes, tags and deletes the project's alarms, and only ones that send to SNS | Changes a topic, or subscribes |
| Functions | Nothing new | |

- **AWS doesn't count the tags of a new alarm** (measured for DD-23). So making one is held by the project's name, and changing one also by the tags, if it has any.
- *(Superseded by DD-58: it may ask about the topic that the environment names.)* **A role may ask about `rdk-alarms` only.** So the check of a topic of your own ends in a notice, unless its owner lets the deploy roles read it.
- **The gap:** merged Terraform could point an alarm at another topic in the account. Reviewing the pull request is what guards against it.

## Cost

In Sydney an alarm costs US$0.10 a month, and an alarm on a log up to US$0.30 more for its number. **For jmail that is about US$3 a month**, for about 15 alarms in each of
test and prod. The alarm on AI spending adds up to US$0.40 for each environment. The first 1,000 emails a month are free.

## The live test

Done on 30 December 2026, with one environment, in an account for tests. The real deploy roles deployed, changed and deleted everything.

**What it showed:**

- **Each default alarm goes off for a real failure, and says when it is over:** a set-aside message, one that waits, a crash, and an API's 500. The
  messages came 1.5 to 4.5 minutes after the failure. A crash and a 500 were over after about 17 minutes, though the limit is for 5, as AWS keeps
  to its last number for a while.
- **Alarms on a log go off** for a count, a total and a highest number, within a minute.
- **An ordinary retry sets nothing off.** An error of the code behind an API doesn't set off the function's own alarm.
- **An email arrives, and another one did after two more deployments**, which changed and deleted alarms. The number of subscribers stayed as it was.
- **The alarm for set-aside messages stayed on** for the 42 minutes that nobody touched the queue, and was over 6.5 minutes after the message was moved
  back. SQS gave a number each minute all that time.
- **Each new alarm sent one "OK"**, within a few minutes, also the one for set-aside messages.
- **The deploy roles are refused** the topic's subscribers, any change to the topic, another project's alarms, and alarms that stop a server or run a
  function, also as an action for "over" or "no numbers".
- **The pipeline** stops for older roles and for a missing topic, and warns while nobody subscribes. A new subscriber shows in its count after about
  half a minute.
- **The topic and its subscribers stay when the topic's stack is deleted**, and `bootstrap.sh` takes the topic into a new stack.

**What it found:** an alarm on the last hour was still on after 67 minutes, as nothing had been logged since. That is why the filter gives a 0
now. Two alarms on made-up numbers, one with a later 0, showed the difference: with it the alarm was over as the hour ended, and without it the
alarm was still on 11 minutes later, when the test stopped.

**Not tested:** a window of a day, a topic in another account, what happens when SQS gives no more numbers for a set-aside queue (after 6
hours, by AWS's documentation), a deployment through GitHub, and OpenTofu.

## Left for later

- Different places for urgent and other alarms. An alarm could then name where it goes.
- Where alarms go, as a matter of policy. It is in the backlog.
- Reminders while an alarm stays on.
- Alarms on the delivery of events (R17 to R20), tests in production and canary deployments. Each kind can add its own.
- A dashboard (R26). Done since, in DD-62.
- A generated Go function that writes the line of the log.
- Alarms for a CDN, whose numbers are in another Region. Done since, in `2026-12-31-cdn-alarm-design.md` (DD-65).

## Sources

From AWS's documentation, read on 29 and 30 December 2026:

- [What an alarm sends, and when](https://docs.aws.amazon.com/AmazonCloudWatch/latest/monitoring/alarm-actions.html)
- [The limits of an alarm](https://docs.aws.amazon.com/AmazonCloudWatch/latest/APIReference/API_PutMetricAlarm.html)
- [The metrics of SQS](https://docs.aws.amazon.com/AWSSimpleQueueService/latest/SQSDeveloperGuide/sqs-available-cloudwatch-metrics.html)
- [The metrics of HTTP APIs](https://docs.aws.amazon.com/apigateway/latest/developerguide/http-api-metrics.html)
- [Alarms and an encrypted topic](https://repost.aws/knowledge-center/cloudwatch-configure-alarm-sns)
- [Permissions of SNS](https://docs.aws.amazon.com/service-authorization/latest/reference/list_sns.html)
