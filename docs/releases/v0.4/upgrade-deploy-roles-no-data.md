- **The deploy roles can no longer read what is stored in the account, so an administrator has to run `bootstrap.sh` again in every account.** Until then every apply stops before it changes anything, and a plan warns. Nothing that is deployed changes. Neither role has AWS's `ReadOnlyAccess` any more: both read the settings of the environment's own things, and are refused files, table rows, messages, log events, vectors, parameters, secrets and users, the project's own included. The environment's Terraform state is the only file that they can read.

  A hook can no longer call a Lambda function, or read a file, a log or a parameter.

  With custom Terraform (`kind: terraform`), both roles can also read the settings of the services that `permissions` name. If a module only reads a service, such as with a data source for a VPC, add a statement for that. A module can no longer have an encrypted `aws_ssm_parameter`, an `aws_s3_object`, an `aws_lambda_invocation`, or a data source for an IAM policy of AWS's. A plain `aws_ssm_parameter` needs a name that begins with the new `var.rdk.parameter_path`, and a statement with `ssm:GetParameter` on `parameter${parameter_path}…`: any branch can then read what is there. `rdk apply` refuses `ssm:GetParameter`, and so `ssm:*`, on anything wider.

  A project cannot be called `aws` or `ssm`.
