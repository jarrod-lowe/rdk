# lookup.tf reads the parameters.

data "aws_caller_identity" "current" {}
data "aws_partition" "current" {}
data "aws_region" "current" {}

locals {
  region = data.aws_region.current.region
  pools  = "arn:${data.aws_partition.current.partition}:cognito-idp:${local.region}:${data.aws_caller_identity.current.account_id}:userpool"

  name = { for login in var.test_logins : login => var.names["${var.address}/${login}-test-login"] }
  says = { for login, name in local.name : login => lookup(local.text, name, "") }
  off  = [for login, text in local.says : login if text == "off"]

  # What the other project says goes into a policy, and to a program that sends a secret to the
  # address. So the pool has to be one of this Region, with nothing in it that a policy reads as a
  # pattern, and the address a host and nothing more: Cognito's own here, or a name of that project's
  # own. The secret is for that project's pool, so a wrong name of its own harms nobody else. The
  # account in the ARN is always this one, so a pool of another account is never what the policy names.
  how = { for login, text in local.says : login => {
    pool_id   = try(regex("^${local.region}_[0-9A-Za-z]{1,32}$", jsondecode(text).pool_id), "")
    client_id = try(regex("^[0-9a-z]{1,128}$", jsondecode(text).client_id), "")
    login_url = try(regex("^https://[a-z0-9-]+(?:[.][a-z0-9-]+)+$", jsondecode(text).login_url), "")
  } }
  wrong = [for login, how in local.how : login if !contains(local.off, login) && (
    contains(values(how), "") || (endswith(how.login_url, ".amazoncognito.com") && !endswith(how.login_url, ".auth.${local.region}.amazoncognito.com")) ||
    try(sort(keys(jsondecode(local.says[login]))), []) != tolist(["client_id", "login_url", "pool_id"])
  )]

  is_read = length(local.missing) + length(local.not_plain) + length(local.too_long) == 0
}
