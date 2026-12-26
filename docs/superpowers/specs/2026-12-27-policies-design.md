# Policies

**Status:** slice 1 is built (DD-27). The rest is a proposal. It follows DD-7, and says where it departs from it.
Decision 1 was made on 27 December 2026: today's names are fine. Decisions 2 and 4 are recommended, not confirmed.

**Named sizes (`size: large`) are decided on: the owner wants them, as the centre of this design. They are being
designed, and what is said below about leaving them out no longer holds.**

A policy is a rule that holds for the whole project and not for one resource: "functions get 1024 MB in
production", "keep production's logs for a year", "every bucket is account-local". Today each of these is either
repeated in every definition or fixed inside rdk.

## In short

- A policy is a file in `rdk/`, `kind: policy`. It gives **defaults**, which a definition can replace, and
  **mandates**, which it cannot. Either can differ by environment type.
- `rdk explain <resource>` says what each value is and which file it came from.
- **Names stay as they are.** They are the one part that has to be settled before the first real deployment. Everything
  else can be added to a running project later.
- An existing project that adds no policy deploys exactly what it did. No bootstrap is needed for any of this.
- A guard came first: `rdk apply` now refuses to change the project's name after the first apply.

## What exists today

| Setting | Kind | Default | Can a definition set it? | Where the default is |
|---|---|---|---|---|
| `memory_mb` | lambda | 128 | yes | Go code, `ModuleCall` |
| `timeout_seconds` | lambda | 10 | yes | Go code, `ModuleCall` |
| log retention | lambda | 30 days | **no** | the Terraform module |
| `account_local` | s3-bucket | true | yes | the schema, filled in when the file is read |

That is all there is for a policy to govern. Three things to notice:

- **Tags are not a setting.** rdk puts its own two tags on everything. A project cannot add one. That would be a
  feature of its own, and is not designed here.
- **Tracing (OpenTelemetry) is always on**, so there is nothing to mandate, though DD-7 uses it as its example.
- **rdk cannot always tell what the author wrote.** For `account_local` the default is filled in as the file is read,
  so afterwards `true` may be the author's or rdk's. Policies need the difference.

## 1. What a user writes

One file for each policy, beside the other definitions. A project can have several, split as it likes.

**Example 1: sizes and log retention that differ by environment type.**

```yaml
# rdk/sizes.yaml
kind: policy
name: sizes
description: Small and short-lived outside production
defaults:
  lambda:
    memory_mb: { development: 256, stage: 256, production: 1024 }
    log_retention_days: { development: 7, stage: 30, production: 90 }
```

**Example 2: rules that no definition may break.**

```yaml
# rdk/house-rules.yaml
kind: policy
name: house-rules
description: What every function and bucket must keep to
must_be:
  s3-bucket:
    account_local: { all: true }
at_least:
  lambda:
    log_retention_days: { production: 365 }
at_most:
  lambda:
    timeout_seconds: { all: 60 }
```

**Example 3: the definition does not change.** It has no environment in it (DD-9), and says only what is special about
this function:

```yaml
# rdk/thumbnailer.yaml
kind: lambda
name: thumbnailer
description: Makes thumbnails of uploaded images
input: { aws: S3Event }
output: { type: Result }
timeout_seconds: 30
```

### The format

There are four blocks, `defaults`, `must_be`, `at_least` and `at_most`, all of one shape:

> kind → setting → environment type → value

- The environment types are the three that exist: `development`, `stage` and `production`. `all` means every type, and
  stands alone: `{ all: 256, production: 1024 }` is refused, since it would need a rule for which wins.
- A type that is left out gets nothing from this policy, and the next layer down decides.
- `all` is written even when there is only one value. So a setting has one shape, always a mapping. This follows the
  `inputs` of custom Terraform (DD-12), and leaves DD-12's one permitted mixture of shapes as the only one.
- Values are checked by the setting's own schema: `memory_mb: { all: 64 }` is refused as it is in a definition. Log
  retention takes only the numbers of days that CloudWatch does, and a limit has to be one of them, as rdk may use it.
- `at_least` and `at_most` are for numbers. For `true` or `false` there is `must_be`.
- Only settings that a kind marks as open to policy are accepted: the four above. Not `name` or `description`.
- A policy names kinds and environment **types**, never a resource or an environment. It therefore applies to every
  resource of the kind.

### Why values by type live here

By DD-9, a definition is the same in every environment. The policy is the only place where a value may differ, and it
differs by type, so that a second production environment is like the first.

One consequence: **a value in a definition holds everywhere.** With `memory_mb: 2048` in a definition, development gets
2048 too, and the policy's sizes no longer count for that function. DD-7 imagined named sizes for this
(`size: large`, whose meaning a policy gives by type). I recommend leaving them out. Lambda charges for use, so a big
function that is idle in development costs nothing. They become worth having with the first kind that costs money
while idle, and would be a new block in the same file.

## 2. Names

Names are `<project>-<environment>-<resource>`, and stay so. The project's name is the user's own choice, up to 20
characters. A company that wants `acme-shop-prod-photos` calls the project `acme-shop`.

**Why there is no naming scheme.** An earlier draft had one: a word in front, or the environment first. The owner has no
convention that needs it. It would change the permissions that deployments run with, as the deploy roles may touch only
what begins with this project's and environment's prefix. With the environment first, the prefix of `shop` would also
cover a project called `shop-admin` in the same account. The backlog has what a scheme would touch.

### Before the first deployment, and after

| Decide before the first deployment | Can change at any time |
|---|---|
| The project's name | Memory, timeout |
| Each environment's name, account and region | Log retention (a shorter one deletes older logs) |
| The state prefix | Policies, unless they change `account_local` |
| `account_local`, for each bucket | |

AWS cannot rename a function, a bucket or a role. With another project name the Terraform state is in another place too.
So a second copy of everything would be made, and the first left behind, with nothing managing it. Another account,
region or state prefix does the same to an environment.

### The guard

`rdk apply` refuses these changes before it writes anything:

```text
error: config.yaml: the project's name changed from "shop" to "store", so everything in dev, prod would get another name
  AWS cannot rename anything: what is already deployed would stay with nothing managing it, and the data in it would not move.
  if anything is deployed, undo the change. If nothing is, or you mean to leave it behind, run rdk apply --allow-renames. Nothing was written
```

It compares with what the last apply wrote for each deployment. It does not see a renamed environment or resource: that
looks like removing one and adding another, which is ordinary, and the plan shows it. DD-27 has the rest.

There is no supported way to move a deployed project to other names. It is a new deployment, with its data copied by hand.

## 3. Defaults and mandates

### The order

For each setting of each resource, in each environment, the last of these that says something wins:

1. rdk's own default
2. a policy's `defaults`
3. the definition
4. mandates (`must_be`, `at_least`, `at_most`), which are checked against the result

What a mandate does depends on who gave the value:

- **Nobody wrote it in the definition:** the mandate moves it, quietly but visibly in `rdk explain`. With rdk's 30 days
  and `at_least` 365 in production, production gets 365.
- **The definition says it, and breaks the mandate:** an error. rdk never changes what an author wrote.

This settles DD-7's open question of errors against clamping.

### Two policies

- **Two defaults** for one setting and type: an error, even if they are equal. Nothing says which should win.
- **Two mandates:** both must hold. `at_least` 90 and `at_least` 365 is 365. If they cannot both hold, it is an error.
- **A default outside a mandate:** no error. "30 everywhere, and at least 365 in production" is a sensible pair.

### Messages

```text
error: report.yaml: "log_retention_days" is 30, and the policy "house-rules" needs at least 365 in prod (production)
  a definition's value holds in every environment. Remove it, and each environment gets its own default; or write 365
  or more; or change at_least.lambda.log_retention_days in rdk/house-rules.yaml

error: sizes.yaml: "defaults.lambda.memory_mb" is also given for production by the policy "big-functions" (rdk/big-functions.yaml)
  keep one of the two

error: house-rules.yaml: "at_least.lambda.timeout_seconds" is 90 for production, and "at_most" in the policy "limits" (rdk/limits.yaml) is 60
  no value can meet both: change one of them

error: sizes.yaml: "defaults.lambda.memory" is not a setting that a policy can give
  for lambda they are log_retention_days, memory_mb and timeout_seconds
```

Every error is shown in one run, as today. Mandates are checked for the types of the environments that exist, or for
all three types if there are none yet.

### What a mandate is not

It is a rule for definitions, and not a security control. Whoever can merge a change to a definition can also change the
policy, unless `CODEOWNERS` says otherwise. AWS's own controls (service control policies) are the ones that hold
regardless.

### Custom Terraform

Policies do not reach into it. rdk cannot see what a module does with a value. A policy for `kind: terraform` is refused,
and the message says why. A module can already read `var.rdk.environment_type` and choose for itself. `rdk explain`
says that the policies stop at the module. Nothing else is planned.

### How a value reaches Terraform

There is one Terraform root for all environments, and a setting is written into it as a plain value. That stays so for
every value that is the same in all environments. One that differs becomes
`${var.settings["thumbnailer"]["memory_mb"]}`, with each environment's value in its existing variables file. A project
with no such value has no `settings` variable. (Tried with Terraform: the variable's type must be `any`, as
`map(any)` refuses numbers and `true` together.)

A reviewer sees a policy's effect in the pull request, in the diff of `environments/<env>.tfvars.json` and in the plan.

## 4. `rdk explain`

```text
$ rdk explain thumbnailer
thumbnailer is a lambda, defined in rdk/thumbnailer.yaml
memory_mb is 256 in dev and stage: a default of the policy "sizes" (rdk/sizes.yaml), in place of rdk's own 128
memory_mb is 1024 in prod: a default of the policy "sizes" (rdk/sizes.yaml), in place of rdk's own 128
timeout_seconds is 30 in every environment: written in rdk/thumbnailer.yaml, in place of rdk's own 10
log_retention_days is 7 in dev: a default of the policy "sizes" (rdk/sizes.yaml), in place of rdk's own 30
log_retention_days is 30 in stage: a default of the policy "sizes" (rdk/sizes.yaml)
log_retention_days is 365 in prod: the policy "house-rules" (rdk/house-rules.yaml) needs at least 365, in place of 90 from the policy "sizes"
names begin with shop-<environment>-. rdk-managed/README.md lists them
```

- It takes one resource. It reads the files, writes nothing and calls nothing.
- It says what lost as well as what won, so there is no `--trace`.
- `--log-format=jsonl` gives one record for each line, with the parts as fields. That comes with rdk's logger.
- It uses the same code that `rdk apply` uses to choose the values, so the two cannot disagree.
- With no environments yet, it answers for each environment type instead.
- Left out: connections and permissions, which the generated README lists already; and a filter by environment.

## 5. Keeping old defaults after an upgrade ("pins", DD-7's layer 2)

**Leave them out.** With policies there is a simpler way. If a new rdk raises the default memory to 256, the release notes
can say "to keep the old value, add this", with four lines of policy. That is visible, needs no new mechanism, and the
user can delete it later. It covers new resources as well as old ones, which a pin would not.

Pins as DD-7 has them also have a problem to solve first: rdk would have to remember an old value and generate from it.
Rule 13 says that earlier state never decides output.

Nothing here prevents them. A pin would be one more layer between 1 and 2. Neither a policy nor a pin helps when a
new version changes something in a module that is not a setting.

## 6. Policies shared between repositories (DD-16)

Not designed here, and not prevented:

- A policy file names nothing of its own repository, so it can be copied into another as it is.
- The source of a value is a file and a policy's name. A shared one has a longer name.
- "Every mandate must hold" needs no rule for whose wins. For defaults, DD-16's rule (local wins) can be added where
  this design has an error.

## 7. What an existing project sees when it upgrades

- **With no policy file, nothing that is deployed changes, and no bootstrap is asked for.** As with every upgrade, some
  generated files change: the Lambda module gets a variable for log retention, with the same 30 days.
- The definitions stay valid.
- The one new refusal is the guard's (section 2), and only when the project's name, or an environment's account, region
  or state prefix, changes.
- Adding defaults or mandates later needs no bootstrap: the apply role may already change functions, log groups and
  buckets of its own.
- An older rdk refuses a project that a newer one has written, as it does today. So it never ignores a policy.

## 8. Slices

Each is one pull request and useful by itself.

| | What | Touches | Live test in AWS |
|---|---|---|---|
| 1 | **Refuse to rename everything.** *Built.* The guard and `--allow-renames` | `internal/apply`, `cmd`, one message of the pipeline | No: it only refuses, before writing |
| 3 | **`rdk explain`,** for rdk's defaults and definitions. Defaults move into the schema, and rdk records what the author wrote | `schema`, `parse`, `kind/*`, `cmd`, a new package that chooses values | No: a test shows that the generated files are the same |
| 4 | **`log_retention_days` for functions,** as an ordinary setting, default 30 | `kind/lambda` and its module | Yes, short: an upgrade changes nothing, and a new value arrives |
| 5 | **Policies with `defaults`,** by environment type | the `policy` kind, the new package, `generate` | Yes: two environments of different types, and a value that moves from fixed to by type with an empty plan |
| 6 | **Mandates** | the new package, `docs/backlog.md` (closes "Requiring account-local buckets") | Yes, short: a moved default, and a bucket under `must_be` with an empty plan |

There is no slice 2: it was the naming scheme, and it is dropped.

**After slice 1, a real project can start.** Slices 3 to 6 can be added to it while it
runs, and replace nothing.

## 9. Decisions for the owner

1. **Names: decided on 27 December 2026.** Today's are fine: `<project>-<environment>-<resource>`. No scheme is built.
2. **When a definition breaks a rule, should rdk stop or correct it?**
   *Recommendation: stop with an error for what somebody wrote, and correct only a default.* Then a definition never says
   one thing while AWS has another.
3. **Named sizes: decided on 27 December 2026.** They are wanted, and are being designed.
4. **Leave out pins for old defaults?**
   *Recommendation: yes.* Release notes that give a short policy do the same job in the open.

## What changes in the earlier decisions

If this is accepted, DD-7 gets a note with these points:

- Its layers 1, 3, 4 and 5 stay in that order. Layer 2 is left out.
- "Mandate wins over everything" becomes: a mandate moves a default, and refuses a definition.
- The rule for mandates that meet each other is that all must hold.
- `--trace` and per-value loser lists are not needed: `explain` always says what lost.
- Its examples do not fit rdk today: tracing is always on, and there are no named sizes. `docs/goal.md` uses both, and
  gets the same correction.

## What was checked, and what was not

Checked by running the code: the silent rename, before the guard, and the form of the `settings` variable in Terraform. Read in the
code: the settings and where their defaults are, and every place that builds a name.

Not tried: anything in AWS. What a changed name would do to a deployed project is worked out from the generated files.
