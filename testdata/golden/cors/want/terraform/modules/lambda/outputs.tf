# Of the alias and not of the function, and made of the two so that a plan knows it when a function that is there
# gets its first version. What uses it waits for the alias.
output "function_arn" {
  value       = "${aws_lambda_function.this.arn}:${aws_lambda_alias.live.name}"
  description = "ARN with which to call the function: that of its newest version, by the name live."
}

output "function_name" {
  value       = aws_lambda_function.this.function_name
  description = "Function name."
}

# Who the function is, for a policy inside a module of the user's. Both are ready
# before the role has any policy, so they can be used for the very thing that the
# function gets access to.
output "role_arn" {
  value       = aws_iam_role.this.arn
  description = "ARN of the function's IAM role."
}

output "role_name" {
  value       = aws_iam_role.this.name
  description = "Name of the function's IAM role, for a policy that a module attaches to it."
}

# Known before the function is there, so what only needs the timeout does not wait for it.
output "timeout_seconds" {
  value       = var.timeout_seconds
  description = "Longest a single invocation may run, in seconds."
}

# From the group itself, so that what reads the log is made after the group, and goes before it.
output "log_group_name" {
  value       = aws_cloudwatch_log_group.this.name
  description = "Name of the function's log group."
}

locals {
  shown = {
    namespace  = "AWS/Lambda"
    dimensions = { FunctionName = aws_lambda_function.this.function_name }
    region     = aws_lambda_function.this.region
  }
}

# What belongs on the project's dashboard (DD-62): the alarms, and the lines for each of its graphs.
# The graphs are in the module of the kind dashboard.
output "dashboard" {
  value = {
    alarms = [aws_cloudwatch_metric_alarm.errors.arn]
    lines = {
      function_runs     = [merge(local.shown, { metric = "Invocations" })]
      function_failures = [merge(local.shown, { metric = "Errors" })]
      function_refused  = [merge(local.shown, { metric = "Throttles" })]
      function_time     = [merge(local.shown, { metric = "Duration" })]
    }
  }
  description = "What the project's dashboard shows of this function: ARNs of alarms, and lines for graphs."
}

# From variables only, and so known before the function is there: what names the function in something that
# AWS checks in a plan uses this. So live is a word here, and not the alias's name. function_arn is for all else, as
# only that one waits for the function and its alias.
output "arn_by_name" {
  value       = join(":", ["arn", data.aws_partition.current.partition, "lambda", data.aws_region.current.region, data.aws_caller_identity.current.account_id, "function", var.name, "live"])
  description = "What function_arn is, known before the function is there."
}
