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

variable "bucket" {
  type        = string
  description = "From photos.name."
}

variable "bucket_arn" {
  type        = string
  description = "From photos.arn."
}

variable "prefix" {
  type        = string
  description = "The value of this input in the definition."
}

variable "thumbnailer" {
  type = object({
    function_arn  = string
    function_name = string
  })
  description = "The connection to thumbnailer."
}
