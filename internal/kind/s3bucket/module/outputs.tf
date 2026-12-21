output "arn" {
  value       = aws_s3_bucket.this.arn
  description = "Bucket ARN."
}

output "id" {
  value       = aws_s3_bucket.this.id
  description = "Bucket name/id."
}

output "name" {
  value       = aws_s3_bucket.this.bucket
  description = "Bucket name."
}
