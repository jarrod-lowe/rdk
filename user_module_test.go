package main

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// invokePermissionTests are run against the module that makes a permission. A
// permission whose source is missing, or names no account, would let the service
// call the function for anyone's resource in any account, so each such source
// must stop the plan.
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
    condition = (aws_lambda_permission.this.statement_id == "rdk-on-upload-a061c32d" && aws_lambda_permission.this.action == "lambda:InvokeFunction" &&
      aws_lambda_permission.this.principal == "s3.amazonaws.com" && aws_lambda_permission.this.function_name == var.function_arn &&
      aws_lambda_permission.this.source_arn == var.source_arn && aws_lambda_permission.this.source_account == "123456789012")
    error_message = "the permission is not what was asked for"
  }
  assert {
    condition     = output.function_arn == var.function_arn
    error_message = "the ARN changed on the way through"
  }
}

run "without_an_account" {
  command = plan
  variables {
    service    = "events.amazonaws.com"
    source_arn = "arn:aws-cn:events:cn-north-1:123456789012:rule/demo-dev-*"
  }
  assert {
    condition     = aws_lambda_permission.this.source_arn == var.source_arn && aws_lambda_permission.this.source_account == null
    error_message = "the permission is not limited to the source alone"
  }
  assert {
    condition     = aws_lambda_permission.this.statement_id == "rdk-on-upload-fea1007a"
    error_message = "the statement id is not the one for this source"
  }
}

# A definition's name is part of a name of at most 64 characters. Lambda allows 100
# in a statement id, and the provider checks it.
run "the_longest_name" {
  command = plan
  variables {
    consumer       = "a${join("", [for i in range(63) : "9"])}"
    source_account = "123456789012"
  }
  assert {
    condition     = can(regex("^rdk-a9{63}-[0-9a-f]{8}$", aws_lambda_permission.this.statement_id))
    error_message = "the statement id is not the name and the hash"
  }
}

run "a_name_with_spaces" {
  command = plan
  variables {
    service    = "lambda.alarms.cloudwatch.amazonaws.com"
    source_arn = "arn:aws:cloudwatch:us-east-1:123456789012:alarm:Too many errors (5xx)"
  }
  assert {
    condition     = aws_lambda_permission.this.source_arn == var.source_arn
    error_message = "the ARN changed"
  }
}

run "a_space_before_the_account" {
  command = plan
  variables {
    source_arn = "arn:aws:events:us-east-1: 123456789012:rule/x"
  }
  expect_failures = [aws_lambda_permission.this]
}

run "null" {
  command = plan
  variables {
    source_arn = null
  }
  expect_failures = [aws_lambda_permission.this]
}

run "null_with_an_account" {
  command = plan
  variables {
    source_arn     = null
    source_account = "123456789012"
  }
  expect_failures = [aws_lambda_permission.this]
}

run "empty" {
  command = plan
  variables {
    source_arn = ""
  }
  expect_failures = [aws_lambda_permission.this]
}

run "only_an_ending" {
  command = plan
  variables {
    source_arn = "/*/*"
  }
  expect_failures = [aws_lambda_permission.this]
}

run "any" {
  command = plan
  variables {
    source_arn = "*"
  }
  expect_failures = [aws_lambda_permission.this]
}

run "not_an_arn" {
  command = plan
  variables {
    source_arn = "demo-dev-photos"
  }
  expect_failures = [aws_lambda_permission.this]
}

run "no_account" {
  command = plan
  variables {
    source_arn = "arn:aws:s3:::demo-dev-photos"
  }
  expect_failures = [aws_lambda_permission.this]
}

run "any_account" {
  command = plan
  variables {
    source_arn = "arn:aws:events:us-east-1:*:rule/x"
  }
  expect_failures = [aws_lambda_permission.this]
}

run "part_of_an_account" {
  command = plan
  variables {
    source_arn = "arn:aws:events:us-east-1:12345678901*:rule/x"
  }
  expect_failures = [aws_lambda_permission.this]
}

run "any_service" {
  command = plan
  variables {
    source_arn     = "arn:aws:*:::x"
    source_account = "123456789012"
  }
  expect_failures = [aws_lambda_permission.this]
}

run "nothing_after_the_account" {
  command = plan
  variables {
    source_arn = "arn:aws:events:us-east-1:123456789012:"
  }
  expect_failures = [aws_lambda_permission.this]
}

run "two_lines" {
  command = plan
  variables {
    source_arn = "arn:aws:events:us-east-1:123456789012:rule/x\narn:aws:s3:::y"
  }
  expect_failures = [aws_lambda_permission.this]
}

run "a_bad_account" {
  command = plan
  variables {
    source_account = "*"
  }
  expect_failures = [aws_lambda_permission.this]
}
`,
}

func TestInvokePermissionModule(t *testing.T) {
	t.Parallel()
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
  assert {
    condition     = output.exporter_log_group == "/demo/dev/exporter-runs"
    error_message = "the log group's name does not reach the module"
  }
}
`

func TestWholeStackWithUserModules(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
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
	// This module was written before rdk passed log_group_name: an attribute that
	// its type does not list must be ignored, or a new one would break every module.
	older := filepath.Join(work, "terraform", "on-upload", "variables.tf")
	vars, err := os.ReadFile(older)
	if err != nil {
		t.Fatal(err)
	}
	without := regexp.MustCompile(`(?m)^ +log_group_name += string\n`).ReplaceAll(vars, nil)
	if len(without) == len(vars) {
		t.Fatal("the skeleton's rdk variable has no log_group_name to remove")
	}
	if err := os.WriteFile(older, without, 0o644); err != nil {
		t.Fatal(err)
	}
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
	initTerraform(t, tf, dir, "-backend=false")
	runTerraform(t, tf, dir, "test", "-no-color", "-var-file=environments/dev.tfvars.json")
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
