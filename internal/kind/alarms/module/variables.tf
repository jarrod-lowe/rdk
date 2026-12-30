variable "project" {
  type        = string
  description = "The project's name, which the metrics are under."
}

variable "environment" {
  type        = string
  description = "The environment's name, which the metrics are under."
}

variable "alarm_names" {
  type        = map(string)
  description = "The name of each alarm, as chosen by the naming policy, by the name of its entry in logs."
}

variable "logs" {
  type = map(object({
    description    = string
    function       = string
    log_group_name = string
    message        = string
    field          = optional(string)
    count_over     = optional(number)
    total_over     = optional(number)
    highest_over   = optional(number)
    within         = string
  }))
  description = "What to watch for in the logs of functions. Each has one of count_over, total_over and highest_over, and the last two are about a field."

  validation {
    condition     = alltrue([for l in var.logs : length([for n in [l.count_over, l.total_over, l.highest_over] : n if n != null]) == 1])
    error_message = "Each alarm needs exactly one limit. This is a fault in rdk, so please report it."
  }
}

variable "alarm" {
  type = object({
    send = optional(bool, true)
  })
  default     = {}
  nullable    = false
  description = "Whether the alarms send messages."
}

variable "alarm_topic" {
  type        = string
  description = "ARN of the SNS topic that gets a message when an alarm goes off, and when it is over. Empty if there is none, and then an alarm tells nobody."
}
