terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

data "aws_iam_policy_document" "trust" {
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["lambda.amazonaws.com"]
    }
  }
}

resource "aws_iam_role" "this" {
  name                 = var.rdk.name
  path                 = var.rdk.role_path
  permissions_boundary = var.rdk.permissions_boundary_arn
  assume_role_policy   = data.aws_iam_policy_document.trust.json
  description          = "${var.upload_source} for ${var.days} days"
}

data "aws_iam_policy_document" "photos" {
  dynamic "statement" {
    for_each = var.photos.policy_statements
    content {
      effect    = statement.value.effect
      actions   = statement.value.actions
      resources = statement.value.resources
    }
  }
}

resource "aws_iam_role_policy" "photos" {
  name   = "photos"
  role   = aws_iam_role.this.name
  policy = data.aws_iam_policy_document.photos.json
}

resource "aws_cloudwatch_log_group" "this" {
  name              = "${var.rdk.log_group_name}-runs"
  retention_in_days = var.days
}
