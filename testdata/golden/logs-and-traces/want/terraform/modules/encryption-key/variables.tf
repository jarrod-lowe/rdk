variable "name" {
  type        = string
  description = "Name of the key's alias, without alias/. Changing it replaces the alias and keeps the key."
}

variable "description" {
  type        = string
  description = "What this key is for."
}

# The number is text, as it can be "never" too.
variable "rotation" {
  type = object({
    rotate_every_days = optional(string, "365")
  })
  default     = {}
  description = "How many days after the last time AWS replaces the key's material. never leaves it."
}

variable "deletion_protection" {
  type        = bool
  default     = true
  nullable    = false
  description = "Whether the apply role is refused when it deletes the key."
}

variable "cdn_arns" {
  type        = list(string)
  default     = []
  description = "ARNs of the CloudFront distributions that serve files of buckets that use the key."
}

variable "event_bus_names" {
  type        = list(string)
  default     = []
  description = "Names in AWS of all the project's event buses, as one that stops using the key needs it for that. Not their ARNs, as a bus waits for the policy of its key."
}

variable "log_groups" {
  type        = string
  description = "The names of all the project's log groups in this environment, as a pattern such as /demo/dev/*."
}

variable "senders" {
  type = list(object({
    rules = list(string)
    roles = list(string)
  }))
  default     = []
  description = "For each queue that uses the key, the ARNs of the EventBridge rules and the IAM roles outside the project that may send to it."
}
