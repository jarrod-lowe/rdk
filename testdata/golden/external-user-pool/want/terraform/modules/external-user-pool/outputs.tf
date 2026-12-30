# Nothing is made here, so the checks are on what others use. They stop the plan, before anything
# has changed.

output "test_logins" {
  value       = { for login, how in local.how : login => contains(local.off, login) ? "off" : jsonencode(how) }
  description = "What the tests need to log in with each test login, by its name, in JSON, or the word off where the other project has test logins off. It has no secret."

  precondition {
    condition     = length(local.missing) == 0
    error_message = "The project ${var.project} does not publish a test login here that the tests of this project use. These parameters are not there:${local.start_line}${join(local.start_line, local.missing)}\nThat project has to name this one in used_by_projects of the test login, publish the pool, and be deployed to this environment first. Or correct project, address and test_login in the definitions here."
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
    condition     = !local.is_read || length(local.wrong) == 0
    error_message = "This has to be a test login of a user pool in the Region ${local.region}, as rdk publishes it: the pool's ID, the login's client ID and the address of Cognito's login pages, or the word off:${local.start_line}${join(local.start_line, [for login in local.wrong : local.name[login]])}"
  }
}

# A policy needs some resource, also where there is nothing to allow. No pool can have the second
# name, as a pool's ID begins with its Region.
output "test_logins_arn" {
  value       = { for login, how in local.how : login => "${local.pools}/${contains(local.off, login) || contains(local.wrong, login) ? "test-logins-are-off" : how.pool_id}" }
  description = "The ARN of the pool of each test login, by its name, for the role of the tests, or an ARN that matches nothing where test logins are off."
}
