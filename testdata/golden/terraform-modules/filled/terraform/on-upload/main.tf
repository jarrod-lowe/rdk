terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

resource "aws_s3_bucket_notification" "this" {
  bucket = var.bucket
  lambda_function {
    lambda_function_arn = var.thumbnailer.function_arn
    events              = ["s3:ObjectCreated:*"]
    filter_prefix       = var.prefix
  }
}
