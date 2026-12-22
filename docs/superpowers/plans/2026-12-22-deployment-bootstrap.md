# Deployment, PR A: Bootstrap and Remote State Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `rdk apply` generates, per AWS account, CloudFormation bootstrap (a shared state bucket in the account regional namespace, the OIDC provider, and per-environment plan and apply roles) plus a script a person runs once. The generated Terraform keeps its state in that bucket through the S3 backend. PR B (the pipeline) builds on this.

**Architecture:** Everything PR A generates lives in `rdk-managed/` (bootstrap in `rdk-managed/bootstrap/`), so DD-14's outside-file machinery is not needed yet: PR B wires it for the workflow. A new `internal/bootstrap` package renders the templates, parameters, script and README from the definitions and the names table; role and stack names come from the naming policy under the reserved resource name `rdk`. The Terraform root switches from the local backend to S3, with a backend file per environment.

**Tech Stack:** Go 1.26, CloudFormation (YAML), AWS CLI in the generated script, Terraform/OpenTofu S3 backend with `use_lockfile`.

**Design spec:** `docs/superpowers/specs/2026-12-22-deployment-design.md`. **Decisions:** DD-15 (revised), DD-11 step 4.

**Standing rules for implementers:** test first, showing each behavioural failure; no panics; no mutable package-level test seams; every new diagnostic code in `internal/diag/codes.go` (`all`, `IsWarning` where a warning) and `docs/errors.md`; every new field has a description and an example; output deterministic and independent of definition order (extend `order_test.go`); IAM policies in CloudFormation are written as policy documents in the template, never assembled as strings; British English; do not touch files you did not change; if `git commit` fails on signing, stop and report.

---

## Task 1: Executable files in repofs

Pipelines, hooks and bootstrap all need executable files, and today every file is written `0o644` with no mode on a FileSet entry. Make it a general feature now.

- [x] **Step 1:** Read `internal/repofs` (FileSet entries, managed writes in `Materialize`, seeds, `Mem`, the golden and evolution tests' comparison of trees).
- [x] **Step 2:** A FileSet entry can be marked executable (for example `set.Executable(path)` or an option on the write; choose the smallest API that cannot be forgotten silently). Managed files and seeds both support it.
- [x] **Step 3:** `Store` writes executables `0o755` (files) and keeps `0o644` otherwise; the temp-and-rename paths set the mode before the rename, so a published file is never briefly non-executable. Seeds: written executable once, then never touched (DD-3), including their mode.
- [x] **Step 4:** `Mem` records modes, and the golden test compares them: a `want/` tree's executable bit is part of the expected output (git tracks it). Decide how golden cases record it (the file's mode in `testdata`, checked by the test) and document it in `golden_test.go`.
- [x] **Step 5:** Tests: executable managed file, executable seed, mode survives the swap, a non-executable file stays `0o644`, determinism unaffected. Windows is not a target (say so where modes are set).
- [x] **Step 6:** gates; commit `feat(repofs): executable files`.

## Task 2: Configuration

- [x] **Step 1:** `config`: `repository` (`owner/name`, GitHub's character rules, pattern field) and `state` (`prefix`, default `rdk-terraform-state`; `profile`, choices `standard`, default `standard`). Nested settings: check whether schema supports an object field; if not, add the smallest generic support, tested.
- [x] **Step 2:** `environment`: optional `reviewers` (list of `user` or `org/team`). Production without reviewers: warning `production-unreviewed`.
- [x] **Step 3:** `repository-missing` when any environment exists and `repository` is unset; `reserved-name` for a definition named `rdk`; `state-prefix-too-long` when `<prefix>-<account>-<region>-an` exceeds 63 for any environment (report the room).
- [x] **Step 4:** `rdk init` seeds `repository` from `git remote get-url origin` when it is a GitHub URL (ssh or https, with or without `.git`), else leaves it commented out with an example. Never print credentials embedded in a remote URL. Tests for each URL form.
- [x] **Step 5:** gates; commit `feat(config): repository, state settings, reviewers`.

## Task 3: Bootstrap generation

- [x] **Step 1: Names.** The naming run gains, per environment, requests for the pseudo-resource `rdk`: plan role (qualifier `plan`), apply role (`apply`), roles stack (`bootstrap`; Flat, 1–128, namespace `aws/cloudformation-stack/<account>/<region>`). Reported like any other names (README physical names list them under "rdk").
- [x] **Step 2: `account.yaml`.** As the spec: bucket with `BucketNamespace: account-regional` and its full name, profile `standard` version 1 (versioning, SSE-S3, public access block, TLS-only bucket policy, noncurrent expiry 90 days, tag `rdk:state-profile`), conditional OIDC provider (`CreateOIDCProvider`), `DeletionPolicy: Retain` on bucket and provider, outputs. Profile content pinned by a test (hash per version).
- [x] **Step 3: `roles.yaml`.** Parameters: repository, environment, account, region, role names, state bucket, state key prefix. Plan role: trust `repo:<owner>/<name>:pull_request` and `aud`; `ReadOnlyAccess`; `s3:GetObject` on `<project>/<env>/terraform.tfstate`; `s3:PutObject`/`DeleteObject` on only `<project>/<env>/terraform.tfstate.tflock`; `s3:ListBucket` on the bucket (with a prefix condition). Apply role: trust `repo:<owner>/<name>:environment:<env>`; `AdministratorAccess`; explicit denies on `s3:DeleteBucket` and `s3:PutBucketPolicy`/`DeleteBucketPolicy` for the state bucket and on writes to any state path outside `<project>/`.
- [x] **Step 4: parameters and `bootstrap.sh`.** One parameters file per stack instance. The script (bash, `set -euo pipefail`, shellcheck-clean): per region, find the OIDC provider, deploy or check the account stack (profile name mismatch → error; older version → update; newer → note; never downgrade), enable termination protection; then each environment's roles stack. Idempotent. Prints what it did. It never deletes anything. Written executable (Task 1), so it runs as `rdk-managed/bootstrap/<account>/bootstrap.sh`.
- [x] **Step 5: README** per account: what the stacks create, who runs the script (AWS admin for that account), from a reviewed branch, that the OIDC provider and bucket are shared and retained, and how to remove a repo's roles (delete its role stacks) without touching shared parts.
- [x] **Step 6: Tests and linting.** Golden case `testdata/golden/bootstrap/` (two environments in one account, one in another). `cfn-lint` and `shellcheck` run in a test when installed (skipped otherwise, like the Terraform validate test) and in CI (add both to the workflow).
- [x] **Step 7:** gates; commit `feat(bootstrap): CloudFormation for state and deploy roles`.

**Implementation notes.** Names are asked by `internal/bootstrap.Needs`, a provider beside the kinds (not registered), called by `apply.nameTable` for each environment in the same run and clash check as resources; a clash is reported against the author's file. Rdk's names are left out of the Terraform variables files. The account template takes the prefix as a parameter and builds the bucket name from `AWS::AccountId` and `AWS::Region`; `ThumbprintList` is omitted (optional). The profile fragment and its hash live in `internal/bootstrap/profile.go` and its test. The cross-project write guard is in the bucket policy keyed on a principal tag `rdk:project`, because a role's own policy cannot exclude one prefix without denying every other bucket. The plan role also lists the bucket under `<project>/` (Terraform lists it for workspaces) and reads its lock file. `aws cloudformation deploy` accepts a parameters file only as the sole override, so there are two account parameter files per region (with and without the OIDC provider). The script reads the profile from the bucket's tag.

## Task 4: The S3 backend

- [x] **Step 1:** The root's backend becomes `s3` (empty block); per environment, `environments/<env>.s3.tfbackend` with bucket, region, `key = "terraform.tfstate"`, `workspace_key_prefix = "<project>"`, `use_lockfile = true`. The workspace guard and `required_version` stay.
- [x] **Step 2:** README "Deploying by hand": `terraform init -backend-config=environments/<env>.s3.tfbackend -reconfigure`, select the workspace, apply with the variables file; note bootstrap must have run. No migration instructions: no repo has used the local backend.
- [x] **Step 3:** `.rdk/state/` retired: DD-14's table, apply's state guard text, README. Keep the guard against state inside `rdk-managed/`.
- [x] **Step 4:** golden cases regenerated and read; `TestTerraformValidate` passes (`init -backend=false`).
- [x] **Step 5:** gates; commit `feat(generate): S3 backend per environment`.

## Task 5: Documentation

- [x] **Step 1:** DD-15 revised (CloudFormation; per account and region; shared bucket in the account regional namespace; profiles); DD-14 (`.rdk/state/` retired; outside files still unwired until PR B), DD-15's location (inside the managed dir); DD-11 step 4 progress; `docs/errors.md` complete; spec status.
- [x] **Step 2:** cspell, markdownlint; commit `docs: record bootstrap and remote state`.

---

## Final verification (sandbox)

- [x] **Step 1:** Before anything: list the sandbox account's OIDC providers and CloudFormation stacks (read-only profile). If a GitHub OIDC provider already exists, the run must use it and must not delete it at clean-up.
- [x] **Step 2:** Fresh repo from this branch's binary: project `fv`, environments `dev` and `stage` in the sandbox account, a Lambda reading a bucket. Run `rdk-managed/bootstrap/<account>/bootstrap.sh` with the admin profile. Confirm: bucket `rdk-terraform-state-<account>-ap-southeast-2-an` with versioning, encryption, public access block, TLS policy, lifecycle and profile tag; termination protection on; both role stacks; role names from the policy; trust policies naming the repository and environment.
- [x] **Step 3:** Run the script again: no changes. Change the profile tag's name on the bucket by hand: the script refuses. Restore it.
- [x] **Step 4:** Deploy both environments by hand through the S3 backend; state at `fv/dev/terraform.tfstate` and `fv/stage/terraform.tfstate`; invoke each Lambda; `terraform plan` shows no changes.
- [x] **Step 5:** Clean up: destroy both environments; delete both role stacks; disable termination protection and delete the account stack; empty and delete the retained bucket (all versions); delete the OIDC provider only if Step 1 found none; confirm everything is gone; empty the scratchpad.

<!-- cspell:ignore devx -->

**Results (2026-12-22, sandbox account, ap-southeast-2):**

- Step 1: no GitHub OIDC provider and no rdk stacks before the run, so bootstrap created the provider and clean-up deleted it.
- Step 2: `bootstrap.sh` created the account stack (with `account-ap-southeast-2-oidc.json`) and both roles stacks. Bucket `rdk-terraform-state-<account>-ap-southeast-2-an`: versioning on, AES256, public access fully blocked, noncurrent versions expire after 90 days, tag `rdk:state-profile = standard@1`, the bucket policy accepted with `${aws:PrincipalTag/rdk:project}/${aws:PrincipalTag/rdk:environment}` in `NotResource`. Termination protection on. Roles `fv-dev-rdk-plan`, `fv-dev-rdk-apply`, `fv-stage-rdk-apply` (and the stage plan role) tagged with project and environment; trust subjects `repo:example-org/fv:pull_request` and `repo:example-org/fv:environment:<env>`, audience `sts.amazonaws.com`.
- Step 3: the second run reported "No changes to deploy" for all three stacks. A profile-name mismatch was refused (tested by changing the script's `PROFILE` rather than the bucket's tag: the same comparison, without drifting the stack). A deployed profile newer than the script's was left alone ("never downgraded").
- Bucket guard, with a temporary role tagged `rdk:project=fv`, `rdk:environment=dev` (deleted afterwards): writing `fv/dev/probe` allowed; `fv/stage/probe`, `other/dev/probe`, `fv/devx/probe` and deleting `fv/stage/terraform.tfstate` all denied by the bucket policy.
- Step 4: both environments applied through the S3 backend (9 resources each); state at `fv/dev/terraform.tfstate` and `fv/stage/terraform.tfstate`, lock objects removed after each run; `terraform plan` showed no changes, and still none after a further `rdk apply` and re-init. The Lambdas were not invoked: nothing about them changed in this PR (PR #6 verified them).
- Step 5: both environments destroyed; roles stacks deleted; termination protection disabled and the account stack deleted; 41 object versions removed and the retained bucket deleted; the OIDC provider deleted. Confirmed afterwards: no OIDC provider, rdk stacks, buckets, `fv-` roles, Lambdas or log groups remain. Scratchpad emptied.
- Not verified: the plan and apply roles themselves (they trust only GitHub's OIDC tokens, so PR B's pipeline run verifies them).

- [ ] **Step 6:** Record results here; push; open the PR; wait for CI and a Codex receipt naming the head commit.
