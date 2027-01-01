output "arn" {
  value       = aws_eventbridgev2_event_bus.this.arn
  description = "ARN of the bus."
}

output "name" {
  value       = aws_eventbridgev2_event_bus.this.name
  description = "Name of the bus."
}

output "encryption_key_arn" {
  value       = one(var.encryption_key[*].arn)
  description = "ARN of the key that encrypts the events, or null for one of AWS's."
}
