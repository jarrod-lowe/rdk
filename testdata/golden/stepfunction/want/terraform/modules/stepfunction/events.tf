# The events that this gets from event buses (DD-64): the role with which EventBridge delivers them, a queue for
# the records of those that it could not deliver, and two alarms. All of it is only there while a definition connects
# this to a bus. The subscribers themselves are in subscriber/, and the root module makes them one after another.
#
# This file is the same for a queue and for a step function. The module beside it has what is not:
# - local.events_to, what gets them in words, such as "the queue demo-dev-reviews";
# - local.events_target, its ARN as target, and its sort, which is queue or step_function;
# - local.events_allowed, what the role may do, as statements with actions and resources;
# - local.events_keys, the ARN of the project's own key for the records, or none (a list, as the ARN can be unknown);
# - local.events_retries, how long AWS tries, for each key of events;
# - var.alarm, var.alarm_topic, var.role_path and var.role_boundary_name.

variable "events" {
  type = map(object({
    bus   = string
    names = string
    data  = optional(string)
  }))
  default     = {}
  nullable    = false
  description = "The events that this gets, by <bus>/<which entry>: the ARN of the bus, and AWS's filters of the names and of what is in the events."
}

variable "event_names" {
  type        = map(string)
  default     = {}
  description = "Names of what there is besides, if this gets events: the role, the queue undelivered, two alarms, and a subscriber for each key of events."
}

variable "subscribers" {
  type        = map(string)
  default     = {}
  description = "ARN of the subscriber for each key of events, which the root module makes with subscriber/. Only the alarm may depend on it."
}

locals {
  gets_events = length(var.events) > 0 ? 1 : 0

  subscriber_arns = "arn:${data.aws_partition.current.partition}:events:${data.aws_region.current.region}:${data.aws_caller_identity.current.account_id}:subscriber/"
}

data "aws_iam_policy_document" "delivery_trust" {
  count = local.gets_events
  statement {
    actions = ["sts:AssumeRole"]
    principals {
      type        = "Service"
      identifiers = ["events.amazonaws.com"]
    }
    condition {
      test     = "StringEquals"
      variable = "aws:SourceAccount"
      values   = [data.aws_caller_identity.current.account_id]
    }
    # The end of a subscriber's ARN is an id that AWS makes. The last name is for the one with which an
    # administrator sends events again (rdk-managed/README.md). rdk never makes that one.
    condition {
      test     = "ArnLike"
      variable = "aws:SourceArn"
      values   = [for name in concat([for key in sort(keys(var.events)) : var.event_names[key]], ["${var.name}-replay"]) : "${local.subscriber_arns}${name}/*"]
    }
  }
}

resource "aws_iam_role" "delivery" {
  count                = local.gets_events
  name                 = var.event_names.role
  path                 = var.role_path
  permissions_boundary = "arn:${data.aws_partition.current.partition}:iam::${data.aws_caller_identity.current.account_id}:policy/${var.role_boundary_name}"
  assume_role_policy   = data.aws_iam_policy_document.delivery_trust[0].json
  tags                 = local.classification_tag
}

data "aws_iam_policy_document" "delivery" {
  count = local.gets_events
  dynamic "statement" {
    for_each = local.events_allowed
    content {
      actions   = statement.value.actions
      resources = statement.value.resources
    }
  }

  # Only for what SQS asks of the queues' key as this role.
  dynamic "statement" {
    for_each = length(local.events_keys) == 0 ? [] : [1]
    content {
      actions   = ["kms:Decrypt", "kms:GenerateDataKey"]
      resources = local.events_keys
      condition {
        test     = "StringLike"
        variable = "kms:ViaService"
        values   = ["sqs.*.amazonaws.com"]
      }
    }
  }
}

resource "aws_iam_role_policy" "delivery" {
  count  = local.gets_events
  name   = "delivery"
  role   = aws_iam_role.delivery[0].name
  policy = data.aws_iam_policy_document.delivery[0].json
}

# AWS's records of events that were not delivered. A record has the event's id, and not what is in the event.
# Whoever takes the queue's last connection away takes this away too, so the apply role has to be let delete it. It
# may delete only a queue with this tag.
resource "aws_sqs_queue" "undelivered" {
  count                     = local.gets_events
  name                      = var.event_names.undelivered
  message_retention_seconds = 14 * 24 * 60 * 60
  sqs_managed_sse_enabled   = length(local.events_keys) == 0 ? true : null
  kms_master_key_id         = one(local.events_keys)
  tags                      = merge({ Purpose = "Records of events that did not reach ${local.events_to}", "rdk:deletable" = "true" }, local.classification_tag)
}

# It stays as it is while SQS gives no numbers. Five good minutes end it, as a look at the queue hides its records for a
# moment.
resource "aws_cloudwatch_metric_alarm" "undelivered" {
  count      = local.gets_events
  alarm_name = var.event_names.undelivered_alarm
  alarm_description = join(" ", [
    "${var.alarm.undelivered == 1 ? "An event" : "${var.alarm.undelivered} events or more"} did not reach ${local.events_to}, and AWS does not try again.",
    "The records in ${var.event_names.undelivered} say why, and which events. The bus still has them until its retention ends.",
    "To send them again, see rdk-managed/README.md.",
  ])
  tags = local.no_data_tag

  namespace   = "AWS/SQS"
  metric_name = "ApproximateNumberOfMessagesVisible"
  dimensions  = { QueueName = aws_sqs_queue.undelivered[0].name }
  statistic   = "Maximum"
  period      = 60

  comparison_operator = "GreaterThanOrEqualToThreshold"
  threshold           = var.alarm.undelivered
  evaluation_periods  = 5
  datapoints_to_alarm = 1
  treat_missing_data  = "ignore"

  actions_enabled = var.alarm.send
  alarm_actions   = var.alarm_topic == "" ? [] : [var.alarm_topic]
  ok_actions      = var.alarm_topic == "" ? [] : [var.alarm_topic]
}

locals {
  # Each metric of a bus has the name and the id of the bus and of the subscriber, as their ARNs end:
  # https://docs.aws.amazon.com/eventbridge/latest/userguide/eb-custom-bus-observability.html
  subscriber_dimensions = { for i, key in sort(keys(var.events)) : "s${i}" => {
    EventBus   = join("/", slice(split("/", var.events[key].bus), 1, 3))
    Subscriber = join("/", slice(split("/", var.subscribers[key]), 1, 3))
  } }
}

resource "aws_cloudwatch_metric_alarm" "unrecorded" {
  count      = local.gets_events
  alarm_name = var.event_names.unrecorded_alarm
  alarm_description = join(" ", [
    "${var.alarm.unrecorded == 1 ? "An event" : "${var.alarm.unrecorded} events or more"} in 5 minutes did not reach ${local.events_to}, and AWS could not put a record in ${var.event_names.undelivered} either.",
    "So nothing says which events they were. The bus still has them until its retention ends.",
    "See that ${var.event_names.undelivered} and the role ${var.event_names.role} are as the last deployment made them.",
  ])
  tags = local.no_data_tag

  metric_query {
    id          = "unrecorded"
    expression  = "SUM(METRICS())"
    label       = "Events without a record"
    return_data = true
  }

  dynamic "metric_query" {
    for_each = local.subscriber_dimensions
    content {
      id = metric_query.key
      metric {
        namespace   = "AWS/EventsV2"
        metric_name = "OnFailureDestinationFailed"
        dimensions  = metric_query.value
        stat        = "Sum"
        period      = 300
      }
    }
  }

  comparison_operator = "GreaterThanOrEqualToThreshold"
  threshold           = var.alarm.unrecorded
  evaluation_periods  = 1
  treat_missing_data  = "notBreaching"

  actions_enabled = var.alarm.send
  alarm_actions   = var.alarm_topic == "" ? [] : [var.alarm_topic]
  ok_actions      = var.alarm_topic == "" ? [] : [var.alarm_topic]
}

# For subscriber/, which the root module calls for each. They come after the role's policy, so that the first event can be
# delivered.
output "subscriptions" {
  value = { for key, e in var.events : key => merge(local.events_target, {
    name                = var.event_names[key]
    bus                 = e.bus
    names               = e.names
    data                = e.data
    undelivered         = aws_sqs_queue.undelivered[0].arn
    role                = aws_iam_role.delivery[0].arn
    keep_trying_minutes = try(local.events_retries[key].keep_trying_minutes, 1440)
  }) }
  description = "What each subscriber has to be, for each key of events."

  depends_on = [aws_iam_role_policy.delivery]
}
