terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

resource "aws_ssm_parameter" "limit" {
  name  = "${var.rdk.parameter_path}settings/limit"
  type  = "String"
  value = "10"
}
