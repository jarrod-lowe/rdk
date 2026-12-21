variable "name" {
  type        = string
  description = "Function name."
}

variable "description" {
  type        = string
  description = "What this function does."
}

variable "memory_mb" {
  type        = number
  description = "Memory in MB, which also scales CPU."
}

variable "timeout_seconds" {
  type        = number
  description = "Longest a single invocation may run, in seconds."
}

variable "zip_path" {
  type        = string
  description = "Path to the zip holding the compiled bootstrap binary; written by the build step before terraform runs."
}

# Region-specific, so a literal default is impossible: a variable default
# cannot read a data source. null means "use the pinned layer for the current
# region" (see local.adot_layer_arn); set it to move to another layer.
variable "adot_layer_arn" {
  type        = string
  default     = null
  description = "ARN of the AWS Distro for OpenTelemetry collector layer; null selects the pinned arm64 layer for the current region."
}
