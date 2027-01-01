terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

locals {
  source_is_arn    = can(regex("^arn:aws[a-z-]*:[a-z0-9-]+:[a-z0-9-]*:([0-9]{12})?:[^[:cntrl:]]+$", var.source_arn))
  source_has_owner = var.source_account != null || !can(regex("^arn:[^:]*:[^:]*:[^:]*::", var.source_arn))
  account_is_valid = var.source_account == null || can(regex("^[0-9]{12}$", var.source_account))
  source_is_safe   = local.source_is_arn && local.source_has_owner && local.account_is_valid

  # The preconditions below refuse an unsafe source. The other ARN is the source of
  # nothing, and is never applied. It is there because the provider refuses a
  # malformed ARN even when it destroys, and so that nothing here is ever null.
  source_arn     = local.source_is_safe ? var.source_arn : "arn:aws:events:us-east-1:000000000000:rule/refused"
  source_account = local.source_is_safe ? var.source_account : null
}

# One connection's permission: a statement in the function's own policy that lets
# an AWS service call the function, for one source. rdk makes it, and not the
# module that owns the source, so that every permission on the function is made
# in one way and named for who asked.
resource "aws_lambda_permission" "live" {
  # The provider ends the id with 26 characters that are new each time, so that a new
  # permission can exist beside the one it replaces. Terraform makes the new one
  # first if anything that waits for this has create_before_destroy, and Lambda
  # refuses a second statement with the same id. An id has at most 100 characters.
  statement_id_prefix = "rdk-${var.consumer}-"
  action              = "lambda:InvokeFunction"
  # Apart, as the provider reads them back so: with both in the name, each apply would replace it.
  function_name  = trimsuffix(var.function_arn, ":live")
  qualifier      = "live"
  principal      = var.service
  source_arn     = local.source_arn
  source_account = local.source_account

  # Without a source, or with one that names no account, the service could call the
  # function for anyone's resource, in any account. A null here is not an error to
  # AWS: it makes a permission with no such condition. So each is refused. A * after
  # the account cannot widen it, because AWS compares an ARN part by part.
  #
  # These are here and not on the variables, because Terraform also checks a
  # variable when it destroys: a deployment that a bad source stopped half way
  # could then not be removed. Terraform checks these before it makes the
  # permission, in the plan or, if the source is not known by then, in the apply.
  lifecycle {
    precondition {
      condition     = local.source_is_arn
      error_message = "The source of a connection to a function must be the ARN of what calls it, and it is null, empty or something else. The module must make its source in every environment: where the function should not be called, turn the source off (a rule or a schedule has a state) and do not leave it out."
    }

    precondition {
      condition     = local.source_has_owner
      error_message = "The source's ARN names no account, so the service could call the function for a resource in any account. Give an ARN that names one."
    }

    precondition {
      condition     = local.account_is_valid
      error_message = "The source's account must be 12 digits."
    }
  }
}

# The same for the function itself, as it was before functions had versions (DD-83). A permission for the one is none
# for the other. When what calls the function changes to live, AWS can go on calling the function for some seconds
# (measured with API Gateway). It is for the same source, so it lets nobody else in. It can go in a later release, once
# every project has been upgraded.
resource "aws_lambda_permission" "this" {
  statement_id_prefix = "rdk-${var.consumer}-"
  action              = "lambda:InvokeFunction"
  function_name       = trimsuffix(var.function_arn, ":live")
  principal           = var.service
  source_arn          = local.source_arn
  source_account      = local.source_account

  # So the preconditions there are for this one too: if one fails, neither is made.
  depends_on = [aws_lambda_permission.live]
}
