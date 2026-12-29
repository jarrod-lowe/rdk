output "endpoint_url" {
  value       = aws_lambda_function_url.this.function_url
  description = "Where to ask for an email"
}

output "function_arn" {
  value       = aws_lambda_function.this.arn
  description = "The function that answers"
}
