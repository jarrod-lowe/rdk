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
