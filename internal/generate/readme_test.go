package generate

import (
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

func buildReadme(t *testing.T, withConnections bool) string {
	t.Helper()
	defs := connectedDefs()
	if !withConnections {
		defs = defs[:3] // config and the two buckets: no consumer
	}
	set, err := Build(defs, nil, resolved(t, defs), naming.Table{}, Context{ModulePath: "example.com/m"})
	if err != nil {
		t.Fatal(err)
	}
	return read(t, materialize(t, set), "rdk-managed/README.md")
}

// noEnvironments is the Environments section of a repo that has none.
const noEnvironmentsText = `
## Environments

No environment is defined. Add one as ` + "`rdk/<name>.yaml`" + `, for example:

` + "```yaml" + `
kind: environment
name: dev
description: Development
type: dev
account: workloads-dev
` + "```" + `

Then say which AWS account ` + "`workloads-dev`" + ` is, and the environment's region, in a deployment file,
` + "`rdk/deployments/<host>/<owner>/<repo>.yaml`" + `:

` + "```yaml" + `
github:
  repository_id: "1508062318"
  owner_id: "41766555"
aws:
  accounts:
    workloads-dev: "123456789012"
environments:
  dev: {region: ap-southeast-2}
` + "```" + `
`

// withoutDeployments takes the Deployments section out of a README, which
// every README has, so the tests of the other sections stay about them.
// TestReadmeDeploymentsSection is about that section.
func withoutDeployments(t *testing.T, got string) string {
	t.Helper()
	if strings.Count(got, deploymentsSection()) != 1 {
		t.Fatalf("the README does not hold the Deployments section exactly once:\n%s", got)
	}
	return strings.Replace(got, deploymentsSection(), "", 1)
}

func TestReadmeDeploymentsSection(t *testing.T) {
	got := deploymentsSection()
	for _, want := range []string{
		"## Deployments", "rdk/deployments/<host>/<owner>/<repo>.yaml", "rdk-managed/deployments/<host>/<owner>/<repo>.json",
		"### Running your own copy", "rdk init", "deployment-account-shared", "bootstrap.sh", "github.sh",
		"### What the ids prove", "stops a copy of another repository's file", "does not\nprove who wrote a file",
		"### Protecting the deployment files", "CODEOWNERS", "/rdk/deployments/ @<owner>/<reviewers>", "/rdk-managed/deployments/ @<owner>/<reviewers>",
		"### Account numbers are visible", "not\nsecret, sensitive or confidential",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the Deployments section lacks %q:\n%s", want, got)
		}
	}
	for _, not := range []string{"123456789012", "1508062318"} {
		if strings.Contains(got, not) {
			t.Errorf("the Deployments section holds the data-like value %q", not)
		}
	}
}

func TestReadmeWithoutConnectionsOrEnvironments(t *testing.T) {
	if got, want := withoutDeployments(t, buildReadme(t, false)), readme+noEnvironmentsText; got != want {
		t.Errorf("README:\n got: %q\nwant: %q", got, want)
	}
}

func TestReadmeListsConnectionsFromTheGraph(t *testing.T) {
	got := buildReadme(t, true)
	if !strings.HasPrefix(got, readme) {
		t.Fatalf("README does not start with the static text:\n%s", got)
	}
	want := `
## Connections

### archive (s3-bucket)

Connected from:

- thumbnailer (lambda)
  - Settings: ` + "`profile: read-write`" + `

### photos (s3-bucket)

Connected from:

- thumbnailer (lambda)
  - Settings: ` + "`profile: read-only`" + `

### thumbnailer (lambda)

Connects to:

- archive (s3-bucket)
  - Settings: ` + "`profile: read-write`" + `
  - Receives: ` + "`ARCHIVE_BUCKET_ARN`, `ARCHIVE_BUCKET_NAME`" + `
- photos (s3-bucket)
  - Settings: ` + "`profile: read-only`" + `
  - Receives: ` + "`PHOTOS_BUCKET_ARN`, `PHOTOS_BUCKET_NAME`" + `
- ` + "`$logs`" + `: the default policy
- ` + "`$traces`" + `: the default policy
`
	if rest := strings.TrimPrefix(withoutDeployments(t, got), readme+noEnvironmentsText); rest != want {
		t.Errorf("connections section:\n got: %q\nwant: %q", rest, want)
	}
}

func readmeFor(t *testing.T, defs []parse.Definition, table naming.Table) string {
	t.Helper()
	set, err := Build(defs, nil, resolved(t, defs), table, Context{ModulePath: "example.com/m"})
	if err != nil {
		t.Fatal(err)
	}
	return read(t, materialize(t, set), "rdk-managed/README.md")
}

func TestReadmeListsEnvironmentsSortedByName(t *testing.T) {
	stage := envDef("stage", "stage")
	stage.Attrs["description"] = "Pre-production"
	got := readmeFor(t, namedDefs(stage, envDef("dev", "dev")), tableFor("dev", "stage"))
	want := `
## Environments

Each deployment of these definitions says which AWS account every account name is,
and each environment's region and reviewers, in its own file under
` + "`rdk/deployments/`" + `; they are not listed here.

### dev

- Type: dev
- Account name: ` + "`workloads-dev`" + `
- Description: dev

### stage

- Type: stage
- Account name: ` + "`workloads-dev`" + `
- Description: Pre-production

## Physical names

` + "`{account}`" + ` stands for the deployment's account number, and ` + "`{region}`" + ` for its region. Terraform fills them in when it runs, so these names hold neither.

A bucket name ending ` + "`-{account}-{region}-an`" + ` is reserved by S3 for that account and region: no other account can ever take it. It is the default; ` + "`account_local: false`" + ` in the bucket's definition gives a name in S3's global namespace instead, and changing that on a deployed bucket replaces the bucket.

The project's name is in all of them, and AWS cannot rename anything. So ` + "`rdk apply`" + ` refuses
to change it, or an environment's account, region or state prefix, after the first apply. If
nothing is deployed yet, run ` + "`rdk apply --allow-renames`" + `.

### photos

- dev
  - bucket: ` + "`demo-dev-photos-{account}-{region}-an`" + `
- stage
  - bucket: ` + "`demo-stage-photos-{account}-{region}-an`" + `

### rdk

- dev
  - plan role: ` + "`demo-dev-rdk-plan`" + `
  - apply role: ` + "`demo-dev-rdk-apply`" + `
  - permissions boundary: ` + "`limits-dev`" + `
  - read policy: ` + "`reads-dev`" + `
  - deploy policy: ` + "`deploys-dev`" + `
  - web policy: ` + "`sites-dev`" + `
  - events policy: ` + "`events-dev`" + `
  - settings policy: ` + "`settings-dev`" + `
  - services policy: ` + "`services-dev`" + `
  - bootstrap stack: ` + "`demo-dev-rdk-bootstrap`" + `
  - path of the roles it deploys: ` + "`/teams/dev/`" + `
  - path of its SSM parameters: ` + "`/values/dev/`" + `
  - path of all addresses: ` + "`/shared/dev/`" + `
  - path of its addresses: ` + "`/shared/dev/of-demo/`" + `
- stage
  - plan role: ` + "`demo-stage-rdk-plan`" + `
  - apply role: ` + "`demo-stage-rdk-apply`" + `
  - permissions boundary: ` + "`limits-stage`" + `
  - read policy: ` + "`reads-stage`" + `
  - deploy policy: ` + "`deploys-stage`" + `
  - web policy: ` + "`sites-stage`" + `
  - events policy: ` + "`events-stage`" + `
  - settings policy: ` + "`settings-stage`" + `
  - services policy: ` + "`services-stage`" + `
  - bootstrap stack: ` + "`demo-stage-rdk-bootstrap`" + `
  - path of the roles it deploys: ` + "`/teams/stage/`" + `
  - path of its SSM parameters: ` + "`/values/stage/`" + `
  - path of all addresses: ` + "`/shared/stage/`" + `
  - path of its addresses: ` + "`/shared/stage/of-demo/`" + `

### thumbnailer

- dev
  - function: ` + "`demo-dev-thumbnailer`" + `
  - execution role: ` + "`demo-dev-thumbnailer`" + `
  - log group: ` + "`/demo/dev/thumbnailer`" + `
  - alarm for errors: ` + "`demo-dev-thumbnailer-errors`" + `
- stage
  - function: ` + "`demo-stage-thumbnailer`" + `
  - execution role: ` + "`demo-stage-thumbnailer`" + `
  - log group: ` + "`/demo/stage/thumbnailer`" + `
  - alarm for errors: ` + "`demo-stage-thumbnailer-errors`" + `
` + alarmsText + `Whether alarms send messages: true in every environment (rdk's default).

When each goes off:

- ` + "`thumbnailer`: `alarm.errors`" + ` is 1 in every environment (rdk's default)

## Bootstrap

Each account needs the shared Terraform state bucket and the deployment roles
before anything can deploy to it. They are CloudFormation stacks, generated
here and deployed by someone with administrator access to the account, once,
from a reviewed branch. The pipeline never creates or updates them: it only
reads them, and says when they are out of date. Deploy them before the first pull
request, as its plan needs them already. Each account name's README gives
the templates, the order, and four ways to deploy them: its
` + "`bootstrap.sh`" + `, the CloudFormation console, the AWS CLI, or your own stacks and
pipelines:

- ` + "`rdk-managed/bootstrap/workloads-dev/README.md`" + `

The directories are named by account name and hold no deployment data. What the
stacks are deployed with (the account's number, its regions, the repository and
every stack parameter) is in the deployment's JSON,
` + "`rdk-managed/deployments/<host>/<owner>/<repo>.json`" + `, which ` + "`bootstrap.sh`" + `
uses: the only deployment that has the account name, or the one named as its
argument when several do. It refuses a deployment file whose ids or names do
not check out, credentials for another account, a roles stack deployed for
another repository, and an account number that another deployment also
uses; it says when another account name in the deployment has the same
number, and writes the stacks' parameters to a private temporary directory
that it removes when it exits.

The roles trust GitHub's immutable OIDC subject claims only, which name the
repository and its owner by numeric id (` + "`github.repository_id`" + ` and
` + "`github.owner_id`" + ` in the deployment file,
` + "`rdk/deployments/<host>/<owner>/<repo>.yaml`" + `). GitHub gives them to repositories
created after 15 July 2026; an older repository must opt in, in its own or its
organisation's OIDC settings, or nothing can assume the roles. After a rename
or transfer, rename the deployment file, update the ids, and deploy the stacks
again.

Everything rdk deploys carries the tags ` + "`rdk:project`" + ` and ` + "`rdk:environment`" + `.
The apply role can create only what carries them, and change or delete only what
already does. Every role it creates is in one IAM path and carries a permissions
boundary, both chosen by the naming policy (see Physical names), so it cannot
create a role that may do more than this environment needs. That is not a
complete wall around this repository: each account's README says what the limits
do not cover, such as both roles reading every bucket in the account, including
other projects' state.

## Pipeline

` + "`.github/workflows/rdk.yml`" + ` plans every environment on a pull request to
` + "`main`" + `, and applies them when it merges: development and stage first, then
production, after its required reviewers approve. It is the same file in every
repository, and rdk owns it (editing it makes ` + "`rdk apply`" + ` fail). What it runs is
in ` + "`rdk-managed/pipeline/`" + `: ` + "`environments.json`" + ` lists the environments, and
the composite actions and scripts do the work, so adding an environment
changes only ` + "`rdk-managed/`" + `.

Every plan and apply job begins with a read-only bootstrap check, with the job's
own credentials: it fails when the account's state bucket or the
environment's roles stack is missing, broken, or for another repository. An
apply also fails, before Terraform runs, when the roles are older than this
repository needs; a plan warns that it will. Anything else out of
date (an older state profile, or a roles stack deployed from another template or
other parameters than this repository holds) only warns, as an annotation on the
run. The exceptions are the IAM path and the permissions boundary of the roles
that Terraform creates: when the stack has others than this repository, an apply
fails too. The pipeline never upgrades the stacks; someone with administrator
access updates them, by any of the ways in the account's README, before the change that needs
them is merged.

A pull request's run uses the actions on the pull request's own branch, so a
pull request can change what its own plan job runs. The plan role is
read-only and trusts only pull requests, which bounds that; it is no different
from any repository's workflows.

Plans are advisory: they run with ` + "`-lock=false`" + `, so a plan never waits for, or
blocks, an apply, and an apply waits up to ten minutes for the lock.

Pull requests from forks, and runs that Dependabot starts, get no AWS credentials, so
their plans are skipped with a notice. A run of Dependabot's then fails, whatever it
changes: new versions in ` + "`go.mod`" + ` alone deploy the Lambdas again, and nobody has seen a
plan. Push a commit to its branch, which can be empty, and the run is yours: the error of the
` + "`check`" + ` job has the commands. Read the plan, then merge.

A production environment's reviewers are set in GitHub, not in the workflow, so
the apply fails before taking any credentials if GitHub's environment lacks the
required reviewers its deployment file lists. A repository with one owner lists
that owner, who may approve their own deployment (rdk leaves GitHub's
"prevent self-review" off). On private repositories GitHub offers required
reviewers only on its Enterprise plan: otherwise make the repository public,
or remove ` + "`reviewers`" + ` from the production environment in your deployment
file.

GitHub's Free plan has no environment protection for a private repository, so
nothing there keeps the apply role to ` + "`main`" + `: do not deploy from one.

### Approving production

Read the plan for production in the pipeline's comment on the pull request, before
you merge. After the merge, and the development and stage environments, the run on
` + "`main`" + ` waits. A reviewer opens it in the repository's **Actions** tab, and chooses
**Review deployments**, the environment, and **Approve and deploy**. GitHub knows only
the account: any person or program that acts with a reviewer's account, an AI agent
included, can approve.

### If a deployment fails

The run says what went wrong, and in which definition. What was already made stays, and
production is not started if an earlier environment failed. Correct it in a new pull
request, and merge that: the deployment carries on from there.

## New code of functions

Terraform gives each function that changed a new version, and points the name ` + "`canary`" + ` at it. Callers use the name
` + "`live`" + `, which stays at the old version. After Terraform the pipeline moves their calls to the new one (` + "`canary.sh`" + `), as the
environment's rollout says:

| Environment | Rollout | Share of the calls in each step | Waits |
| --- | --- | --- | --- |
| ` + "`dev`" + ` | ` + "`quick`" + ` | 0%, and then all | 0 seconds |
| ` + "`stage`" + ` | ` + "`careful`" + ` | 0%, 10%, 50%, and then all | 10 minutes and 40 seconds |

Where it goes step by step, the pipeline looks at this environment's alarms after each wait. Before each wait it runs the scheduled tests
that call an API of this project, on the new versions. If they fail twice, if an alarm goes off, if the steps take more than 45 minutes or if the job is cancelled, every call goes back to the old version and the deployment fails. So ` + "`main`" + `
is then not what runs. The next deployment tries again.

- **Only the functions' code and settings move like this.** Everything else in a deployment reaches everyone at once. The plan on a
  pull request says which functions have new code.
- **A function's first version gets every call,** as there is no other.
- **If the job dies,** the calls stay split. The next deployment puts them back on the old version before it does anything else.
- **Each HTTP API has a second address,** which ends in ` + "`/canary`" + `. It has the same calls, checks and limits, and always leads to the newest version.

**If a fix has to get out although it still fails some tests,** start the pipeline by hand: on GitHub under **Actions**, **rdk**, **Run workflow**,
on ` + "`main`" + `, with the bypass ticked and a reason. In that run new code gets every call at once in every environment, whatever the alarms say, and tests that
fail after a deployment don't keep production from being deployed. The code checks, the check of what a plan deletes, and the approval of
production still hold. Without the tick it is a normal deployment of ` + "`main`" + ` again.

A ` + "`policy/rollout`" + ` in ` + "`rdk/`" + ` changes this. ` + "`rdk explain <function>`" + ` says where each rollout comes from.

## Code checks

The pipeline checks the code on every pull request, and again on ` + "`main`" + `, where
nothing is deployed until all of them pass. Which ones run depends on the kinds of
your definitions: ` + "`rdk apply`" + ` writes the list, ` + "`rdk-managed/pipeline/checks.json`" + `.
Those of Go also run whenever git tracks a ` + "`go.mod`" + ` outside ` + "`rdk-managed/`" + `, and
` + "`terraform`" + ` whenever there is a ` + "`terraform/`" + ` directory. The list is:

- ` + "`go-lint`" + `: golangci-lint finds no usual mistakes in the Go code, security among them, and gofmt nothing to change. It needs Go. Your settings: ` + "`.golangci.yml`" + `. To accept a finding: ` + "`//nolint:<linter> // <reason>`" + ` at the end of the line.
- ` + "`go-test`" + `: every Go module that git tracks, outside ` + "`testdata`" + ` and ` + "`vendor`" + `, builds, and its tests pass with the race detector. ` + "`go mod tidy`" + ` has nothing to change, and the downloaded modules are those in ` + "`go.sum`" + `. It needs Go and a C compiler.
- ` + "`go-vuln`" + `: the Go code reaches no known vulnerability, in a dependency or in Go itself, says govulncheck. It needs Go. To accept one for now: a line in ` + "`.govulncheck-accept`" + `, below.
- ` + "`hook-check`" + `: your own, ` + "`hooks/check`" + `. Until you write one it does nothing.
- ` + "`markdown`" + `: rumdl finds no mistakes in the Markdown files, or in the links in them to files and headings here. Your settings: ` + "`.rumdl.toml`" + `. To accept a finding: ` + "`<!-- rumdl-disable-next-line MD000 -->`" + ` on the line before, and the reason in a comment above that.
- ` + "`secrets`" + `: betterleaks finds no passwords, tokens or private keys in any commit that led to this one. What was removed later counts, as the history still has it. On your computer it also looks in what is not committed. Your settings: ` + "`.betterleaks.toml`" + `. To accept a finding: its fingerprint on a line in ` + "`.betterleaksignore`" + `, and the reason on the line before, after a ` + "`#`" + `.
- ` + "`shell`" + `: shellcheck finds no mistakes in the shell scripts, and shfmt nothing to format. Your settings: ` + "`.shellcheckrc`" + ` and ` + "`.editorconfig`" + `. To accept a finding: ` + "`# shellcheck disable=SC0000 # <reason>`" + ` on the line before.
- ` + "`workflows`" + `: actionlint finds no mistakes in the workflows in ` + "`.github`" + `, and zizmor no danger. Your settings: ` + "`.github/actionlint.yaml`" + ` and ` + "`.github/zizmor.yml`" + `. To accept what zizmor finds: ` + "`# zizmor: ignore[<rule>] <reason>`" + ` at the end of the line.

To run them all on your computer (Linux or macOS), at the same time, use
` + "`rdk-managed/pipeline/code-checks.sh`" + `. It needs ` + "`git`" + ` and ` + "`jq`" + `. It prints what failed,
and a line for each. With a name, such as
` + "`rdk-managed/pipeline/code-checks.sh hook-check`" + `, it runs only that one. A check that
cannot run, as when a tool is missing, fails.

The checks look at the files that git tracks, and not in ` + "`rdk-managed/`" + `, except that
` + "`secrets`" + ` looks everywhere, and the Go code there is built, tested and searched for
vulnerabilities with yours. They change no files. A file with your own settings, in the
place named above, is used instead of rdk's, which are in
` + "`rdk-managed/pipeline/config/`" + `, and each check says whose it uses.

The first time, they download the tools that ` + "`rdk-managed/pipeline/tools.txt`" + ` lists, from
GitHub and HashiCorp, with ` + "`curl`" + `, ` + "`tar`" + `, ` + "`xz`" + ` and ` + "`unzip`" + `. A download is used only if it
has the hash that is there. On your computer they are kept in ` + "`~/.cache/rdk/tools`" + `, which
you can delete at any time. A tool of yours, of another version, is not used, so that the
results are the same everywhere.

### Vulnerabilities

` + "`go-vuln`" + ` can fail with no change to the code, as vulnerabilities become known every day.
Raise the version of the dependency, or of Go in ` + "`go.mod`" + `, as it says. If that is not
possible yet, accept it with a line in ` + "`.govulncheck-accept`" + `, a file of yours in the root:
its id, the last day that you accept it, and the reason.

` + "```" + `text
GO-2026-1234 2026-12-31 there is no release with the fix yet
` + "```" + `

After that day the check fails again. A line without a date or a reason is an error.

### The weekly run

` + "`.github/workflows/rdk-security.yml`" + ` runs every week, early on Tuesday in New Zealand, and
when you start it in the **Actions** tab. rdk owns the file, like ` + "`rdk.yml`" + `. It has four
jobs:

- ` + "`go-vuln`" + ` is the check of that name. Vulnerabilities become known with no change to the
  code. With no Go code it passes.
- ` + "`ts-vuln`" + ` is the check of that name, for the npm packages of TypeScript apps. With none it
  passes.
- ` + "`vulnerable-actions`" + ` fails if an action that a workflow uses has a known vulnerability,
  which Dependabot's alerts do not see when a hash is pinned. If the action is in a workflow
  of yours, raise it. If it is in one of rdk's files, upgrade rdk. It cannot tell for a hash
  that no version of the action has, and does not look in a job with ` + "`if: false`" + `.
- ` + "`rdk-release`" + ` keeps an issue open while there is a newer release of rdk, with the commands
  to upgrade, and closes it when you have upgraded. If you close it yourself, the next run
  opens another. If issues are switched off, or GitHub does not answer, it says so and
  passes. With a version of rdk that is not a release, it compares nothing.

Two things about it are GitHub's:

- **Only one person is told of a failure**: whoever last changed the schedule in the file,
  which is often who committed what ` + "`rdk apply`" + ` wrote. Others have to look in the
  **Actions** tab. Dependabot's alerts, below, and the issue reach more people.
- **In a public repository it stops** after 60 days without activity. The **Actions** tab
  says so, and has a button to switch it on again.

## GitHub environments

` + "`rdk-managed/bootstrap/github.sh`" + ` sets up the repository's GitHub
environments: one for each environment here, each with a branch policy for
` + "`main`" + `, and for a production environment its required reviewers, users and
` + "`org/team`" + `s, resolved to GitHub's ids. It sets
"prevent self-review" off, so a repository with a single owner can list that
owner as its reviewer. It only ever sets reviewers: an environment with none in
its deployment file is sent none, because on a plan without required
reviewers GitHub refuses any request that mentions them, so a reviewer removed
from a deployment file must be removed in GitHub by hand. It never deletes an
environment or a branch policy: any other policies it finds are listed as a
note when it runs and left
alone, and they also allow deployments, so "only from ` + "`main`" + `" holds only
while there are none.
It does not set a wait timer, and one set by hand is kept
(it changes nothing else). It is safe to run again, and does all this without a question,
with or without ` + "`--yes`" + `.

An administrator of the repository runs it, with the GitHub CLI (` + "`gh`" + `)
signed in as themselves, from a clone of the repository: before the first pull request
is merged to ` + "`main`" + `, and again after adding an environment or changing reviewers.
It uses the deployment file of the repository ` + "`gh`" + ` says it is in (the
reviewers come from its JSON), refuses a repository that has none or whose ids GitHub
contradicts, and names any reviewer GitHub does not know.

Without it, GitHub creates an unprotected environment the first time a job
names one, and the pipeline's production check refuses to apply when the
deployment file lists reviewers and GitHub's environment has none. The plan of a pull
request says so before the merge, and also if GitHub's reviewers are other people than
the deployment file lists. A ` + "`policy/pull-request`" + ` can have it fail for that.

On a private repository GitHub offers required reviewers only on its
Enterprise plan (Free, Pro and Team: public repositories only). The script
says what it probably is, if GitHub refuses: make the repository
public, upgrade, or remove ` + "`reviewers`" + ` from the production environment in
your deployment file and accept rdk's warning that production then needs no
one's approval.

### Protecting ` + "`main`" + `

Then ` + "`github.sh`" + ` runs ` + "`protect.sh`" + `, which protects ` + "`main`" + ` with a ruleset called
` + "`rdk: main`" + `: it changes only by a pull request, the check ` + "`rdk-checks`" + ` has to
pass, and nobody can force-push or delete it, administrators included. No approval
is asked for, as GitHub lets nobody approve their own pull request. It shows what it
will change, and asks. With ` + "`github.sh --yes`" + `, or ` + "`--allow-protection`" + ` for this alone, it
shows that and does not ask. To run it again is safe. It keeps how many approvals the ruleset
asks for, its other settings for pull requests, and who can bypass it. Put rules of
your own in a ruleset of your own: it leaves those alone.

` + "`rdk-checks`" + ` is the last job of a pull request's run. It passes when the setup, check
and build jobs and the code checks passed, and the plans of all environments did, so
adding or removing an environment changes no rule. A pull request from a fork
has no plan, and can be merged without one. One of Dependabot's cannot (see Pipeline).

GitHub shows "Waiting for status to be reported" on a pull request whose run
never started, and it cannot be merged. If:

- **its branch is older than the pipeline, or than ` + "`rdk-checks`" + `**, update it from
  ` + "`main`" + `;
- **it has a merge conflict**, resolve that;
- **its last commit says ` + "`[skip ci]`" + `**, push another commit;
- **it was first opened to another branch than ` + "`main`" + `**, close and open it again;
- **its run waits for approval**, as for some pull requests from forks, and for those that
  a workflow made with ` + "`GITHUB_TOKEN`" + `, read the change, and choose **Approve workflows
  to run** on the pull request;
- **the workflow is switched off**, in the repository's **Actions** tab or its settings,
  switch it on.

Any environment whose plan fails stops every merge, so bootstrap them all first.
Before you remove the last environment, or stop using rdk, switch the rules off: the
workflow goes, and the check never reports again.

To get out if the rules are wrong, an administrator opens the repository's
**Settings**, **Rules**, **Rulesets**, ` + "`rdk: main`" + `, and sets **Enforcement status**
to **Disabled**. The next run of ` + "`github.sh`" + ` offers to switch it on again. Do not
turn on a merge queue: the pipeline does not run for one.

GitHub has no rulesets for a private repository on its Free plan: the script says so,
and ` + "`main`" + ` is then not protected. It also asks GitHub whether the rules are in force,
and says if they are not.

### Security features

Last, ` + "`github.sh`" + ` runs ` + "`security.sh`" + `, which switches on GitHub's own security features:

- **Dependabot alerts and security updates**: GitHub tells you when a dependency has a
  known vulnerability, and opens a pull request that corrects it;
- **secret scanning and push protection**: it looks for keys and tokens in the
  repository, and refuses a push that has one;
- **CodeQL**: it scans the code each week, and on each pull request. If you have a CodeQL
  workflow of your own, that is left alone;
- **private vulnerability reporting**: people can tell you of a vulnerability in private.

It shows what it will change, and asks. With ` + "`github.sh --yes`" + `, or ` + "`--allow-security`" + ` for this
alone, it shows that and does not ask. It never switches one off. A private repository has only the
first, unless you pay GitHub for more: the script names those that are not available, and
does not count them as a failure. In a new repository CodeQL may start only when there is
code on ` + "`main`" + `. Run it again if you make the repository public.

` + "`rdk apply`" + ` also creates ` + "`.github/dependabot.yml`" + `, once, if a definition brings Go code, and
then it is yours. With it, Dependabot raises the versions in your ` + "`go.mod`" + ` each month, in one
pull request. It opens one at once for a known vulnerability, whatever the file says.

The versions in rdk's files change only when you upgrade rdk: those of the actions,
Terraform, the AWS provider and the tools. There is no setting for them. If Dependabot opens
a pull request that changes ` + "`rdk-managed/`" + `, or one of rdk's files in ` + "`.github/workflows/`" + `
(` + "`rdk.yml`" + ` and ` + "`rdk-security.yml`" + `), close it. ` + "`rdk-security.yml`" + ` opens an issue when there is
a new release of rdk (see "The weekly run").

If the plan does not allow one thing, ` + "`github.sh`" + ` does the others. It ends with a
summary, and its exit code is 0 only if every environment is set up, ` + "`main`" + ` is
protected, and every security feature that the repository can have is on.

## Hooks

The pipeline calls six scripts in ` + "`hooks/`" + ` when they exist. ` + "`rdk apply`" + `
creates each one, doing nothing, the first time and then leaves it alone, its
mode included: they are yours to edit. A file that already exists at
` + "`hooks/<name>`" + ` (from another tool, say) is used as that hook; rdk seeds only
the missing ones. Like any seeded file, one that is missing is created again
by the next ` + "`rdk apply`" + `, so to turn a hook off, make it just ` + "`exit 0`" + `, or
empty (an empty hook is skipped), rather than delete it. A hook that is not
executable fails the job: ` + "`chmod +x`" + ` it and commit it, with
` + "`git update-index --chmod=+x hooks/<name>`" + `. Each runs from the repository
root, and a non-zero exit fails the job.

- ` + "`hooks/check`" + `: a check of your own, beside the standard ones (see Code checks).
- ` + "`hooks/pre-build`" + `: in the build job, before the Lambdas are built.
- ` + "`hooks/post-build`" + `: in the build job, after they are built.
- ` + "`hooks/pre-plan`" + `: in each environment's plan job, before terraform plans.
- ` + "`hooks/pre-apply`" + `: in each environment's apply job, before terraform applies.
- ` + "`hooks/post-apply`" + `: in each environment's apply job, after a successful apply. For tests
  of what was deployed, use the kind ` + "`deploy-tests`" + `: this hook has the deploy role, which
  cannot call your APIs or functions.

The check and build hooks run once for all environments, so they have no environment
variables and no AWS credentials. The plan and apply hooks see
` + "`RDK_ENVIRONMENT`" + ` (the name), ` + "`RDK_ENVIRONMENT_TYPE`" + `, ` + "`RDK_ACCOUNT`" + ` (the
number), ` + "`RDK_ACCOUNT_NAME`" + ` and ` + "`RDK_REGION`" + `, and the job's AWS credentials
are active: the plan role's, which is read-only, in ` + "`pre-plan`" + `; the apply
role's in ` + "`pre-apply`" + ` and ` + "`post-apply`" + `. That one can also change this project's
and environment's own Lambda functions, log groups, buckets, vector buckets, tables, queues, HTTP APIs, live updates, event buses, schedules, step functions and roles,
make and delete its secrets, but not read or replace their values, and
nothing else: a hook that writes, say, an SSM parameter gets ` + "`AccessDenied`" + `. So
does one that creates a role without the environment's IAM path, permissions
boundary and tags.

Hooks are trusted code that runs with the deploy role's credentials: anyone who
can change a hook can do whatever that role can do. Review changes to
` + "`hooks/`" + ` like changes to the pipeline.

## Deploying by hand

The pipeline above is the way to deploy. To deploy an environment yourself
instead, work from ` + "`rdk-managed/terraform`" + `, after building any Lambdas as above,
with the Go version in ` + "`go.mod`" + ` (its ` + "`toolchain`" + ` line, if it has one; ` + "`go version`" + `
shows yours). The pipeline builds with that one, and another makes a different
zip, so Terraform would update every function though its code is the same, and
the next pipeline run would do it again. Use
credentials for that environment's account: the provider refuses any other.

Terraform keeps its state in the account's shared S3 bucket, which bootstrap
creates: deploy each account's stacks first (see Bootstrap above; its files are
in ` + "`rdk-managed/bootstrap/<account name>/`" + `). ` + "`backend.s3.tfbackend`" + ` holds what is the
same for every deployment, and state is stored at
` + "`<project>/<environment>/terraform.tfstate`" + `, locked by a ` + "`.tflock`" + ` object beside
it. The bucket, region and account are your deployment's own, so they are not in
this directory: they are in the deployment's JSON,
` + "`rdk-managed/deployments/<host>/<owner>/<repo>.json`" + `, and the commands below
read them from it. The provider refuses any account but the deployment's, and a
plan without the ` + "`deployment`" + ` variable fails. Each environment is a workspace
named for it, and the plan fails in any other, including ` + "`default`" + `.

Run ` + "`terraform init`" + ` again after every ` + "`rdk apply`" + `: it replaces
` + "`rdk-managed/`" + `, including Terraform's ` + "`.terraform`" + ` directory and the
workspace it had selected. Initialise with ` + "`-reconfigure`" + ` so switching
environment does not try to migrate state.

` + "`.terraform.lock.hcl`" + ` holds the hashes of the AWS provider release rdk was
tested with, and ` + "`-lockfile=readonly`" + ` makes ` + "`terraform init`" + ` check the download
against them, as the pipeline does. If init reports that the provider does not
match, stop: do not delete the lock file, run init with ` + "`-upgrade`" + `, or drop
` + "`-lockfile=readonly`" + `, even if Terraform suggests it. ` + "`rdk apply`" + ` puts the file
back if it changes, and a new rdk release is what raises the provider. The file
must be committed with the rest of ` + "`rdk-managed/`" + `: without it, init fails in the
pipeline. ` + "`rdk-managed/.gitignore`" + ` sees to that, and leaves out what Terraform
downloads and any state.

These commands are for Terraform. OpenTofu takes the provider from its own
registry, which this lock file does not cover, so it refuses to initialise with
` + "`-lockfile=readonly`" + `.

Set ` + "`deployment`" + ` to the path of your deployment's JSON and ` + "`env`" + ` to one of:
` + "`dev`, `stage`" + `.

` + "```sh" + `
deployment="$(git rev-parse --show-toplevel)/rdk-managed/deployments/<host>/<owner>/<repo>.json"
env=<environment>

cd "$(git rev-parse --show-toplevel)/rdk-managed/terraform"
vars=$(mktemp -d)/deployment.tfvars.json
jq -e --arg e "$env" '(.repository | split("/")) as $r | {deployment: {account: .environments[$e].account, region: .environments[$e].region, alarm_topic: .environments[$e].alarm_topic, repository: {owner: $r[0], owner_id: .owner_id, name: $r[1], id: .repository_id}}}' "$deployment" >"$vars"
terraform init -lockfile=readonly -reconfigure -backend-config=backend.s3.tfbackend \
  "-backend-config=bucket=$(jq -er --arg e "$env" '.environments[$e].state_bucket' "$deployment")" \
  "-backend-config=region=$(jq -er --arg e "$env" '.environments[$e].region' "$deployment")"
terraform workspace select -or-create "$env"
../pipeline/canary.sh "$env" --prepare && ../pipeline/versions.sh "$env" --publish && terraform apply "-var-file=environments/$env.tfvars.json" "-var-file=$vars"
` + "```" + `

` + "`canary.sh` and `versions.sh`" + ` repair what an earlier deployment left, if it stopped halfway: calls that are
split between two versions of a function, and a version that was not made. They are before the plan, as
Terraform has to see that. Otherwise they change nothing.

When it is done, go back to where you were:

` + "```sh" + `
cd -
` + "```" + `

Then give callers the new versions of your functions (see New code of functions). **Without this they stay on
the old code.** It takes as long as the waits of the rollout, so leave it running:

` + "```sh" + `
"$(git rev-parse --show-toplevel)/rdk-managed/pipeline/canary.sh" "$env"
` + "```" + `

If that went well, delete the old versions of your functions, as the pipeline does, or leave that to its next
deployment:

` + "```sh" + `
"$(git rev-parse --show-toplevel)/rdk-managed/pipeline/versions.sh" "$env"
` + "```" + `

## Connections

### thumbnailer (lambda)

Connects to:

- ` + "`$logs`" + `: the default policy
- ` + "`$traces`" + `: the default policy
`
	if rest := strings.TrimPrefix(withoutDeployments(t, got), readme); rest != want {
		t.Errorf("README:\n got: %q\nwant: %q", rest, want)
	}
}

// Names are listed in the order the kind declared them (function, execution
// role, log group), not alphabetically by module input.

// An environment with no named resource still appears; with one environment
// the listing is the same shape, and no resource section appears when nothing
// has a name.
func TestReadmeOneEnvironmentWithNoNamedResource(t *testing.T) {
	defs := []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: demoConfig()},
		envDef("dev", "dev"),
	}
	var table naming.Table
	rdkNames(&table, "dev")
	got := withoutDeployments(t, readmeFor(t, defs, table))
	// Only rdk's own names: no resource section but rdk's.
	if !strings.Contains(got, "### dev\n") || !strings.Contains(got, "--allow-renames`.\n\n### rdk\n") || strings.Count(got, "\n### ") > 7 {
		t.Errorf("README:\n%s", got)
	}
	if !strings.Contains(got, "terraform workspace select -or-create \"$env\"") || strings.Contains(got, "No environment is defined") {
		t.Errorf("README:\n%s", got)
	}
}

func TestCodeSpanSurvivesBackticks(t *testing.T) {
	for in, want := range map[string]string{
		"plain":     "`plain`",
		"a`b":       "``a`b``",
		"a``b`c":    "```a``b`c```",
		"`lead":     "`` `lead ``",
		"trail`":    "`` trail` ``",
		"/foo_bar*": "`/foo_bar*`",
	} {
		if got := codeSpan(in); got != want {
			t.Errorf("codeSpan(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSettingTextRendersMapsAndListsDeterministically(t *testing.T) {
	cases := map[string]struct {
		in   any
		want string
	}{
		"string":       {"read-only", "read-only"},
		"int":          {3, "3"},
		"list":         {[]any{"a", "b"}, `["a","b"]`},
		"map":          {map[string]any{"z": 1, "a": []any{true}}, `{"a":[true],"z":1}`},
		"nil":          {nil, "null"},
		"newline":      {"one\ntwo\r\nthree", `one\ntwo\r\nthree`},
		"list newline": {[]any{"a\nb"}, `["a\nb"]`},
	}
	for name, c := range cases {
		if got := settingText(c.in); got != c.want {
			t.Errorf("%s: settingText = %q, want %q", name, got, c.want)
		}
		if strings.ContainsAny(settingText(c.in), "\r\n") {
			t.Errorf("%s: output holds a raw newline", name)
		}
	}
}

// A description is the author's prose, shown beside Markdown the generator
// writes: characters that would start emphasis, code, links or HTML are
// escaped, and it still reads as plain text.
func TestReadmeEscapesTheEnvironmentDescription(t *testing.T) {
	dev := envDef("dev", "dev")
	dev.Attrs["description"] = "Uses *bold*, `code`, <b> and [a](b) with_underscores\\"
	got := readmeFor(t, namedDefs(dev), tableFor("dev"))
	want := "- Description: Uses \\*bold\\*, \\`code\\`, \\<b\\> and \\[a\\](b) with\\_underscores\\\\\n"
	if !strings.Contains(got, want) {
		t.Errorf("README lacks %q:\n%s", want, got)
	}
}

func TestReadmeHooksSection(t *testing.T) {
	defs := []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: demoConfig()},
		envDef("dev", "dev"),
	}
	var table naming.Table
	rdkNames(&table, "dev")
	got := readmeFor(t, defs, table)
	i := strings.Index(got, "\n## Hooks\n")
	if i < 0 {
		t.Fatalf("no Hooks section:\n%s", got)
	}
	sec := got[i+1:]
	if j := strings.Index(sec[3:], "\n## "); j >= 0 {
		sec = sec[:j+3]
	}
	for _, want := range []string{
		"`hooks/check`", "`hooks/pre-build`", "`hooks/post-build`", "`hooks/pre-plan`", "`hooks/pre-apply`", "`hooks/post-apply`",
		"`RDK_ENVIRONMENT`", "`RDK_ENVIRONMENT_TYPE`", "`RDK_ACCOUNT`", "`RDK_ACCOUNT_NAME`", "`RDK_REGION`",
		"trusted code", "deploy role's credentials", "like changes to the pipeline",
		"then leaves it alone", "created again",
		"and\nnothing else", "`AccessDenied`",
		"empty hook is skipped", "`chmod +x`", "`git update-index --chmod=+x hooks/<name>`", "(from another tool, say)",
	} {
		if !strings.Contains(sec, want) {
			t.Errorf("Hooks section lacks %q:\n%s", want, sec)
		}
	}
	if none := buildReadme(t, false); strings.Contains(none, "## Hooks") {
		t.Error("a repository with no environment has a Hooks section")
	}
}

func TestReadmeGitHubEnvironmentsSection(t *testing.T) {
	defs := []parse.Definition{
		{Kind: "config", Name: "demo", File: "config.yaml", Attrs: demoConfig()},
		envDef("dev", "dev"),
	}
	var table naming.Table
	rdkNames(&table, "dev")
	got := readmeFor(t, defs, table)
	i := strings.Index(got, "\n## GitHub environments\n")
	if i < 0 {
		t.Fatalf("no GitHub environments section:\n%s", got)
	}
	sec := got[i+1:]
	if j := strings.Index(sec[3:], "\n## "); j >= 0 {
		sec = sec[:j+3]
	}
	for _, want := range []string{
		"`rdk-managed/bootstrap/github.sh`", "administrator of the repository", "`gh`",
		"merged to `main`", "adding an environment", "changing reviewers",
		"each with a branch policy for", "alone, and they also allow deployments", "wait timer", "does not set",
		"creates an unprotected environment", "refuses",
		"self-review", "never deletes", "Enterprise", "removed in GitHub by hand", "only ever sets reviewers",
	} {
		if !strings.Contains(sec, want) {
			t.Errorf("GitHub environments section lacks %q:\n%s", want, sec)
		}
	}
	if strings.Contains(sec, "no environments") {
		t.Error("the section claims private Free repositories have no environments, which they do")
	}
	if none := buildReadme(t, false); strings.Contains(none, "## GitHub environments") {
		t.Error("a repository with no environment has a GitHub environments section")
	}
}
