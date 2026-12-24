# Deployment data: separating per-deployment values from shared definitions

**Status:** Implemented (branch `deployment-data`) and verified against a real
GitHub repository and the sandbox account on 2026-12-24 (results in the plan's
"Final verification"). All
decisions agreed 2026-12-24, including the deployment file's path and schema,
migration, selection, the per-deployment JSON (which revises "Generated output",
below) and the points that were open (see "Settled points"). Plan:
`docs/superpowers/plans/2026-12-24-deployment-data.md`. Recorded as DD-19; builds
on DD-11 step 4 (`2026-12-22-deployment-design.md`, whose Configuration section
points here).

Changes made while implementing, each settled with the user: an account number
belongs to one deployment (`deployment-account-shared`); and the `github` block
is required only once the file lists an account or an environment
(`deployment-ids-missing`), so `rdk init` can seed a file without `gh`.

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
- everything that chooses a file can know the host: CI has `GITHUB_SERVER_URL`,
  and `gh` reports the repository;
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
  are well-formed (digits, in quotes), and requires both once the file lists an
  account or an environment (`deployment-ids-missing`; a file with neither,
  such as one `rdk init` seeded without `gh`, may leave the `github` block out,
  as the old rule asked for ids only once an environment existed). Where it can,
  rdk also checks that they match: `rdk init` looks them up with `gh`, the
  pipeline compares them with `GITHUB_REPOSITORY_ID` and
  `GITHUB_REPOSITORY_OWNER_ID`, and `github.sh` asks `gh`.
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
- `bootstrap.sh`, by the deployment files that mention its account name: it
  uses the only one, and when more than one does it requires an argument naming
  one (`bootstrap.sh github.com/acme/app`), failing with a clear error that
  lists them;
- `github.sh`, by `gh repo view --json nameWithOwner` (it needs `gh` anyway), on
  host github.com; it fails if no deployment file matches.

**Scripts do not parse `origin`** (2026-12-24). Parsing the remote's forms
(scp-like, `ssh://`, `https://`, with credentials that must never be printed) in
bash would duplicate `gitremote` and invite mistakes. `rdk init` and `rdk apply`
still read `origin`, in Go.

### No deployment file for the running repository

**Fail**, not skip, with a clear message naming the path expected. A forked
repository has Actions workflows disabled until its owner enables them, so a
fork nobody has set up is not noisy by default.

### What the ids prove, and who reviews the files

The ids are public: anyone can look them up. Comparing them with GitHub's (the
pipeline and `github.sh`; `bootstrap.sh` never asks GitHub, it checks only that
they are well formed and equal the stack parameters) stops a copy of another repository's file being
used, and the reuse of a name after a rename or transfer. It does **not** prove
who wrote a file: whoever can change `rdk/deployments/` in a repository can write
that repository's ids and account numbers of their choosing. So both
`rdk/deployments/` and `rdk-managed/deployments/` need review: the generated
README suggests a `CODEOWNERS` entry for each (with branch protection requiring
code owners' review). The roles in those accounts still trust only the
repository their stacks were deployed for.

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

### An account number belongs to one deployment (2026-12-24)

**Decided.** The same AWS account number in two different deployment files is
an error, `deployment-account-shared`, reported on the later file (by path) and
naming the first. Within one file, several account names may still share a
number (dev and stage in one account).

Why: with the instance name deferred, two deployments in one account collide on
role names (`<project>-<env>-rdk-plan` and `-apply`) and on state keys
(`<project>/<env>/terraform.tfstate`). The check also catches someone copying
upstream's file and leaving the numbers unchanged. It does not catch a file at
your own path that points somewhere else; review and CODEOWNERS cover that. It
runs over all loaded deployment files, since it is the only check that needs
more than one.

### Deferred

- **An instance name** (a suffix for roles and state keys) for two copies
  sharing one account. Unlikely, since different people do not share accounts;
  revisit if needed. Until it exists, `deployment-account-shared` (see
  "An account number belongs to one deployment") refuses the case; the
  instance name is what would lift that check.
- **Fork pull requests against upstream:** plans stay skipped (no credentials).
  A maintainer who wants a plan reviews the change, then pushes the branch into
  the repository. The README documents this.
- **`pull_request_target`:** rejected. It would run fork code with the plan
  role's account-wide read access.
- **Option D** (values referencing GitHub variables).

## Settled points (2026-12-24)

These were open while the plan was written. The user agreed each proposal, with
one change: the scripts do not parse `origin` (see Selection).

- **`state.profile`** moves to `aws.state_profile` in the deployment file:
  optional, default `standard`, which is the only choice for now.
- **Global names** take the account from a Terraform variable filled from the
  deployment's JSON. Names hold the placeholder `{account}`, which the root
  replaces; the names table and README show the placeholder. The length check
  uses 12 digits. (DD-20 adds `{region}`, for account-local bucket names.)
- **Checks that need data** (the state prefix's room, the role ARNs' partition,
  clashes keyed by real account numbers and regions) run per deployment file in
  `rdk apply`.
- **Two account names, one number** is allowed. Per-deployment name checks use
  the numbers, so a clash between two names that share a number is caught.
  `bootstrap.sh` notes when another account name in the deployment shares its
  number (the account stack is per number and region, so running both
  directories' scripts deploys it twice, harmlessly).
- **Stack parameter files** move into the deployment's JSON. `bootstrap.sh`
  writes them to a temporary directory, and the bootstrap check compares the
  deployed parameters with the JSON. `roles.yaml` and `account.yaml` are
  unchanged.
- **The per-account bootstrap README** shows account names, commands with
  placeholders and a pointer to `rdk-managed/deployments/`; it holds no numbers.
- **Hosts other than github.com** are refused by `rdk apply` with
  `deployment-host-unsupported` until supported (a GitHub Enterprise Server's
  OIDC issuer differs from the account stack's provider, `gitremote` recognises
  only github.com and `gh` needs the host).
- **Capitalisation:** the path is in the platform's exact capitalisation.
  `rdk apply` refuses paths that differ only by case (a case-insensitive file
  system cannot hold both). An `origin` that matches a file only by case warns.
- **`origin` in `rdk apply`:** warning `deployment-missing-for-origin` when
  `origin` is a recognised repository with no deployment file.
- **Deploying by hand:** the README's commands take the bucket, region and
  account from the deployment's JSON, with `jq`.
- **Hooks' environment:** `RDK_ACCOUNT_NAME` is added; `RDK_ACCOUNT` stays the
  number, from the JSON.
