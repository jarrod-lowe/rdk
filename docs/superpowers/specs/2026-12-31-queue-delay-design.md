# A delay for queues

**Status:** approved on 31 December 2026 (DD-72), and built. Not yet tested in AWS. It adds to the queue kind (`2026-12-29-queue-design.md`), whose
form is that of DD-71.

A queue can make every new message wait, for up to 15 minutes, before its function gets it. The queue names a delay, and a policy says how long that is in
each type of environment. Without one, nothing changes.

## The definition

```yaml
kind: queue
name: summarise
description: Threads that need a new summary
delay_policy: settle
connections:
  enrich:
    - message: { type: SummaryJob }
```

```yaml
kind: policy/queue
name: queues
description: How queues wait and try again
delays:
  settle:
    delay_seconds: { default: 5, prod: 120 }
```

- `delay_seconds` is a whole number from 0 to 900, which is the most that SQS allows.
- **The default policy's delay is 0.** A policy's `defaults` can name another, as for `retry`. It then holds for every queue that names none.
- **It is one delay for the whole queue**, whoever sends the message. For two delays, make two queues. Both can connect to the same function.
- A queue without a function can have a delay too.

## What happens to a message

- **The delay comes once, before the first try.** The waits between tries stay as the `retry_policy` says.
- **A changed delay counts only for messages sent after the change.** Those already in the queue keep the old one.
- **A message sent back from the set-aside queue should wait again**, as SQS treats it as new. The live test is to check this.
- `m.SentAt` is still when the message was sent, so it is earlier than the first try by at least the delay.
- The code of a function that sends can give one message its own delay. SQS then uses that. rdk neither helps with this nor stops it.

## Alarms and the dashboard

- **The alarm for a message that waits counts the delay.** `rdk apply` refuses an `oldest_minutes` that an ordinary message would reach, and adds the
  delay to that sum. With 120 seconds and the default policy, the function's timeout can be up to 139 seconds.
- **The dashboard shows delayed messages as a line of their own**, for queues with a delay. SQS leaves them out of the number of messages that wait.

## What changes in AWS

Only the queue's own setting, `DelaySeconds`. An existing queue is changed in place and keeps its messages. The deploy roles can already do this, so there is no
new `RolesVersion` and no bootstrap. SQS charges nothing extra for a delay.

## Not included

- A delay of more than 15 minutes. AWS suggests EventBridge Scheduler for that.
- A delay for each sender, or for each message, through rdk.

## Sources

AWS's documentation, read on 31 December 2026:

- [Delay queues](https://docs.aws.amazon.com/AWSSimpleQueueService/latest/SQSDeveloperGuide/sqs-delay-queues.html)
- [Delays for one message](https://docs.aws.amazon.com/AWSSimpleQueueService/latest/SQSDeveloperGuide/sqs-message-timers.html)
- [SQS's numbers](https://docs.aws.amazon.com/AWSSimpleQueueService/latest/SQSDeveloperGuide/sqs-available-cloudwatch-metrics.html)
- [Sending set-aside messages back](https://docs.aws.amazon.com/AWSSimpleQueueService/latest/SQSDeveloperGuide/sqs-configure-dead-letter-queue-redrive.html)
