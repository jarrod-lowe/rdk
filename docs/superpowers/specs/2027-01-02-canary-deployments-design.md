# Canary deployments

**Status:** approved on 2 January 2027 (DD-86). Its parts 1 and 2 are built (see [the order of the work](#order-of-the-work)), and nothing has run in AWS. What it says of AWS is from AWS's documents unless it says measured.

New function code gets no calls at first, then a small share, then all of them. Tests and alarms are checked on the way, and if either goes wrong all calls go back to the old code without anyone having to act.

## What was agreed

- **Functions only for now.** Everything else in a deployment still changes for everyone at once, and the plan says so. Web sites, APIs, step functions and the rest are in the backlog as B60.
- **The pipeline moves the calls,** for all changed functions at nearly the same time.
- **Alarms and in-prod tests decide.** `scheduled-tests` can check the new version by itself, and its results are kept apart.
- **A policy has the whole rollout:** the shares, the test runs, the waits, and what to do about alarms that are already on.
- **It happens in every environment.** The policy says how long it takes in each.
- **After going back the deployment fails,** and later environments don't get it.

## The policy

This is the default policy, as a file would say it:

```yaml
kind: policy/rollout
name: rollout
description: How new code gets its share of the calls
rollouts:
  careful:
    strategy: canary
    steps:
      - { share: 0%, test_runs: 2, wait_after_each: 20 seconds }
      - { share: 10%, test_runs: 5, wait_after_each: 1 minute }
      - { share: 50%, test_runs: 5, wait_after_each: 1 minute }
    alarms_already_on: ignore
  quick:
    strategy: canary
    steps:
      - { share: 0%, test_runs: 1, wait_after_each: 0 seconds }
    alarms_already_on: ignore
  immediate:
    strategy: all_at_once
defaults:
  rollout: { default: careful, dev: quick }
```

| Setting | What it means |
| --- | --- |
| `strategy` | How new code takes over. `canary` moves the calls step by step, and `all_at_once` gives the new code every call as soon as it is deployed. It always has to be written. The other settings here are canary's: `steps` has one entry for each step |
| `share` | How much of the calls the new version gets in this step, from 0% to 100%. It can't go down from one step to the next |
| `test_runs` | How many times the step runs the tests and then waits, at least 1 |
| `wait_after_each` | How long it waits after each test run |
| `alarms_already_on` | `ignore` passes over an alarm that was on before the rollout, with a warning, until it has been off. `stop` leaves the old code in place and fails the deployment |

**`all_at_once` takes no other settings.** It runs no tests on the new version first, looks at no alarms and never goes back by itself. The tests after a deployment still run. The second stage and the names in AWS are there all the same, so changing the strategy changes no resources.

- **After the last step the new version gets everything.** A last step of `100%` keeps watching after that, and can still go back.
- **`careful` takes about 11 minutes,** plus the time that the tests take. `quick` takes as long as one test run.
- **The waits of a rollout can add up to 30 minutes at most.** `rdk apply` refuses more.
- **`rdk apply` warns if the steps with real calls add up to less than 5 minutes,** unless the rollout has none, as `quick`. In earlier live tests alarms came 1.5 to 4.5 minutes after a failure, so a shorter rollout rarely sees one.
- **`rdk explain` shows the rollout** of each environment, and the file that it comes from.

## What happens in a deployment

1. Terraform changes everything as today, and publishes a new version of each function that changed. It points a new name, `canary`, at the newest version. It no longer moves `live`, so callers stay on the old code.
2. The pipeline compares `live` with `canary` for each function. Those that differ are in the rollout. If none do, it is over.
3. For each step, it gives the new versions their share of `live`. Then it runs the tests, waits and looks at the alarms, as often as the step says.
4. After the last step, `live` points at the new versions only. Old versions are deleted, web apps are published, and the tests after a deployment run, as today.

**A function's first version gets no rollout,** as there is nothing to go back to. A change of memory or of a variable makes a new version too, so it does get one.

**The plan on a pull request says what gets a rollout,** and lists the other changes as ones that reach everyone at once.

## What makes it go back

| What happens | What the pipeline does |
| --- | --- |
| A test run fails | Runs it again at once. If that fails too, goes back |
| An alarm of this project and environment goes off | Goes back at once |
| An alarm has no data | Nothing. Only an alarm that is on counts |
| AWS can't be asked, or the rollout takes more than 45 minutes | Goes back |
| The GitHub job is cancelled | Goes back, if GitHub leaves it time |
| The GitHub job dies | The split stays as it is. The next deployment first puts `live` back on the old version |

The alarms count old and new code together. So a fault of the old code can also make it go back, which is the safe mistake.

## After going back

- **The deployment fails,** and names the test or the alarm, the functions, and both versions. It says that `main` is not what runs. Production isn't reached if this was before it.
- **Only code and its settings go back.** New tables, routes and permissions stay, and so does data that the new code wrote.
- **Web apps are not published,** as the new app may need the new code.
- **The next deployment tries again, by the policy's strategy,** whether it changes those functions or not. With `canary`, a fault that is still in `main` is checked for again. With `all_at_once` it would reach everyone. Merge a fix or a revert.

## Several merges in quick succession

The pipeline runs one deployment of `main` at a time and keeps one waiting, as it does today. Each new merge takes the place of the one that waits, and GitHub shows that one as cancelled. So if A is being deployed while B, C and D are merged, the next run is D's, and it has B, C and D in it.

- **A rollout under way is finished first.** If each merge ended it, a steady flow of merges would keep anything from reaching production.
- **A merge waits for two deployments at most:** the rest of the one under way, and its own. With the default policy each has about 22 minutes of waiting for `stage` and `prod`.
- **Changes that are deployed together go back together.** One bad change takes the good ones with it. The message lists every commit since the version that is live, so that it is clear where to look.
- **A waiting bypass can lose its place too.** If something is merged while it waits, that merge's normal run replaces it. Start the bypass again, and hold other merges until it runs.

## Getting a partial fix out: the bypass

Sometimes production is failing, and a fix solves most of it but still fails the tests. Someone can then start the pipeline by hand on `main`, in GitHub under Actions, with **Bypass the rollout** ticked and a reason written.

| In that run | What happens |
| --- | --- |
| The rollout, in every environment | New code gets every call at once, whatever the policy says |
| Alarms that are on | Passed over, also where the policy says `stop` |
| Tests after a deployment | They run and show their failures, but don't keep production from being deployed |
| Code checks, and the check of what a plan deletes | They still stop it |
| Approval of production, where GitHub has it | Still needed |

- **It is for one run.** The next merge has the normal rollout, with nothing to switch back.
- **It deploys only what is in `main`,** so the fix has been merged like any other change. Whoever may write to the repository can start it.
- **The run keeps who started it and why,** and its summary lists the tests that failed.
- **It doesn't go back by itself,** as with `all_at_once`.
- **It waits for a run that is under way.** The merge of the fix starts a normal one. Let that fail, or cancel it, and then start the bypass.
- **A run by hand without the tick** is a normal deployment of `main` again.

**The bypass is in the audit report (B48, DD-88).** The pipeline refuses a bypass without a reason. The report that goes out before each environment deploys lists it, with the reason, who started it and the run. The bypass doesn't skip that report, so its receiver can still refuse the deployment, and `when_unanswered` holds as always. A policy that is less careful than rdk's default, such as `all_at_once` for production, is listed there too.

## How tests reach the new version

Each API gets a second stage, `canary`, at `https://<id>.execute-api.<region>.amazonaws.com/canary/`. It has the same routes, logins and limits. Each stage has a variable that says which name to call: `live` or `canary`.

- **The name is fixed.** AWS can't rename a stage, so a name with a version in it would be a new stage in each deployment. Only one rollout runs at a time in an environment.
- **Between deployments it leads to the same version as `live`,** unless the last one went back. Then it still has the version that failed.
- **Who can call it:** signed calls only by the tests. Calls for a login, and open ones, by anyone who may make them on the normal address and knows this one.
- **A function sees the same path on both stages.** AWS puts `/canary` before the path, and rdk's code takes it off before yours runs.
- **The API's alarm will count the normal stage only,** and a function's alarm only the calls to `live`. Otherwise a failed test would set them off.
- **Functions behind queues, schedules and other triggers can't be tested this way.** They get their share of real work, and only alarms tell.

## The tests and their results

Each `scheduled-tests` definition that calls an API of the project gets a second function in AWS, from the same build. It calls the `canary` stage, and only the pipeline starts it.

- **Your tests don't change.** The same code runs against either stage.
- **Two functions keep the results apart.** The normal alarm counts runs that passed, so a good run on the new version would otherwise hide a failure on the live one.
- **The pipeline gives each run the commit and the version numbers,** which its log and the deployment's summary have.
- **The dashboard shows passed and failed runs** for live and for new.
- **Scheduled runs are recorded as live only.** They can't tell which versions answered, as AWS picks by chance during a rollout. The summary of each deployment has the time that `live` moved.
- **Without such tests, only alarms decide.** `rdk apply` and the pipeline warn about that. The waits stay.
- **Tests with a login get a token for each run,** at about US$0.002. That is about 3 cents for a `careful` rollout.

## Permissions

**This needs a new RolesVersion, so `bootstrap.sh` has to run again in each account.** The limit on all of rdk's roles allows signed calls to the normal stage only, and has to allow `canary` too. That limit can't name an API, so it also covers a stage called `canary` on other APIs in the account. Each role's own policy still names the API and the calls.

The deploy role is not allowed to start functions, and that stays. The pipeline starts the tests with a small role of their own, which trusts only this repository's deploy job for that environment, and can start only those functions.

Reading `roles.yaml` shows nothing else that is missing: the deploy role may already move a function's names and read the project's alarms. The live test has to prove it.

## Upgrading a project

- **Definitions don't change.** The first deployment after the upgrade makes `canary` and the second stage.
- **The upgrade itself has no canary** for a project whose functions don't have `live` yet.
- **The order matters for the API.** The normal stage needs its variable before the API uses it, or calls fail for some seconds. Terraform can't do it in that order, so a script sets the variable before the plan, and the live test measures it.
- **Terraform by hand needs one more command.** After an apply by hand, `canary.sh <environment>` does the rollout. Without it callers stay on the old code.

## What a project has to know

- **Old and new code run side by side** during a rollout, with the same tables, role and queues. A change that removes what the old code needs has to come in a later deployment.
- **A person can get the old code on one call and the new on the next.** AWS picks by chance for each call.
- **A new route reaches old code until the rollout is over,** which doesn't know it yet.
- **A share of few calls shows little.** With ten calls an hour, 10% for 5 minutes is probably none. The tests are what sees a fault then.

## Cost

| What | US$ |
| --- | --- |
| Waiting in GitHub, private repository | 0.006 a minute, so about 0.07 for a `careful` rollout in one environment |
| Waiting in GitHub, public repository | Nothing |
| The second stage, the second name, the test function | Nothing while unused |
| Alarms | No new ones |

A change that goes to `stage` and then `prod` takes about 22 minutes longer than now.

## Not chosen

- **AWS CodeDeploy.** It moves each function by itself, so one could go back while another goes ahead. It needs a role of its own, and its documents don't say what it does with an alarm that has no data.
- **Tests that call the function directly.** They would skip the API and have to make up who is logged in.
- **A bypass in the repository,** as a setting, a commit message or a label on the pull request. A setting stays until someone takes it out. The other two are easy to miss or to get wrong, and the pipeline would have to ask GitHub which pull request a commit came from.
- **Letting the deploy role start functions.** It could then read what any function of the project answers.

## To prove in AWS

The live test needs its own approval, with a price.

1. An API can pick `live` or `canary` by a stage's variable, and the upgrade loses no calls.
2. The split also holds for queues and for calls that nobody waits for. AWS's documents don't say so outright.
3. A failed test and an alarm each make it go back, in `stage` and `prod`.
4. A job that dies is put right by the next deployment.
5. Alarms on `live` only still go off for both versions during a split.
6. The real deploy roles can do all of it, and remove it.

## Order of the work

1. The two names, the second stage and the policy, with the pipeline's rollout judged by alarms.
2. The tests on the new version, and their results.
3. The bypass.

All go in one release, as the first alone is of little use with little traffic.

## Sources

- [Splitting calls between two versions](https://docs.aws.amazon.com/lambda/latest/dg/configuring-alias-routing.html) and [names in event sources](https://docs.aws.amazon.com/lambda/latest/dg/using-aliases.html)
- [Stage variables of HTTP APIs](https://docs.aws.amazon.com/apigateway/latest/developerguide/http-api-stages.stage-variables.html) and [names of stages](https://docs.aws.amazon.com/AWSCloudFormation/latest/TemplateReference/aws-resource-apigatewayv2-stage.html)
- [CodeDeploy's limits](https://docs.aws.amazon.com/codedeploy/latest/userguide/limits.html)
- [GitHub's prices for runners](https://docs.github.com/en/billing/reference/actions-runner-pricing)
- rdk's designs for versions of functions (DD-83), scheduled tests (DD-82) and tests after a deployment (DD-45)
