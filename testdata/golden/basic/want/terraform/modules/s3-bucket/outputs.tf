# Each output waits for access by tag to be on (main.tf says why). Another module
# may change the bucket with these, by adding a notification say, and without the
# wait that could run too early, or be undone too late, and be refused.
output "arn" {
  value       = aws_s3_bucket.this.arn
  description = "Bucket ARN."
  depends_on  = [aws_s3_bucket_abac.this]
}

output "id" {
  value       = aws_s3_bucket.this.id
  description = "Bucket name/id."
  depends_on  = [aws_s3_bucket_abac.this]
}

output "name" {
  value       = aws_s3_bucket.this.bucket
  description = "Bucket name."
  depends_on  = [aws_s3_bucket_abac.this]
}
