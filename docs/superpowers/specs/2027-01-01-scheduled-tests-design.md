# The scheduled-tests kind

**Status:** approved on 1 January 2027 (DD-82), and built. It was tested in AWS on the same day: [the results](#the-live-test) are at the end. It builds on the tests
after a deployment (DD-45, DD-49), schedules (DD-70), policies (DD-36) and alarms (DD-47). It has two parts, the calls of an API and the visit to a site, and both are built. What is left is in the
[backlog](../../backlog.md#b16-in-prod-testing-what-is-left).

A kind, `scheduled-tests`, runs Go tests all the time in every environment, and sends a message when they fail or stop.

## The definition

```yaml
kind: scheduled-tests
name: health
description: Checks all the time that the API answers
connections:
  core:
    - calls: [getStartup]
  people: [{ test_login: tester }]   # only if a call needs a login
  site: [{}]                         # a cdn: opens its front page
```

| Field | Default | What it is |
| --- | --- | --- |
| `connections` | Needed | As for `deploy-tests`: an `http-api` or an `external-api` with `calls`, and a `user-pool` with a `test_login`. Also a `cdn`, alone or beside them, with no settings |
| `schedule_policy` | The default policy's | A name under `schedules` in a `policy/scheduled-tests` |
| `alarm_policy` | The default policy's | A name under `alarms` there |

The default policy, as a file would say it:

```yaml
kind: policy/scheduled-tests
name: tests
description: How often tests run, and when a failure is worth a message
schedules:
  usual:
    every: { default: 1 hour, prod: 5 minutes }
    every_with_login: { default: 1 hour }
alarms:
  usual:
    failures_in_a_row: { default: 2 }
defaults:
  schedule: { default: usual }
  alarm: { default: usual }
```

- **`every_with_login` counts for tests that connect to a test login,** and `every` for all others. `rdk explain` and the README show only the one that counts.
- **The least is 5 minutes, and 15 with a login.** The most is 23 hours for each.

## The code

| Where | What | Whose |
| --- | --- | --- |
| `scheduled-tests/<name>/` | A file with tests for each call, and one for each site, made once | The project's |
| `rdk-managed/scheduled-tests/<name>/calls.go` | A client for each API, a method for each call, and each site | rdk's |
| `rdk-managed/deploytest/` | What the tests use, shared with `deploy-tests` | rdk's |
| `rdk-managed/testrunner/` | The program that Lambda starts | rdk's |

The package of `deploy-tests` makes the code for both kinds (`deploytests.Sort`), so a check or a call is written once. What differs is in the comments:

- They say that a function runs these tests all the time, and nothing of a pipeline.
- The test of a call that can change something is skipped, and kept out of production, as in `deploy-tests`. Its comment says that whoever switches it on has to make it clear up after
  itself.

**A signed request that AWS refuses is not sent again.** After a deployment the package tries for up to two minutes, as new permissions take a while to count. In a function that has two
minutes it would be stopped before it says what is wrong. The variable `RDK_SCHEDULED_TESTS` tells the package.

## A site

A connection to a `cdn` gives the site's address, in `RDK_SITE_<CDN>_URL`. It needs no permission, and doesn't change how often the tests run. `<cdn>_opens_test.go` has one line to start with: `health.Site(t).Get("/").Opened()`.

`Get` sends a plain GET over HTTPS, with no signature and no login. `Opened` wants the status 200 and the Content-Type `text/html`:

| What the site answers | The test |
| --- | --- |
| 200 and `text/html` | Passes |
| 403: the CDN may not read its bucket, or the firewall refuses the address | Fails |
| 404: there is no `index.html`, as nothing is published yet or the site has no front page | Fails |
| Another status, whatever page comes with it | Fails |
| A redirect | Fails, and the message has the host that it leads to |
| 200 and another type | Fails |

- **No redirect is followed.** The address is the CDN's `url`: its own name in the environments that have one, and CloudFront's in the others. Only CloudFront's address of a CDN that has a name redirects, and no test gets that one.
- **A site with no front page** needs a change of the file, which is the project's. `Get` takes any path, and its answer has `Status`, `Header` and `Body`.
- **A login with a site and no API is refused** (`connection-no-calls`), as nothing would use it, and it would make the tests run less often.
- **`deploytest/site.go` is only in projects that need it,** as `document.go`.

### The first deployment of a site

| Step | When |
| --- | --- |
| Terraform makes the CDN, and the record of its own name if it has one | |
| The function and the schedule, which wait for both, and the first run | At once after that |
| The rest of Terraform, and the pipeline publishes the app (DD-59) | Until then a run fails with a 404, or with a 403 before the bucket is open |
| The second run | 5 minutes after the first in `prod`, and an hour elsewhere |

Two failures set the alarm off, so there are about 5 minutes in `prod`. The CDN itself, which takes the longest, is ready by then. What can still be long is a login page with a name of its own, which waits for the site's record: Cognito took 3 to 4
minutes for one in [its live test](2026-12-30-domain-names-design.md). If the app is published later than that, or not at all, a false alarm comes, and is over with the first run that passes.

**The CDN's `url` waits for the A record of its name** (the input `domain_reached`, from the zone's output `sites`), and so does all that gets it. If the first run asked for the name too early, a resolver could go on saying that there is none for
[up to 15 minutes](https://docs.aws.amazon.com/Route53/latest/DeveloperGuide/SOA-NSrecords.html), and the second run would fail as well. It is the same for each type of zone, as one module makes the records of all.
No record waits for `url`, so there is no cycle.

## The build

`rdk-managed/build` makes a zip for each definition, beside those of the functions:

| In the zip | What |
| --- | --- |
| `bootstrap` | `rdk-managed/testrunner` |
| `programs/<number>` | `go test -c` of each Go package under `scheduled-tests/<name>/` that has tests |
| `files/<number>/testdata/` | That package's `testdata` |
| `tests.json` | Which programs there are, and where each runs |

- **Two builds give the same bytes,** as for functions. So nothing is deployed again without a change.
- **Only `testdata` goes along.** A test that reads another file of the repository fails in AWS.
- **The build stops** if the directory isn't there, if it has no file with tests, or if a `testdata` has a link.

## A run

The function runs each program as a process of its own, one after another, and reads from its output how each test ended. Go puts a byte before its own lines (`-test.v=test2json`).
Whether a test failed is for the program's exit code to say, and the output only says which. A test's log counts for neither, as Go 1.26 lets that byte through there.
What a test prints with that byte, past its log, can still pass for a test that passed or was skipped. The rules are those of `deploy-tests.sh`:

| What happened | The run |
| --- | --- |
| A test passed, and none failed | Passes. The log names the tests, and those that were skipped |
| A test failed | Fails |
| The tests didn't end, by a panic or for lack of time | Fails |
| There are no tests | Fails |
| Every test was skipped | Fails, but passes in an environment of the type `prod` |

- **A run that fails is an error of the function,** so AWS counts it in `Errors`.
- **The tests stop 10 seconds before the function's time is over,** so that the log says which one was running.
- **Nothing is left for the next run.** What a test started is stopped with it.
- **The first run with a test login can meet the pipeline,** which replaces the login's first secret just then. The pipeline waits for the run, as [the design of test logins](2026-12-30-test-login-design.md#the-life-of-a-secret) says. The app is
  published after that, so a new site can be later by as long as a login takes.
- **The log has what the tests print,** for 30 days. The package writes no token and no secret there.

## In AWS

For each definition in each environment:

- **One function**, `provided.al2023` on arm64 with 256 MB, for 2 minutes, or 8 with a test login, as a login can have to wait for another run. It has no tracing, and no versions (DD-83), as only its own schedule calls it.
- **Its role**, which has what the role of `deploy-tests` has, and its own log. It trusts Lambda, and only for this function. AWS doesn't document that Lambda says which one it asks for, but [the live test](#the-live-test)
  showed it. If its classification lists Regions, it is denied calls to AWS in any other, as a function of `lambda` is (DD-78). That stops nothing that the tests need, as the APIs and the user pool are in its own Region.
- **Its log group.**
- **One schedule, in a group of its own, with a role** that can only start this function. It is a rate, so AWS starts the first run at once.
- **No second try.** Lambda doesn't run it again after an error, and AWS drops a start that is a minute late. The next run is soon.
- **One alarm**, `<project>-<environment>-<name>-failures`. The function has no alarm for errors beside it.
- **The tag `rdk:classification`,** in a project with [data classifications](2027-01-01-data-classification-design.md). All of it has that of the definition's `data_classification`, and the alarm has `rdk:none`. What a call answers, and the site, go to the tests, so
  their classifications are compared. A test login carries nothing, as for `deploy-tests`, since each call is a connection.

### The alarm

It counts the runs that passed: `Invocations` without `Errors`. Fewer runs than `failures_in_a_row` are too few to tell, and count as one that passed:

> `IF(runs < failures_in_a_row, 1, runs - failures)`

It goes off when that is 0 in this time, which always has enough runs once the tests have run for so long:

> `failures_in_a_row` × the time between runs + the function's limit + 2 minutes

For the default policy that is 14 minutes in `prod`, and 2 hours and 4 minutes elsewhere.

| What happens | The alarm |
| --- | --- |
| One run fails between good ones | Nothing |
| As many in a row fail as the policy says | Goes off |
| A run passes again | Is over |
| The tests don't run at all | Says `INSUFFICIENT_DATA`, and that sends too |
| A new environment, before the first run | Says `INSUFFICIENT_DATA`, as every new alarm does, and sends nothing |
| A new environment, with fewer runs than the policy's number | Says OK, also if they failed |

- **Missing numbers are not taken for a failure.** That would send a false alarm in each new environment.
- **The expression has no value where there are no runs,** which the live test showed. [AWS's documentation of `IF`](https://docs.aws.amazon.com/AmazonCloudWatch/latest/monitoring/using-metric-math.html) doesn't say so outright.
- **If failing tests stop running,** too few runs are left in that time at some point. So a message that says OK can come before the one that says `INSUFFICIENT_DATA`.
- **AWS can't look back more than a day** in one such alarm, so `rdk apply` refuses a policy that would need it (`scheduled-tests-window`).
- **`policy/alarms` can make it silent,** as the others.

### The dashboard

Runs and failures of each definition have a row of their own. The alarm is with the others.

## Without a login

If a pool has no test logins in an environment, as in production in the default policy, the tests that log in are skipped there and the others run. `rdk apply` warns
(`scheduled-tests-login-off`), as nobody would notice a broken login.

## Permissions

No role changes, and `RolesVersion` stays. What the deploy roles may do with functions, logs, schedules and alarms of the environment's names is enough, and so is the boundary. A test with the real
provider lists each action.

## Cost

An estimate for Sydney, by the month and for each definition in each environment:

| What | US$ |
| --- | --- |
| The alarm, for two numbers | 0.20 |
| The function, every 5 minutes for 3 seconds | 0.10 |
| A test login every hour | 1.70 |

Nothing is charged for the schedule, as the first 14 million starts in a month are free.

A visit to a site every 5 minutes is about 8,640 requests to CloudFront in a month, and as many runs of the CDN's small function:

- **On the Free plan** they count towards its [1 million requests and 100 GB](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/flat-rate-pricing-plan.html), and cost nothing.
- **On pay-as-you-go** they count towards the [10 million requests, 1 TB and 2 million function runs](https://aws.amazon.com/cloudfront/pricing/pay-as-you-go/) that are free in each month. After those, 10,000 HTTPS requests cost US$0.0125 in
  Australia, so this is about US$0.01.
- **The firewall** of the Free plan counts requests by address, and refuses one with more than 2,000 in 5 minutes. A run sends one.
- **S3 gets a request** for each visit too, as `index.html` is published with `no-cache`.

## Not chosen

- **A setting on `deploy-tests`.** The two differ in whether they may write, in what a failure stops and in what they cost.
- **CloudWatch Synthetics.** It costs about US$15 a month for a run every 5 minutes in Sydney, and the tests would have to be written again.
- **A GitHub job on a timer.** GitHub starts those late or not at all when it is busy, and it uses up the project's minutes.

## The live test

It was on 1 January 2027, in an account for tests, with the real deploy roles. `dev` and `prod` each had an API and a site, a definition for both that ran every 5 minutes, and one with a test login, beside `deploy-tests` with the same login.

| Question | Answer |
| --- | --- |
| Does a deployment from nothing work? | At the first try in both environments: 72 resources in 193 seconds. The plan after it was empty |
| When is the first run? | 40 to 41 seconds after the schedule was made. The calls passed, though the roles and the API were new, and so did the login |
| And for a new site? | The first run failed with a 404, as nothing was published yet. The page was there 63 seconds after the schedule was made, so the next run passed, and the alarm stayed quiet |
| Is one failure between good runs quiet? | Yes |
| When does the alarm go off? | 308 seconds after the second failure in a row, and 908 after the last good run. It was over 68 seconds after the next good run |
| What if the CDN may not read its bucket? | The site gave 403 within 5 seconds, and the next run failed for it |
| What if the runs stop? | The expression has no value then, and the alarm said `INSUFFICIENT_DATA` 42 minutes after the last run |
| Does Lambda say for which function it takes a role? | Yes: `aws:SourceArn` is the function's ARN, and `aws:SourceAccount` the account. A role that asks for both works |
| Can an app lose its last secret? | No. Cognito refuses that with `InvalidParameterException` |
| Does the pipeline wait for a run with a login? | Yes. `replace-secrets.sh` waited for the run's secret, and then replaced the first one |
| What does a run take? | 0.6 to 4 seconds, and 39 to 43 MB. One run with a login took 228 seconds, at about the time that `deploy-tests.sh` ran twice with the same login |

**Found, and then fixed:** the plan of a change to the tests also listed the policy of the schedule's role, though nothing changes there.

A second test, on the same day, put three changes over what was there, in both environments: the role's strict trust, its denial of other Regions, and that plan. A third definition was new, with a login.

| Question | Answer |
| --- | --- |
| Does the change deploy? | At the first try, in 26 seconds. It touched only the scheduled tests and deleted nothing, and the plan after it was empty |
| Do tests work with the strict trust? | Yes. The first run of the new definition passed, and so did the next runs of the other two |
| Does the denial stop anything that they need? | No. By IAM's simulation, the same call is denied in `us-east-1` and not in the environment's Region |
| What does the plan of a change to the tests list? | The function that changed, and the alarms and the schedule whose policy changed with it. No role's policy |

Both tests together cost US$0.76, most of it for 231 changes that AWS Config recorded. All of it is deleted again.

**Not shown:**

- Two runs that hold a secret of the same login at the same moment. The run of 228 seconds may have waited for the other's, but its log was not kept.
- A site, an API or a login page with a name of its own, and how long such a login page holds up the publishing.
