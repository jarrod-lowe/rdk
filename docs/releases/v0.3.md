The types of environment are now called `dev`, `stage` and `prod`, in place of `development`, `stage` and `production`.

```sh
go install github.com/jarrod-lowe/rdk@latest
```

- **Change `type` in each environment's definition.** No bootstrap is needed.
- **A function can ask for a size**, such as `size: large`, in place of `memory_mb`. A new kind of file, a policy, says what the size means in each type of environment: `large: { memory_mb: { default: 384, prod: 512 } }`. You choose the names and the numbers. The README has an example.
- **You can choose how long a function's logs are kept**, with `log_retention_days`. It is still 30 days if you say nothing. A policy can give defaults for this, `memory_mb` and `timeout_seconds`, by type of environment. The plan in a pull request warns when a change will delete older logs.
- **`rdk explain <resource> [environment]`**, in versions after v0.3.5, says what each of these settings is in each environment, or in one, and which file says so.
- **The pipeline and `github.sh` stop at a type that they do not know.** Before, they took it for one that needs no approval.
- **`rdk apply` refuses to change the project's name after the first apply**, or an environment's account, region or state prefix, unless you run `rdk apply --allow-renames`.
- **A bucket's description can have any punctuation**, in versions after v0.3.5. S3 refused the bucket's `Purpose` tag for a comma, and only when the bucket was created. Now what S3 does not take in a tag is a space there. No other bucket changes.
- **An error that a handler returns is logged as an error**, in versions after v0.3.5, with the request and trace ids, as the function's other lines are. Before, it was a line of level `INFO`. The functions are deployed again.
- **git leaves out what Terraform writes in `rdk-managed/`**, in versions after v0.3.5, when you run it by hand. It takes every generated file, whatever your own `.gitignore` says, and `rdk apply` warns if that hides the whole directory. The README says how to write a function, approve production, correct a failed deployment, and remove a project.
- **The pipeline checks the code**, in versions after v0.3.5: secrets, Markdown, workflows and shell scripts everywhere, Go where there is a `go.mod`, and Terraform where there is a `terraform/` directory. All have to pass before a merge or a deployment. `rdk-managed/pipeline/code-checks.sh` runs them on your computer, and the new hook `hooks/check` is for your own.
- **`github.sh` switches on GitHub's security features**, in versions after v0.3.5, after it shows them and asks. Without a terminal it needs `--allow-security` as well as `--allow-protection`.
- **Every pull request of Dependabot's needs a commit from a person**, in versions after v0.3.5, so that it has a plan. An empty commit will do.
- **An issue tells you of a new release of rdk**, in versions after v0.3.5, with the commands to upgrade. The weekly run of `rdk-security.yml` opens and closes it. The versions in rdk's files change only when you upgrade.
- **The weekly run also looks for vulnerable actions**, in versions after v0.3.5, in your workflows and in rdk's.
- **A project with a `lambda` needs `golang.org/x/net` v0.64.0 or later**, in versions after v0.3.5, as earlier ones have a known vulnerability (GO-2026-7051). Run the `go get` command that `rdk apply` prints. The functions are then built and deployed again.

What the notes of v0.1.0 say under "Before you use it" still holds.
