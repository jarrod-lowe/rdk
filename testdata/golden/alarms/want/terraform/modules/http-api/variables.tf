variable "name" {
  type        = string
  description = "The API's name, as chosen by the naming policy."
}

variable "log_group_name" {
  type        = string
  description = "Name of the CloudWatch log group for the log of requests, as chosen by the naming policy."
}

variable "description" {
  type        = string
  description = "What this API is for."
}

variable "functions" {
  type        = map(string)
  description = "The ARN of each function that answers calls, by its name in the definitions."
}

variable "routes" {
  type = map(object({
    function      = string
    authorization = string
  }))
  description = "The calls, by method and path, such as GET /threads/{id}: the function that answers each, and how AWS checks who makes it."
}

variable "requests_per_second" {
  type        = number
  default     = 50
  nullable    = false
  description = "How many requests a second the API takes, over time."
}

variable "burst" {
  type        = number
  default     = 100
  nullable    = false
  description = "How many requests the API takes at one moment, above requests_per_second."
}

variable "log_retention_days" {
  type        = number
  default     = 30
  nullable    = false
  description = "How many days the log of requests is kept."
}

variable "errors_alarm_name" {
  type        = string
  description = "Name of the alarm for answers in the 500s, as chosen by the naming policy."
}

variable "alarm" {
  type = object({
    errors = optional(number, 1)
    send   = optional(bool, true)
  })
  default     = {}
  nullable    = false
  description = "From how many answers in the 500s in 5 minutes there is an alarm, and whether it sends messages."
}

variable "alarm_topic" {
  type        = string
  description = "ARN of the SNS topic that gets a message when an alarm goes off, and when it is over."
}
