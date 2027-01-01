# The same ARN, known only once the permissions exist: what is given this, and not
# the function's own output, waits for the permissions.
output "function_arn" {
  value       = var.function_arn
  description = "ARN of the function, once the service may call it."
  depends_on  = [aws_lambda_permission.live, aws_lambda_permission.this]
}
