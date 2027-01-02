# The same tests once more, for new versions of functions (DD-86). Only the pipeline starts these, during a rollout, and they
# call the APIs of the project at the stage canary, which has the newest version. They are another function, so that the
# alarm counts none of their runs: a good run on a new version would hide a failure for everybody else.
#
# There is nothing of this for tests that call no API of the project.

variable "canary_apis" {
  type = map(object({
    execution_arn = string
    url           = string
  }))
  default     = {}
  nullable    = false
  description = "The APIs of this project that the tests call, by the environment variable that the tests get the address in: how the ARN of each call starts, and the address of the stage canary."
}

variable "canary_name" {
  type        = string
  default     = "none"
  description = "Name of the function that runs the tests on new versions, as chosen by the naming policy."
}

variable "canary_role_name" {
  type        = string
  default     = "none"
  description = "Name of that function's role, as chosen by the naming policy."
}

variable "canary_log_group_name" {
  type        = string
  default     = "none"
  description = "Name of that function's log group, as chosen by the naming policy."
}

variable "canary_starter_name" {
  type        = string
  default     = "none"
  description = "Name of the role with which the pipeline starts that function, as chosen by the naming policy."
}

variable "repository" {
  type = object({
    owner    = string
    owner_id = string
    name     = string
    id       = string
  })
  default     = null
  description = "The GitHub repository whose pipeline starts the tests on new versions, with GitHub's ids."
}

locals {
  canary     = length(var.canary_apis) > 0 ? 1 : 0
  canary_arn = "arn:${data.aws_partition.current.partition}:lambda:${data.aws_region.current.region}:${local.account}:function:${var.canary_name}"

  # The same calls at the other stage of these APIs. What is about something else, such as a test login, is the same.
  canary_statements = [for s in var.policy_statements : {
    effect  = s.effect
    actions = s.actions
    resources = [for r in s.resources : coalesce(one([
      for a in values(var.canary_apis) : "${a.execution_arn}/canary/${trimprefix(r, "${a.execution_arn}/$default/")}" if startswith(r, "${a.execution_arn}/$default/")
    ]), r)]
  }]

  # As for the tests after a deployment: AWS can refuse a call that was allowed a moment ago, and the tests then
  # try for up to two minutes. They need that time beside their own.
  canary_timeout_seconds = local.timeout_seconds + 120

  github = "token.actions.githubusercontent.com"
}

resource "aws_cloudwatch_log_group" "canary" {
  count = local.canary

  name              = var.canary_log_group_name
  retention_in_days = var.logs.keep_days
  kms_key_id        = var.logs.encryption_key_arn
  tags              = var.logs.classification == null ? local.classification_tag : { "rdk:classification" = var.logs.classification }
}

data "aws_iam_policy_document" "assume_canary_role" {
  count = local.canary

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
      values   = [local.canary_arn, "${local.canary_arn}:*"]
    }
  }
}

resource "aws_iam_role" "canary" {
  count = local.canary

  name                 = var.canary_role_name
  path                 = var.role_path
  permissions_boundary = "arn:${data.aws_partition.current.partition}:iam::${local.account}:policy/${var.role_boundary_name}"
  assume_role_policy   = data.aws_iam_policy_document.assume_canary_role[0].json
  tags                 = local.classification_tag
}

data "aws_iam_policy_document" "canary_log" {
  count = local.canary

  statement {
    actions   = ["logs:CreateLogStream", "logs:PutLogEvents"]
    resources = ["${aws_cloudwatch_log_group.canary[0].arn}:*"]
  }
}

resource "aws_iam_role_policy" "canary_log" {
  count = local.canary

  name   = "log"
  role   = aws_iam_role.canary[0].name
  policy = data.aws_iam_policy_document.canary_log[0].json
}

data "aws_iam_policy_document" "canary_connections" {
  count = local.canary

  dynamic "statement" {
    for_each = local.canary_statements
    content {
      effect    = statement.value.effect
      actions   = statement.value.actions
      resources = statement.value.resources
    }
  }
}

resource "aws_iam_role_policy" "canary_connections" {
  count = length(var.policy_statements) > 0 ? local.canary : 0

  name   = "connections"
  role   = aws_iam_role.canary[0].name
  policy = data.aws_iam_policy_document.canary_connections[0].json
}

resource "aws_iam_role_policy" "canary_regions" {
  count = var.regions == null ? 0 : local.canary

  name   = "regions"
  role   = aws_iam_role.canary[0].name
  policy = aws_iam_role_policy.regions[0].policy
}

# It has no RDK_SCHEDULED_TESTS, as the pipeline waits for its result just after a deployment.
resource "aws_lambda_function" "canary" {
  count = local.canary

  function_name = var.canary_name
  description   = "The tests ${var.tests}, for new versions of functions. Only the pipeline starts it."
  role          = aws_iam_role.canary[0].arn
  tags          = local.classification_tag

  runtime       = "provided.al2023"
  architectures = ["arm64"]
  handler       = "bootstrap"

  filename         = var.zip_path
  source_code_hash = filebase64sha256(var.zip_path)

  memory_size = 256
  timeout     = local.canary_timeout_seconds

  logging_config {
    log_group  = aws_cloudwatch_log_group.canary[0].name
    log_format = "Text"
  }

  environment {
    variables = merge(var.values, { for name, api in var.canary_apis : name => api.url }, {
      RDK_DEPLOY_TESTS     = "yes"
      RDK_ENVIRONMENT      = var.environment.name
      RDK_ENVIRONMENT_TYPE = var.environment.type
    })
  }

  depends_on = [
    aws_cloudwatch_log_group.canary,
    aws_iam_role_policy.canary_log,
    aws_iam_role_policy.canary_connections,
    aws_iam_role_policy.canary_regions,
  ]
}

# The deploy role may start no function, or it could read what any of them answers. So the pipeline starts these tests with
# a role that can do nothing else. Only the job of this repository that deploys this environment, on main, can have it:
# the subject has the ids of the owner and the repository, and the GitHub environment.
data "aws_iam_policy_document" "assume_canary_starter" {
  count = local.canary

  statement {
    effect  = "Allow"
    actions = ["sts:AssumeRoleWithWebIdentity"]
    principals {
      type        = "Federated"
      identifiers = ["arn:${data.aws_partition.current.partition}:iam::${local.account}:oidc-provider/${local.github}"]
    }
    condition {
      test     = "StringEquals"
      variable = "${local.github}:aud"
      values   = ["sts.amazonaws.com"]
    }
    condition {
      test     = "StringEquals"
      variable = "${local.github}:sub"
      values   = ["repo:${var.repository.owner}@${var.repository.owner_id}/${var.repository.name}@${var.repository.id}:environment:${var.environment.name}"]
    }
    condition {
      test     = "StringEquals"
      variable = "${local.github}:ref"
      values   = ["refs/heads/main"]
    }
    condition {
      test     = "StringEquals"
      variable = "${local.github}:repository_id"
      values   = [var.repository.id]
    }
  }
}

resource "aws_iam_role" "canary_starter" {
  count = local.canary

  name                 = var.canary_starter_name
  path                 = var.role_path
  permissions_boundary = "arn:${data.aws_partition.current.partition}:iam::${local.account}:policy/${var.role_boundary_name}"
  assume_role_policy   = data.aws_iam_policy_document.assume_canary_starter[0].json
  max_session_duration = 3600
  tags                 = local.classification_tag
}

data "aws_iam_policy_document" "canary_start" {
  count = local.canary

  statement {
    actions   = ["lambda:InvokeFunction"]
    resources = [local.canary_arn]
  }
}

resource "aws_iam_role_policy" "canary_start" {
  count = local.canary

  name   = "start"
  role   = aws_iam_role.canary_starter[0].name
  policy = data.aws_iam_policy_document.canary_start[0].json
}
