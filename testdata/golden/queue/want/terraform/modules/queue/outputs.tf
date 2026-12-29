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
