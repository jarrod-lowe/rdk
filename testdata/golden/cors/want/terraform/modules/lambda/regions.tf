# Where the function may call AWS, if the classification of its data lists Regions (DD-78). It is a denial, so nothing
# else that the role gets, by a connection or by an access policy, can allow more. It does not stop a call to the open
# internet.

variable "regions" {
  description = "The Regions in which the function may call AWS, beside its own. Without a value, any."
  type        = list(string)
  default     = null
}

resource "aws_iam_role_policy" "regions" {
  count = var.regions == null ? 0 : 1
  name  = "regions"
  role  = aws_iam_role.this.name

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid    = "OnlyTheseRegions"
      Effect = "Deny"
      NotAction = [
        # Models have a check of their own, and AWS chooses the Region of some calls.
        "bedrock:InvokeModel",
        "bedrock:InvokeModelWithResponseStream",
        # Global services: AWS takes each call as one to the Region where it runs them. None is a place for data.
        "account:*",
        "budgets:*",
        "ce:*",
        "cloudfront:*",
        "iam:*",
        "organizations:*",
        "route53:*",
        "route53domains:*",
        "shield:*",
        "sts:*",
      ]
      Resource = "*"
      # AWS says that every call has this key. One without it would be denied.
      Condition = {
        StringNotEquals = {
          # The function's own is where its log and its traces are.
          "aws:RequestedRegion" = sort(distinct(concat(var.regions, [data.aws_region.current.region])))
        }
      }
    }]
  })
}
