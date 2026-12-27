# rdk

rdk, the Repository Development Kit, writes the common machinery of a service's
repository, so that you write only the application. You describe each resource in a
small YAML file in `rdk/`. `rdk apply` turns them into Terraform, least-privilege IAM
roles, the start of each Lambda function in Go, and a GitHub Actions pipeline that
plans every pull request and deploys when it is merged.

rdk is for Go services on AWS, in repositories on GitHub. It never calls AWS itself:
it writes files, you review and commit them, and the pipeline deploys them. The
directory `rdk-managed/` is rdk's, and is written again at every apply. The code in
`handlers/`, `hooks/` and `terraform/` is yours.

## Install

You need Go and git. Install the newest release:

```sh
go install github.com/jarrod-lowe/rdk@latest
rdk version
```

If `rdk` is not found, add Go's directory of programs to your `PATH`:
`export PATH="$PATH:$(go env GOPATH)/bin"`.

`rdk version` prints the exact version, such as `v0.1.0`. Everyone who
works on a project should use the same one: `go install github.com/jarrod-lowe/rdk@<version>`.
`rdk-managed/manifest.json` records it, and the pipeline installs that one to check
that the committed files are what it generates. A build from a checkout calls itself
`dev`, and the pipeline then skips the check.

## Start a project

1. In a clone of your repository on GitHub, run `rdk init`. It writes `rdk/config.yaml`,
   and a deployment file, `rdk/deployments/github.com/<owner>/<repo>.yaml`.
   Check the project's name in `rdk/config.yaml` now: it comes from the name of the
   directory, and it goes into the name of every resource in AWS. It cannot be changed
   once something is deployed. Nor can an environment's name, account or region.
   `rdk apply` refuses such a change, except of an environment's name. If nothing is
   deployed yet, run `rdk apply --allow-renames`.
2. Add a file for each resource, and one for each environment. For example,
   `rdk/photos.yaml`:

   ```yaml
   kind: s3-bucket
   name: photos
   description: Original photos
   ```

   and `rdk/dev.yaml`:

   ```yaml
   kind: environment
   name: dev
   description: Development
   type: dev
   account: workloads-dev
   ```

   A function can ask for its memory by the name of a size, such as `size: large`, and
   `rdk/sizes.yaml` then says what each size means in each type of environment. The names
   and the numbers are yours:

   ```yaml
   kind: policy
   name: sizes
   description: What each size means
   sizes:
     lambda:
       small: { memory_mb: { default: 128, prod: 256 } }
       large: { memory_mb: { default: 384, prod: 512 } }
   ```

   `default` is for each type that is not listed. The types are `dev`, `stage` and `prod`,
   whatever the environments are called.

   A policy can also give defaults, for what a definition leaves out. rdk keeps a
   function's logs for 30 days. This keeps them for a year in production, and for a week
   elsewhere:

   ```yaml
   kind: policy
   name: house
   description: What holds unless a definition says otherwise
   defaults:
     lambda:
       log_retention_days: { default: 7, prod: 365 }
   ```

   `memory_mb` and `timeout_seconds` can have a default too. A shorter time deletes the
   logs that are older. Removing a default can shorten it as well, back to 30 days. The
   plan in the pull request warns of both.

   `rdk explain thumbnailer` says what each of these settings is in each environment, and
   which file says so. It only reads the definitions. `rdk explain thumbnailer prod` is for
   one environment. For a script, add `--log-format=jsonl`:

   ```sh
   rdk explain thumbnailer prod --log-format=jsonl | jq 'select(.setting == "memory_mb").value'
   ```

3. In the deployment file, give the number of the AWS account `workloads-dev` and the
   region of `dev`. The comments in the file show how.
4. Run `rdk apply`, read what it wrote, and commit everything.
5. Before the first merge, an administrator prepares each AWS account and GitHub's
   environments, once. `rdk-managed/README.md` says how, under "Bootstrap" and "GitHub
   environments". The second also protects `main`, so that it changes only by pull requests
   whose checks passed, and switches on GitHub's security features. It shows what it will
   change, and asks.
6. Open a pull request. The pipeline comments what it would change, and deploys when you
   merge.

`rdk-managed/README.md` describes your own project: its names, its connections, its
pipeline and how to deploy by hand.

## Upgrade

1. Read the notes of each release that you pass.
2. On a new branch, install the new version, apply it, and read the difference:

   ```sh
   go install github.com/jarrod-lowe/rdk@latest
   rdk apply
   git add -A
   git diff --cached
   ```

   `rdk apply` says which version you come from. With `git add -A`, git shows new files too.
3. Commit it, and open a pull request. Read the plan as well: a new version can change
   resources that are deployed.
4. If the pipeline warns that the roles in AWS are behind, an administrator runs
   `bootstrap.sh` **from this branch, shortly before you merge**. From then until the merge,
   deployments from `main` may stop, as `main` still asks for the old roles. If you merge
   first, the deployment stops before it changes anything, until the bootstrap.
5. Merge.

If `main` is protected, a pull request that was opened before an upgrade may wait for the
check `rdk-checks` for ever. Update its branch from `main`.

An older rdk refuses to replace the files of a newer one. If a colleague gets that
message, they need to install the version that it names.

## Go back

Revert the commit of the upgrade, with `git revert <commit>`, and install the version
that you had. If the commit is a merge, git needs `git revert -m 1 <commit>`. If you cannot revert it, install the older version and run
`rdk apply --allow-older`. A version from before the flag existed says `unknown flag`: leave
the flag out, as those versions do not refuse. Then read the difference and the plan, as for
an upgrade. The older version may need its own bootstrap.

v0.1.0 has no check called `rdk-checks`. If you go back to it and `main` is protected,
nothing can be merged: first switch off the ruleset `rdk: main`, in the repository's
settings on GitHub, under **Rules**, then **Rulesets**.

The same is needed before you remove the last environment, or stop using rdk: both take
away the workflow that reports the check. An administrator deletes the ruleset, or sets its
enforcement status to **Disabled**, and `main` is then not protected.

## What to expect of v0.x

rdk is young. Until v1.0.0, a new version may need a bootstrap, or an edit of your
definitions, and it may change resources that are deployed. The notes say so. They are on
GitHub, with each release, and in [docs/releases](docs/releases).

A version that needs a bootstrap or an edit has a higher middle number than the one before:
`v0.3.12` after `v0.2.9`. The last number only says which is newer, and some are left out.

## Licence

Copyright 2026 Jarrod Lowe. rdk itself is under the Apache License 2.0; see
[LICENSE](LICENSE).

**That licence does not extend to your project.** Using rdk places no conditions on your
repository: license it however you like, or not at all. That includes the files that rdk
writes into it, which you may use, change and share freely, with no need to credit rdk or
to include its licence.
