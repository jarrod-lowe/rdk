# The same ARN, known only once the permission exists: what is given this, and not
# the function's own output, waits for the permission.
output "function_arn" {
  value       = var.function_arn
  description = "ARN of the function, once the service may call it."
  depends_on  = [aws_lambda_permission.this]
}
