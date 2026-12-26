terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

# The queue names the worker's role, the worker's policy names the queue, and the
# mapping waits for the worker, and so for its policy. None of that is a cycle.
resource "aws_sqs_queue" "jobs" {
  name = var.rdk.name
}

resource "aws_sqs_queue_policy" "jobs" {
  queue_url = aws_sqs_queue.jobs.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { AWS = var.worker_role }
      Action    = "sqs:ReceiveMessage"
      Resource  = aws_sqs_queue.jobs.arn
    }]
  })
}

resource "aws_lambda_event_source_mapping" "worker" {
  event_source_arn = aws_sqs_queue.jobs.arn
  function_name    = var.worker_arn
}
