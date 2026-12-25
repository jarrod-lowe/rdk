terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

# One connection's permission: a statement in the function's own policy that lets
# an AWS service call the function, for one source. rdk makes it, and not the
# module that owns the source, so that every permission on the function is made
# in one way and named for who asked.
resource "aws_lambda_permission" "this" {
  statement_id   = "rdk-${var.consumer}"
  action         = "lambda:InvokeFunction"
  function_name  = var.function_arn
  principal      = var.service
  source_arn     = var.source_arn
  source_account = var.source_account
}
