# What belongs on the project's dashboard (DD-62): the alarms.
output "dashboard" {
  value = {
    alarms = [for a in aws_cloudwatch_metric_alarm.this : a.arn]
  }
  description = "What the project's dashboard shows of these: the ARNs of the alarms."
}
