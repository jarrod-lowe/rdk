package main

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jarrod-lowe/rdk/internal/kind/aimodel"
	"github.com/jarrod-lowe/rdk/internal/kind/alarms"
	"github.com/jarrod-lowe/rdk/internal/kind/browsertests"
	"github.com/jarrod-lowe/rdk/internal/kind/cdnnumbers"
	"github.com/jarrod-lowe/rdk/internal/kind/deploytests"
	"github.com/jarrod-lowe/rdk/internal/kind/dnszone"
	"github.com/jarrod-lowe/rdk/internal/kind/dynamodbtable"
	"github.com/jarrod-lowe/rdk/internal/kind/httpapi"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/kind/liveupdates"
	"github.com/jarrod-lowe/rdk/internal/kind/queue"
	"github.com/jarrod-lowe/rdk/internal/kind/s3bucket"
	"github.com/jarrod-lowe/rdk/internal/kind/secret"
	"github.com/jarrod-lowe/rdk/internal/kind/vectorbucket"
)

// s3ModuleTests are run by `terraform test` against the s3-bucket module, with a
// mocked provider: nothing reaches AWS. There is one file for each setting:
// runs in one file share state, and the mock knows nothing of the attributes
// that force a new bucket, so a second run would see the first one's namespace.
//
// The global case's mock gives the namespace a marker when the configuration
// leaves it unset, so "not set at all" can be told from "set to global". Only
// that case has it: OpenTofu refuses a default for a value the configuration
// sets.
var s3ModuleTests = map[string]string{
	"account_local.tftest.hcl": `
mock_provider "aws" {}

variables {
  description = "d"
}

run "account_local" {
  variables {
    name          = "demo-dev-photos-123456789012-ap-southeast-2-an"
    account_local = true
  }
  assert {
    condition     = aws_s3_bucket.this.bucket == "demo-dev-photos-123456789012-ap-southeast-2-an"
    error_message = "the module changed the name"
  }
  assert {
    condition     = aws_s3_bucket.this.bucket_namespace == "account-regional"
    error_message = "the bucket is not in the account regional namespace"
  }
  assert {
    condition     = aws_s3_bucket_abac.this.bucket == aws_s3_bucket.this.bucket && aws_s3_bucket_abac.this.abac_status[0].status == "Enabled"
    error_message = "the bucket's tags do not count for access control, so the apply role could not be held to them"
  }
  assert {
    condition     = aws_s3_bucket_public_access_block.this.skip_destroy == true
    error_message = "a failed replacement would leave the bucket without its public access block"
  }
}
`,
	// A new bucket's ARN is known before the bucket is made.
	"plan.tftest.hcl": `
mock_provider "aws" {
  mock_data "aws_partition" {
    defaults = { partition = "aws-cn" }
  }
}

run "new" {
  command = plan
  variables {
    name          = "demo-dev-photos-123456789012"
    description   = "d"
    account_local = false
  }
  assert {
    condition     = output.arn == "arn:aws-cn:s3:::demo-dev-photos-123456789012"
    error_message = "the ARN is not the bucket's"
  }
}
`,
	// What a bucket has with nothing said.
	"defaults.tftest.hcl": `
mock_provider "aws" {
  mock_data "aws_partition" {
    defaults = { partition = "aws" }
  }
}

run "defaults" {
  command = plan
  variables {
    name          = "demo-dev-photos-123456789012"
    description   = "d"
    account_local = false
  }
  assert {
    condition     = aws_s3_bucket_versioning.this[0].versioning_configuration[0].status == "Enabled"
    error_message = "the bucket has no versions"
  }
  assert {
    condition     = length(aws_s3_bucket_object_lock_configuration.this) == 0
    error_message = "files are locked"
  }
  assert {
    condition     = [for r in aws_s3_bucket_lifecycle_configuration.this.rule : r.id] == ["unfinished uploads", "storage", "markers of deleted files", "old versions"]
    error_message = "the rules are not those that the README promises"
  }
  assert {
    condition     = alltrue([for r in aws_s3_bucket_lifecycle_configuration.this.rule : r.status == "Enabled"])
    error_message = "a rule is off"
  }
  assert {
    condition     = aws_s3_bucket_lifecycle_configuration.this.rule[0].abort_incomplete_multipart_upload[0].days_after_initiation == 7
    error_message = "unfinished uploads are not removed after 7 days"
  }
  assert {
    condition     = [for t in aws_s3_bucket_lifecycle_configuration.this.rule[1].transition : [t.days, t.storage_class]] == [[0, "INTELLIGENT_TIERING"]]
    error_message = "files do not go to Intelligent-Tiering on the first day"
  }
  assert {
    condition     = aws_s3_bucket_lifecycle_configuration.this.transition_default_minimum_object_size == "all_storage_classes_128K"
    error_message = "small files would be moved, which costs more than it saves"
  }
  assert {
    condition     = aws_s3_bucket_lifecycle_configuration.this.rule[2].expiration[0].expired_object_delete_marker
    error_message = "the markers of deleted files stay"
  }
  assert {
    condition     = aws_s3_bucket_lifecycle_configuration.this.rule[3].noncurrent_version_expiration[0].noncurrent_days == 30
    error_message = "old versions are not removed after 30 days"
  }
  assert {
    condition = jsondecode(aws_s3_bucket_policy.this.policy).Statement == [{
      Sid       = "OnlyHTTPS"
      Effect    = "Deny"
      Principal = "*"
      Action    = "s3:*"
      Resource  = ["arn:aws:s3:::demo-dev-photos-123456789012", "arn:aws:s3:::demo-dev-photos-123456789012/*"]
      Condition = { Bool = { "aws:SecureTransport" = "false" } }
    }]
    error_message = "plain HTTP is not refused for the bucket and its files"
  }
}
`,
	// The rules for old versions stay without versions: a bucket that had them has old ones.
	"settings.tftest.hcl": `
mock_provider "aws" {}

run "settings" {
  command = plan
  variables {
    name          = "demo-dev-mail-123456789012"
    description   = "d"
    account_local = false
    versions      = false
    retention     = { remove_after_days = 365, remove_old_versions_after_days = 14 }
    storage       = { class = "glacier-instant" }
    folders = {
      purges     = { remove_after_days = 90 }
      "mail/raw" = { remove_after_days = "never", remove_old_versions_after_days = 1 }
    }
  }
  assert {
    condition     = length(aws_s3_bucket_versioning.this) == 0
    error_message = "the bucket has versions"
  }
  assert {
    condition = { for r in aws_s3_bucket_lifecycle_configuration.this.rule : r.id => [r.filter[0].prefix, r.expiration[0].days] if startswith(r.id, "files") } == {
      "files"            = ["", 365]
      "files in purges/" = ["purges/", 90]
    }
    error_message = "files are not removed when they should be"
  }
  assert {
    condition = { for r in aws_s3_bucket_lifecycle_configuration.this.rule : r.id => [r.filter[0].prefix, r.noncurrent_version_expiration[0].noncurrent_days] if startswith(r.id, "old versions") } == {
      "old versions"              = ["", 14]
      "old versions in mail/raw/" = ["mail/raw/", 1]
    }
    error_message = "old versions are not removed when they should be"
  }
  assert {
    condition     = aws_s3_bucket_lifecycle_configuration.this.rule[1].transition != null && one(aws_s3_bucket_lifecycle_configuration.this.rule[1].transition).storage_class == "GLACIER_IR"
    error_message = "files do not go to Glacier Instant Retrieval"
  }
}

run "never" {
  command = plan
  variables {
    name          = "demo-dev-mail-123456789012"
    description   = "d"
    account_local = false
    retention     = { remove_after_days = "never", remove_old_versions_after_days = "never" }
  }
  assert {
    condition     = length(aws_s3_bucket_lifecycle_configuration.this.rule) == 3
    error_message = "something is removed that should be kept"
  }
}
`,
	"lock.tftest.hcl": `
mock_provider "aws" {}

variables {
  name          = "demo-dev-mail-123456789012"
  description   = "d"
  account_local = false
}

run "governance" {
  command = plan
  variables {
    lock = { mode = "governance", days = 30 }
  }
  assert {
    condition     = [for r in one(aws_s3_bucket_object_lock_configuration.this).rule[0].default_retention : [r.mode, r.days]] == [["GOVERNANCE", 30]]
    error_message = "new files are not locked for 30 days"
  }
}

run "compliance" {
  command = plan
  variables {
    lock = { mode = "compliance", days = 1 }
  }
  assert {
    condition     = [for r in one(aws_s3_bucket_object_lock_configuration.this).rule[0].default_retention : [r.mode, r.days]] == [["COMPLIANCE", 1]]
    error_message = "new files are not locked for a day"
  }
}

run "disabled" {
  command = plan
  variables {
    lock = { mode = "disabled", days = null }
  }
  assert {
    condition     = length(aws_s3_bucket_object_lock_configuration.this) == 0
    error_message = "files are locked"
  }
}
`,
	// One CDN may read and list, and nobody else gets anything.
	"cdn.tftest.hcl": `
mock_provider "aws" {
  mock_data "aws_partition" {
    defaults = { partition = "aws" }
  }
}

run "cdn" {
  variables {
    name          = "demo-dev-site-123456789012"
    description   = "d"
    account_local = false
    cdn_arn       = "arn:aws:cloudfront::123456789012:distribution/E1"
  }
  assert {
    condition = jsondecode(aws_s3_bucket_policy.this.policy).Statement == [
      {
        Sid       = "OnlyHTTPS"
        Effect    = "Deny"
        Principal = "*"
        Action    = "s3:*"
        Resource  = ["arn:aws:s3:::demo-dev-site-123456789012", "arn:aws:s3:::demo-dev-site-123456789012/*"]
        Condition = { Bool = { "aws:SecureTransport" = "false" } }
      },
      {
        Sid       = "ListByCDN"
        Effect    = "Allow"
        Principal = { Service = "cloudfront.amazonaws.com" }
        Action    = "s3:ListBucket"
        Resource  = "arn:aws:s3:::demo-dev-site-123456789012"
        Condition = { StringEquals = { "AWS:SourceArn" = "arn:aws:cloudfront::123456789012:distribution/E1" } }
      },
      {
        Sid       = "ReadByCDN"
        Effect    = "Allow"
        Principal = { Service = "cloudfront.amazonaws.com" }
        Action    = "s3:GetObject"
        Resource  = "arn:aws:s3:::demo-dev-site-123456789012/*"
        Condition = { StringEquals = { "AWS:SourceArn" = "arn:aws:cloudfront::123456789012:distribution/E1" } }
      },
    ]
    error_message = "the policy is ${aws_s3_bucket_policy.this.policy}"
  }
  assert {
    condition     = aws_s3_bucket_public_access_block.this.block_public_policy && aws_s3_bucket_public_access_block.this.restrict_public_buckets
    error_message = "a CDN opens the bucket itself"
  }
}
`,
	// The web pages that may use the bucket, and what they can do. With nothing said there are none.
	"cors.tftest.hcl": `
mock_provider "aws" {}

variables {
  name          = "demo-dev-files-123456789012"
  description   = "d"
  account_local = false
}

run "none" {
  command = plan
  assert {
    condition     = length(aws_s3_bucket_cors_configuration.this) == 0
    error_message = "a web page may use a bucket that lists none"
  }
}

run "empty" {
  command = plan
  variables {
    cors_origins = []
  }
  assert {
    condition     = length(aws_s3_bucket_cors_configuration.this) == 0
    error_message = "an empty list is not for no page"
  }
}

run "listed" {
  command = plan
  variables {
    cors_origins = ["https://app.example.com", "http://localhost:5173"]
  }
  assert {
    condition     = aws_s3_bucket_cors_configuration.this[0].bucket == "demo-dev-files-123456789012" && length(aws_s3_bucket_cors_configuration.this[0].cors_rule) == 1
    error_message = "there is not one rule for the bucket"
  }
  assert {
    condition     = one(aws_s3_bucket_cors_configuration.this[0].cors_rule).allowed_origins == toset(["https://app.example.com", "http://localhost:5173"])
    error_message = "the pages are not those that are listed"
  }
  assert {
    condition     = one(aws_s3_bucket_cors_configuration.this[0].cors_rule).allowed_methods == toset(["GET", "HEAD", "PUT"])
    error_message = "a page cannot upload and read, or can do more"
  }
  assert {
    condition     = one(aws_s3_bucket_cors_configuration.this[0].cors_rule).allowed_headers == toset(["*"])
    error_message = "a page cannot send every header that a link is signed for"
  }
  assert {
    condition = toset(one(aws_s3_bucket_cors_configuration.this[0].cors_rule).expose_headers) == toset(concat(["ETag", "Content-Range", "Accept-Ranges"],
    [for c in ["crc32", "crc32c", "crc64nvme", "md5", "sha1", "sha256", "sha512", "type", "xxhash128", "xxhash3", "xxhash64"] : "x-amz-checksum-${c}"]))
    error_message = "a page cannot read the headers that it needs, or can read others"
  }
  assert {
    condition     = one(aws_s3_bucket_cors_configuration.this[0].cors_rule).max_age_seconds == 7200
    error_message = "browsers do not remember the check for 2 hours"
  }
  assert {
    condition     = aws_s3_bucket_public_access_block.this.block_public_policy && aws_s3_bucket_public_access_block.this.restrict_public_buckets
    error_message = "a web page opens the bucket itself"
  }
}
`,
	"global.tftest.hcl": `
mock_provider "aws" {
  mock_resource "aws_s3_bucket" {
    defaults = {
      bucket_namespace = "left-unset"
    }
  }
}

variables {
  description = "d"
}

run "global" {
  variables {
    name          = "demo-dev-photos-123456789012"
    account_local = false
  }
  assert {
    condition     = aws_s3_bucket.this.bucket == "demo-dev-photos-123456789012"
    error_message = "the module changed the name"
  }
  assert {
    condition     = aws_s3_bucket.this.bucket_namespace == "left-unset"
    error_message = "the module set a namespace for a global bucket"
  }
  assert {
    condition     = aws_s3_bucket_abac.this.bucket == aws_s3_bucket.this.bucket && aws_s3_bucket_abac.this.abac_status[0].status == "Enabled"
    error_message = "the bucket's tags do not count for access control, so the apply role could not be held to them"
  }
  assert {
    condition     = aws_s3_bucket_public_access_block.this.skip_destroy == true
    error_message = "a failed replacement would leave the bucket without its public access block"
  }
}
`,
}

// keyedBucketTest is a bucket with a key, and one without.
const keyedBucketTest = `
mock_provider "aws" {}

variables {
  name          = "demo-dev-photos-123456789012"
  account_local = false
  description   = "d"
}

run "without" {
  command = plan
  assert {
    condition     = length(aws_s3_bucket_server_side_encryption_configuration.this) == 0 && output.encryption_key_arn == null
    error_message = "a bucket with no key has one"
  }
}

run "with" {
  command = plan
  variables {` + aKey + `
  }
  assert {
    condition     = one(aws_s3_bucket_server_side_encryption_configuration.this[0].rule).bucket_key_enabled && one(one(aws_s3_bucket_server_side_encryption_configuration.this[0].rule).apply_server_side_encryption_by_default).sse_algorithm == "aws:kms"
    error_message = "the files are not encrypted with KMS and a Bucket Key"
  }
  assert {
    condition     = one(one(aws_s3_bucket_server_side_encryption_configuration.this[0].rule).apply_server_side_encryption_by_default).kms_master_key_id == var.encryption_key.arn && output.encryption_key_arn == var.encryption_key.arn
    error_message = "the files do not have the key"
  }
}

run "before" {
  command = plan
  variables {` + oldKeys + `
  }
  assert {
    condition     = length(aws_s3_bucket_server_side_encryption_configuration.this) == 0 && output.old_encryption_key_arns == tomap(var.old_encryption_keys)
    error_message = "an old key counts as the bucket's key"
  }
}
`

// TestS3BucketModule applies the module, for both settings of account_local,
// with the real terraform (or tofu) and a mocked provider: the name and
// namespace are right, access control by tag is on, and the public access block
// is kept on destroy.
func TestS3BucketModule(t *testing.T) {
	t.Parallel()
	s3ModuleTests["key.tftest.hcl"] = keyedBucketTest
	testModule(t, s3bucket.New().ModuleFS(), s3ModuleTests)
}

// tableModuleTests, likewise. TestATableThroughItsChanges has the rest, with the real
// provider.
var tableModuleTests = map[string]string{
	"defaults.tftest.hcl": tableTest(`description = "Accounts, threads"`, `
  assert {
    condition     = aws_dynamodb_table.this.name == "demo-dev-main" && aws_dynamodb_table.this.hash_key == "PK" && aws_dynamodb_table.this.range_key == "SK"
    error_message = "the name or the keys are not what was asked for"
  }
  assert {
    condition     = toset([for a in aws_dynamodb_table.this.attribute : "${a.name} ${a.type}"]) == toset(["PK S", "SK S"])
    error_message = "the keys are not text"
  }
  assert {
    condition     = aws_dynamodb_table.this.deletion_protection_enabled
    error_message = "the table can be deleted by mistake"
  }
  assert {
    condition     = aws_dynamodb_table.this.billing_mode == "PAY_PER_REQUEST" && one(aws_dynamodb_table.this.on_demand_throughput).max_read_request_units == 12000 && one(aws_dynamodb_table.this.on_demand_throughput).max_write_request_units == 4000
    error_message = "the table is not on-demand, or has no ceiling"
  }
  assert {
    condition     = one(aws_dynamodb_table.this.ttl).attribute_name == "ttl" && one(aws_dynamodb_table.this.ttl).enabled
    error_message = "rows do not expire"
  }
  assert {
    condition     = one(aws_dynamodb_table.this.point_in_time_recovery).enabled && one(aws_dynamodb_table.this.point_in_time_recovery).recovery_period_in_days == 35
    error_message = "there are no backups for 35 days"
  }
  assert {
    condition     = aws_dynamodb_table.this.tags.Purpose == "Accounts threads"
    error_message = "the tag is ${aws_dynamodb_table.this.tags.Purpose}"
  }`),
	"provisioned.tftest.hcl": tableTest(`
    description         = "Sessions: a/b +1=2 é_.-"
    deletion_protection = false
    capacity            = { mode = "provisioned", read_units = 20, write_units = 10, max_read_units = null }
    backup              = { days = "none" }`, `
  assert {
    condition     = aws_dynamodb_table.this.billing_mode == "PROVISIONED" && aws_dynamodb_table.this.read_capacity == 20 && aws_dynamodb_table.this.write_capacity == 10
    error_message = "the levels are not what the policy says"
  }
  assert {
    condition     = length(aws_dynamodb_table.this.on_demand_throughput) == 0
    error_message = "a provisioned table has ceilings, which AWS refuses"
  }
  assert {
    condition     = !aws_dynamodb_table.this.deletion_protection_enabled
    error_message = "the table is still protected"
  }
  assert {
    condition     = !one(aws_dynamodb_table.this.point_in_time_recovery).enabled
    error_message = "there are backups, and the policy says none"
  }
  assert {
    condition     = aws_dynamodb_table.this.tags.Purpose == var.description
    error_message = "a description that AWS takes was changed: ${aws_dynamodb_table.this.tags.Purpose}"
  }`),
	"silent.tftest.hcl": tableTest(`description = "Rows"`, `
  assert {
    condition     = !one(aws_dynamodb_table.this.server_side_encryption).enabled && output.encryption_key_arn == null
    error_message = "a table with no key has one"
  }
  assert {
    condition     = aws_dynamodb_table.this.stream_enabled == false && length(aws_lambda_function.relay) + length(aws_sqs_queue.waiting) + length(aws_iam_role.relay) + length(output.dashboard.alarms) == 0
    error_message = "a table that sends nothing has a stream or a relay"
  }`),
	"relay.zip": "not really a zip",
	"key.tftest.hcl": applied(relayTest(aKey+`
    bus_keys = { events = "arn:aws-cn:kms:cn-north-1:123456789012:key/bus" }`, `
  assert {
    condition     = one(aws_dynamodb_table.this.server_side_encryption).enabled && one(aws_dynamodb_table.this.server_side_encryption).kms_key_arn == var.encryption_key.arn && output.encryption_key_arn == var.encryption_key.arn
    error_message = "the table does not have the key"
  }
  assert {
    condition     = aws_sqs_queue.waiting[0].kms_master_key_id == var.encryption_key.arn && aws_sqs_queue.unsent[0].kms_master_key_id == var.encryption_key.arn
    error_message = "a queue of the relay does not have the key"
  }
  assert {
    condition = { for s in data.aws_iam_policy_document.relay[0].statement : one(one(s.condition).values) => "${one(s.resources)} ${join(" ", sort(s.actions))} ${one(s.condition).test} ${one(s.condition).variable}" if startswith(sort(s.actions)[0], "kms:") } == {
      "dynamodb.*.amazonaws.com" = "${var.encryption_key.arn} kms:Decrypt StringLike kms:ViaService"
      "sqs.*.amazonaws.com"      = "${var.encryption_key.arn} kms:Decrypt kms:GenerateDataKey StringLike kms:ViaService"
      "events.*.amazonaws.com"   = "arn:aws-cn:kms:cn-north-1:123456789012:key/bus kms:Decrypt StringLike kms:ViaService"
    }
    error_message = "the relay cannot use the keys that it needs, or can do more with them"
  }`)),
	"old-keys.tftest.hcl": applied(relayTest(oldKeys, `
  assert {
    condition     = `+fmt.Sprintf(onlyOldKeys, "data.aws_iam_policy_document.relay[0]")+` == ["arn:aws-cn:kms:cn-north-1:123456789012:key/b arn:aws-cn:kms:cn-north-1:123456789012:key/c kms:Decrypt StringLike kms:ViaService dynamodb.*.amazonaws.com sqs.*.amazonaws.com"]
    error_message = "the relay cannot read what is from before, or can do more with the old keys"
  }
  assert {
    condition     = !one(aws_dynamodb_table.this.server_side_encryption).enabled && output.old_encryption_key_arns == tomap(var.old_encryption_keys)
    error_message = "an old key counts as the table's key"
  }`)),
	"events.tftest.hcl": applied(relayTest("", `
  assert {
    condition     = aws_dynamodb_table.this.stream_enabled && aws_dynamodb_table.this.stream_view_type == "NEW_AND_OLD_IMAGES"
    error_message = "the table has no stream with both copies"
  }
  assert {
    condition     = aws_iam_role.relay[0].permissions_boundary == "arn:aws-cn:iam::123456789012:policy/limits-of-dev" && aws_iam_role.relay[0].path == "/teams/dev/"
    error_message = "the role is not one that the apply role can make: ${aws_iam_role.relay[0].permissions_boundary}"
  }
  assert {
    condition     = toset(flatten([for s in data.aws_iam_policy_document.relay[0].statement : s.actions if contains(s.resources, "*")])) == toset(["dynamodb:ListStreams"])
    error_message = "something other than ListStreams is allowed on everything"
  }
  assert {
    condition     = one([for s in data.aws_iam_policy_document.relay[0].statement : s if contains(s.actions, "events:PutRawEvents")]).resources == toset(values(var.buses))
    error_message = "the relay cannot send to its two buses, or to more"
  }
  assert {
    condition     = !anytrue([for s in data.aws_iam_policy_document.relay[0].statement : anytrue([for a in s.actions : contains(["dynamodb:GetItem", "dynamodb:Query", "dynamodb:Scan", "dynamodb:PutItem"], a)])])
    error_message = "the relay can use the table"
  }
  assert {
    condition     = aws_lambda_function.relay[0].environment[0].variables == tomap({ BUSES = jsonencode(var.buses), KEEP_TRYING = "{}", WAITING_QUEUE = aws_sqs_queue.waiting[0].url, UNSENT_QUEUE = aws_sqs_queue.unsent[0].url })
    error_message = "the relay's variables are ${jsonencode(aws_lambda_function.relay[0].environment[0].variables)}"
  }
  assert {
    condition     = toset([for f in one(aws_lambda_event_source_mapping.stream[0].filter_criteria).filter : f.pattern]) == toset(var.relay.filters)
    error_message = "the filters are not there"
  }
  assert {
    condition     = aws_lambda_event_source_mapping.stream[0].starting_position == "TRIM_HORIZON" && aws_lambda_event_source_mapping.stream[0].maximum_retry_attempts == -1 && aws_lambda_event_source_mapping.stream[0].maximum_record_age_in_seconds == -1 && aws_lambda_event_source_mapping.stream[0].bisect_batch_on_function_error && contains(aws_lambda_event_source_mapping.stream[0].function_response_types, "ReportBatchItemFailures") && contains(aws_lambda_event_source_mapping.waiting[0].function_response_types, "ReportBatchItemFailures")
    error_message = "a change can be given up"
  }
  assert {
    condition     = alltrue([for q in [aws_sqs_queue.waiting[0], aws_sqs_queue.unsent[0]] : q.message_retention_seconds == 1209600 && q.max_message_size == 1048576 && q.tags["rdk:deletable"] == "true"])
    error_message = "a queue does not keep each event for 14 days, or cannot be deleted"
  }
  assert {
    condition     = jsondecode(aws_sqs_queue_redrive_policy.waiting[0].redrive_policy).maxReceiveCount > 27
    error_message = "SQS gives up before the relay does"
  }
  assert {
    condition     = alltrue([for a in [aws_cloudwatch_metric_alarm.unsent[0], aws_cloudwatch_metric_alarm.waiting[0], aws_cloudwatch_metric_alarm.behind[0], aws_cloudwatch_metric_alarm.relay_errors[0]] : a.alarm_actions == toset([var.alarm_topic]) && a.ok_actions == toset([var.alarm_topic]) && a.actions_enabled && length(a.alarm_description) < 1024])
    error_message = "an alarm tells nobody"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.behind[0].threshold == 900000 && aws_cloudwatch_metric_alarm.waiting[0].evaluation_periods == 15 && length(output.dashboard.alarms) == 4
    error_message = "the limits are not the default ones, or the dashboard lacks an alarm"
  }`)),
	"events-policy.tftest.hcl": applied(relayTest(`
    retries = { "events/a" = { keep_trying_minutes = 60 }, "other/b" = { keep_trying_minutes = 1440 } }
    logs    = { keep_days = 7, classification = "internal", encryption_key_arn = "arn:aws-cn:kms:cn-north-1:123456789012:key/a" }
    alarm   = { unsent = 3, waiting_minutes = 60, behind_minutes = 1, relay_errors = 5, send = false }`, `
  assert {
    condition     = aws_cloudwatch_log_group.relay[0].retention_in_days == 7 && aws_cloudwatch_log_group.relay[0].kms_key_id == var.logs.encryption_key_arn && aws_cloudwatch_log_group.relay[0].tags == tomap({ "rdk:classification" = "internal" })
    error_message = "the settings of the relay's log are not used"
  }
  assert {
    condition     = aws_lambda_function.relay[0].environment[0].variables["KEEP_TRYING"] == jsonencode({ "events/a" = 60 })
    error_message = "the relay does not try for as long as the policy says: ${aws_lambda_function.relay[0].environment[0].variables["KEEP_TRYING"]}"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.unsent[0].threshold == 3 && aws_cloudwatch_metric_alarm.waiting[0].evaluation_periods == 60 && aws_cloudwatch_metric_alarm.behind[0].threshold == 60000 && aws_cloudwatch_metric_alarm.relay_errors[0].threshold == 5
    error_message = "the limits are not the policy's"
  }
  assert {
    condition     = !anytrue([for a in [aws_cloudwatch_metric_alarm.unsent[0], aws_cloudwatch_metric_alarm.waiting[0], aws_cloudwatch_metric_alarm.behind[0], aws_cloudwatch_metric_alarm.relay_errors[0]] : a.actions_enabled])
    error_message = "an alarm sends messages that nobody wants"
  }`)),
	"every-change.tftest.hcl": applied(strings.Replace(relayTest("", `
  assert {
    condition     = length(aws_lambda_event_source_mapping.stream[0].filter_criteria) == 0
    error_message = "there is an empty filter"
  }`), `filters = ["{\"a\":1}", "{\"b\":2}"]`, "filters = []", 1)),
	"unlimited.tftest.hcl": tableTest(`
    description = "@,!"
    capacity    = { max_read_units = "unlimited", max_write_units = "500" }
    backup      = { days = 7 }`, `
  assert {
    condition     = one(aws_dynamodb_table.this.on_demand_throughput).max_read_request_units == -1 && one(aws_dynamodb_table.this.on_demand_throughput).max_write_request_units == 500
    error_message = "unlimited is not -1"
  }
  assert {
    condition     = one(aws_dynamodb_table.this.point_in_time_recovery).enabled && one(aws_dynamodb_table.this.point_in_time_recovery).recovery_period_in_days == 7
    error_message = "the backups are not for 7 days"
  }
  assert {
    condition     = aws_dynamodb_table.this.tags.Purpose == "demo-dev-main"
    error_message = "with nothing left of a description, the tag is not the table's name: ${aws_dynamodb_table.this.tags.Purpose}"
  }`),
	"long.tftest.hcl": tableTest(`description = join("", [for i in range(300) : "é"])`, `
  assert {
    condition     = aws_dynamodb_table.this.tags.Purpose == join("", [for i in range(256) : "é"])
    error_message = "the tag is not cut at 256 characters"
  }`),
}

// tableRelay is a table that sends two events, to two buses.
const tableRelay = `
    description = "Orders"
    relay_names = ` + relayNamesInput + `
    relay       = { events = ["events/a", "other/b"], filters = ["{\"a\":1}", "{\"b\":2}"], zip_path = "relay.zip" }
    buses       = { events = "arn:aws-cn:events:cn-north-1:123456789012:event-busv2/demo-dev-events/1", other = "arn:aws-cn:events:cn-north-1:123456789012:event-busv2/demo-dev-other/1" }
    role_path          = "/teams/dev/"
    role_boundary_name = "limits-of-dev"
    alarm_topic        = "arn:aws-cn:sns:cn-north-1:123456789012:on-call"`

// relayMocks is for command = apply, which also shows that Terraform can order it all, and then
// delete it.
const relayMocks = `
mock_provider "aws" {
  mock_data "aws_partition" {
    defaults = { partition = "aws-cn" }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  mock_data "aws_iam_policy_document" {
    defaults = { json = "{}" }
  }
  mock_resource "aws_dynamodb_table" {
    defaults = { stream_arn = "arn:aws-cn:dynamodb:cn-north-1:123456789012:table/demo-dev-main/stream/x" }
  }
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws-cn:iam::123456789012:role/teams/dev/demo-dev-main-relay" }
  }
  mock_resource "aws_lambda_function" {
    defaults = { arn = "arn:aws-cn:lambda:cn-north-1:123456789012:function:demo-dev-main-relay" }
  }
  mock_resource "aws_cloudwatch_log_group" {
    defaults = { arn = "arn:aws-cn:logs:cn-north-1:123456789012:log-group:/demo/dev/main/relay" }
  }
  mock_resource "aws_sqs_queue" {
    defaults = { arn = "arn:aws-cn:sqs:cn-north-1:123456789012:queue", url = "https://sqs.example/queue" }
  }
}
`

func relayTest(variables, asserts string) string {
	return relayMocks + strings.Replace(tableTest(tableRelay+variables, asserts), "mock_provider \"aws\" {}", "", 1)
}

func applied(test string) string {
	return strings.Replace(test, "command = plan", "command = apply", 1)
}

func tableTest(variables, asserts string) string {
	return `
mock_provider "aws" {}

run "table" {
  command = plan
  variables {
    name          = "demo-dev-main"
    partition_key = "PK"
    sort_key      = "SK"
    expiry        = "ttl"
    ` + variables + `
  }
` + asserts + `
}
`
}

func TestTableModule(t *testing.T) {
	t.Parallel()
	testModule(t, dynamodbtable.New().ModuleFS(), tableModuleTests)
}

// vectorModuleTests, likewise. TestAVectorBucketWithIndexes has the rest, with the real provider.
var vectorModuleTests = map[string]string{
	"plain.tftest.hcl": vectorTest(`"Finds notes, by meaning"`, `
  assert {
    condition     = aws_s3vectors_vector_bucket.this.vector_bucket_name == "demo-dev-search"
    error_message = "the name is not what was asked for"
  }
  assert {
    condition     = aws_s3vectors_vector_bucket.this.tags.Purpose == "Finds notes by meaning"
    error_message = "the tag is ${aws_s3vectors_vector_bucket.this.tags.Purpose}"
  }`),
	"kept.tftest.hcl": vectorTest(`"Notes: a/b +1=2 é_.-@"`, `
  assert {
    condition     = aws_s3vectors_vector_bucket.this.tags.Purpose == var.description
    error_message = "a description that AWS takes was changed: ${aws_s3vectors_vector_bucket.this.tags.Purpose}"
  }`),
	"nothing.tftest.hcl": vectorTest(`",!"`, `
  assert {
    condition     = aws_s3vectors_vector_bucket.this.tags.Purpose == "demo-dev-search"
    error_message = "with nothing left of a description, the tag is not the bucket's name: ${aws_s3vectors_vector_bucket.this.tags.Purpose}"
  }`),
	"long.tftest.hcl": vectorTest(`join("", [for i in range(300) : "é"])`, `
  assert {
    condition     = aws_s3vectors_vector_bucket.this.tags.Purpose == join("", [for i in range(256) : "é"])
    error_message = "the tag is not cut at 256 characters"
  }`),
}

func vectorTest(description, asserts string) string {
	return `
mock_provider "aws" {}

run "bucket" {
  command = plan
  variables {
    name        = "demo-dev-search"
    description = ` + description + `
  }
` + asserts + `
}
`
}

func TestVectorBucketModule(t *testing.T) {
	t.Parallel()
	testModule(t, vectorbucket.New().ModuleFS(), vectorModuleTests)
}

// lambdaModuleTests, likewise. The mocked data sources give text that is no
// policy, so the ones a real resource checks are given here.
var lambdaModuleTests = map[string]string{
	"function.zip": "not really a zip",
	"role.tftest.hcl": `
mock_provider "aws" {
  mock_data "aws_partition" {
    defaults = { partition = "aws-cn" }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  mock_data "aws_region" {
    defaults = { region = "cn-north-1" }
  }
  mock_data "aws_iam_policy_document" {
    defaults = { json = "{}" }
  }
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws-cn:iam::123456789012:role/teams/dev/demo-dev-api" }
  }
  mock_resource "aws_lambda_function" {
    defaults = { arn = "arn:aws-cn:lambda:cn-north-1:123456789012:function:demo-dev-api", version = "7" }
  }
}

run "role" {
  variables {
    name               = "demo-dev-api"
    role_name          = "demo-dev-api"
    role_path          = "/teams/dev/"
    role_boundary_name = "limits-of-dev"
    log_group_name     = "/demo/dev/api"
    description        = "d"
    memory_mb          = 128
    timeout_seconds    = 3
    zip_path           = "function.zip"
    environment        = { name = "live", type = "prod" }
    errors_alarm_name  = "demo-dev-api-errors"
    alarm_topic        = "arn:aws-cn:sns:cn-north-1:123456789012:on-call"
  }
  assert {
    condition     = aws_iam_role.this.path == "/teams/dev/" && aws_iam_role.this.name == "demo-dev-api"
    error_message = "the role is not in the path"
  }
  assert {
    condition     = aws_iam_role.this.permissions_boundary == "arn:aws-cn:iam::123456789012:policy/limits-of-dev"
    error_message = "the role does not have the boundary"
  }
  assert {
    condition     = aws_lambda_function.this.role == aws_iam_role.this.arn
    error_message = "the function does not use the role"
  }
  assert {
    condition     = aws_lambda_function.this.environment[0].variables == tomap({ RDK_ENVIRONMENT = "live", RDK_ENVIRONMENT_TYPE = "prod", RDK_LOWEST_LEVEL = "info", RDK_RECORD_TRACES = "true" })
    error_message = "the function does not know its environment, or what it may log and record"
  }
  assert {
    condition     = aws_cloudwatch_log_group.this.retention_in_days == 30 && one(aws_lambda_function.this.logging_config).application_log_level == "INFO" && one(aws_lambda_function.this.logging_config).system_log_level == "INFO" && one(aws_lambda_function.this.logging_config).log_format == "JSON"
    error_message = "the log is not as the default policy has it"
  }
  assert {
    condition     = one(aws_lambda_function.this.tracing_config).mode == "Active" && one(data.aws_iam_policy_document.traces.statement).effect == "Allow"
    error_message = "traces are not recorded, as the default policy has it"
  }
  assert {
    condition     = aws_lambda_function.this.publish && aws_lambda_alias.live.name == "live" && aws_lambda_alias.live.function_name == "demo-dev-api" && aws_lambda_alias.live.function_version == "7"
    error_message = "live is not at the function's first version"
  }
  assert {
    condition     = aws_lambda_alias.canary.name == "canary" && aws_lambda_alias.canary.function_name == "demo-dev-api" && aws_lambda_alias.canary.function_version == "7"
    error_message = "canary is not the function's newest version"
  }
  assert {
    condition     = output.function_arn == "arn:aws-cn:lambda:cn-north-1:123456789012:function:demo-dev-api:live" && output.arn_by_name == output.function_arn && output.function_name == "demo-dev-api"
    error_message = "what calls the function does not get live"
  }
  assert {
    condition     = output.log_group_name == "/demo/dev/api"
    error_message = "the log group is not known to what watches it"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.errors.alarm_name == "demo-dev-api-errors" && aws_cloudwatch_metric_alarm.errors.namespace == "AWS/Lambda" && aws_cloudwatch_metric_alarm.errors.metric_name == "Errors" && aws_cloudwatch_metric_alarm.errors.dimensions == tomap({ FunctionName = "demo-dev-api", Resource = "demo-dev-api:live" })
    error_message = "the alarm is not about the errors of calls to live"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.errors.comparison_operator == "GreaterThanOrEqualToThreshold" && aws_cloudwatch_metric_alarm.errors.threshold == 1 && aws_cloudwatch_metric_alarm.errors.statistic == "Sum" && aws_cloudwatch_metric_alarm.errors.period == 300 && aws_cloudwatch_metric_alarm.errors.evaluation_periods == 1 && aws_cloudwatch_metric_alarm.errors.treat_missing_data == "notBreaching"
    error_message = "the alarm does not go off for one error in 5 minutes"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.errors.actions_enabled && aws_cloudwatch_metric_alarm.errors.alarm_actions == toset([var.alarm_topic]) && aws_cloudwatch_metric_alarm.errors.ok_actions == toset([var.alarm_topic])
    error_message = "the alarm does not send when it goes off and when it is over"
  }
  assert {
    condition     = strcontains(aws_cloudwatch_metric_alarm.errors.alarm_description, "crashed, ran out of time or returned an error to AWS") && strcontains(aws_cloudwatch_metric_alarm.errors.alarm_description, "/demo/dev/api")
    error_message = "the description does not say what is wrong and where to look"
  }
}

# Each of the three has a part in it: Lambda starts no trace, rdk's code records none, and the role may send none.
run "quiet" {
  variables {
    name               = "demo-dev-api"
    role_name          = "demo-dev-api"
    role_path          = "/teams/dev/"
    role_boundary_name = "limits-of-dev"
    log_group_name     = "/demo/dev/api"
    description        = "d"
    memory_mb          = 128
    timeout_seconds    = 3
    zip_path           = "function.zip"
    environment        = { name = "live", type = "prod" }
    errors_alarm_name  = "demo-dev-api-errors"
    alarm_topic        = "arn:aws-cn:sns:cn-north-1:123456789012:on-call"
    classification     = "protected"
    logs               = { keep_days = 90, lowest_level = "warn", classification = "internal", encryption_key_arn = "arn:aws-cn:kms:cn-north-1:123456789012:key/a" }
    traces             = { record = false }
  }
  assert {
    condition     = aws_cloudwatch_log_group.this.retention_in_days == 90 && aws_cloudwatch_log_group.this.kms_key_id == var.logs.encryption_key_arn && one(aws_lambda_function.this.logging_config).application_log_level == "INFO" && one(aws_lambda_function.this.logging_config).system_log_level == "INFO" && aws_lambda_function.this.environment[0].variables["RDK_LOWEST_LEVEL"] == "warn"
    error_message = "the log's settings are not used, or Lambda drops lines itself, and the text of a crash with them"
  }
  assert {
    condition     = aws_cloudwatch_log_group.this.tags == tomap({ "rdk:classification" = "internal" }) && aws_iam_role.this.tags == tomap({ "rdk:classification" = "protected" })
    error_message = "the log does not have its own classification, or something else has it too"
  }
  assert {
    condition     = one(aws_lambda_function.this.tracing_config).mode == "PassThrough" && aws_lambda_function.this.environment[0].variables["RDK_RECORD_TRACES"] == "false"
    error_message = "traces are recorded"
  }
  assert {
    condition     = one(data.aws_iam_policy_document.traces.statement).effect == "Deny" && toset(one(data.aws_iam_policy_document.traces.statement).actions) == toset(["xray:Put*"]) && aws_iam_role_policy.traces.role == "demo-dev-api"
    error_message = "the role may still send a trace"
  }
}

run "debug" {
  variables {
    name               = "demo-dev-api"
    role_name          = "demo-dev-api"
    role_path          = "/teams/dev/"
    role_boundary_name = "limits-of-dev"
    log_group_name     = "/demo/dev/api"
    description        = "d"
    memory_mb          = 128
    timeout_seconds    = 3
    zip_path           = "function.zip"
    environment        = { name = "live", type = "prod" }
    errors_alarm_name  = "demo-dev-api-errors"
    alarm_topic        = "arn:aws-cn:sns:cn-north-1:123456789012:on-call"
    logs               = { lowest_level = "debug" }
  }
  assert {
    condition     = one(aws_lambda_function.this.logging_config).application_log_level == "DEBUG" && aws_lambda_function.this.environment[0].variables["RDK_LOWEST_LEVEL"] == "debug"
    error_message = "Lambda drops the lines at debug"
  }
}

run "alarm" {
  variables {
    name               = "demo-dev-api"
    role_name          = "demo-dev-api"
    role_path          = "/teams/dev/"
    role_boundary_name = "limits-of-dev"
    log_group_name     = "/demo/dev/api"
    description        = "d"
    memory_mb          = 128
    timeout_seconds    = 3
    zip_path           = "function.zip"
    environment        = { name = "live", type = "prod" }
    errors_alarm_name  = "demo-dev-api-errors"
    alarm_topic        = "arn:aws-cn:sns:cn-north-1:123456789012:on-call"
    alarm              = { errors = 7, send = false }
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.errors.threshold == 7 && !aws_cloudwatch_metric_alarm.errors.actions_enabled && strcontains(aws_cloudwatch_metric_alarm.errors.alarm_description, "7 ")
    error_message = "the settings of the alarm are not used"
  }
}

run "no_topic" {
  variables {
    name               = "demo-dev-api"
    role_name          = "demo-dev-api"
    role_path          = "/teams/dev/"
    role_boundary_name = "limits-of-dev"
    log_group_name     = "/demo/dev/api"
    description        = "d"
    memory_mb          = 128
    timeout_seconds    = 3
    zip_path           = "function.zip"
    environment        = { name = "live", type = "prod" }
    errors_alarm_name  = "demo-dev-api-errors"
    alarm_topic        = ""
    alarm              = { send = false }
  }
  assert {
    condition     = length(coalesce(aws_cloudwatch_metric_alarm.errors.alarm_actions, [])) + length(coalesce(aws_cloudwatch_metric_alarm.errors.ok_actions, [])) == 0
    error_message = "an alarm without a topic sends somewhere"
  }
}

run "no_regions" {
  variables {
    name               = "demo-dev-api"
    role_name          = "demo-dev-api"
    role_path          = "/teams/dev/"
    role_boundary_name = "limits-of-dev"
    log_group_name     = "/demo/dev/api"
    description        = "d"
    memory_mb          = 128
    timeout_seconds    = 3
    zip_path           = "function.zip"
    environment        = { name = "live", type = "prod" }
    errors_alarm_name  = "demo-dev-api-errors"
    alarm_topic        = "arn:aws-cn:sns:cn-north-1:123456789012:on-call"
  }
  assert {
    condition     = length(aws_iam_role_policy.regions) == 0
    error_message = "a function with no classification, or one of data that may be anywhere, has a limit"
  }
}

run "regions" {
  variables {
    name               = "demo-dev-api"
    role_name          = "demo-dev-api"
    role_path          = "/teams/dev/"
    role_boundary_name = "limits-of-dev"
    log_group_name     = "/demo/dev/api"
    description        = "d"
    memory_mb          = 128
    timeout_seconds    = 3
    zip_path           = "function.zip"
    environment        = { name = "live", type = "prod" }
    errors_alarm_name  = "demo-dev-api-errors"
    alarm_topic        = "arn:aws-cn:sns:cn-north-1:123456789012:on-call"
    regions            = ["eu-west-1", "cn-north-1"]
  }
  assert {
    condition     = jsondecode(aws_iam_role_policy.regions[0].policy).Statement[0].Condition == { StringNotEquals = { "aws:RequestedRegion" = ["cn-north-1", "eu-west-1"] } } && aws_iam_role_policy.regions[0].role == "demo-dev-api"
    error_message = "the role is not held to the Regions"
  }
}

run "only_its_own" {
  variables {
    name               = "demo-dev-api"
    role_name          = "demo-dev-api"
    role_path          = "/teams/dev/"
    role_boundary_name = "limits-of-dev"
    log_group_name     = "/demo/dev/api"
    description        = "d"
    memory_mb          = 128
    timeout_seconds    = 3
    zip_path           = "function.zip"
    environment        = { name = "live", type = "prod" }
    errors_alarm_name  = "demo-dev-api-errors"
    alarm_topic        = "arn:aws-cn:sns:cn-north-1:123456789012:on-call"
    regions            = []
  }
  assert {
    condition     = jsondecode(aws_iam_role_policy.regions[0].policy).Statement[0].Condition == { StringNotEquals = { "aws:RequestedRegion" = ["cn-north-1"] } } && jsondecode(aws_iam_role_policy.regions[0].policy).Statement[0].Effect == "Deny"
    error_message = "a function that may be nowhere else is not held to its own Region"
  }
}
`,
}

// TestLambdaModule applies the module with a mocked provider: its role has the
// path and the boundary it is given.
func TestLambdaModule(t *testing.T) {
	t.Parallel()
	testModule(t, lambda.New().ModuleFS(), lambdaModuleTests)
}

// testModule runs the tests against a module's files.
func testModule(t *testing.T, module fs.FS, tests map[string]string) {
	t.Helper()
	tf, dir := moduleWithTests(t, module, tests)
	runTerraform(t, tf, dir, "test", "-no-color")
}

// moduleWithTests is an initialised directory with the module and the tests in it.
func moduleWithTests(t *testing.T, module fs.FS, tests map[string]string) (tf, dir string) {
	t.Helper()
	tf = terraformBinary(t)
	dir = t.TempDir()
	if err := os.CopyFS(dir, module); err != nil {
		t.Fatal(err)
	}
	// The module leaves the provider's version to the root, so pin it here as
	// the generated root does.
	if err := os.WriteFile(filepath.Join(dir, "pin_override.tf.json"), []byte(pinnedProvider), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, content := range tests {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	initTerraform(t, tf, dir)
	return tf, dir
}

// aiModelTests, likewise. AWS reports two models here, as for a global profile.
var aiModelTests = map[string]string{
	"model.tftest.hcl": `
mock_provider "aws" {
  mock_data "aws_partition" {
    defaults = { partition = "aws-cn" }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  mock_data "aws_region" {
    defaults = { region = "ap-southeast-2" }
  }
  mock_resource "aws_bedrock_inference_profile" {
    defaults = {
      arn    = "arn:aws-cn:bedrock:us-west-2:123456789012:application-inference-profile/abc"
      models = [{ model_arn = "arn:aws-cn:bedrock:us-west-2::foundation-model/x.y" }, { model_arn = "arn:aws-cn:bedrock:::foundation-model/x.y" }]
    }
  }
}

run "model" {
  variables {
    name         = "demo-dev-rerank"
    description  = "Puts results in order, größer first"
    model        = "cohere.rerank-v3-5:0"
    cross_region = false
    region       = "us-west-2"
  }
  assert {
    condition     = aws_bedrock_inference_profile.this.model_source[0].copy_from == "arn:aws-cn:bedrock:us-west-2::foundation-model/cohere.rerank-v3-5:0"
    error_message = "the profile is not made from the model"
  }
  assert {
    condition     = aws_bedrock_inference_profile.this.region == "us-west-2" && output.region == "us-west-2"
    error_message = "the profile is not in the Region asked for"
  }
  assert {
    condition     = aws_bedrock_inference_profile.this.tags == tomap({ Purpose = "Puts results in order gr er first" })
    error_message = "the tag is not the description, in the letters that Bedrock takes"
  }
  assert {
    condition     = aws_bedrock_inference_profile.this.description == null
    error_message = "the profile has a description, and a change of it would replace the profile"
  }
  assert {
    condition = jsondecode(output.policy).Statement == [
      {
        Effect   = "Allow"
        Action   = ["bedrock:InvokeModel", "bedrock:InvokeModelWithResponseStream"]
        Resource = "arn:aws-cn:bedrock:us-west-2:123456789012:application-inference-profile/abc"
      },
      {
        Effect    = "Allow"
        Action    = ["bedrock:InvokeModel", "bedrock:InvokeModelWithResponseStream"]
        Resource  = ["arn:aws-cn:bedrock:us-west-2::foundation-model/x.y", "arn:aws-cn:bedrock:::foundation-model/x.y"]
        Condition = { StringEquals = { "bedrock:InferenceProfileArn" = "arn:aws-cn:bedrock:us-west-2:123456789012:application-inference-profile/abc" } }
      },
    ]
    error_message = "the policy allows something else than the model through the profile"
  }
}
`,
	"cross_region.tftest.hcl": `
mock_provider "aws" {
  mock_data "aws_partition" {
    defaults = { partition = "aws-cn" }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  mock_data "aws_region" {
    defaults = { region = "ap-southeast-2" }
  }
  mock_resource "aws_bedrock_inference_profile" {
    defaults = {
      arn    = "arn:aws-cn:bedrock:us-west-2:123456789012:application-inference-profile/abc"
      models = [{ model_arn = "arn:aws-cn:bedrock:us-west-2::foundation-model/x.y" }, { model_arn = "arn:aws-cn:bedrock:::foundation-model/x.y" }]
    }
  }
}

run "cross_region" {
  variables {
    name         = "demo-dev-haiku"
    description  = "!?!"
    model        = "au.anthropic.claude-haiku-4-5-20251001-v1:0"
    cross_region = true
  }
  assert {
    condition     = aws_bedrock_inference_profile.this.model_source[0].copy_from == "arn:aws-cn:bedrock:ap-southeast-2:123456789012:inference-profile/au.anthropic.claude-haiku-4-5-20251001-v1:0"
    error_message = "the profile is not made from the cross-Region one, in the environment's own Region"
  }
  assert {
    condition     = aws_bedrock_inference_profile.this.region == "ap-southeast-2" && output.region == "ap-southeast-2"
    error_message = "the profile is not in the environment's own Region"
  }
  assert {
    condition     = aws_bedrock_inference_profile.this.tags["Purpose"] == "demo-dev-haiku"
    error_message = "with nothing left of the description, the tag is not the name"
  }
}
`,
}

// modelRegionsTest is one test of a cross-Region model that AWS runs in two Regions of Australia, or anywhere. fails is what
// has to fail: the profile, which stops a deployment, or the check, which is a warning. Any other failure fails the test.
func modelRegionsTest(anywhere bool, regions, fails string) string {
	second := "ap-southeast-4"
	if anywhere {
		second = ""
	}
	failures := ""
	if fails != "" {
		failures = "expect_failures = [" + fails + "]"
	}
	return `
mock_provider "aws" {
  mock_data "aws_partition" {
    defaults = { partition = "aws" }
  }
  mock_data "aws_region" {
    defaults = { region = "ap-southeast-2" }
  }
  mock_resource "aws_bedrock_inference_profile" {
    defaults = {
      arn    = "arn:aws:bedrock:ap-southeast-2:123456789012:application-inference-profile/abc"
      models = [{ model_arn = "arn:aws:bedrock:ap-southeast-2::foundation-model/x.y" }, { model_arn = "arn:aws:bedrock:` + second + `::foundation-model/x.y" }]
    }
  }
}

run "regions" {
  variables {
    name         = "demo-dev-haiku"
    description  = "d"
    model        = "au.anthropic.claude-haiku-4-5-20251001-v1:0"
    cross_region = true
    regions      = ` + regions + `
  }
  ` + failures + `
}
`
}

// Only AWS knows the Regions of a cross-Region model. What each level makes of them is here.
// Those that stop a deployment are apart, as OpenTofu does not take expect_failures for what only an apply finds.
func modelRegionsTests() (passes, stopped map[string]string) {
	const one, both, other = `["ap-southeast-2"]`, `["ap-southeast-2", "ap-southeast-4"]`, `["ap-southeast-4"]`
	rule := func(allowed, accepted, level string) string {
		return `{ allowed = ` + allowed + `, accepted = ` + accepted + `, level = "` + level + `" }`
	}
	const stops, warns = "stops", "check.regions"
	passes, stopped = map[string]string{}, map[string]string{}
	for name, tc := range map[string]struct {
		anywhere bool
		regions  string
		fails    string
	}{
		"no_rule":             {true, "null", ""},
		"all_allowed":         {false, rule(both, `[]`, "error"), ""},
		"one_not_allowed":     {false, rule(one, `[]`, "error"), stops},
		"anywhere":            {true, rule(both, `[]`, "error"), stops},
		"none_allowed":        {false, rule(`[]`, `[]`, "error"), stops},
		"warning":             {false, rule(one, `[]`, "warning"), warns},
		"warning_all_allowed": {false, rule(both, `[]`, "warning"), ""},
		"warning_anywhere":    {true, rule(one, `[]`, "warning"), warns},
		"ignored":             {false, rule(one, `[]`, "ignore"), ""},
		"accepted":            {false, rule(one, other, "error"), warns},
		"accepted_another":    {false, rule(one, `["us-west-2"]`, "error"), stops},
		"accepted_not_needed": {false, rule(both, `["us-west-2"]`, "error"), ""},
		"accepted_or_ignored": {false, rule(one, other, "ignore"), warns},
		"the_rest_is_ignored": {false, rule(one, `["us-west-2"]`, "ignore"), ""},
		"accepted_or_warning": {true, rule(one, other, "warning"), warns},
	} {
		if tc.fails == stops {
			stopped[name+".tftest.hcl"] = modelRegionsTest(tc.anywhere, tc.regions, "")
			continue
		}
		passes[name+".tftest.hcl"] = modelRegionsTest(tc.anywhere, tc.regions, tc.fails)
	}
	return passes, stopped
}

// TestAIModelModule applies the module with a mocked provider: what the profile is made
// from, where, and whom its policy lets in.
func TestAIModelModule(t *testing.T) {
	t.Parallel()
	tests, _ := modelRegionsTests()
	maps.Copy(tests, aiModelTests)
	testModule(t, aimodel.New().ModuleFS(), tests)
}

// TestAIModelStopsOutsideItsRegions: each of these fails, and for the Regions.
func TestAIModelStopsOutsideItsRegions(t *testing.T) {
	t.Parallel()
	_, tests := modelRegionsTests()
	tf, dir := moduleWithTests(t, aimodel.New().ModuleFS(), tests)
	out, err := terraformOutput(terraformCommand(tf, dir, "test", "-no-color"))
	text := strings.Join(strings.Fields(string(out)), " ")
	if err == nil || !strings.Contains(text, fmt.Sprintf("0 passed, %d failed", len(tests))) ||
		strings.Count(text, "Error: ") != len(tests) || strings.Count(text, "where the classification of its data does not let it be: ") != len(tests) {
		t.Errorf("%v, want %d tests that fail for the Regions:\n%s", err, len(tests), out)
	}
}

// secretTests, likewise.
var secretTests = map[string]string{
	"secret.tftest.hcl": `
mock_provider "aws" {}

run "protected" {
  variables {
    name        = "demo-dev-push-key"
    description = "Signs what goes to phones, größer first"
  }
  assert {
    condition     = aws_secretsmanager_secret.this.tags == tomap({ Purpose = "Signs what goes to phones größer first" })
    error_message = "the tag is not the description in letters that AWS takes, or the secret can be deleted"
  }
  assert {
    condition     = aws_secretsmanager_secret.this.name == "demo-dev-push-key" && aws_secretsmanager_secret.this.recovery_window_in_days == 30
    error_message = "it has another name, or AWS keeps it for another time"
  }
}

run "not_protected" {
  variables {
    name                = "demo-dev-push-key"
    description         = "***"
    deletion_protection = false
  }
  assert {
    condition     = aws_secretsmanager_secret.this.tags == tomap({ Purpose = "demo-dev-push-key", "rdk:deletable" = "true" })
    error_message = "with nothing left of the description the tag is not the name, or the secret cannot be deleted"
  }
}
`,
}

// TestSecretModule applies the module with a mocked provider.
func TestSecretModule(t *testing.T) {
	t.Parallel()
	testModule(t, secret.New().ModuleFS(), secretTests)
}

// httpAPITest is one test of the http-api module, with two providers as rdk gives it. The one
// with tags and the one without answer with another invoke_url, so that a stage shows which
// it had.
func httpAPITest(variables, checks string) string {
	return `
mock_provider "aws" {
  mock_resource "aws_apigatewayv2_api" {
    defaults = {
      id            = "abcdefghij"
      execution_arn = "arn:aws:execute-api:ap-southeast-2:123456789012:abcdefghij"
      api_endpoint  = "https://abcdefghij.execute-api.ap-southeast-2.amazonaws.com"
    }
  }
  mock_resource "aws_apigatewayv2_integration" {
    defaults = { id = "int1" }
  }
  mock_resource "aws_apigatewayv2_stage" {
    defaults = { invoke_url = "the provider with tags" }
  }
  mock_resource "aws_cloudwatch_log_group" {
    defaults = { arn = "arn:aws:logs:ap-southeast-2:123456789012:log-group:/rdk/demo/core" }
  }
}

mock_provider "aws" {
  alias = "untagged"
  mock_resource "aws_apigatewayv2_stage" {
    defaults = { invoke_url = "the provider without tags" }
  }
}

variables {
  name           = "demo-dev-core"
  description    = "d"
  log_group_name = "/rdk/demo/core"

  errors_alarm_name = "demo-dev-core-errors"
  alarm_topic       = "arn:aws:sns:ap-southeast-2:123456789012:on-call"

  functions      = { mail = "arn:aws:lambda:ap-southeast-2:123456789012:function:mail:live", old = "arn:aws:lambda:ap-southeast-2:123456789012:function:old:live" }
  routes = {
    "GET /threads"      = { function = "mail", authorization = "AWS_IAM" }
    "GET /threads/{id}" = { function = "mail", authorization = "AWS_IAM" }
    "ANY /{path+}"      = { function = "old", authorization = "AWS_IAM" }
  }
  document_function = "mail"
}

run "api" {
` + variables + checks + `
}
`
}

// aPool is a user pool as the module takes it, and loginRoute a call that takes its tokens.
const (
	aPool      = `people = { issuer = "https://issuer.example.com/pool", client_ids = { web = "id1", cli = "id2" } }`
	loginRoute = `function = "mail", authorization = "JWT", pool = "people", scope = "demo/api"`
)

// apiFault is a test where one call and the pools have to stop the plan. The API's own
// condition stops a wrong call.
func apiFault(pools, call, stops string) string {
	return httpAPITest(`
  command = plan
  variables {
    pools  = { `+pools+` }
    routes = {
      "GET /threads" = { function = "mail", authorization = "AWS_IAM" }
      "GET /fault"   = { `+call+` }
    }
  }
  expect_failures = [`+stops+`]
`, "")
}

// reservedPath is a test where the project has a call that rdk makes itself.
func reservedPath(method string) string {
	return httpAPITest(`
  command = plan
  variables {
    routes = {
      "`+method+` /openapi.json" = { function = "mail", authorization = "AWS_IAM" }
    }
  }
  expect_failures = [aws_apigatewayv2_api.this]
`, "")
}

var httpAPITests = map[string]string{
	"tokens.tftest.hcl": httpAPITest(`
  variables {
    pools  = { `+aPool+` }
    routes = {
      "GET /threads" = { function = "mail", authorization = "AWS_IAM" }
      "GET /me"      = { `+loginRoute+` }
      "GET /you"     = { `+loginRoute+` }
    }
  }`, `
  assert {
    condition     = length(aws_apigatewayv2_authorizer.this) == 1 && aws_apigatewayv2_authorizer.this["people"].authorizer_type == "JWT" && aws_apigatewayv2_authorizer.this["people"].identity_sources == toset(["$request.header.Authorization"])
    error_message = "there is not one check of login tokens"
  }
  assert {
    condition     = aws_apigatewayv2_authorizer.this["people"].jwt_configuration[0].issuer == "https://issuer.example.com/pool" && aws_apigatewayv2_authorizer.this["people"].jwt_configuration[0].audience == toset(["id1", "id2"])
    error_message = "another pool's tokens, or another app's, would get in"
  }
  assert {
    condition     = alltrue([for r in ["GET /me", "GET /you"] : aws_apigatewayv2_route.this[r].authorization_type == "JWT" && aws_apigatewayv2_route.this[r].authorizer_id == aws_apigatewayv2_authorizer.this["people"].id && aws_apigatewayv2_route.this[r].authorization_scopes == toset(["demo/api"])])
    error_message = "a call for logins does not ask for its token and scope"
  }
  assert {
    condition     = aws_apigatewayv2_route.this["GET /threads"].authorization_type == "AWS_IAM" && aws_apigatewayv2_route.this["GET /threads"].authorizer_id == null && aws_apigatewayv2_route.this["GET /threads"].authorization_scopes == null
    error_message = "a call for roles has something of a login token"
  }
`),
	"testlogins.tftest.hcl": httpAPITest(`
  variables {
    pools  = { people = { issuer = "https://issuer.example.com/pool", client_ids = { web = "id1" }, test_client_ids = { tester = "id3" } } }
    routes = {
      "GET /threads" = { function = "mail", authorization = "AWS_IAM" }
      "GET /me"      = { `+loginRoute+` }
    }
  }`, `
  assert {
    condition     = aws_apigatewayv2_authorizer.this["people"].jwt_configuration[0].audience == toset(["id1", "id3"]) && aws_apigatewayv2_route.this["GET /me"].authorization_scopes == toset(["demo/api"])
    error_message = "a test login does not get in as people do, by its scope"
  }
`),
	// A check that is only half there stops the plan too: without a scope an ID token gets in.
	"noscope.tftest.hcl":    apiFault(aPool, `function = "mail", authorization = "JWT", pool = "people"`, "aws_apigatewayv2_api.this"),
	"emptyscope.tftest.hcl": apiFault(aPool, `function = "mail", authorization = "JWT", pool = "people", scope = ""`, "aws_apigatewayv2_api.this"),
	"twoscopes.tftest.hcl":  apiFault(aPool, `function = "mail", authorization = "JWT", pool = "people", scope = "demo/api demo/admin"`, "aws_apigatewayv2_api.this"),
	"nopool.tftest.hcl":     apiFault(aPool, `function = "mail", authorization = "JWT", scope = "demo/api"`, "aws_apigatewayv2_api.this"),
	"rolescope.tftest.hcl":  apiFault(aPool, `function = "mail", authorization = "AWS_IAM", scope = "demo/api"`, "aws_apigatewayv2_api.this"),
	"rolepool.tftest.hcl":   apiFault(aPool, `function = "mail", authorization = "AWS_IAM", pool = "people"`, "aws_apigatewayv2_api.this"),
	"custom.tftest.hcl":     apiFault(aPool, `function = "mail", authorization = "CUSTOM", pool = "people", scope = "demo/api"`, "aws_apigatewayv2_api.this"),
	"noclients.tftest.hcl":  apiFault(`people = { issuer = "https://issuer.example.com/pool", client_ids = {} }`, loginRoute, `aws_apigatewayv2_authorizer.this["people"]`),
	"noclient.tftest.hcl":   apiFault(`people = { issuer = "https://issuer.example.com/pool", client_ids = { web = "" } }`, loginRoute, `aws_apigatewayv2_authorizer.this["people"]`),
	"notestid.tftest.hcl":   apiFault(`people = { issuer = "https://issuer.example.com/pool", client_ids = { web = "id1" }, test_client_ids = { tester = "" } }`, loginRoute, `aws_apigatewayv2_authorizer.this["people"]`),
	"noissuer.tftest.hcl":   apiFault(`people = { issuer = "", client_ids = { web = "id1" } }`, loginRoute, `aws_apigatewayv2_authorizer.this["people"]`),
	"defaults.tftest.hcl": httpAPITest("", `
  assert {
    condition     = alltrue([for r in aws_apigatewayv2_route.this : r.authorization_type == "AWS_IAM"]) && length(aws_apigatewayv2_route.this) == 3
    error_message = "a call is open, or missing"
  }
  # The one route that is open, whose limit on requests is its own.
  assert {
    condition     = aws_apigatewayv2_route.document.route_key == "GET /openapi.json" && aws_apigatewayv2_route.document.authorization_type == "NONE" && aws_apigatewayv2_route.document.target == "integrations/int1"
    error_message = "not anyone can read the document"
  }
  assert {
    condition     = length(aws_apigatewayv2_stage.this["$default"].route_settings) == 1 && alltrue([for s in aws_apigatewayv2_stage.this["$default"].route_settings : s.route_key == "GET /openapi.json" && s.throttling_rate_limit == 1 && s.throttling_burst_limit == 10])
    error_message = "the document has no limit of its own"
  }
  assert {
    condition     = length(aws_apigatewayv2_authorizer.this) == 0 && alltrue([for r in aws_apigatewayv2_route.this : r.authorizer_id == null && r.authorization_scopes == null])
    error_message = "a call for roles has something of a login token"
  }
  assert {
    condition     = aws_apigatewayv2_route.this["GET /threads/{id}"].route_key == "GET /threads/{id}" && aws_apigatewayv2_route.this["GET /threads/{id}"].target == "integrations/int1"
    error_message = "a route is not the call's"
  }
  assert {
    condition     = length(aws_apigatewayv2_integration.this) == 2 && aws_apigatewayv2_integration.this["old"].integration_uri == "arn:aws:apigateway:ap-southeast-2:lambda:path/2015-03-31/functions/arn:aws:lambda:ap-southeast-2:123456789012:function:old:$${stageVariables.rdk_alias}/invocations" && aws_apigatewayv2_integration.this["old"].payload_format_version == "2.0"
    error_message = "there is not one integration for each function"
  }
  assert {
    condition     = length(aws_lambda_permission.this) == 2 && length(aws_lambda_permission.live) == 2 && alltrue([for p in concat(values(aws_lambda_permission.this), values(aws_lambda_permission.live)) : p.principal == "apigateway.amazonaws.com" && p.source_arn == "arn:aws:execute-api:ap-southeast-2:123456789012:abcdefghij/*" && p.action == "lambda:InvokeFunction"]) && alltrue([for k, arn in var.functions : aws_lambda_permission.live[k].function_name == trimsuffix(arn, ":live") && aws_lambda_permission.live[k].qualifier == "live" && aws_lambda_permission.this[k].function_name == trimsuffix(arn, ":live") && aws_lambda_permission.this[k].qualifier == null])
    error_message = "another API could call a function, or this one may not call live and the function itself"
  }
  assert {
    condition     = aws_apigatewayv2_stage.this["$default"].default_route_settings[0].throttling_rate_limit == 50 && aws_apigatewayv2_stage.this["$default"].default_route_settings[0].throttling_burst_limit == 100
    error_message = "the limits on requests are not rdk's own"
  }
  assert {
    condition     = aws_apigatewayv2_stage.this["$default"].name == "$default" && aws_apigatewayv2_stage.this["$default"].auto_deploy
    error_message = "the stage is not the default one, or does not deploy by itself"
  }
  # New code is tried at the other stage. Nothing but the name and the variable differs, and only it may call canary.
  assert {
    condition     = { for name, s in aws_apigatewayv2_stage.this : s.name => s.stage_variables } == { "$default" = tomap({ rdk_alias = "live" }), canary = tomap({ rdk_alias = "canary" }) }
    error_message = "the two stages do not call live and canary"
  }
  assert {
    condition     = length(toset([for s in aws_apigatewayv2_stage.this : jsonencode([s.default_route_settings[0].throttling_rate_limit, s.default_route_settings[0].throttling_burst_limit, { for r in s.route_settings : r.route_key => [r.throttling_rate_limit, r.throttling_burst_limit] }, s.access_log_settings[0].destination_arn, s.access_log_settings[0].format, s.auto_deploy])])) == 1
    error_message = "the stages have other limits, or another log"
  }
  assert {
    condition     = length(aws_lambda_permission.canary) == 2 && alltrue([for k, p in aws_lambda_permission.canary : p.principal == "apigateway.amazonaws.com" && p.source_arn == "arn:aws:execute-api:ap-southeast-2:123456789012:abcdefghij/canary/*" && p.qualifier == "canary" && p.function_name == trimsuffix(var.functions[k], ":live") && p.action == "lambda:InvokeFunction"])
    error_message = "something else than the stage canary may call new code"
  }
  assert {
    condition     = aws_apigatewayv2_stage.this["$default"].invoke_url == "the provider without tags"
    error_message = "the stage has tags"
  }
  assert {
    condition     = aws_apigatewayv2_stage.this["$default"].access_log_settings[0].destination_arn == "arn:aws:logs:ap-southeast-2:123456789012:log-group:/rdk/demo/core" && aws_cloudwatch_log_group.this.retention_in_days == 30
    error_message = "the log is not kept in the module's group for 30 days"
  }
  # AWS writes the first statement itself if it is not there. The denial is what keeps other
  # APIs out.
  assert {
    condition = aws_cloudwatch_log_resource_policy.this.resource_arn == "arn:aws:logs:ap-southeast-2:123456789012:log-group:/rdk/demo/core" && jsondecode(aws_cloudwatch_log_resource_policy.this.policy_document).Statement == [
      {
        Sid       = "AWSLogDeliveryWrite1"
        Effect    = "Allow"
        Principal = { Service = "delivery.logs.amazonaws.com" }
        Action    = ["logs:CreateLogStream", "logs:PutLogEvents"]
        Resource  = "arn:aws:logs:ap-southeast-2:123456789012:log-group:/rdk/demo/core:log-stream:*"
        Condition = { StringEquals = { "aws:SourceAccount" = "123456789012" }, ArnLike = { "aws:SourceArn" = "arn:aws:logs:ap-southeast-2:123456789012:*" } }
      },
      {
        Sid       = "OnlyThisApi"
        Effect    = "Deny"
        Principal = { Service = "delivery.logs.amazonaws.com" }
        Action    = ["logs:CreateLogStream", "logs:PutLogEvents"]
        NotResource = [
          "arn:aws:logs:ap-southeast-2:123456789012:log-group:/rdk/demo/core:log-stream:abcdefghij_*",
          "arn:aws:logs:ap-southeast-2:123456789012:log-group:/rdk/demo/core:log-stream:log_stream_created_by_aws_to_validate_log_delivery_subscriptions",
        ]
      },
    ]
    error_message = "the log group takes the lines of another API, or not this one's"
  }
  # Whatever is added to the log has to be added here, after a look at what a caller can put
  # in it.
  assert {
    condition = toset(values(jsondecode(aws_apigatewayv2_stage.this["$default"].access_log_settings[0].format))) == toset([
      "$context.requestTime", "$context.requestId", "$context.httpMethod", "$context.routeKey", "$context.status",
      "$context.responseLatency", "$context.identity.userArn", "$context.identity.sourceIp",
      "$context.authorizer.claims.sub", "$context.authorizer.claims.client_id", "$context.domainName",
    ])
    error_message = "the log holds something else"
  }
  assert {
    condition     = output.url == "https://abcdefghij.execute-api.ap-southeast-2.amazonaws.com" && output.aws_url == output.url && output.execution_arn == "arn:aws:execute-api:ap-southeast-2:123456789012:abcdefghij"
    error_message = "the outputs are not the API's"
  }
  assert {
    condition     = length(aws_acm_certificate.name) + length(aws_acm_certificate_validation.name) + length(aws_apigatewayv2_domain_name.this) + length(aws_apigatewayv2_api_mapping.this) == 0 && output.domain_proof == null && output.domain_address == null
    error_message = "an API without a name has a part of one"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.errors.alarm_name == "demo-dev-core-errors" && aws_cloudwatch_metric_alarm.errors.namespace == "AWS/ApiGateway" && aws_cloudwatch_metric_alarm.errors.metric_name == "5xx" && aws_cloudwatch_metric_alarm.errors.dimensions == tomap({ ApiId = "abcdefghij", Stage = "$default" })
    error_message = "the alarm is not about the errors of this one, at the stage that everybody calls"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.errors.comparison_operator == "GreaterThanOrEqualToThreshold" && aws_cloudwatch_metric_alarm.errors.threshold == 1 && aws_cloudwatch_metric_alarm.errors.statistic == "Sum" && aws_cloudwatch_metric_alarm.errors.period == 300 && aws_cloudwatch_metric_alarm.errors.evaluation_periods == 1 && aws_cloudwatch_metric_alarm.errors.treat_missing_data == "notBreaching"
    error_message = "the alarm does not go off for one error in 5 minutes"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.errors.actions_enabled && aws_cloudwatch_metric_alarm.errors.alarm_actions == toset([var.alarm_topic]) && aws_cloudwatch_metric_alarm.errors.ok_actions == toset([var.alarm_topic])
    error_message = "the alarm does not send when it goes off and when it is over"
  }
  assert {
    condition     = strcontains(aws_cloudwatch_metric_alarm.errors.alarm_description, "The API demo-dev-core gave an answer in the 500s") && strcontains(aws_cloudwatch_metric_alarm.errors.alarm_description, "/rdk/demo/core")
    error_message = "the description does not say what is wrong and where to look"
  }
`),
	// A name of its own, beside AWS's address, which stays as it was.
	"name.tftest.hcl": strings.Replace(httpAPITest(`
  variables {
    description   = "Mail, for our apps!"
    domain_name   = "api.example.com"
    domain_proved = "_abc.api.example.com"
  }`, `
  # AWS takes a certificate of the API's own Region only, and any other here would be a mistake.
  assert {
    condition     = alltrue([for c in aws_acm_certificate.name : c.region != "us-east-1" && c.domain_name == "api.example.com" && c.validation_method == "DNS" && c.tags == tomap({ Purpose = "Mail for our apps" })]) && length(aws_acm_certificate.name) == 1
    error_message = "there is not one certificate for the name, in the Region of the API"
  }
  assert {
    condition     = aws_acm_certificate_validation.name[0].certificate_arn == aws_acm_certificate.name[0].arn && aws_acm_certificate_validation.name[0].validation_record_fqdns == toset(["_abc.api.example.com"])
    error_message = "the certificate is not waited for once its record is there"
  }
  assert {
    condition = (aws_apigatewayv2_domain_name.this[0].domain_name == "api.example.com" && aws_apigatewayv2_domain_name.this[0].tags == tomap({ Purpose = "Mail for our apps" }) &&
      one(aws_apigatewayv2_domain_name.this[0].domain_name_configuration).endpoint_type == "REGIONAL" &&
      one(aws_apigatewayv2_domain_name.this[0].domain_name_configuration).security_policy == "TLS_1_2" &&
      one(aws_apigatewayv2_domain_name.this[0].domain_name_configuration).ip_address_type == "dualstack" &&
    one(aws_apigatewayv2_domain_name.this[0].domain_name_configuration).certificate_arn == aws_acm_certificate.name[0].arn)
    error_message = "the name is not as it should be"
  }
  assert {
    condition     = aws_apigatewayv2_api_mapping.this[0].api_id == "abcdefghij" && aws_apigatewayv2_api_mapping.this[0].stage == "$default" && aws_apigatewayv2_api_mapping.this[0].api_mapping_key == null
    error_message = "the whole name does not lead to the one stage"
  }
  assert {
    condition     = output.url == "https://api.example.com" && output.aws_url == "https://abcdefghij.execute-api.ap-southeast-2.amazonaws.com" && aws_apigatewayv2_api.this.disable_execute_api_endpoint != true
    error_message = "the API does not have both addresses"
  }
  assert {
    condition     = output.domain_proof == { name = "_abc.api.example.com.", type = "CNAME", value = "_def.acm-validations.aws." } && output.domain_address == { target = "d-abc.execute-api.ap-southeast-2.amazonaws.com", zone_id = "Z2RPCDW04V8134" }
    error_message = "the zone does not get the two records"
  }
`), `  mock_resource "aws_apigatewayv2_integration" {`, `  mock_resource "aws_acm_certificate" {
    defaults = {
      arn                       = "arn:aws:acm:ap-southeast-2:123456789012:certificate/1"
      domain_validation_options = [{ domain_name = "api.example.com", resource_record_name = "_abc.api.example.com.", resource_record_type = "CNAME", resource_record_value = "_def.acm-validations.aws." }]
    }
  }
  mock_resource "aws_apigatewayv2_domain_name" {
    defaults = { domain_name_configuration = { target_domain_name = "d-abc.execute-api.ap-southeast-2.amazonaws.com", hosted_zone_id = "Z2RPCDW04V8134" } }
  }
  mock_resource "aws_apigatewayv2_integration" {`, 1),
	"settings.tftest.hcl": httpAPITest(`
  variables {
    requests_per_second = 7
    burst               = 9
    logs                = { keep_days = 365, classification = "internal", encryption_key_arn = "arn:aws-cn:kms:cn-north-1:123456789012:key/a" }
    alarm               = { errors = 7, send = false }
  }`, `
  assert {
    condition     = aws_cloudwatch_metric_alarm.errors.threshold == 7 && !aws_cloudwatch_metric_alarm.errors.actions_enabled && strcontains(aws_cloudwatch_metric_alarm.errors.alarm_description, "7 ")
    error_message = "the settings of the alarm are not used"
  }
  assert {
    condition     = aws_apigatewayv2_stage.this["$default"].default_route_settings[0].throttling_rate_limit == 7 && aws_apigatewayv2_stage.this["$default"].default_route_settings[0].throttling_burst_limit == 9 && aws_cloudwatch_log_group.this.retention_in_days == 365 && aws_cloudwatch_log_group.this.kms_key_id == var.logs.encryption_key_arn && aws_cloudwatch_log_group.this.tags == tomap({ "rdk:classification" = "internal" })
    error_message = "the settings are not used"
  }
`),
	// null is not a way to have no limit and no end.
	"null.tftest.hcl": httpAPITest(`
  variables {
    requests_per_second = null
    burst               = null
    logs                = { keep_days = null }
    alarm               = { errors = null, send = null }
  }`, `
  assert {
    condition     = aws_cloudwatch_metric_alarm.errors.threshold == 1 && aws_cloudwatch_metric_alarm.errors.actions_enabled
    error_message = "null turns the alarm off"
  }
  assert {
    condition     = aws_apigatewayv2_stage.this["$default"].default_route_settings[0].throttling_rate_limit == 50 && aws_apigatewayv2_stage.this["$default"].default_route_settings[0].throttling_burst_limit == 100 && aws_cloudwatch_log_group.this.retention_in_days == 30 && aws_cloudwatch_log_group.this.kms_key_id == null
    error_message = "null turns a limit off"
  }
`),
	// A route that nobody checks stops the plan, whatever got it there.
	"open.tftest.hcl": httpAPITest(`
  command = plan
  variables {
    routes = {
      "GET /threads" = { function = "mail", authorization = "AWS_IAM" }
      "GET /open"    = { function = "mail", authorization = "NONE" }
    }
  }
  expect_failures = [aws_apigatewayv2_api.this]
`, ""),
	// A call is open if the list of open calls has it too, up to a limit of its own.
	"opened.tftest.hcl": httpAPITest(`
  variables {
    routes = {
      "GET /threads"   = { function = "mail", authorization = "AWS_IAM" }
      "GET /open/{id}" = { function = "old", authorization = "NONE" }
      "GET /more"      = { function = "old", authorization = "NONE" }
    }
    open_routes              = { "GET /open/{id}" = {}, "GET /more" = { requests_per_second = 7 } }
    open_requests_per_second = 3
  }`, `
  assert {
    condition     = { for key, r in aws_apigatewayv2_route.this : key => r.authorization_type } == { "GET /threads" = "AWS_IAM", "GET /open/{id}" = "NONE", "GET /more" = "NONE" }
    error_message = "another call is open, or one that should be is not"
  }
  assert {
    condition = { for s in aws_apigatewayv2_stage.this["$default"].route_settings : s.route_key => "${s.throttling_rate_limit} ${s.throttling_burst_limit}" } == {
      "GET /openapi.json" = "1 10", "GET /open/{id}" = "3 20", "GET /more" = "7 20"
    }
    error_message = "an open call has no limit of its own, or another's"
  }
  assert {
    condition     = aws_apigatewayv2_stage.this["$default"].default_route_settings[0].throttling_rate_limit == 50
    error_message = "the limit of an open call is the API's"
  }
`),
	"opennull.tftest.hcl": httpAPITest(`
  variables {
    routes                   = { "GET /open" = { function = "mail", authorization = "NONE" } }
    open_routes              = { "GET /open" = { requests_per_second = null, burst = null } }
    open_requests_per_second = null
    open_burst               = null
  }`, `
  assert {
    condition     = { for s in aws_apigatewayv2_stage.this["$default"].route_settings : s.route_key => "${s.throttling_rate_limit} ${s.throttling_burst_limit}" }["GET /open"] == "5 20"
    error_message = "null turns the limit of an open call off"
  }
`),
	// Web pages open no call, and AWS itself answers a browser's check.
	"pages.tftest.hcl": httpAPITest(`
  variables {
    pools  = { `+aPool+` }
    routes = {
      "GET /threads"   = { function = "mail", authorization = "AWS_IAM" }
      "GET /{path+}"   = { `+loginRoute+` }
      "PATCH /{path+}" = { `+loginRoute+` }
    }
    cors_origins         = ["https://app.example.com", "http://localhost:5173"]
    cors_methods         = ["GET", "PATCH"]
    cors_request_headers = ["authorization", "content-type"]
    cors_reply_headers   = ["etag"]
  }`, `
  assert {
    condition = length(aws_apigatewayv2_api.this.cors_configuration) == 1 && alltrue([for c in aws_apigatewayv2_api.this.cors_configuration :
      c.allow_origins == toset(["https://app.example.com", "http://localhost:5173"]) && c.allow_methods == toset(["GET", "PATCH"]) &&
      c.allow_headers == toset(["authorization", "content-type"]) && c.expose_headers == toset(["etag"]) && c.max_age == 7200 && c.allow_credentials != true
    ])
    error_message = "a browser is told something else"
  }
  assert {
    condition     = { for key, r in aws_apigatewayv2_route.this : key => r.authorization_type } == { "GET /threads" = "AWS_IAM", "GET /{path+}" = "JWT", "PATCH /{path+}" = "JWT" }
    error_message = "a call is open, or missing"
  }
`),
	"nopages.tftest.hcl": httpAPITest(`
  variables {
    routes       = { "GET /{path+}" = { function = "mail", authorization = "AWS_IAM" } }
    cors_methods = ["GET"]
  }`, `
  assert {
    condition     = length(aws_apigatewayv2_api.this.cors_configuration) == 0
    error_message = "a browser is told something, with no page"
  }
`),
	// A route that takes the browser's check stops the plan, and so does a *. An open route for each
	// method is refused as any other is.
	"pagesany.tftest.hcl":     pagesFault("ANY /{path+}", "AWS_IAM", `"https://app.example.com"`, `"authorization"`),
	"pagesoptions.tftest.hcl": pagesFault("OPTIONS /{path+}", "AWS_IAM", `"https://app.example.com"`, `"authorization"`),
	"pagesopen.tftest.hcl":    pagesFault("GET /{path+}", "NONE", `"https://app.example.com"`, `"authorization"`),
	"pagesorigin.tftest.hcl":  pagesFault("GET /{path+}", "AWS_IAM", `"https://*.example.com"`, `"authorization"`),
	"pagesheader.tftest.hcl":  pagesFault("GET /{path+}", "AWS_IAM", `"https://app.example.com"`, `"*"`),
	"openrole.tftest.hcl":     openFault("GET /open", `authorization = "AWS_IAM"`, "GET /open", ""),
	"opentoken.tftest.hcl":    openFault("GET /open", `authorization = "JWT", pool = "people", scope = "demo/api"`, "GET /open", ""),
	"openpool.tftest.hcl":     openFault("GET /open", `authorization = "NONE", pool = "people"`, "GET /open", ""),
	"openscope.tftest.hcl":    openFault("GET /open", `authorization = "NONE", scope = "demo/api"`, "GET /open", ""),
	"openany.tftest.hcl":      openFault("ANY /open", `authorization = "NONE"`, "ANY /open", ""),
	"openrest.tftest.hcl":     openFault("GET /open/{path+}", `authorization = "NONE"`, "GET /open/{path+}", ""),
	"openother.tftest.hcl":    openFault("GET /open", `authorization = "NONE"`, "GET /other", ""),
	"opennoroute.tftest.hcl":  openFault("GET /open", `authorization = "AWS_IAM"`, "GET /other", ""),
	"openzero.tftest.hcl":     openFault("GET /open", `authorization = "NONE"`, "GET /open", "requests_per_second = 0"),
	"openburst.tftest.hcl":    openFault("GET /open", `authorization = "NONE"`, "GET /open", "burst = 0"),
	// Nor can the document's own path be a call of the project's, with a check or without.
	"documentget.tftest.hcl": reservedPath("GET"),
	"documentany.tftest.hcl": reservedPath("ANY"),
	// Without a topic, as in an environment whose alarms send nothing (DD-58).
	"notopic.tftest.hcl": httpAPITest(`
  variables {
    alarm_topic = ""
    alarm       = { send = false }
  }
`, `
  assert {
    condition     = length(coalesce(aws_cloudwatch_metric_alarm.errors.alarm_actions, [])) + length(coalesce(aws_cloudwatch_metric_alarm.errors.ok_actions, [])) == 0
    error_message = "an alarm without a topic sends somewhere"
  }
`),
	"nolimit.tftest.hcl": httpAPITest(`
  command = plan
  variables {
    burst = 0
  }
  expect_failures = [aws_apigatewayv2_api.this]
`, ""),
}

// openFault is a module test in which a call, or the list of open calls, stops the plan.
func openFault(key, check, listed, limits string) string {
	return httpAPITest(`
  command = plan
  variables {
    pools       = { `+aPool+` }
    routes      = { "`+key+`" = { function = "mail", `+check+` } }
    open_routes = { "`+listed+`" = { `+limits+` } }
  }
  expect_failures = [aws_apigatewayv2_api.this]
`, "")
}

// pagesFault is a module test in which a call of an API for web pages, a page or a header stops the plan.
func pagesFault(key, check, origin, header string) string {
	return httpAPITest(`
  command = plan
  variables {
    routes               = { "`+key+`" = { function = "mail", authorization = "`+check+`" } }
    cors_origins         = [`+origin+`]
    cors_methods         = ["GET"]
    cors_request_headers = [`+header+`]
  }
  expect_failures = [aws_apigatewayv2_api.this]
`, "")
}

// TestHTTPAPIModule applies the module with mocked providers.
func TestHTTPAPIModule(t *testing.T) {
	t.Parallel()
	testModule(t, httpapi.New().ModuleFS(), httpAPITests)
}

// queueTest is a test of the queue module, likewise. The document that a role or the queue
// gets is read from the module's own data source, as the mock makes no policy of it.
func queueTest(variables, asserts string) string {
	return `
mock_provider "aws" {
  mock_data "aws_partition" {
    defaults = { partition = "aws-cn" }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  mock_data "aws_region" {
    defaults = { region = "cn-north-1" }
  }
  mock_data "aws_iam_policy_document" {
    defaults = { json = "{}" }
  }
  mock_resource "aws_sqs_queue" {
    defaults = { arn = "arn:aws-cn:sqs:cn-north-1:123456789012:q", id = "https://sqs.example.com/q" }
  }
}

variables {
  name           = "demo-dev-jobs"
  set_aside_name = "demo-dev-jobs-set-aside"
  description    = "Jobs, that wait"

  set_aside_alarm_name = "demo-dev-jobs-set-aside"
  waiting_alarm_name   = "demo-dev-jobs-waiting"
  stopped_alarm_name   = "demo-dev-jobs-stopped"
  alarm_topic          = "arn:aws-cn:sns:cn-north-1:123456789012:on-call"
}

run "queue" {
  variables {
    ` + variables + `
  }
` + asserts + `
}
`
}

const aFunction = `
    function_arn             = "arn:aws-cn:lambda:cn-north-1:123456789012:function:demo-dev-worker:live"
    function_role_name       = "demo-dev-worker"
    function_timeout_seconds = 60`

const someEvents = `
    events = {
      "events/0" = { bus = "arn:aws-cn:events:cn-north-1:123456789012:event-busv2/demo-dev-events/b1", names = "N0", data = "D0" }
      "events/1" = { bus = "arn:aws-cn:events:cn-north-1:123456789012:event-busv2/demo-dev-events/b1", names = "N1" }
    }
    event_names = {
      role = "demo-dev-jobs-delivery", undelivered = "demo-dev-jobs-undelivered", undelivered_alarm = "demo-dev-jobs-undelivered", unrecorded_alarm = "demo-dev-jobs-unrecorded"
      "events/0" = "demo-dev-jobs-events-0", "events/1" = "demo-dev-jobs-events-1"
    }
    subscribers = {
      "events/0" = "arn:aws-cn:events:cn-north-1:123456789012:subscriber/demo-dev-jobs-events-0/s1"
      "events/1" = "arn:aws-cn:events:cn-north-1:123456789012:subscriber/demo-dev-jobs-events-1/s2"
    }
    retries            = { "events/0" = { keep_trying_minutes = 60 } }
    alarm              = { undelivered = 3 }
    role_path          = "/teams/dev/"
    role_boundary_name = "limits-of-dev"`

// aKey is the input of a module whose store has a key of the project's own.
const aKey = `
    encryption_key = { arn = "arn:aws-cn:kms:cn-north-1:123456789012:key/a" }`

// oldKeys is the input of one that had others before, with or without a key now.
const oldKeys = `
    old_encryption_keys = { b = "arn:aws-cn:kms:cn-north-1:123456789012:key/b", c = "arn:aws-cn:kms:cn-north-1:123456789012:key/c" }`

// onlyOldKeys is what a policy has of keys, in a module whose store has none now.
const onlyOldKeys = `[for s in %s.statement : "${join(" ", sort(s.resources))} ${join(" ", sort(s.actions))} ${one(s.condition).test} ${one(s.condition).variable} ${join(" ", sort(one(s.condition).values))}" if startswith(sort(s.actions)[0], "kms:")]`

var queueModuleTests = map[string]string{
	"old-keys.tftest.hcl": queueTest(aFunction+someEvents+oldKeys, `
  assert {
    condition     = `+fmt.Sprintf(onlyOldKeys, "data.aws_iam_policy_document.handle[0]")+` == ["arn:aws-cn:kms:cn-north-1:123456789012:key/b arn:aws-cn:kms:cn-north-1:123456789012:key/c kms:Decrypt StringLike kms:ViaService sqs.*.amazonaws.com"]
    error_message = "the function cannot read messages from before, or can do more with the old keys"
  }
  assert {
    condition     = length(`+fmt.Sprintf(onlyOldKeys, "data.aws_iam_policy_document.delivery[0]")+`) == 0
    error_message = "EventBridge, which only sends, can use an old key"
  }
  assert {
    condition     = aws_sqs_queue.this.sqs_managed_sse_enabled && output.old_encryption_key_arns == tomap(var.old_encryption_keys)
    error_message = "an old key counts as the queue's key"
  }`),
	"key.tftest.hcl": queueTest(aFunction+someEvents+aKey+`
    senders = {
      "0" = { rule = "imported", bus = "mail/imports" }
      "1" = { role = "services/mailer" }
    }`, `
  assert {
    condition     = alltrue([for q in [aws_sqs_queue.this, aws_sqs_queue.set_aside[0], aws_sqs_queue.undelivered[0]] : q.kms_master_key_id == var.encryption_key.arn]) && output.encryption_key_arn == var.encryption_key.arn
    error_message = "one of the three queues does not have the key"
  }
  assert {
    condition = [for d in [data.aws_iam_policy_document.handle[0], data.aws_iam_policy_document.delivery[0]] : "${one(d.statement[1].resources)} ${join(" ", sort(d.statement[1].actions))} ${one(d.statement[1].condition).test} ${one(d.statement[1].condition).variable} ${one(one(d.statement[1].condition).values)}"] == [
      "${var.encryption_key.arn} kms:Decrypt StringLike kms:ViaService sqs.*.amazonaws.com",
      "${var.encryption_key.arn} kms:Decrypt kms:GenerateDataKey StringLike kms:ViaService sqs.*.amazonaws.com",
    ]
    error_message = "the function or EventBridge cannot use the key, or can do more with it"
  }
  assert {
    condition     = jsonencode(output.outside_senders) == jsonencode({ roles = ["arn:aws-cn:iam::123456789012:role/services/mailer"], rules = ["arn:aws-cn:events:cn-north-1:123456789012:rule/mail/imports/imported"] })
    error_message = "the key's policy gets ${jsonencode(output.outside_senders)}"
  }`),
	"events.tftest.hcl": queueTest(someEvents, `
  assert {
    condition     = aws_iam_role.delivery[0].permissions_boundary == "arn:aws-cn:iam::123456789012:policy/limits-of-dev" && aws_iam_role.delivery[0].path == "/teams/dev/" && aws_iam_role.delivery[0].name == "demo-dev-jobs-delivery"
    error_message = "the role is not one that the apply role can make"
  }
  assert {
    condition     = one(one(data.aws_iam_policy_document.delivery_trust[0].statement).principals).identifiers == toset(["events.amazonaws.com"])
    error_message = "something else could use the role"
  }
  assert {
    condition = jsonencode({ for c in one(data.aws_iam_policy_document.delivery_trust[0].statement).condition : "${c.test} ${c.variable}" => sort(c.values) }) == jsonencode({
      "StringEquals aws:SourceAccount" = ["123456789012"]
      "ArnLike aws:SourceArn"          = [for n in ["events-0", "events-1", "replay"] : "arn:aws-cn:events:cn-north-1:123456789012:subscriber/demo-dev-jobs-${n}/*"]
    })
    error_message = "the role is not only for this queue's subscribers"
  }
  assert {
    condition     = one(data.aws_iam_policy_document.delivery[0].statement).actions == toset(["sqs:SendMessage"]) && one(data.aws_iam_policy_document.delivery[0].statement).resources == toset([aws_sqs_queue.this.arn, aws_sqs_queue.undelivered[0].arn])
    error_message = "the role may do more than send to the two queues"
  }
  assert {
    condition     = aws_sqs_queue.undelivered[0].name == "demo-dev-jobs-undelivered" && aws_sqs_queue.undelivered[0].message_retention_seconds == 1209600 && aws_sqs_queue.undelivered[0].sqs_managed_sse_enabled && aws_sqs_queue.undelivered[0].tags["rdk:deletable"] == "true"
    error_message = "the queue of records does not have its name, 14 days, encryption and leave to be deleted"
  }
  assert {
    condition = output.subscriptions["events/0"] == {
      name  = "demo-dev-jobs-events-0", bus = "arn:aws-cn:events:cn-north-1:123456789012:event-busv2/demo-dev-events/b1", names = "N0", data = "D0"
      sort  = "queue", target = aws_sqs_queue.this.arn, undelivered = aws_sqs_queue.undelivered[0].arn, role = aws_iam_role.delivery[0].arn, keep_trying_minutes = 60
    } && output.subscriptions["events/1"].keep_trying_minutes == 1440 && output.subscriptions["events/1"].data == null
    error_message = "a subscriber is not told what it needs: ${jsonencode(output.subscriptions)}"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.undelivered[0].dimensions == tomap({ QueueName = "demo-dev-jobs-undelivered" }) && aws_cloudwatch_metric_alarm.undelivered[0].threshold == 3 && aws_cloudwatch_metric_alarm.undelivered[0].treat_missing_data == "ignore" && strcontains(aws_cloudwatch_metric_alarm.undelivered[0].alarm_description, "3 events or more did not reach")
    error_message = "the alarm is not about three records"
  }
  assert {
    condition = { for q in aws_cloudwatch_metric_alarm.unrecorded[0].metric_query : q.id => one(q.metric[*].dimensions) if length(q.metric) > 0 } == {
      s0 = tomap({ EventBus = "demo-dev-events/b1", Subscriber = "demo-dev-jobs-events-0/s1" })
      s1 = tomap({ EventBus = "demo-dev-events/b1", Subscriber = "demo-dev-jobs-events-1/s2" })
    }
    error_message = "the alarm does not look at both subscribers"
  }
  assert {
    condition     = alltrue([for q in aws_cloudwatch_metric_alarm.unrecorded[0].metric_query : length(q.metric) == 0 ? q.return_data && q.expression == "SUM(METRICS())" : one(q.metric).namespace == "AWS/EventsV2" && one(q.metric).metric_name == "OnFailureDestinationFailed" && one(q.metric).stat == "Sum"]) && aws_cloudwatch_metric_alarm.unrecorded[0].threshold == 1
    error_message = "the alarm is not about events without a record"
  }
  assert {
    condition     = length(aws_cloudwatch_metric_alarm.set_aside) + length(aws_sqs_queue.set_aside) == 0 && length(output.dashboard.alarms) == 2 && [for l in output.dashboard.lines.queue_set_aside : l.part] == ["undelivered"]
    error_message = "a queue without a function has something of a function's, or the dashboard misses something"
  }
`),
	// Without a function the queue only holds messages.
	"alone.tftest.hcl": queueTest("", `
  assert {
    condition     = aws_sqs_queue.this.name == "demo-dev-jobs" && aws_sqs_queue.this.message_retention_seconds == 1209600 && aws_sqs_queue.this.sqs_managed_sse_enabled
    error_message = "the queue does not have its name, 14 days and encryption"
  }
  assert {
    condition     = length(aws_sqs_queue.set_aside) + length(aws_sqs_queue_redrive_policy.this) + length(aws_sqs_queue_redrive_allow_policy.set_aside) + length(aws_lambda_event_source_mapping.this) + length(aws_iam_role_policy.handle) + length(aws_sqs_queue_policy.senders) + length(aws_cloudwatch_metric_alarm.set_aside) + length(aws_cloudwatch_metric_alarm.waiting) + length(aws_cloudwatch_metric_alarm.stopped) + length(aws_iam_role.delivery) + length(aws_sqs_queue.undelivered) + length(aws_cloudwatch_metric_alarm.undelivered) + length(aws_cloudwatch_metric_alarm.unrecorded) == 0
    error_message = "a queue without a function, senders and events has something of theirs"
  }
  assert {
    condition     = aws_sqs_queue.this.tags == tomap({ Purpose = "Jobs that wait" })
    error_message = "the tags are not right: ${jsonencode(aws_sqs_queue.this.tags)}"
  }
`),
	// Only new messages of the queue itself wait. SQS counts them on their own, so the dashboard does too.
	"delay.tftest.hcl": queueTest(aFunction+`
    delay = { delay_seconds = 120 }`, `
  assert {
    condition     = aws_sqs_queue.this.delay_seconds == 120 && coalesce(aws_sqs_queue.set_aside[0].delay_seconds, 0) == 0
    error_message = "the queue does not have the delay, or the set-aside queue has one"
  }
  assert {
    condition     = [for l in output.dashboard.lines.queue_waiting : "${l.metric} ${try(l.part, "")}"] == ["ApproximateNumberOfMessagesVisible ", "ApproximateNumberOfMessagesDelayed delayed"]
    error_message = "the dashboard shows ${jsonencode(output.dashboard.lines.queue_waiting)}"
  }`),
	"no_delay.tftest.hcl": queueTest("", `
  assert {
    condition     = aws_sqs_queue.this.delay_seconds == 0 && [for l in output.dashboard.lines.queue_waiting : l.metric] == ["ApproximateNumberOfMessagesVisible"]
    error_message = "there is a delay that nobody asked for"
  }`),
	"function.tftest.hcl": queueTest(aFunction, `
  assert {
    condition     = aws_sqs_queue.this.visibility_timeout_seconds == 360
    error_message = "a message is not hidden for 6 times the function's timeout"
  }
  assert {
    condition     = aws_sqs_queue.set_aside[0].name == "demo-dev-jobs-set-aside" && aws_sqs_queue.set_aside[0].message_retention_seconds == 1209600 && aws_sqs_queue.set_aside[0].sqs_managed_sse_enabled && aws_sqs_queue.set_aside[0].tags == aws_sqs_queue.this.tags
    error_message = "the set-aside queue is not like the queue"
  }
  assert {
    condition     = jsondecode(aws_sqs_queue_redrive_policy.this[0].redrive_policy) == { deadLetterTargetArn = aws_sqs_queue.set_aside[0].arn, maxReceiveCount = 5 }
    error_message = "a message is not set aside after the first try and one for each of the 4 waits"
  }
  assert {
    condition     = jsondecode(aws_sqs_queue_redrive_allow_policy.set_aside[0].redrive_allow_policy) == { redrivePermission = "byQueue", sourceQueueArns = [aws_sqs_queue.this.arn] }
    error_message = "another queue could use the set-aside queue"
  }
  assert {
    condition     = one(data.aws_iam_policy_document.handle[0].statement).actions == toset(["sqs:ChangeMessageVisibility", "sqs:DeleteMessage", "sqs:GetQueueAttributes", "sqs:ReceiveMessage"]) && one(data.aws_iam_policy_document.handle[0].statement).resources == toset([aws_sqs_queue.this.arn])
    error_message = "the function's role may do something else"
  }
  assert {
    condition     = aws_iam_role_policy.handle[0].role == "demo-dev-worker" && aws_iam_role_policy.handle[0].name == "queue-demo-dev-jobs"
    error_message = "the policy is not the function's role's"
  }
  assert {
    condition     = aws_lambda_event_source_mapping.this[0].function_name == var.function_arn && aws_lambda_event_source_mapping.this[0].event_source_arn == aws_sqs_queue.this.arn && aws_lambda_event_source_mapping.this[0].function_response_types == toset(["ReportBatchItemFailures"])
    error_message = "the function does not get the messages, or cannot say which failed"
  }
  assert {
    condition     = aws_lambda_event_source_mapping.this[0].batch_size == 1 && one(aws_lambda_event_source_mapping.this[0].scaling_config).maximum_concurrency == 5
    error_message = "the limits of the calls are not rdk's own"
  }
  assert {
    condition     = output.for_function == { name = "demo-dev-jobs", waits_seconds = tolist([60, 300, 900, 3600]) }
    error_message = "the function is not told the waits"
  }
`),
	// Each has all of its own beside the other.
	"function_and_events.tftest.hcl": queueTest(aFunction+someEvents, `
  assert {
    condition     = length(aws_lambda_event_source_mapping.this) == 1 && length(aws_sqs_queue.set_aside) == 1 && length(aws_sqs_queue.undelivered) == 1 && length(output.subscriptions) == 2 && aws_sqs_queue.this.visibility_timeout_seconds == 360
    error_message = "the queue lacks something of its function's, or of its events'"
  }
  assert {
    condition     = one(data.aws_iam_policy_document.delivery[0].statement).resources == toset([aws_sqs_queue.this.arn, aws_sqs_queue.undelivered[0].arn]) && one(data.aws_iam_policy_document.handle[0].statement).resources == toset([aws_sqs_queue.this.arn])
    error_message = "EventBridge can send to the set-aside queue, or the function can read the records"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.set_aside[0].threshold == 1 && aws_cloudwatch_metric_alarm.waiting[0].threshold == 900 && aws_cloudwatch_metric_alarm.undelivered[0].threshold == 3 && aws_cloudwatch_metric_alarm.unrecorded[0].threshold == 1 && aws_cloudwatch_metric_alarm.stopped[0].threshold == 0 && length(output.dashboard.alarms) == 5
    error_message = "the five alarms do not have their own limits"
  }
  assert {
    condition     = output.for_function.waits_seconds == tolist([60, 300, 900, 3600]) && output.subscriptions["events/0"].keep_trying_minutes == 60
    error_message = "the tries of the function and those of EventBridge are mixed up"
  }
`),
	"notopic.tftest.hcl": queueTest(aFunction+`
    alarm_topic              = ""
    alarm                    = { send = false }`, `
  assert {
    condition     = alltrue([for a in [aws_cloudwatch_metric_alarm.set_aside[0], aws_cloudwatch_metric_alarm.waiting[0], aws_cloudwatch_metric_alarm.stopped[0]] : length(coalesce(a.alarm_actions, [])) + length(coalesce(a.ok_actions, [])) == 0])
    error_message = "an alarm without a topic sends somewhere"
  }
`),
	"alarms.tftest.hcl": queueTest(aFunction, `
  assert {
    condition     = aws_cloudwatch_metric_alarm.set_aside[0].alarm_name == "demo-dev-jobs-set-aside" && aws_cloudwatch_metric_alarm.set_aside[0].namespace == "AWS/SQS" && aws_cloudwatch_metric_alarm.set_aside[0].metric_name == "ApproximateNumberOfMessagesVisible" && aws_cloudwatch_metric_alarm.set_aside[0].dimensions == tomap({ QueueName = "demo-dev-jobs-set-aside" }) && aws_cloudwatch_metric_alarm.set_aside[0].threshold == 1
    error_message = "the alarm is not about one message in the set-aside queue"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.waiting[0].alarm_name == "demo-dev-jobs-waiting" && aws_cloudwatch_metric_alarm.waiting[0].namespace == "AWS/SQS" && aws_cloudwatch_metric_alarm.waiting[0].metric_name == "ApproximateAgeOfOldestMessage" && aws_cloudwatch_metric_alarm.waiting[0].dimensions == tomap({ QueueName = "demo-dev-jobs" }) && aws_cloudwatch_metric_alarm.waiting[0].threshold == 900
    error_message = "the alarm is not about a message of 15 minutes in the queue"
  }
  assert {
    condition = alltrue([for a in [aws_cloudwatch_metric_alarm.set_aside[0], aws_cloudwatch_metric_alarm.waiting[0]] :
    a.comparison_operator == "GreaterThanOrEqualToThreshold" && a.statistic == "Maximum" && a.period == 60 && a.evaluation_periods == 5 && a.datapoints_to_alarm == 1])
    error_message = "an alarm does not go off at the first bad minute, or is over before five good ones"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.set_aside[0].treat_missing_data == "ignore" && aws_cloudwatch_metric_alarm.waiting[0].treat_missing_data == "notBreaching"
    error_message = "the alarm for set-aside messages is over when SQS gives no numbers, or the other one is not"
  }
  assert {
    condition = alltrue([for a in [aws_cloudwatch_metric_alarm.set_aside[0], aws_cloudwatch_metric_alarm.waiting[0], aws_cloudwatch_metric_alarm.stopped[0]] :
    length(a.alarm_description) < 1024 && a.actions_enabled && a.alarm_actions == toset([var.alarm_topic]) && a.ok_actions == toset([var.alarm_topic]) && a.insufficient_data_actions == null])
    error_message = "an alarm does not send when it goes off and when it is over"
  }
  assert {
    condition     = strcontains(aws_cloudwatch_metric_alarm.set_aside[0].alarm_description, "demo-dev-jobs has set aside a message") && strcontains(aws_cloudwatch_metric_alarm.waiting[0].alarm_description, "has waited 15 minutes or more in the queue demo-dev-jobs") && strcontains(aws_cloudwatch_metric_alarm.waiting[0].alarm_description, "stopped") && strcontains(aws_cloudwatch_metric_alarm.stopped[0].alarm_description, "The queue demo-dev-jobs is stopped")
    error_message = "a description does not say what is wrong"
  }
  assert {
    condition     = output.dashboard.alarms == [aws_cloudwatch_metric_alarm.set_aside[0].arn, aws_cloudwatch_metric_alarm.waiting[0].arn, aws_cloudwatch_metric_alarm.stopped[0].arn]
    error_message = "the dashboard does not show every alarm"
  }
`),
	// A queue is stopped when nothing asks for its messages, not even in vain, for as long as every
	// copy of the function may be busy with one.
	"stopped.tftest.hcl": queueTest(aFunction, `
  assert {
    condition     = aws_lambda_event_source_mapping.this[0].enabled
    error_message = "a new trigger is not switched on"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.stopped[0].alarm_name == "demo-dev-jobs-stopped" && aws_cloudwatch_metric_alarm.stopped[0].comparison_operator == "LessThanOrEqualToThreshold" && aws_cloudwatch_metric_alarm.stopped[0].threshold == 0 && aws_cloudwatch_metric_alarm.stopped[0].treat_missing_data == "ignore"
    error_message = "the alarm is not about nothing at all, or goes off without numbers"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.stopped[0].evaluation_periods == 10 && aws_cloudwatch_metric_alarm.stopped[0].datapoints_to_alarm == 10
    error_message = "it does not take 10 minutes in a row"
  }
  assert {
    condition     = [for q in aws_cloudwatch_metric_alarm.stopped[0].metric_query : q.expression if q.return_data == true] == ["empty + received"]
    error_message = "the alarm is not on the sum"
  }
  assert {
    condition = { for q in aws_cloudwatch_metric_alarm.stopped[0].metric_query : q.id => [for m in q.metric : "${m.namespace} ${m.metric_name} ${m.dimensions.QueueName} ${m.stat} ${m.period}"] if length(q.metric) > 0 } == {
      empty    = ["AWS/SQS NumberOfEmptyReceives demo-dev-jobs Sum 60"]
      received = ["AWS/SQS NumberOfMessagesReceived demo-dev-jobs Sum 60"]
    }
    error_message = "the numbers are not of the times that somebody asked, by the minute"
  }
`),
	"stopped_long.tftest.hcl": queueTest(strings.Replace(aFunction, "= 60", "= 900", 1), `
  assert {
    condition     = aws_cloudwatch_metric_alarm.stopped[0].evaluation_periods == 20 && aws_cloudwatch_metric_alarm.stopped[0].datapoints_to_alarm == 20
    error_message = "the alarm can go off while every copy of the function is busy"
  }
`),
	"stopped_between.tftest.hcl": queueTest(strings.Replace(aFunction, "= 60", "= 301", 1), `
  assert {
    condition     = aws_cloudwatch_metric_alarm.stopped[0].evaluation_periods == 11
    error_message = "part of a minute is not a whole one"
  }
`),
	"alarm_settings.tftest.hcl": queueTest(aFunction+`
    alarm = { set_aside = 5, oldest_minutes = 60, send = false }`, `
  assert {
    condition     = aws_cloudwatch_metric_alarm.set_aside[0].threshold == 5 && aws_cloudwatch_metric_alarm.waiting[0].threshold == 3600
    error_message = "the limits are not used"
  }
  assert {
    condition     = strcontains(aws_cloudwatch_metric_alarm.set_aside[0].alarm_description, "5 messages or more")
    error_message = "the description has another number"
  }
  assert {
    condition     = !aws_cloudwatch_metric_alarm.set_aside[0].actions_enabled && !aws_cloudwatch_metric_alarm.waiting[0].actions_enabled && !aws_cloudwatch_metric_alarm.stopped[0].actions_enabled
    error_message = "an alarm sends, and should not"
  }
`),
	"settings.tftest.hcl": queueTest(aFunction+`
    retry               = { waits_seconds = [] }
    max_concurrent      = 7
    messages_per_call   = 3
    deletion_protection = false`, `
  assert {
    condition     = jsondecode(aws_sqs_queue_redrive_policy.this[0].redrive_policy).maxReceiveCount == 1 && length(output.for_function.waits_seconds) == 0
    error_message = "with no waits there is not one try"
  }
  assert {
    condition     = aws_lambda_event_source_mapping.this[0].batch_size == 3 && one(aws_lambda_event_source_mapping.this[0].scaling_config).maximum_concurrency == 7
    error_message = "the settings are not used"
  }
  assert {
    condition     = aws_sqs_queue.this.tags["rdk:deletable"] == "true" && aws_sqs_queue.set_aside[0].tags["rdk:deletable"] == "true"
    error_message = "the apply role could not delete both queues"
  }
`),
	// null is not a way to have no waits, or no limit.
	"null.tftest.hcl": queueTest(aFunction+`
    retry               = { waits_seconds = null }
    max_concurrent      = null
    messages_per_call   = null
    deletion_protection = null
    alarm               = { set_aside = null, oldest_minutes = null, send = null }`, `
  assert {
    condition     = aws_cloudwatch_metric_alarm.set_aside[0].threshold == 1 && aws_cloudwatch_metric_alarm.waiting[0].threshold == 900 && aws_cloudwatch_metric_alarm.waiting[0].actions_enabled
    error_message = "null turns an alarm off"
  }
  assert {
    condition     = jsondecode(aws_sqs_queue_redrive_policy.this[0].redrive_policy).maxReceiveCount == 5 && one(aws_lambda_event_source_mapping.this[0].scaling_config).maximum_concurrency == 5 && aws_lambda_event_source_mapping.this[0].batch_size == 1
    error_message = "null turns a default off"
  }
  assert {
    condition     = !contains(keys(aws_sqs_queue.this.tags), "rdk:deletable")
    error_message = "null takes the protection away"
  }
`),
	"senders.tftest.hcl": queueTest(`
    senders = {
      "0" = { rule = "mail-arrived" }
      "1" = { rule = "imported", bus = "mail/imports" }
      "2" = { rule = "named", bus = "default" }
      "3" = { role = "services/mailer" }
    }`, `
  assert {
    condition     = length(aws_sqs_queue_policy.senders) == 1 && [for s in data.aws_iam_policy_document.senders[0].statement : s.sid] == ["Rules", "Roles"]
    error_message = "the queue does not have its policy"
  }
  assert {
    condition     = alltrue([for s in data.aws_iam_policy_document.senders[0].statement : s.actions == toset(["sqs:SendMessage"]) && s.resources == toset([aws_sqs_queue.this.arn])])
    error_message = "a sender may do more than send"
  }
  assert {
    condition = one(data.aws_iam_policy_document.senders[0].statement[0].condition).variable == "aws:SourceArn" && one(data.aws_iam_policy_document.senders[0].statement[0].condition).test == "ArnEquals" && toset(one(data.aws_iam_policy_document.senders[0].statement[0].condition).values) == toset([
      "arn:aws-cn:events:cn-north-1:123456789012:rule/mail-arrived",
      "arn:aws-cn:events:cn-north-1:123456789012:rule/mail/imports/imported",
      "arn:aws-cn:events:cn-north-1:123456789012:rule/named",
    ])
    error_message = "another rule could send"
  }
  assert {
    condition     = one(data.aws_iam_policy_document.senders[0].statement[1].principals).type == "AWS" && one(data.aws_iam_policy_document.senders[0].statement[1].principals).identifiers == toset(["arn:aws-cn:iam::123456789012:role/services/mailer"])
    error_message = "the role is not the one that is named"
  }
`),
}

func TestQueueModule(t *testing.T) {
	t.Parallel()
	testModule(t, queue.New().ModuleFS(), queueModuleTests)
}

// liveUpdatesTest is a test of the live-updates module, likewise.
func liveUpdatesTest(variables, asserts string) string {
	return `
mock_provider "aws" {
  mock_data "aws_partition" {
    defaults = { partition = "aws-cn" }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  mock_data "aws_region" {
    defaults = { region = "cn-north-1" }
  }
  mock_data "aws_iam_policy_document" {
    defaults = { json = "{}" }
  }
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws-cn:iam::123456789012:role/rdk/demo-dev-live" }
  }
  mock_resource "aws_appsync_api" {
    defaults = {
      api_id  = "abcdefghij"
      api_arn = "arn:aws-cn:appsync:cn-north-1:123456789012:apis/abcdefghij"
      dns     = { HTTP = "http.example.com", REALTIME = "realtime.example.com" }
    }
  }
}

variables {
  name               = "demo-dev-live"
  description        = "Threads, that changed"
  pool_id            = "cn-north-1_pool"
  issuer             = "https://issuer.example.com/pool"
  scope              = "demo/api"
  function_arn       = "arn:aws-cn:lambda:cn-north-1:123456789012:function:demo-dev-may-listen:live"
  role_name          = "demo-dev-live-role"
  role_path          = "/rdk/demo/dev/"
  role_boundary_name = "demo-dev-boundary"
  errors_alarm_name  = "demo-dev-live-errors"
  alarm_topic        = "arn:aws-cn:sns:cn-north-1:123456789012:on-call"
}

run "live" {
  variables {
    ` + variables + `
  }
` + asserts + `
}
`
}

var liveUpdatesModuleTests = map[string]string{
	"live.tftest.hcl": liveUpdatesTest("", `
  # Only a login token opens a connection or listens, and only a role sends. No API key does anything.
  assert {
    condition     = [for p in aws_appsync_api.this.event_config[0].auth_provider : p.auth_type] == ["AMAZON_COGNITO_USER_POOLS", "AWS_IAM"] && aws_appsync_api.this.event_config[0].auth_provider[0].cognito_config[0].user_pool_id == "cn-north-1_pool" && aws_appsync_api.this.event_config[0].auth_provider[0].cognito_config[0].aws_region == "cn-north-1"
    error_message = "the API takes other logins"
  }
  assert {
    condition     = [for m in aws_appsync_api.this.event_config[0].connection_auth_mode : m.auth_type] == ["AMAZON_COGNITO_USER_POOLS"] && [for m in aws_appsync_api.this.event_config[0].default_subscribe_auth_mode : m.auth_type] == ["AMAZON_COGNITO_USER_POOLS"] && [for m in aws_appsync_api.this.event_config[0].default_publish_auth_mode : m.auth_type] == ["AWS_IAM"]
    error_message = "someone else may connect, listen or send"
  }
  assert {
    condition     = length(aws_appsync_api.this.event_config[0].log_config) == 0
    error_message = "AppSync's own log is on, and may have tokens in it"
  }
  # The namespace cannot be there without the check.
  assert {
    condition     = aws_appsync_channel_namespace.this.name == "demo-dev-live" && aws_appsync_channel_namespace.this.api_id == "abcdefghij" && one(aws_appsync_channel_namespace.this.handler_configs[0].on_subscribe).behavior == "DIRECT" && one(one(aws_appsync_channel_namespace.this.handler_configs[0].on_subscribe).integration).data_source_name == "demo_dev_live" && one(one(one(aws_appsync_channel_namespace.this.handler_configs[0].on_subscribe).integration).lambda_config).invoke_type == "REQUEST_RESPONSE"
    error_message = "the function is not asked who may listen, or its answer does not count"
  }
  assert {
    condition     = length(aws_appsync_channel_namespace.this.subscribe_auth_mode) + length(aws_appsync_channel_namespace.this.publish_auth_mode) + length(aws_appsync_channel_namespace.this.handler_configs[0].on_publish) == 0 && aws_appsync_channel_namespace.this.code_handlers == null
    error_message = "the namespace has rules of its own"
  }
  assert {
    condition     = aws_appsync_datasource.this.name == "demo_dev_live" && aws_appsync_datasource.this.type == "AWS_LAMBDA" && aws_appsync_datasource.this.lambda_config[0].function_arn == var.function_arn && aws_appsync_datasource.this.service_role_arn == aws_iam_role.this.arn
    error_message = "AppSync does not call the function with the role"
  }
  assert {
    condition     = aws_iam_role.this.name == "demo-dev-live-role" && aws_iam_role.this.path == "/rdk/demo/dev/" && aws_iam_role.this.permissions_boundary == "arn:aws-cn:iam::123456789012:policy/demo-dev-boundary"
    error_message = "the role is not in the environment's path, with its boundary"
  }
  assert {
    condition     = one(one(data.aws_iam_policy_document.assume_role.statement).principals).identifiers == toset(["appsync.amazonaws.com"]) && one(data.aws_iam_policy_document.call.statement).actions == toset(["lambda:InvokeFunction"]) && one(data.aws_iam_policy_document.call.statement).resources == toset([var.function_arn, "arn:aws-cn:lambda:cn-north-1:123456789012:function:demo-dev-may-listen"])
    error_message = "the role is for something else"
  }
  assert {
    condition     = jsondecode(output.policy) == { Version = "2012-10-17", Statement = [{ Effect = "Allow", Action = "appsync:EventPublish", Resource = "arn:aws-cn:appsync:cn-north-1:123456789012:apis/abcdefghij/channelNamespace/demo-dev-live" }] }
    error_message = "a sender may do something else"
  }
  assert {
    condition     = output.url == "wss://realtime.example.com/event/realtime" && output.host == "http.example.com" && output.channels == "/demo-dev-live"
    error_message = "the address is not right"
  }
  assert {
    condition     = output.for_function == { namespace = "demo-dev-live", issuer = "https://issuer.example.com/pool", scope = "demo/api" }
    error_message = "the function is not told whom to let in"
  }
  assert {
    condition     = aws_appsync_api.this.tags == tomap({ Purpose = "Threads that changed" }) && aws_appsync_channel_namespace.this.tags == aws_appsync_api.this.tags
    error_message = "the tags are not right: ${jsonencode(aws_appsync_api.this.tags)}"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.errors.alarm_name == "demo-dev-live-errors" && aws_cloudwatch_metric_alarm.errors.namespace == "AWS/AppSync" && aws_cloudwatch_metric_alarm.errors.metric_name == "5XXError" && aws_cloudwatch_metric_alarm.errors.dimensions == tomap({ EventAPIId = "abcdefghij" }) && aws_cloudwatch_metric_alarm.errors.statistic == "Sum" && aws_cloudwatch_metric_alarm.errors.period == 300 && aws_cloudwatch_metric_alarm.errors.threshold == 5
    error_message = "the alarm is not about 5 errors in 5 minutes"
  }
`),
	"settings.tftest.hcl": liveUpdatesTest(`
    alarm       = { errors = 1, send = false }
    alarm_topic = ""`, `
  assert {
    condition     = aws_cloudwatch_metric_alarm.errors.threshold == 1 && !aws_cloudwatch_metric_alarm.errors.actions_enabled && length(coalesce(aws_cloudwatch_metric_alarm.errors.alarm_actions, [])) == 0 && strcontains(aws_cloudwatch_metric_alarm.errors.alarm_description, "answered a request to send")
    error_message = "the settings of the alarm are not used"
  }
`),
	// A fault in rdk makes nothing, and does not let more people listen.
	"noscope.tftest.hcl": liveUpdatesTest(`
    scope = ""`, `
  command         = plan
  expect_failures = [aws_appsync_api.this]
`),
	"scopes.tftest.hcl": liveUpdatesTest(`
    scope = "demo/api demo/more"`, `
  command         = plan
  expect_failures = [aws_appsync_api.this]
`),
	"noissuer.tftest.hcl": liveUpdatesTest(`
    issuer = ""`, `
  command         = plan
  expect_failures = [aws_appsync_api.this]
`),
}

// TestLiveUpdatesModule applies the module with a mocked provider: who may connect, listen and send.
func TestLiveUpdatesModule(t *testing.T) {
	t.Parallel()
	testModule(t, liveupdates.New().ModuleFS(), liveUpdatesModuleTests)
}

// alarmsTest is a test of the module of the kind alarms, likewise.
func alarmsTest(variables, asserts string) string {
	return `
mock_provider "aws" {}

run "alarms" {
  variables {
    project     = "demo"
    environment = "dev"
    alarm_topic = "arn:aws:sns:ap-southeast-2:123456789012:on-call"
    alarm_names = { month = "demo-dev-spending-month", tokens = "demo-dev-spending-tokens", refused = "demo-dev-spending-refused" }
    logs = {
      month   = { description = "AI spending so far this month, in US$", function = "enrich", log_group_name = "/demo/dev/enrich", message = "monthly AI spending", field = "cost_usd", highest_over = "2.5", within = "day" }
      tokens  = { description = "Many tokens.", function = "enrich", log_group_name = "/demo/dev/enrich", message = "used", field = "use.tokens", total_over = 9, within = "hour" }
      refused = { description = "Many refused sign-ins", function = "api", log_group_name = "/demo/dev/api", message = "sign-in refused", count_over = 0, within = "hour" }
    }
` + variables + `
  }
` + asserts + `
}
`
}

var alarmsModuleTests = map[string]string{
	"notopic.tftest.hcl": strings.Replace(alarmsTest("    alarm = { send = false }", `
  assert {
    condition     = alltrue([for a in aws_cloudwatch_metric_alarm.this : length(coalesce(a.alarm_actions, [])) + length(coalesce(a.ok_actions, [])) == 0])
    error_message = "an alarm without a topic sends somewhere"
  }
`), `"arn:aws:sns:ap-southeast-2:123456789012:on-call"`, `""`, 1),
	"alarms.tftest.hcl": alarmsTest("", `
  assert {
    condition     = aws_cloudwatch_log_metric_filter.this["month"].pattern == "{ ($.msg = \"monthly AI spending\") && ($.cost_usd = *) }" && aws_cloudwatch_log_metric_filter.this["month"].metric_transformation[0].value == "$.cost_usd" && aws_cloudwatch_log_metric_filter.this["month"].metric_transformation[0].namespace == "rdk/demo/dev" && aws_cloudwatch_log_metric_filter.this["month"].metric_transformation[0].name == "demo-dev-spending-month" && aws_cloudwatch_log_metric_filter.this["month"].metric_transformation[0].default_value == "0"
    error_message = "the filter month finds other lines, or gives another number"
  }
  assert {
    condition     = aws_cloudwatch_log_metric_filter.this["tokens"].pattern == "{ ($.msg = \"used\") && ($.use.tokens = *) }" && aws_cloudwatch_log_metric_filter.this["tokens"].metric_transformation[0].value == "$.use.tokens" && aws_cloudwatch_log_metric_filter.this["tokens"].metric_transformation[0].namespace == "rdk/demo/dev" && aws_cloudwatch_log_metric_filter.this["tokens"].metric_transformation[0].name == "demo-dev-spending-tokens" && aws_cloudwatch_log_metric_filter.this["tokens"].metric_transformation[0].default_value == "0"
    error_message = "the filter tokens finds other lines, or gives another number"
  }
  assert {
    condition     = aws_cloudwatch_log_metric_filter.this["refused"].pattern == "{ $.msg = \"sign-in refused\" }" && aws_cloudwatch_log_metric_filter.this["refused"].metric_transformation[0].value == "1" && aws_cloudwatch_log_metric_filter.this["refused"].metric_transformation[0].namespace == "rdk/demo/dev" && aws_cloudwatch_log_metric_filter.this["refused"].metric_transformation[0].name == "demo-dev-spending-refused" && aws_cloudwatch_log_metric_filter.this["refused"].metric_transformation[0].default_value == "0"
    error_message = "the filter refused finds other lines, or gives another number"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.this["month"].alarm_name == "demo-dev-spending-month" && aws_cloudwatch_metric_alarm.this["month"].statistic == "Maximum" && aws_cloudwatch_metric_alarm.this["month"].period == 86400 && aws_cloudwatch_metric_alarm.this["month"].evaluation_periods == 1 && aws_cloudwatch_metric_alarm.this["month"].comparison_operator == "GreaterThanThreshold" && aws_cloudwatch_metric_alarm.this["month"].threshold == 2.5 && aws_cloudwatch_metric_alarm.this["month"].treat_missing_data == "notBreaching"
    error_message = "the alarm month has another limit"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.this["month"].namespace == "rdk/demo/dev" && aws_cloudwatch_metric_alarm.this["month"].metric_name == "demo-dev-spending-month"
    error_message = "the alarm month is not about its own number"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.this["month"].alarm_description == "AI spending so far this month, in US$. The highest cost_usd in \"monthly AI spending\", which the function enrich logs, was more than 2.5 in the last 24 hours. See the function's log."
    error_message = "the description is: ${aws_cloudwatch_metric_alarm.this["month"].alarm_description}"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.this["tokens"].alarm_name == "demo-dev-spending-tokens" && aws_cloudwatch_metric_alarm.this["tokens"].statistic == "Sum" && aws_cloudwatch_metric_alarm.this["tokens"].period == 3600 && aws_cloudwatch_metric_alarm.this["tokens"].evaluation_periods == 1 && aws_cloudwatch_metric_alarm.this["tokens"].comparison_operator == "GreaterThanThreshold" && aws_cloudwatch_metric_alarm.this["tokens"].threshold == 9 && aws_cloudwatch_metric_alarm.this["tokens"].treat_missing_data == "notBreaching"
    error_message = "the alarm tokens has another limit"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.this["tokens"].namespace == "rdk/demo/dev" && aws_cloudwatch_metric_alarm.this["tokens"].metric_name == "demo-dev-spending-tokens"
    error_message = "the alarm tokens is not about its own number"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.this["tokens"].alarm_description == "Many tokens. The total of use.tokens in \"used\", which the function enrich logs, was more than 9 in the last 60 minutes. See the function's log."
    error_message = "the description is: ${aws_cloudwatch_metric_alarm.this["tokens"].alarm_description}"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.this["refused"].alarm_name == "demo-dev-spending-refused" && aws_cloudwatch_metric_alarm.this["refused"].statistic == "Sum" && aws_cloudwatch_metric_alarm.this["refused"].period == 3600 && aws_cloudwatch_metric_alarm.this["refused"].evaluation_periods == 1 && aws_cloudwatch_metric_alarm.this["refused"].comparison_operator == "GreaterThanThreshold" && aws_cloudwatch_metric_alarm.this["refused"].threshold == 0 && aws_cloudwatch_metric_alarm.this["refused"].treat_missing_data == "notBreaching"
    error_message = "the alarm refused has another limit"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.this["refused"].namespace == "rdk/demo/dev" && aws_cloudwatch_metric_alarm.this["refused"].metric_name == "demo-dev-spending-refused"
    error_message = "the alarm refused is not about its own number"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.this["refused"].alarm_description == "Many refused sign-ins. The function api logged \"sign-in refused\" more than 0 times in the last 60 minutes. See the function's log."
    error_message = "the description is: ${aws_cloudwatch_metric_alarm.this["refused"].alarm_description}"
  }
  assert {
    condition     = aws_cloudwatch_log_metric_filter.this["month"].log_group_name == "/demo/dev/enrich" && aws_cloudwatch_log_metric_filter.this["refused"].log_group_name == "/demo/dev/api"
    error_message = "a filter is on the log of another function"
  }
  assert {
    condition     = alltrue([for a in aws_cloudwatch_metric_alarm.this : a.actions_enabled && a.alarm_actions == toset([var.alarm_topic]) && a.ok_actions == toset([var.alarm_topic])])
    error_message = "an alarm does not send when it goes off and when it is over"
  }
`),
	"quiet.tftest.hcl": alarmsTest(`    alarm = { send = false }`, `
  assert {
    condition     = alltrue([for a in aws_cloudwatch_metric_alarm.this : !a.actions_enabled])
    error_message = "an alarm sends, and should not"
  }
`),
}

func TestAlarmsModule(t *testing.T) {
	t.Parallel()
	testModule(t, alarms.New().ModuleFS(), alarmsModuleTests)
}

// deployTestsModuleTests look at the documents before the provider makes JSON of them, which
// the mock does not do.
var deployTestsModuleTests = map[string]string{
	"role.tftest.hcl": `
mock_provider "aws" {
  mock_data "aws_partition" {
    defaults = { partition = "aws-cn" }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  mock_data "aws_iam_policy_document" {
    defaults = { json = "{}" }
  }
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws-cn:iam::123456789012:role/rdk/demo/dev/demo-dev-smoke" }
  }
}

variables {
  role_name          = "demo-dev-smoke"
  role_path          = "/rdk/demo/dev/"
  role_boundary_name = "demo-dev-boundary"
  environment        = "dev"
  repository         = { owner = "octo-org", owner_id = "111", name = "app", id = "222" }
  policy_statements = [
    { effect = "Allow", actions = ["execute-api:Invoke"], resources = ["arn:x/GET/a/*"] },
    { effect = "Deny", actions = ["execute-api:Invoke"], resources = ["arn:x/GET/a/b"] },
  ]
  values = { RDK_API_CORE_URL = "https://x" }
}

run "role" {
  assert {
    condition     = aws_iam_role.this.name == "demo-dev-smoke" && aws_iam_role.this.path == "/rdk/demo/dev/" && aws_iam_role.this.permissions_boundary == "arn:aws-cn:iam::123456789012:policy/demo-dev-boundary"
    error_message = "the role is not where the apply role may make one"
  }
  assert {
    condition     = length(data.aws_iam_policy_document.assume_role.statement) == 1 && data.aws_iam_policy_document.assume_role.statement[0].actions == toset(["sts:AssumeRoleWithWebIdentity"])
    error_message = "there is another way in"
  }
  assert {
    condition     = one(data.aws_iam_policy_document.assume_role.statement[0].principals).identifiers == toset(["arn:aws-cn:iam::123456789012:oidc-provider/token.actions.githubusercontent.com"])
    error_message = "the role trusts something else than GitHub"
  }
  assert {
    condition = { for c in data.aws_iam_policy_document.assume_role.statement[0].condition : c.variable => "${c.test} ${join(",", c.values)}" } == {
      "token.actions.githubusercontent.com:aud"           = "StringEquals sts.amazonaws.com"
      "token.actions.githubusercontent.com:sub"           = "StringEquals repo:octo-org@111/app@222:environment:rdk-tests-dev"
      "token.actions.githubusercontent.com:ref"           = "StringEquals refs/heads/main"
      "token.actions.githubusercontent.com:repository_id" = "StringEquals 222"
    }
    error_message = "the role trusts other jobs"
  }
  assert {
    condition     = [for s in data.aws_iam_policy_document.connections.statement : "${s.effect} ${join(",", s.actions)} ${join(",", s.resources)}"] == ["Allow execute-api:Invoke arn:x/GET/a/*", "Deny execute-api:Invoke arn:x/GET/a/b"]
    error_message = "the policy is not the connections'"
  }
  assert {
    condition     = output.tests == { role_arn = "arn:aws-cn:iam::123456789012:role/rdk/demo/dev/demo-dev-smoke", values = tomap({ RDK_API_CORE_URL = "https://x" }) }
    error_message = "the pipeline does not get what it needs"
  }
}

# Tests that make only calls which are open to anyone need no leave. AWS refuses a policy that
# says nothing.
run "no_leave" {
  variables {
    policy_statements = []
  }
  assert {
    condition     = length(aws_iam_role_policy.connections) == 0
    error_message = "there is a policy with nothing in it"
  }
  assert {
    condition     = output.tests.values.RDK_API_CORE_URL == "https://x"
    error_message = "the pipeline does not get what it needs"
  }
}
`,
}

// The module of browser-tests has that of deploy-tests in it, which the tests above look at, for
// definitions that log in. Others have nothing in AWS.
var browserTestsModuleTests = map[string]string{
	"role.tftest.hcl": `
mock_provider "aws" {
  mock_data "aws_partition" {
    defaults = { partition = "aws" }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  mock_data "aws_iam_policy_document" {
    defaults = { json = "{}" }
  }
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws:iam::123456789012:role/rdk/demo/dev/demo-dev-pages" }
  }
}

run "without_a_login" {
  variables {
    values = { RDK_SITE_URL = "https://x" }
  }
  assert {
    condition     = length(module.role) == 0 && output.tests == { role_arn = null, values = tomap({ RDK_SITE_URL = "https://x" }) }
    error_message = "there is a role, or the pipeline does not get the address"
  }
}

run "with_a_login" {
  variables {
    role_name          = "demo-dev-pages"
    role_path          = "/rdk/demo/dev/"
    role_boundary_name = "demo-dev-boundary"
    environment        = "dev"
    repository         = { owner = "octo-org", owner_id = "111", name = "app", id = "222" }
    policy_statements  = [{ effect = "Allow", actions = ["cognito-idp:AddUserPoolClientSecret"], resources = ["arn:x"] }]
    values             = { RDK_SITE_URL = "https://x", RDK_LOGIN = "off" }
  }
  assert {
    condition     = output.tests == { role_arn = "arn:aws:iam::123456789012:role/rdk/demo/dev/demo-dev-pages", values = tomap({ RDK_SITE_URL = "https://x", RDK_LOGIN = "off" }) }
    error_message = "the pipeline does not get the role and the values"
  }
}
`,
}

func TestBrowserTestsModule(t *testing.T) {
	t.Parallel()
	testModule(t, browsertests.New().ModuleFS(), browserTestsModuleTests)
}

// TestDeployTestsModule applies the module with a mocked provider.
func TestDeployTestsModule(t *testing.T) {
	t.Parallel()
	testModule(t, deploytests.New().ModuleFS(), deployTestsModuleTests)
}

// cdnTest is a test of the cdn module, likewise.
func cdnTest(variables, asserts string) string {
	return `
mock_provider "aws" {
  mock_resource "aws_cloudfront_distribution" {
    defaults = { arn = "arn:aws:cloudfront::123456789012:distribution/E1", id = "E1", domain_name = "d1.cloudfront.net", hosted_zone_id = "Z2" }
  }
  mock_resource "aws_acm_certificate" {
    defaults = {
      arn                       = "arn:aws:acm:us-east-1:123456789012:certificate/c1"
      domain_validation_options = [{ domain_name = "app.example.com", resource_record_name = "_abc.app.example.com.", resource_record_type = "CNAME", resource_record_value = "_def.acm-validations.aws." }]
    }
  }
  mock_resource "aws_cloudfront_function" {
    defaults = { arn = "arn:aws:cloudfront::123456789012:function/demo-dev-site" }
  }
  mock_resource "aws_cloudfront_origin_access_control" {
    defaults = { id = "A1" }
  }
  mock_resource "aws_wafv2_web_acl" {
    defaults = { arn = "arn:aws:wafv2:us-east-1:123456789012:global/webacl/demo-dev-site/0f" }
  }
}

variables {
  function_name      = "demo-dev-site"
  access_name        = "demo-dev-site"
  firewall_name      = "demo-dev-site"
  description        = "The web app, for all"
  bucket_domain_name = "demo-dev-files.s3.ap-southeast-2.amazonaws.com"
  unknown_paths      = "not-found"
  errors_alarm_name  = "demo-dev-site-errors"
  alarm_topic        = "arn:aws:sns:ap-southeast-2:123456789012:on-call"
  helper_function    = "demo-dev-rdk-cdn-numbers"
}

run "cdn" {
  variables {
    ` + variables + `
  }
` + asserts + `
}
`
}

var cdnModuleTests = map[string]string{
	"free.tftest.hcl": cdnTest("", `
  assert {
    condition     = one(aws_cloudfront_distribution.this.origin).domain_name == var.bucket_domain_name && one(aws_cloudfront_distribution.this.origin).origin_access_control_id == "A1" && length(one(aws_cloudfront_distribution.this.origin).s3_origin_config) == 0
    error_message = "the files do not come from the bucket, with signed requests"
  }
  assert {
    condition     = aws_cloudfront_origin_access_control.this.signing_behavior == "always" && aws_cloudfront_origin_access_control.this.signing_protocol == "sigv4" && aws_cloudfront_origin_access_control.this.origin_access_control_origin_type == "s3"
    error_message = "not every request to the bucket is signed"
  }
  assert {
    condition = alltrue([
      aws_cloudfront_distribution.this.enabled, aws_cloudfront_distribution.this.is_ipv6_enabled, aws_cloudfront_distribution.this.http_version == "http2and3",
      aws_cloudfront_distribution.this.price_class == "PriceClass_All", aws_cloudfront_distribution.this.default_root_object == "index.html",
      aws_cloudfront_distribution.this.viewer_certificate[0].cloudfront_default_certificate, aws_cloudfront_distribution.this.comment == "The web app, for all",
    ])
    error_message = "a setting of the CDN is not right"
  }
  assert {
    condition     = length(aws_cloudfront_distribution.this.logging_config) + length(aws_cloudfront_distribution.this.custom_error_response) + length(aws_cloudfront_distribution.this.ordered_cache_behavior) == 0
    error_message = "the CDN has logs, error pages or a second rule for its cache"
  }
  assert {
    condition = alltrue([for b in aws_cloudfront_distribution.this.default_cache_behavior : alltrue([
      b.viewer_protocol_policy == "redirect-to-https", b.compress, toset(b.allowed_methods) == toset(["GET", "HEAD"]),
      b.cache_policy_id == "658327ea-f89d-4fab-a63d-7e88639e58f6", b.response_headers_policy_id == "67f7725c-6f97-4210-82d7-5512b31e9d03",
      one(b.function_association).event_type == "viewer-request", one(b.function_association).function_arn == aws_cloudfront_function.this.arn,
    ])])
    error_message = "what the CDN does with a request is not right"
  }
  assert {
    condition     = aws_cloudfront_function.this.runtime == "cloudfront-js-2.0" && aws_cloudfront_function.this.publish && startswith(aws_cloudfront_function.this.code, "const startPage = false;\nconst ownName = \"\";\n//") && endswith(aws_cloudfront_function.this.code, "}\n")
    error_message = "the function for the paths is not right"
  }
  assert {
    condition     = aws_wafv2_web_acl.this[0].region == "us-east-1" && aws_wafv2_web_acl.this[0].scope == "CLOUDFRONT" && length(aws_wafv2_web_acl.this[0].default_action[0].allow) == 1
    error_message = "the firewall is not CloudFront's, or does not let ordinary requests in"
  }
  assert {
    condition = alltrue([for r in aws_wafv2_web_acl.this[0].rule : alltrue([
      r.statement[0].rate_based_statement[0].limit == 2000, r.statement[0].rate_based_statement[0].evaluation_window_sec == 300,
      r.statement[0].rate_based_statement[0].aggregate_key_type == "IP", length(r.action[0].block) == 1, !r.visibility_config[0].sampled_requests_enabled,
    ])]) && length(aws_wafv2_web_acl.this[0].rule) == 1 && !aws_wafv2_web_acl.this[0].visibility_config[0].sampled_requests_enabled
    error_message = "the firewall does not stop an address after 2,000 requests in 5 minutes, or keeps visitors' addresses"
  }
  assert {
    condition     = aws_cloudfront_distribution.this.web_acl_id == aws_wafv2_web_acl.this[0].arn
    error_message = "the CDN does not have the firewall"
  }
  assert {
    condition     = aws_pricingplanmanager_subscription.this[0].plan_family == "CloudFront" && aws_pricingplanmanager_subscription.this[0].plan_tier == "FREE" && aws_pricingplanmanager_subscription.this[0].approval_mode == null && toset(aws_pricingplanmanager_subscription.this[0].resource_arns) == toset([aws_cloudfront_distribution.this.arn, aws_wafv2_web_acl.this[0].arn])
    error_message = "the CDN and its firewall are not on the Free plan"
  }
  assert {
    condition     = aws_cloudfront_distribution.this.tags == tomap({ Purpose = "The web app for all" }) && aws_cloudfront_function.this.tags == aws_cloudfront_distribution.this.tags && aws_wafv2_web_acl.this[0].tags == aws_cloudfront_distribution.this.tags
    error_message = "the tags are not right: ${jsonencode(aws_cloudfront_distribution.this.tags)}"
  }
  assert {
    condition     = [output.arn, output.id, output.domain_name, output.url] == ["arn:aws:cloudfront::123456789012:distribution/E1", "E1", "d1.cloudfront.net", "https://d1.cloudfront.net"]
    error_message = "the outputs are not right"
  }
`),
	// Without a name nothing is made for one, and the certificate is CloudFront's own.
	"no_name.tftest.hcl": cdnTest("", `
  assert {
    condition     = length(aws_acm_certificate.this) + length(aws_acm_certificate_validation.this) == 0 && length(coalesce(aws_cloudfront_distribution.this.aliases, [])) == 0 && one(aws_cloudfront_distribution.this.viewer_certificate).cloudfront_default_certificate
    error_message = "a CDN without a name has a certificate or a name"
  }
  assert {
    condition     = output.url == "https://d1.cloudfront.net" && output.domain_name == "d1.cloudfront.net" && output.domain_proof == null && output.domain_address == null
    error_message = "the outputs are not those of a CDN without a name"
  }
`),
	"name.tftest.hcl": cdnTest(`
    domain_name   = "app.example.com"
    domain_proved = "_abc.app.example.com"
`, `
  assert {
    condition     = aws_acm_certificate.this[0].domain_name == "app.example.com" && aws_acm_certificate.this[0].validation_method == "DNS" && aws_acm_certificate.this[0].region == "us-east-1" && aws_acm_certificate.this[0].tags.Purpose == aws_cloudfront_distribution.this.tags.Purpose
    error_message = "the certificate is not one that CloudFront takes, for the name"
  }
  assert {
    condition     = aws_acm_certificate_validation.this[0].region == "us-east-1" && aws_acm_certificate_validation.this[0].validation_record_fqdns == toset(["_abc.app.example.com"])
    error_message = "the CDN does not wait for the proof of its certificate"
  }
  assert {
    condition     = aws_cloudfront_distribution.this.aliases == toset(["app.example.com"]) && one(aws_cloudfront_distribution.this.viewer_certificate).acm_certificate_arn == aws_acm_certificate.this[0].arn && one(aws_cloudfront_distribution.this.viewer_certificate).ssl_support_method == "sni-only" && one(aws_cloudfront_distribution.this.viewer_certificate).minimum_protocol_version == "TLSv1.2_2025"
    error_message = "the CDN does not have the name, its certificate, or TLS 1.2 at least"
  }
  assert {
    condition     = strcontains(aws_cloudfront_function.this.code, "\nconst ownName = \"app.example.com\";\n")
    error_message = "the function does not know the name"
  }
  assert {
    condition     = output.url == "https://app.example.com" && output.domain_name == "d1.cloudfront.net" && output.domain_address == { target = "d1.cloudfront.net", zone_id = "Z2" } && output.domain_proof == { name = "_abc.app.example.com.", type = "CNAME", value = "_def.acm-validations.aws." }
    error_message = "the outputs are not those of a CDN with a name"
  }
  assert {
    condition     = strcontains(aws_cloudwatch_metric_alarm.errors.alarm_description, "app.example.com")
    error_message = "the alarm does not say which site it is by the address that people know"
  }
`),
	"by_use.tftest.hcl": cdnTest(`
    plan                = "pay-as-you-go"
    unknown_paths       = "start-page"
    deletion_protection = false
    description         = "`+strings.Repeat("ö ", 150)+`"`, `
  assert {
    condition     = length(aws_wafv2_web_acl.this) + length(aws_pricingplanmanager_subscription.this) == 0 && try(length(aws_cloudfront_distribution.this.web_acl_id), 0) == 0
    error_message = "a CDN that is charged by use has a firewall or a plan"
  }
  assert {
    condition     = startswith(aws_cloudfront_function.this.code, "const startPage = true;\n")
    error_message = "unknown paths do not get the start page"
  }
  assert {
    condition     = aws_cloudfront_distribution.this.tags["rdk:deletable"] == "true" && !contains(keys(aws_cloudfront_function.this.tags), "rdk:deletable")
    error_message = "without its protection the CDN lacks the tag to delete it by"
  }
  assert {
    condition     = aws_cloudfront_distribution.this.comment == "${join(" ", [for i in range(42) : "ö"])} ö"
    error_message = "a long description is not cut at 128 bytes, but is ${aws_cloudfront_distribution.this.comment}"
  }
`),
	"rate.tftest.hcl": cdnTest(`requests_per_address = 50`, `
  assert {
    condition     = one(aws_wafv2_web_acl.this[0].rule).statement[0].rate_based_statement[0].limit == 50
    error_message = "requests_per_address is not used"
  }
`),
	"alarm.tftest.hcl": cdnTest("", `
  assert {
    condition     = aws_cloudwatch_metric_alarm.errors.alarm_name == "demo-dev-site-errors" && one(aws_cloudwatch_metric_alarm.errors.metric_query).expression == "FIRST(LAMBDA('demo-dev-rdk-cdn-numbers', 'E1'))" && one(aws_cloudwatch_metric_alarm.errors.metric_query).period == 60 && one(aws_cloudwatch_metric_alarm.errors.metric_query).return_data
    error_message = "the alarm does not ask the function about this CDN"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.errors.comparison_operator == "GreaterThanOrEqualToThreshold" && aws_cloudwatch_metric_alarm.errors.threshold == 5 && aws_cloudwatch_metric_alarm.errors.evaluation_periods == 1 && aws_cloudwatch_metric_alarm.errors.treat_missing_data == "notBreaching"
    error_message = "the alarm does not go off for 5 errors"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.errors.actions_enabled && alltrue([for a in [aws_cloudwatch_metric_alarm.errors.alarm_actions, aws_cloudwatch_metric_alarm.errors.ok_actions, aws_cloudwatch_metric_alarm.errors.insufficient_data_actions] : a == toset([var.alarm_topic])])
    error_message = "the alarm does not send when it goes off, when it is over, and when the function does not answer"
  }
  assert {
    condition     = strcontains(aws_cloudwatch_metric_alarm.errors.alarm_description, "The CDN E1 (d1.cloudfront.net) gave answers in the 500s, 5 or more within 5 minutes.") && strcontains(aws_cloudwatch_metric_alarm.errors.alarm_description, "the function demo-dev-rdk-cdn-numbers does not answer")
    error_message = "the message does not say what happened: ${aws_cloudwatch_metric_alarm.errors.alarm_description}"
  }
  assert {
    condition     = output.dashboard.alarms == [aws_cloudwatch_metric_alarm.errors.arn] && alltrue([for lines in output.dashboard.lines : one(lines).region == "us-east-1" && one(lines).dimensions == { DistributionId = "E1", Region = "Global" }])
    error_message = "the dashboard gets ${jsonencode(output.dashboard)}"
  }
}

run "changed" {
  variables {
    alarm = { errors = 1, send = false }
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.errors.threshold == 1 && !aws_cloudwatch_metric_alarm.errors.actions_enabled && strcontains(aws_cloudwatch_metric_alarm.errors.alarm_description, "gave answers in the 500s within 5 minutes.")
    error_message = "the settings of the alarm are not used"
  }
}

run "no_topic" {
  variables {
    alarm_topic = ""
    alarm       = { errors = null, send = false }
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.errors.threshold == 5 && length(coalesce(aws_cloudwatch_metric_alarm.errors.alarm_actions, [])) + length(coalesce(aws_cloudwatch_metric_alarm.errors.ok_actions, [])) + length(coalesce(aws_cloudwatch_metric_alarm.errors.insufficient_data_actions, [])) == 0
    error_message = "an alarm without a topic sends somewhere, or null is a number"
  }
`),
}

// TestCDNModule applies the module with a mocked provider.
func TestCDNModule(t *testing.T) {
	t.Parallel()
	testModule(t, quickCDN(t, "0"), cdnModuleTests)
}

// cdnNumbersTests, likewise: the function that the alarms of CDNs ask for their number.
var cdnNumbersTests = map[string]string{
	"numbers.tftest.hcl": `
mock_provider "aws" {
  mock_data "aws_partition" {
    defaults = { partition = "aws-cn" }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  mock_data "aws_iam_policy_document" {
    defaults = { json = "{}" }
  }
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws-cn:iam::123456789012:role/rdk/demo/dev/demo-dev-rdk-cdn-numbers" }
  }
  mock_resource "aws_cloudwatch_log_group" {
    defaults = { arn = "arn:aws-cn:logs:cn-north-1:123456789012:log-group:/demo/dev/rdk/cdn-numbers" }
  }
}

variables {
  name               = "demo-dev-rdk-cdn-numbers"
  role_name          = "demo-dev-rdk-cdn-numbers"
  log_group_name     = "/demo/dev/rdk/cdn-numbers"
  role_path          = "/rdk/demo/dev/"
  role_boundary_name = "demo-dev-rdk-boundary"
}

run "function" {
  assert {
    condition     = aws_lambda_function.this.function_name == var.name && aws_lambda_function.this.handler == "cdn_numbers.handler" && aws_lambda_function.this.timeout == 4 && aws_lambda_function.this.role == aws_iam_role.this.arn && aws_lambda_function.this.source_code_hash == filebase64sha256(aws_lambda_function.this.filename)
    error_message = "the function is not the one in the file, or an alarm would not wait for it"
  }
  assert {
    condition     = one(aws_lambda_function.this.logging_config).log_group == "/demo/dev/rdk/cdn-numbers" && aws_cloudwatch_log_group.this.retention_in_days == 30
    error_message = "the log is elsewhere, or is kept for ever"
  }
  assert {
    condition     = aws_iam_role.this.path == "/rdk/demo/dev/" && aws_iam_role.this.permissions_boundary == "arn:aws-cn:iam::123456789012:policy/demo-dev-rdk-boundary"
    error_message = "the deployment may not make this role"
  }
  assert {
    condition     = [for s in data.aws_iam_policy_document.numbers.statement : "${join(",", s.actions)} ${join(",", s.resources)}"] == ["cloudwatch:GetMetricStatistics *", "logs:CreateLogStream,logs:PutLogEvents arn:aws-cn:logs:cn-north-1:123456789012:log-group:/demo/dev/rdk/cdn-numbers:*"]
    error_message = "the function may do something else than read numbers and write its log"
  }
  assert {
    condition     = aws_lambda_permission.alarms.principal == "lambda.datasource.cloudwatch.amazonaws.com" && aws_lambda_permission.alarms.source_account == "123456789012" && aws_lambda_permission.alarms.action == "lambda:InvokeFunction" && aws_lambda_permission.alarms.function_name == var.name
    error_message = "somebody else than this account's alarms may call it, or they may not"
  }
  assert {
    condition     = output.function_name == var.name
    error_message = "the alarms get another name"
  }
}

run "a_policy" {
  variables {
    logs = { keep_days = 7 }
  }
  assert {
    condition     = aws_cloudwatch_log_group.this.retention_in_days == 7
    error_message = "the log is not kept for as long as the policy says"
  }
}
`,
}

func TestCDNNumbersModule(t *testing.T) {
	t.Parallel()
	testModule(t, cdnnumbers.New().Module, cdnNumbersTests)
}

// The CDN needs the bucket's domain name, and the bucket's policy the CDN's ARN. Terraform must find
// an order for that: to make both, to take the CDN away, to put one before a bucket that was there,
// and, at the end of the test, to delete all of it.
func TestACDNAndItsBucketAreNoCycle(t *testing.T) {
	t.Parallel()
	root := fstest.MapFS{"main.tf": {Data: []byte(`
variable "served" {
  type = bool
}

variable "plan" {
  type = string
}

module "files" {
  source        = "./files"
  name          = "demo-dev-files"
  account_local = false
  description   = "d"
  cdn_arn       = one(module.site[*].arn)
}

module "site" {
  count              = var.served ? 1 : 0
  source             = "./site"
  function_name      = "demo-dev-site"
  access_name        = "demo-dev-site"
  firewall_name      = "demo-dev-site"
  description        = "d"
  unknown_paths      = "not-found"
  plan               = var.plan
  bucket_domain_name = module.files.regional_domain_name
  errors_alarm_name  = "demo-dev-site-errors"
  alarm_topic        = ""
  helper_function    = "demo-dev-rdk-cdn-numbers"
}

# Whatever writes to the bucket still waits for all its settings, the policy among them.
output "bucket" {
  value = module.files.name
}
`)}}
	for name, module := range map[string]fs.FS{"files": s3bucket.New().ModuleFS(), "site": quickCDN(t, "0")} {
		files, err := fs.ReadDir(module, ".")
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			b, err := fs.ReadFile(module, f.Name())
			if err != nil {
				t.Fatal(err)
			}
			root[name+"/"+f.Name()] = &fstest.MapFile{Data: b}
		}
	}
	const mock = `mock_provider "aws" {
  mock_resource "aws_cloudfront_distribution" {
    defaults = { arn = "arn:aws:cloudfront::123456789012:distribution/E1" }
  }
  mock_resource "aws_cloudfront_function" {
    defaults = { arn = "arn:aws:cloudfront::123456789012:function/demo-dev-site" }
  }
  mock_resource "aws_wafv2_web_acl" {
    defaults = { arn = "arn:aws:wafv2:us-east-1:123456789012:global/webacl/demo-dev-site/0f" }
  }
}
`
	run := func(name string, served bool, plan string) string {
		return fmt.Sprintf("run %q {\n  variables {\n    served = %v\n    plan   = %q\n  }\n}\n", name, served, plan)
	}
	const free, byUse = "free", "pay-as-you-go"
	testModule(t, root, map[string]string{
		"both.tftest.hcl":   mock + run("made_together", true, free) + run("charged_by_use", true, byUse) + run("free_again", true, free) + run("without_the_cdn", false, free) + run("with_it_again", true, free),
		"before.tftest.hcl": mock + run("the_bucket_alone", false, free) + run("a_cdn_later", true, byUse) + run("then_free", true, free),
	})
}

// A zone makes both records of each name, and nothing where there is no domain.
func TestDNSZoneModule(t *testing.T) {
	t.Parallel()
	zone := func(zone, checks string) string {
		return `
mock_provider "aws" {
  mock_resource "aws_route53_record" {
    defaults = { fqdn = "_abc.login.example.com" }
  }
}

run "zone" {
  command = apply
  variables {
    asked = ["login"]
    ` + zone + `
  }
` + checks + `
}
`
	}
	testModule(t, dnszone.New().ModuleFS(), map[string]string{
		"names.tftest.hcl": zone(`zone      = { type = "route53", zone_id = "Z01", names = { login = "login.example.com" } }
    proofs    = { login = { name = "_abc.login.example.com.", type = "CNAME", value = "_def.acm-validations.aws." } }
    addresses = { login = { target = "d1.cloudfront.net", zone_id = "Z02" } }`, `
  assert {
    condition = alltrue([for r in values(aws_route53_record.proof) : r.zone_id == "Z01" && r.name == "_abc.login.example.com" && r.type == "CNAME" &&
    r.records == toset(["_def.acm-validations.aws."]) && r.allow_overwrite == false]) && length(aws_route53_record.proof) == 1
    error_message = "the certificate is not proved"
  }
  assert {
    condition = alltrue([for r in values(aws_route53_record.address) : r.zone_id == "Z01" && r.name == "login.example.com" && r.type == "A" &&
    one(r.alias).name == "d1.cloudfront.net" && one(r.alias).zone_id == "Z02" && r.allow_overwrite == false]) && length(aws_route53_record.address) == 1
    error_message = "the name leads nowhere"
  }
  assert {
    condition     = output.names == { login = "login.example.com" } && output.proved == { login = "_abc.login.example.com" }
    error_message = "what asked for the name does not get it"
  }`),
		// An API's name has both addresses too, and its first record is where it was before.
		"api.tftest.hcl": strings.Replace(zone(`zone      = { type = "route53", zone_id = "Z01", names = { api = "api.example.com", login = "login.example.com" } }
    proofs    = { api = { name = "_abc.api.example.com.", type = "CNAME", value = "_def.acm-validations.aws." }, login = { name = "_abc.login.example.com.", type = "CNAME", value = "_def.acm-validations.aws." } }
    addresses = { api = { target = "d-abc.execute-api.ap-southeast-2.amazonaws.com", zone_id = "Z03" }, login = { target = "d1.cloudfront.net", zone_id = "Z02" } }
    ipv6_names = ["api"]`, `
  assert {
    condition = alltrue([for r in [aws_route53_record.address["api"], aws_route53_record.address_ipv6["api"]] : r.zone_id == "Z01" && r.name == "api.example.com" &&
    one(r.alias).name == "d-abc.execute-api.ap-southeast-2.amazonaws.com" && one(r.alias).zone_id == "Z03" && !one(r.alias).evaluate_target_health && r.allow_overwrite == false]) && aws_route53_record.address["api"].type == "A" && aws_route53_record.address_ipv6["api"].type == "AAAA"
    error_message = "the API's name leads nowhere"
  }
  assert {
    condition     = keys(aws_route53_record.address) == ["api", "login"] && keys(aws_route53_record.address_ipv6) == ["api"] && length(aws_route53_record.site) + length(aws_route53_record.site_ipv6) == 0
    error_message = "a name has the records of the other sort"
  }`), `asked = ["login"]`, `asked = ["api", "login"]`, 1),
		// A site has an address for IPv6 too. A login name has only the one that Cognito asks for.
		"site.tftest.hcl": strings.Replace(zone(`zone      = { type = "route53", zone_id = "Z01", names = { app = "example.com", login = "login.example.com" } }
    proofs    = { app = { name = "_abc.example.com.", type = "CNAME", value = "_def.acm-validations.aws." }, login = { name = "_abc.login.example.com.", type = "CNAME", value = "_def.acm-validations.aws." } }
    addresses = { login = { target = "d1.cloudfront.net", zone_id = "Z02" } }
    site_addresses = { app = { target = "d2.cloudfront.net", zone_id = "Z03" } }`, `
  assert {
    condition = alltrue([for r in concat(values(aws_route53_record.site), values(aws_route53_record.site_ipv6)) : r.zone_id == "Z01" && r.name == "example.com" &&
    one(r.alias).name == "d2.cloudfront.net" && one(r.alias).zone_id == "Z03" && !one(r.alias).evaluate_target_health && r.allow_overwrite == false]) && aws_route53_record.site["app"].type == "A" && aws_route53_record.site_ipv6["app"].type == "AAAA"
    error_message = "the site's name leads nowhere"
  }
  assert {
    condition     = keys(aws_route53_record.address) == ["login"] && keys(aws_route53_record.site) == ["app"] && keys(aws_route53_record.site_ipv6) == ["app"] && length(aws_route53_record.proof) == 2
    error_message = "a name has the records of the other sort"
  }
  assert {
    condition     = output.sites == ["example.com"]
    error_message = "a login name does not know which sites to wait for"
  }`), `asked = ["login"]`, `asked = ["app", "login"]`, 1),
		"none.tftest.hcl": zone(`zone      = { type = "none", zone_id = "", names = {} }
    proofs    = { login = null }
    addresses = { login = null }
    ipv6_names = ["login"]`, `
  assert {
    condition     = length(aws_route53_record.proof) + length(aws_route53_record.address) + length(aws_route53_record.address_ipv6) == 0 && output.names == { login = "" } && output.proved == { login = "" }
    error_message = "there is something where there is no domain"
  }`),
	})
}
