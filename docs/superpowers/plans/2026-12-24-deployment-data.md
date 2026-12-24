# Deployment Data Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use
> superpowers:subagent-driven-development (recommended) or
> superpowers:executing-plans to implement this plan task-by-task. Steps use
> checkbox (`- [ ]`) syntax for tracking.

**Goal:** Per-deployment data (repository identity and ids, account numbers,
regions, reviewers, state prefix) moves out of the definitions into committed
deployment files, `rdk/deployments/<host>/<owner>/<repo>.yaml`. `rdk apply`
validates every one and generates one JSON file per deployment,
`rdk-managed/deployments/<host>/<owner>/<repo>.json`; everything else it
generates is data-free. The pipeline, `bootstrap.sh` and `github.sh` choose the
deployment for the repository they run in, and fail without one. Someone running
their own copy from their own GitHub account adds their own file, merges from
upstream without conflicts, and passes the drift check.

**Architecture:** A new `internal/deployment` package owns the file's path
rules, schema, parsing and its checks against the definitions, and produces a
resolved `deployment.Deployment` per file. Generation takes the data-free
definitions plus a list of deployments. To keep every commit building, the
consumers are moved onto that model first, fed by a temporary adapter that
builds one deployment from today's `config.yaml` and environment fields (Task
2); each consumer then becomes data-free and reads the JSON (Tasks 3 to 8); Task
9 replaces the adapter with the real files, removes the old fields and adds the
"moved" errors. The adapter never ships: it is deleted in the same PR it is
added in.

**Tech Stack:** Go 1.26, bash (shellcheck-clean) with `jq`, GitHub Actions YAML,
Terraform 1.17 with the S3 backend, CloudFormation, the AWS CLI and the `gh` CLI
in the generated scripts.

**Design spec:** `docs/superpowers/specs/2026-12-24-deployment-data-design.md`
(all of its Decisions and Settled points). **Decisions:** DD-1, DD-14,
DD-15, DD-11 step 4; `docs/superpowers/specs/2026-12-22-deployment-design.md`
for what exists today.

**Standing rules for implementers:** test first, showing each behavioural
failure; no panics (failures are bubbled errors or diagnostics with controlled
exit codes); no mutable package-level test seams; every new diagnostic code in
`internal/diag/codes.go` (`all`, `IsWarning` where a warning) and
`docs/errors.md`, and every retired code removed from both; every new field has
a description and an example; output deterministic and independent of definition
and deployment file order (extend `order_test.go`); golden files are updated
only after reading the diff, and each task lists the golden changes it expects
(anything else is a bug to explain before committing); generated scripts are
bash with `set -euo pipefail`, shellcheck-clean, with no construct that hides a
failed command from `set -e`, and are tested against fake `aws`, `gh`, `git` and
`terraform`; IAM policies in CloudFormation are policy documents in the
template, and in Terraform `aws_iam_policy_document`, never assembled strings or
`jsonencode`; third-party actions pinned to a full commit SHA with the version
in a comment; workflow permissions least-privilege per job; a remote URL is
never printed (it may hold credentials); no secrets or credentials in generated
files or output; British English; do not touch files you did not change; stage
only your own files, by name; each commit ends with the session's
`Co-Authored-By` and `Claude-Session` trailers; if `git commit` fails on
signing, stop and report with the files staged.

**Gates (every task):** `gofmt -l .` empty, `go vet ./...`, `go build ./...`,
`go test -race ./...` with shellcheck, actionlint (v1.7.12), cfn-lint (1.64.0),
jq and OpenTofu or Terraform installed so their tests run rather than skip;
`npx --yes markdownlint-cli2` and `npx --yes cspell@10 lint --no-progress` on
changed Markdown.

**Reviews:** an Opus review of the task's diff after Tasks 4, 7 and 9 (and of
the whole branch before the PR), against the spec and these rules; fix what it
finds before the next task. Tasks marked **security** change what decides which
role is assumed, a trust policy's inputs, or the bucket policy's inputs: their
review also checks, line by line, that no repository other than the deployment's
own can reach the roles, and that a missing or malformed deployment fails
closed.

---

## Before Task 1: the open points (settled 2026-12-24)

The user agreed every proposal below, with one change: scripts do not parse
`origin` (see "Selection" in the spec). The answers are recorded in the spec's
"Settled points". This section is kept as a record of what the tasks assume.

- **`state.profile`** (Tasks 1, 9): `aws.state_profile` in the deployment file,
  optional, default `standard`.
- **Global names** (Task 6): the account comes from a Terraform variable filled
  from the JSON; names hold the placeholder `{account}`, which the root
  replaces.
- **Checks that need data** (Tasks 2, 6): state prefix room, ARN partition, and
  clashes keyed by real numbers run per deployment file in `rdk apply`.
- **Two account names, one number** (Tasks 6, 7): allowed; per-deployment name
  checks use the numbers; `bootstrap.sh` notes when another account name shares
  its number.
- **Stack parameter files** (Task 7): move into the JSON; `bootstrap.sh` writes
  them to a temporary directory; the bootstrap check compares with the JSON;
  `roles.yaml` and `account.yaml` unchanged.
- **Per-account README** (Task 7): account names, commands with placeholders,
  and a pointer to `rdk-managed/deployments/`.
- **Hosts other than github.com** (Task 1): refused by `rdk apply` with
  `deployment-host-unsupported` until supported.
- **Selecting in scripts** (Tasks 7, 8), changed from the proposal: scripts do
  not parse `origin`. `bootstrap.sh` uses the only deployment file that mentions
  its account name, and requires an argument (`bootstrap.sh github.com/acme/app`)
  when more than one does, with an error listing them; `github.sh` selects by
  `gh repo view --json nameWithOwner` on host github.com and fails if no
  deployment file matches.
- **Capitalisation** (Tasks 1, 9): `rdk apply` refuses paths that differ only by
  case; a case-only match with `origin` warns.
- **`origin` in `rdk apply`** (Task 9): warning `deployment-missing-for-origin`
  when `origin` is a recognised repository with no file.
- **Hooks' environment** (Task 4): add `RDK_ACCOUNT_NAME`; `RDK_ACCOUNT` stays
  the number.

## File map

- `internal/deployment/` (new): path rules, schema, parse, checks, `Deployment`
  model, JSON document.
- `internal/parse/parse.go`: `rdk/deployments/` is not a definitions
  subdirectory (Task 9).
- `internal/kind/config/config.go`: loses `repository`, the ids and `state`;
  moved errors (Task 9).
- `internal/kind/environment/environment.go`: `account` becomes an account name;
  loses `region`, `reviewers`; moved errors (Task 9).
- `internal/naming/`: namespaces keyed by account name; global names use the
  `{account}` placeholder (Task 6).
- `internal/apply/environments.go`, `apply.go`, `names.go`: load and check
  deployment files; per-deployment checks; origin warning (Tasks 2, 6, 9).
- `internal/generate/generate.go`, `tfjson.go`, `readme.go`: take deployments;
  per-deployment JSON; data-free backend, variables, provider, README (Tasks 2,
  3, 5, 6).
- `internal/pipeline/pipeline.go`, `static/`: `environments.json` data-free;
  scripts read the selected JSON; check job's notice (Tasks 4, 5, 10).
- `internal/bootstrap/`: directories by account name; parameters from the JSON;
  `bootstrap.sh` and `github.sh` select a deployment (Tasks 7, 8).
- `internal/gitremote/`: returns the host with owner and name (Task 9).
- `internal/initialize/`: seed config without repository lines; writes the
  deployment file (Tasks 9, 11).
- `internal/diag/codes.go`, `docs/errors.md`: new and retired codes, per task.
- `testdata/golden/{bootstrap,environments,pipeline}/`: deployment files and
  generated JSON.
- `order_test.go`, `golden_test.go`, `pipeline_golden_test.go`: deployment order
  independence; a fork-style second file.
- `docs/design-decisions.md`, specs, `docs/backlog.md`: Task 12 updates them.

---

## Task 1: The deployment file

- [x] **Step 1:** Read the spec's "The path includes the host", "The deployment
      file" and "Migration"; `internal/schema` (fields, `RejectNumber`,
      patterns, nested objects, maps if any); `internal/parse/validate.go` (how
      a document is checked against fields, and what is exported);
      `config.ValidID`, `config.ValidRepository`, `environment.MaxReviewers` and
      the reviewers pattern.
- [x] **Step 2:** `internal/deployment`: `ParsePath(rel string) (Path, error)`
      for a path under `rdk/deployments/`: `<host>/<owner>/<repo>.yaml`,
      lowercase host of DNS labels (no port, no scheme), owner and name by
      GitHub's rules (reuse the config's rule, moved here in Task 9 or shared
      now), exactly one owner level for a GitHub host. A host other than
      `github.com` is `deployment-host-unsupported` (see Before Task 1).
      Anything else under `rdk/deployments/` (a stray file, the wrong depth, a
      `.yml`) is `deployment-path-bad`, naming the expected shape.
- [x] **Step 3:** The file's schema, through `internal/schema` so it is
      described and projectable like a kind's (DD-13): `github.repository_id`,
      `github.owner_id` (required, digits in quotes); `aws.state_prefix`
      (optional, default `rdk-terraform-state`, resource-name rule),
      `aws.state_profile` (optional, choices `standard`); `aws.accounts` (map of
      account name, a resource name, to a 12-digit number in quotes);
      `environments` (map of environment name to `{region, reviewers}`, `region`
      required with today's pattern, `reviewers` today's item rule and limit).
      If `internal/schema` has no map-of-objects field, add the smallest generic
      support, tested. Unknown keys are `unknown-field` with suggestions, as for
      definitions.
- [x] **Step 4:** `Load(store, dir) ([]File, error)` reads every file under
      `rdk/deployments/`, sorted by path; two paths equal when case is ignored
      are `deployment-path-case` (a case-insensitive file system cannot hold
      both, and only one can match GitHub's capitalisation).
- [x] **Step 5:** `Check(file, view) []diag.Diagnostic` against a definitions
      view (environment names, types, and the account name each uses):
      `deployment-account-missing`, `deployment-account-unused`,
      `deployment-environment-missing`, `deployment-environment-unknown`, each
      naming the file and the key. Not wired into apply yet.
- [x] **Step 6:** Tests: every path shape (good, wrong depth, port, uppercase
      host, `.yml`, another host, owner and name edge cases from `config`'s
      tests); every field's rules; missing and unused entries; case-fold
      duplicates; order independence of `Load`. New codes in `codes.go` and
      `docs/errors.md`.
- [x] **Step 7:** gates; commit
      `feat(deployment): the deployment file's path, schema and checks`.

Done notes: `internal/schema` had no map field, so Task 1 added `MapType`
(string or object values, resource-name keys; `Item` describes the values) and
`parse.ValidateDocument`, tested in `internal/parse/map_test.go`. The region
and reviewer rules are copied into `internal/deployment` for now (Task 9
removes the environment kind's copies); the repository rule and the state
defaults are shared with `config`. `Check` takes a `View` of environment names
and account names.

Golden changes: none.

## Task 1b: An account number belongs to one deployment

- [x] **Step 1:** Spec: the decision (2026-12-24) and a note under the deferred
      instance name.
- [x] **Step 2:** `deployment.CheckAcross([]File) []diag.Diagnostic`: the same
      number in two different files is `deployment-account-shared` on each
      later file (by path), once per number, naming the first file and both
      account names. Several names with one number in one file stay allowed.
      Sorted by file, independent of input order. Code in `codes.go` and
      `docs/errors.md`.
- [x] **Step 3:** Tests first: the clash, one report per file and number, three
      files, order independence, one file with shared numbers is fine.

Done notes: not wired into `rdk apply` yet, because apply still uses the
temporary adapter, which yields one deployment, so no clash can exist. Task 9
(step 2) calls it with the loaded files wherever the per-file checks run; until
then it is tested directly.

Golden changes: none.

## Task 2: Generation takes deployments

- [x] **Step 1:** Read `generate.Build`, `bootstrapSpec`, `pipelineSpec`,
      `apply.checkDeployment`, and every reader of `environment.FromAttrs`'s
      `Account` and `Region`.
- [x] **Step 2:** `deployment.Deployment`: the path (host, owner, name), ids,
      state prefix and profile, accounts by name, and per environment its
      account name, number, region and reviewers. `generate.Build` and the
      bootstrap and pipeline specs take `[]deployment.Deployment` and read data
      only from it.
- [x] **Step 3:** Temporary adapter in `internal/apply`
      (`deploymentFromDefinitions`, with a comment that Task 9 deletes it): one
      deployment at `github.com/<repository>` from today's config and
      environment fields, each account number standing as its own account name.
      `checkDeployment`'s state-prefix and production-unreviewed checks run per
      deployment, naming its file (the adapter names `rdk/config.yaml` and the
      environment's file, so messages are unchanged).
- [x] **Step 4:** Tests: existing tests pass unchanged; a test that `Build`
      reads nothing data-shaped from the definitions (an environment definition
      without account or region builds when the deployment supplies them).
- [x] **Step 5:** gates; commit
      `refactor(generate): read deployment data from a deployment model`.

Done notes: `deployment.Deployment` (path, `File`, ids, `StatePrefix`,
`StateProfile`, `Accounts` name to number, `Environments` name to
`DeployedEnvironment{AccountName, Account, Region, Reviewers, File}`) and
`Path.Repository()`. `generate.Build(defs, deps, graph, names, ctx)` refuses
more than one deployment (the outputs are not per-deployment until Tasks 3 to
8) and an environment definition with no entry in the deployment.
`generate.Environments(defs)` still reads account and region from the
definitions, for apply's naming run only (Task 6 removes it). Config's own
`repository-missing` and `repository-ids-missing` checks stay on the config
(they check the old fields, Task 9 retires them); only the state-prefix and
production-unreviewed checks run per deployment. Diagnostics keep today's file
names: `diagFile` trims `rdk/` from definition files (parse's convention, not
the repository-relative `rdk/config.yaml` the step supposed) and leaves
`rdk/deployments/...` paths whole. `internal/generate` and the root
`order_test.go` carry a test-only copy of the adapter, since they cannot import
`apply`.

Points for later tasks: diagnostic file names are trimmed of `rdk/` by
`diagFile`, so Task 9 can drop the trim once every file is a deployment file.
`repository-missing` and `repository-ids-missing` still read the config
(Task 9 retires them). `generate.Environments(defs)` still feeds apply's naming
run (Task 6 removes it). The test-only adapter copies in
`internal/generate/deployment_test.go` and `order_test.go` are deleted in Task
9. The static README text still says the ids are in `rdk/config.yaml` (fix in
Task 9 or 12).

Golden changes: none.

## Task 3: One JSON file per deployment

- [x] **Step 1:** Read the spec's "Generated output", `pipeline.environmentsDoc`
      and `roleARN`, `bootstrap.rolesParameters` and `accountParameters`,
      `StateBucketName`.
- [x] **Step 2:** `rdk-managed/deployments/<host>/<owner>/<repo>.json` per
      deployment, built in `internal/deployment` from the deployment and the
      names table: `repository` (owner/name), `repository_id`, `owner_id`,
      `state_prefix`, `state_profile` (the tag, name@version); `accounts`
      (name to number); per environment `account_name`, `account`, `region`, `plan_role_arn`,
      `apply_role_arn` (partition from the region), `state_bucket`, `reviewers`
      (sorted, never null), and `stack_parameters` for its roles stack; per
      account and region the account stack's parameters, with and without the
      OIDC provider. Keys sorted; arrays never null. Nothing reads it yet.
- [x] **Step 3:** Tests: content for two accounts and three environments; a
      deployment with no environments gives a file with empty maps; order
      independence (extend `order_test.go`).
- [x] **Step 4:** gates; commit `feat(generate): one JSON file per deployment`.

Done notes: `Deployment.Output(project, names)` and `Deployment.ManagedPath()`
in `internal/deployment/output.go` (it imports `bootstrap` for the parameters
and bucket name, and `pipeline.RoleARN`, now exported). The document's keys are
sorted: `account_stacks` (account name, then region, to `with_oidc_provider` and
`without_oidc_provider`, each a map of the account stack's parameters),
`accounts`, `environments` (name to `account`, `account_name`, `apply_role_arn`,
`plan_role_arn`, `region`, `reviewers`, `stack_parameters` as a map of the roles
stack's CloudFormation parameters, `state_bucket`), `owner_id`, `repository`,
`repository_id`, `state_prefix`, `state_profile` (`standard@1`). Parameters are
maps keyed by name (jq: `.stack_parameters.RepositoryId`), not the CLI's
key/value list. `Build` writes a file only for a deployment whose path has an
owner and name (a config with no repository has none, so the cases without one
gain nothing). It is not in `environments.json` and nothing reads it yet.

Golden changes: a new `want/deployments/github.com/Acme-Org/acme.json` (and the
equivalent) in `bootstrap`, `environments` and `pipeline`; none elsewhere.

## Task 4: The pipeline selects its deployment (security)

- [x] **Step 1:** Read `internal/pipeline` (scripts, actions, `lib.sh`,
      `environment.sh`, `check-bootstrap.sh`, `assume-failed.sh`,
      `check-reviewers.sh`, `scripts_test.go`'s fakes) and the workflow's setup
      job.
- [x] **Step 2:** `lib.sh` finds the deployment's JSON from
      `GITHUB_SERVER_URL`'s host and `GITHUB_REPOSITORY` (exact case); the
      paths are fixed (no override variable: see "Review fixes").
      A missing file fails with the path expected and, when a path differing
      only by case exists, says so. `deploy_get <environment> <field>` reads
      from it.
- [x] **Step 3:** The setup action fails, before any matrix is published, when
      the deployment is missing or its `repository_id` or `owner_id` differ from
      `GITHUB_REPOSITORY_ID` or `GITHUB_REPOSITORY_OWNER_ID` (both set on every
      run). Every later job selects the same file in the same way.
- [x] **Step 4:** `environments.json` keeps only definitions: `project`, the
      wave lists, and per environment `name`, `type`, `account_name`, `stack`,
      `state_key`, `roles_template_sha256`. Account, region, role ARNs, state
      bucket, reviewers, the state profile's tag, `repository` and
      `repository_id` come from the deployment's JSON in `environment.sh`,
      `check-bootstrap.sh`, `assume-failed.sh` and `check-reviewers.sh`. Hooks
      get `RDK_ACCOUNT_NAME` as well.
- [x] **Step 5:** Tests with fakes: the right file is chosen; missing file;
      case-only mismatch; id mismatch fails setup; a second deployment file for
      another repository is never read (its values never appear in any output);
      every script reads data from the JSON and nothing data-shaped from
      `environments.json`. actionlint and shellcheck.
- [x] **Step 6:** gates; commit
      `feat(pipeline): select the running repository's deployment`.
- [x] **Step 7:** Opus review (security); its findings are fixed (see "Review fixes" below).

Done notes: `lib.sh`'s `require_deployment` (called directly by each script,
never in a command substitution, before anything else is read) selects
`rdk-managed/deployments/<host>/<owner>/<repo>.json`. The host is
`GITHUB_SERVER_URL`'s, lowercased and checked to be a bare host name (no port,
path or credentials); the repository is `GITHUB_REPOSITORY`, checked against an
owner/name pattern (so no `.`/`..` or glob reaches the path); neither is ever
printed. The match is exact and made on a `find` listing compared in bash, not
by opening the path, so a case-insensitive file system cannot serve another
capitalisation; a path that differs only by case fails with "differs only by
case". It then requires the JSON's `repository_id` and `owner_id` to equal
`GITHUB_REPOSITORY_ID` and `GITHUB_REPOSITORY_OWNER_ID` (unset also fails) and
its `repository` to equal `GITHUB_REPOSITORY`. Every script that reads the
pipeline calls it, and `matrices.sh` (the setup action) calls it before it
publishes. `require_environment` also checks each value of the environment in
both files (no control character; account 12 digits; region, bucket and role
ARN shapes), so nothing multi-line reaches `$GITHUB_OUTPUT` or `$GITHUB_ENV`.
All jq programs are constants with `--arg`. `environments.json` now holds `project`, the
wave lists and per environment `name`, `type`, `account_name`, `state_key`,
`stack`, `roles_template_sha256`; `pipeline.Spec` and `pipeline.Environment`
lost every data field. Hooks get `RDK_ACCOUNT_NAME`; the README and the seeded
hooks say so. The workflow skeleton is unchanged (`plan-skipped` needs nothing
from the deployment, and a test says so).

Review fixes (Opus security review of the commit): the `repository` check is
now tested (a mutation removing it had survived). The `RDK_DEPLOYMENT_JSON` and
`RDK_ENVIRONMENTS_JSON` overrides are gone (the tests never used either, and a
variable that moves the path is a way to read another file); a test sets both
and shows they have no effect. `require_deployment` refuses a control character
in any string or key of the deployment's JSON, read or not, and checks
`state_profile` against `^[a-z0-9-]+@[0-9]+\z`. `plan-comment.sh` calls only
`require_definition` (the environment's name and definition), so a plan that
failed for want of a deployment still marks its earlier comment as failed;
`require_environment` is that plus the deployment's data
(`deployment_shape_bad` is the shape check on its own). Every jq shape pattern
ends in `\z` (jq's `$` matches before a trailing newline: `"ap-southeast-2\n"`
passes `^[a-z0-9-]+$`); a test runs the shape check alone on a value with only a
trailing newline. `die`, `warn` and `notice` (now all in `lib.sh`, and used by
`plan-failed.sh` and `check-reviewers.sh`) encode `%`, CR and LF as `%25`,
`%0D`, `%0A`, so an environment name with a newline gives one annotation line.
The repository ids are public, so Task 12 documents what the id check does and
does not prove.

Points for later tasks: `account_name` in `environments.json` is still the
number until Task 9 (the adapter stands the number in as the name).
`check-bootstrap.sh` still reads the stack parameters and README at
`rdk-managed/bootstrap/<account>/` with the account from the JSON (Task 7 moves
them). `plan.sh` and `apply.sh` still use `environments/<env>.s3.tfbackend` and
`.tfvars.json` (Task 5). The pipeline package cannot import `deployment`, so its
tests carry a hand-built deployment JSON (`sampleDeployment` in
`internal/pipeline/deployment_test.go`). The runner's `GITHUB_REPOSITORY_ID`
and `GITHUB_REPOSITORY_OWNER_ID` are default variables, so no workflow change was
needed. The "this PR adds a deployment" notice is Task 10.

Golden changes: `environments.json` loses its data fields; the changed scripts
and actions; the workflow skeleton only if the setup job needs it (then
identical across cases, as before).

## Task 5: Data-free Terraform backend and provider (security)

- [x] **Step 1:** Read `tfjson.go` (`s3Backend`, `backendFile`, `variablesDoc`,
      `providersDoc`, `tfvarsDoc`, `workspaceGuard`), `plan.sh`, `apply.sh`, and
      the generated README's "by hand" section.
- [x] **Step 2:** One data-free `terraform/backend.s3.tfbackend` (key,
      `workspace_key_prefix`, `use_lockfile`, `encrypt`) replaces the
      per-environment files; `plan.sh` and `apply.sh` add
      `-backend-config=bucket=…` and `-backend-config=region=…` from the JSON.
- [x] **Step 3:** The `environment` variable loses `account` and `region`; a new
      `deployment` variable (`object({account=string, region=string})`) carries
      them. The provider's `region` and `allowed_account_ids` read it, so the
      guard still refuses another account. The scripts write the deployment's
      variables file into `$RUNNER_TEMP` with `jq` and pass it after the
      environment's.
- [x] **Step 4:** README: deploying by hand takes the bucket, region and account
      from the JSON (show the `jq` commands).
- [x] **Step 5:** Tests: `TestTerraformValidate` passes; the scripts pass the
      right backend values and variables file (fake `terraform` records
      arguments); a variables file for the wrong account is refused by the
      provider (validated by the guard's shape, not live).
- [x] **Step 6:** gates; commit
      `feat(generate): data-free backend and provider guard`.

Done notes: `terraform/backend.s3.tfbackend` (key, `workspace_key_prefix`,
`use_lockfile`, `encrypt`; written when there is an environment) replaces the
per-environment files; the state key layout is unchanged
(`<project>/<env>/terraform.tfstate`). `plan.sh` and `apply.sh` pass
`-backend-config=backend.s3.tfbackend`, `-backend-config=bucket=$bucket` and
`-backend-config=region=$region` as separate quoted arguments (bucket and region
read by `deploy_get`, shape-checked by `require_environment`), and
`write_deployment_vars` (lib.sh) writes
`$RUNNER_TEMP/rdk-deployment-<env>.tfvars.json` (`{"deployment": {account,
region}}`) with `jq`, passed after the environment's `-var-file`. The variable
`deployment` has no default and two validations (account `^[0-9]{12}$`, region
`^[a-z0-9-]+$`); the provider's `region` and `allowed_account_ids` read it.
`environment` is now `{name, type}` and the tfvars lose account and region (their
`names` still hold the account number until Task 6). Finding: terraform 1.17
reports a failed variable validation but still walks the plan, so the failure is
the run's exit status, not an early stop; with an empty or malformed account the
provider's `allowed_account_ids` cannot match a real account either, so the guard
fails closed twice over. A missing variable stops before any plan. Tested with
the real terraform in `TestTerraformRefusesAMissingOrMalformedDeployment` (also
proves the first plan's `backend_override.tf.json` still initialises). For Task
12: deploying by hand needs the deployment's JSON path, `jq` for the bucket
(`.environments[$e].state_bucket`), region and the `deployment` variables file;
the README shows these with `<host>/<owner>/<repo>` placeholders.

Golden changes: `environments/*.s3.tfbackend` replaced by
`backend.s3.tfbackend`; `variables.tf.json`, `providers.tf.json`,
`*.tfvars.json` (no account or region), `plan.sh`, `apply.sh`, README.

## Task 6: Data-free names

- [x] **Step 1:** Read `internal/naming` (`Default.Name`, `Global`, `checkPart`,
      namespaces, clash detection), `bootstrap.Needs`, `apply/names.go`, the S3
      kind's name request, and the README's names section.
- [x] **Step 2:** Namespaces are keyed by account name. A global name holds the
      placeholder `{account}`, checked for length as 12 digits (so every check
      holds for any number); the root's module inputs replace it with
      `var.deployment.account`. The names table, the variables files and the
      README show the placeholder.
- [x] **Step 3:** `rdk apply` repeats the clash check per deployment with real
      account numbers and regions, so a clash that only two account names
      sharing a number, or one region, would cause is found and reported
      against the deployment file.
- [x] **Step 4:** Tests: a global name with the placeholder; its length check;
      the replaced name in a plan's inputs (validate); a clash only visible with
      numbers is reported per deployment file; order independence.
- [x] **Step 5:** gates; commit `feat(naming): names hold no account number`.

Golden changes: `*.tfvars.json` names (`acme-prod-photos-{account}`),
`main.tf.json` module inputs, README names section.

Done notes: `naming.AccountPlaceholder` (`{account}`) is what a global name holds
(`acme-prod-photos-{account}`, `/p/e/r/{account}`); the default policy appends
it, never the number. `naming.Check` (so the policy's own check and apply's
independent re-check) measures and tests every name with the placeholder
replaced by 12 digits (`WithStandInAccount`), so a name that fits only because
`{account}` is 9 characters is refused; `LengthError` has a `Length` (the
expanded size) beside `Name` (as written, so the stand-in digits are never
shown), and apply's hints and `connect`'s size checks use the expanded size.
`Tracker` compares names with the placeholder replaced by the request's own
account (`ExpandAccount`), so the same global name in two accounts is no clash
and in one account is. The generated root fills it in: every module name input
is `${replace(var.names["r"]["i"], "{account}", var.deployment.account)}`
(for every name, a name without the placeholder is unchanged); `names`' variable
description and the README's names section say what `{account}` is (the README
note appears only when a name holds it). Tested with the real terraform
(`terraform console` on the expression read from the generated `main.tf.json`,
two accounts). `generate.Environments` is gone: `apply.environments(defs)`
gives the definition-only environments (the definition's `account`, which is
the account name once Task 9 lands, and a region of its own per environment,
`unknown-region-of-<env>`, so no region-scoped name can clash in that pass;
under-strict by design, the per-deployment pass is the authority). New
`apply.NameClashes(defs, deps, policy)` repeats the naming run for each
deployment with its real numbers and regions and reports a clash that
`NameTable` did not already find (same resources, environments and name) as
`name-clash` against the deployment file (`diagFile(dep.File)`), naming both
account names and never the number; it is called from `run` after
`checkDeployment`. Because the adapter gives one deployment whose account names
are the numbers, no `Run` can yet show a clash only numbers reveal: it is tested
directly with deployments built by hand (two names, one number clash; two
numbers do not; per-deployment files; order independence), and Task 9, which
loads the files, makes it live. `TestGeneratedOutputHoldsNoDeploymentData`
(root, `golden_test.go`) scans every generated file of the `pipeline`,
`bootstrap` and `environments` cases, in the managed tree, outside it and seeds,
for the case's account numbers and regions (read from the case's `rdk/` files,
definitions now, deployment files later: it keeps working when the data moves),
excluding only `rdk-managed/deployments/**.json`. It does not yet find none:
`dataStillInTree` lists what remains, and the test requires the files holding
data to match it exactly, so it can only shrink. Remaining: `rdk-managed/bootstrap/`
(directories, parameter files, scripts, READMEs: Task 7, and names in Task 9),
`rdk-managed/pipeline/environments.json` (`account_name` is the number until
Task 9) and `rdk-managed/README.md` (the Environments section lists each
environment's account and region, and the bootstrap section the directories:
Tasks 7, 9, and the region listing needs removing in 9 or 12). Cleared by this
task: the `*.tfvars.json` names, `main.tf.json`, and one static example region in
`variables.tf.json`'s error message (the scan cannot tell prose from data, so
the example went).

Points for later tasks: Task 9 must also delete each `dataStillInTree` entry as
it stops holding data (the test fails until it does), give the `environments`
case a second account if it should be scanned for sharing, and call
`NameClashes` with the real loaded deployments (it already takes them). The
README's per-environment Account and Region lines still show data.

Golden changes: as listed (tfvars `names`, `main.tf.json` module inputs,
README names section with its note), plus `variables.tf.json` (the `names`
description and the region message); nothing else.

## Task 7: Data-free bootstrap (security)

- [x] **Step 1:** Read `internal/bootstrap` (`Add`, `byAccount`, `script.go`,
      `readme.go`, the parameter functions, `script_run_test.go`) and
      `check-bootstrap.sh`'s parameters comparison.
- [x] **Step 2:** Directories are named by account name:
      `rdk-managed/bootstrap/<account-name>/`. `account.yaml` and `roles.yaml`
      are unchanged (confirm their hashes, and so the profile pin and
      `TemplateSha256`, do not move). The `parameters/` files go: their content
      is in the JSON (Task 3).
- [x] **Step 3:** `bootstrap.sh [<host>/<owner>/<repo>]` selects a deployment
      from `rdk-managed/deployments/` with `jq`: the only JSON whose `accounts`
      holds this directory's account name. When more than one does, it requires
      the argument and otherwise fails, listing them; an argument that names none
      of them fails. It never reads or parses `origin`. It reads the account
      number, regions, environments, prefix and repository id from the JSON;
      writes each stack's parameters into a temporary directory removed on exit,
      and deploys with `file://` as today. It still refuses another account's
      credentials and a roles stack with another `RepositoryId`. When another
      account name in the deployment has the same number, it says so.
- [x] **Step 4:** `check-bootstrap.sh` compares the deployed parameters with the
      JSON's `stack_parameters`. The per-account README uses account names and
      placeholders, and points to the deployment JSON for values.
- [x] **Step 5:** Tests against fake `aws`: the only matching file; several
      matching and no argument (error lists them); an argument choosing one; an
      argument matching none; no JSON; wrong account; another repository's
      stack; the temporary parameters equal the old files' content for the same
      inputs; parameters drift warns. cfn-lint and shellcheck.
- [x] **Step 6:** gates; commit
      `feat(bootstrap): directories by account name, data from the deployment`.
- [x] **Step 7:** Opus review (security: the values reaching the trust policies
      and the bucket policy).

Done notes: directories are `rdk-managed/bootstrap/<account name>/` (README,
`account.yaml`, `roles.yaml`, `bootstrap.sh`; no `parameters/`); `Environment`
gained `AccountName`, `byAccount` groups by it, and `check` refuses a name that
cannot be a directory or shell word. `account.yaml` and `roles.yaml` are
byte-identical in every golden case, `RolesTemplateSHA256` is unchanged
(`79e8ba76...`, pinned by `TestTemplatesAreUnchanged`) and the profile pin
`standard@1` still passes. `bootstrap.sh` holds only the account name, the
project and `ROLES` (the `environment roles-stack` pairs of its account name).
`bootstrap.sh [<host>/<owner>/<repo>]`: lists `rdk-managed/deployments/`
(`find`, `-type f`, depth 3, names matched to a strict shape, never a path the
caller built); no argument uses the only deployment whose `accounts` holds the
name, else fails ("no deployment under ... uses the account X", "there is no
deployment under ...", or "more than one deployment uses the account X: ... (a,
b)"); an argument must be of the shape and in the listing exactly (so case must
match), else "no deployment A under rdk-managed/deployments", and must use the
account ("the deployment A does not use the account X"). It then refuses a file
with a control character anywhere (over the whole file) and checks, with one
constant jq program using `--arg` only and `\z` anchors, the repository (equal
to the path's owner/name), both ids, state prefix and profile, the account's
number, and for each of its environments the account name, number, region, the
roles stack's parameters (all strings; `RepositoryId`, `RepositoryOwnerId`,
`RepositoryOwner`/`RepositoryName`, `Environment`, `Project` and `StateBucket`
each equal to what the deployment's own other fields say) and the account stack
in each region (state prefix, `CreateOIDCProvider`), before it calls AWS at all.
It then checks the caller's account, writes the parameters with `jq` into a
private temporary directory (umask 077, mode 0700, files 0600) removed by an
EXIT trap (and INT, TERM, HUP), and passes `file://` paths; no `eval`, no
git. Every old safety check is kept (caller account, profile tag, termination
protection, a roles stack of another `RepositoryId`), and a note names another
account name with the same number. Bash 3.2 (macOS) compatible (tested). `check-bootstrap.sh`
compares the deployed parameters with `environments.<env>.stack_parameters` of
the selected deployment (exact, sorted; missing or non-string parameters fail),
and points at the README by account name, as does `assume-failed.sh`. The
per-account README holds no numbers, regions, ids, owner or state prefix: it
has "Where the values come from" and every command reads the deployment's JSON
with `jq` (placeholders `<host>/<owner>/<repo>`, `<a region of this account>`),
and the parameter tables show definition values and point the rest at the JSON.
Tests: `bootstrap` package (fake aws; selection, malformed deployments,
credentials, temporary directory modes and removal, shared number), pipeline
(parameters drift, missing parameters), and the root
`TestBootstrapScriptDeploysWithTheParametersItAlwaysDid`, which runs the
generated scripts of the `bootstrap` golden case and compares what aws is given
with the old parameter files, byte for byte (`testdata/bootstrap-parameters/`).
`dataStillInTree` keeps its three entries, with updated reasons: `bootstrap/`
holds only the account name, which is the number until Task 9
(`TestBootstrapTreeHoldsOnlyAccountNames` proves nothing else, no region, id,
owner, prefix or other account's number, is in it).

Points for later tasks: in Task 9 the account names stop being numbers; delete
the `bootstrap/` entry of `dataStillInTree` then (and the other two as they
clear). `github.sh` is untouched (Task 8). Task 12 documents these messages.
The pipeline package's hand-built deployment (`depEnv`) gained
`stack_parameters`. 

Review fixes (step 7, an Opus security review of the commit): (1) `bootstrap.sh`
refuses when any other deployment under `rdk-managed/deployments` maps any
account name to this account's number ("the deployment A maps the account name
N to the account D, which the deployment B also uses: two deployments cannot
share an account"), mirroring `deployment-account-shared`; the other files are
read only after the selection, and one that is not JSON, has no `accounts`
object or has a badly formed account name fails closed ("cannot check the
deployment A for a shared account: ..."). (2) Before the credentials check it
prints `Trusting <repository> (repository id N, owner id M) for environments
<list> in account <name> (<number>), regions <list>`. (3) Role names are
pinned: `PlanRoleName` / `ApplyRoleName` must be `<project>-<env>-rdk-plan` /
`-rdk-apply` (the naming policy's own form) and `plan_role_arn` /
`apply_role_arn` `arn:<partition>:iam::<number>:role/<that name>` (partition by
region as `pipeline.RoleARN`); the pipeline's `require_environment` pins the
same through `deployment_roles_bad` (a missing `stack_parameters` role name is
left to `check-bootstrap.sh`'s exact comparison). (4) Every key of `accounts`
and `account_stacks` must be an account name (`^[a-z0-9]([a-z0-9-]*[a-z0-9])?\z`)
and every region key `^[a-z0-9-]+\z`, so U+202E, U+2028 and non-ASCII are
refused and never printed. (5) `stack_parameters` and the account stack's
parameter objects may hold only the templates' parameters
(`TestTemplatesTakeTheParametersTheScriptAllows` keeps the script's list equal
to the templates'). `account.yaml` and `roles.yaml` are still byte-identical.

Golden changes: `parameters/` removed; `bootstrap.sh`, README,
`check-bootstrap.sh`. Directory names stay numbers until Task 9, because the
adapter's account names are the numbers.

## Task 8: `github.sh` selects its deployment

- [x] **Step 1:** Read `internal/bootstrap/github.go`, `github_test.go` and its
      fake `gh`.
- [x] **Step 2:** `github.sh` selects by `gh repo view --json nameWithOwner`
      (host github.com): the file
      `rdk-managed/deployments/github.com/<owner>/<name>.json` for exactly that
      name; it fails, naming the path expected, if none exists.
      It never reads `origin`. The repository, its ids and the reviewers come
      from the JSON; environment names and types stay in the script. It refuses
      when `gh api repos/<owner>/<name>` gives other ids.
- [x] **Step 3:** Tests against fake `gh`: selection; no matching file; id
      mismatch; reviewers from the JSON. shellcheck.
- [x] **Step 4:** gates; commit
      `feat(bootstrap): github.sh reads the deployment`.

Done notes: `github.sh` holds only `ENVIRONMENTS=( 'dev development' ... )` (names
and types, name order) and no repository, id, reviewer or definition path
(`TestGitHubScriptHoldsNoDeploymentData`; `bootstrap.Environment` lost
`Reviewers` and `File`). It runs `gh` with `GH_HOST=github.com`, from wherever
it is called (it does not `cd`; the deployments are at `../deployments` from the
script), and takes the repository from `gh repo view --json nameWithOwner`,
which must have the shape of `owner/name` or "gh gave a repository name that is
not owner/name" (the value is not printed). The listing is
`rdk-managed/deployments/github.com/*/*.json` (an odd file name there fails as in
`bootstrap.sh`); the match is `github.com/<name>` exactly, else "no deployment
for the repository X: expected rdk-managed/deployments/github.com/X.json (the
deployments that exist are A, B | there are no deployments; the name must match
exactly, including case): add rdk/deployments/github.com/X.yaml, run rdk apply
and commit the result". The file is then checked like `bootstrap.sh`'s: an
object, no control character anywhere, then one constant jq program with `\z`
anchors (repository shape and equal to its path, `repository_id` and `owner_id`
digit strings, and for every environment the script sets up: it exists,
`reviewers` is a list of at most 6 of the schema's reviewer shape). Then
`gh api repos/<owner>/<name> --jq '.id, .owner.id'` must give two numbers equal
to the file's, both, or "GitHub gives the repository X the repository id A and
owner id B, but the deployment's JSON has repository_id C and owner_id D: this
deployment is not for this repository ...". Only then it prints "Configuring the
GitHub environments of X (repository id N, owner id M) from the deployment's
JSON" and writes. Reviewers (production only) are
read from the file; hints name `rdk/deployments/<path>.yaml` as the place to
remove reviewers. `dataStillInTree` is unchanged: the `rdk-managed/bootstrap/`
entry still covers the per-account directories (account name = number until
Task 9); `TestBootstrapTreeHoldsOnlyAccountNames` now includes `github.sh`, and
`TestGitHubScriptReadsTheGeneratedDeployment` runs it against the real
generated JSON. `gh` env `GH_REPO`, if set, still changes what `gh repo view`
says, but the ids check and the exact file match still apply.

Golden changes: `bootstrap/github.sh`.

## Task 9: Deployment files replace the old fields (security)

- [x] **Step 1:** Read `parse.parseDir` (`dir-in-defs`), `config` and
      `environment` schemas, `apply.checkDeployment` and `originWarning`,
      `gitremote.Repository`, the init seed and `renderSeedConfig`, and every
      golden case's `rdk/`.
- [x] **Step 2:** `parse.Dir` skips `rdk/deployments/` (only that name);
      `rdk apply` loads and checks every deployment file (Task 1), runs
      `deployment.CheckAcross` over all of them (Task 1b), and builds the
      deployments from them; the adapter is deleted.
- [x] **Step 3:** `config` loses `repository`, `repository_id`,
      `repository_owner_id` and `state`; `environment` loses `region` and
      `reviewers`, and `account` becomes an account name (resource-name rule).
      Each old field, and an `account` that is 12 digits, gives `field-moved`,
      naming its new home in `rdk/deployments/<host>/<owner>/<repo>.yaml`.
      `repository-missing`, `repository-ids-missing` and
      `repository-differs-from-origin` are retired.
- [x] **Step 4:** `gitremote` returns host, owner and name. `rdk apply` warns
      `deployment-missing-for-origin` when `origin` is a recognised repository
      with no file, and says when a file matches only by case.
- [x] **Step 5:** The init seed loses its repository lines (writing the
      deployment file is Task 11).
- [x] **Step 6:** Golden files: each case with environments gets
      `rdk/deployments/github.com/Acme-Org/acme.yaml` and account names
      (`workloads-dev`, `workloads-prod`). `pipeline` also gets a fork-style
      second file, `rdk/deployments/github.com/someone/acme.yaml`, with other
      numbers, regions and reviewers. A test asserts that the second file
      changes nothing outside
      `rdk-managed/deployments/github.com/someone/acme.json`, and that no
      generated file except that one holds any of its values.
- [x] **Step 7:** Tests: each moved field's error; a 12-digit `account`; a
      definitions subdirectory other than `deployments` still fails; no
      deployment files at all generates (data-free) with no error; order
      independence over files; the origin warning cases.
- [x] **Step 8:** gates; commit
      `feat(apply)!: deployment data moves to rdk/deployments`.
- [x] **Step 9:** Opus review (security: the trust policy inputs now come only
      from the deployment file and its path).

Done notes: `rdk apply` loads every deployment file (`deployment.Load`), runs
`Check` for each against the definitions' view, then `CheckAcross`, builds one
`Deployment` per file (sorted by path) and runs the per-deployment state-prefix
and production-unreviewed checks and `NameClashes`; `generate.Build` writes one
JSON per deployment and every other file is definition-only (account name from
the definition; `bootstrapSpec` has no repository or ids; the first
`deployment.Output` calls `bootstrap.CheckDeployment`: repository, ids, prefix).
The adapter `deploymentFromDefinitions`, `diagFile`'s `rdk/` trim and the
test-only copies (`deploymentsOf` in `internal/generate` and the root
`order_test.go`) are gone. Moved fields are a `schema.Kind.Moved` hook, run
before field validation, so all of them are reported at once with code
`field-moved`; `repository` names its exact new path when its value is a valid
owner/name, and a number (never echoed) or 12-digit string in `account` is moved.
`parse.Dir` skips only a directory named `deployments`. A new leaf package
`internal/ghrepo` holds the GitHub shapes (`ValidRepository`, `ValidID`, id and
repository patterns) because `config` cannot import `deployment`
(deployment, parse, kind, config). `gitremote.Repository` returns a `Remote`
(`Host`, `Owner`, `Name`; only github.com is recognised). Origin warning
`deployment-missing-for-origin` (a warning): no file for origin, or a case-only
match; silent without an origin, off github.com, or with no environments (the
old "no environments" silence is kept). The same account number in two files is
`deployment-account-shared` (Task 1b), now live. Retired and removed from
`diag` and `docs/errors.md`: `repository-missing`, `repository-ids-missing`,
`repository-differs-from-origin` (the docs say they stay taken). New:
`field-moved`, `deployment-missing-for-origin`. `rdk init` seeds no repository,
ids or state (`Result.Repository`, `IDsSeeded`, `IDsMissing` are gone, and the
`Options.LookupIDs` field stays unused for Task 11's init). With no deployment
file, apply still generates all the data-free output and writes no JSON.
`dataStillInTree` is now empty: after this task only
`rdk-managed/deployments/**.json` holds deployment data, and the map stays so an
exception must be written down. The README says which AWS account and region a
deployment file gives and shows an example deployment file when there are no
environments; the Environments section lists the account name, not the number or
region. `TestAnotherOwnersDeploymentFileIsInert` generates `pipeline` with and
without `someone/acme.yaml` (other ids, `state_prefix`, accounts, regions,
reviewers): only `rdk-managed/deployments/github.com/someone/acme.json` differs,
and none of its values appears in any other file; and
`TestGeneratedOutputHoldsNoDeploymentData` now scans for both deployments'
data. Notes for later tasks: Task 10's check job can rely on `rdk apply`
refusing a deployment that does not match the definitions; Task 11 should write
the deployment file in `rdk init` (and use `Options.LookupIDs`); the account-name
patterns in the scripts are wider than the Go one
(`^[a-z]([a-z0-9-]*[a-z0-9])?$`), which is safe because the Go check runs first.

Review fixes (Opus review of the Task 9 commit, applied in
`fix(apply): deployment switch review fixes`): (1) the case-only origin warning
no longer assumes origin is right: it says origin and the file differ only in
capitalisation, so one is wrong, and that the file must match GitHub's own
spelling (`gh repo view --json nameWithOwner`), which the pipeline uses; (2)
`field-moved` is collected across every definition file in one run (`parse.Dir`
sets those files aside, then returns them joined, before the config count
check); any other error kind keeps stopping at the first file; `schema.Kind.Moved`
and `docs/errors.md` say so; (3) `deployment.Load` now returns warnings too
(`([]File, []diag.Diagnostic, error)`): a machine file, editor leftover or
set-aside file under `rdk/deployments/` (any level) is the same warning `rdk/`
gives (via `parse.Ignorable`), not `deployment-path-bad`; Emacs lock files
(`.#foo.yaml`) are now machine files in `rdk/` too; (4) the
`deployment-missing-for-origin` hint says "rdk init writes it for origin", which
is only true once Task 11 lands (see Task 11's notes); (5) `docs/errors.md`
`field-moved` says an account written as any unquoted YAML number (or a quoted
12-digit string) is moved.

Golden changes: every case with environments (`rdk/` inputs lose the old fields
and gain `account: workloads-dev` or `workloads-prod`; new
`rdk/deployments/github.com/Acme-Org/acme.yaml` for `bootstrap` and `pipeline`,
`environments/rdk/deployments/github.com/acme-org/environments.yaml`, and the
fork-style `pipeline/rdk/deployments/github.com/someone/acme.yaml`; the
bootstrap directories become `bootstrap/workloads-dev` and `workloads-prod`; the
JSON and `pipeline/environments.json` carry the account names, and `pipeline`
gains `want/deployments/github.com/someone/acme.json`; the README's Environments
and GitHub-environments text). `basic`, `lambda`, `connections` and
`consumer-first` change only in the README's no-environments example (account
name, and the example deployment file).

## Task 10: The check job's notice for other deployments

- [x] **Step 1:** Read the workflow's check job, `check.sh`, and how the job
      checks out (fetch depth).
- [x] **Step 2:** On a pull request, the check job lists changed files under
      `rdk/deployments/` (choose: `gh pr diff --name-only` with the job token,
      which needs `pull-requests: read`, or a fetch of the base; prefer the one
      needing no new permission) and prints a `::notice::` per file not the
      running repository's: "this PR adds/changes a deployment for
      `<host>/<owner>/<repo>`". It never fails on them.
- [x] **Step 3:** Tests with fakes: added, changed, removed, own file (no
      notice). actionlint; YAML assertions on permissions if they change.
- [x] **Step 4:** gates; commit
      `feat(pipeline): notice for other repositories' deployments`.

Golden changes: `check.sh` or the check action; the workflow only if permissions
change.

Done notes: neither of the plan's two options was needed. The job checks out
with `fetch-depth: 2` (the only workflow change; permissions are still
`contents: read`, so no new permission), and a new script
`rdk-managed/pipeline/deployment-notice.sh`, the check action's first step (so
it shows even when the drift check fails), compares the checked-out merge commit
with its first parent: `git diff -z --name-status --no-renames HEAD^1 HEAD --
rdk/deployments`. No token and no API call. Per event: `pull_request` (same for
a fork's, whose merge commit the base repository's job checks out) prints one
`::notice::` per added (`adds`), modified or type-changed (`changes`) or deleted
(`removes`) file whose path is `rdk/deployments/<host>/<owner>/<repo>.yaml` in
the shape of a GitHub repository and is not `<GITHUB_SERVER_URL host>/<GITHUB_REPOSITORY>`
(an exact comparison; a rename is a removal plus an addition); at most 20, then
"and N more"; paths of any other shape (`.DS_Store`, `x.yaml~`, spaces,
anything else) are skipped silently and no part of them is printed, for `rdk
apply` to report; `push`, `workflow_dispatch` and any other event print nothing
(the notice is for the review, before the merge). A checkout without history
(not a merge commit, or too shallow) prints one notice saying so and exits 0; an
unusable `GITHUB_REPOSITORY` or `GITHUB_SERVER_URL` fails closed through
`require_repository` and the new `require_server_host` (factored out of
`require_deployment` with the same messages). It never fails for what it finds.
Tests use real git merge commits in a sandbox (no fakes needed: the script uses
only git and bash), and the workflow YAML assertion covers fetch-depth, the
unchanged permissions and the action's step order. Golden changes: `check` action,
`lib.sh`, the new script, the workflow and its manifest hash, for the three
pipeline cases.

## Task 11: `rdk init` writes the deployment file

- [x] **Step 1:** Read `internal/initialize` (`Run`, `LookupIDs`, results and
      their messages) and its tests.
- [x] **Step 2:** With a recognised `origin`, init seeds
      `rdk/deployments/<host>/<owner>/<repo>.yaml` with the ids from `gh` (as
      now), empty `aws.accounts` and `environments`, and comments showing how to
      fill them. Without ids, they are commented out with the lookup command;
      without `origin`, no file and a message saying how to add one.
- [x] **Step 3:** Tests: seeded with ids; without ids; without origin; an
      existing file is never overwritten (DD-3).
- [x] **Step 4:** gates; commit
      `feat(init): seed the origin repository's deployment file`.

Golden changes: none (init has its own tests).

Done notes: `rdk init` calls `seedOriginDeployment` after the config (before
go.mod). It takes origin's URL (`gitremote.OriginURL`) only to parse it
(`gitremote.Repository`): the URL is never kept, printed or put in the file.
`Result.Deployment` is `{Outcome, File}`: `DeploymentNoOrigin`,
`DeploymentUnsupportedOrigin` (another host, a local path, GitHub Enterprise),
`DeploymentSeeded`, `DeploymentSeededWithoutIDs`, `DeploymentExists`,
`DeploymentCaseDiffers`; none of them is an error, so init still succeeds when
origin is absent or other, or `gh` fails. `Options.LookupIDs` is used now (nil,
an error, or an answer that is not two valid ids, by `ghrepo.ValidID`, means
"not found"; the error text is dropped, so gh's output is never printed or
written). The file is `seed/deployment.yaml` plus one of two github blocks
(`seed/deployment-github-found.yaml`, `seed/deployment-github-missing.yaml`),
all embedded; the only substituted values are the validated host, owner, name
and ids, so the output is deterministic. Found: `github:` with the ids,
uncommented. Not found: the block is commented out with the two `gh api repos/<o>/<r>
--jq ...` commands, and the file does not load until it is uncommented (apply
reports the missing `github`). Either way `aws.accounts: {}` and
`environments: {}` are empty, with commented `workloads-dev`/`workloads-prod`
and `dev`/`prod` (`ap-southeast-2`, reviewers) examples marked EDIT; init seeds
no environment definitions, so these are only examples. Seed-once (DD-3): the
existing files are looked up through the store first; an exact path is left
alone (`DeploymentExists`, no gh call); a file for the same repository whose host
directory entries differ only in case (owner or name) is left alone too, with a
`deployment-missing-for-origin` warning (same meaning as apply's), because a
second file would be refused by apply and cannot coexist on a case-insensitive
file system. The summary line (cmd `deploymentNote`) says what happened and what
to do for each outcome, naming the file and never the URL. The apply hint is
reworded to "run rdk init to seed it for origin (the AWS accounts and
environments are then yours to add)": init writes the ids but not accounts or
environments, so the old "writes it" overstated. `cmd`'s old init test now uses
a fake `gh` on PATH, as every test that has a github.com origin must (init
would otherwise call the real gh). For Task 12: init seeds the deployment file
for origin only; say that a fork or copy adds its own file, that a re-run of
`rdk init` seeds a missing file but never changes one, that without ids the file
fails to load until they are uncommented, and that `docs/errors.md`'s
`deployment-missing-for-origin` row could mention `rdk init` as a fix (it does
not yet).


Note from Task 9's review: the `deployment-missing-for-origin` hint says "add it
(rdk init writes it for origin)", which is false until this task lands. Once it
has, check that sentence is true for what init writes (the origin's file, with
ids where `gh` gave them), and reword it if init only seeds part of it.

## Task 12: Documentation

- [x] **Step 1:** DD-15 (bootstrap by account name; parameters from the
      deployment), DD-14 if the drift check's wording changes, DD-11 step 4
      (note deployment data); the deployment spec's Configuration section points
      here; the spec's status; `docs/backlog.md` entry done; generated README's
      "Deployment data" section (the files, adding a copy, account IDs visible
      and why that is acceptable); `docs/errors.md` complete. The README and
      the spec must also say: the repository and owner ids are public, so the
      id check stops a copy of another repository's file, and reuse after a
      rename or transfer, but does not prove who wrote a file; protect
      `rdk/deployments/` and `rdk-managed/deployments/` with review (for
      example a CODEOWNERS entry for both). (Task 4's review fix; no README
      section about deployments exists yet.)
- [x] **Step 2:** lint; commit `docs: deployment data`.

Done notes: a new DD-19 records the decision (files, checks, output, selection,
what the ids prove, visible account numbers, residual risks); DD-1 notes that the
deployment files are inputs and the output stays order independent; DD-11 step 4
notes the move; DD-14 notes why the drift check wording is unchanged and how a
copy passes it; DD-15 is revised (directories by account name, the parameters
from the deployment's JSON, `bootstrap.sh`'s selection and checks, the ids from
the deployment file, `deployment-missing-for-origin` for the old warning). The
2026-12-22 deployment spec's Configuration section points at the new spec and
says which of its errors are retired; the deployment-data spec's status is
"Implemented, pending final verification", and it records the ids rule, what the
ids prove and the review advice. The generated README gains a Deployments
section (what the files are, running your own copy with add a file, bootstrap
and `github.sh`, what the ids prove, protecting both directories with
`CODEOWNERS` and review, account numbers being visible and why that is fine)
after Environments, and the Bootstrap section lists what `bootstrap.sh`
refuses; the GitHub environments and Deploying by hand sections already said
what they should (Tasks 5 and 8). `docs/errors.md`: `deployment-ids-missing` is
new, `deployment-missing-for-origin` names `rdk init` as a fix, `dir-in-defs`
excepts `rdk/deployments/`, the retired codes were listed already, and a new
"Messages from the generated scripts" table documents the pipeline's,
`bootstrap.sh`'s and `github.sh`'s deployment messages (the plain-text ones are
not codes, so the table's first column is not a code and the codes test ignores
it). `docs/backlog.md` keeps the deferred items only (instance name, option D,
region override, hosts other than github.com). Golden changes: the README of
each case (the new section, and the Bootstrap paragraph). Also fixed before this
task, in `fix(deployment): repository ids are needed only once a deployment has
environments`: Task 11's seeded file without ids made `rdk apply` refuse a
project with no environments; the `github` block is now optional until the file
lists an account or environment (`deployment-ids-missing`).

## Final verification (real GitHub repository and sandbox)

Outward-facing: agree each of these with the user before doing it.

- [x] **Step 1:** Agree with the user: which private GitHub repository (new,
      under which owner), that the sandbox account's roles will trust it, that
      its Actions runs deploy to the sandbox, and whether a second repository is
      created for the missing-deployment check.
- [x] **Step 2:** `rdk init` there from this branch's binary installed by commit
      (so the drift check runs); confirm the seeded deployment file and ids; add
      account names and environments; `rdk apply`; `bootstrap.sh` with no
      argument (one file mentions its account name); `github.sh` (by `gh`).
- [x] **Step 3:** A pull request: setup selects the repository's JSON, check,
      build, plans per environment; merge: applies in waves. Confirm no account
      number or region appears in any committed generated file except the
      deployment's JSON (`git grep`).
- [x] **Step 4:** A fork-style second deployment file in the same repository
      (`rdk/deployments/github.com/<another owner>/<name>.yaml`, placeholder
      numbers): the PR's check job prints its notice, the drift check passes,
      plans and applies are unchanged, and no job reads it.
      `bootstrap.sh` given its path refuses (wrong account); `github.sh`
      ignores it, since `gh` names another repository; and `bootstrap.sh` with
      both files present and no argument fails, listing both.
- [x] **Step 5:** A missing deployment fails: a PR that renames the repository's
      own file fails the setup job with the expected path; and, if agreed, the
      same tree pushed to a second repository with no file of its own fails
      setup the same way. An id mismatch fails setup.
- [x] **Step 6:** Clean up: destroy every environment, delete the roles stacks,
      the account stack, the retained bucket (all versions), the OIDC provider
      if this run created it; the GitHub repositories and their environments as
      agreed with the user; scratchpad emptied. Read-only checks that nothing is
      left.
- [ ] **Step 7:** Record results here; push; open the PR; CI; a Codex review
      naming the head commit (wait for its receipt comment, or ask again with
      `@codex review`).

**Results (2026-12-24),** on a throwaway private repository and the
sandbox account, with the AWS provider pinned to 6.75.0:

- `rdk init` seeded the deployment file with the ids from `gh`; `rdk apply`
  accepted a fork-style second file (another owner, account 111111111111,
  us-west-2); a grep of everything committed found account numbers, ids and
  regions only in `rdk-managed/deployments/**.json`.
- `bootstrap.sh` with no argument failed, listing both deployments; given the
  other file it printed that file's Trusting line and refused (credentials for
  another account); given this repository's it trusted the right repository id,
  owner id, environment, account and region. `github.sh` created the
  environment and ignored the other file.
- Push to main planned and applied dev (installed hashicorp/aws v6.75.0). A PR
  planned; its check job noticed the other repository's file. A PR editing the
  repository's own file got the own-file notice.
- A PR deleting the repository's JSON failed setup with "no deployment for
  github.com/<owner>/<repo>: expected rdk/deployments/…"; `rdk apply` without
  the file only warns (`deployment-missing-for-origin`). A wrong repository id
  failed setup with the id-mismatch message. No PR was merged.
- Not covered: the drift check (the binary was a development build, since
  installing by commit needs the branch pushed; PR B verified the drift check),
  and the second-repository variant of Step 5 (not created).
- Cleanup: the resources destroyed by hand, both stacks deleted, the retained
  state bucket emptied and deleted, the OIDC provider (created by this run)
  deleted; read-only checks found no stack, bucket, role or OIDC provider left.
