terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

locals {
  region = coalesce(var.region, data.aws_region.current.region)

  # A cross-Region profile of AWS's is in this account, in the Region that it is called in. A
  # model is in no account.
  source_account = var.cross_region ? data.aws_caller_identity.current.account_id : ""
  source_type    = var.cross_region ? "inference-profile" : "foundation-model"
  source_arn     = "arn:${data.aws_partition.current.partition}:bedrock:${local.region}:${local.source_account}:${local.source_type}/${var.model}"

  # Bedrock refuses a tag's value with anything but these characters, or over 256 of them.
  # A description that it takes is the tag as it is. In any other, what it refuses is a
  # space, and the end is cut. If that leaves nothing, the tag is the profile's name.
  purpose = can(regex("^[a-zA-Z0-9 _.:/=+@-]{0,256}$", var.description)) ? var.description : coalesce(
    trimspace(regex("^.{0,256}", trimspace(replace(var.description, "/[^a-zA-Z0-9_.:/=+@-]+/", " ")))),
    var.name,
  )
}

data "aws_partition" "current" {}

data "aws_region" "current" {}

data "aws_caller_identity" "current" {}

resource "aws_bedrock_inference_profile" "this" {
  region = local.region
  name   = var.name

  # The resource's own description is left out on purpose: to change it replaces the profile.

  model_source {
    copy_from = local.source_arn
  }

  tags = merge({
    Purpose = local.purpose
  }, local.classification_tag)

  # Its users get the new profile before the old one goes. Two may have one name.
  # IAM takes a while to use their new policy, so calls can be refused until then,
  # mostly for seconds. Whoever calls a model should try again.
  lifecycle {
    create_before_destroy = true

    # Only AWS knows the Regions of a cross-Region profile, and it says them of this one once it is there. So a new one
    # stops the deployment here, before any function gets leave to use it. After that a plan finds it.
    postcondition {
      condition = local.refuse_others ? alltrue([
        for m in self.models : contains(local.accepted_regions, split(":", m.model_arn)[3])
      ]) : true
      error_message = join(" ", [
        "The model ${var.name} (${var.model}) works in Regions where the classification of its data does not let it be:",
        "${join(", ", [for r in distinct([for m in self.models : split(":", m.model_arn)[3]]) : coalesce(r, "any Region") if !contains(local.accepted_regions, r)])}.",
        "Use another model. Or if the data may go there, add them to the regions of the classification, or to an exception with accepted_regions, in a policy/data-classification.",
      ])
    }
  }
}

locals {
  # Those that are no error: the classification's, and those that an exception accepts, with a warning or without.
  accepted_regions = var.regions == null ? [] : concat(var.regions.allowed, var.regions.accepted)
  refuse_others    = var.regions == null ? false : var.regions.level == "error"
  warn_of_others   = var.regions == null ? false : var.regions.level == "warning"
  warn_of_some     = var.regions == null ? false : length(var.regions.accepted) > 0
}

# The same where the project has it as a warning, which a check gives without stopping anything.
check "regions" {
  assert {
    condition = local.warn_of_others || local.warn_of_some ? alltrue([
      for m in aws_bedrock_inference_profile.this.models :
      contains(var.regions.allowed, split(":", m.model_arn)[3]) || !local.warn_of_others && !contains(var.regions.accepted, split(":", m.model_arn)[3])
    ]) : true
    error_message = join(" ", [
      "The model ${var.name} (${var.model}) also works in Regions outside those of the classification of its data.",
      "It works in ${join(", ", distinct([for m in aws_bedrock_inference_profile.this.models : coalesce(split(":", m.model_arn)[3], "any Region")]))}.",
      "The project's policy/data-classification has this as a warning.",
    ])
  }
}

locals {
  actions = ["bedrock:InvokeModel", "bedrock:InvokeModelWithResponseStream"]

  # A call through a profile needs leave for the profile, and for the model in each Region
  # that the profile may send it to. This holds the second to calls through this profile: the
  # model alone stays closed.
  #
  # The key has this profile's ARN when the profile wraps a cross-Region one, too, and not
  # that one's (tried in AWS with an au. profile, December 2026: it is not documented).
  through_this_profile = {
    StringEquals = { "bedrock:InferenceProfileArn" = aws_bedrock_inference_profile.this.arn }
  }

  policy = {
    Version = "2012-10-17"
    Statement = [
      {
        Effect   = "Allow"
        Action   = local.actions
        Resource = aws_bedrock_inference_profile.this.arn
      },
      {
        Effect = "Allow"
        Action = local.actions
        # As AWS reports them, each with its Region. For a global profile, one has none.
        Resource  = aws_bedrock_inference_profile.this.models[*].model_arn
        Condition = local.through_this_profile
      },
    ]
  }
}
