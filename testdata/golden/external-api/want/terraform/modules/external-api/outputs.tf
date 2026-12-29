# Nothing is made here, so the checks are on what others use. They stop the plan, before anything
# has changed.

output "execution_arn" {
  value       = local.arn
  description = "How the ARN of each call starts, for a policy that allows execute-api:Invoke."

  precondition {
    condition     = length(local.missing) == 0
    error_message = "The project ${var.project} does not publish its API here. These parameters are not there:${local.start_line}${join(local.start_line, local.missing)}\nDeploy that project to this environment first, or correct project and address in the definition."
  }

  precondition {
    condition     = length(local.not_plain) == 0
    error_message = "An address has to be plain text (a parameter of the type String). These of the project ${var.project} are not:${local.start_line}${join(local.start_line, local.not_plain)}"
  }

  precondition {
    condition     = length(local.too_long) == 0
    error_message = "An address can have 512 characters. These of the project ${var.project} have more:${local.start_line}${join(local.start_line, local.too_long)}"
  }

  precondition {
    condition     = !local.is_read || local.one_api
    error_message = "This has to be the ARN of one HTTP API in this account and Region, which starts with ${local.here} and ends with the API's id:${local.start_line}${var.names["${var.address}/arn"]} has ${jsonencode(local.arn)}"
  }
}

output "url" {
  value       = local.url
  description = "The API's address, with no slash at the end."

  precondition {
    condition     = !local.is_read || (local.host != "" && length(local.host) < 254)
    error_message = "This has to be a plain https address, in small letters, with nothing after the name, not even a slash:${local.start_line}${var.names["${var.address}/url"]} has ${jsonencode(local.url)}"
  }

  precondition {
    condition     = !local.is_read || !local.one_api || local.host == "" || local.same
    error_message = "This address is of another API than the ARN:${local.start_line}${var.names["${var.address}/url"]} has ${jsonencode(local.url)}${local.start_line}${var.names["${var.address}/arn"]} has ${jsonencode(local.arn)}"
  }
}
