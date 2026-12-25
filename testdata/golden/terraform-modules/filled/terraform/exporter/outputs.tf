output "log_group" {
  value       = aws_cloudwatch_log_group.this.name
  description = "Where the exporter writes"
}

output "role_arn" {
  value       = aws_iam_role.this.arn
  description = "The exporter's role"
}
