# The outputs that rdk/importer.yaml declares. rdk apply and Terraform refuse the
# module until each exists: say what it is, and remove the comment marks.
#
# The connection to note-keeper names one of them as its source:
# events.amazonaws.com may call the function for that alone. It must hold an
# ARN in every environment, so always make what it is the ARN of. To have the
# function called only in some, turn that off in the others by its state, such as
#   state = var.rdk.environment_type == "prod" ? "ENABLED" : "DISABLED"
# or, for a bucket, leave out only the notification.
#
# If what calls the function is itself made from the function's ARN or name, set
# permission_first: false on the connection, or Terraform reports a cycle.

# output "rule_arn" {
#   value       = ...
#   description = "What calls the function"
# }
