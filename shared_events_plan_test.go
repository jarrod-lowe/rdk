package main

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind/encryptionkey"
	"github.com/jarrod-lowe/rdk/internal/kind/eventbus"
)

// withSharing is a module as a project with a shared bus has it (DD-91).
func withSharing(t *testing.T, module, sharing fs.FS) fs.FS {
	t.Helper()
	dir := t.TempDir()
	for _, files := range []fs.FS{module, sharing} {
		if err := os.CopyFS(dir, files); err != nil {
			t.Fatal(err)
		}
	}
	return os.DirFS(dir)
}

const sharedBusARN = "arn:aws-cn:events:cn-north-1:123456789012:event-busv2/demo-dev-events/a1"

func sharedBusTest(variables, asserts string) string {
	return `
mock_provider "aws" {
  mock_resource "aws_eventbridgev2_event_bus" {
    defaults = { arn = "` + sharedBusARN + `" }
  }
}

run "bus" {
  variables {
    name           = "demo-dev-events"
    description    = "d"
    classification = "internal"
    ` + variables + `
  }
` + asserts + `
}
`
}

func TestTheModuleOfASharedBus(t *testing.T) {
	t.Parallel()
	testModule(t, withSharing(t, eventbus.New().ModuleFS(), eventbus.New().SharingFS()), map[string]string{
		"shared.tftest.hcl": sharedBusTest(`
    deletion_protection = false
    subscribe_policy    = { Version = "2012-10-17", Statement = [{ Sid = "A", Resource = "{bus}", Condition = { ArnNotLike = { "aws:PrincipalArn" = "arn:{partition}:iam::{account}:role/x" } } }] }`, `
  assert {
    condition     = aws_eventbridgev2_event_bus.this.tags == tomap({ "rdk:deletable" = "true", "rdk:shared" = "true", "rdk:classification" = "internal" })
    error_message = "the tags are ${jsonencode(aws_eventbridgev2_event_bus.this.tags)}"
  }
  assert {
    condition     = aws_cloudcontrolapi_resource.subscribe_policy[0].type_name == "AWS::EventsV2::ResourcePolicy" && jsondecode(aws_cloudcontrolapi_resource.subscribe_policy[0].desired_state) == { EventBusArn = "`+sharedBusARN+`", PolicyDocument = { Version = "2012-10-17", Statement = [{ Sid = "A", Resource = "`+sharedBusARN+`", Condition = { ArnNotLike = { "aws:PrincipalArn" = "arn:aws-cn:iam::123456789012:role/x" } } }] } }
    error_message = "the policy is ${aws_cloudcontrolapi_resource.subscribe_policy[0].desired_state}"
  }
  assert {
    condition     = output.shared_arn == "`+sharedBusARN+`"
    error_message = "the address is not the bus's ARN"
  }`),
		// Another bus of the same project, which shares nothing.
		"private.tftest.hcl": sharedBusTest("", `
  assert {
    condition     = aws_eventbridgev2_event_bus.this.tags == tomap({ "rdk:classification" = "internal" }) && length(aws_cloudcontrolapi_resource.subscribe_policy) == 0
    error_message = "a bus that is not shared has a policy or a tag for that"
  }`),
	})
}

func TestTheModuleOfASharedBussKey(t *testing.T) {
	t.Parallel()
	tests := map[string]string{}
	for shared, tags := range map[string]string{"true": `{ "rdk:deletable" = "true", "rdk:shared" = "true" }`, "null": `{ "rdk:deletable" = "true" }`} {
		tests[shared+".tftest.hcl"] = `
mock_provider "aws" {}

run "key" {
  command = plan
  variables {
    name                = "demo-dev-events-key"
    description         = "d"
    deletion_protection = false
    shared              = ` + shared + `
  }
  assert {
    condition     = aws_kms_key.this.tags == tomap(` + tags + `)
    error_message = "the tags are ${jsonencode(aws_kms_key.this.tags)}"
  }
}
`
	}
	testModule(t, withSharing(t, encryptionkey.New().ModuleFS(), encryptionkey.New().SharingFS()), tests)
}

// fakePolicies is the Cloud Control API for the policies of event buses. As AWS does, it has one for each bus, makes none
// where there is one, and gives a list of one back as what is in it. The buses are fakeBuses's.
type fakePolicies struct {
	buses *fakeBuses

	mu       sync.Mutex
	policies map[string]any // by the ARN of the bus
	calls    []string
	other    []string
}

func (f *fakePolicies) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.Contains(r.URL.Path, "/service/AWSEventsV2/") {
		f.buses.ServeHTTP(w, r)
		return
	}
	_, action, ok := strings.Cut(r.Header.Get("X-Amz-Target"), "CloudApiService.")
	if !ok {
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "Action=DescribeType") {
			w.Header().Set("Content-Type", "text/xml")
			_, _ = fmt.Fprintf(w, `<DescribeTypeResponse xmlns="http://cloudformation.amazonaws.com/doc/2010-05-15/"><DescribeTypeResult><Type>RESOURCE</Type><TypeName>AWS::EventsV2::ResourcePolicy</TypeName><Schema>%s</Schema></DescribeTypeResult></DescribeTypeResponse>`,
				strings.ReplaceAll(policyType, `"`, "&quot;"))
			return
		}
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		f.buses.ServeHTTP(w, r)
		return
	}
	var in jsonMap
	_ = json.NewDecoder(r.Body).Decode(&in)
	out, code := f.call(action, in)
	w.Header().Set("Content-Type", "application/x-amz-json-1.0")
	if code != "" {
		w.WriteHeader(http.StatusBadRequest)
		out = jsonMap{"__type": code, "message": code}
	}
	_ = json.NewEncoder(w).Encode(out)
}

// policyType is what of AWS's schema decides whether a change is made in place.
const policyType = `{"typeName": "AWS::EventsV2::ResourcePolicy", "description": "x", "primaryIdentifier": ["/properties/EventBusArn"],
"readOnlyProperties": ["/properties/RevisionId"], "createOnlyProperties": ["/properties/EventBusArn"],
"properties": {"EventBusArn": {"type": "string"}, "RevisionId": {"type": "string"}, "PolicyDocument": {"type": ["object", "string"]}}, "additionalProperties": false}`

func (f *fakePolicies) call(action string, in jsonMap) (jsonMap, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	bus := text(in["Identifier"])
	done := func() (jsonMap, string) {
		return jsonMap{"ProgressEvent": jsonMap{"Identifier": bus, "RequestToken": bus, "OperationStatus": "SUCCESS"}}, ""
	}
	if action == "GetResourceRequestStatus" {
		bus = text(in["RequestToken"])
		return done()
	}
	policy, there := f.policies[bus]
	if !there && action != "CreateResource" {
		return nil, "ResourceNotFoundException"
	}
	switch action {
	case "CreateResource":
		var state jsonMap
		if err := json.Unmarshal([]byte(text(in["DesiredState"])), &state); err != nil {
			return nil, "InvalidRequestException"
		}
		bus = text(state["EventBusArn"])
		if f.policies[bus] != nil {
			return nil, "AlreadyExistsException"
		}
		f.policies[bus] = state["PolicyDocument"]
		f.calls = append(f.calls, "made")
	case "UpdateResource":
		var patches []jsonMap
		_ = json.Unmarshal([]byte(text(in["PatchDocument"])), &patches)
		for _, p := range patches {
			if path := text(p["path"]); path != "/PolicyDocument" && !strings.HasPrefix(path, "/PolicyDocument/") {
				return nil, "NotUpdatableException"
			}
		}
		f.calls = append(f.calls, "changed")
	case "DeleteResource":
		delete(f.policies, bus)
		f.calls = append(f.calls, "deleted")
	case "GetResource":
		b, _ := json.Marshal(jsonMap{"EventBusArn": bus, "RevisionId": "1", "PolicyDocument": asAWS(policy)})
		return jsonMap{"TypeName": in["TypeName"], "ResourceDescription": jsonMap{"Identifier": bus, "Properties": string(b)}}, ""
	default:
		f.other = append(f.other, action)
		return nil, "UnsupportedActionException"
	}
	return done()
}

// asAWS is a policy as AWS gives it back.
func asAWS(v any) any {
	switch v := v.(type) {
	case []any:
		if len(v) == 1 {
			return asAWS(v[0])
		}
		out := make([]any, len(v))
		for i := range v {
			out[i] = asAWS(v[i])
		}
		return out
	case jsonMap:
		out := jsonMap{}
		for key := range v {
			out[key] = asAWS(v[key])
		}
		return out
	}
	return v
}

// What only the real provider can show: that a bus begins and stops to be shared with no other bus in its place, that a change of who may
// listen is made in place, and that nothing is left to change after an apply.
func TestASharedBusThroughItsChanges(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	buses := &fakeBuses{buses: map[string]jsonMap{}, tags: map[string]jsonMap{}, used: map[string]bool{}}
	fake := &fakePolicies{buses: buses, policies: map[string]any{}}
	server := httptest.NewServer(fake)
	defer server.Close()
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "bus"), withSharing(t, eventbus.New().ModuleFS(), eventbus.New().SharingFS())); err != nil {
		t.Fatal(err)
	}
	module := func(more string) string {
		return `"module":{"events":{"source": "./bus", "name": "demo-dev-events", "description": "Events"` + more + `}},`
	}
	policy := func(events string) string {
		return `, "subscribe_policy": {"Version": "2012-10-17", "Statement": [{"Sid": "NotShared", "Effect": "Deny", "Principal": "*", "Action": ["events:CreateSubscriber", "events:UpdateSubscriber"], "Resource": "{bus}", "Condition": {"ForAnyValue:StringNotEquals": {"events:Metadata/event": ` + events + `}}}]}`
	}
	for i, s := range []struct {
		name, module  string
		buses, policy []string
		summary       string
		shared        bool
	}{
		{"private", module(""), []string{"CreateEventBus"}, nil, "1 added, 0 changed, 0 destroyed", false},
		{"shared", module(policy(`["placed"]`)), []string{"TagResource"}, []string{"made"}, "1 added, 1 changed, 0 destroyed", true},
		{"one more event", module(policy(`["placed", "paid"]`)), nil, []string{"changed"}, "0 added, 1 changed, 0 destroyed", true},
		{"private again", module(""), []string{"UntagResource"}, []string{"deleted"}, "0 added, 1 changed, 1 destroyed", false},
		{"shared again", module(policy(`["placed"]`)), []string{"TagResource"}, []string{"made"}, "1 added, 1 changed, 0 destroyed", true},
		{"gone", "", []string{"DeleteEventBus"}, []string{"deleted"}, "0 added, 0 changed, 2 destroyed", false},
	} {
		writeFiles(t, dir, map[string]string{"main.tf.json": `{"terraform":{"required_providers":{"aws":{"source":"hashicorp/aws","version":"6.75.0"}}},` + s.module + `
"provider":{"aws":{"region":"ap-southeast-2","access_key":"none","secret_key":"none","skip_credentials_validation":true,"skip_metadata_api_check":true,"max_retries":1,
"default_tags":{"tags":{"rdk:project":"demo"}}}}}`})
		if i == 0 {
			initTerraform(t, tf, dir)
		}
		out, err := terraformAt(server.URL, tf, dir, "apply", "-input=false", "-no-color", "-auto-approve")
		fake.mu.Lock()
		buses.mu.Lock()
		calls, changed, other := buses.calls, fake.calls, slices.Concat(buses.other, fake.other)
		buses.calls, fake.calls = nil, nil
		for _, tags := range buses.tags {
			if len(buses.buses) > 0 && (tags["rdk:shared"] == "true") != s.shared {
				t.Errorf("%s: the tags are %v", s.name, tags)
			}
		}
		buses.mu.Unlock()
		fake.mu.Unlock()
		if err != nil || len(other) > 0 {
			t.Fatalf("%s: %v\n%s\nnot known here: %v", s.name, err, out, other)
		}
		if !slices.Equal(calls, s.buses) || !slices.Equal(changed, s.policy) || !strings.Contains(out, s.summary) {
			t.Errorf("%s: want %s, and the bus got %v and the policy %v\n%s", s.name, s.summary, calls, changed, out)
		}
		if out, err := terraformAt(server.URL, tf, dir, "plan", "-input=false", "-no-color", "-detailed-exitcode"); err != nil {
			t.Errorf("%s: there is still something to change: %v\n%s", s.name, err, out)
		}
	}
}
