locals {
  shown = {
    namespace  = "AWS/Lambda"
    dimensions = { FunctionName = aws_lambda_function.this.function_name }
    region     = aws_lambda_function.this.region
  }
  # The runs on new versions, if there are any, are lines of their own.
  shown_canary = [for f in aws_lambda_function.canary : {
    namespace  = "AWS/Lambda"
    dimensions = { FunctionName = f.function_name }
    region     = f.region
    part       = "(new versions)"
  }]
}

# What belongs on the project's dashboard (DD-62): the alarm, and the lines for each of its graphs.
# The graphs are in the module of the kind dashboard.
output "dashboard" {
  value = {
    alarms = [aws_cloudwatch_metric_alarm.failures.arn]
    lines = {
      test_runs     = concat([merge(local.shown, { metric = "Invocations" })], [for s in local.shown_canary : merge(s, { metric = "Invocations" })])
      test_failures = concat([merge(local.shown, { metric = "Errors" })], [for s in local.shown_canary : merge(s, { metric = "Errors" })])
    }
  }
  description = "What the project's dashboard shows of these tests: the ARN of the alarm, and lines for graphs."
}
