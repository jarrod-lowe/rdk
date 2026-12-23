# Deployment data: separating per-deployment values from shared definitions

**Status:** Designed. Decisions agreed 2026-12-24, including the deployment
file's path and schema, migration, selection and the per-deployment JSON
(which revises "Generated output", below); the points under Still open are
for the plan to confirm. Plan:
`docs/superpowers/plans/2026-12-24-deployment-data.md`. Not implemented. Builds
on DD-11 step 4 (`2026-12-22-deployment-design.md`).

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
| Repository: its path (host, owner, name), two ids | Resources |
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
`rdk/deployments/<host>/<owner>/<repo>.yaml`, for example
`rdk/deployments/github.com/acme/app.yaml`. Whatever acts on a deployment
chooses the file for the repository it runs in (see Selection).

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

### The path includes the host (2026-12-24)

`rdk/deployments/<host>/<owner>/<repo>.yaml`, not `<owner>/<repo>.yaml`:

- it is unambiguous across github.com, GitHub Enterprise Server hosts and
  GitLab, where the same owner and name can mean different repositories;
- it is cheap now and costly later: adding a level once files exist moves
  every file in every copy;
- both places that choose a file know the host: CI has `GITHUB_SERVER_URL`,
  and the `origin` remote has it;
- GitLab's nested groups only make the path deeper
  (`gitlab.com/group/subgroup/app.yaml`); on GitHub the owner is exactly one
  level;
- it matches Go's module path convention (`github.com/acme/app`), which rdk's
  users already read.

The host decides the source-control platform. The file's `github:` section
holds that platform's settings, for github.com and for GitHub Enterprise
Server hosts alike.

### The deployment file (2026-12-24)

```yaml
# rdk/deployments/github.com/acme/app.yaml
github:
  repository_id: "1508062318"
  owner_id: "41766555"
aws:
  state_prefix: rdk-terraform-state   # optional
  accounts:
    workloads-dev:  "111111111111"
    workloads-prod: "111111111112"
environments:
  dev:  {region: ap-southeast-2}
  prod: {region: ap-southeast-2, reviewers: [alice]}
```

```yaml
# rdk/prod.yaml (a definition)
kind: environment
name: prod
description: Production
type: production
account: workloads-prod
```

- **The path is the key.** The file does not repeat the repository's host,
  owner or name; they come from its path, in the platform's exact
  capitalisation (the trust policies compare the names case-sensitively, and
  the pipeline selects by `GITHUB_REPOSITORY`, which is exact).
- **Ids are checked.** `rdk apply` checks that `repository_id` and `owner_id`
  are well-formed (digits, in quotes). Where it can, rdk also checks that they
  match: `rdk init` looks them up with `gh`, the pipeline compares them with
  `GITHUB_REPOSITORY_ID` and `GITHUB_REPOSITORY_OWNER_ID`, and `github.sh`
  asks `gh`.
- **Account names are definitions.** Environment definitions say
  `account: <name>`; the deployment file maps each name to a 12-digit number,
  in quotes. Two names may map to one number: one copy may separate what
  another puts in a single account.
- **Each file is complete and exact.** It must give a number for every account
  name an environment uses and a region for every environment. A missing entry
  is an error, and so is an unused one (an account name no environment uses,
  or an environment that does not exist). Each file is checked on its own, and
  an error names the file.
- `aws.state_prefix` is optional, defaults to `rdk-terraform-state`, and must
  leave a valid bucket name in every region the file uses.
- `reviewers` apply to production environments, at most 6, as before; a
  production environment with none is warned about, per file.

### Migration (2026-12-24)

**No compatibility shim:** rdk has no users beyond its own testing. The old
fields are removed, and each gives a "moved to `rdk/deployments/…`" error that
names its new home:

| Old field | New home |
| --- | --- |
| `config.yaml` `repository` | the deployment file's path |
| `config.yaml` `repository_id` | `github.repository_id` |
| `config.yaml` `repository_owner_id` | `github.owner_id` |
| `config.yaml` `state.prefix` | `aws.state_prefix` |
| environment `account`, a number | `aws.accounts.<name>` (`account` names it) |
| environment `region` | `environments.<env>.region` |
| environment `reviewers` | `environments.<env>.reviewers` |

`rdk init` writes the deployment file for the `origin` repository, with the
ids from `gh` as now, and the seeded `config.yaml` loses its repository lines.

### Selection (2026-12-24)

**`rdk apply` does not choose.** It validates every deployment file against
the definitions and generates output for each.

**Things that act choose one:**

- the pipeline, by the host of `GITHUB_SERVER_URL` and `GITHUB_REPOSITORY`;
- `bootstrap.sh` and `github.sh`, by the `origin` remote by default, with an
  argument naming another (`<host>/<owner>/<repo>`).

### No deployment file for the running repository

**Fail**, not skip, with a clear message naming the path expected. A forked
repository has Actions workflows disabled until its owner enables them, so a
fork nobody has set up is not noisy by default.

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

### Generated output: one JSON file per deployment

**Revised 2026-12-24.** The first version of this decision said generated
output holds no deployment data at all, with every value resolved at run time.
Instead, rdk generates **one JSON file per deployment**,
`rdk-managed/deployments/<host>/<owner>/<repo>.json`, from each committed
deployment file. It holds that deployment's resolved data: the repository's
identity and ids, and for each environment its account number, region, role
ARNs, state bucket and reviewers. The pipeline's setup job and the scripts read
it with `jq`.

**Everything else generated stays data-free:** no account numbers, regions or
repository identity in `environments.json`, the backend files, the bootstrap
directories (named by account name), the provider's account guard, or names.

This keeps what the first version was for:

- **DD-1 holds:** the output is a function of the committed files, deployment
  files included.
- **No conflicts:** a copy's output differs from upstream's only by its own
  JSON file, at its own path, generated from its own deployment file.
- **The drift check passes in every copy:** each copy's committed tree is what
  its definitions and deployment files generate.

At run time, the deployment's JSON supplies what the data-free files leave
out:

- the setup job finds the running repository's JSON and fails without one;
- `terraform init` gets the state bucket and region as `-backend-config`
  values;
- a Terraform variable carries the account and region to the provider's guard
  and to global names;
- `bootstrap.sh` and `github.sh` read the numbers, ids and reviewers from it.

### Other repositories' deployment files in a pull request

**Accepted.** rdk only ever reads the running repository's file, so the others
are inert, and so is the JSON generated from each. Refusing them would hit
nearly every contributor who runs their own copy: their file sits on their
main branch, so it is in every pull request branch. Instead the check job
prints a notice, "this PR adds/changes a deployment for `<owner>/<repo>`", so
maintainers decide in review.

### Deferred

- **An instance name** (a suffix for roles and state keys) for two copies
  sharing one account. Unlikely, since different people do not share accounts;
  revisit if needed.
- **Fork pull requests against upstream:** plans stay skipped (no credentials).
  A maintainer who wants a plan reviews the change, then pushes the branch into
  the repository. The README documents this.
- **`pull_request_target`:** rejected. It would run fork code with the plan
  role's account-wide read access.
- **Option D** (values referencing GitHub variables).

## Still open

Found while reading the code; for the plan to confirm with the user, not
decided here.

- **`state.profile`.** Migration moves `state` out of `config.yaml`, but the
  schema has only `aws.state_prefix`. The profile could sit beside it as
  `aws.state_profile` (the bucket is per account, so arguably data), stay in
  `config.yaml` as a definition, or go until a second profile exists (`standard`
  is the only choice).
- **Two account names, one number.** Bootstrap directories are keyed by account
  name, but the account stack (the state bucket and the OIDC provider) is per
  account number and region. Running both directories' `bootstrap.sh` deploys
  the same account stack twice: harmless (idempotent, and the second run finds
  the provider the first stack made), but confusing. And name clash checks keyed
  by account name cannot see that two names share IAM's account-wide namespace.
- **Global names.** The default naming policy appends the account number to
  globally unique names (S3 buckets). They could take it from the Terraform
  variable the deployment's JSON fills, or from `aws_caller_identity` (one source
  of truth, but a name then exists only at plan time). The backlog's account
  regional namespace for S3 makes AWS require the suffix anyway. The names
  table and README would show a placeholder.
- **Checks that need data.** A global name's length can be checked with a
  12-digit placeholder, but the state prefix's room, the role ARNs' partition
  and region-scoped namespaces (stacks) depend on regions. They could move to
  per-deployment-file checks in `rdk apply`, which would also catch a clash
  between two account names that share a number.
- **The per-account bootstrap README without numbers:** account names, commands
  with placeholders, and a pointer to each deployment's JSON? A table of every
  deployment's values would put data back into a data-free file.
- **Stack parameter files.** The roles parameters hold the repository's
  identity and the state bucket's name; the account parameters hold the prefix.
  They could move into the JSON, with `bootstrap.sh` writing temporary files
  (the CLI reads a parameters file only as the sole `--parameter-overrides`
  value), and the bootstrap check comparing with the JSON. The roles template
  could build the bucket name from its own pseudo-parameters, as the account
  template does, at the cost of a roles template change that every roles stack
  must be redeployed for.
- **Hosts other than github.com.** A GitHub Enterprise Server's OIDC issuer is
  not `token.actions.githubusercontent.com`, which the account stack's provider
  is for; `gitremote` recognises only github.com; `gh` needs the host. Until
  that is built, should a file under another host be refused as not supported?
- **Reading `origin` in a script.** `bootstrap.sh` and `github.sh` default to
  `origin`, so they must parse the remote's forms (scp-like, `ssh://`,
  `https://`, with credentials that must never be printed) the way `gitremote`
  does, or require `gh`.
- **Capitalisation.** The path must be in GitHub's capitalisation, and a
  case-insensitive file system cannot hold two paths that differ only by case:
  `rdk apply` should refuse such pairs. `origin` may differ in case from GitHub;
  a local match that ignores case, with a warning, would keep what
  `repository-differs-from-origin` does today.
- **What `rdk apply` says about `origin`:** warn when `origin` has no deployment
  file, or say nothing, since apply does not choose?
- **Deploying by hand.** The README's commands need the bucket, region and
  account from the JSON.
- **Hooks' environment.** `RDK_ACCOUNT` stays the number, from the JSON; add
  `RDK_ACCOUNT_NAME`?
