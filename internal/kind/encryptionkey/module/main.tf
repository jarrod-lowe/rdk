terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

data "aws_caller_identity" "current" {}
data "aws_partition" "current" {}
data "aws_region" "current" {}

locals {
  rotates = var.rotation.rotate_every_days != "never"

  rules = sort(distinct(flatten(var.senders[*].rules)))
  roles = sort(distinct(flatten(var.senders[*].roles)))

  buses = [for name in sort(var.event_bus_names) : "arn:${data.aws_partition.current.partition}:events:${data.aws_region.current.region}:${data.aws_caller_identity.current.account_id}:event-busv2/${name}/*"]

  # AWS's usual policy: the account's own IAM policies say who may use and manage the key. Without it, a
  # mistake could lock everyone out of the key, administrators too. What the project's own roles may do is in
  # their policies, so the rest here is only for those that have none.
  by_account = [{
    Sid       = "AccountDecides"
    Effect    = "Allow"
    Principal = { AWS = "arn:${data.aws_partition.current.partition}:iam::${data.aws_caller_identity.current.account_id}:root" }
    Action    = "kms:*"
    Resource  = "*"
  }]

  # The distributions that serve a bucket's files can only read them.
  by_cdns = [for arns in [sort(var.cdn_arns)] : {
    Sid       = "ServeFiles"
    Effect    = "Allow"
    Principal = { Service = "cloudfront.amazonaws.com" }
    Action    = "kms:Decrypt"
    Resource  = "*"
    Condition = { StringEquals = { "aws:SourceArn" = arns } }
  } if length(arns) > 0]

  # What EventBridge needs to keep the events of a bus, as AWS writes it:
  # https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-custom-bus-encryption.html
  # It is for every bus of the project. When a bus leaves this key, EventBridge has to decrypt with it once more, and
  # without leave it refuses the change, and then to show what gets the events of the bus. A bus uses only its own key.
  by_buses = [for buses in [local.buses] : {
    Sid       = "KeepEvents"
    Effect    = "Allow"
    Principal = { Service = "events.amazonaws.com" }
    Action    = ["kms:Decrypt", "kms:Encrypt", "kms:GenerateDataKeyWithoutPlaintext", "kms:ReEncryptFrom", "kms:ReEncryptTo"]
    Resource  = "*"
    Condition = {
      StringEquals = { "aws:SourceAccount" = data.aws_caller_identity.current.account_id }
      ArnLike      = { "aws:SourceArn" = buses }
      StringLike   = { "kms:EncryptionContext:aws:events:event-busv2:arn" = buses }
    }
  } if length(buses) > 0]

  # What CloudWatch Logs needs to keep the lines of a log, as AWS writes it:
  # https://docs.aws.amazon.com/AmazonCloudWatch/latest/logs/encrypt-log-data-kms.html
  # It is for every log of the project's in this environment. The lines of one that leaves this key stay under it, and nobody
  # can read them without this. A log uses only its own key.
  # The name of this service ends as the partition's addresses do, in China too, unlike those of EventBridge and CloudFront.
  by_logs = [{
    Sid       = "KeepLogs"
    Effect    = "Allow"
    Principal = { Service = "logs.${data.aws_region.current.region}.${data.aws_partition.current.dns_suffix}" }
    Action    = ["kms:Decrypt", "kms:Describe*", "kms:Encrypt", "kms:GenerateDataKey*", "kms:ReEncrypt*"]
    Resource  = "*"
    Condition = { ArnLike = { "kms:EncryptionContext:aws:logs:arn" = "arn:${data.aws_partition.current.partition}:logs:${data.aws_region.current.region}:${data.aws_caller_identity.current.account_id}:log-group:${var.log_groups}" } }
  }]

  by_rules = [for rules in [local.rules] : {
    Sid       = "SendFromRules"
    Effect    = "Allow"
    Principal = { Service = "events.amazonaws.com" }
    Action    = ["kms:Decrypt", "kms:GenerateDataKey"]
    Resource  = "*"
    Condition = { ArnEquals = { "aws:SourceArn" = rules } }
  } if length(rules) > 0]

  by_roles = [for roles in [local.roles] : {
    Sid       = "SendFromRoles"
    Effect    = "Allow"
    Principal = { AWS = roles }
    Action    = ["kms:Decrypt", "kms:GenerateDataKey"]
    Resource  = "*"
    Condition = { StringEquals = { "kms:ViaService" = "sqs.${data.aws_region.current.region}.amazonaws.com" } }
  } if length(roles) > 0]
}

resource "aws_kms_key" "this" {
  description = var.description

  # The longest that AWS takes. The apply role may ask for no other.
  deletion_window_in_days = 30

  enable_key_rotation     = local.rotates
  rotation_period_in_days = local.rotates ? tonumber(var.rotation.rotate_every_days) : null

  # KMS cannot protect a key from being deleted. The apply role does: it may delete only a key with this
  # tag. The provider puts the project's own tags beside it.
  tags = merge(var.deletion_protection ? {} : { "rdk:deletable" = "true" }, local.classification_tag)

  # An administrator turns the key off and on, and a deployment leaves that as it is. The policy is the
  # resource below.
  lifecycle {
    ignore_changes = [is_enabled, policy]
  }
}

resource "aws_kms_alias" "this" {
  name          = "alias/${var.name}"
  target_key_id = aws_kms_key.this.key_id
}

# Not an argument of the key: the policy names a CDN, which reads a bucket, which uses the key.
resource "aws_kms_key_policy" "this" {
  key_id = aws_kms_key.this.key_id
  policy = jsonencode({
    Version   = "2012-10-17"
    Statement = concat(local.by_account, local.by_cdns, local.by_buses, local.by_logs, local.by_rules, local.by_roles)
  })
}
