output "role_arn" {
  value       = aws_iam_role.this.arn
  description = "The exporter's role"
}
