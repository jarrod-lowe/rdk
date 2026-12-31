output "arn" {
  value       = aws_sqs_queue.this.arn
  description = "Queue ARN."
}

output "name" {
  value       = aws_sqs_queue.this.name
  description = "Queue name."
}

output "url" {
  value       = aws_sqs_queue.this.url
  description = "Queue address, for code that sends."
}

# From variables only, as the function gets it, and this module depends on the function.
output "for_function" {
  value       = { name = var.name, waits_seconds = var.retry.waits_seconds }
  description = "What the function's code has to know of the queue: its name, and the wait after each failed try."
}

locals {
  shown = {
    namespace  = "AWS/SQS"
    dimensions = { QueueName = aws_sqs_queue.this.name }
    region     = aws_sqs_queue.this.region
  }
}

# What belongs on the project's dashboard (DD-62): the alarms, and the lines for each of its graphs.
# The graphs are in the module of the kind dashboard.
output "dashboard" {
  value = {
    alarms = concat(aws_cloudwatch_metric_alarm.set_aside[*].arn, aws_cloudwatch_metric_alarm.waiting[*].arn)
    lines = {
      # SQS leaves the messages that are delayed out of the first number.
      queue_waiting = concat(
        [merge(local.shown, { metric = "ApproximateNumberOfMessagesVisible" })],
        var.delay.delay_seconds > 0 ? [merge(local.shown, { metric = "ApproximateNumberOfMessagesDelayed", part = "delayed" })] : [],
      )
      queue_oldest    = [merge(local.shown, { metric = "ApproximateAgeOfOldestMessage" })]
      queue_set_aside = [for q in aws_sqs_queue.set_aside : merge(local.shown, { metric = "ApproximateNumberOfMessagesVisible", dimensions = { QueueName = q.name } })]
    }
  }
  description = "What the project's dashboard shows of this queue: ARNs of alarms, and lines for graphs."
}
