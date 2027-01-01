variable "name" {
  type        = string
  description = "Secret name, whole. Changing it deletes the secret, with its value, and makes an empty one."
}

variable "description" {
  type        = string
  description = "What this secret is for."
}

variable "deletion_protection" {
  type        = bool
  default     = true
  nullable    = false
  description = "Whether the apply role is refused when it deletes the secret."
}
