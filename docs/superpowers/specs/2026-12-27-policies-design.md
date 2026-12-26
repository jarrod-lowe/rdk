# Policies

**Status:** a proposal. Nothing here is built. It follows DD-7, and says where it departs from it.

A policy is a rule that holds for the whole project and not for one resource: "functions get 1024 MB in
production", "keep production's logs for a year", "every bucket is account-local". Today each of these is either
repeated in every definition or fixed inside rdk.

## In short

- A policy is a file in `rdk/`, `kind: policy`. It gives **defaults**, which a definition can replace, and
  **mandates**, which it cannot. Either can differ by environment type.
- `rdk explain <resource>` says what each value is and which file it came from.
- **Names are the one part that has to be settled before the first real deployment.** Everything else can be added to a
  running project later. So the *decision* on names comes first. The code for it may not be needed: see "Names".
- An existing project that adds no policy deploys exactly what it did. No bootstrap is needed for any of this, except
  by a project that chooses its own naming scheme.
- The first thing to build is a guard: today, changing the project's name after deploying gives no warning at all.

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

### What can vary already

Names are `<project>-<environment>-<resource>`. The project's name is the user's own choice, up to 20 characters. A
company that wants `acme-shop-prod-photos` can have it today, by calling the project `acme-shop`.

So a naming setting would add only two things:

```yaml
# rdk/names.yaml
kind: policy
name: names
description: The company first, then where it runs
naming:
  starts_with: acme          # optional, 1 to 10 characters, by the rule for names
  environment_first: true    # optional; false by default
```

For the project `shop`, the environment `prod` and the function `thumbnailer`:

| Setting | Function | Log group |
|---|---|---|
| none (today) | `shop-prod-thumbnailer` | `/shop/prod/thumbnailer` |
| `starts_with: acme` | `acme-shop-prod-thumbnailer` | `/acme/shop/prod/thumbnailer` |
| `environment_first: true` | `prod-shop-thumbnailer` | `/prod/shop/thumbnailer` |
| both | `acme-prod-shop-thumbnailer` | `/acme/prod/shop/thumbnailer` |

**My advice is not to build this unless there is a naming convention that you have to follow.** It changes the
permissions that deployments run with, for a small gain.

### Why no more than that

The deploy roles may touch only what begins with this project's and environment's prefix. For a bucket, there are
moments when the name is the only thing that holds them: S3 ignores a bucket's tags until a setting is turned on
(DD-21). So these rules cannot bend:

- The project and the environment are both in the name, and before the resource. A scheme with the resource first, or
  with no environment, cannot be protected.
- There is no free template such as `{env}_{name}`. It would be an expression (rule 9), and rdk would have to work out
  whether each one is safe.
- Endings that AWS requires, such as `-<account>-<region>-an` on a bucket, stay as they are.
- The IAM path of roles (`/rdk/<project>/<environment>/`), the two tags and the place of the Terraform state do not
  follow the scheme. They already tell projects apart exactly.

**`environment_first` has a price.** Two projects in one AWS account, `shop` and `shop-admin`, have the prefixes
`prod-shop-` and `prod-shop-admin-`. The first covers the second. With the project first, `shop-prod-` and
`shop-admin-prod-` do not overlap. Tags still keep the two apart, except for buckets at the moments described above.
rdk cannot see another repository, so it can only document this.

### How the permissions follow

The backlog expects new parameters in the roles stack and a higher `RolesVersion`. That would warn every existing project
until an administrator ran a bootstrap. There is a cheaper way. A scheme is only fixed words, the project and the
environment, and the template already knows the last two. So rdk writes the scheme into the text of `roles.yaml`, as it does
with `permissions` (DD-23):

- Without a scheme, `roles.yaml` is the same, byte for byte. `RolesVersion` stays 3 and nobody has to do anything.
- With one, the project has its own `roles.yaml` from its first bootstrap.

These also build `<project>-<environment>` for themselves, and would have to ask the scheme: `bootstrap.NamePrefix`;
`${prefix}` in `permissions` and `access`; the check in `internal/perm` for names written out; and the lines in
`bootstrap.sh` and `check-bootstrap.sh` that fill in `${prefix}`. The size of the policies grows little: 8 places in the
apply role, 11 characters each at most, with over 5,000 to spare. The sums for the longest names must include the word.

### Length and uniqueness

Nothing new is needed. rdk already checks every name in every environment, and never shortens one. What changes is the room:

| | Limit | Left for the resource's name, `shop` in `prod` | With `starts_with: acme` |
|---|---|---|---|
| Account-local bucket | 63, of which AWS's ending takes up to 31 | 22 | 17 |
| Global bucket | 63, of which the account takes 13 | 40 | 35 |
| Function, role | 64; a function's name in rdk has at most 32 | 32 | 32 |

A name that is too long is `name-not-possible`, as today. Its hint must then also mention `starts_with`. A name that is
used twice is `name-clash`, as today.

### Before the first deployment, and after

| Decide before the first deployment | Can change at any time |
|---|---|
| The project's name | Memory, timeout |
| Each environment's name | Log retention (a shorter one deletes older logs) |
| The naming scheme | Policies, unless they change `account_local` |
| `account_local`, for each bucket | |

AWS cannot rename a function, a bucket or a role. What a change would do after deploying:

- **The scheme:** Terraform would want to replace everything. The new roles may not touch the old names, so it would
  stop part of the way, and a bucket with objects cannot be deleted anyway.
- **The project's name:** worse, as the state moves too. A second copy of everything would be made, and the
  first left behind, with nothing managing it.

In both cases the pipeline stops first, because the roles with the new names do not exist. But its message tells
an administrator to bootstrap, and doing that opens the way to the damage. I tried the change with today's code:
`rdk apply` renamed everything in a project with two environments, and exited 0 without a word about it.

**So `rdk apply` should refuse.** It compares the name of each environment's apply role with the one in the files that
it wrote last time (`rdk-managed/pipeline/environments.json`), before it writes anything:

```text
error: config.yaml: the names of everything in dev and prod would change: shop-dev-… becomes store-dev-…
  AWS cannot rename what is deployed: it would be replaced or left behind, and data in buckets does not move.
  if anything is deployed, put the old name back. If nothing is, run rdk apply --allow-renames. Nothing was written
```

rdk never knows whether something is deployed, since it does not call AWS, so it asks. Reading old output as a safety
check, and never to decide new output, is what rule 13 allows. If the old file is missing or unreadable, nothing is
compared. The guard does not see a renamed environment or resource: that looks like removing one and adding another,
which is ordinary, and the plan shows it.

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
names begin with shop-<environment>-: rdk's own scheme. rdk-managed/README.md lists them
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
- The one new refusal is `--allow-renames`, and only when names change.
- Adding defaults or mandates later needs no bootstrap: the apply role may already change functions, log groups and
  buckets of its own.
- Only a naming scheme needs one, and a new project has its first bootstrap anyway.
- An older rdk refuses a project that a newer one has written, as it does today. So it never ignores a policy.

## 8. Slices

Each is one pull request and useful by itself.

| | What | Touches | Live test in AWS |
|---|---|---|---|
| 1 | **Refuse to rename everything.** The guard and `--allow-renames` | `internal/apply`, `cmd` | No: it only refuses, before writing |
| 2 | **A naming scheme.** Only if decision 1 asks for it | `naming`, `bootstrap`, `perm`, two scripts, the new `policy` kind | **Yes, a full one:** bootstrap, deploy, change, destroy, and a second project whose prefix overlaps |
| 3 | **`rdk explain`,** for rdk's defaults and definitions. Defaults move into the schema, and rdk records what the author wrote | `schema`, `parse`, `kind/*`, `cmd`, a new package that chooses values | No: a test shows that the generated files are the same |
| 4 | **`log_retention_days` for functions,** as an ordinary setting, default 30 | `kind/lambda` and its module | Yes, short: an upgrade changes nothing, and a new value arrives |
| 5 | **Policies with `defaults`,** by environment type | the `policy` kind, the new package, `generate` | Yes: two environments of different types, and a value that moves from fixed to by type with an empty plan |
| 6 | **Mandates** | the new package, `docs/backlog.md` (closes "Requiring account-local buckets") | Yes, short: a moved default, and a bucket under `must_be` with an empty plan |

**After slice 1, and 2 if it is wanted, a real project can start.** Slices 3 to 6 can be added to it while it
runs, and replace nothing.

## 9. Decisions for the owner

1. **Do you need names that today's rule cannot give?** They are `<project>-<environment>-<resource>`, and the project's
   name can hold a company or team, as in `acme-shop`.
   *Recommendation: no, unless you have a convention to follow, such as the environment first.* It touches the
   permissions of deployments for little gain. If yes, slice 2 must come before your first real deployment. If no, choose
   the project's name with care. A scheme can still come later, for projects that are new then.
2. **When a definition breaks a rule, should rdk stop or correct it?**
   *Recommendation: stop with an error for what somebody wrote, and correct only a default.* Then a definition never says
   one thing while AWS has another.
3. **Leave out named sizes (`size: large`) for now?**
   *Recommendation: yes.* A number in a definition then holds in every environment. For Lambda that costs almost nothing.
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
- The backlog's entry on name prefixes changes: text in the template, and no parameters or new `RolesVersion`.

## What was checked, and what was not

Checked by running today's code: the silent rename, and the form of the `settings` variable in Terraform. Read in the
code: the settings and where their defaults are, every place that builds a prefix, and what the bootstrap check compares.

Not tried: anything in AWS. What a changed scheme would do to a deployed project is worked out from the roles'
permissions. The overlap that `environment_first` brings is worked out from the same.
