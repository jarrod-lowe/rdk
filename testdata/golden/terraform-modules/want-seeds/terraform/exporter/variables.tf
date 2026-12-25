# What rdk passes to every module.
variable "rdk" {
  type = object({
    name                     = string
    environment              = string
    environment_type         = string
    role_path                = string
    permissions_boundary_arn = string
  })
  description = "This environment, and the name, IAM path and permissions boundary to use in it."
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
