output "rule_arn" {
  description = "What calls the function"
  value       = aws_cloudwatch_event_rule.notes.arn
}
