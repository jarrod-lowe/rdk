output "arn" {
  value       = aws_cloudfront_distribution.this.arn
  description = "ARN of the CloudFront distribution. On the Free plan it is here once the plan is."

  # The bucket's policy needs this, and opens the site. Without its plan a CDN is charged by use, so
  # nobody can use it before that.
  depends_on = [aws_pricingplanmanager_subscription.this]
}

output "domain_name" {
  value       = aws_cloudfront_distribution.this.domain_name
  description = "The domain name that CloudFront gave the CDN, which ends in cloudfront.net, also if the CDN has a name of its own. A DNS record leads to this one."
}

output "id" {
  value       = aws_cloudfront_distribution.this.id
  description = "Id of the CloudFront distribution."
}

output "url" {
  value       = "https://${local.host}"
  description = "Where the CDN is, with no slash at the end: at its own name if it has one, once that name has its record."

  # Whoever asks for a name before it has a record can be told for 15 minutes that there is none, as that answer
  # is kept too. So what gets this address, such as tests that run at once, is only made after the record.
  depends_on = [aws_cloudfront_distribution.this, var.domain_reached]
}

# The zone's module makes these records. The first must not wait for the CDN, which waits for it.
output "domain_proof" {
  value = one([for c in aws_acm_certificate.this : {
    name  = one(c.domain_validation_options).resource_record_name
    type  = one(c.domain_validation_options).resource_record_type
    value = one(c.domain_validation_options).resource_record_value
  }])
  description = "The record that proves the certificate for the CDN's own name, or null without one."
}

output "domain_address" {
  value       = length(local.domain) == 0 ? null : { target = aws_cloudfront_distribution.this.domain_name, zone_id = aws_cloudfront_distribution.this.hosted_zone_id }
  description = "What the CDN's own name leads to, the host name that CloudFront gave it and that host's own zone, or null without one."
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
