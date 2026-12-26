output "function_arn" {
  value       = aws_lambda_function.this.arn
  description = "Function ARN."
}

output "function_name" {
  value       = aws_lambda_function.this.function_name
  description = "Function name."
}

# Who the function is, for a policy inside a module of the user's. Both are ready
# before the role has any policy, so they can be used for the very thing that the
# function gets access to.
output "role_arn" {
  value       = aws_iam_role.this.arn
  description = "ARN of the function's IAM role."
}

output "role_name" {
  value       = aws_iam_role.this.name
  description = "Name of the function's IAM role, for a policy that a module attaches to it."
}
