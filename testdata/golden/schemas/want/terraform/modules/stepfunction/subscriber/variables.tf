variable "subscription" {
  type = object({
    name                = string
    bus                 = string
    names               = string
    data                = optional(string)
    sort                = string
    target              = string
    undelivered         = string
    role                = string
    keep_trying_minutes = number
  })
  description = "One entry of the output subscriptions of a queue's module, or of a step function's. The target is the ARN of that, and the sort is queue or step_function."
}

variable "after" {
  type        = string
  default     = null
  description = "ARN of the subscriber of the same bus that has to be made before this one, and deleted after it. Null for the first."
}
