terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

data "aws_region" "current" {}
data "aws_partition" "current" {}
data "aws_caller_identity" "current" {}

locals {
  account = data.aws_caller_identity.current.account_id

  # A login can have to wait for another run that logs in, and for Cognito to know its new secret.
  timeout_seconds = var.logs_in ? 480 : 120

  # How often, as text such as "5 minutes" or "1 hour", and in minutes.
  every   = var.logs_in ? var.schedule.every_with_login : var.schedule.every
  minutes = tonumber(split(" ", local.every)[0]) * (startswith(split(" ", local.every)[1], "hour") ? 60 : 1)

  # So long without a run that passed means that this many in a row failed: the time that they take, and for
  # the last one the longest that it can run, with two minutes for a late start and for numbers that come late.
  window_seconds = var.alarm.failures_in_a_row * local.minutes * 60 + local.timeout_seconds + 120

  # Not the function's own attribute, as the role comes before the function.
  function_arn = "arn:${data.aws_partition.current.partition}:lambda:${data.aws_region.current.region}:${local.account}:function:${var.name}"

  # AWS takes only these characters in a tag's value, and up to 256 of them. A description that it
  # takes is the tag as it is. In any other, what it does not take is a space, and the end is cut.
  # If that leaves nothing, the tag is the name.
  purpose = can(regex("^[a-zA-Z0-9 _.:/=+@-]{0,256}$", var.description)) ? var.description : coalesce(
    trimspace(regex("^.{0,256}", trimspace(replace(var.description, "/[^a-zA-Z0-9_.:/=+@-]+/", " ")))),
    var.tests,
  )
}

resource "aws_cloudwatch_log_group" "this" {
  name              = var.log_group_name
  retention_in_days = var.logs.keep_days
  kms_key_id        = var.logs.encryption_key_arn
  tags              = var.logs.classification == null ? local.classification_tag : { "rdk:classification" = var.logs.classification }
}

# Only Lambda, and only for this function in this account. AWS does not document that Lambda says for which one it
# asks. It does, for the first run of a new function and for later ones (measured on 2027-01-01).
data "aws_iam_policy_document" "assume_role" {
  statement {
    effect  = "Allow"
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["lambda.amazonaws.com"]
    }
    condition {
      test     = "StringEquals"
      variable = "aws:SourceAccount"
      values   = [local.account]
    }
    condition {
      test     = "ArnLike"
      variable = "aws:SourceArn"
      values   = [local.function_arn, "${local.function_arn}:*"]
    }
  }
}

# The apply role may create a role only in this path and with this boundary.
resource "aws_iam_role" "this" {
  name                 = var.role_name
  path                 = var.role_path
  permissions_boundary = "arn:${data.aws_partition.current.partition}:iam::${data.aws_caller_identity.current.account_id}:policy/${var.role_boundary_name}"
  assume_role_policy   = data.aws_iam_policy_document.assume_role.json
  tags                 = local.classification_tag
}

# Its own log, and no other.
data "aws_iam_policy_document" "log" {
  statement {
    actions   = ["logs:CreateLogStream", "logs:PutLogEvents"]
    resources = ["${aws_cloudwatch_log_group.this.arn}:*"]
  }
}

resource "aws_iam_role_policy" "log" {
  name   = "log"
  role   = aws_iam_role.this.name
  policy = data.aws_iam_policy_document.log.json
}

# The calls that the definition names, as a function gets them.
data "aws_iam_policy_document" "connections" {
  dynamic "statement" {
    for_each = var.policy_statements
    content {
      effect    = statement.value.effect
      actions   = statement.value.actions
      resources = statement.value.resources
    }
  }
}

# Tests that make only calls which are open to anyone need no leave, and AWS takes no empty policy.
resource "aws_iam_role_policy" "connections" {
  count  = length(var.policy_statements) > 0 ? 1 : 0
  name   = "connections"
  role   = aws_iam_role.this.name
  policy = data.aws_iam_policy_document.connections.json
}

resource "aws_lambda_function" "this" {
  function_name = var.name
  description   = var.description
  role          = aws_iam_role.this.arn
  tags          = local.classification_tag

  runtime       = "provided.al2023"
  architectures = ["arm64"]
  handler       = "bootstrap"

  filename         = var.zip_path
  source_code_hash = filebase64sha256(var.zip_path)

  memory_size = 256
  timeout     = local.timeout_seconds

  # As text, as that is what the tests print.
  logging_config {
    log_group  = aws_cloudwatch_log_group.this.name
    log_format = "Text"
  }

  # The same that rdk-managed/pipeline/deploy-tests.sh sets, and one that says that nobody waits for the
  # result. No connection gives any of these names.
  environment {
    variables = merge(var.values, {
      RDK_DEPLOY_TESTS     = "yes"
      RDK_SCHEDULED_TESTS  = "yes"
      RDK_ENVIRONMENT      = var.environment.name
      RDK_ENVIRONMENT_TYPE = var.environment.type
    })
  }

  # The log group first, or Lambda creates its own, without our retention, on the first run. And the
  # leave that the first run needs.
  depends_on = [
    aws_cloudwatch_log_group.this,
    aws_iam_role_policy.log,
    aws_iam_role_policy.connections,
    aws_iam_role_policy.regions,
  ]
}

# A run that failed is the answer. Lambda would try it twice more by itself, and count three failures. Nor is
# a run that could not start at once worth more than a minute's wait, as the next one is soon.
resource "aws_lambda_function_event_invoke_config" "this" {
  function_name                = aws_lambda_function.this.function_name
  maximum_retry_attempts       = 0
  maximum_event_age_in_seconds = 60
}

# Only a group can have tags, so the schedule has one of its own.
resource "aws_scheduler_schedule_group" "this" {
  name = var.schedule_group_name

  tags = merge({
    Purpose = local.purpose
  }, local.classification_tag)
}

# AWS wants the ARN of the group here, and not that of a schedule. So nobody else's schedule can use the role.
data "aws_iam_policy_document" "assume_scheduler_role" {
  statement {
    effect  = "Allow"
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["scheduler.amazonaws.com"]
    }
    condition {
      test     = "StringEquals"
      variable = "aws:SourceAccount"
      values   = [local.account]
    }
    condition {
      test     = "StringEquals"
      variable = "aws:SourceArn"
      values   = [aws_scheduler_schedule_group.this.arn]
    }
  }
}

resource "aws_iam_role" "scheduler" {
  name                 = var.scheduler_role_name
  path                 = var.role_path
  permissions_boundary = "arn:${data.aws_partition.current.partition}:iam::${data.aws_caller_identity.current.account_id}:policy/${var.role_boundary_name}"
  assume_role_policy   = data.aws_iam_policy_document.assume_scheduler_role.json
  tags                 = local.classification_tag
}

# The ARN is not the function's own attribute: Terraform would read this again whenever the function changes, and the
# plan would list the policy as changed.
data "aws_iam_policy_document" "start" {
  statement {
    actions   = ["lambda:InvokeFunction"]
    resources = [local.function_arn]
  }
}

resource "aws_iam_role_policy" "start" {
  name   = "start"
  role   = aws_iam_role.scheduler.name
  policy = data.aws_iam_policy_document.start.json
}

resource "aws_scheduler_schedule" "this" {
  name       = var.schedule_name
  group_name = aws_scheduler_schedule_group.this.name
  # The provider takes up to 512 bytes here. 680 is 510 of them in base64: Terraform counts only characters.
  description = length(base64encode(var.description)) <= 680 ? var.description : local.purpose
  state       = "ENABLED"

  # A rate counts from when the schedule is made, so the first run is at once. In minutes, as there are
  # always several and AWS then has one way to write it.
  schedule_expression = "rate(${local.minutes} minutes)"

  flexible_time_window {
    mode = "OFF"
  }

  target {
    arn      = aws_lambda_function.this.arn
    role_arn = aws_iam_role.scheduler.arn

    # A late run is worth nothing. 60 seconds is the least that AWS takes.
    retry_policy {
      maximum_event_age_in_seconds = 60
      maximum_retry_attempts       = 1
    }
  }

  # The first run is at once, and needs all of it.
  depends_on = [
    aws_iam_role_policy.start,
    aws_lambda_function_event_invoke_config.this,
  ]
}

# It counts the runs that passed, and not those that failed: so it is over with the first that does, and it
# does not take for good what never ran. Without any run it has no number, and says INSUFFICIENT_DATA. That
# sends too. To take it for a failure would send a false alarm before the first run in each new environment.
# In such an environment there are soon a few runs, but too few to tell. They count as fine, or the first one
# that fails would set it off by itself. Later the time that it looks at always has enough.
resource "aws_cloudwatch_metric_alarm" "failures" {
  alarm_name = var.failures_alarm_name
  alarm_description = join(" ", [
    "No run of the scheduled tests ${var.tests} passed in ${local.window_seconds / 60} minutes, which is ${var.alarm.failures_in_a_row == 1 ? "one failure" : "${var.alarm.failures_in_a_row} failures in a row"}: they run every ${local.every}.",
    "See their log, ${var.log_group_name}, for what is wrong.",
    "INSUFFICIENT_DATA means that the tests do not run at all, so nobody knows if all is well:",
    "see whether the schedule ${var.schedule_name} is there and enabled, and whether the role ${var.scheduler_role_name} may start the function ${var.name}. A deployment puts all of them right.",
  ])
  tags = local.no_data_tag

  comparison_operator = "LessThanThreshold"
  threshold           = 1
  evaluation_periods  = 1
  treat_missing_data  = "missing"

  metric_query {
    id          = "passed"
    label       = "Runs that passed, or 1 if there were fewer than ${var.alarm.failures_in_a_row} runs"
    expression  = "IF(runs < ${var.alarm.failures_in_a_row}, 1, runs - failures)"
    return_data = true
  }

  metric_query {
    id = "runs"
    metric {
      namespace   = "AWS/Lambda"
      metric_name = "Invocations"
      dimensions  = { FunctionName = aws_lambda_function.this.function_name }
      stat        = "Sum"
      period      = local.window_seconds
    }
  }

  metric_query {
    id = "failures"
    metric {
      namespace   = "AWS/Lambda"
      metric_name = "Errors"
      dimensions  = { FunctionName = aws_lambda_function.this.function_name }
      stat        = "Sum"
      period      = local.window_seconds
    }
  }

  actions_enabled           = var.alarm.send
  alarm_actions             = var.alarm_topic == "" ? [] : [var.alarm_topic]
  ok_actions                = var.alarm_topic == "" ? [] : [var.alarm_topic]
  insufficient_data_actions = var.alarm_topic == "" ? [] : [var.alarm_topic]

  # AWS has no longer period for an alarm. rdk apply has refused the policy already.
  lifecycle {
    precondition {
      condition     = local.window_seconds <= 86400
      error_message = "The alarm would have to look back more than a day. Have the tests run more often, or lower failures_in_a_row."
    }
  }
}
