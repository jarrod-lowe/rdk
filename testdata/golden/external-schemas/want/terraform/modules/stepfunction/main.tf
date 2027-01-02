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
  # AWS takes only these characters in a tag's value, and up to 256 of them. A description that it
  # takes is the tag as it is. In any other, what it does not take is a space, and the end is cut.
  # If that leaves nothing, the tag is the name.
  purpose = can(regex("^[a-zA-Z0-9 _.:/=+@-]{0,256}$", var.description)) ? var.description : coalesce(
    trimspace(regex("^.{0,256}", trimspace(replace(var.description, "/[^a-zA-Z0-9_.:/=+@-]+/", " ")))),
    var.name,
  )

  # AWS cannot protect a step function from being deleted. The apply role does: it may delete only one
  # with this tag. The provider puts the project's own tags beside it.
  tags = merge({ Purpose = local.purpose }, var.deletion_protection ? {} : { "rdk:deletable" = "true" }, local.classification_tag)

  express = var.type == "express"

  # Its ARN, before it is there: what starts jobs can be a function that the steps call, and each would wait
  # for the other. A name is the only one in the account and Region.
  arn = join(":", ["arn", data.aws_partition.current.partition, "states", data.aws_region.current.region, data.aws_caller_identity.current.account_id, "stateMachine", var.name])

  # For events.tf. The ARN is the one made of the name. With the step function's own, its subscriber would wait for it. And a
  # step function that also sends to that bus waits for the bus's subscribers, its own among them: a cycle.
  events_to     = "the step function ${var.name}"
  events_target = { sort = "step_function", target = local.arn }
  events_allowed = [
    { actions = ["states:StartExecution"], resources = [local.arn] },
    { actions = ["sqs:SendMessage"], resources = aws_sqs_queue.undelivered[*].arn },
  ]
  events_retries = var.event_retries
  events_keys    = [] # a step function takes no key yet (B51)

  # What nobody says is rdk's: 1, 4, 16 and 60 minutes, or for an express job, which has only 5 minutes,
  # 1, 2 and 4 seconds.
  rdks = local.express ? { first = 1, times = 2, longest = 60, tries = 3 } : { first = 60, times = 4, longest = 3600, tries = 4 }
  # The entry direct_steps is for steps that call no function. rdk writes the rest of their Retry, as it depends on
  # what they use.
  given = { for f in concat(keys(var.function_arns), ["direct_steps"]) : f => {
    first   = coalesce(try(var.retries[f].first_wait_seconds, null), local.rdks.first)
    times   = coalesce(try(var.retries[f].times_longer, null), local.rdks.times)
    longest = coalesce(try(var.retries[f].longest_wait_seconds, null), local.rdks.longest)
    tries   = coalesce(try(var.retries[f].more_tries, null), local.rdks.tries)
  } }

  # The first entry that has an error is the one that counts. These are the errors for which AWS says to try
  # again: Lambda was briefly unavailable, or had too many calls.
  briefly = {
    ErrorEquals = [
      "Lambda.AWSLambdaException", "Lambda.ClientExecutionTimeoutException", "Lambda.SdkClientException",
      "Lambda.ServiceException", "Lambda.TooManyRequestsException",
    ]
    IntervalSeconds = local.express ? 1 : 2
    MaxAttempts     = local.express ? 3 : 6
    BackoffRate     = 2
    JitterStrategy  = "FULL"
  }
  any_error = { for f, r in local.given : f => merge(
    { ErrorEquals = ["States.ALL"], IntervalSeconds = r.first, MaxAttempts = r.tries },
    r.longest > r.first ? { BackoffRate = r.times, MaxDelaySeconds = r.longest } : { BackoffRate = 1 },
  ) }
  # Nobody answered in time: asking again would double the time that the author gave.
  unanswered = { ErrorEquals = ["States.HeartbeatTimeout", "States.Timeout"], MaxAttempts = 0 }
  retries = merge(
    { for f, r in local.any_error : f => jsonencode([local.briefly, r]) },
    { for f, r in local.any_error : "waiting:${f}" => jsonencode([local.unanswered, local.briefly, r]) },
    { direct_steps = jsonencode(local.any_error["direct_steps"]) },
  )

  # A step without a Retry of its own has the text "@rdk-retry@<which>@" in the place of one. After the split,
  # each part but the first starts with <which>@".
  # What a step does with AWS has an ARN with this partition in it, for which rdk writes "arn:@rdk-partition@:". The
  # project's name can be in what a step sends.
  parts = split("\"@rdk-retry@", replace(replace(jsonencode(var.definition), "@rdk-partition@", data.aws_partition.current.partition), "@rdk-project@", var.project))
  with_retries = join("", concat(
    [local.parts[0]],
    [for p in slice(local.parts, 1, length(local.parts)) : "${local.retries[regex("^[^@]*", p)]}${replace(p, "/^[^@]*@\"/", "")}"],
  ))

  # A step that uses a table, a queue or another thing has "@rdk-value@<which>@" in a text where a value of that
  # goes, and "@rdk-host@<which>@" for the host in an address. The ends of jsonencode's texts are quotes.
  # Where the author's own text has "@rdk-", rdk writes "@rdk-value@@". Nothing in what is put in is replaced again.
  values = merge(
    { "value@" = "@rdk-" },
    { for name, v in var.connection_values : "value@${name}" => v },
    { for name, v in var.connection_values : "host@${name}" => replace(v, "/^https://([^/]*).*$/", "$1") },
  )
  texts = split("@rdk-", local.with_retries)
  definition = join("", concat(
    [local.texts[0]],
    [for t in slice(local.texts, 1, length(local.texts)) : "${replace(jsonencode(local.values[regex("^[a-z]+@[^@]*", t)]), "/^\"|\"$/", "")}${replace(t, "/^[a-z]+@[^@]*@/", "")}"],
  ))
}

# AWS asks for both, so that no other account's step function and no other of this account can use the role:
# https://docs.aws.amazon.com/step-functions/latest/dg/procedure-create-iam-role.html
# For an express job AWS gives an ARN that does not have the step function's name, and with the name here it refuses
# each step (measured on 2027-01-01). So any step function of this account and Region can use an express one's role,
# if whoever makes it may pass that role on, as the deploy roles may for their own environment only.
data "aws_iam_policy_document" "assume_role" {
  statement {
    effect  = "Allow"
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["states.amazonaws.com"]
    }
    condition {
      test     = "StringEquals"
      variable = "aws:SourceAccount"
      values   = [data.aws_caller_identity.current.account_id]
    }
    condition {
      test     = "ArnLike"
      variable = "aws:SourceArn"
      values   = [local.express ? "${trimsuffix(local.arn, var.name)}*" : local.arn]
    }
  }
}

resource "aws_iam_role" "this" {
  name                 = var.role_name
  path                 = var.role_path
  permissions_boundary = "arn:${data.aws_partition.current.partition}:iam::${data.aws_caller_identity.current.account_id}:policy/${var.role_boundary_name}"
  assume_role_policy   = data.aws_iam_policy_document.assume_role.json
  tags                 = local.classification_tag
}

data "aws_iam_policy_document" "steps" {
  dynamic "statement" {
    for_each = length(var.function_arns) > 0 ? [1] : []
    content {
      actions = ["lambda:InvokeFunction"]
      # Without live too: a job keeps the steps that it started with, and one from before functions had versions calls
      # the function itself (DD-83).
      resources = flatten([for arn in values(var.function_arns) : [arn, trimsuffix(arn, ":live")]])
    }
  }

  # What the steps do with other things that the definition connects to.
  dynamic "statement" {
    for_each = var.policy_statements
    content {
      effect    = statement.value.effect
      actions   = statement.value.actions
      resources = statement.value.resources

      dynamic "condition" {
        for_each = statement.value.conditions
        content {
          test     = condition.value.test
          variable = condition.value.variable
          values   = condition.value.values
        }
      }
    }
  }

  # How AWS delivers logs for it. AWS has no resource to name for these:
  # https://docs.aws.amazon.com/step-functions/latest/dg/cw-logs.html
  dynamic "statement" {
    for_each = local.express ? [1] : []
    content {
      actions = [
        "logs:CreateLogDelivery", "logs:DeleteLogDelivery", "logs:DescribeLogGroups", "logs:DescribeResourcePolicies",
        "logs:GetLogDelivery", "logs:ListLogDeliveries", "logs:PutResourcePolicy", "logs:UpdateLogDelivery",
      ]
      resources = ["*"]
    }
  }
}

resource "aws_iam_role_policy" "steps" {
  count  = length(var.function_arns) > 0 || length(var.policy_statements) > 0 || local.express ? 1 : 0
  name   = "steps-${var.name}"
  role   = aws_iam_role.this.name
  policy = data.aws_iam_policy_document.steps.json
}

# Whole policies, by whose they are: an AI model's, and those that modules of the user's give, which rdk writes. The
# boundary allows of the latter only what an administrator approved.
resource "aws_iam_role_policy" "access" {
  for_each = var.access_policies
  name     = "access-${each.key}"
  role     = aws_iam_role.this.name
  policy   = each.value
}

# What the definition's extra_permissions say: the steps' use of things that rdk does not manage. The boundary allows
# it once an administrator has approved it.
resource "aws_iam_role_policy" "extra" {
  count  = var.extra_permissions == "" ? 0 : 1
  name   = "extra-${var.name}"
  role   = aws_iam_role.this.name
  policy = replace(replace(replace(var.extra_permissions, "@rdk-partition@", data.aws_partition.current.partition), "@rdk-project@", var.project), "@rdk-value@@", "@rdk-")
}

locals {
  # By the names of their roles, which come from the rule or the role. So another order of the list changes nothing.
  # EventBridge leaves the name of the default bus out of a rule's ARN.
  starters = { for key, s in var.starters : var.event_names["starter/${key}"] => {
    for sort, value in s : sort => replace(replace(replace(trimprefix(value, "default/"),
      "$${account}", data.aws_caller_identity.current.account_id),
      "$${region}", data.aws_region.current.region),
    "$${partition}", data.aws_partition.current.partition) if value != null
  } }
}

# What starts jobs from outside the project. Each has a role of its own, which nothing else can use.
data "aws_iam_policy_document" "starter_trust" {
  for_each = local.starters
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = contains(keys(each.value), "rule") ? "Service" : "AWS"
      identifiers = [try(each.value.role, "events.amazonaws.com")]
    }
    # EventBridge takes a role for the rules of every account, so this is what makes it the one rule.
    dynamic "condition" {
      for_each = contains(keys(each.value), "rule") ? {
        "aws:SourceArn"     = "arn:${data.aws_partition.current.partition}:events:${data.aws_region.current.region}:${data.aws_caller_identity.current.account_id}:rule/${each.value.rule}"
        "aws:SourceAccount" = data.aws_caller_identity.current.account_id
      } : {}
      content {
        test     = "StringEquals"
        variable = condition.key
        values   = [condition.value]
      }
    }
  }
}

resource "aws_iam_role" "starter" {
  for_each             = local.starters
  name                 = each.key
  path                 = var.role_path
  permissions_boundary = "arn:${data.aws_partition.current.partition}:iam::${data.aws_caller_identity.current.account_id}:policy/${var.role_boundary_name}"
  assume_role_policy   = data.aws_iam_policy_document.starter_trust[each.key].json
  tags                 = local.classification_tag
}

data "aws_iam_policy_document" "starter" {
  for_each = local.starters
  statement {
    # A rule cannot wait for the result of a short job, and a role can.
    actions   = concat(["states:StartExecution"], local.express && contains(keys(each.value), "role") ? ["states:StartSyncExecution"] : [])
    resources = [local.arn]
  }
}

resource "aws_iam_role_policy" "starter" {
  for_each = local.starters
  name     = "start"
  role     = aws_iam_role.starter[each.key].name
  policy   = data.aws_iam_policy_document.starter[each.key].json
}

# Only for express: AWS keeps no history of those jobs, so nothing else would say which step failed. That of
# a standard job says more.
resource "aws_cloudwatch_log_group" "this" {
  count             = local.express ? 1 : 0
  name              = var.log_group_name
  retention_in_days = var.logs.keep_days
  kms_key_id        = var.logs.encryption_key_arn
  tags              = var.logs.classification == null ? local.classification_tag : { "rdk:classification" = var.logs.classification }
}

resource "aws_sfn_state_machine" "this" {
  name     = var.name
  type     = local.express ? "EXPRESS" : "STANDARD"
  role_arn = aws_iam_role.this.arn

  # Nothing in it waits for anything to be made, so AWS checks the steps in the plan that a person reads. But the
  # address of an API, that of an AI model and the ARN of an event bus have an ID that AWS chooses: with one, AWS checks
  # the steps for the first time when the step function is made.
  definition = local.definition

  # Never what a job was given or what came of it.
  dynamic "logging_configuration" {
    for_each = aws_cloudwatch_log_group.this
    content {
      level                  = "ERROR"
      include_execution_data = false
      log_destination        = "${logging_configuration.value.arn}:*"
    }
  }

  tags = local.tags

  # The policies have the ARNs of what the steps use, a function's with live. So that is there before the first job, and
  # goes after the last. And what listens to the events of the steps is there before the first event.
  depends_on = [aws_iam_role_policy.steps, aws_iam_role_policy.access, aws_iam_role_policy.extra, aws_iam_role_policy.regions, var.listeners]
}

# AWS counts these apart. A job that someone stops is in neither. The ARN is the one made of the name: with one that
# is not known in the plan, the provider fails to change the alarm of a step function that is replaced (measured).
resource "aws_cloudwatch_metric_alarm" "failed" {
  alarm_name = var.failed_alarm_name
  alarm_description = join(" ", [
    "Within 5 minutes, ${var.alarm.failed == 1 ? "a job" : "${var.alarm.failed} jobs or more"} of the step function ${var.name} failed or ran out of time, after every try.",
    local.express ? "Its log group ${var.log_group_name} says which step it was." : "The Step Functions console says which step it was, and can carry on a failed job from there for 14 days (redrive).",
  ])

  metric_query {
    id          = "bad"
    label       = "Jobs that failed or ran out of time"
    expression  = "SUM([FILL(failed, 0), FILL(late, 0)])"
    return_data = true
  }

  dynamic "metric_query" {
    for_each = { failed = "ExecutionsFailed", late = "ExecutionsTimedOut" }
    content {
      id = metric_query.key
      metric {
        namespace   = "AWS/States"
        metric_name = metric_query.value
        dimensions  = { StateMachineArn = local.arn }
        stat        = "Sum"
        period      = 300
      }
    }
  }

  comparison_operator = "GreaterThanOrEqualToThreshold"
  threshold           = var.alarm.failed
  evaluation_periods  = 1
  treat_missing_data  = "notBreaching"

  actions_enabled = var.alarm.send
  alarm_actions   = var.alarm_topic == "" ? [] : [var.alarm_topic]
  ok_actions      = var.alarm_topic == "" ? [] : [var.alarm_topic]

  tags = local.no_data_tag
}
