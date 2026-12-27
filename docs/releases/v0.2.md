rdk can now protect `main` on GitHub, so that it changes only by pull requests whose checks passed.

```sh
go install github.com/jarrod-lowe/rdk@latest
```

**Before you protect `main`: bootstrap every environment.** From then on, a plan that fails for any environment stops every merge. An environment that has no roles or no state bucket yet has such a plan.

## What is new

- **`github.sh` protects `main`**, with a ruleset called `rdk: main`. It changes only by a pull request, the check `rdk-checks` has to pass, and nobody can force-push or delete it. No approval is required. It shows what it will change, and asks first. The generated README says more, under "Protecting `main`", and how to switch it off.
- **The pipeline has a new last job on pull requests, `rdk-checks`**, which passes if the others did.
- **In versions after v0.2.4, `rdk apply` refuses to change the project's name after the first apply**, or an environment's account number, region or state prefix. AWS cannot rename or move what is deployed, so it would stay with nothing managing it. If nothing is deployed yet, run `rdk apply --allow-renames`.

## Upgrading

- **No bootstrap and no edit of your definitions is needed**, and nothing that is deployed changes.
- **`main` is not protected until an administrator runs `rdk-managed/bootstrap/github.sh`** again. Do that after you merge the upgrade, and then update other open pull requests from `main`: they have to have the new job.
- **Before you go back to v0.1.0, remove the last environment, or stop using rdk**, switch the ruleset off, as the check goes away and nothing could be merged. `rdk apply` warns when it removes the pipeline.
- **A script that runs `github.sh` without a terminal** now has to give `--allow-protection`. Without it, `github.sh` sets up the environments as before, does not protect `main`, and fails.
- **`github.sh` no longer stops at an environment that your GitHub plan does not allow.** It does the others and `main`, ends with a summary, and fails if anything is missing.

## Before you use it

- **A private repository on GitHub's Free plan cannot have rulesets.** `github.sh` says that `main` is not protected, and fails after it has tried the rest.
- **What v0.1.0's notes say under "Before you use it"** still holds.
