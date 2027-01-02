variable "consumer" {
  type        = string
  description = "The definition that makes the connection; the statement is named for it."
}

variable "function_arn" {
  type        = string
  description = "ARN of the function that the service may call, with the name live at its end."
}

variable "service" {
  type        = string
  description = "The AWS service's principal."
}

variable "source_arn" {
  type        = string
  description = "ARN of what the service may call the function for. It names an account, unless source_account does. main.tf checks it."
}

variable "source_account" {
  type        = string
  default     = null
  description = "Account that must own the source, for a source whose ARN does not name one."
}
