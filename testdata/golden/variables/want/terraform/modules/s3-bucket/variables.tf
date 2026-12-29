variable "name" {
  type        = string
  description = "Bucket name, whole: an account-local one ends -<account>-<region>-an."
}

variable "account_local" {
  type        = bool
  description = "Whether the name is in S3's account regional namespace, reserved for this account and region. Changing it replaces the bucket."
}

variable "description" {
  type        = string
  description = "What this bucket is for."
}
