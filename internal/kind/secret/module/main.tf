terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

locals {
  # AWS documents only letters, digits, spaces and + - = . _ : / @ for a tag's value, and up to
  # 256 characters. A description that keeps to it is the tag as it is. In any other, what is not
  # among them is a space, and the end is cut. If that leaves nothing, the tag is the secret's name.
  # The count is in a pattern because substr counts some letters together.
  purpose = can(regex("^[\\p{L}\\p{Z}\\p{N}_.:/=+@-]{0,256}$", var.description)) ? var.description : coalesce(
    trimspace(regex("^.{0,256}", trimspace(replace(var.description, "/[^\\p{L}\\p{N}_.:/=+@-]+/", " ")))),
    var.name,
  )
}

# It has no value, and nothing here may ever give it one: that would be in the state. An
# administrator sets it with rdk-managed/pipeline/secret.sh.
#
# The description is a tag, and not the secret's own: to change that takes UpdateSecret, which can
# also replace the value, so the apply role does not have it. For the same reason nothing here may
# set or change kms_key_id. Without one, the key is AWS's own for Secrets Manager, which is free.
resource "aws_secretsmanager_secret" "this" {
  name = var.name

  # After a deletion AWS keeps the secret for this long, and an administrator can restore it.
  # The apply role may ask for no less.
  recovery_window_in_days = 30

  # Secrets Manager cannot protect a secret from being deleted. The apply role does: it may delete
  # only one with this tag. The provider puts the project's own tags beside it.
  tags = merge({ Purpose = local.purpose }, var.deletion_protection ? {} : { "rdk:deletable" = "true" }, local.classification_tag)
}
