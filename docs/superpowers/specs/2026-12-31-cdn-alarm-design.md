# An alarm and graphs for a CDN

**Status:** approved on 31 December 2026 (DD-65), and built. Its live test passed the same day. It
builds on alarms (`2026-12-29-alarm-design.md`), CDNs (`2026-12-30-cdn-design.md`) and the dashboard (`2026-12-30-dashboard-design.md`).

Every `cdn` gets an alarm, with nothing to write: it goes off at 5 or more answers in the 500s within 5 minutes. The dashboard gets a row for CDNs.

- **It goes where the other alarms go**, to the environment's `alarm_topic`. Nobody names a second topic. `rdk apply` stops if there is none, and `policy/alarms` can stop
  the messages, as for the other alarms.
- **5, and not 1 as for an API.** A CDN has many more visits, so one failure says less.
- **Answers in the 400s set nothing off.** Anyone can ask for a path that is not there. They are a graph only.

A policy gives another limit a name, and a CDN asks for it:

```yaml
kind: policy/cdn
name: cdns
description: When their alarms go off
alarms:
  patient: { errors: { default: 50, prod: 20 } }
```

```yaml
kind: cdn
name: docs
description: The manual
bucket: docs-files
alarm_policy: patient
```

The bucket has been a connection since later on 31 December 2026, `docs-files: [{}]`, and `bucket` is refused. See `2026-12-30-cdn-design.md`.

`defaults: { alarm: { default: patient } }` in the policy is for all that do not ask.

## Why it needs a function

CloudFront's numbers are only in `us-east-1`. An alarm sees the numbers of its own Region only, and can send only to a topic there. So a plain alarm would need a second
topic, in `us-east-1`, that somebody makes and subscribes to.

Instead the alarm is in the environment's Region, and is about a number that a function gives. CloudWatch calls this a connected data source. The function reads CloudFront's
numbers in `us-east-1`. **An environment has one such function, however many CDNs it has**, and none without a CDN.

- **The alarm's number is `FIRST(LAMBDA('<function>', '<CDN's id>'))`.** AWS refuses a `LAMBDA(…)` alone.
- **AWS calls the function once a minute for each alarm**, and while the alarm is made. So Terraform makes the function, its policy and its permission first.
- **Only CloudWatch may call it, for the alarms of the same account.** The role that makes the alarm needs no permission to call it.

## The number

CloudFront gives how many requests there were in a minute, and what part of them had an answer in the 500s, in percent. So the function works out the count. It rounds, as the
number of answers is whole.

**The numbers come some minutes late, and the alarm looks at the newest minute.** So what the function gives for a minute is the highest count of any 5 minutes in a row that
ended in the last 10. What comes late then still counts.

- **The alarm goes on for about 15 minutes after the last such answer**, for the same reason.
- **No visits are no errors.** CloudFront has no number for a minute without visits, which counts as 0.
- **It asks for the number of requests only if there were errors**, so an ordinary minute is one question to AWS.

## When the function does not answer

An error in the function is never a 0. The alarm then has no data, which AWS shows as `INSUFFICIENT_DATA`, whatever the alarm's setting for missing data says. Nothing watches the
CDN then, so **that sends a message too**. The other alarms send none for it. The alarm's text says what it means, and to look in the function's log.

The function has 4 seconds, as an alarm waits for 4.5. It asks AWS again if the first answer is slow. If one call fails all the same, there can be a message for that and one that
all is well a minute later. How often that happens is not known yet.

## The function

- **It is Python**, in `rdk-managed/terraform/modules/cdn-numbers/`. A project with a CDN may have no Go code, and Python runs with nothing to build. The pipeline needs no new step, and
  Terraform no new provider.
- **`cdn_numbers.zip` is what runs, and `cdn_numbers.py` beside it is the same text to read.** rdk has both in it. A test checks that they are the same.
- **It has what rdk's other functions have**: a role in the environment's path with its boundary, names from the naming policy, tags, and a log group. The log is kept for 30 days.
- **It may read numbers and write its log**, and nothing else. It logs only errors, which have no more than a CDN's id.
- **Its name can clash** with a `lambda` called `rdk-cdn-numbers`. `rdk apply` refuses that.
- **A kind says that its module needs such a helper** (`kind.HelperUser`), and rdk adds each helper once. A later kind can have one in the same way.

## The dashboard

A row, first on the page, if the project has a CDN. Each graph has a line for each CDN.

| Graph | What it shows |
| --- | --- |
| CDN visits | Requests |
| CDN answers in the 500s | Percent of the requests |
| CDN answers in the 400s | Percent of the requests |

The graphs are from `us-east-1` directly, with no function. **A percentage is 0 where AWS has no number**, as a count is, so that one failure on a quiet day is a line that goes up.

## What the roles may do

- **The boundary has `cloudwatch:GetMetricStatistics`** (`RolesVersion` 32), so every environment needs a new bootstrap. AWS has no resource and no tags for it, so it is for every number of
  the account and not only the project's. It shows numbers, and nothing of a log or of what is stored.
- **No function of yours gets it by that.** No connection grants it, and a definition that asks for it with `access` still needs approval. But merged Terraform of your own can now make a role
  with it.
- **The deploy roles have nothing new.** They could make functions, roles and alarms with the project's names already.

The sizes, at the longest names:

| | Now | Before | Limit |
| --- | --- | --- | --- |
| Boundary, rdk's own part | 4,451 | 4,476 | 6,144 |
| `roles.yaml`, without a repository's own statements | 45,390 bytes | 45,415 | 51,200 |

Both are smaller, though there is one permission more: three statements of the boundary, whose actions have no resource to name, are one now. They allow what they did.

The deploy roles' policies are as they were.

## Cost

Under US$1 a month for each CDN in each environment, in Sydney. This is worked out from prices that were not looked up again. The live test was too short to show it:

- The alarm: US$0.10.
- The function: about 43,200 calls a month, or about US$0.15 without the free tier.
- The questions to CloudWatch: about US$0.43. The first million a month are free in each account, which is enough for more than 20 CDNs.
- The log: cents at most.

## Tested

**In AWS, on 31 December 2026.** The project `w17a1231` had `dev` and `prod` in one account for tests, each with two CDNs. It was deployed from a computer with rdk's real plan and apply roles.

- **The first deployment worked at once** in both environments, though AWS calls the function while it makes the alarm. Each environment got one function, and a second plan was empty.
- **Real failures set the alarm off.** A CloudFront function that throws gives visitors a 503, and CloudFront counts it. Four failures did nothing. Of 20 in three minutes, the message came 156
  seconds after the first and 120 after the fifth. The function's count was what the visitors got.
- **The alarm was over 15 minutes after the last failure**, with a message. The other CDN had 20 missing files at the time, and its alarm stayed off.
- **CloudFront's numbers were there within a minute** of the minute that they are about. The 10 minutes are for worse days.
- **A function that may not read the numbers** led to `INSUFFICIENT_DATA` and its message, after 47 seconds for one alarm. For the other it took 5 minutes, as AWS did not use the changed
  permission everywhere at once. The alarms went back and forth until it did, with a message each time. That is a permission taken away on purpose; an ordinary deployment showed none of it.
- **No false message** came from `dev` in half an hour, with about 60 questions to the function.
- **The dashboard's row** had a line for each CDN from `us-east-1`, right numbers, and 0 where nothing was wrong. This is by its data and AWS's pictures of the graphs, not in the console.
- **Both plan roles, and the apply role of the other environment,** were refused every change to the alarms, the functions and their logs.
- **A graph of the alarm** of a day works. One of a week takes longer than the function has, so the console shows no line. The dashboard has the same numbers for any time.
- **It cost about US$0.31**, before tax, of which US$0.25 was for 84 changes that AWS Config recorded.

**On a computer:** the function's sums, with an imitation of CloudWatch; the modules, with Terraform's mocks; and a CDN through its changes, with the real provider and an imitation of AWS.

**Not tested:**

- An upgrade of a CDN that was deployed by an older rdk. If AWS does not know the function's policy yet when it makes the alarm, a second deployment should work.
- GitHub's pipeline, and the bootstrap script itself. Its stack was made with the same command.

## Left for later

- **A site that nobody can reach.** It has no visits, so there is nothing to count. And if the CDN may not read its bucket, that is a 403 and not an answer in the 500s. Only a test that visits
  the site finds those. It is in the backlog, with in-prod testing.
- An alarm on how many visitors come, or on a sudden end of them.

## Not chosen

- **A second topic in `us-east-1`.** Everyone who gets alarms would have to subscribe twice, and each project would have to name both.
- **A function for each CDN.** They would all be the same.
- **Copies of CloudFront's numbers in the environment's Region.** Each would cost US$0.30 a month, and something would still have to run every minute.
- **A function in Go.** Each project would have to build it, also one that has no Go code.

## Sources

From AWS's documentation, read on 31 December 2026:

- [Making a connector to a data source](https://docs.aws.amazon.com/AmazonCloudWatch/latest/monitoring/CloudWatch_MultiDataSources-Connect-Custom.html)
- [Lambda's runtimes](https://docs.aws.amazon.com/lambda/latest/dg/lambda-runtimes.html)
