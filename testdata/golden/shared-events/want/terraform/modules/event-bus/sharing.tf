# What the bus has for roles outside the project that may subscribe to its events (DD-91). This file and
# sharing_override.tf are here only in a project where a bus has subscribe_permissions.

variable "subscribe_policy" {
  type        = any
  default     = null
  description = "The bus's own policy, with {partition}, {account} and {bus} in place of what only the deployment knows. Null for a bus that is not shared."
}

locals {
  # arn:<partition>:events:<region>:<account>:event-busv2/<name>/<id>
  bus = split(":", aws_eventbridgev2_event_bus.this.arn)

  subscribe_policy = var.subscribe_policy == null ? null : replace(replace(replace(jsonencode(var.subscribe_policy),
    "{partition}", local.bus[1]), "{account}", local.bus[4]), "{bus}", aws_eventbridgev2_event_bus.this.arn)
}

# The provider has no resource of its own for this. It only denies: in one account nobody needs leave from the bus, so
# what it lets through is still for each role's own permissions to say.
resource "aws_cloudcontrolapi_resource" "subscribe_policy" {
  count     = var.subscribe_policy == null ? 0 : 1
  type_name = "AWS::EventsV2::ResourcePolicy"

  desired_state = jsonencode({
    EventBusArn    = aws_eventbridgev2_event_bus.this.arn
    PolicyDocument = jsondecode(local.subscribe_policy)
  })
}

output "shared_arn" {
  value       = aws_eventbridgev2_event_bus.this.arn
  description = "ARN of the bus, for other projects. It waits for the policy, so that nobody finds the bus before that."
  depends_on  = [aws_cloudcontrolapi_resource.subscribe_policy]
}
