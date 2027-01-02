# Versions of functions

**Status:** approved on 1 January 2027 (DD-83), built, and tested in AWS. What the live test showed is at the end. Statements about Terraform come
from the source of the provider version that rdk pins (6.75.0), and from plan tests against a server that answers as AWS does.

Every `kind: lambda` gets numbered versions and one fixed name, `live`, that points at the newest. Everything that calls a function calls `live`.

## What was agreed

- Every function has versions, with no setting to turn them on.
- The running jobs of a step function get new code after a deployment, as DD-80 says. They don't keep the code that they started with.
- Going back is a commit. Going back automatically belongs to canary deployments (DD-86).
- The newest 10 versions of each function are kept, and a policy can change the number.

## What a project sees

Definitions do not change. One number in `policy/lambda` is new:

```yaml
kind: policy/lambda
name: house
description: What holds unless a definition says otherwise
versions_kept: { default: 10, prod: 20 }
```

It counts the live version too, so the least is 2: the live one and the one before it. It is for every function, so a definition cannot name another. Two policies
cannot both give it for the same type of environment. `rdk explain` shows the number and the file that it comes from.

## What is in AWS

| Part | Before | With versions |
| --- | --- | --- |
| A deployment that changes a function | Replaces its code and settings for every caller | Publishes a new version, then moves `live` to it |
| A deployment that changes nothing in it | Does nothing | Does nothing, and makes no version |
| What callers use | The function's ARN | The function's ARN with `:live` at the end |
| Alarm and dashboard | Count the whole function | The same. AWS also counts each version apart, which DD-86 can use |
| Log | One log group | The same one |

AWS changes a function's settings and its code in two steps, so a call in between could meet new settings with old code. With `live`, callers stay on the old version until the
new one is complete.

The small functions that rdk makes for itself, for table events and the alarms of CDNs, get no versions. They change only when rdk is upgraded. Nor does the function of `scheduled-tests` (DD-82), as only
its own schedule calls it: a run that meets a half-finished change fails at worst, and the alarm waits for a second one.

## What calls the function

| Caller | What changes |
| --- | --- |
| `http-api` | The route's target, and a second permission, which is for `live` |
| `queue` | The trigger is changed in place, so messages wait and none are lost. A queue that was stopped by hand stays stopped |
| `schedule`, `live-updates` | The target, and the policy of the role that calls |
| `stepfunction` | The ARN in the steps, and the policy of its role. rdk makes that ARN of names, so AWS can still check the steps in the plan |
| Custom Terraform | The output `function_arn` becomes the address of `live`, and rdk makes a second permission for `profile: invoke`, which is for `live`. `function_name` stays as it is |
| Addresses published for other projects | A published `function_arn` changes too, so the project that calls it has to deploy after this one |

Two details of Terraform decide how the permission is written:

- **The function and `live` are given apart,** as `function_name` and `qualifier`. The provider reads a permission's function back without its alias. Given in one, it looks changed in every plan, and is
  replaced each time. So custom Terraform that makes its own `aws_lambda_permission` from `function_arn` has to take the two apart.
- **An API's integration waits for its permission for `live`,** which gives the order below.

A step function needs the alias before its first deployment makes it, though its steps don't refer to it in Terraform. So the output that gives the steps their ARNs ends in
`live` as fixed text, and is known in the plan, while the policy of its role uses the real alias. The step function is made after that policy. No loop comes of it where a function both does a step and starts the job.

## Upgrading a project that is deployed

The order is made so that no request and no message is lost:

1. Terraform publishes the first version, and makes `live`.
2. It adds the permission for `live` beside the old one. A permission for the function alone does not cover `live`.
3. It points each caller at `live`.

The roles of schedules, live updates and step functions may call both addresses, so there is no moment without access. AWS can take some seconds to act on a new permission.

**The permission for the function itself stays, beside the one for `live`.** At first this upgrade removed it as its last step. The live test then showed that an API goes on calling the old address for some seconds
after its integration has changed: with the permission gone, it answered 15 calls with 500. It is for the same API, or the same source of a module of the project's own (`profile: invoke`), so it gives nobody else
access. It can go in a later release, once every project has been upgraded.

## Deleting old versions

Terraform never deletes old versions, and AWS allows [300 GB of unzipped code](https://docs.aws.amazon.com/lambda/latest/dg/gettingstarted-limits.html) for each account and Region, and does not
raise that. So `versions.sh <environment>` runs in the pipeline after each successful apply, and deletes all but the newest.

- **It never deletes a version that an alias points at,** whether `live` or one of somebody's own, and whether for all calls or for a part of them, as a canary does.
- **The same AWS command without a version number deletes the whole function.** So the script refuses anything but a plain number, and a test covers that.
- **If deleting fails, the deployment still counts as done,** with a warning.
- **After a deployment by hand, old versions wait** for the next run of the pipeline, or for someone to run the script.
- **It never prints a function's settings,** as the variables are among them.

## A deployment that stops halfway

Terraform has a gap here. If it changes a function and then fails before publishing, it records the change as done. The next deployment would see nothing to do, succeed, and leave `live` on the old code.

So `versions.sh <environment> --publish` runs before the plan of each deployment. It asks AWS to publish each function that has `live`. AWS makes no version if nothing differs from the newest. Terraform then sees the new
version, and moves `live`. If the script cannot do this, the deployment stops before the plan.

It leaves out a function without `live`, which is for Terraform to make. **So one case takes a deployment more:** if the very first upgrade to versions stops between the change of a function and its first version,
that function has no `live` yet, and the deployment after it may make `live` point at `$LATEST`, which is the newest code and no version. The one after that publishes a version and moves `live` to it.

The plan on a pull request changes nothing in AWS, so it doesn't show this repair.

## Going back in an emergency

An administrator can point `live` at an older version with one AWS command, which the README has. The next deployment moves `live` to the newest version again, **even if it changed
something else**. So the commit that undoes the fault has to come first.

Only code and settings go back. The role, tables, buckets and secrets are the same for all versions, so old code can fail if its access or its table is gone.

## Permissions

No role should need a new permission, so `RolesVersion` stays, and nobody has to run `bootstrap.sh` for this. The apply role already has every Lambda action on functions with the environment's names, and
those patterns cover versions and `live`.

rdk's policies also ask for tags, and AWS puts tags on a function but not on its versions or aliases. AWS's documentation does not say how it judges those. The live test showed that it goes by the tags of the function.

## What is left for canary deployments (DD-86)

DD-86 can split the calls to `live` between two versions, and watch each version's errors. It will have to tell Terraform to leave `live` alone while something else moves it. Nothing here does any of that.

## What the live test showed

It ran on 2027-01-01 in the Sandbox account, in Sydney, with two environments and the deploy roles that rdk makes. It was deployed from a machine, in the order of the pipeline's script.

1. **The roles hold as they are.** They publish, move `live` and delete one version. Another environment's roles are refused, and the plan role can change nothing.
2. **An API, a queue, a schedule and a step function reach the function by `live`.** A job that began before the upgrade, with the older steps, could still call its function.
3. **The first upgrade refused some API calls, and the design changed.** It had 738 steady calls, and 15 got a 500 within 7 seconds. The old permission went one second after the integration had changed, and API
   Gateway went on calling the function itself. Since then that permission stays. The upgrade was measured again with an API and one function: none of 654 calls were refused, and the function itself still answered for a while.
4. **No message was lost.** All 105 were handled, none twice. A queue that was stopped by hand stayed stopped, with its messages.
5. **A deployment that stopped before it published is put right by the next one.** Terraform alone saw nothing to do, while callers were on the old code.
6. **`live` moved back by hand works,** the version that it points at is not deleted, and the next deployment moves it forward.
7. **Only the number of versions in the policy is left.** Removing a function deletes all its versions.
8. **The README's commands find the trigger of a queue.** It belongs to `live`: the function's bare name finds nothing.

AWS goes on counting if a function is deleted and made again with the same name. So the first version of a new function can have a higher number than 1.

Not tried in AWS: live updates, a module of the project's own with `profile: invoke`, and a run of the pipeline on GitHub.

## Cost

AWS has no charge for versions or aliases themselves.

## Sources

- [Lambda quotas](https://docs.aws.amazon.com/lambda/latest/dg/gettingstarted-limits.html), [versions](https://docs.aws.amazon.com/lambda/latest/dg/configuration-versions.html)
  and [weighted aliases](https://docs.aws.amazon.com/lambda/latest/dg/configuring-alias-routing.html)
- [Aliases in event sources and permissions](https://docs.aws.amazon.com/lambda/latest/dg/using-aliases.html), and [tags on functions](https://docs.aws.amazon.com/lambda/latest/dg/configuration-tags.html)
- [Terraform's Lambda function resource, 6.75.0](https://github.com/hashicorp/terraform-provider-aws/blob/v6.75.0/internal/service/lambda/function.go)
