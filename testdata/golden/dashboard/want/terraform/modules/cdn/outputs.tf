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

locals {
  shown = {
    namespace  = "AWS/CloudFront"
    dimensions = { DistributionId = aws_cloudfront_distribution.this.id, Region = "Global" }
    region     = "us-east-1" # the only one that has CloudFront's numbers
  }
}

# What belongs on the project's dashboard (DD-62): the alarms, and the lines for each of its graphs.
# The graphs are in the module of the kind dashboard.
output "dashboard" {
  value = {
    alarms = [aws_cloudwatch_metric_alarm.errors.arn]
    lines = {
      cdn_visits  = [merge(local.shown, { metric = "Requests" })]
      cdn_errors  = [merge(local.shown, { metric = "5xxErrorRate" })]
      cdn_refused = [merge(local.shown, { metric = "4xxErrorRate" })]
    }
  }
  description = "What the project's dashboard shows of this CDN: ARNs of alarms, and lines for graphs."
}
