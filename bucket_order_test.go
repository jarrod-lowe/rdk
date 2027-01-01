package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind/s3bucket"
)

// The apply role may change a bucket only once its tags count for access, so
// whatever is made with a bucket's outputs must be made after that and removed
// before it is undone. Only an output can say so: Terraform orders by what a value
// comes from, and these come from the bucket alone.
//
// One output is for the CDN that serves the bucket. The bucket's policy names that CDN, so it cannot
// wait for the policy, and it does not need to: a CDN only reads. No definition can refer to it.
func TestBucketOutputsWaitForAccessByTag(t *testing.T) {
	b, err := os.ReadFile("internal/kind/s3bucket/module/outputs.tf")
	if err != nil {
		t.Fatal(err)
	}
	blocks := regexp.MustCompile(`(?ms)^output "([^"]+)" \{\n(.*?)^\}`).FindAllStringSubmatch(string(b), -1)
	if len(blocks) != 6 {
		t.Fatalf("found %d outputs, want 6", len(blocks))
	}
	const forCDN = "regional_domain_name"
	if slices.Contains(s3bucket.New().Outputs(nil), forCDN) {
		t.Errorf("a definition can refer to %s, which does not wait for all the settings", forCDN)
	}
	for _, m := range blocks {
		if m[1] == forCDN {
			if !strings.Contains(m[2], "= [aws_s3_bucket_abac.this, aws_s3_bucket_public_access_block.this]\n") {
				t.Errorf("output %s does not wait for access by tag and for the bucket to be closed", m[1])
			}
			continue
		}
		if !regexp.MustCompile(`(?m)^  depends_on\s+= \[aws_s3_bucket_abac\.this, aws_s3_bucket_public_access_block\.this, aws_s3_bucket_policy\.this, aws_s3_bucket_versioning\.this, aws_s3_bucket_object_lock_configuration\.this, aws_s3_bucket_server_side_encryption_configuration\.this\]$`).MatchString(m[2]) {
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

// A bucket that an earlier rdk deployed gets versions, rules for what is removed, and a
// bucket policy, and nothing else happens to it: it is not changed or replaced, and nor is
// what uses it, not even the policy that a connection makes from the bucket's ARN. The
// plan does not ask AWS anything.
func TestABucketThatIsDeployedOnlyGetsMore(t *testing.T) {
	t.Parallel()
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
		"pin.tf.json":       pinnedProvider,
		"terraform.tfstate": regexp.MustCompile("PROVIDER").ReplaceAllString(deployedBucket, provider),
	})
	initTerraform(t, tf, dir)
	out, err := terraformOutput(terraformCommand(tf, dir, "plan", "-refresh=false", "-input=false", "-no-color", "-out=p.tfplan"))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "Plan: 3 to add, 0 to change, 0 to destroy.") {
		t.Errorf("more than three additions:\n%s", out)
	}
	for _, r := range []string{"aws_s3_bucket_versioning.this[0]", "aws_s3_bucket_lifecycle_configuration.this", "aws_s3_bucket_policy.this"} {
		if !strings.Contains(out, "# module.photos."+r+" will be created") {
			t.Errorf("no %s:\n%s", r, out)
		}
	}

	// The pull request says that old versions will not stay for ever, from the plan as
	// Terraform writes it, and says nothing else of the kind.
	plan, err := terraformOutput(terraformCommand(tf, dir, "show", "-json", "p.tfplan"))
	if err != nil {
		t.Fatalf("%v\n%s", err, plan)
	}
	writeFiles(t, dir, map[string]string{"plan.json": plan})
	comment, err := exec.Command("bash", "internal/pipeline/static/scripts/plan-summary.sh", "dev", "false", filepath.Join(dir, "plan.json")).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, comment)
	}
	if want := "`module.photos.aws_s3_bucket_lifecycle_configuration.this` (old versions from for ever to 30 days)."; !strings.Contains(string(comment), want) || strings.Count(string(comment), "**Warning:**") != 1 {
		t.Errorf("want one warning, with %s\n%s", want, comment)
	}
}
