# The outputs that rdk/on-upload.yaml declares. rdk apply and Terraform refuse the
# module until each exists: say what it is, and remove the comment marks.
#
# The connection to thumbnailer names one of them as its source:
# s3.amazonaws.com may call the function for that alone. It must hold an
# ARN in every environment, so always make what it is the ARN of. To have the
# function called only in some, turn that off in the others by its state, such as
#   state = var.rdk.environment_type == "production" ? "ENABLED" : "DISABLED"
# or, for a bucket, leave out only the notification.
#
# If what calls the function is itself made from the function's ARN or name, set
# permission_first: false on the connection, or Terraform reports a cycle.

# output "source_arn" {
#   value       = ...
#   description = "ARN of the bucket that sends the notifications"
# }
