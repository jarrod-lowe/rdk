# Terraform puts this over the same resource in main.tf: the tags there, and one more. AWS asks whoever makes a subscriber
# for the use of the bus's key, and the deploy roles of another project have that only of a key with this tag.
resource "aws_kms_key" "this" {
  tags = merge(
    var.deletion_protection ? {} : { "rdk:deletable" = "true" },
    var.shared ? { "rdk:shared" = "true" } : {},
    local.classification_tag,
  )
}
