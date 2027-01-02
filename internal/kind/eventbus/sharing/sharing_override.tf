# Terraform puts this over the same resource in main.tf: the tags there, and one more. The apply role of another project
# may put a subscriber on the bus only if it has that one.
resource "aws_eventbridgev2_event_bus" "this" {
  tags = merge(
    var.deletion_protection ? {} : { "rdk:deletable" = "true" },
    var.subscribe_policy == null ? {} : { "rdk:shared" = "true" },
    local.classification_tag,
  )
}
