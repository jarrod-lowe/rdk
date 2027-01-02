# Settings for logs and traces

**Status:** approved on 2 January 2027 (DD-90). Both parts are built. The live test of part 1 ran on 2 January 2027, and what it changed is under "Turning traces off, and the lowest level". The live test of part 2 ran on the same day, and what it showed is under "Your own key for logs". B52 in the [backlog](../../backlog.md) has what is left out.

Every function has a connection to its logs and one to its traces, without saying so. A definition names `$logs` or `$traces` only to change something, and two new policies say what holds for the whole project.

## What you write

Most definitions say nothing. These two policies give the defaults for the whole project, by type of environment:

```yaml
kind: policy/logs
name: our-logs
description: How long logs are kept, and what is recorded
logs:
  normal:
    keep_days: { default: 7, prod: 90 }
    lowest_level: { default: debug, prod: info }
  brief:
    keep_days: { default: 7, prod: 30 }
    lowest_level: { default: info, prod: warn }
defaults:
  log: { default: normal }
```

```yaml
kind: policy/traces
name: our-traces
description: Which functions send traces
traces:
  always:
    record: { default: true }
  never:
    record: { default: false }
defaults:
  trace: { default: always }
```

A definition names `$logs` or `$traces` under `connections` when it differs. Like `$output`, each has a list with exactly one entry:

```yaml
kind: lambda
name: import-notes
description: Brings in notes from a file
data_classification: protected
connections:
  $logs:
    - log_policy: brief
      encryption_key: notes-key
  $traces:
    - trace_policy: never
```

- **The order is the one that every setting has:** the entry that the definition names, then this repository's default, then a shared policy's default, then rdk's own.
- **rdk's default policy is what happens today:** logs are kept for 30 days, from `info` up, and traces are recorded. An entry that leaves something out gets rdk's value for it.
- **`keep_days`** takes the numbers that CloudWatch takes, from 1 to 3653. **`lowest_level`** is `debug`, `info`, `warn` or `error`.
- **Both policies can be shared** between repositories, as all policies can.
- **`rdk explain`** shows both connections for every definition that has them, with each value and the file it comes from. The connection graph and the generated README show them too.

## What has logs and traces

| Kind | `$logs` | `lowest_level` | `$traces` |
| --- | --- | --- | --- |
| `lambda` | Yes | Yes | Yes |
| `http-api` | Yes, its access log | No: one line for each call | No: AWS has no traces for this sort of API |
| `stepfunction`, express | Yes | No: it records errors only | No |
| `stepfunction`, standard | No: AWS keeps its history instead |  | No |
| `scheduled-tests` | Yes, what the tests print | No: it is text with no levels, and all of it is kept | No |
| `dynamodb-table` that sends events | Yes, of rdk's function that sends them | No: always `info` | No ([B56](../../backlog.md)) |

- **Anything else is refused.** `$logs` on a bucket, or `$traces` on an API, is an error that says which kinds have one.
- **A level where there are none is no error,** because a policy is for all kinds. `rdk explain` leaves it out there.
- **The function that collects a CDN's numbers** has no definition and holds no data, so it follows the project's default `keep_days`.
- **Custom Terraform** makes its own log groups, and looks after them itself.

## Classification, time limits and keys

Logs and traces have their resource's classification, unless the connection says otherwise. It does so with the fields that other connections have:

```yaml
connections:
  $logs:
    - data_classification: internal
      classification_lowered_from: protected
      classification_reason: Only note IDs and sizes are logged
```

The reason is the statement that somebody checked. rdk doesn't look at what the code logs. The log group's tag, and the `rdk_classification` annotation on traces, then have the new classification.

### Time limits

A classification can have `maximum_trace_retention_days`, beside `maximum_log_retention_days`:

```yaml
kind: policy/data-classification
name: our-data
description: The data that this project handles
classifications:
  protected:
    description: Notes, addresses and logins
    regions: [ap-southeast-2]
    maximum_log_retention_days: 30
    maximum_trace_retention_days: 7
```

AWS keeps traces for 30 days, and nobody can change that. So with 7 here, rdk refuses traces of protected data: nobody can promise less than AWS does without finding out.

- **The finding is `traces_kept_too_long`,** an error by default. Its level can be changed and it can have an exception, as `logs_kept_too_long` can.
- **The ways out** are a `trace_policy` that records nothing, or a lower classification for the traces.
- **Each environment is checked by itself.** Where no traces are recorded, there is nothing to find.
- **An upgrade may not loosen the limit,** as for logs: what `can_become` names may not allow longer traces.
- **Without the field there is no limit,** as now.

### Your own key for logs

`encryption_key` on `$logs` names a `kind: encryption-key`, as a store does.

- **Logs and traces now count for `encryption: own-key`.** A log of such data without a key is the finding `encryption_too_weak`. So is a trace, as X-Ray takes a key of your own only for a whole account and Region. Today rdk makes no finding of either.
- **The key's `allowed_data_classifications` holds** for the classification of the logs.
- **Every key lets CloudWatch Logs in** for all of the project's log groups, as it does EventBridge for its buses. A log group can then leave a key, and its old lines stay readable.
- **No `old_encryption_keys` is needed,** as nothing that rdk makes reads logs. People read them, and need the use of each key that the lines were written with.
- **Old lines are not encrypted again.** They keep the key they have until they expire.
- **A key that is turned off closes the logs too.** AWS doesn't say what becomes of new lines in that time, so the live test had to show it.

**What the live test showed,** on 2 January 2027:

- **While a key is off, AWS hides the lines under it, and gives no error.** `filter-log-events` only returns fewer lines. It took 9 minutes to take effect.
- **Lines that are written meanwhile are kept,** and can be read once the key is on again. The key was off for 11 minutes. What happens over days wasn't tried.
- **The function keeps working** while the key is off.
- **The old lines stay readable** after a log leaves a key or gets another, while the old key is there. A log changes its key in place.
- **AWS refuses the key** for a log group of another project or another environment.
- **No permissions have to change.** The apply role gave, changed and removed the keys, and deleted everything, the keys too. A function needs no use of the key in its role.

## Turning traces off, and the lowest level

**`record: false` has to mean that no trace is stored,** whatever the code does. AWS's own switch isn't enough, since code can still send traces when it is off. So rdk does three things: it turns AWS's tracing off, has its own code in the function record nothing, and denies the function's role to send traces. Every environment still has the same resources, and only values differ (DD-9).

The function's `trace_id` stays in its log lines. Nothing can be found with it in X-Ray.

**rdk's own logger goes by `lowest_level`,** so lines below it are never written. AWS's setting on the function is `DEBUG` with `debug`, and otherwise always `INFO`. Three things follow, which the README says:

- **At `warn` and `error`, only what goes through `slog` or `log` is filtered.** JSON or text that other code writes by itself stays. Except at `debug`, AWS drops the JSON of another logger that has a `level` below `info`.
- **An alarm on a log line goes quiet** if the line is below the level. rdk can't see which level your code logs it at.
- **Lambda's own start and report lines stay,** at every level. They have the run times and memory use.

**What the live test showed:** when a Go program crashes outright, it prints plain text with no level, and AWS drops that text at `warn` and above. The first design gave AWS's setting the level itself. So rdk now sets it in its own logger only, as this design said it then would.

## Upgrading a project

`log_retention_days` goes from `lambda` and `http-api`, and from the defaults of `policy/lambda` and `policy/http-api`. Its place is a `policy/logs`.

- **`rdk apply` refuses the old field,** and says what to write instead. Nothing is deployed until the edit is made, so no logs are lost by an upgrade that changes the time unseen.
- **Functions and APIs now share one default.** A project that had a different time for each makes two entries, and its APIs name theirs.
- **Express step functions and tables that send events** follow the default too, where they always had 30 days. If yours is shorter, the next deployment deletes their older lines. The plan in the pull request warns of that, as it does for functions.
- **A project that never set a time** has nothing to do.
- **The version goes to 0.6,** which the move of a queue's function already asks for. This should be in the same release, so that people edit once.

jmail-core and jmail-web don't use `log_retention_days` today.

## How it is built and tested

It takes two pull requests, each with its own live test:

1. **The connections and policies:** `$logs`, `$traces`, both policies, classifications, the limit for traces, the lowest level, and the end of `log_retention_days`.
2. **Your own key for logs,** and the findings for `own-key`.

**Permissions:** the apply role may already do anything to the project's own log groups, and read its keys. So I expect no change to the roles and no new bootstrap, which the live tests have confirmed.

**What the live tests have to show,** with the real plan and apply roles:

- each time and level is in place in AWS, and a changed policy changes them
- a line below the level isn't written, and the text of a crash is
- a function with `record: false` can't send a trace, even from code that tries
- a log group gets a key, changes to another and loses it again, and its old lines stay readable
- a function can write to a log group with a key, and whether its role needs the use of that key
- all of it can be deleted by the apply role

Before each test I'll ask for your approval, with a price. A key costs US$1 a month, and the earlier key test came to US$0.48 in all.

## Left out

These stay in the backlog:

- **Hiding personal data in logs.** AWS keeps the original, and whoever has the permission can read it. So it would be no reason for a lower classification.
- **Sending logs elsewhere.** It would be a setting of the same `$logs` connection.
- **The share of calls traced.** AWS says that it can't be set for a function. It would be a setting in `policy/traces`.
- **Your own key for traces.** It is one setting for an account and Region, which several projects can share.
- **Which fields traces may have** ([B12](../../backlog.md)).
- **A limit on the history of a standard step function.** AWS keeps it for 90 days, and it can hold what each step got and gave. rdk doesn't compare that with any limit today. It is the same gap as the one for traces, and isn't in the backlog yet.

## Sources

Read on 1 January 2027. None of it was tried in an account.

- [Lambda's log levels](https://docs.aws.amazon.com/lambda/latest/dg/monitoring-cloudwatchlogs-log-level.html)
- [Lambda and X-Ray](https://docs.aws.amazon.com/lambda/latest/dg/services-xray.html)
- [X-Ray's quotas](https://docs.aws.amazon.com/general/latest/gr/xray.html), with the 30 days
- [X-Ray's encryption setting](https://docs.aws.amazon.com/xray/latest/api/API_PutEncryptionConfig.html)
- [Keys for log groups](https://docs.aws.amazon.com/AmazonCloudWatch/latest/logs/encrypt-log-data-kms.html)
- [The times CloudWatch takes](https://docs.aws.amazon.com/AmazonCloudWatchLogs/latest/APIReference/API_PutRetentionPolicy.html)
- [Masking in logs](https://docs.aws.amazon.com/AmazonCloudWatch/latest/logs/mask-sensitive-log-data.html)

## What the build added to this

- **The log of `scheduled-tests`** was not in the approved table, as it had been missed. It follows the same rules (the user's: how long logs are kept is for everything that has logs), and is in the table now.
- **Every function gets two more variables of rdk's,** `RDK_LOWEST_LEVEL` and `RDK_RECORD_TRACES`, which take up to 43 of the 4,096 bytes for variables. They are there in every environment, whatever the policy says (DD-9).
- **Every function's role gets a policy called `traces`.** It allows what the role could do already, or denies `xray:Put*`.
- **What Go's `log` package writes counts as `info`,** as it has no level. So it isn't written at `warn` or above, and that includes the last words of `log.Fatal`.
- **What is said of traces that nothing records is no error,** as one environment can record them and another not.
- **The key of a log is only named on `$logs`,** and not in a `policy/logs`.
- **One exception for `encryption_too_weak`** is for what a definition stores, its log and its traces together, as it is one finding.
- **The function that collects a CDN's numbers** has no key, and is no finding.
