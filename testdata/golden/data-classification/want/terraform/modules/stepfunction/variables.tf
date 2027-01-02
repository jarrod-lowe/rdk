variable "name" {
  type        = string
  description = "Name of the step function, as chosen by the naming policy. Changing it replaces the step function, so stop its jobs first."
}

variable "description" {
  type        = string
  description = "What this step function is for."
}

variable "type" {
  type        = string
  default     = "standard"
  description = "standard, whose jobs can take a year, or express, whose jobs can take 5 minutes. Changing it replaces the step function."
}

variable "definition" {
  type        = any
  description = "The steps, in the Amazon States Language. A Retry can be the text @rdk-retry@<function>@, or @rdk-retry@waiting:<function>@ for a step that waits for an answer: this module puts what var.retries says there. An entry of a Retry can be @rdk-retry@direct_steps@. In any text, @rdk-partition@ becomes this partition, @rdk-project@ the project's name, @rdk-value@<name>@ becomes what var.connection_values has under that name, and @rdk-host@<name>@ the host of the address there. For @rdk- itself, write @rdk-value@@."
}

variable "function_arns" {
  type        = map(string)
  default     = {}
  description = "The functions that the steps call, by their names in the project."
}

variable "policy_statements" {
  type = list(object({
    effect    = string
    actions   = list(string)
    resources = list(string)
    conditions = optional(list(object({
      test     = string
      variable = string
      values   = list(string)
    })), [])
  }))
  default     = []
  nullable    = false
  description = "What the steps may do with the other things that the definition connects to, as IAM policy statements."
}

variable "access_policies" {
  type        = map(string)
  default     = {}
  nullable    = false
  description = "Whole IAM policies for the steps, as JSON, by whose they are: an AI model's, or a module of the user's."
}

variable "extra_permissions" {
  type        = string
  default     = ""
  nullable    = false
  description = "An IAM policy, as JSON, for what the steps do with things that rdk does not manage. In it too, @rdk-partition@ becomes this partition, @rdk-project@ the project's name, and @rdk-value@@ the text @rdk-."
}

variable "project" {
  type        = string
  description = "Name of the project."
}

variable "connection_values" {
  type        = map(string)
  default     = {}
  nullable    = false
  description = "What those things give the steps, such as a table's name, by <their name>/<what it is>."
}

variable "retries" {
  type = map(object({
    first_wait_seconds   = optional(number)
    times_longer         = optional(number)
    longest_wait_seconds = optional(number)
    more_tries           = optional(number)
  }))
  default     = {}
  nullable    = false
  description = "How a step tries again after an error, for each function, and as direct_steps for the steps that call none. What is left out is rdk's, which is not the same for the two types."
}

variable "starters" {
  type = map(object({
    rule = optional(string)
    role = optional(string)
  }))
  default     = {}
  nullable    = false
  description = "What outside the project may start jobs: an EventBridge rule, after its bus if that is not the default one, or the ARN of a role. $${account}, $${region} and $${partition} in them are this environment's. The name of the role for each key is in event_names, as starter/<key>."
}

variable "event_retries" {
  type = map(object({
    keep_trying_minutes = optional(number, 1440)
  }))
  default     = {}
  nullable    = false
  description = "How long AWS keeps trying to start a job with an event, for each key of events."
}

variable "listeners" {
  type        = map(string)
  default     = {}
  description = "ARN of the last subscriber of each event bus that the steps send to, by the name of the bus's definition. A subscriber gets only what comes after it, so the step function is made, and changes, only once they are there."
}

variable "deletion_protection" {
  type        = bool
  default     = true
  nullable    = false
  description = "Whether a deployment that would delete the step function is refused."
}

variable "role_name" {
  type        = string
  description = "Name of the role that the steps have, as chosen by the naming policy."
}

variable "role_path" {
  type        = string
  description = "IAM path of the role, as chosen by the naming policy."
}

variable "role_boundary_name" {
  type        = string
  description = "Name of the permissions boundary of the role: the most that it may do."
}

variable "log_group_name" {
  type        = string
  description = "Name of the log group for the errors of express jobs, as chosen by the naming policy. A standard step function has none."
}

variable "failed_alarm_name" {
  type        = string
  description = "Name of the alarm for jobs that failed or ran out of time, as chosen by the naming policy."
}

variable "alarm" {
  type = object({
    failed      = optional(number, 1)
    undelivered = optional(number, 1)
    unrecorded  = optional(number, 1)
    send        = optional(bool, true)
  })
  default     = {}
  nullable    = false
  description = "From how many jobs in 5 minutes that failed or ran out of time there is an alarm; from how many records of events that started no job, and from how many events in 5 minutes without a record; and whether the alarms send messages."
}

variable "alarm_topic" {
  type        = string
  default     = ""
  description = "ARN of the SNS topic that gets a message when the alarm goes off, and when it is over. Empty if there is none, and then the alarm tells nobody."
}

variable "logs" {
  type = object({
    keep_days          = optional(number, 30)
    classification     = optional(string)
    encryption_key_arn = optional(string)
  })
  default     = {}
  nullable    = false
  description = "How many days the log of errors is kept, which only an express step function has. And the classification of what is in it, for its tag, if that is not the definition's. And the ARN of its key, if that is one of the project's own."
}
