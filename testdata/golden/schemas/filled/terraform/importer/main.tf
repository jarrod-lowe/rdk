resource "aws_cloudwatch_event_rule" "notes" {
  name                = "${var.rdk.name}-notes"
  schedule_expression = "rate(1 day)"
}
