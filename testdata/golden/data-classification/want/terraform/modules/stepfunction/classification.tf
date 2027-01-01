# The tag rdk:classification (DD-78). This file is the same in every module that has something to tag, and
# rdk's tests check that all of it is tagged.

variable "classification" {
  description = "The classification of the data that this definition handles, for the tag rdk:classification, or rdk:none. Without a value, as in a project with no data classifications, nothing gets the tag."
  type        = string
  default     = null
}

locals {
  # For the definition's own resource and what belongs to it, such as its role and its log group.
  classification_tag = var.classification == null ? null : { "rdk:classification" = var.classification }
  # For what never handles data: alarms and certificates.
  no_data_tag = var.classification == null ? null : { "rdk:classification" = "rdk:none" }
}
