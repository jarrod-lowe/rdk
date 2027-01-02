# This does not wait for the key's policy: a table that uses the key can be what the CDN in the policy needs.
output "arn" {
  value       = aws_kms_key.this.arn
  description = "Key ARN."
}

# For event buses and logs only. AWS looks for its leave in the key's policy when it makes a bus, and when it gives a log
# the key. So no CDN that the policy names may ever wait for a bus or a log.
output "arn_with_policy" {
  value       = aws_kms_key.this.arn
  description = "Key ARN, once the key's policy is there."
  depends_on  = [aws_kms_key_policy.this]
}
