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

variable "days" {
  type        = number
  description = "The value of this input in the definition."
}

variable "upload_source" {
  type        = string
  description = "From on-upload.source_arn."
}

variable "photos" {
  type = object({
    bucket_arn  = string
    bucket_name = string
    policy_statements = list(object({
      effect    = string
      actions   = list(string)
      resources = list(string)
    }))
  })
  description = "The connection to photos."
}
