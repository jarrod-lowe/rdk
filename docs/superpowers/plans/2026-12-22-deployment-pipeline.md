# Deployment, PR B: The Generated Pipeline Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `rdk apply` generates a GitHub Actions workflow that plans every environment on pull requests and applies them on merge (development and stage first, production behind its reviewers), seeded hooks the pipeline calls, and a script that sets up the GitHub environments. Builds on PR A's bootstrap (#7).

**Architecture:** DD-14's outside-file machinery is wired first, because `.github/workflows/rdk.yml` is rdk's first file outside `rdk-managed/`. rdk's version comes from Go's build info, so the manifest records an exact, installable version (or `dev`). A new `internal/pipeline` package renders the workflow and its helper scripts from the definitions and the names table; helper scripts live in `rdk-managed/pipeline/`, so the workflow stays short and the logic is shellcheck-able and testable with a fake `aws`.

**Tech Stack:** Go 1.26, GitHub Actions YAML, bash (shellcheck-clean), AWS CLI, Terraform with the S3 backend, the `gh` CLI in `github.sh`.

**Design spec:** `docs/superpowers/specs/2026-12-22-deployment-design.md` ("The pipeline (PR B)", its "Decided 2026-12-22 (PR B)" list, "For PR B"). **Decisions:** DD-8, DD-10, DD-14, DD-15, DD-11 step 4.

**Standing rules for implementers:** test first, showing each behavioural failure; no panics; no mutable package-level test seams; every new diagnostic code in `internal/diag/codes.go` (`all`, `IsWarning` where a warning) and `docs/errors.md`; output deterministic and independent of definition order (extend `order_test.go`); third-party actions pinned to a full commit SHA with the version in a comment; workflow permissions least-privilege per job; no secrets or credentials in generated files or output; British English; do not touch files you did not change; if `git commit` fails on signing, stop and report.

---

## Task 1: rdk's version from build info

- [x] **Step 1:** Read `internal/version`, `cmd/version.go`, where the manifest records `RdkVersion`, and the golden tests' handling of the version.
- [x] **Step 2:** `version.Version` becomes a function of build info (injected for tests: `version.From(info *debug.BuildInfo, ok bool) string`): the main module's version when it is a real version or pseudo-version (`go install …@v1.2.3`, `…@<commit>`); `dev` for `(devel)`, an empty version, or no build info (`go build`, `go run`, tests). Keep a single accessor the rest of the code calls.
- [x] **Step 3:** The manifest records it; `rdk version` prints it. Golden cases must not depend on the test binary's version (check how they pin it today and keep that).
- [x] **Step 4:** Tests: tag, pseudo-version, `(devel)`, empty, no build info.
- [x] **Step 5:** gates; commit `feat(version): rdk's version from Go's build info`.

## Task 2: Outside files (DD-14)

- [ ] **Step 1:** Read DD-14 (the table, the algorithm, "loud"), `internal/manifest` (`Reconcile` returns plain errors today), `internal/repofs` (`outsideEntries`, `checkNoOutsideEntries`, `Materialize`, seeds, the swap and its failure handling, `Mem`), and `apply.run`'s manifest write (it writes a fresh manifest and never reads the previous one).
- [ ] **Step 2:** FileSet: rdk-owned content at the repo root (not seeds), allowed only under a small allow-list owned by apply (`.github/workflows/rdk.yml`); anything else outside is still an internal error. Content and seeds stay separate, so one path cannot be both.
- [ ] **Step 3:** Apply reads the previous manifest (`rdk-managed/manifest.json`) before replacing the managed dir; an unreadable or malformed manifest is a user error naming the file, not a panic. Reconcile becomes diagnostics: `outside-file-collision` (present, never written by rdk), `outside-file-edited` (hash differs, still generated), `outside-file-stale-edited` (hash differs, no longer generated). Each names the file and the sanctioned door for that file (for the workflow: hooks, DD-10). All are reported together, and nothing is written when any is.
- [ ] **Step 4:** Order and failure: outside writes are atomic (temp and rename, mode set first); decide and document the order relative to the managed-dir swap so that a failure part-way leaves a state the next apply recovers from (the manifest must never claim a hash for a file that was not written). Deletes of stale outside files happen only after their replacement manifest is published. Mem matches Store.
- [ ] **Step 5:** Apply's summary lists outside writes and removals (DD-14: loud), e.g. `wrote .github/workflows/rdk.yml (outside rdk-managed/)`.
- [ ] **Step 6:** Tests: every row of DD-14's table, against Store and Mem; a two-apply evolution test (write, unchanged, edited → error, removed from generation → deleted); golden support for outside files (a case's `want/` may hold repo-root files; check how golden trees map today).
- [ ] **Step 7:** gates; commit `feat(apply): rdk-owned files outside the managed dir`.

## Task 3: The workflow

- [ ] **Step 1:** Read the spec's pipeline section and decisions, `internal/bootstrap` (names, role names via the names table, account and region per environment, `StateBucketName`), `internal/generate` (README, backend files, build program), and how CI installs Terraform/OpenTofu.
- [ ] **Step 2:** `internal/pipeline` renders `.github/workflows/rdk.yml` (outside file, Task 2) when at least one environment exists; none → no workflow (and a previously written one is removed as stale).
  - Triggers: `pull_request` to `main`, `push` to `main`. Concurrency: one run per ref, applies on `main` never cancelled mid-run.
  - `check`: reads `rdk_version` from the manifest; `dev` → notice "rdk is a development build; skipping the drift check" and succeed; otherwise `go install github.com/jarrod-lowe/rdk@<version>`, `rdk apply`, fail if `git status --porcelain` shows changes (the message says to run `rdk apply` and commit).
  - `build`: `go run ./rdk-managed/build`, artifact uploaded for plans and applies; `pre-build`/`post-build` hooks.
  - `plan/<env>` (PR only), one job per environment, `permissions: id-token: write, contents: read, pull-requests: write`; assumes the plan role; bootstrap check (Task 4); `pre-plan` hook; plan; posts or updates one comment per environment with the plan summary (no secrets: plans can contain sensitive values, so post the summary of changes, not the full plan output — choose and document).
  - `apply/<env>` (push to `main`), `environment: <env>` (trust needs the claim; production's reviewers gate it); development and stage in parallel after `check` and `build`; production after all of them; bootstrap check; `pre-apply`; apply; `post-apply`.
  - Credentials: `aws-actions/configure-aws-credentials` with the role ARN from the names table; a failure to assume is reported as "environment `prod` (account …) is not bootstrapped, or its roles trust another repository: see `rdk-managed/bootstrap/<account>/README.md`".
  - Terraform: pinned version (a generator constant ≥ 1.10, documented); `init -backend-config=environments/<env>.s3.tfbackend`, `workspace select -or-create <env>`, `-var-file`.
  - First plan (decided): if the state object does not exist (`aws s3api head-object`; plan role can read it), write `backend_override.tf.json` with a local backend into the job's working copy, init, create the workspace, plan. Any head-object error other than not-found fails.
- [ ] **Step 3:** The job logic lives in executable helper scripts under `rdk-managed/pipeline/` (bash, `set -euo pipefail`, shellcheck-clean, no constructs that hide a failed command from `set -e`); the workflow calls them with explicit arguments. Hooks run only if present and executable, with `RDK_ENVIRONMENT`, `RDK_ENVIRONMENT_TYPE`, `RDK_ACCOUNT`, `RDK_REGION` set.
- [ ] **Step 4:** Tests: golden case `testdata/golden/pipeline/` (three environments across two accounts, one production with reviewers); YAML-parsed assertions (triggers, permissions per job, `needs` graph, production after dev and stage, environments on apply jobs only, every action pinned by SHA); helper scripts run against a fake `aws` and fake `terraform` (first-plan override, head-object failure, hook present/absent, assume-role failure message); `actionlint` and `shellcheck` in tests when installed and in CI (pin actionlint's version).
- [ ] **Step 5:** gates; commit `feat(pipeline): the generated GitHub Actions workflow`.

## Task 4: The bootstrap check

- [ ] **Step 1:** Read the spec's decisions ("Stale stacks warn; broken ones fail"), `internal/bootstrap` (profile, templates, parameters, `bootstrap.sh`'s checks).
- [ ] **Step 2:** `rdk-managed/pipeline/check-bootstrap.sh <env>`: with the job's credentials, in the environment's account and region:
  - fail: bucket missing; `rdk:state-profile` missing or another profile name; roles stack missing; its `Repository` parameter is another repository's;
  - warn (`::warning::` annotation, job continues): bucket profile version behind this rdk's; roles stack template differs from the generated `roles.yaml` (`aws cloudformation get-template`, compared after normalising), or its parameters differ from `parameters/roles-<env>.json`;
  - newer profile version: notice, no warning.
  - Every AWS failure fails loudly (no constructs that hide a failed command from `set -e`). The message for out-of-date stacks points to the account's README.
- [ ] **Step 3:** Confirm `ReadOnlyAccess` covers every call for the plan role (`s3:GetBucketTagging`, `cloudformation:DescribeStacks`, `cloudformation:GetTemplate`); the apply role has Admin.
- [ ] **Step 4:** Tests against a fake `aws`: each fail and warn case, an AWS error, the all-good case. Template comparison robust to CloudFormation's re-serialisation (decide: compare a hash the template carries in its `Metadata`, or normalise YAML; prefer a hash in `Metadata`, set from the generated template, if it keeps the check simple).
- [ ] **Step 5:** gates; commit `feat(pipeline): read-only bootstrap check`.

## Task 5: Hooks

- [ ] **Step 1:** Read DD-10, `internal/generate/emitter.go` (no executable option yet), how handlers are seeded.
- [ ] **Step 2:** The emitter gains an executable seed option (the file layer has it since PR A). `hooks/pre-build`, `post-build`, `pre-plan`, `pre-apply`, `post-apply` seeded once, executable, each a commented bash script that exits 0 and documents its environment variables and credentials. Seeded only when an environment exists.
- [ ] **Step 3:** README (generated): the hooks, when each runs, its environment, and that hooks are trusted code running with the deploy role's credentials.
- [ ] **Step 4:** Tests: seeded once and never rewritten (mode included); not seeded without environments; golden.
- [ ] **Step 5:** gates; commit `feat(pipeline): seeded hooks`.

## Task 6: `github.sh`

- [ ] **Step 1:** Read the spec ("GitHub settings"), `environment.Reviewers`, `config.Repository`.
- [ ] **Step 2:** `rdk-managed/bootstrap/github.sh` (executable, shellcheck-clean; needs `gh` authenticated as a repository admin): for each environment, create or update the GitHub environment (`gh api -X PUT repos/<repo>/environments/<env>`), deployment branches limited to `main` (custom branch policy), and for production its required reviewers (users and teams resolved to IDs via `gh api`; at most 6, confirmed against GitHub's API docs). Idempotent; never deletes environments; prints what it did. Refuses to run when `gh repo view` is not the configured repository.
- [ ] **Step 3:** README: who runs it, when (after adding environments or reviewers), what it changes.
- [ ] **Step 4:** Tests against a fake `gh`: create, re-run, reviewer resolution (user, team, unknown → clear error), wrong repository refused. shellcheck.
- [ ] **Step 5:** gates; commit `feat(pipeline): GitHub environments script`.

## Task 7: Documentation

- [ ] **Step 1:** DD-8, DD-10 realised; DD-14 (outside files wired; the workflow is the first); DD-11 step 4 complete; `docs/errors.md`; spec status; generated README's "Deploying" section describes the pipeline first and "by hand" second.
- [ ] **Step 2:** lint; commit `docs: the generated pipeline (DD-8, DD-10, DD-14, DD-11 step 4)`.

## Final verification (real GitHub repository and sandbox)

Outward-facing: agree each of these with the user before doing it.

- [ ] **Step 1:** Agree with the user: which GitHub repository (new, private, under which owner), that the sandbox account's roles will trust it, and that its Actions runs deploy to the sandbox.
- [ ] **Step 2:** Generate a project there from this branch's binary installed by commit (so the drift check runs, not skips); bootstrap the sandbox; run `github.sh`.
- [ ] **Step 3:** A pull request: check, build, a plan per environment against empty state (first plan), plan comments. Merge: dev and stage apply in parallel; production waits for a reviewer. A second PR shows plans against real state and no changes.
- [ ] **Step 4:** Negative paths: an edited workflow is refused by `rdk apply`; an out-of-date roles stack warns; a hook runs with its environment.
- [ ] **Step 5:** Clean up: destroy every environment, delete stacks, the retained bucket (all versions), the OIDC provider if created; the GitHub repository and its environments as agreed with the user; scratchpad emptied.
- [ ] **Step 6:** Record results here; push; open the PR; CI; a Codex review naming the head commit.
