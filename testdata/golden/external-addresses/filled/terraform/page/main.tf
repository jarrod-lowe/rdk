terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

# The issuer is empty until the mail service has published it.
resource "terraform_data" "settings" {
  input = {
    ready     = var.mail.login_issuer != ""
    issuer    = var.mail.login_issuer
    client_id = var.mail.login_web_client_id
  }
}
