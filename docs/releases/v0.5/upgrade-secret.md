- **rdk can look after secrets, such as a signing key, and an administrator has to run `bootstrap.sh` again in every account**, whether or not you use this. Until then every apply stops before it changes anything, and a plan warns. The new roles can make and delete secrets of the project's own in AWS Secrets Manager. They cannot read or replace a value. Nothing else that is deployed changes.

  A new kind of file, `kind: secret`, makes an empty secret in each environment. An administrator gives it its value with `rdk-managed/pipeline/secret.sh`, on their own computer, so the value is never in the repository, in Terraform's state or in the pipeline. Until then the pipeline warns after each deployment.

  A function that connects to a secret reads it with a Go package that rdk makes for it. It gets the current value and the one before it, so that a secret can be replaced while it is in use. A value that is printed by mistake shows as `[secret]`. It works in a function with `limits` too. A project that uses this needs one more Go module, which `rdk apply` names.

  A deployment cannot delete a secret until you have deployed `deletion_protection: false`, and AWS then keeps it for 30 days. The plan in the pull request warns of secrets that would go, and of protection that is turned off. A secret costs US$0.40 a month in each environment.

  rdk's part of the permissions boundary is 381 characters longer. A repository whose modules ask for a lot in `access` may now have too much: `rdk apply` then says so, and by how much. The roles' template is no longer than before, as its lists are not indented any more. So all of `roles.yaml` shows as changed.
