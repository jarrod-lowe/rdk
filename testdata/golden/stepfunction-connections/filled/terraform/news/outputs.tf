output "topic" {
  value       = aws_sns_topic.news.arn
  description = "ARN of the topic"
}
