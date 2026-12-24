terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

resource "aws_s3_bucket" "this" {
  bucket = var.name
  # An account-local name already ends -<account>-<region>-an; S3 also needs to
  # be told which namespace it is in. null, not "global", for the rest: the
  # request is then the plain one for a global bucket.
  bucket_namespace = var.account_local ? "account-regional" : null

  # force_destroy is deliberately absent: a replaced or removed bucket that
  # still holds objects must fail the apply, never lose them.

  tags = {
    Purpose = var.description
  }
}

resource "aws_s3_bucket_public_access_block" "this" {
  bucket                  = aws_s3_bucket.this.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true

  # Terraform destroys this before the bucket. If the bucket then cannot be
  # deleted, because it holds objects, it would be left without these settings.
  # So they are never removed on their own; they go when the bucket does.
  skip_destroy = true
}

# Until this is on, S3 ignores the bucket's tags in permission checks, and the
# apply role may change only what carries this project's and environment's tags.
# So anything added to the bucket later (a policy, versioning, lifecycle rules)
# must depend on this resource. The bucket, its public access block and its
# deletion do not: the role is held to the bucket's name for those.
resource "aws_s3_bucket_abac" "this" {
  bucket = aws_s3_bucket.this.bucket

  abac_status {
    status = "Enabled"
  }
}
