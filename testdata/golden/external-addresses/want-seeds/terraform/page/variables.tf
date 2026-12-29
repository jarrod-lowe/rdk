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

variable "mail" {
  type = object({
    login_issuer        = string
    login_web_client_id = string
    raw_email_arn       = string
    raw_email_url       = string
  })
  description = "The connection to mail."
}
