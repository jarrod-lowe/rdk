package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/kind/s3bucket"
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

// TestS3BucketModule applies the module, for both settings of account_local,
// with the real terraform (or tofu) and a mocked provider: the name and
// namespace are right, access control by tag is on, and the public access block
// is kept on destroy.
func TestS3BucketModule(t *testing.T) {
	t.Parallel()
	testModule(t, s3bucket.New().ModuleFS(), s3ModuleTests)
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
    condition     = aws_lambda_function.this.environment[0].variables == tomap({ RDK_ENVIRONMENT = "live", RDK_ENVIRONMENT_TYPE = "prod" })
    error_message = "the function does not know its environment"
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
	tf := terraformBinary(t)
	dir := t.TempDir()
	files, err := fs.Glob(module, "*.tf")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		b, err := fs.ReadFile(module, name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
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
	runTerraform(t, tf, dir, "test", "-no-color")
}
