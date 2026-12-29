output "values" {
  value       = { for key, name in var.names : key => lookup(local.text, name, "") }
  description = "Each value wanted, by address and value. One that is not published is empty."

  precondition {
    condition     = length(local.not_plain) == 0
    error_message = "An address has to be plain text (a parameter of the type String). These of the project ${var.project} are not:${local.start_line}${join(local.start_line, local.not_plain)}"
  }

  precondition {
    condition     = length(local.too_long) == 0
    error_message = "An address can have 512 characters. These of the project ${var.project} have more:${local.start_line}${join(local.start_line, local.too_long)}"
  }
}
