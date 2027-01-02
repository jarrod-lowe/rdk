terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

data "aws_partition" "current" {}
data "aws_caller_identity" "current" {}

resource "aws_cloudwatch_log_group" "this" {
  name              = var.log_group_name
  retention_in_days = var.logs.keep_days
  tags              = local.classification_tag
}

data "aws_iam_policy_document" "assume_role" {
  statement {
    effect  = "Allow"
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["lambda.amazonaws.com"]
    }
  }
}

# The apply role may create a role only in this path and with this boundary, which has to
# allow whatever the policy below does.
resource "aws_iam_role" "this" {
  name                 = var.role_name
  path                 = var.role_path
  permissions_boundary = "arn:${data.aws_partition.current.partition}:iam::${data.aws_caller_identity.current.account_id}:policy/${var.role_boundary_name}"
  assume_role_policy   = data.aws_iam_policy_document.assume_role.json
  tags                 = local.classification_tag
}

# AWS has no resource for the numbers, so this is every number of the account. They are numbers only.
data "aws_iam_policy_document" "numbers" {
  statement {
    effect    = "Allow"
    actions   = ["cloudwatch:GetMetricStatistics"]
    resources = ["*"]
  }

  statement {
    effect    = "Allow"
    actions   = ["logs:CreateLogStream", "logs:PutLogEvents"]
    resources = ["${aws_cloudwatch_log_group.this.arn}:*"]
  }
}

resource "aws_iam_role_policy" "numbers" {
  name   = "numbers"
  role   = aws_iam_role.this.name
  policy = data.aws_iam_policy_document.numbers.json
}

# An alarm waits for 4.5 seconds.
resource "aws_lambda_function" "this" {
  function_name = var.name
  description   = "Made by rdk: reads the numbers of CDNs for their alarms"
  role          = aws_iam_role.this.arn
  tags          = local.classification_tag

  runtime       = "python3.15"
  architectures = ["arm64"]
  handler       = "cdn_numbers.handler"
  memory_size   = 256
  timeout       = 4

  # The zip holds cdn_numbers.py, which is beside it, and nothing else.
  filename         = "${path.module}/cdn_numbers.zip"
  source_code_hash = filebase64sha256("${path.module}/cdn_numbers.zip")

  logging_config {
    log_group  = aws_cloudwatch_log_group.this.name
    log_format = "JSON"
  }

  depends_on = [aws_iam_role_policy.numbers]
}

# CloudWatch may call it, for the alarms of this account.
resource "aws_lambda_permission" "alarms" {
  statement_id   = "rdk-alarms"
  action         = "lambda:InvokeFunction"
  function_name  = aws_lambda_function.this.function_name
  principal      = "lambda.datasource.cloudwatch.amazonaws.com"
  source_account = data.aws_caller_identity.current.account_id
}
