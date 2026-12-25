package main

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind/s3bucket"
)

// The apply role may change a bucket only once its tags count for access, so
// whatever is made with a bucket's outputs must be made after that and removed
// before it is undone. Only an output can say so: Terraform orders by what a value
// comes from, and these come from the bucket alone.
func TestBucketOutputsWaitForAccessByTag(t *testing.T) {
	b, err := os.ReadFile("internal/kind/s3bucket/module/outputs.tf")
	if err != nil {
		t.Fatal(err)
	}
	blocks := regexp.MustCompile(`(?ms)^output "([^"]+)" \{\n(.*?)^\}`).FindAllStringSubmatch(string(b), -1)
	if len(blocks) != 3 {
		t.Fatalf("found %d outputs, want 3", len(blocks))
	}
	for _, m := range blocks {
		if !regexp.MustCompile(`(?m)^  depends_on\s+= \[aws_s3_bucket_abac\.this, aws_s3_bucket_public_access_block\.this\]$`).MatchString(m[2]) {
			t.Errorf("output %s does not wait for the settings", m[1])
		}
	}
}

// deployedBucket is the state of a bucket that an earlier rdk deployed, with a
// consumer that has its name and ARN and a policy document made from them.
const deployedBucket = `{
  "version": 4, "terraform_version": "1.10.0", "serial": 1, "lineage": "00000000-0000-0000-0000-000000000000", "outputs": {},
  "resources": [
    {"module": "module.photos", "mode": "managed", "type": "aws_s3_bucket", "name": "this", "provider": "provider[\"PROVIDER\"]",
     "instances": [{"schema_version": 0, "attributes": {"id": "demo-dev-photos", "bucket": "demo-dev-photos", "arn": "arn:aws:s3:::demo-dev-photos",
       "region": "ap-southeast-2", "force_destroy": false, "bucket_namespace": "global", "object_lock_enabled": false, "bucket_prefix": "",
       "tags": {"Purpose": "d"}, "tags_all": {"Purpose": "d"}}}]},
    {"module": "module.photos", "mode": "managed", "type": "aws_s3_bucket_public_access_block", "name": "this", "provider": "provider[\"PROVIDER\"]",
     "instances": [{"schema_version": 0, "attributes": {"id": "demo-dev-photos", "bucket": "demo-dev-photos", "region": "ap-southeast-2",
       "block_public_acls": true, "block_public_policy": true, "ignore_public_acls": true, "restrict_public_buckets": true, "skip_destroy": true}}]},
    {"module": "module.photos", "mode": "managed", "type": "aws_s3_bucket_abac", "name": "this", "provider": "provider[\"PROVIDER\"]",
     "instances": [{"schema_version": 0, "attributes": {"bucket": "demo-dev-photos", "region": "ap-southeast-2", "expected_bucket_owner": null,
       "abac_status": [{"status": "Enabled"}]}}]},
    {"mode": "managed", "type": "aws_s3_bucket_notification", "name": "consumer", "provider": "provider[\"PROVIDER\"]",
     "instances": [{"schema_version": 0, "attributes": {"id": "demo-dev-photos", "bucket": "demo-dev-photos", "region": "ap-southeast-2", "eventbridge": true}}]},
    {"mode": "managed", "type": "aws_iam_role_policy", "name": "consumer", "provider": "provider[\"PROVIDER\"]",
     "instances": [{"schema_version": 0, "attributes": {"id": "r:connections", "name": "connections", "role": "r", "name_prefix": "",
       "policy": "{\"Statement\":[{\"Action\":\"s3:GetObject\",\"Effect\":\"Allow\",\"Resource\":\"arn:aws:s3:::demo-dev-photos/*\"}],\"Version\":\"2012-10-17\"}"}}]}
  ]
}`

const bucketRoot = `
provider "aws" {
  region                      = "ap-southeast-2"
  access_key                  = "none"
  secret_key                  = "none"
  skip_credentials_validation = true
  skip_requesting_account_id  = true
  skip_metadata_api_check     = true
}

module "photos" {
  source        = "./bucket"
  name          = "demo-dev-photos"
  description   = "d"
  account_local = false
}

resource "aws_s3_bucket_notification" "consumer" {
  bucket      = module.photos.name
  eventbridge = true
}

data "aws_iam_policy_document" "consumer" {
  statement {
    actions   = ["s3:GetObject"]
    resources = ["${module.photos.arn}/*"]
  }
}

resource "aws_iam_role_policy" "consumer" {
  name   = "connections"
  role   = "r"
  policy = data.aws_iam_policy_document.consumer.json
}
`

// Waiting changes the order of work and no resource: a project that is already
// deployed has nothing to do after an upgrade, not even in the policy that a
// connection makes from the bucket's ARN. The plan does not ask AWS anything.
func TestABucketThatIsDeployedHasNothingToChange(t *testing.T) {
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "bucket"), s3bucket.New().ModuleFS()); err != nil {
		t.Fatal(err)
	}
	tf := terraformBinary(t)
	provider := "registry.terraform.io/hashicorp/aws"
	if filepath.Base(tf) == "tofu" {
		provider = "registry.opentofu.org/hashicorp/aws"
	}
	writeFiles(t, dir, map[string]string{
		"main.tf":           bucketRoot,
		"pin.tf.json":       `{"terraform":{"required_providers":{"aws":{"source":"hashicorp/aws","version":"6.75.0"}}}}`,
		"terraform.tfstate": regexp.MustCompile("PROVIDER").ReplaceAllString(deployedBucket, provider),
	})
	runTerraform(t, tf, dir, "init", "-input=false", "-no-color")
	// -detailed-exitcode: any change is a failure.
	runTerraform(t, tf, dir, "plan", "-refresh=false", "-input=false", "-no-color", "-detailed-exitcode")
}
