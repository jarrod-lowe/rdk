output "tests" {
  value = {
    role_arn = one(module.role[*].tests.role_arn)
    values   = var.values
  }
  description = "What the pipeline needs to run the tests: what the connections give, and the role to get a login token with, or null for tests that do not log in."
}
