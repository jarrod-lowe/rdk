package main

import (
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

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/kind/eventbus"
)

// eventBusTest is a test of the event-bus module. The provider is mocked.
func eventBusTest(variables, asserts string) string {
	return `
mock_provider "aws" {}

run "bus" {
  command = plan
  variables {
    name = "demo-dev-events"
    ` + variables + `
  }
` + asserts + `
}
`
}

// EventBridge takes no control characters or line breaks in a description, and 512 characters.
var eventBusModuleTests = map[string]string{
	"default.tftest.hcl": eventBusTest(`description = "What happens, in the shop!"`, `
  assert {
    condition     = aws_eventbridgev2_event_bus.this.name == "demo-dev-events" && aws_eventbridgev2_event_bus.this.description == "What happens, in the shop!"
    error_message = "the bus does not have its name and its description"
  }
  assert {
    condition     = aws_eventbridgev2_event_bus.this.storage_configuration.retention_period_in_days == 14
    error_message = "the bus does not keep events for 14 days"
  }
  assert {
    condition     = aws_eventbridgev2_event_bus.this.encryption_configuration == null && output.encryption_key_arn == null
    error_message = "a bus with no key has one"
  }
  assert {
    condition     = length(aws_eventbridgev2_event_bus.this.tags) == 0
    error_message = "the bus may be deleted"
  }`),
	"key.tftest.hcl": eventBusTest(`description = "d"`+aKey, `
  assert {
    condition     = aws_eventbridgev2_event_bus.this.encryption_configuration.kms_key_identifier == var.encryption_key.arn && output.encryption_key_arn == var.encryption_key.arn
    error_message = "the bus does not have the key"
  }`),
	"given.tftest.hcl": eventBusTest(`
    description         = " two\n\tlines\u2028and a third "
    retention           = { days = 365 }
    deletion_protection = false`, `
  assert {
    condition     = aws_eventbridgev2_event_bus.this.description == "two lines and a third"
    error_message = "the description is not cleaned: ${aws_eventbridgev2_event_bus.this.description}"
  }
  assert {
    condition     = aws_eventbridgev2_event_bus.this.storage_configuration.retention_period_in_days == 365
    error_message = "the retention is not what the policy says"
  }
  assert {
    condition     = aws_eventbridgev2_event_bus.this.tags == tomap({ "rdk:deletable" = "true" })
    error_message = "the bus still cannot be deleted"
  }`),
	"long.tftest.hcl": eventBusTest(`description = join("", [for i in range(600) : "é"])`, `
  assert {
    condition     = aws_eventbridgev2_event_bus.this.description == join("", [for i in range(512) : "é"])
    error_message = "the description is not cut at 512 characters"
  }`),
	"nothing.tftest.hcl": eventBusTest(`description = "\n\t"`, `
  assert {
    condition     = aws_eventbridgev2_event_bus.this.description == "demo-dev-events"
    error_message = "with nothing left of a description, it is not the name of the bus"
  }`),
}

func TestEventBusModule(t *testing.T) {
	t.Parallel()
	testModule(t, eventbus.New().ModuleFS(), eventBusModuleTests)
}

// fakeBuses keeps event buses in memory. The provider talks CBOR to it.
type fakeBuses struct {
	mu    sync.Mutex
	buses map[string]jsonMap // by ARN
	tags  map[string]jsonMap
	used  map[string]bool // each action, which the deploy roles need as well
	calls []string        // each change
	other []string        // requests it does not know
}

func (f *fakeBuses) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	_, action, ok := strings.Cut(r.URL.Path, "/service/AWSEventsV2/operation/")
	if !ok { // IAM and STS, for the number of the account
		if strings.Contains(string(body), "Action=GetUser") { // which a role is refused
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if !strings.Contains(string(body), "Action=GetCallerIdentity") {
			f.other = append(f.other, r.Method+" "+r.URL.Path+" "+string(body))
		}
		w.Header().Set("Content-Type", "text/xml")
		_, _ = w.Write([]byte(`<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult>
<Arn>arn:aws:iam::123456789012:user/x</Arn><UserId>x</UserId><Account>123456789012</Account>
</GetCallerIdentityResult></GetCallerIdentityResponse>`))
		return
	}
	in, _ := fromCBOR(body).(jsonMap)
	f.used["events:"+action] = true
	if !strings.HasPrefix(action, "Describe") && !strings.HasPrefix(action, "List") {
		f.calls = append(f.calls, action)
	}
	out, there := f.call(action, in)
	w.Header().Set("Smithy-Protocol", "rpc-v2-cbor")
	w.Header().Set("Content-Type", "application/cbor")
	if !there {
		w.WriteHeader(http.StatusBadRequest)
		out = jsonMap{"__type": "com.amazonaws.awseventsv2#ResourceNotFoundException", "message": "x"}
	}
	_, _ = w.Write(toCBOR(nil, out))
}

func (f *fakeBuses) call(action string, in jsonMap) (jsonMap, bool) {
	arn, _ := in["EventBusArn"].(string)
	if of, ok := in["ResourceArn"].(string); ok {
		arn = of
	}
	bus, there := f.buses[arn]
	if action == "CreateEventBus" {
		name := in["Name"].(string)
		arn = "arn:aws:events:ap-southeast-2:123456789012:event-busv2/" + name + "/" + fmt.Sprint(len(f.calls))
		bus = jsonMap{"EventBusArn": arn, "Name": name, "State": "ACTIVE", "Description": in["Description"], "StorageConfiguration": in["StorageConfiguration"]}
		f.buses[arn], f.tags[arn] = bus, jsonMap{}
		maps.Copy(f.tags[arn], in["Tags"].(jsonMap))
		return bus, true
	}
	if !there {
		return nil, false
	}
	switch action {
	case "DescribeEventBus":
		return bus, true
	case "ListTagsForResource":
		return jsonMap{"Tags": f.tags[arn]}, true
	case "UpdateEventBus":
		for _, k := range []string{"Description", "StorageConfiguration"} {
			if v, given := in[k]; given {
				bus[k] = v
			}
		}
		return bus, true
	case "TagResource":
		maps.Copy(f.tags[arn], in["Tags"].(jsonMap))
	case "UntagResource":
		for _, k := range in["TagKeys"].([]any) {
			delete(f.tags[arn], k.(string))
		}
	case "DeleteEventBus":
		delete(f.buses, arn)
	default:
		f.other = append(f.other, action)
	}
	return jsonMap{}, true
}

// What only the real provider can show: that no change of a setting replaces the bus, that nothing
// is left to change after an apply, and which actions the deploy roles need.
func TestAnEventBusThroughItsChanges(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	fake := &fakeBuses{buses: map[string]jsonMap{}, tags: map[string]jsonMap{}, used: map[string]bool{}}
	server := httptest.NewServer(fake)
	defer server.Close()
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "bus"), eventbus.New().ModuleFS()); err != nil {
		t.Fatal(err)
	}
	const bus = `"module":{"events":{"source": "./bus", "name": "demo-dev-events", `
	for i, s := range []struct {
		name, module string
		calls        []string
		summary      string
	}{
		{"new", bus + `"description": "Events"}},`, []string{"CreateEventBus"}, "1 added, 0 changed, 0 destroyed"},
		{"other settings", bus + `"description": "More", "retention": {"days": 30}}},`, []string{"UpdateEventBus"}, "0 added, 1 changed, 0 destroyed"},
		{"protection off", bus + `"description": "More", "retention": {"days": 30}, "deletion_protection": false}},`, []string{"TagResource"}, "0 added, 1 changed, 0 destroyed"},
		{"protection on", bus + `"description": "More", "retention": {"days": 30}}},`, []string{"UntagResource"}, "0 added, 1 changed, 0 destroyed"},
		{"gone", "", []string{"DeleteEventBus"}, "0 added, 0 changed, 1 destroyed"},
	} {
		writeFiles(t, dir, map[string]string{"main.tf.json": `{"terraform":{"required_providers":{"aws":{"source":"hashicorp/aws","version":"6.75.0"}}},` + s.module + `
"provider":{"aws":{"region":"ap-southeast-2","access_key":"none","secret_key":"none","skip_credentials_validation":true,"skip_metadata_api_check":true,"max_retries":1,
"default_tags":{"tags":{"rdk:project":"demo"}}}}}`})
		if i == 0 {
			initTerraform(t, tf, dir)
		}
		out, err := terraformAt(server.URL, tf, dir, "apply", "-input=false", "-no-color", "-auto-approve")
		fake.mu.Lock()
		calls, other := fake.calls, fake.other
		fake.calls = nil
		fake.mu.Unlock()
		if err != nil || len(other) > 0 {
			t.Fatalf("%s: %v\n%s\n%v\nnot known here: %v", s.name, err, out, calls, other)
		}
		if diff := cmp.Diff(s.calls, calls); diff != "" || !strings.Contains(out, s.summary) {
			t.Errorf("%s: want %s\n%s\n%s", s.name, s.summary, out, diff)
		}
		if out, err := terraformAt(server.URL, tf, dir, "plan", "-input=false", "-no-color", "-detailed-exitcode"); err != nil {
			t.Errorf("%s: there is still something to change: %v\n%s", s.name, err, out)
		}
	}
	want := []string{"events:CreateEventBus", "events:DeleteEventBus", "events:DescribeEventBus", "events:ListTagsForResource", "events:TagResource", "events:UntagResource", "events:UpdateEventBus"}
	if diff := cmp.Diff(want, slices.Sorted(maps.Keys(fake.used))); diff != "" {
		t.Errorf("the actions that it takes, which internal/bootstrap allows: %s", diff)
	}
}
