output "arn" {
  value       = aws_cloudfront_distribution.this.arn
  description = "ARN of the CloudFront distribution. On the Free plan it is here once the plan is."

  # The bucket's policy needs this, and opens the site. Without its plan a CDN is charged by use, so
  # nobody can use it before that.
  depends_on = [aws_pricingplanmanager_subscription.this]
}

output "domain_name" {
  value       = aws_cloudfront_distribution.this.domain_name
  description = "The CDN's own domain name, which ends in cloudfront.net."
}

output "id" {
  value       = aws_cloudfront_distribution.this.id
  description = "Id of the CloudFront distribution."
}

output "url" {
  value       = "https://${aws_cloudfront_distribution.this.domain_name}"
  description = "Where the CDN is, with no slash at the end."
}
