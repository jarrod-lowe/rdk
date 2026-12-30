variable "name" {
  type        = string
  description = "Function name, as chosen by the naming policy."
}

variable "role_name" {
  type        = string
  description = "Name of the function's execution role, as chosen by the naming policy."
}

variable "role_path" {
  type        = string
  description = "IAM path of the execution role, as chosen by the naming policy for the environment. The apply role may create roles in no other."
}

variable "role_boundary_name" {
  type        = string
  description = "Name of the managed policy that is the execution role's permissions boundary."
}

variable "log_group_name" {
  type        = string
  description = "Name of the function's log group, as chosen by the naming policy."
}
