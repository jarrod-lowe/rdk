package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// invokePermissionTests are run against the module that makes a permission.
var invokePermissionTests = map[string]string{
	"permission.tftest.hcl": `
mock_provider "aws" {}

variables {
  consumer     = "on-upload"
  function_arn = "arn:aws:lambda:ap-southeast-2:123456789012:function:demo-dev-api"
  service      = "s3.amazonaws.com"
  source_arn   = "arn:aws:s3:::demo-dev-photos"
}

run "with_an_account" {
  variables {
    source_account = "123456789012"
  }
  assert {
    condition = (aws_lambda_permission.this.statement_id == "rdk-on-upload" && aws_lambda_permission.this.action == "lambda:InvokeFunction" &&
      aws_lambda_permission.this.principal == "s3.amazonaws.com" && aws_lambda_permission.this.function_name == var.function_arn &&
      aws_lambda_permission.this.source_arn == var.source_arn && aws_lambda_permission.this.source_account == "123456789012")
    error_message = "the permission is not what was asked for"
  }
  assert {
    condition     = output.function_arn == var.function_arn
    error_message = "the ARN changed on the way through"
  }
}

run "without" {
  command = plan
  variables {
    source_account = null
  }
  assert {
    condition     = aws_lambda_permission.this.source_arn == var.source_arn
    error_message = "the permission has no source"
  }
}
`,
}

func TestInvokePermissionModule(t *testing.T) {
	testModule(t, os.DirFS("internal/generate/static/invoke-permission"), invokePermissionTests)
}

// wholeStackTest applies a generated root, modules of the user's and all, with a
// mocked provider: there is no cycle, and every value arrives where it should.
const wholeStackTest = `
mock_provider "aws" {
  mock_data "aws_partition" {
    defaults = { partition = "aws-cn" }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "111111111111" }
  }
  mock_data "aws_region" {
    defaults = { region = "ap-southeast-2" }
  }
  mock_data "aws_iam_policy_document" {
    defaults = { json = "{}" }
  }
  mock_resource "aws_lambda_function" {
    defaults = { arn = "arn:aws:lambda:ap-southeast-2:111111111111:function:demo-dev-thumbnailer" }
  }
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws:iam::111111111111:role/rdk/demo/dev/x" }
  }
  mock_resource "aws_s3_bucket" {
    defaults = { arn = "arn:aws:s3:::the-photos" }
  }
}

variables {
  deployment = { account = "111111111111", region = "ap-southeast-2" }
}

run "stack" {
  assert {
    condition     = output.on-upload_source_arn == "arn:aws:s3:::the-photos"
    error_message = "the module's output does not reach the root"
  }
  assert {
    condition     = output.exporter_role_arn == "arn:aws:iam::111111111111:role/rdk/demo/dev/x"
    error_message = "the exporter's role does not reach the root"
  }
}
`

func TestWholeStackWithUserModules(t *testing.T) {
	tf, err := exec.LookPath("tofu")
	if err != nil {
		tf, err = exec.LookPath("terraform")
	}
	if err != nil {
		t.Fatal("neither tofu nor terraform is installed; rdk's suite validates generated Terraform and must not pass without it")
	}
	golden := filepath.Join("testdata", "golden", "terraform-modules")
	work := t.TempDir()
	copyDir(t, filepath.Join(golden, "rdk"), filepath.Join(work, "rdk"))
	mod, err := os.ReadFile(filepath.Join(golden, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "go.mod"), mod, 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply.Run(store, "golden"); err != nil {
		t.Fatal(err)
	}
	copyDir(t, filepath.Join(golden, "filled"), work)
	dir := filepath.Join(work, apply.ManagedDir, "terraform")
	// A test runs in the default workspace, which the stack refuses.
	main, err := os.ReadFile(filepath.Join(dir, "main.tf.json"))
	if err != nil {
		t.Fatal(err)
	}
	unguarded := regexp.MustCompile(`"condition": "\$\{terraform\.workspace[^\n]*",\n`).ReplaceAll(main, []byte(`"condition": "$${terraform.workspace == \"default\"}",`+"\n"))
	if err := os.WriteFile(filepath.Join(dir, "main.tf.json"), unguarded, 0o644); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		filepath.Join(dir, "stack.tftest.hcl"):                  wholeStackTest,
		filepath.Join(work, ".rdk", "build", "thumbnailer.zip"): "not really a zip",
	} {
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-backend=false", "-input=false", "-no-color"}, {"test", "-no-color", "-var-file=environments/dev.tfvars.json"}} {
		cmd := exec.Command(tf, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "AWS_EC2_METADATA_DISABLED=true", "AWS_ACCESS_KEY_ID=", "AWS_SECRET_ACCESS_KEY=", "AWS_PROFILE=", "TF_IN_AUTOMATION=1", "CHECKPOINT_DISABLE=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
}
