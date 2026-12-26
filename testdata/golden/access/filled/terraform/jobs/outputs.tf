output "queue_arn" {
  value       = aws_sqs_queue.jobs.arn
  description = "ARN of the queue"
}

output "queue_url" {
  value       = aws_sqs_queue.jobs.url
  description = "URL of the queue"
}
