terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

locals {
  # Only numbers get here from a log: nothing below has a line's text.
  namespace = "rdk/${var.project}/${var.environment}"
  seconds   = { hour = 3600, day = 86400 }
  last      = { hour = "the last 60 minutes", day = "the last 24 hours" }

  over = { for name, l in var.logs : name => coalesce(l.count_over, l.total_over, l.highest_over) }
  what = {
    for name, l in var.logs : name => (
      l.count_over != null ? "The function ${l.function} logged \"${l.message}\" more than ${local.over[name]} times" :
      l.total_over != null ? "The total of ${l.field} in \"${l.message}\", which the function ${l.function} logs, was more than ${local.over[name]}" :
      "The highest ${l.field} in \"${l.message}\", which the function ${l.function} logs, was more than ${local.over[name]}"
    )
  }
}

# Each line whose msg is the message gives 1, or the number in the field. The pattern names the
# field too, as AWS's documentation has a value come from a field of the pattern. rdk apply lets
# nothing into the message or the field that has a meaning in a pattern. A line without the field,
# or with something else than a number in it, gives nothing. The log group's name comes from the
# function's module, so the group is there before the filter, and goes after it.
resource "aws_cloudwatch_log_metric_filter" "this" {
  for_each = var.logs

  name           = var.alarm_names[each.key]
  log_group_name = each.value.log_group_name
  pattern = (each.value.count_over != null
    ? "{ $.msg = \"${each.value.message}\" }"
    : "{ ($.msg = \"${each.value.message}\") && ($.${each.value.field} = *) }"
  )

  metric_transformation {
    namespace = local.namespace
    name      = var.alarm_names[each.key]
    value     = each.value.count_over != null ? "1" : "$.${each.value.field}"
    # For a minute with other lines only. Without a newer number, AWS goes on judging the alarm by
    # an old one, and the alarm stays on long after its hour or day (measured).
    default_value = "0"
  }
}

# The time is always the last hour or day: AWS moves it along, and does not start at a whole hour
# or at midnight.
resource "aws_cloudwatch_metric_alarm" "this" {
  for_each = var.logs

  alarm_name        = var.alarm_names[each.key]
  alarm_description = "${trimsuffix(each.value.description, ".")}. ${local.what[each.key]} in ${local.last[each.value.within]}. See the function's log."
  tags              = local.no_data_tag

  namespace   = aws_cloudwatch_log_metric_filter.this[each.key].metric_transformation[0].namespace
  metric_name = aws_cloudwatch_log_metric_filter.this[each.key].metric_transformation[0].name
  statistic   = each.value.highest_over != null ? "Maximum" : "Sum"
  period      = local.seconds[each.value.within]

  comparison_operator = "GreaterThanThreshold"
  threshold           = local.over[each.key]
  evaluation_periods  = 1
  treat_missing_data  = "notBreaching"

  actions_enabled = var.alarm.send
  alarm_actions   = var.alarm_topic == "" ? [] : [var.alarm_topic]
  ok_actions      = var.alarm_topic == "" ? [] : [var.alarm_topic]
}
