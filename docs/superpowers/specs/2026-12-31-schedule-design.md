# The schedule kind

**Status:** approved on 31 December 2026 (DD-70), and built. It passed its live test in AWS on the same day: the results are at the end. It builds on
the connection of a queue to its function (DD-71), policies (`2026-12-27-policies-design.md`) and alarms (DD-47).

A kind, `schedule`, starts functions and sends messages to queues at set times, with Amazon EventBridge Scheduler.

## The definition

```yaml
kind: schedule
name: daily-sweep
description: Finds anything that was missed
time: "03:30"
time_zone: Pacific/Auckland
connections:
  jobs:                            # a queue
    - message: { task: daily-sweep, due: "${due_at}" }
```

| Field | Default | What it is |
| --- | --- | --- |
| `time` | None | A time of the day, as `HH:MM`, quoted or not. A schedule has this or `every` |
| `time_zone` | Needed with `time` | A place in the IANA time zone database, or `UTC` |
| `days` | Every day | Days of the week |
| `days_of_month` | None | Numbers from 1 to 28, or `[last]`. Not with `days` |
| `every` | None | `15 minutes`, `6 hours`: minutes that divide an hour, or hours that divide a day. It counts from midnight UTC |
| `enabled` | `true` | Whether AWS starts anything. It can differ by type of environment |
| `alarm_policy` | The default policy's | A name in a `policy/schedule`, which has `errors` |

- **Each connection is started separately.** A start can be up to a minute late, and in rare cases one comes twice.
- **`last` and numbers do not go together.** AWS's documentation shows `L` alone in that place of a cron expression, and says nothing of a mix. Two schedules do the same.
- **`every` becomes a cron expression in UTC**, and not a rate, which would count from when the schedule was made.

## When the clocks change

AWS does not run a schedule at a time that the clocks skip, and says so nowhere. A time that comes twice runs once. So `rdk apply` looks at each day on
which the schedule runs, for ten years from 2027. If the day does not have the time, it refuses the definition, with the first such date and the nearest
times before and after that work.

| Definition | What rdk says |
| --- | --- |
| Auckland, 02:30, every day | Refused: 26 September 2027. 01:59 or earlier and 03:00 or later work |
| Auckland, 02:30, Mondays | Fine, as the clocks there change on Sundays |
| Santiago, 00:00, every day | Refused, as the clocks there change at midnight |
| Lord Howe, 02:15, every day | Refused, as the clocks there go forward by half an hour |
| Brisbane, 02:30, every day | Fine, as there is no summer time |

- **The years are a constant**, and not counted from today. The same definition gets the same answer on any day (DD-1).
- **rdk reads the time zones from a copy of its own**, `internal/kind/schedule/zoneinfo/zoneinfo.zip`, which Go comes with. `time.LoadLocation` looks for the
  computer's own copy first, and at `time/tzdata` only when there is none.
- **Only names of places, and `UTC`.** `Etc/GMT+12`, `EST`, `NZ` and `+13:00` are refused. For a name that is misspelt the hint has the nearest.

## What starts

### A queue

`message` is any mapping. It is sent as JSON.

- **`${due_at}` becomes the time at which the run was due**, such as `2027-01-01T14:30:00Z`. AWS fills it in, by its keyword `<aws.scheduler.scheduled-time>`.
- Any other `${…}` is refused, and so is a text that looks like one of AWS's keywords, as AWS would replace it.
- **rdk cannot check that the message fits the Go type of the queue's messages.** One that does not fit is set aside with an alarm, and is not lost.

### A function

```yaml
connections:
  nightly: [{}]
```

```go
func (h *Handler) DailySweep(ctx context.Context, run schedule.Run) error
```

- **The method has the schedule's name.** One function can serve several schedules, but not a schedule and a queue, an API or live updates. If it has a queue,
  the schedule sends to that.
- `run.DueAt` is when the run was due. It is the same each time that the same run is tried.
- **After an error AWS tries twice more**, one and then two minutes later. Then the run is lost, and the function's own alarm goes off. A panic does the same.
- **`rdk apply` warns of each**: "daily-sweep" starts the function "nightly" directly: a run that fails three times is lost. To keep it, connect the schedule to a queue, and the queue to
  the function.
- `limits` are refused, as there is no caller whose things they could be about.

### How the offer works

A queue offers `profile: send` to a function, and a policy to a module. A schedule takes none of those: AWS sends for it, and it needs one message. So an
offer can now depend on who connects:

- A consumer says what it can take (`Capabilities`). A schedule has `offer.SendsMessage`.
- A target may have several offers (`kind.ManyOffers`, which event buses have too), and the consumer gets the first one that asks for nothing it lacks. A queue gives a consumer with `SendsMessage` one field, `message`, which is needed, and no profiles.
- Everything else goes on as before: the parser checks the field, `rdk explain` and the README show the connection, and the queue's `Effects` say what the role may do, `sqs:SendMessage` alone.

A function makes the offer that the caller chooses (`kind.FunctionConnector`), as for a queue (DD-71). A schedule has nothing to set there.

## In AWS

For each definition in each environment:

- **One schedule group.** It has the tags, and AWS counts by group.
- **One schedule for each connection**, named `<project>-<environment>-<schedule>-<target>`, of 64 characters at most. The flexible time window is off.
- **One role**, which can start those functions and send to those queues, and nothing else. It trusts `scheduler.amazonaws.com` for this account (`aws:SourceAccount`) and this group (`aws:SourceArn`).
- **One alarm**, on `TargetErrorCount` of the group: one in 5 minutes, or what a `policy/schedule` says.

**If AWS cannot start something**, it keeps trying for 24 hours, up to 185 times, when the reason can pass. Those are its own defaults, and the Terraform states them. **If the role may not start it, AWS drops the run at once, without another try** (measured: `InvocationDroppedCount` was the same as `TargetErrorCount` in each minute). rdk's own deployments give the role what it needs, so this takes a change by hand. The alarm goes off at the first failure. What the function then
does is not counted there, as AWS only hands it the run.

The [dashboard](2026-12-30-dashboard-design.md) shows the starts that AWS tried, and those that failed.

`enabled: false` makes everything, and starts nothing. A schedule that someone switches off in the console is on again after the next deployment.

## Permissions

Every environment needs a new bootstrap (`RolesVersion` 39).

| Role | Gets | Never |
| --- | --- | --- |
| Plan role | Reads the schedules, groups and tags with the environment's names | Changes them |
| Apply role | Also makes, changes and deletes them, and gives a role of this environment to the Scheduler | Makes a group without the project's tags |

They are in `EventsPolicy`, beside those for event buses (DD-64). A group is held by its name and its tags. **A schedule has no tags of its own**, and its ARN has the group's name. That name
holds it, and so do the group's tags, which AWS shows to the policy for all four actions on a schedule (measured). A new or changed tag can take some seconds to count, and not the same time for each action.
The policy says "if exists", so a new group's schedules can be made at once.

AWS limits how long the policies may be. At the longest names that rdk allows:

| Policy | Characters | Before | AWS's limit |
| --- | --- | --- | --- |
| Events | 3,238 | 2,252 | 6,144 |
| The apply role's inline policies | 9,568 | 9,542 | 10,240 |
| The plan role's inline policies | 4,683 | 4,408 | 10,240 |

The other policies did not change. `roles.yaml` has 52,458 bytes without a repository's own statements, where it had 50,883. It goes through the state bucket, where
CloudFormation takes 1 MB (DD-68).

## Cost

The alarm is US$0.10 a month for each definition in each environment. The first 14 million starts in a month are free.

## Left for later

Event buses as targets, cron expressions, days 29 to 31, particular months, times that come once, and pausing by hand that a deployment does not undo. They are in the
[backlog](../../backlog.md#b24-schedules-what-is-left).

## What the live test showed

On 31 December 2026, in Sydney, with two environments and Terraform as the real deploy roles. All of these passed:

1. A schedule for a few minutes ahead, in New Zealand time, runs on time, and `${due_at}` has the right time in UTC. Runs started 6 to 45 seconds after they were due, and in 13 minutes of one each minute none was missed.
2. A run that fails through a queue is tried again and set aside, with an alarm.
3. A run that fails in a function is tried three times, and the function's alarm goes off.
4. A target that cannot be reached sets off the schedule's alarm, about 2 minutes after the role lost its permission. Those runs were lost, as above. The alarm ended 17 minutes after it went off.
5. `enabled: false` in one environment starts nothing there.
6. The real deploy roles can make, change and delete all of it, and are refused another environment's. A plan role reads and changes nothing.
7. The first deployment works at the first try, though the role is new when the schedule is made.

A real change of the clocks cannot be shown before 4 April 2027, when New Zealand's summer time ends.
