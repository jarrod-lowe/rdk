terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

locals {
  free = var.plan == "free"

  # AWS takes only letters, digits, spaces and + - = . _ : / @ in a tag's value, and up to 256
  # characters. A description that it takes is the tag as it is. In any other, what it does not
  # take is a space, and the end is cut. If that leaves nothing, the tag is the function's name.
  # The count is in a pattern because substr counts some letters together.
  purpose = can(regex("^[\\p{L}\\p{Z}\\p{N}_.:/=+@-]{0,256}$", var.description)) ? var.description : coalesce(
    trimspace(regex("^.{0,256}", trimspace(replace(var.description, "/[^\\p{L}\\p{N}_.:/=+@-]+/", " ")))),
    var.function_name,
  )

  # What CloudFront's list shows: the start of the description, in at most 128 bytes, which is 172
  # characters of base64 with one byte more. Terraform cannot count bytes itself.
  one_line = replace(var.description, "/\\s+/", " ")
  starts   = [for n in range(128, 31, -1) : regex("^.{0,${n}}", local.one_line)]
  comment  = [for s in local.starts : s if length(base64encode("${s}-")) <= 172][0]
}

# The bucket is closed. This signs each request of the CDN's, and the bucket's policy lets in what
# this CDN has signed.
#
# The apply role may make and delete these, and not change one, as AWS cannot hold that to a
# project. So nothing here may ever change in place. All but the name is fixed, and a definition with
# a new name is another module, with parts of its own.
#
# This and the function have fixed names, and AWS refuses a second of the same name. So neither has
# create_before_destroy: one whose creation failed halfway goes before it is made again. The CDN does
# not use it yet then, as it waits for both.
resource "aws_cloudfront_origin_access_control" "this" {
  name                              = var.access_name
  description                       = "Made by rdk"
  origin_access_control_origin_type = "s3"
  signing_behavior                  = "always"
  signing_protocol                  = "sigv4"
}

resource "aws_cloudfront_function" "this" {
  name    = var.function_name
  runtime = "cloudfront-js-2.0"
  publish = true
  code    = "const startPage = ${var.unknown_paths == "start-page"};\n${file("${path.module}/paths.js")}"

  tags = {
    Purpose = local.purpose
  }
}

# The Free plan has to have a firewall, and it costs nothing there. It stops an address that asks
# for a lot, as S3 charges for each file that is not in the CDN's cache, and for each that does
# not exist.
resource "aws_wafv2_web_acl" "this" {
  count = local.free ? 1 : 0
  # A firewall for CloudFront is always here, whatever the project's Region. It holds settings only.
  region = "us-east-1"
  # The provider adds 26 characters, as there are two for a moment when one is made again.
  name_prefix = "${var.firewall_name}-"
  scope       = "CLOUDFRONT"

  default_action {
    allow {}
  }

  rule {
    name     = "requests-per-address"
    priority = 0

    action {
      block {}
    }

    statement {
      rate_based_statement {
        limit                 = var.requests_per_address
        aggregate_key_type    = "IP"
        evaluation_window_sec = 300
      }
    }

    visibility_config {
      cloudwatch_metrics_enabled = true
      metric_name                = "requests-per-address"
      sampled_requests_enabled   = false
    }
  }

  # The samples would show visitors' addresses.
  visibility_config {
    cloudwatch_metrics_enabled = true
    metric_name                = "all"
    sampled_requests_enabled   = false
  }

  tags = {
    Purpose = local.purpose
  }

  # So that the CDN has let go of it, or has its new one, before it is deleted.
  lifecycle {
    create_before_destroy = true
  }
}

# A change of anything here is in place. Only the end of the definition deletes this, and with it
# the address, for good.
resource "aws_cloudfront_distribution" "this" {
  enabled             = true
  comment             = local.comment
  default_root_object = "index.html"
  http_version        = "http2and3"
  is_ipv6_enabled     = true
  price_class         = "PriceClass_All"
  web_acl_id          = one(aws_wafv2_web_acl.this[*].arn)

  origin {
    origin_id                = "bucket"
    domain_name              = var.bucket_domain_name
    origin_access_control_id = aws_cloudfront_origin_access_control.this.id
  }

  default_cache_behavior {
    target_origin_id       = "bucket"
    viewer_protocol_policy = "redirect-to-https"
    allowed_methods        = ["GET", "HEAD"]
    cached_methods         = ["GET", "HEAD"]
    compress               = true

    # Both are AWS's own: CachingOptimized, which goes by what each file says of itself, and
    # SecurityHeadersPolicy. The Free plan takes no others.
    cache_policy_id            = "658327ea-f89d-4fab-a63d-7e88639e58f6"
    response_headers_policy_id = "67f7725c-6f97-4210-82d7-5512b31e9d03"

    function_association {
      event_type   = "viewer-request"
      function_arn = aws_cloudfront_function.this.arn
    }
  }

  restrictions {
    geo_restriction {
      restriction_type = "none"
    }
  }

  viewer_certificate {
    cloudfront_default_certificate = true
  }

  # CloudFront cannot protect a CDN from being deleted. The apply role does: it may delete only one
  # with this tag. The provider puts the project's own tags beside it.
  tags = merge({ Purpose = local.purpose }, var.deletion_protection ? {} : { "rdk:deletable" = "true" })
}

# When a Free plan has ended, CloudFront still counts the CDN as on it for a while (about 12 seconds when
# it was measured), and does not let go of the firewall. Terraform cannot try again, so it waits here:
# this ends after the plan, and before the CDN changes. When the whole CDN goes, Terraform does not run
# this, and need not, as CloudFront takes some minutes to turn a CDN off first.
resource "terraform_data" "plan_ended" {
  count = local.free ? 1 : 0

  triggers_replace = [aws_cloudfront_distribution.this.arn, aws_wafv2_web_acl.this[0].arn]

  provisioner "local-exec" {
    when    = destroy
    command = "sleep 60"
  }
}

# What is on the Free plan. While it is, AWS does not let go of the firewall or the CDN, so this is
# made last, and ends first. With no approval_mode a Free plan starts at once.
resource "aws_pricingplanmanager_subscription" "this" {
  count       = local.free ? 1 : 0
  plan_family = "CloudFront"
  plan_tier   = "FREE"

  resource_arns = [aws_cloudfront_distribution.this.arn, aws_wafv2_web_acl.this[0].arn]

  # The apply role may not change what is on a plan. Another CDN or firewall gets a new one.
  lifecycle {
    replace_triggered_by = [aws_cloudfront_distribution.this.arn, aws_wafv2_web_acl.this[0].arn]
  }

  depends_on = [terraform_data.plan_ended]
}

# CloudFront's numbers are only in us-east-1, and an alarm sees its own Region only. So AWS asks rdk's
# function for the number, once a minute (DD-65). It takes no expression that is a LAMBDA alone. The 5
# minutes are the function's, which also waits for numbers that come late.
#
# If the function does not answer, the alarm has no data, whatever treat_missing_data says. Then
# nobody watches the CDN, so that sends a message too.
resource "aws_cloudwatch_metric_alarm" "errors" {
  alarm_name = var.errors_alarm_name
  alarm_description = join(" ", [
    "The CDN ${aws_cloudfront_distribution.this.id} (${aws_cloudfront_distribution.this.domain_name}) gave answers in the 500s${var.alarm.errors == 1 ? "" : ", ${var.alarm.errors} or more"} within 5 minutes.",
    "See its monitoring in the CloudFront console.",
    "INSUFFICIENT_DATA means that nothing watches the CDN, as the function ${var.helper_function} does not answer: see the function's log.",
  ])

  metric_query {
    id          = "errors"
    label       = "Answers in the 500s within 5 minutes"
    expression  = "FIRST(LAMBDA('${var.helper_function}', '${aws_cloudfront_distribution.this.id}'))"
    period      = 60
    return_data = true
  }

  comparison_operator = "GreaterThanOrEqualToThreshold"
  threshold           = var.alarm.errors
  evaluation_periods  = 1
  treat_missing_data  = "notBreaching"

  actions_enabled           = var.alarm.send
  alarm_actions             = var.alarm_topic == "" ? [] : [var.alarm_topic]
  ok_actions                = var.alarm_topic == "" ? [] : [var.alarm_topic]
  insufficient_data_actions = var.alarm_topic == "" ? [] : [var.alarm_topic]
}
