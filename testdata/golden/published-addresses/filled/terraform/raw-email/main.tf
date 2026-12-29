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
}

resource "aws_lambda_function" "this" {
  function_name = var.rdk.name
  role          = aws_iam_role.this.arn
  runtime       = "python3.13"
  handler       = "main.handler"
  filename      = "${path.module}/raw-email.zip"
}

resource "aws_lambda_function_url" "this" {
  function_name      = aws_lambda_function.this.function_name
  authorization_type = "AWS_IAM"
}
