# Stopping a queue by hand

**Status:** approved on 31 December 2026 (DD-73), built, and tested in AWS the same day. It adds to the queue kind (`2026-12-29-queue-design.md`) and to the alarms that rdk makes
(`2026-12-29-alarm-design.md`).

An administrator can stop a queue, so that its messages wait and its function gets none. It stays stopped until somebody starts it, and rdk shows that it is stopped.

## The switch

**It is AWS's own switch, on the trigger that gives the function its messages.** The Lambda console has it, and so has the AWS CLI
(`update-event-source-mapping`, with `--no-enabled` or `--enabled`). rdk has no field and no script for it. The README has the steps.

- **Deployments leave it.** rdk makes the trigger switched on, and Terraform ignores that setting afterwards. The trigger's other settings still change: the provider sends the switch
  only if that changed (read in the source of version 6.75.0, and tested against a fake).
- **The function may get messages for about 2 minutes more** (measured).
- **No tries are used up** while a message waits. SQS still deletes each message 14 days after it was sent.
- **A new trigger is switched on, and starts the queue again.** That happens if the queue is renamed, if its connection to the function is taken away and
  put back, or if somebody deletes the trigger.
- **Only queues have this.** The next deployment switches on any other trigger that rdk makes, such as those of a table's relay.

## The alarm

Each queue with a function gets a third alarm, whose name ends in `-stopped`.

| | |
| --- | --- |
| What it counts | How often something asked for messages: `NumberOfEmptyReceives` and `NumberOfMessagesReceived` of SQS, added up for each minute |
| Goes off | When that is 0 in every one of N minutes in a row |
| N | 10, or the function's timeout in whole minutes and 5 more, if that is longer. At the longest timeout, 15 minutes, that is 20 |
| Is over | After a minute in which something asked |
| With no numbers | It stays as it is |

- **Why the timeout counts:** when every copy of the function is busy, at `max_concurrent`, Lambda may not ask for messages until a run ends.
- **Why it stays as it is without numbers:** a new queue has none yet, and must not set it off. SQS reports 0 for a stopped queue, and may stop reporting after a long quiet
  time, when the queue is still stopped.
- **N is well inside CloudWatch's limit:** an alarm by the minute can look back at most a day.
- **It has no limit in a policy,** as rdk works the time out. Where it goes, and whether it sends messages, is as for the other alarms.
- **Its text** says what is wrong, that the messages wait and are deleted after 14 days, and where to look. The alarm for a message that waits too long now says that the queue may be
  stopped. The dashboard shows the new alarm with the others.
- **There is no second alarm** before SQS deletes messages that wait (the owner's choice).
- **A queue that gets a function later may set it off once,** for a few minutes. If the queue was in use without one, SQS may have reported 0 for the minutes before, and
  the new alarm looks back at them (from AWS's documentation, not tried).
- **It counts whoever asks.** While somebody polls the queue in the SQS console, the alarm does not go off, or is over.

## The plan

The comment on a pull request names each stopped queue, also if nothing changes:

> The queue `summaries` is stopped: its trigger is switched off in AWS. This deployment leaves it so.

If the plan deletes or replaces that trigger, it is a warning instead, and says that a new trigger is switched on. This is for queues of rdk's own module only. When a
definition is gone, or now of another kind, the plan does not say what it was: the script takes it for a queue if it also had a set-aside queue, and nothing that rdk does not make.

## Permissions

**No change, and no new bootstrap.** The deploy roles may make and read alarms whose names begin with the project's and the environment's. The administrator uses rights of their own.

## Cost

US$0.20 a month for each queue and environment, in Sydney: the alarm looks at two metrics, at US$0.10 each.

## What this rests on

From the metrics of earlier live tests:

- **A queue with a working trigger was asked in every minute:** five queues, for 50 to 81 minutes each.
- **With the trigger off, SQS reported the numbers as 0,** for 12 minutes and for 6.

## The live test

Two environments in one account on 31 December 2026, with made-up messages. Terraform ran as the real deploy roles, from a computer and not through GitHub Actions.

1. **A stopped queue stayed stopped through two deployments.** The first changed the function's code and `max_concurrent`, and both changes arrived. The second changed nothing. Five
   messages waited all the time, and the trigger never asked for one.
2. **The alarm went on about 13 minutes after the switch,** and was over about 2 minutes after the queue was started. It went on once, and ended once.
3. **The five messages were handled within 25 seconds of the start,** once each, at their first try.
4. **A new and idle queue did not set it off** in the 16 minutes that were looked at, nor did any other queue in the whole test.
5. **A busy queue shows why the timeout counts.** With two runs of 3 to 4 minutes at a time, the most that `max_concurrent` allowed, nothing asked for messages for up to 3 minutes in a
   row. The alarm, at 11 minutes, stayed off.
6. **The plan's comment had the line** while the queue was stopped, also beside "No changes.", and not after the start.
7. **The dashboard listed the new alarms,** and the deploy roles could make and delete them, with no change to their permissions.

Not tested: a queue in use that gets a function later, a trigger that a deployment replaces while it is switched off, and hours of quiet, after which SQS may stop reporting.

## Sources

- [The metrics of SQS](https://docs.aws.amazon.com/AWSSimpleQueueService/latest/SQSDeveloperGuide/sqs-available-cloudwatch-metrics.html)
- [Lambda with SQS](https://docs.aws.amazon.com/lambda/latest/dg/with-sqs.html)
- [How alarms treat missing data](https://docs.aws.amazon.com/AmazonCloudWatch/latest/monitoring/alarms-and-missing-data.html)
