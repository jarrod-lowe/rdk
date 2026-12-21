# Environments and the Naming Policy Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Environments are declared as `kind: environment` definitions. Every physical name comes from a naming policy that kinds ask through a request describing data, shape and uniqueness. `rdk apply` generates one Terraform root that any environment can be deployed from, using a generated variables file per environment.

**Architecture:** A new leaf package `internal/naming` holds the request types, the `Namer`/`Policy` interfaces, the default policy, an independent checker and the clash tracker. A new non-resource kind `environment` is parsed like `config`. Resource kinds gain an optional `kind.Named` capability listing the names they need, each tied to one module input. `apply.Run` runs the namer for every resource in every environment before connections are resolved and produces a names table. Connections read physical names from that table (for value lengths). Generate turns the table into `environments/<env>.tfvars.json`, and module calls read their names from `var.names`.

**Tech Stack:** Go 1.26, goccy/go-yaml, OpenTofu or Terraform for validation, AWS provider `~> 6.0`.

**Design spec:** `docs/superpowers/specs/2026-12-22-environments-naming-design.md`. **Decisions:** DD-7 (residual closed), DD-9, DD-11 step 3.

**Standing rules for implementers:** test first, showing each behavioural failure; no panics in library code; no mutable package-level test seams (pass dependencies, as `connect.resolve(defs, lookup)` does); every new diagnostic code goes in `internal/diag/codes.go` (constant and `all`, plus `IsWarning` for warnings) and `docs/errors.md`; every new field has a description and an example (DD-13); output is deterministic (DD-1) and independent of definition order (the shuffle tests in `order_test.go` must keep passing and should cover the new inputs); IAM policies use `data "aws_iam_policy_document"`; British English in prose.

---

## File Structure

**New:**

- `internal/naming/naming.go`: `Environment`, `NameData`, `NameShape` (`Style`, `Global`, lengths, `Forbidden []Affix`), `NameRequest` (`Data`, `Shape`, `Namespace`), `Namer`, `Policy`.
- `internal/naming/default.go`: the default policy.
- `internal/naming/check.go`: `Check(shape, name) error`, the policy-independent check; the clash tracker used by `Namer` implementations and by rdk's own re-check.
- `internal/naming/namespace.go`: helpers that build namespace strings (`AWS(service string, parts ...string)`), so kinds that share a namespace build the same string.
- `internal/kind/environment/environment.go`: the `environment` kind.
- `testdata/golden/environments/`: a golden case with two environments.

**Modified:**

- `internal/kind/kind.go`: the optional `Named` capability; `Offerer.Effects` gains the target's physical names.
- `internal/kind/register.go`: registers `environment`.
- `internal/kind/lambda/`, `internal/kind/s3bucket/`: name needs; `ModuleCall` stops setting names; Lambda module takes `role_name` and `log_group_name`.
- `internal/connect/connect.go`: `Resolve(defs, names)`.
- `internal/apply/apply.go`: collects environments, runs the namer, warns `no-environments`.
- `internal/generate/tfjson.go`, `generate.go`, `readme.go`, `static/README.md`: variables, provider, per-environment variables files, names from `var.names`, README sections.
- `internal/diag/codes.go`, `docs/errors.md`: `no-environments`, `number-not-string`, `name-not-possible`, `name-clash`.
- `golden_test.go`, `order_test.go`: the new golden case; environments in the shuffles.
- Docs: DD-7, DD-9, DD-11, `goal.md`.

---

## Task 1: The naming package

Pure Go with no dependency on any other `internal` package: it returns plain errors, and the caller turns them into diagnostics.

- [x] **Step 1: Types.** As in the spec: `Environment{Name, Type, Account, Region}`; `NameData{Project, Environment, Resource, Qualifier}`; `Style` (`Flat`, `Path`); `Affix{Prefix bool; Text string}` (or two slices; choose and document); `NameShape{Style, Global, MinLength, MaxLength, Forbidden}`; `NameRequest{Data, Shape, Namespace}`; `Namer{Name(NameRequest) (string, error); Clashes() []Clash}`; `Policy{NewNamer() Namer}`. A `Clash` names both requests and the shared name. `Shape.Valid()` rejects min > max, min < 1, and unknown styles.
- [x] **Step 2: `Check(shape, name)`.** Flat: `^[a-z0-9]+(-[a-z0-9]+)*$` (no leading, trailing or doubled dash); Path: `/`-prefixed segments each matching Flat. Length within bounds; no forbidden prefix or suffix. Errors say which rule and the numbers. Tests per rule.
- [x] **Step 3: Clash tracker.** `Tracker.Add(req, name)`; `Tracker.Clashes()` returns every pair of equal names in one namespace, sorted by (namespace, name, then the requests' data), so the result does not depend on the order of `Add`. Three requests sharing a name give the pairs deterministically (document: each later-sorted request against the first). Test with shuffled insertion orders.
- [x] **Step 4: Default policy.** `Default{}`; `NewNamer()` returns a namer that builds Flat `<project>-<env>-<resource>[-<qualifier>]`, adding `-<account>` before the qualifier when `Global` (choose order and document it; the spec table shows the account last when there is no qualifier); Path `/<project>/<env>/<resource>[/<qualifier>]`. It then runs `Check`, returning an error naming the length and limit (and the name it would have produced) rather than truncating; it records the name in a tracker; `Clashes()` delegates. Tests: each style, global, qualifiers, too long, forbidden affix (e.g. a resource named so the bucket name would end `-an`? impossible with an account suffix; use a constructed shape), stability (the name for a request is the same whatever was asked before).
- [x] **Step 5: Namespaces.** `AWS(service string, parts ...string) (string, error)` joins with `/` after an `aws/` prefix and rejects empty parts and any `/` in the service or a part. Kinds use it (and handle the error): `AWS("iam-role", account)`, `AWS("lambda-function", account, region)`, `AWS("log-group", account, region)`, `AWS("s3-bucket")`.
- [x] **Step 6:** gates; commit `feat(naming): name requests, the default policy, checks and clashes`.

## Task 2: The environment kind

- [x] **Step 1:** `internal/kind/environment`: a `Kind` (not a `Resource`), fields `name` (identifier, `MaxLen` 8), `description`, `type` (`Choices`: `development`, `stage`, `production`), `account` (string, `^[0-9]{12}$`), `region` (string, pattern `^[a-z]{2}(-gov)?-[a-z]+-[0-9]$`), each with description and example. Register it.
- [x] **Step 2: `number-not-string`.** An unquoted account arrives as a YAML number. Find where parse reports a type mismatch and make this field's case its own code, with the hint showing the quoted form built from the number as written where possible (note that a leading zero is already lost: say so in the hint). Test with `account: 123456789012` and `account: 012345678901`.
- [x] **Step 3: Environments from definitions.** A helper (in `apply` or a small function in the environment package taking attrs) returns `[]naming.Environment` sorted by name. Shared name space: a test that an environment and a bucket both named `stage` give the existing duplicate-name error.
- [x] **Step 4: `no-environments`** (warning, `IsWarning`, docs row under Warnings): `apply.Run` adds it to `Result.Warnings` when no environment is defined, and still generates. Run-level test.
- [x] **Step 5:** `connections:` on an environment gives `connections-not-accepted` (test). Gates; commit `feat(kind): environments`.

## Task 3: Kinds ask for names; apply runs the namer

- [x] **Step 1: `kind.Named`.**

  ```go
  // Named is an optional capability of a Resource: the physical names it needs.
  type Named interface {
      Resource
      // NameNeeds lists the names the kind needs in env. Input is the module
      // input that receives the name; Label is for messages and the README only.
      NameNeeds(attrs map[string]any, env naming.Environment) ([]naming.Need, error)
  }

  // naming.Need (in package naming, since kinds import naming and kind
  // imports the kinds):
  type Need struct {
      Input     string
      Label     string
      Shape     naming.NameShape
      Namespace string
      Qualifier string
  }
  ```

  The spine fills `NameData` (project, environment, resource); kinds never see the project name.
- [x] **Step 2: Lambda.** Needs: `name` (label "function", Flat, 1–64, `AWS("lambda-function", account, region)`), `role_name` ("execution role", Flat, 1–64, `AWS("iam-role", account)`), `log_group_name` ("log group", Path, 1–512, `AWS("log-group", account, region)`). **Moved to Task 4:** module: `aws_iam_role.this.name = var.role_name`; `aws_cloudwatch_log_group.this.name = var.log_group_name`; new variables with descriptions. `ModuleCall` no longer sets `name`; `zip_path` still uses the logical name.
- [x] **Step 3: S3.** Need: `name` ("bucket", Flat, `Global`, 3–63, forbidden `xn--`, `sthree-`, `amzn-s3-demo-` prefixes and `-s3alias`, `--ol-s3`, `--x-s3`, `--table-s3`, `-an` suffixes, `AWS("s3-bucket")`). **Moved to Task 4:** `ModuleCall` copies attrs except `name`.
- [x] **Step 4: The names table.** (`apply.NameTable`, exported so the order tests can drive it; `naming.Table` holds the result. Every error is reported in one run: naming errors are joined with connection errors as one sorted set. From Task 5, only the checks that read physical names (value lengths) are held back when naming failed.) In `apply.Run`, after parse and before `connect.Resolve`: for each environment (sorted), each definition whose kind is `Named` (sorted), each need: build the request, call the namer; then `Clashes()`; then rdk's own re-check: `naming.Check` on each answer and a fresh tracker over every answer (a failure here is an internal error: the policy broke its promise). Result: `naming.Table` (environment → resource → input → name), with accessors that return sorted slices. Errors: `name-not-possible` per failed request (file, field `name`, summary with environment, label, the name if any, length and limit; hint: shorten the resource name, project name or environment name, giving the room left); `name-clash` naming both definitions' files (fill `NameRequest.Tag` with the label so a `Clash` says which request each side was). A clash between different resources or environments is the user's (`name-clash`, hint: rename one; the default policy allows dash-joined collisions such as env `prod` + resource `eu-api` against env `prod-eu` + resource `api`); a clash between two requests of the same resource in the same environment is an rdk bug and an internal error. Report all, sorted, as for connection errors.
- [x] **Step 5: Tests.** Default policy end to end: a bucket name too long in one environment and fine in another gives one `name-not-possible` naming the environment; a fake policy (passed in, not a global: `run` already takes a resolver; give it a policy too) that returns duplicate names gives `name-clash`; a fake policy returning an invalid name gives an internal error. Shuffle tests include environments.
- [x] **Step 6:** gates; commit `feat: kinds ask the naming policy for physical names`.

## Task 4: Terraform for any environment

- [x] **Step 1: Root files.** `generate.Build(defs, graph, names naming.Table, ctx)` takes the table as a parameter (not in `Context`, which kinds receive). `generate.Environments(defs)` is the one sorted list of environments (`apply.environments` delegates to it; apply imports generate, not the reverse). `kind.Named` gains `NameInputs() []string` (sorted; a per-kind test checks it against `NameNeeds`) so the root module is wired without an environment and identically in every one.
  - `variables.tf.json`: `variable "environment"` (object: name, type, account, region; description) and `variable "names"` (`map(map(string))`; description).
  - `providers.tf.json`: `provider "aws" { region = var.environment.region, allowed_account_ids = [var.environment.account] }`.
  - `main.tf.json`: each name input of a `Named` kind is `${var.names["<resource>"]["<input>"]}`, merged with `mergeInputs` (a clash with a `ModuleCall` input is an internal error).
- [x] **Step 2: `environments/<env>.tfvars.json`**, one per environment: `{"environment": {...}, "names": {...}}` from the table; deterministic JSON. None when there are no environments. Loop over the environment **definitions** (`apply.environments`), not `Table.Environments()`: that lists only environments that have a name, so an environment with no named resource would get no file.
- [x] **Step 3: Golden cases.** Existing cases regenerate (no environments: no variables files; read every diff). New `testdata/golden/environments/`: two environments (`dev`, development; `stage`, stage) in one account, a Lambda connected to a bucket. `TestTerraformValidate` covers it. Additionally, in that test or a new one guarded like it, run `terraform plan` is impossible offline; instead `terraform validate` plus a check that every `var.names[...]` reference in `main.tf.json` has an entry in every variables file.
- [x] **Step 4:** gates; commit `feat(generate): one root, a variables file per environment`.

## Task 5: Connections use the physical names

- [x] **Step 1:** `Offerer.Effects` gains `names []string`: the target's physical name for its `name` input in each environment, sorted (choose the smallest shape that serves; document why only the primary name). `connect.Resolve(defs, connect.Names{Table, Environments, Failed})`: the environments come from the definitions; `Failed` (set when naming reported errors) skips `CheckReceived`, the size check that reads names, so a too-long bucket gives no misleading size error.
- [x] **Step 2: S3.** `BUCKET_NAME` length is `Between(shortest, longest)` over the names; `BUCKET_ARN` is `Between(len("arn:aws:s3:::")+shortest, len("arn:aws-us-gov:s3:::")+longest)`. With no environments: `AtLeast(len(target))` for the name, so the Lambda's size check warns rather than guessing (record this in the spec, which said "the bounds of the formula": the policy is now opaque, so there is no formula to take bounds from).
- [x] **Step 3: Tests.** Update the realistic boundary tests to use environments and real names; recomputed (project `demo`, `dev`/`stage`, 3-byte names): 39 fit, 40 could exceed, 45 will exceed; 20-byte names: 23 fit, 24 could exceed, 26 will exceed. Recorded in the test.
- [x] **Step 4:** gates; commit `feat(connect): value lengths from the physical names`.

## Task 6: The README

- [x] **Step 1:** An **Environments** section: name, type, account, region, description, sorted by name. With none, one line saying none are defined and how to add one.
- [x] **Step 2:** Per resource, its physical names per environment, with the label ("function: acme-dev-thumbnailer"). Keep it a compact list; markdownlint clean. Done as a "Physical names" section, a nested list per resource then environment, items in module-input order; the deploy section appears only when environments exist, and the build step stays described once, in the static intro.
- [x] **Step 3:** A short "Deploying by hand" note: per environment, `terraform workspace select -or-create <env>` then `terraform apply -var-file=environments/<env>.tfvars.json`, until the pipeline exists (DD-8).
- [x] **Step 4:** gates; commit `feat(generate): environments and physical names in the README`.

**Review fixes** (commit `fix: state outside the managed dir; workspace guard; per-target unknown lengths; review fixes`): the root declares a local backend in `.rdk/state/` (replaced by the S3 backend at bootstrap) and `rdk apply` refuses with `state-in-managed-dir` if state is in `rdk-managed/terraform`; a `terraform_data` precondition requires the workspace to match `var.environment.name`, with `required_version >= 1.4`; naming failures give per-target unknown lengths instead of the global `connect.Names.Failed`, and the size check always runs; README names follow the kind's declaration order and the description is Markdown-escaped; the S3 minimum length is the shape's; no size warning without environments; a missing name input is an internal error.

## Task 7: Documentation

- [x] **Step 1:** DD-7: mark the residual "provider naming rules are unvalidated until the policy exists" resolved by this slice. DD-9: environments exist as definitions. DD-11 step 3: complete. `goal.md` Environments: closed type set, labels deferred.
- [x] **Step 2:** `docs/errors.md` has every new code; spec status "implemented".
- [x] **Step 3:** cspell and markdownlint on changed Markdown; add genuine new words to `cspell.json` as single inserted lines.
- [x] **Step 4:** commit `docs: record environments and the naming policy`.

---

## Final verification

- [x] **Step 1:** Fresh repo built from this branch's binary: project `fv`, environments `dev` (development) and `stage` (stage) in the sandbox account and region, a Lambda with `read-only` on a bucket. Handler as in the connections verification (list ok, put denied).
- [x] **Step 2:** `rdk apply`; build; for each environment, `terraform workspace select -or-create <env>` and `apply -var-file=environments/<env>.tfvars.json` with `AWS_PROFILE=sandbox`. Both stacks coexist; physical names match the README; each Lambda lists its own bucket and is denied a put; the log group is the policy's path name and receives the function's logs.
- [x] **Step 3:** `terraform plan` per environment shows no changes. A variables file naming another account (`111111111111`) is refused by the provider before any change.
- [x] **Step 4:** Destroy both workspaces; confirm every function, role, log group and bucket is gone with `AWS_PROFILE=sandbox-ro`; empty the scratchpad.

  Done 2026-12-22 in the sandbox (385898312997, ap-southeast-2), project `fv`, environments `dev` (development) and `stage` (stage) in one account, Lambda `lister` with `read-only` on bucket `photos`:
  - Before deploying, both guards refused with read-only plans: the `dev` workspace with `stage`'s variables file failed the workspace precondition, and a variables file naming account `111111111111` failed with "AWS account ID not allowed".
  - Each environment applied 9 resources. The stacks coexisted: `fv-dev-lister` / `fv-stage-lister`, roles of the same names, buckets `fv-dev-photos-385898312997` / `fv-stage-photos-385898312997`, log groups `/fv/dev/lister` / `/fv/stage/lister`.
  - Each invocation returned `{"list":"ok","put":"AccessDenied"}` for its own bucket; its environment held that environment's bucket name and ARN; the `probed` log line, with `request_id` and `trace_id`, arrived in the policy's log group.
  - State was in `.rdk/state/dev` and `.rdk/state/stage`; it survived a further `rdk apply`, and after `terraform init` each workspace's `terraform plan` found no differences.
  - `terraform destroy` removed 9 resources per environment; every function, role, log group and bucket confirmed gone; scratchpad emptied.

- [ ] **Step 5:** Record the results here; push; open the PR; wait for CI and a Codex receipt naming the head commit.
