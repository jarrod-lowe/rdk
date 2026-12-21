output "function_arn" {
  value       = aws_lambda_function.this.arn
  description = "Function ARN."
}

output "function_name" {
  value       = aws_lambda_function.this.function_name
  description = "Function name."
}
