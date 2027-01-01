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
	"time"

	"github.com/jarrod-lowe/rdk/internal/apply"
)

// fakeSubscribers is the Cloud Control API for subscribers. As AWS does, it makes and deletes one of a bus at a time, and
// refuses any other meanwhile.
type fakeSubscribers struct {
	mu          sync.Mutex
	subscribers map[string]jsonMap // by ARN
	made        int
	busy        map[string]bool // by the ARN of the bus
	calls       []string        // each change that is done, with the subscriber's name
	refused     int
	other       []string
}

func (f *fakeSubscribers) seen() (calls []string, refused int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	calls, refused = f.calls, f.refused
	f.calls, f.refused = nil, 0
	return calls, refused
}

func (f *fakeSubscribers) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	_, action, ok := strings.Cut(r.Header.Get("X-Amz-Target"), "CloudApiService.")
	if !ok {
		w.Header().Set("Content-Type", "text/xml")
		if strings.Contains(string(body), "Action=DescribeType") {
			_, _ = fmt.Fprintf(w, `<DescribeTypeResponse xmlns="http://cloudformation.amazonaws.com/doc/2010-05-15/"><DescribeTypeResult><Type>RESOURCE</Type><TypeName>AWS::EventsV2::Subscriber</TypeName><Schema>%s</Schema></DescribeTypeResult></DescribeTypeResponse>`,
				strings.ReplaceAll(subscriberType, `"`, "&quot;"))
			return
		}
		_, _ = w.Write([]byte(`<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult>
<Arn>arn:aws:iam::123456789012:user/x</Arn><UserId>x</UserId><Account>123456789012</Account>
</GetCallerIdentityResult></GetCallerIdentityResponse>`))
		return
	}
	var in jsonMap
	_ = json.Unmarshal(body, &in)
	w.Header().Set("Content-Type", "application/x-amz-json-1.0")
	out, code := f.call(action, in)
	if code != "" {
		w.WriteHeader(http.StatusBadRequest)
		out = jsonMap{"__type": code, "message": code}
	}
	_ = json.NewEncoder(w).Encode(out)
}

// subscriberType is what of AWS's schema decides whether a change is made in place.
const subscriberType = `{"typeName": "AWS::EventsV2::Subscriber", "description": "x", "primaryIdentifier": ["/properties/SubscriberArn"],
"readOnlyProperties": ["/properties/SubscriberArn"], "createOnlyProperties": ["/properties/EventBusArn", "/properties/Name", "/properties/StartingPosition", "/properties/Type"],
"properties": {"SubscriberArn": {"type": "string"}, "Name": {"type": "string"}}}`

const refusedToken = "refused"

func (f *fakeSubscribers) call(action string, in jsonMap) (jsonMap, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	arn := text(in["Identifier"])
	done := func(status string) (jsonMap, string) {
		event := jsonMap{"Identifier": arn, "RequestToken": arn, "OperationStatus": status}
		if status == "FAILED" {
			f.refused++
			event["RequestToken"] = refusedToken
			event["ErrorCode"], event["StatusMessage"] = "ResourceConflict", "The event bus is being modified concurrently"
		}
		return jsonMap{"ProgressEvent": event}, ""
	}
	alone := func(bus string, change func()) (jsonMap, string) {
		if f.busy[bus] {
			return done("FAILED")
		}
		f.busy[bus] = true
		f.mu.Unlock()
		time.Sleep(300 * time.Millisecond)
		f.mu.Lock()
		f.busy[bus] = false
		change()
		return done("SUCCESS")
	}
	if action == "GetResourceRequestStatus" {
		if arn = text(in["RequestToken"]); arn == refusedToken {
			return done("FAILED")
		}
		return done("SUCCESS")
	}
	is, there := f.subscribers[arn]
	if !there && action != "CreateResource" {
		return nil, "ResourceNotFoundException"
	}
	switch action {
	case "CreateResource":
		var state jsonMap
		if err := json.Unmarshal([]byte(text(in["DesiredState"])), &state); err != nil {
			return nil, "InvalidRequestException"
		}
		f.made++
		arn = fmt.Sprintf("arn:aws:events:ap-southeast-2:123456789012:subscriber/%s/id%d", text(state["Name"]), f.made)
		return alone(text(state["EventBusArn"]), func() {
			f.subscribers[arn] = state
			f.calls = append(f.calls, "made "+text(state["Name"]))
		})
	case "DeleteResource":
		return alone(text(is["EventBusArn"]), func() {
			delete(f.subscribers, arn)
			f.calls = append(f.calls, "deleted "+text(is["Name"]))
		})
	case "UpdateResource":
		var patches []jsonMap
		_ = json.Unmarshal([]byte(text(in["PatchDocument"])), &patches)
		for _, p := range patches { // each replaces one of the first level, or something in it
			path := strings.Split(strings.TrimPrefix(text(p["path"]), "/"), "/")
			var at any = is
			for _, step := range path[:len(path)-1] {
				if list, ok := at.([]any); ok {
					at = list[int(step[0]-'0')]
				} else {
					at = at.(jsonMap)[step]
				}
			}
			if m, ok := at.(jsonMap); ok {
				m[path[len(path)-1]] = p["value"]
			}
		}
		f.calls = append(f.calls, "changed "+text(is["Name"]))
		return done("SUCCESS")
	case "GetResource":
		b, _ := json.Marshal(is)
		return jsonMap{"TypeName": in["TypeName"], "ResourceDescription": jsonMap{"Identifier": arn, "Properties": string(b)}}, ""
	}
	f.other = append(f.other, action)
	return nil, "UnsupportedActionException"
}

// subscribersOf is a root module with only the subscribers that rdk makes for these queues, in rdk's own chain. Each queue has
// one entry for each filter, all on one bus. The one called d is a step function, and has the same. The classification is of the data of all, or empty.
func subscribersOf(t *testing.T, queues map[string][]string, classification string) string {
	t.Helper()
	work := t.TempDir()
	files := map[string]string{
		"rdk/config.yaml": "kind: config\nname: demo\n",
		"rdk/events.yaml": "kind: event-bus\nname: events\ndescription: d\n",
	}
	classified := ""
	if classification != "" {
		classified = "data_classification: " + classification + "\n"
		files["rdk/data.yaml"] = "kind: policy/data-classification\nname: data\ndescription: d\nclassifications: { " + classification + ": { description: d, regions: anywhere } }\n"
		files["rdk/events.yaml"] += classified
	}
	sends := "kind: dynamodb-table\nname: orders\ndescription: d\n" + classified + "connections:\n  events:\n"
	for _, q := range slices.Sorted(maps.Keys(queues)) {
		sort := "kind: queue\n"
		if q == "d" {
			sort = "kind: stepfunction\nsteps: steps.yaml\n"
			files["steps.yaml"] = "StartAt: A\nStates: { A: { Type: Succeed } }\n"
		}
		listens := sort + "name: " + q + "\ndescription: d\n" + classified + "connections:\n  events:\n"
		for i, above := range queues[q] {
			event := fmt.Sprintf("%s-%d", q, i)
			listens += fmt.Sprintf("    - events: [%s]\n      filter: { total: [{ above: %s }] }\n", event, above)
			sends += fmt.Sprintf("    - { event: %s, filter: { new: { kind: [%s] } }, reshape: { total: '${new.total}' } }\n", event, event)
		}
		files["rdk/"+q+".yaml"] = listens
	}
	files["rdk/orders.yaml"] = sends
	writeFiles(t, work, files)
	applyNew(t, work)
	tf := filepath.Join(work, apply.ManagedDir, "terraform")
	var root struct {
		Module map[string]jsonMap `json:"module"`
	}
	b, err := os.ReadFile(filepath.Join(tf, "main.tf.json"))
	if err == nil {
		err = json.Unmarshal(b, &root)
	}
	if err != nil {
		t.Fatal(err)
	}
	calls := map[string]jsonMap{}
	for name, call := range root.Module {
		if !strings.HasSuffix(text(call["source"]), "/subscriber") {
			continue
		}
		var queue, key string
		if _, err := fmt.Sscanf(strings.NewReplacer(`${module.`, "", `.subscriptions["`, " ", `"]}`, "").Replace(text(call["subscription"])), "%s %s", &queue, &key); err != nil {
			t.Fatal(err, call)
		}
		entry := root.Module[queue]["events"].(jsonMap)[key].(jsonMap)
		sort, target := "queue", "arn:q"
		if strings.Contains(text(call["source"]), "/stepfunction/") {
			sort, target = "step_function", "arn:aws-cn:states:x:1:stateMachine:d"
		}
		calls[name] = jsonMap{"source": "./subscriber", "subscription": jsonMap{
			"name": "demo-dev-" + queue + "-" + strings.ReplaceAll(key, "/", "-"), "bus": "arn:aws:events:ap-southeast-2:123456789012:event-busv2/demo-dev-events/1",
			"names": entry["names"], "data": entry["data"], "sort": sort, "target": target, "undelivered": "arn:u", "role": "arn:r", "keep_trying_minutes": 1440}}
		if _, ok := call["classification"]; ok {
			t.Errorf("%s gets a classification, which cannot be among its tags", name)
		}
		if after, ok := call["after"]; ok {
			calls[name]["after"] = after
		}
	}
	doc := jsonMap{"terraform": jsonMap{"required_providers": jsonMap{"aws": jsonMap{"source": "hashicorp/aws", "version": "6.75.0"}}},
		"provider": jsonMap{"aws": jsonMap{"region": "ap-southeast-2", "access_key": "none", "secret_key": "none", "skip_credentials_validation": true, "skip_metadata_api_check": true, "max_retries": 1,
			"default_tags": jsonMap{"tags": jsonMap{"rdk:project": "demo", "rdk:environment": "dev"}}}}}
	if len(calls) > 0 {
		doc["module"] = calls
	}
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// AWS makes and deletes one subscriber of a bus at a time. Terraform follows rdk's chain, both ways. It cannot where a change
// deletes some beside others, and apply.sh then has it do one thing at a time (internal/pipeline has the test of that).
func TestSubscribersAreMadeAndDeletedOneAtATime(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	fake := &fakeSubscribers{subscribers: map[string]jsonMap{}, busy: map[string]bool{}}
	server := httptest.NewServer(fake)
	defer server.Close()
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "subscriber"), os.DirFS("internal/kind/listening/module/subscriber")); err != nil {
		t.Fatal(err)
	}
	const a, b0, b1, c, d = "demo-dev-a-events-0", "demo-dev-b-events-0", "demo-dev-b-events-1", "demo-dev-c-events-0", "demo-dev-d-events-0"
	for i, s := range []struct {
		name           string
		queues         map[string][]string
		args           []string
		calls          []string
		inOrder        bool
		classification string
	}{
		{"new", map[string][]string{"a": {"1"}, "b": {"1", "2"}, "c": {"3"}}, nil, []string{"made " + a, "made " + b0, "made " + b1, "made " + c}, true, ""},
		{"several filters", map[string][]string{"a": {"10"}, "b": {"1", "20"}, "c": {"30"}}, nil, []string{"changed " + a, "changed " + b1, "changed " + c}, false, ""},
		{"one more, in the middle", map[string][]string{"a": {"10"}, "b": {"1", "20"}, "bb": {"1"}, "c": {"30"}}, nil, []string{"made demo-dev-bb-events-0"}, true, ""},
		{"some gone", map[string][]string{"b": {"1"}, "bb": {"1"}, "c": {"30"}}, nil, []string{"deleted " + b1, "deleted " + a}, true, ""},
		{"another set", map[string][]string{"a": {"1"}, "bb": {"1"}, "d": {"1"}}, []string{"-parallelism=1"}, []string{"deleted " + c, "deleted " + b0, "made " + a, "made " + d}, false, ""},
		// Nothing may change: see the module.
		{"classifications", map[string][]string{"a": {"1"}, "bb": {"1"}, "d": {"1"}}, nil, nil, true, "internal"},
		{"another classification", map[string][]string{"a": {"1"}, "bb": {"1"}, "d": {"1"}}, nil, nil, true, "protected"},
	} {
		writeFiles(t, dir, map[string]string{"main.tf.json": subscribersOf(t, s.queues, s.classification)})
		if i == 0 {
			initTerraform(t, tf, dir)
		} else {
			runTerraform(t, tf, dir, "get", "-no-color")
		}
		out, err := terraformAt(server.URL, tf, dir, append([]string{"apply", "-input=false", "-no-color", "-auto-approve"}, s.args...)...)
		calls, refused := fake.seen()
		if err != nil || refused > 0 || len(fake.other) > 0 {
			t.Fatalf("%s: %v, and %d refused, after %v, %v\n%s", s.name, err, refused, calls, fake.other, out)
		}
		if !s.inOrder {
			slices.Sort(calls)
			slices.Sort(s.calls)
		}
		if !slices.Equal(calls, s.calls) {
			t.Errorf("%s: AWS got\n%v\nand not\n%v", s.name, calls, s.calls)
		}
		if out, err := terraformAt(server.URL, tf, dir, "plan", "-input=false", "-no-color", "-detailed-exitcode"); err != nil {
			t.Errorf("%s: there is still something to change: %v\n%s", s.name, err, out)
		}
		fake.seen()
	}
	fake.mu.Lock()
	for _, is := range fake.subscribers {
		attributes, _ := json.Marshal(is["InvokeConfiguration"])
		want := `"change":{"DataType":"String","StringValue":"{% $events.Metadata.change %}"}`
		if is["Name"] == d {
			// One event for each job, and the event itself as its input, with what is beside it.
			want = `{"RoleArn":"arn:r","TargetArn":"arn:aws-cn:events:::aws-sdk:sfn:startExecution","UniversalTargetParameters":{"Input":"{% { \"stateMachineArn\": \"arn:aws-cn:states:x:1:stateMachine:d\", \"input\": $string({ \"event\": $events[0].Metadata.event, \"change\": $events[0].Metadata.change, \"id\": $events[0].Metadata.id, \"time\": $events[0].Metadata.time, \"data\": $events[0].Data }) } %}"}}`
			if batch, _ := json.Marshal(is["BatchConfiguration"]); string(batch) != `{"MaxBatchSize":1,"MaxBatchWindowInSeconds":0}` {
				t.Errorf("%s", batch)
			}
		} else if is["BatchConfiguration"] != nil {
			t.Errorf("a queue's subscriber has changed: %v", is)
		}
		tags, _ := json.Marshal(is["Tags"])
		if !strings.Contains(string(attributes), want) || !strings.Contains(string(tags), `{"Key":"rdk:project","Value":"demo"}`) || is["Transformer"] != nil {
			t.Errorf("%v", is)
		}
	}
	fake.mu.Unlock()
	out, err := terraformAt(server.URL, tf, dir, "destroy", "-input=false", "-no-color", "-auto-approve")
	if calls, refused := fake.seen(); err != nil || refused > 0 || !slices.Equal(calls, []string{"deleted " + d, "deleted demo-dev-bb-events-0", "deleted " + a}) {
		t.Errorf("destroy: %v, %d refused, %v\n%s", err, refused, calls, out)
	}
}
