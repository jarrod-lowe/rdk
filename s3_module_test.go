package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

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
	tf, err := exec.LookPath("tofu")
	if err != nil {
		tf, err = exec.LookPath("terraform")
	}
	if err != nil {
		t.Fatal("neither tofu nor terraform is installed; rdk's suite validates generated Terraform and must not pass without it")
	}
	dir := t.TempDir()
	module := s3bucket.New().ModuleFS()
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
	pin := `{"terraform":{"required_providers":{"aws":{"source":"hashicorp/aws","version":"6.75.0"}}}}`
	if err := os.WriteFile(filepath.Join(dir, "pin_override.tf.json"), []byte(pin), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, content := range s3ModuleTests {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-input=false", "-no-color"}, {"test", "-no-color"}} {
		cmd := exec.Command(tf, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "AWS_EC2_METADATA_DISABLED=true", "AWS_ACCESS_KEY_ID=", "AWS_SECRET_ACCESS_KEY=", "AWS_PROFILE=", "TF_IN_AUTOMATION=1", "CHECKPOINT_DISABLE=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
}
