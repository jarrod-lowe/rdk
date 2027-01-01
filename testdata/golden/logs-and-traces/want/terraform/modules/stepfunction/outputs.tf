output "arn" {
  value       = aws_sfn_state_machine.this.arn
  description = "Step function ARN."
}

output "name" {
  value       = aws_sfn_state_machine.this.name
  description = "Step function name."
}

# From variables only, as a function that starts jobs can be one that the steps call.
output "arn_by_name" {
  value       = local.arn
  description = "Step function ARN, known before it is there, for a function that starts jobs."
}

locals {
  shown = {
    namespace  = "AWS/States"
    dimensions = { StateMachineArn = aws_sfn_state_machine.this.arn }
    region     = aws_sfn_state_machine.this.region
  }
}

# What belongs on the project's dashboard (DD-62): the alarm, and the lines for each of its graphs.
# The graphs are in the module of the kind dashboard.
output "dashboard" {
  value = {
    alarms = concat([aws_cloudwatch_metric_alarm.failed.arn], aws_cloudwatch_metric_alarm.undelivered[*].arn, aws_cloudwatch_metric_alarm.unrecorded[*].arn)
    lines = {
      job_starts   = [merge(local.shown, { metric = "ExecutionsStarted" })]
      job_failures = [merge(local.shown, { metric = "ExecutionsFailed" })]
      job_timeouts = [merge(local.shown, { metric = "ExecutionsTimedOut" })]
      job_time     = [merge(local.shown, { metric = "ExecutionTime" })]
      queue_set_aside = [for q in aws_sqs_queue.undelivered : {
        namespace = "AWS/SQS", metric = "ApproximateNumberOfMessagesVisible", dimensions = { QueueName = q.name }, region = q.region, part = "undelivered"
      }]
    }
  }
  description = "What the project's dashboard shows of this step function: the ARN of the alarm, and lines for graphs."
}
