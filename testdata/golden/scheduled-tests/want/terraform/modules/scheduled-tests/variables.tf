variable "tests" {
  type        = string
  description = "What the definition is called, for messages."
}

variable "description" {
  type        = string
  description = "What these tests check."
}

variable "environment" {
  type = object({
    name = string
    type = string
  })
  description = "The environment that the tests are in, and test."
}

variable "zip_path" {
  type        = string
  description = "Path to the zip with the compiled tests and what runs them; written by the build step before terraform runs."
}

variable "logs_in" {
  type        = bool
  default     = false
  nullable    = false
  description = "Whether the tests connect to a test login. They then run as often as every_with_login says, and may take longer."
}

variable "schedule" {
  type = object({
    every            = optional(string, "1 hour")
    every_with_login = optional(string, "1 hour")
  })
  default     = {}
  nullable    = false
  description = "How often the tests run, such as 5 minutes or 1 hour: the first, or the second if they log in."
}

variable "policy_statements" {
  type = list(object({
    effect    = string
    actions   = list(string)
    resources = list(string)
  }))
  description = "IAM policy statements granted to the tests' role by the definition's connections."
}

variable "values" {
  type        = map(string)
  description = "What the connections give, such as an API's address, by the environment variable that the tests get it in."
}

variable "name" {
  type        = string
  description = "Name of the function that runs the tests, as chosen by the naming policy."
}

variable "role_name" {
  type        = string
  description = "Name of the function's role, as chosen by the naming policy."
}

variable "log_group_name" {
  type        = string
  description = "Name of the function's log group, as chosen by the naming policy."
}

variable "schedule_group_name" {
  type        = string
  description = "Name of the group that the schedule is in, as chosen by the naming policy."
}

variable "schedule_name" {
  type        = string
  description = "Name of the schedule, as chosen by the naming policy."
}

variable "scheduler_role_name" {
  type        = string
  description = "Name of the role with which AWS starts the function, as chosen by the naming policy."
}

variable "role_path" {
  type        = string
  description = "IAM path of both roles, as chosen by the naming policy for the environment. The apply role may create roles in no other."
}

variable "role_boundary_name" {
  type        = string
  description = "Name of the permissions boundary of both roles: the most that they may do."
}

variable "failures_alarm_name" {
  type        = string
  description = "Name of the alarm for runs that fail, as chosen by the naming policy."
}

variable "alarm" {
  type = object({
    failures_in_a_row = optional(number, 2)
    send              = optional(bool, true)
  })
  default     = {}
  nullable    = false
  description = "From how many runs in a row that fail there is an alarm, and whether it sends messages."
}

variable "alarm_topic" {
  type        = string
  default     = ""
  description = "ARN of the SNS topic that gets a message when the alarm goes off, when it is over, and when the tests stop running. Empty if there is none, and then the alarm tells nobody."
}

variable "logs" {
  type = object({
    keep_days          = optional(number, 30)
    classification     = optional(string)
    encryption_key_arn = optional(string)
  })
  default     = {}
  nullable    = false
  description = "How many days the log of the tests is kept. And the classification of what is in it, for its tag, if that is not the definition's. And the ARN of its key, if that is one of the project's own."
}
