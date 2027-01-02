output "function_name" {
  value       = aws_lambda_function.this.function_name
  description = "Name of the function, for the alarms that ask it. It is here once CloudWatch may call it and it may read the numbers."

  # AWS calls the function while it makes an alarm.
  depends_on = [aws_lambda_permission.alarms, aws_iam_role_policy.numbers]
}
