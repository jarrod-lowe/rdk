variable "values" {
  type        = map(string)
  description = "What the connections give, by the name that browser-tests.sh knows it by: the address of the site, and how to log in."
}

# The others are only for tests that log in, and are those of deploy-tests.

variable "role_name" {
  type        = string
  default     = null
  description = "Name of the role to get a login token with, as chosen by the naming policy. There is no role without it."
}

variable "role_path" {
  type        = string
  default     = null
  description = "IAM path of the role, as chosen by the naming policy for the environment. The apply role may create roles in no other."
}

variable "role_boundary_name" {
  type        = string
  default     = null
  description = "Name of the managed policy that is the role's permissions boundary. It is in the environment's roles stack, in the same account."
}

variable "environment" {
  type        = string
  default     = null
  description = "Name of the environment that the tests are for."
}

variable "repository" {
  type = object({
    owner    = string
    owner_id = string
    name     = string
    id       = string
  })
  default     = null
  description = "The GitHub repository whose pipeline runs the tests, with GitHub's ids."
}

variable "policy_statements" {
  type = list(object({
    effect    = string
    actions   = list(string)
    resources = list(string)
  }))
  default     = []
  description = "IAM policy statements granted to the role by the connection to the user pool."
}
