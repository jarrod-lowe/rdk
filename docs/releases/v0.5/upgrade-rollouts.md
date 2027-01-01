- **New code of a function now gets its calls step by step, and goes back by itself if an alarm goes off.** Run `bootstrap.sh` again in each account before you deploy, as the limit on rdk's roles has to allow calls to a new stage of each API (version 42 of the roles). You don't have to change your definitions.

  Without a policy, `stage` and `prod` give new code 0%, 10%, 50% and then all of the calls, which makes each deployment that changes a function about 11 minutes longer. `dev` only looks at the alarms first. A `policy/rollout` changes the steps, or turns them off with `strategy: all_at_once`. If an alarm of the project goes off on the way, every call goes back to the old code and the deployment fails.

  **What changes in AWS:** each function gets the name `canary` beside `live`, and each HTTP API a second stage, `canary`, with the same calls and limits. A function's alarm now counts only the calls to `live`, and an API's only its normal stage. Before the plan, the pipeline sets a variable on the stage that each API has.

  **An API can no longer have a path whose first part is `canary`,** such as `/canary/birds`, as AWS's own address leads that to the new stage. `rdk apply` refuses it (`api-path-canary`).

  **If you apply Terraform by hand,** run `rdk-managed/pipeline/canary.sh <environment>` after it, or callers stay on the old code. The README in `rdk-managed` has the commands for before and after.
