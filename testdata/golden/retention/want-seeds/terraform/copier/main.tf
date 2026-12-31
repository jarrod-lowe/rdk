# This module is yours. rdk wrote these files once, because terraform/copier/
# did not exist, and never changes them again. rdk-managed/terraform calls the
# module, with what rdk/copier.yaml says: when you add an input or a
# connection there, add its variable here.
#
# The deploy role may create only what has this environment's names and tags:
#
# - Name everything var.rdk.name, or that with a suffix: "${var.rdk.name}-failed".
#   A log group is the same with var.rdk.log_group_name, which is a path.
# - The provider adds the tags. Do not set a tag that starts with rdk:, and do not
#   add a provider block, which would lose them.
# - Give every IAM role path = var.rdk.role_path and
#   permissions_boundary = var.rdk.permissions_boundary_arn.
# - Name every SSM parameter var.rdk.parameter_path and what follows, as in
#   "${var.rdk.parameter_path}settings/limit". Terraform can read back only plain
#   ones, in a path that a statement with ssm:GetParameter names. Never make a
#   SecureString: every later plan stops, until someone deletes it by hand.
# - It may create functions, log groups, buckets, vector buckets, tables, HTTP APIs and roles for functions.
#   Ask for other services under permissions in rdk/copier.yaml.
# - Give every route of an API an authorization_type: "AWS_IAM", or "JWT" with an authorizer and
#   authorization_scopes. Without one it is NONE, which is open to everybody, and nothing in AWS or
#   rdk stops that. For "CUSTOM", ask for apigateway:POST, PATCH and DELETE on the routes, under
#   permissions too.
# - A role made here may itself use only logs, traces, buckets, vector buckets, tables and HTTP APIs. Ask for
#   more, for it and for functions that use this module, under access in the same file.
#
# Only the AWS provider can be used, at the version rdk pins. The bootstrap README
# in rdk-managed/ says what the deploy role may do.
terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

# What the connection to exports allows, for a role in this module. Remove these
# lines if the module has no role.
#
# data "aws_iam_policy_document" "exports" {
#   dynamic "statement" {
#     for_each = var.exports.policy_statements
#     content {
#       effect    = statement.value.effect
#       actions   = statement.value.actions
#       resources = statement.value.resources
#     }
#   }
# }
#
# resource "aws_iam_role_policy" "exports" {
#   name   = "exports"
#   role   = aws_iam_role.this.name
#   policy = data.aws_iam_policy_document.exports.json
# }

# What the connection to mail allows, for a role in this module. Remove these
# lines if the module has no role.
#
# resource "aws_iam_role_policy" "mail" {
#   name   = "mail"
#   role   = aws_iam_role.this.name
#   policy = var.mail.policy_json
# }
