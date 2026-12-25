variable "consumer" {
  type        = string
  description = "The definition that makes the connection; the statement is named for it."
}

variable "function_arn" {
  type        = string
  description = "ARN of the function that the service may call."
}

variable "service" {
  type        = string
  description = "The AWS service's principal."
}

# Without a source, or with one that names no account, the service could call the
# function for anyone's resource, in any account. A null here is not an error to
# AWS: it makes a permission with no such condition. So each is refused. A * after
# the account cannot widen it, because AWS compares an ARN part by part.
variable "source_arn" {
  type        = string
  description = "ARN of what the service may call the function for. It names an account, unless source_account does."

  validation {
    condition     = can(regex("^arn:aws[a-z-]*:[a-z0-9-]+:[a-z0-9-]*:([0-9]{12})?:[^[:space:]]+$", var.source_arn))
    error_message = "The source of a connection to a function must be the ARN of what calls it, and it is null, empty or something else. The module must make its source in every environment: where the function should not be called, turn the source off (a rule or a schedule has a state) and do not leave it out."
  }

  validation {
    condition     = var.source_account != null || !can(regex("^arn:[^:]*:[^:]*:[^:]*::", var.source_arn))
    error_message = "The source's ARN names no account, so the service could call the function for a resource in any account. Give an ARN that names one."
  }
}

variable "source_account" {
  type        = string
  default     = null
  description = "Account that must own the source, for a source whose ARN does not name one."

  validation {
    condition     = var.source_account == null || can(regex("^[0-9]{12}$", var.source_account))
    error_message = "The account must be 12 digits."
  }
}
