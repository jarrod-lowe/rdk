# What rdk passes to every module. A later version may pass more: what is not
# listed here is ignored, so add a line to use it.
variable "rdk" {
  type = object({
    name                     = string
    log_group_name           = string
    environment              = string
    environment_type         = string
    role_path                = string
    permissions_boundary_arn = string
    parameter_path           = string
  })
  description = "This environment, and the names, paths and permissions boundary to use in it."
}

variable "note_keeper" {
  type = object({
    function_arn  = string
    function_name = string
  })
  description = "The connection to note-keeper."
}

variable "work" {
  type = object({
    queue_url = string
    policy_statements = list(object({
      effect    = string
      actions   = list(string)
      resources = list(string)
    }))
  })
  description = "The connection to work."
}
