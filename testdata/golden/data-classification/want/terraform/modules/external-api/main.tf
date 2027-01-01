# lookup.tf reads the parameters.

data "aws_caller_identity" "current" {}
data "aws_partition" "current" {}
data "aws_region" "current" {}

locals {
  url = lookup(local.text, var.names["${var.address}/url"], "")
  arn = lookup(local.text, var.names["${var.address}/arn"], "")

  # The ARN goes into policies, with each call after it. So it has to be that of one API, with
  # nothing in it that a policy reads as a pattern, and that API has to be here.
  api     = try(regex("^[a-z0-9]+$", split(":", local.arn)[5]), "")
  here    = "arn:${data.aws_partition.current.partition}:execute-api:${data.aws_region.current.region}:${data.aws_caller_identity.current.account_id}:"
  one_api = local.api != "" && local.arn == "${local.here}${local.api}"

  # An address of AWS's own has the API's id in it, and an API's own domain name does not. The id
  # is only ever taken from the ARN.
  host   = try(regex("^https://([a-z0-9-]+(?:[.][a-z0-9-]+)+)$", local.url)[0], "")
  is_aws = can(regex("[.]execute-api[.].*[.](amazonaws[.]com|amazonaws[.]com[.]cn|api[.]aws|api[.]amazonwebservices[.]com[.]cn)$", ".${local.host}")) || endswith(local.host, ".${data.aws_partition.current.dns_suffix}")
  same   = !local.is_aws || startswith(local.host, "${local.api}.execute-api.${data.aws_region.current.region}.")

  is_read = length(local.missing) + length(local.not_plain) + length(local.too_long) == 0
}
