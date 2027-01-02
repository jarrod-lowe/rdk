package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind/encryptionkey"
)

// keyTest is a test of the encryption-key module. The provider is mocked.
func keyTest(variables, asserts string) string {
	return `
mock_provider "aws" {
  mock_data "aws_partition" {
    defaults = { partition = "aws-cn", dns_suffix = "amazonaws.com.cn" }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  mock_data "aws_region" {
    defaults = { region = "cn-north-1" }
  }
}

run "key" {
  variables {
    name        = "demo-dev-mail-key"
    description = "For mail"
    log_groups  = "/demo/dev/*"
    ` + variables + `
  }
` + asserts + `
}
`
}

// The policy has nothing for a service that no store of the key needs, but for the project's logs, which are in every key's.
var keyModuleTests = map[string]string{
	"default.tftest.hcl": keyTest("", `
  assert {
    condition     = aws_kms_key.this.description == "For mail" && aws_kms_key.this.deletion_window_in_days == 30 && length(aws_kms_key.this.tags) == 0
    error_message = "the key does not have its description, 30 days, and protection"
  }
  assert {
    condition     = aws_kms_key.this.enable_key_rotation && aws_kms_key.this.rotation_period_in_days == 365
    error_message = "the key is not rotated every year"
  }
  assert {
    condition     = aws_kms_alias.this.name == "alias/demo-dev-mail-key" && aws_kms_alias.this.target_key_id == aws_kms_key.this.key_id
    error_message = "the alias is another, or for another key"
  }
  assert {
    condition = jsondecode(aws_kms_key_policy.this.policy).Statement == [
      { Sid = "AccountDecides", Effect = "Allow", Principal = { AWS = "arn:aws-cn:iam::123456789012:root" }, Action = "kms:*", Resource = "*" },
      {
        Sid       = "KeepLogs", Effect = "Allow", Principal = { Service = "logs.cn-north-1.amazonaws.com.cn" }, Resource = "*"
        Action    = ["kms:Decrypt", "kms:Describe*", "kms:Encrypt", "kms:GenerateDataKey*", "kms:ReEncrypt*"]
        Condition = { ArnLike = { "kms:EncryptionContext:aws:logs:arn" = "arn:aws-cn:logs:cn-north-1:123456789012:log-group:/demo/dev/*" } }
      },
    ]
    error_message = "the policy is ${aws_kms_key_policy.this.policy}"
  }`),
	"given.tftest.hcl": keyTest(`
    rotation            = { rotate_every_days = 90 }
    deletion_protection = false
    classification      = "health+protected"`, `
  assert {
    condition     = aws_kms_key.this.rotation_period_in_days == 90
    error_message = "the key is not rotated as the policy says"
  }
  assert {
    condition     = aws_kms_key.this.tags == tomap({ "rdk:deletable" = "true", "rdk:classification" = "health+protected" })
    error_message = "the tags are ${jsonencode(aws_kms_key.this.tags)}"
  }`),
	"never.tftest.hcl": keyTest(`rotation = { rotate_every_days = "never" }`, `
  assert {
    condition     = !aws_kms_key.this.enable_key_rotation
    error_message = "the key is rotated"
  }`),
	"users.tftest.hcl": keyTest(`
    cdn_arns        = ["arn:aws-cn:cloudfront::123456789012:distribution/B", "arn:aws-cn:cloudfront::123456789012:distribution/A"]
    event_bus_names = ["demo-dev-events"]
    senders = [
      { rules = ["arn:aws-cn:events:cn-north-1:123456789012:rule/b"], roles = [] },
      { rules = ["arn:aws-cn:events:cn-north-1:123456789012:rule/a", "arn:aws-cn:events:cn-north-1:123456789012:rule/b"], roles = ["arn:aws-cn:iam::123456789012:role/mailer"] },
    ]`, `
  assert {
    condition     = [for s in jsondecode(aws_kms_key_policy.this.policy).Statement : s.Sid] == ["AccountDecides", "ServeFiles", "KeepEvents", "KeepLogs", "SendFromRules", "SendFromRoles"]
    error_message = "the policy has other statements"
  }
  assert {
    condition = jsondecode(aws_kms_key_policy.this.policy).Statement[1] == {
      Sid = "ServeFiles", Effect = "Allow", Principal = { Service = "cloudfront.amazonaws.com" }, Action = "kms:Decrypt", Resource = "*"
      Condition = { StringEquals = { "aws:SourceArn" = ["arn:aws-cn:cloudfront::123456789012:distribution/A", "arn:aws-cn:cloudfront::123456789012:distribution/B"] } }
    }
    error_message = "the CDNs cannot decrypt, or can do more"
  }
  assert {
    condition = jsondecode(aws_kms_key_policy.this.policy).Statement[2] == {
      Sid       = "KeepEvents", Effect = "Allow", Principal = { Service = "events.amazonaws.com" }, Resource = "*"
      Action    = ["kms:Decrypt", "kms:Encrypt", "kms:GenerateDataKeyWithoutPlaintext", "kms:ReEncryptFrom", "kms:ReEncryptTo"]
      Condition = {
        StringEquals = { "aws:SourceAccount" = "123456789012" }
        ArnLike      = { "aws:SourceArn" = ["arn:aws-cn:events:cn-north-1:123456789012:event-busv2/demo-dev-events/*"] }
        StringLike   = { "kms:EncryptionContext:aws:events:event-busv2:arn" = ["arn:aws-cn:events:cn-north-1:123456789012:event-busv2/demo-dev-events/*"] }
      }
    }
    error_message = "EventBridge cannot keep the events of the bus, or can do more"
  }
  assert {
    condition = jsondecode(aws_kms_key_policy.this.policy).Statement[4] == {
      Sid = "SendFromRules", Effect = "Allow", Principal = { Service = "events.amazonaws.com" }, Action = ["kms:Decrypt", "kms:GenerateDataKey"], Resource = "*"
      Condition = { ArnEquals = { "aws:SourceArn" = ["arn:aws-cn:events:cn-north-1:123456789012:rule/a", "arn:aws-cn:events:cn-north-1:123456789012:rule/b"] } }
    }
    error_message = "the rules cannot send to the queue, or others can"
  }
  assert {
    condition = jsondecode(aws_kms_key_policy.this.policy).Statement[5] == {
      Sid = "SendFromRoles", Effect = "Allow", Principal = { AWS = ["arn:aws-cn:iam::123456789012:role/mailer"] }, Action = ["kms:Decrypt", "kms:GenerateDataKey"], Resource = "*"
      Condition = { StringEquals = { "kms:ViaService" = "sqs.cn-north-1.amazonaws.com" } }
    }
    error_message = "the role cannot send to the queue, or can do more with the key"
  }`),
}

func TestEncryptionKeyModule(t *testing.T) {
	t.Parallel()
	testModule(t, encryptionkey.New().ModuleFS(), keyModuleTests)
}

// fakeKeys keeps one key in memory, as KMS does.
type fakeKeys struct {
	mu      sync.Mutex
	key     jsonMap // nil if there is none
	tags    jsonMap
	policy  string
	rotates int // days, or 0
	alias   string
	waits   float64         // the days until it is gone, once it is to be deleted
	calls   map[string]bool // the name of each
}

const fakeKey = "arn:aws:kms:ap-southeast-2:123456789012:key/12345678-1234-1234-1234-123456789012"

// turn turns the key on or off, as an administrator does.
func (f *fakeKeys) turn(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.key["Enabled"], f.key["KeyState"] = on, map[bool]string{true: "Enabled", false: "Disabled"}[on]
}

func (f *fakeKeys) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	target := r.Header.Get("X-Amz-Target")
	if target == "" { // STS
		w.Header().Set("Content-Type", "text/xml")
		_, _ = w.Write([]byte(`<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult>
<Arn>arn:aws:iam::123456789012:user/x</Arn><UserId>x</UserId><Account>123456789012</Account>
</GetCallerIdentityResult></GetCallerIdentityResponse>`))
		return
	}
	var in jsonMap
	body, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(body, &in)
	_, action, _ := strings.Cut(target, ".")
	f.calls[action] = true
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	out := f.call(action, in)
	if out == nil {
		w.WriteHeader(http.StatusBadRequest)
		out = jsonMap{"__type": "NotFoundException", "message": action + " is not known here"}
	}
	_ = json.NewEncoder(w).Encode(out)
}

// now is whether the key is on, and the days that it waits to be deleted.
func (f *fakeKeys) now() (on any, waits float64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.key["Enabled"], f.waits
}

func (f *fakeKeys) setTags(in jsonMap) {
	list, _ := in["Tags"].([]any)
	for _, t := range list {
		f.tags[t.(jsonMap)["TagKey"].(string)] = t.(jsonMap)["TagValue"]
	}
}

func (f *fakeKeys) call(action string, in jsonMap) jsonMap {
	if f.key == nil && action != "CreateKey" && action != "ListAliases" {
		return nil
	}
	switch action {
	case "CreateKey":
		f.key = jsonMap{"Arn": fakeKey, "KeyId": strings.SplitN(fakeKey, "/", 2)[1], "Description": in["Description"], "Enabled": true, "KeyState": "Enabled",
			"KeyUsage": "ENCRYPT_DECRYPT", "KeySpec": "SYMMETRIC_DEFAULT", "CustomerMasterKeySpec": "SYMMETRIC_DEFAULT", "KeyManager": "CUSTOMER", "Origin": "AWS_KMS", "MultiRegion": false}
		f.tags, f.policy = jsonMap{}, `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::123456789012:root"},"Action":"kms:*","Resource":"*"}]}`
		f.setTags(in)
		return jsonMap{"KeyMetadata": f.key}
	case "DescribeKey":
		return jsonMap{"KeyMetadata": f.key}
	case "GetKeyPolicy":
		return jsonMap{"Policy": f.policy, "PolicyName": "default"}
	case "PutKeyPolicy":
		f.policy = in["Policy"].(string)
	case "GetKeyRotationStatus":
		if f.rotates == 0 {
			return jsonMap{"KeyRotationEnabled": false}
		}
		return jsonMap{"KeyRotationEnabled": true, "RotationPeriodInDays": f.rotates}
	case "EnableKeyRotation":
		days, _ := in["RotationPeriodInDays"].(float64)
		f.rotates = int(days)
	case "DisableKeyRotation":
		f.rotates = 0
	case "ListResourceTags":
		tags := []any{}
		for _, k := range slices.Sorted(maps.Keys(f.tags)) {
			tags = append(tags, jsonMap{"TagKey": k, "TagValue": f.tags[k]})
		}
		return jsonMap{"Tags": tags, "Truncated": false}
	case "TagResource":
		f.setTags(in)
	case "UpdateKeyDescription":
		f.key["Description"] = in["Description"]
	case "CreateAlias":
		f.alias = in["AliasName"].(string)
	case "DeleteAlias":
		f.alias = ""
	case "ListAliases":
		if f.alias == "" {
			return jsonMap{"Aliases": []any{}, "Truncated": false}
		}
		return jsonMap{"Aliases": []any{jsonMap{"AliasName": f.alias, "AliasArn": "arn:aws:kms:ap-southeast-2:123456789012:" + f.alias, "TargetKeyId": f.key["KeyId"]}}, "Truncated": false}
	case "ScheduleKeyDeletion":
		f.waits, _ = in["PendingWindowInDays"].(float64)
		f.key["KeyState"], f.key["Enabled"] = "PendingDeletion", false
		return jsonMap{"KeyId": fakeKey, "DeletionDate": 1790000000, "KeyState": "PendingDeletion", "PendingWindowInDays": f.waits}
	default:
		return nil
	}
	return jsonMap{}
}

// An administrator turns a key off, which is no change for Terraform: not in a plan, and not in a deployment with other
// changes. The provider makes only calls that the deploy roles may make, and none that turns a key on or off.
func TestAKeyThatIsTurnedOffStaysOff(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	fake := &fakeKeys{calls: map[string]bool{}}
	server := httptest.NewServer(fake)
	defer server.Close()
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "key"), encryptionkey.New().ModuleFS()); err != nil {
		t.Fatal(err)
	}
	write := func(description, more string) {
		writeFiles(t, dir, map[string]string{"main.tf.json": fmt.Sprintf(`{"terraform":{"required_providers":{"aws":{"source":"hashicorp/aws","version":"6.75.0"}}},
"provider":{"aws":{"region":"ap-southeast-2","access_key":"none","secret_key":"none","skip_credentials_validation":true,"skip_metadata_api_check":true,"max_retries":1}},
"module":{"ours":{"source":"./key","name":"demo-dev-ours","log_groups":"/demo/dev/*","description":%q%s}}}`, description, more)})
	}
	run := func(args ...string) (string, error) {
		return terraformAt(server.URL, tf, dir, append(args, "-input=false", "-no-color")...)
	}
	write("For mail", "")
	initTerraform(t, tf, dir)
	if out, err := run("apply", "-auto-approve"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := run("plan", "-detailed-exitcode"); err != nil {
		t.Errorf("there is a change after the first deployment: %v\n%s", err, out)
	}
	fake.turn(false)
	if out, err := run("plan", "-detailed-exitcode"); err != nil {
		t.Errorf("a key that is off is a change: %v\n%s", err, out)
	}
	write("For all mail", `,"deletion_protection":false`)
	out, err := run("apply", "-auto-approve")
	if on, _ := fake.now(); err != nil || !strings.Contains(out, "0 added, 1 changed, 0 destroyed") || on != false {
		t.Errorf("want one change in place, and the key still off: %v\n%s", err, out)
	}
	out, err = run("destroy", "-auto-approve")
	if _, waits := fake.now(); err != nil || waits != 30 {
		t.Errorf("want it to wait for 30 days, and it waits for %v: %v\n%s", waits, err, out)
	}
	server.Close() // it has no more calls after this
	// What the roles have, in internal/bootstrap/static/roles.yaml.
	may := []string{"CreateAlias", "CreateKey", "DeleteAlias", "DescribeKey", "DisableKeyRotation", "EnableKeyRotation", "GetKeyPolicy", "GetKeyRotationStatus", "ListAliases", "ListResourceTags", "PutKeyPolicy",
		"ScheduleKeyDeletion", "TagResource", "UntagResource", "UpdateAlias", "UpdateKeyDescription"}
	for call := range fake.calls {
		if !slices.Contains(may, call) {
			t.Errorf("the provider calls %s, which the deploy roles may not", call)
		}
	}
}
