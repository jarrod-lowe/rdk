# Policies

**Status:** approved on 27 December 2026. Slices 1 (DD-27) and 2 (DD-28) are built. It follows DD-7, and says where it departs from it.

A definition says what a resource needs by name, such as `size: large`. A policy says what the name means in each
type of environment. So a function can differ between stage and production, and its definition still says nothing about
environments (DD-9).

## The owner's case

A function that is large, with 384 MB in stage and 512 MB in production:

```yaml
# rdk/thumbnailer.yaml
kind: lambda
name: thumbnailer
description: Makes thumbnails of uploaded images
input: { aws: S3Event }
output: { type: Result }
size: large
```

```yaml
# rdk/sizes.yaml
kind: policy
name: sizes
description: What each size means
sizes:
  lambda:
    small: { memory_mb: { default: 128, prod: 256 } }
    large: { memory_mb: { default: 384, prod: 512 } }
```

`default` is the value for each type that is not listed. Here dev and stage both get 384.

**The keys are types, and not names of environments.** The types are `dev`, `stage` and `prod`. Often an environment has
the same name as its type. But with two production environments, `prod-eu` and `prod-us`, both have `type: prod`, and
both get the value under `prod`. An environment called `test` with `type: dev` gets the value for `dev`. A key such as
`prod-eu` is refused, and the message says why.

## In short

- A policy is a file in `rdk/`, `kind: policy`. It has two blocks: **`sizes`**, which definitions choose by name, and
  **`defaults`**, for what definitions leave out.
- `rdk explain <resource>` says what each value is, and which file it came from.
- A project with no policy deploys exactly what it did. No bootstrap is needed for any of this.
- Rules that no definition may break ("mandates", in DD-7) wait until a project needs one. They are described, and not planned.

## 1. Sizes

**A size sets a function's memory, and nothing else yet.** Memory also decides how much CPU a function gets, so it is
the whole of what Lambda calls size.

- *Timeout:* no. It follows from what the function does, and is the same in every environment. It stays a number in the
  definition.
- *Log retention:* no. How long to keep logs is the project's rule, and has nothing to do with one function's size. It
  belongs in `defaults`.

The setting is written out (`memory_mb`), so another can be added to a size later without a change of format.

**The names are free.** A project may have two sizes or six, and call them what it likes, by the rule for resource names.
A fixed list would make every project use the same number of steps. A spelling mistake is still caught, because a name
that is not defined is an error.

**rdk has no sizes of its own.** The numbers are a project's opinion. If rdk shipped them, a new version that
changed one would change what is deployed in every project. The error for a missing size shows the lines to add, so the
first one costs a minute.

**No `size` means what it means today:** `memory_mb` from the definition, or else the default, which is 128. There
is no "default size". A function that says nothing about size gets the ordinary default, which a project can change
(section 2).

**`size` and `memory_mb` together are an error.** They answer the same question, and a rule for which wins would have
to be remembered. A function that fits no size uses `memory_mb` alone, the same in every environment, or gets a size of
its own.

**A size must have a value for every environment that exists**, by its type or by `default`. If not, it is an error, even
if no function uses the size yet. The next value down would be rdk's 128, and a "large" function with 128 MB is
wrong without anyone noticing. A type that no environment has may be left out.

**Each kind has its own sizes.** `large` for a function and `large` for some later kind are two entries, under two kinds,
with that kind's own settings. A kind says which of its settings a size may set. Only a kind that has such a setting
accepts `size`.

**A bucket has nothing to size.** S3 takes what it is given, so `size` in an `s3-bucket` is refused, like any unknown
field. Custom Terraform has no sizes either, as rdk cannot see what a module would do with one. A module can read
`var.rdk.environment_type`, and choose for itself.

### Messages

```text
error: thumbnailer.yaml: "size" is "lareg", which no policy defines for lambda
  the sizes for lambda are large and small

error: thumbnailer.yaml: "size" is "large", and no policy defines any size for lambda
  add a file such as rdk/sizes.yaml:
    kind: policy
    name: sizes
    description: What each size means
    sizes:
      lambda:
        large: { memory_mb: { default: 384, prod: 512 } }

error: thumbnailer.yaml: both "size" and "memory_mb" are given
  keep "size", or keep "memory_mb", which is then the same in every environment

error: sizes.yaml: "sizes.lambda.large.memory_mb" has no value for the type dev, which the environment dev has
  add dev, or add default for every type that is not listed

error: sizes.yaml: "sizes.lambda.large.memory_mb" has the key "prod-eu", which is not a type of environment
  the keys are dev, stage, prod and default. The environment prod-eu has the type prod
```

Two policies that define one size for the same kind are an error too, which names both files.

## 2. Defaults

Some values are nobody's choice for one resource, but the project's for all of them. How long to keep logs is the first:

```yaml
# rdk/house.yaml
kind: policy
name: house
description: What holds unless a definition says otherwise
defaults:
  lambda:
    log_retention_days: { default: 7, prod: 365 }
```

A default is used where a definition says nothing. These earn their place beside sizes only because of such settings:
log retention should differ by type, and no function should have to ask for it.

- They can be given for `memory_mb`, `timeout_seconds` and `log_retention_days` of a function.
- **A type with neither its own value nor `default` gets the next thing down,** which is rdk's own default. That is
  different from a size, and on purpose: here nobody asked for anything, and rdk's own default is a sensible answer.
- Not for a bucket's `account_local`. It is already true unless a definition says otherwise, and changing it
  replaces the bucket.
- Two policies that give one default for the same type are an error.

### The order

For each setting of each resource, in each environment, the first of these that says something:

1. the definition: a number of its own, or its size
2. a policy's `defaults`
3. rdk's own default

**A value in a definition holds in every environment.** Only a size or a default can differ.

### `default` as a key

The types are a fixed list of three, and `default` is not one of them, so the two cannot be confused. `rdk` already
refuses an environment that is *named* `default`. A setting is always a mapping, even with one value:
`{ default: 256 }`.

## 3. Rules that no definition may break

DD-7 has "mandates": production's logs are kept for at least a year, or every bucket is account-local, whatever a
definition says. **They are left out until a project asks.** Whoever can change a definition can usually change the
policy as well. So in a small team such a rule only repeats what a review already sees. AWS's own controls (service control
policies) are the ones that hold regardless.

They would be one more block in the same file, of the same shape. What is decided for then:

- What a definition says is refused if it breaks a rule. rdk never changes what an author wrote.
- A default is moved to meet it.
- A size that breaks it is an error against the policies, and not against the function, as both are the project's
  own words.

## 4. How a value reaches Terraform

There is one Terraform root for all environments, and a setting is written into it as a plain value. That stays so for
every value that is the same in all environments. One that differs becomes
`${var.settings["thumbnailer"]["memory_mb"]}`, with each environment's value in its existing variables file. A project
with no such value has no `settings` variable. (Tried with Terraform: the variable's type must be `any`, as
`map(any)` refuses numbers and `true` together.)

A reviewer sees the effect of a policy in the pull request, in the diff of `environments/<env>.tfvars.json` and in the
plan.

## 5. `rdk explain`

```text
$ rdk explain thumbnailer
thumbnailer is a lambda, defined in rdk/thumbnailer.yaml
memory_mb is 384 in dev and stage: size "large" of the policy "sizes" (rdk/sizes.yaml), which has it as default
memory_mb is 512 in prod: size "large" of the policy "sizes" (rdk/sizes.yaml), for the type prod
timeout_seconds is 10 in every environment: rdk's own default
log_retention_days is 7 in dev and stage: a default of the policy "house" (rdk/house.yaml), in place of rdk's own 30
log_retention_days is 365 in prod: a default of the policy "house" (rdk/house.yaml), in place of rdk's own 30
names begin with shop-<environment>-. rdk-managed/README.md lists them
```

- It takes one resource. It reads the files, writes nothing and calls nothing.
- It says what lost as well as what won, so DD-7's `--trace` is not needed.
- `--log-format=jsonl` gives one record for each line, as with rdk's other commands.
- It uses the same code that `rdk apply` uses to choose the values, so the two cannot disagree.
- Left out: connections and permissions, which the generated README lists already.

## 6. Names

Names are `<project>-<environment>-<resource>`, and stay so. The project's name is the user's own choice, up to 20
characters. A company that wants `acme-shop-prod-photos` calls the project `acme-shop`.

**Why there is no naming scheme.** An earlier draft had one: a word in front, or the environment first. The owner has no
convention that needs it. It would change the permissions that deployments run with, as the deploy roles may touch only
what begins with this project's and environment's prefix. With the environment first, the prefix of `shop` would also
cover a project called `shop-admin` in the same account. The backlog has what a scheme would touch.

### Before the first deployment, and after

| Decide before the first deployment | Can change at any time |
|---|---|
| The project's name | Sizes, memory, timeout |
| Each environment's name, account and region | Log retention (a shorter one deletes older logs) |
| The state prefix | Policies |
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

## 7. The types of environment get shorter names

`development` and `production` become `dev` and `prod`; `stage` stays. They are the keys of every policy, so they should
be short, and like the names that appear in resources. Every existing project has to edit its environments for this, so
it comes before real projects exist.

- **The old words are refused**, with a message that gives the new one. Accepting both would leave two spellings for
  ever, and the comparisons below would have to know both.
- **Nothing that is deployed changes, and no bootstrap is needed.** The type is in no name, no tag and no role.
- **It reaches code that rdk does not own:** `RDK_ENVIRONMENT_TYPE` in the hooks, and `var.rdk.environment_type` in
  custom Terraform. A comparison with `"production"` there no longer tells production apart. So the first
  `rdk apply` after the upgrade, and no later one, warns about each line to look at. It refuses nothing, as the word can
  be right for another reason.
- **Production's approval cannot be lost on the way.** GitHub keeps the rule under the environment's name, which does not
  change. And the pipeline's scripts stop at a type that they do not know, where before they took it for one that needs no
  approval.

## 8. Left out

- **Pins (DD-7's layer 2),** which would keep an old default after an upgrade. The release notes can give the lines of
  policy that keep it. That is visible, and the user can delete it later. Also, a pin would have to be generated from what
  an earlier version did, which rule 13 forbids.
- **Policies shared between repositories (DD-16).** Nothing here prevents it: a policy names nothing of its own
  repository, so it can be copied as it is.

## 9. Slices

Each is one pull request and useful by itself.

| | What | Live test in AWS |
|---|---|---|
| 1 | **Refuse to rename everything.** *Built.* | No: it only refuses, before writing |
| 2 | **`dev` and `prod` as types.** *Built.* | Yes, short: an upgrade has an empty plan, and production still waits for approval |
| 3 | **Sizes,** for a function's memory: the `policy` kind, `size`, and values that differ by type | Yes: two types of environment, and a function that moves from `memory_mb` to a size of the same value with an empty plan |
| 4 | **`log_retention_days` and `defaults`** together | Yes, short: an upgrade changes nothing, and a new value arrives |
| 5 | **`rdk explain`** | No |

**Log retention waits until after sizes.** It is 30 days now and can be changed at any time. By itself it would only be
one more number in a definition. With `defaults` it does what it is for.

**`rdk explain` waits too.** With sizes alone there are three places a value can come from, and the variables files show the
result. It earns its place when `defaults` arrive. The code of slice 3 keeps where each value came from, from the start.

**A real project can start after slice 2.** The rest can be added while it runs, and replaces nothing.

## 10. Decisions

All made by the owner, on 27 December 2026:

1. **Names stay as they are.**
2. **Named sizes are the centre of policies.** The types are `dev`, `stage` and `prod`, with `default` for the rest.
3. **A size sets only a function's memory.** Timeout stays with the function, and log retention with the project.
4. **Every project names and defines its own sizes, and none is built in.** Then an upgrade of rdk can never change what
   `large` means.
5. **Rules that no definition may break wait,** until a project needs one.

## What changes in the earlier decisions

When sizes are built, DD-7 gets a note with these points:

- Its order of layers stays, without pins, and without mandates for now. A size counts as what the definition says.
- `size` and `memory_mb` together are refused, so no order is needed between them.
- `--trace` is not needed: `explain` always says what lost.
- Its example of a mandate, tracing, does not fit rdk today, as tracing is always on. `docs/goal.md` uses the same one.

## What was checked, and what was not

Checked by running the code: the silent rename, before the guard, and the form of the `settings` variable in Terraform.
Read in the code: the settings and where their defaults are, every place that builds a name, every use of the type, and
that an environment cannot be named `default`.

Not tried: anything in AWS.
