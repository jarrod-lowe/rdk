# Deployment data: separating per-deployment values from shared definitions

**Status:** Design started; decisions below agreed 2026-12-24;
implementation not planned yet (after PR B, #8). Builds on DD-11 step 4
(`2026-12-22-deployment-design.md`).

## Problem

Today a repository's identity (`repository`, `repository_id`,
`repository_owner_id`), its account numbers, regions, reviewers and state
prefix all live in `rdk/` (`config.yaml` and the environment definitions) and
are baked into generated files: `environments.json`, the `.s3.tfbackend`
files, the `bootstrap/<account>/` directories and parameter files, the
provider's account guard, and global resource names.

Someone who runs their own copy of a repository from their own GitHub account,
into their own cloud accounts, must edit those values. Then:

- every merge from upstream conflicts on the edited files;
- upstream's drift check (DD-14) fails on the copy's values, because the
  committed tree no longer matches what upstream's definitions generate;
- the copy's pipeline tries upstream's roles. The immutable OIDC subject in
  their trust policies refuses it, but noisily.

## Principle

**An account number is data; an account name is definition.** Definitions are
shared and say what exists; data says where one deployment of them runs.

## Decisions

### The split

| Data (per deployment) | Definition (shared) |
| --- | --- |
| Account number, per account name | Account names |
| Region, per environment | Environment names and types |
| Repository, with its two ids | Resources |
| Reviewers (GitHub logins) | |
| State prefix (with a default) | |

- **Region is data.** Someone running their own copy may live elsewhere, and
  chooses their own region. There is no default region in definitions: one
  source per value.
- **Fixed-region needs belong to resource kinds, not environments.** A
  CloudFront certificate in `us-east-1` is the kind's requirement, whatever
  region the environment is in.
- **Definitions must not assume a region:** no hard-coded regional endpoints or
  availability zone names. rdk can check this as kinds are added.
- **Reviewers are data** because a copy has its own people.

### Where the data lives

**Option A: a committed file per repository**,
`rdk/deployments/<owner>/<repo>.yaml`, selected by the repository rdk runs in
(`GITHUB_REPOSITORY` in CI; the `origin` remote locally).

- It is reviewed in pull requests, validated by `rdk apply`, works offline, and
  is platform-neutral: later platforms add sections.
- **Option D** (values may reference GitHub variables, for anyone who wants
  account numbers out of git) may come later, on top of A.

The options considered:

- **A, a committed file per repository: chosen**, as above.
- **B, GitHub variables: rejected.** They bypass review, are validated only at
  run time, are GitHub-specific, and give little real secrecy, since public
  logs and ARNs show the numbers anyway.
- **C, a separate deployment repository: rejected.** It means two repositories,
  application pull requests lose their plans, and the model changes a lot.
- **D, A with values that may reference GitHub variables: maybe later,** for
  anyone who wants numbers out of git.
- **E, one shared file: rejected.** Adjacent edits conflict, and upstream holds
  everyone's data.
- **F, the status quo: rejected.** It is the problem above.

### Account numbers in public repositories

They are **not hidden.** AWS's position is that account IDs are not secret,
sensitive or confidential
(<https://docs.aws.amazon.com/accounts/latest/reference/manage-acct-identifiers.html>).
They leak through plan logs, ARNs and rdk's own resource names anyway, so
hiding them in the repository would be effort without a benefit. Security
comes from other controls: the trust conditions (the immutable OIDC subject,
pull request and environment scoping), the fork and Dependabot skips, and the
state bucket policy. The generated README says that account IDs are visible in
a public repository and its logs, and why that is acceptable.

### Consequence: generated output holds no deployment data

Committed generated output must contain no deployment data. That keeps DD-1's
determinism, and the drift check, working in every copy: the same definitions
generate the same tree whoever runs them.

Deployment data is therefore resolved at run time:

- the setup job loads the running repository's deployment file and passes
  accounts and regions to the jobs that need them;
- `terraform init -backend-config` replaces the generated `.s3.tfbackend`;
- a Terraform variable replaces the provider's account guard and the account in
  global names;
- bootstrap directories are named by account name, not number;
- `bootstrap.sh` and `github.sh` read the numbers from the deployment file.

### No deployment file for the running repository

**Fail**, not skip, with a clear message. A forked repository has Actions
workflows disabled until its owner enables them, so a fork nobody has set up
is not noisy by default.

### Other repositories' deployment files in a pull request

**Accepted.** rdk only ever reads the running repository's file, so the others
are inert. Refusing them would hit nearly every contributor who runs their own
copy: their file sits on their main branch, so it is in every pull request
branch. Instead the check job prints a notice, "this PR adds/changes a
deployment for `<owner>/<repo>`", so maintainers decide in review.

### Deferred

- **An instance name** (a suffix for roles and state keys) for two copies
  sharing one account. Unlikely, since different people do not share accounts;
  revisit if needed.
- **Fork pull requests against upstream:** plans stay skipped (no credentials).
  A maintainer who wants a plan reviews the change, then pushes the branch into
  the repository. The README documents this.
- **`pull_request_target`:** rejected. It would run fork code with the plan
  role's account-wide read access.

## Open

- The exact deployment file schema.
- Migrating the existing `rdk/config.yaml` fields (repository ids and so on) to
  the deployment file. rdk has no users beyond its own testing, so no
  compatibility shim is planned; confirm in the design.
- How local commands pick the deployment: `origin`, with an override flag?
- Per-platform sections.
