output "arn" {
  value       = aws_secretsmanager_secret.this.arn
  description = "Secret ARN. AWS chooses the end of it."
}
