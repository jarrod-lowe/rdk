The first numbered release of rdk, the Repository Development Kit. You describe a service's resources in small YAML files, and rdk writes the Terraform, the IAM roles, the start of each Lambda function in Go, and a GitHub Actions pipeline that plans every pull request and deploys on merge.

```sh
go install github.com/jarrod-lowe/rdk@v0.1.0
```

The [README](https://github.com/jarrod-lowe/rdk/blob/v0.1.0/README.md) says how to start a project, upgrade and go back.

## What it can do

- **Lambda functions** in Go, on arm64.
- **S3 buckets.**
- **Connections** between them, with only the access that each one needs.
- **Custom Terraform** for anything else, with permissions that an administrator approves. It is the escape hatch, not the preferred way.
- **Several environments**, in one AWS account or more, each in the region that you choose.
- **Roles with limits**: a deployment, and the roles that it makes, are held to the project by names, tags and a permissions boundary.

## Before you use it

- **It is v0.x.** A new version may need a bootstrap or an edit of your definitions, and may change resources that are deployed. The notes of each release say so.
- **Do not deploy to an account that holds private data yet.** The role that plans pull requests can read everything in the account, and any branch of the repository can use it before a merge. Forks cannot.
- **AWS account numbers are committed** in the deployment file, which matters if your repository is public.
- **Every function gets the AWS Distro for OpenTelemetry layer.** It cannot be turned off.
- **Not tested in AWS:** one project across several accounts, a production deployment that waits for a reviewer, and the script that sets up GitHub's environments, `github.sh`.

## Upgrading from a commit version

Follow "Upgrade" in the README, and run `bootstrap.sh` if the pipeline warns that the roles are behind. A project with `permissions` in a definition always has to, once, if its files came from a commit older than `0c89a20`, when the rules for custom Terraform changed.
