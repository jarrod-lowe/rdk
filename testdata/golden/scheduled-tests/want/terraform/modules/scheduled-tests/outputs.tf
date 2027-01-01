locals {
  shown = {
    namespace  = "AWS/Lambda"
    dimensions = { FunctionName = aws_lambda_function.this.function_name }
    region     = aws_lambda_function.this.region
  }
}

# What belongs on the project's dashboard (DD-62): the alarm, and the lines for each of its graphs.
# The graphs are in the module of the kind dashboard.
output "dashboard" {
  value = {
    alarms = [aws_cloudwatch_metric_alarm.failures.arn]
    lines = {
      test_runs     = [merge(local.shown, { metric = "Invocations" })]
      test_failures = [merge(local.shown, { metric = "Errors" })]
    }
  }
  description = "What the project's dashboard shows of these tests: the ARN of the alarm, and lines for graphs."
}
