# A dashboard

**Status:** approved on 30 December 2026 (DD-62), and built. A live test passed. It builds on alarms (`2026-12-29-alarm-design.md`).

`kind: dashboard` makes one page in the CloudWatch console that says how the project is doing: which alarms are on, and graphs of what it is made of.

```yaml
kind: dashboard
name: health
description: Whether the project is well
```

There are no other fields. rdk decides what is on the page, as it does for the alarms.

- **A project can have one.** `rdk apply` refuses a second (`dashboard-second`), as it would be the same page. It also refuses one in a project that has nothing to
  show (`dashboard-empty`).
- **Every environment has the page** (DD-9), under a name such as `jmail-core-prod-health`.
- **The name has to be free in the whole account**, as a dashboard has no Region. So `rdk apply` finds two environments whose names would clash, also when
  their Regions differ.
- **One that exists already is never taken over.** AWS makes and changes a dashboard by the same call, so Terraform would replace it without a word. The pipeline
  asks AWS first (`check-dashboards.sh`): in the plan of a pull request, and in the plan right before an apply. If there is one that Terraform's state does not have,
  it stops with nothing changed, and says to find out whose it is. It stops too if AWS does not answer, or refuses to. It looks only at the dashboard of `kind: dashboard`,
  also when that gets a new name. One that somebody makes between the check and the apply is still replaced.

## The page

A row is there only if the project has such a thing. Each graph answers one question, with a line for each thing, called by the name in its definition.

| Row | What it shows |
| --- | --- |
| Heading | The project, the environment, and that the next deployment undoes a change made in the console |
| Alarms | Every alarm of the project, with those of `kind: alarms`. Those that are on come first |
| CDNs | Visits, and answers in the 500s and in the 400s, in percent. Added since, by DD-65 |
| APIs | Calls, answers in the 500s, and the time to answer |
| Functions | Runs, failures, runs refused as too many were going, and the time taken |
| Queues | Messages that wait, with a line of its own for those that are delayed (DD-72), the age of the oldest, and messages that were set aside |
| Tables | Reads and writes, and those refused for lack of capacity. Two lines for each table |

- **It opens on the last 24 hours.** The console can show other times.
- **The times are those that 95% are faster than** (p95). An average hides a slow few.
- **Names and numbers only.** No part of it shows a log.
- **A count, or a percentage, is 0 where AWS has no number**, so that a single failure is a line that goes up. A time has a dot there, as 0 would be wrong.
- **An alarm widget takes 100 alarms**, so more alarms get another widget.
- **Not shown:** buckets, user pools, AI models and modules of your own (`kind: terraform`). `live-updates` have
  their alarm and no graph.

## How it works

- **The module of each kind says what belongs on the page**, in its output `dashboard`: the ARNs of its alarms, and its lines, each for a graph that it names. So
  what a kind makes and what is shown of it are in one place, and go together.
- **The dashboard's module only arranges them.** The graphs, their titles, their order and what is worked out of the numbers are there and nowhere else.
- **A kind that has something to show says so** (`kind.Shown`), and rdk gives its output to the dashboard. A later kind adds itself, and no other changes. If it
  needs a graph of its own, that is a line in the dashboard's module.
- **Each line has its own Region**, as CloudFront's numbers are only in `us-east-1`.
- **A test over every kind** checks that each alarm in a module is in its output, that each kind with alarms is shown, and that each line is for a graph that
  there is. Terraform's plan stops at an unknown graph too.
- **Terraform makes the dashboard last and deletes it first**, as it refers to all the others. A test with the real provider and an imitation of AWS adds and
  removes a queue.
- **A project without a dashboard** has the new outputs in the modules it uses, and nothing else.

## What the deploy roles may do

| Role | May | May not |
| --- | --- | --- |
| Plan role | Read this environment's dashboards, by their names | List the account's dashboards |
| Apply role | Also write and delete them | Touch those of another project or environment |

The provider that rdk uses gives a dashboard no tags, so the name holds it. If it has rdk's tags all the same, they have to be this project's and environment's.
Every environment needs a new bootstrap (`RolesVersion` 25). The sizes, at the longest names:

| Policy | Now | IAM's limit |
| --- | --- | --- |
| The apply role's inline policies | 7,603, as before | 10,240 |
| `DeployPolicy` | 5,824 (was 5,368) | 6,144 |
| The policy for reading | As before | 6,144 |
| `roles.yaml` | 41,969 bytes (was 44,740, with more indentation), without a repository's own statements | 51,200 |

## Cost

US$3 a month for each dashboard, by the hour, so for each environment. The first three in an AWS organisation are free if each has at most 50 metrics. About 8
functions, 4 queues with a function, an API and a table make 51.

## Tested in AWS

On 30 December 2026, with two environments in one account, deployed with rdk's own roles:

- **The deploy roles can make, change, read and delete the page.** Each was refused another project's and the other environment's, and may not list the account's.
- **A dashboard made by hand under the same name stopped the deployment**, and was left as it was.
- **Failures made on purpose show up.** A crash and an answer in the 500s set off their alarms after 89 seconds, and a message that was set aside after 272. The
  graphs had the same numbers as AWS gives for each line.
- **The page followed a queue** that was added and then removed. A second plan was empty each time.
- **A count with no number was a gap**, and one failure a dot that was hardly visible. So counts are now 0 there.

**Not tested:** GitHub's pipeline, a page with more than 100 alarms, and a line from another Region.

## Left for later

- A `cdn` on the page, with its alarms (W17). Done since, in `2026-12-31-cdn-alarm-design.md` (DD-65).
- A link to the page in the message of each alarm.
- Graphs of the project's own, such as what AI models cost.
- One page for several projects.

## Sources

From AWS's documentation, read on 30 December 2026:

- [What a dashboard's body can have](https://docs.aws.amazon.com/AmazonCloudWatch/latest/monitoring/CloudWatch-Dashboard-Body-Structure.html)
- [The name of a dashboard](https://docs.aws.amazon.com/AmazonCloudWatch/latest/APIReference/API_PutDashboard.html)
- [Permissions of CloudWatch](https://docs.aws.amazon.com/service-authorization/latest/reference/list_amazoncloudwatch.html)
