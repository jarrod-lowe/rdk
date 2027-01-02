# What a key has for the roles outside the project that may subscribe to a bus with the key (DD-91). This file and
# sharing_override.tf are here only in a project with such a bus.

variable "shared" {
  type        = bool
  default     = false
  nullable    = false
  description = "Whether a bus with this key lets roles outside the project subscribe."
}
