output "tests" {
  value       = { values = var.values }
  description = "What the pipeline needs to run the tests: the environment variables that they get."
}
