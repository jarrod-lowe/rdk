# Deployment, PR B: The Generated Pipeline Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `rdk apply` generates a GitHub Actions workflow that plans every environment on pull requests and applies them on merge (development and stage first, production behind its reviewers), seeded hooks the pipeline calls, and a script that sets up the GitHub environments. Builds on PR A's bootstrap (#7).

**Architecture:** DD-14's outside-file machinery is wired first, because `.github/workflows/rdk.yml` is rdk's first file outside `rdk-managed/`. That workflow is a static skeleton, byte-identical for every repository: a `setup` job reads the generated `rdk-managed/pipeline/environments.json` and fans out matrices, and every working step is a local composite action in `rdk-managed/pipeline/actions/`. Changing environments changes only `rdk-managed/`. rdk's version comes from Go's build info, so the manifest records an exact, installable version (or `dev`). A new `internal/pipeline` package renders the static workflow, `environments.json`, the composite actions and their helper scripts from the definitions and the names table; the helper scripts live in `rdk-managed/pipeline/`, so the logic is shellcheck-able and testable with a fake `aws`.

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

- [x] **Step 1:** Read DD-14 (the table, the algorithm, "loud"), `internal/manifest` (`Reconcile` returns plain errors today), `internal/repofs` (`outsideEntries`, `checkNoOutsideEntries`, `Materialize`, seeds, the swap and its failure handling, `Mem`), and `apply.run`'s manifest write (it writes a fresh manifest and never reads the previous one).
- [x] **Step 2:** FileSet: rdk-owned content at the repo root (not seeds), allowed only under a small allow-list owned by apply (`.github/workflows/rdk.yml`); anything else outside is still an internal error. Content and seeds stay separate, so one path cannot be both.
- [x] **Step 3:** Apply reads the previous manifest (`rdk-managed/manifest.json`) before replacing the managed dir; an unreadable or malformed manifest is a user error naming the file, not a panic. Reconcile becomes diagnostics: `outside-file-collision` (present, never written by rdk), `outside-file-edited` (hash differs, still generated), `outside-file-stale-edited` (hash differs, no longer generated). Each names the file and the sanctioned door for that file (for the workflow: hooks, DD-10). All are reported together, and nothing is written when any is.
- [x] **Step 4:** Order and failure: outside writes are atomic (temp and rename, mode set first); decide and document the order relative to the managed-dir swap so that a failure part-way leaves a state the next apply recovers from (the manifest must never claim a hash for a file that was not written). Deletes of stale outside files happen only after their replacement manifest is published. Mem matches Store.
- [x] **Step 5:** Apply's summary lists outside writes and removals (DD-14: loud), e.g. `wrote .github/workflows/rdk.yml (outside rdk-managed/)`.
- [x] **Step 6:** Tests: every row of DD-14's table, against Store and Mem; a two-apply evolution test (write, unchanged, edited → error, removed from generation → deleted); golden support for outside files (a case's `want/` may hold repo-root files; check how golden trees map today).
- [x] **Step 7:** gates; commit `feat(apply): rdk-owned files outside the managed dir`.

## Task 3: The workflow

- [x] **Step 1:** Read the spec's pipeline section and decisions, `internal/bootstrap` (names, role names via the names table, account and region per environment, `StateBucketName`), `internal/generate` (README, backend files, build program), and how CI installs Terraform/OpenTofu.
- [x] **Step 2:** `internal/pipeline` renders `.github/workflows/rdk.yml` (outside file, Task 2) when at least one environment exists; none → no workflow (and a previously written one is removed as stale). The workflow is a **static skeleton**, byte-identical for every repository; nothing in it depends on the definitions. GitHub does not run a symlinked workflow file, and reusable workflows called with `uses: ./…` must also live in `.github/workflows`, so the skeleton is a real file and everything variable lives in `rdk-managed/`.
  - Triggers: `pull_request` to `main`, `push` to `main`. Concurrency: one run per ref, applies on `main` never cancelled mid-run. Least-privilege `permissions` per job (plan jobs: `id-token: write, contents: read, pull-requests: write`; apply jobs: `id-token: write, contents: read`).
  - `setup`: after checkout, reads `rdk-managed/pipeline/environments.json` and outputs three matrices: every environment (plans), development and stage (first apply wave), production (second wave). A job whose matrix is empty is skipped with `if:` (GitHub fails a job with an empty matrix).
  - `check`, `build`, `plan` (matrix, PR only), `apply` (two waves, `push` to `main`): each job checks out, then runs one local composite action with `uses: ./rdk-managed/pipeline/actions/<name>`. Apply jobs set `environment: ${{ matrix.env }}` (trust needs the claim; production's reviewers gate it). Development and stage run in parallel after `check` and `build`; production after all of them.
  - Third-party actions in the skeleton and the composite actions are pinned to a full commit SHA with the version in a comment.
- [x] **Step 3:** Composite actions in `rdk-managed/pipeline/actions/<name>/action.yml` (`check`, `build`, `plan`, `apply`, `bootstrap-check`), generated from `environments.json`-independent templates plus the helper scripts they call. `environments.json` is generated: each environment's name, type, account, region, plan and apply role ARNs, state bucket.
  - `check`: reads `rdk_version` from the manifest; `dev` → notice "rdk is a development build; skipping the drift check" and succeed; otherwise `go install github.com/jarrod-lowe/rdk@<version>`, `rdk apply`, fail if `git status --porcelain` shows changes (the message says to run `rdk apply` and commit).
  - `build`: `go run ./rdk-managed/build`, artifact uploaded for plans and applies; `pre-build`/`post-build` hooks run within it.
  - `plan`: `aws-actions/configure-aws-credentials` with the plan role ARN from the matrix entry; a failure to assume is reported as "environment `prod` (account …) is not bootstrapped, or its roles trust another repository: see `rdk-managed/bootstrap/<account>/README.md`"; `bootstrap-check` (Task 4); `pre-plan` hook; plan; posts or updates one comment per environment with the plan summary (no secrets: plans can contain sensitive values, so post the summary of changes, not the full plan output; choose and document).
  - `apply`: same credentials step with the apply role; `bootstrap-check`; `pre-apply`; apply; `post-apply`.
  - Terraform: pinned version (a generator constant ≥ 1.10, documented); `init -backend-config=environments/<env>.s3.tfbackend`, `workspace select -or-create <env>`, `-var-file`.
  - First plan (decided): if the state object does not exist (`aws s3api head-object`; plan role can read it), write `backend_override.tf.json` with a local backend into the job's working copy, init, create the workspace, plan. Any head-object error other than not-found fails.
  - The logic lives in executable helper scripts under `rdk-managed/pipeline/` (bash, `set -euo pipefail`, shellcheck-clean, no constructs that hide a failed command from `set -e`) that the actions call with explicit arguments. Hooks run only if present and executable, with `RDK_ENVIRONMENT`, `RDK_ENVIRONMENT_TYPE`, `RDK_ACCOUNT`, `RDK_REGION` set.
  - Record in the generated README: a pull request's run uses the PR branch's actions, so a PR can change what its own plan job runs; the plan role is read-only and trusts only pull requests, which bounds it. This is the same as in any repository.
- [x] **Step 4:** Tests: golden case `testdata/golden/pipeline/` (three environments across two accounts, one production with reviewers); the workflow is byte-identical across golden cases; adding an environment changes only `rdk-managed/`; `actionlint` on the skeleton; YAML-parsed assertions on the workflow (triggers, permissions per job, `needs` graph, production after dev and stage, `environment` on apply jobs only, every action pinned by SHA) and on the composite actions (steps, inputs, every `uses:` pinned); helper scripts run against a fake `aws` and fake `terraform` (first-plan override, head-object failure, hook present/absent, assume-role failure message); `actionlint` and `shellcheck` in tests when installed and in CI (pin actionlint's version).
- [x] **Step 5:** gates; commit `feat(pipeline): a static workflow calling composite actions`.

## Task 4: The bootstrap check

- [x] **Step 1:** Read the spec's decisions ("Stale stacks warn; broken ones fail"), `internal/bootstrap` (profile, templates, parameters, `bootstrap.sh`'s checks).
- [x] **Step 2:** `rdk-managed/pipeline/check-bootstrap.sh <env>`, called by the `bootstrap-check` composite action: with the job's credentials, in the environment's account and region:
  - fail: bucket missing; `rdk:state-profile` missing or another profile name; roles stack missing; its `Repository` parameter is another repository's;
  - warn (`::warning::` annotation, job continues): bucket profile version behind this rdk's; roles stack template differs from the generated `roles.yaml` (`aws cloudformation get-template`, compared after normalising), or its parameters differ from `parameters/roles-<env>.json`;
  - newer profile version: notice, no warning.
  - Every AWS failure fails loudly (no constructs that hide a failed command from `set -e`). The message for out-of-date stacks points to the account's README.
- [x] **Step 3:** Confirm `ReadOnlyAccess` covers every call for the plan role (`s3:GetBucketTagging`, `cloudformation:DescribeStacks`, `cloudformation:GetTemplate`); the apply role has Admin.
- [x] **Step 4:** Tests against a fake `aws`: each fail and warn case, an AWS error, the all-good case. Template comparison robust to CloudFormation's re-serialisation (decide: compare a hash the template carries in its `Metadata`, or normalise YAML; prefer a hash in `Metadata`, set from the generated template, if it keeps the check simple). Decided: a `TemplateSha256` stack Output (same `describe-stacks` call as the parameters; Outputs survive re-serialisation), the hash of the template source with its placeholder; environments.json carries `roles_template_sha256`, `stack`, `repository` and `state_profile`.
- [x] **Step 5:** gates; commit `feat(pipeline): read-only bootstrap check`.

## Task 5: Hooks

- [x] **Step 1:** Read DD-10, `internal/generate/emitter.go` (no executable option yet), how handlers are seeded.
- [x] **Step 2:** The emitter gains an executable seed option (the file layer has it since PR A). `hooks/pre-build`, `post-build`, `pre-plan`, `pre-apply`, `post-apply` seeded once, executable, each a commented bash script that exits 0 and documents its environment variables and credentials. Seeded only when an environment exists.
- [x] **Step 3:** The composite actions run the hooks. README (generated): the hooks, when each runs, its environment, and that hooks are trusted code running with the deploy role's credentials.
- [x] **Step 4:** Tests: seeded once and never rewritten (mode included); not seeded without environments; golden.
- [x] **Step 5:** gates; commit `feat(pipeline): seeded hooks`.

## Task 6: `github.sh`

- [x] **Step 1:** Read the spec ("GitHub settings"), `environment.Reviewers`, `config.Repository`.
- [x] **Step 2:** `rdk-managed/bootstrap/github.sh` (executable, shellcheck-clean; needs `gh` authenticated as a repository admin): for each environment, create or update the GitHub environment (`gh api -X PUT repos/<repo>/environments/<env>`), deployment branches limited to `main` (custom branch policy), and for production its required reviewers (users and teams resolved to IDs via `gh api`; at most 6, confirmed against GitHub's API docs). Idempotent; never deletes environments; prints what it did. Refuses to run when `gh repo view` is not the configured repository.
- [x] **Step 3:** README: who runs it, when (after adding environments or reviewers), what it changes.
- [x] **Step 4:** Tests against a fake `gh`: create, re-run, reviewer resolution (user, team, unknown → clear error), wrong repository refused. shellcheck.
- [x] **Step 5:** gates; commit `feat(pipeline): GitHub environments script`.

## Task 7: Documentation

- [x] **Step 1:** DD-8, DD-10 realised; DD-14 (outside files wired; the workflow is the first); DD-11 step 4 complete; `docs/errors.md`; spec status; generated README's "Deploying" section describes the pipeline first and "by hand" second.
- [x] **Step 2:** lint; commit `docs: the generated pipeline (DD-8, DD-10, DD-14, DD-11 step 4)`.

## Final verification (real GitHub repository and sandbox)

Outward-facing: agree each of these with the user before doing it.

- [x] **Step 1:** Agree with the user: which GitHub repository (new, private, under which owner), that the sandbox account's roles will trust it, and that its Actions runs deploy to the sandbox.
- [x] **Step 2:** Generate a project there from this branch's binary installed by commit (so the drift check runs, not skips); bootstrap the sandbox; run `github.sh`.
- [x] **Step 3:** A pull request: check, build, a plan per environment against empty state (first plan), plan comments. Merge: dev and stage apply in parallel; production waits for a reviewer. A second PR shows plans against real state and no changes.
- [x] **Step 4:** Negative paths: an edited workflow is refused by `rdk apply`; an out-of-date roles stack warns; a hook runs with its environment; a hook without `+x` fails the job; a hand-set `wait_timer` is kept when `github.sh` PUTs an environment (rdk does not set it; confirmed on the public repository).
- [x] **Step 5:** Clean up: destroy every environment, delete stacks, the retained bucket (all versions), the OIDC provider if created; the GitHub repository and its environments as agreed with the user; scratchpad emptied.
- [ ] **Step 6:** Record results here; push; open the PR; CI; a Codex review naming the head commit.

### Results (private repository jarrod-lowe/rdk-pipeline-test, sandbox account 385898312997, ap-southeast-2)

Verified by installing rdk by commit (first 4741bb7, then 4bdf044, `v0.0.0-20261223041212-4bdf044bacb2`), on a private repository with project `pv` and environments dev, stage and prod. Steps 1 to 5 above are done; step 6 (open the PR, CI, Codex review) is still to do.

What worked:

- `rdk init` seeded the repository from origin. The first build needed `go mod tidy` after init (the seeded `go.mod` lacks the OpenTelemetry and aws-lambda-go requirements).
- `bootstrap.sh` created the account stack (termination protection on) and the three roles stacks. A stack from before the immutable-subject change is refused, verbatim: "pv-dev-rdk-bootstrap in ap-southeast-2 has no RepositoryId parameter, so it is not known to be for jarrod-lowe/rdk-pipeline-test (id 1508062318); ...". The account stack reported no changes on re-run.
- `github.sh` (unpatched, final version) created and updated dev, stage and prod with a `main` branch policy and no reviewers.
- PR #1 (run 51244891281 after a rerun): check ran the drift check (not skipped) and passed, build passed, plan for dev, stage and prod each passed against empty state ("no state yet ... planning against empty local state"), one summary comment per environment ("Plan: 9 to add"), bootstrap check passed, plan-skipped was skipped.
- Merge (run 51245869679): apply dev and stage in parallel, then apply-production, which noticed "production environment prod lists no reviewers, so no approval is required" and ran. Each applied 9 resources. State objects: `pv/dev/terraform.tfstate`, `pv/stage/terraform.tfstate`, `pv/prod/terraform.tfstate`.
- Second PR (run 51246922935): each environment planned one in-place change to the photos bucket, the edited description, as expected.
- `rdk apply` refuses a hand-edited workflow: "was edited since rdk last wrote it; rdk owns this file and regenerates it on every apply".
- A `hooks/pre-plan` line printed "hook ran for dev development 385898312997 ap-southeast-2" (and for stage and prod) in the plan logs (run 51247559402). Committed without `+x` the plan jobs failed with "hooks/pre-plan exists but is not executable: run chmod +x hooks/pre-plan and commit it" (run 51247876236).
- A roles stack deployed with TemplateSha256 "stale" made the dev plan warn "the roles stack pv-dev-rdk-bootstrap was deployed from a different roles template than this rdk generates ..." and continue (run 51248280221). After `bootstrap.sh` redeployed the generated template the warning was gone (run 51418682400).
- A definition changed without `rdk apply` failed the check job: "generates different files from the ones committed: run rdk apply and commit the result" (run 51417816407).
- Teardown: `terraform destroy` per environment through the S3 backend (9 each), the roles stacks, the account stack, the state bucket (all versions) and the OIDC provider (it did not exist beforehand) were deleted, and read-only checks found no pv roles, stacks, buckets or provider left. The GitHub repository is left for the user to delete.

Findings:

- The first `github.sh` sent `"reviewers":[]` and `prevent_self_review` even with no reviewers, which GitHub rejects on a private repository without Enterprise (422), so it failed on dev. Fixed in rdk (4bdf044).
- A new repository's OIDC subject is the immutable form (`repo:<owner>@<owner id>/<name>@<repository id>:...`), so roles trusting the name form could not be assumed. Fixed in rdk (4bdf044); `repository_id` and `repository_owner_id` are now set in the config.
- The first PR run raced the recreation of the roles stacks (CREATE_IN_PROGRESS); a rerun passed.
- The create-from-scratch path of the fixed `github.sh` was not exercised: a patched copy had already created the environments, so the unpatched script only updated them.
- My first hook line was added after the seeded `exit 0` and never ran; moved before it, it did.

Not covered here: see the public-repository results below.

#### Public repository (no AWS)

Repository jarrod-lowe/rdk-pipeline-test-public (public, so required reviewers work), placeholder account 123456789012, rdk at 9da8281.

- `rdk init` seeded `repository` and both ids (`repository_id`, `repository_owner_id`) through `gh`.
- `github.sh`, fresh create: environment `prod` created with reviewer jarrod-lowe, `prevent_self_review` false, and a `main` branch policy only. A `wait_timer` set by hand (1) SURVIVED a re-run of `github.sh`: rdk does not set it, and one set by hand is kept.
- PR #1 (run 51420951349): setup, check and build passed; plan failed at the assume step (expected, no AWS) with the `assume-failed.sh` text (environment not bootstrapped, or roles trust another repository, or the OIDC subject is not the immutable form) and a "plan failed" comment on the PR.
- Merge (run 51421485246): the empty first wave was skipped; apply-production waited for approval; after the user approved, `check-reviewers.sh` printed "production environment prod has required reviewers" using the job token (the workflow grants `actions: read`), then assume failed (expected).
- Dependabot PR #3 (run 51423002555): plan-skipped ran and printed its notice; plan and apply were skipped.
- Added in 19a2e4f: a go-mod-incomplete warning. Its title overstates: it warns with the commands rather than removing the `go mod tidy` step.

Not covered: fork pull requests (they need a second account); a signature check of the test repository's commits (no allowed-signers file here).
