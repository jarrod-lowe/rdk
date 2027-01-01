package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind/queue"
)

// fakeQueues keeps queues, their alarms, the policies of roles, and the mappings of functions in memory. It
// refuses what AWS's documentation says that AWS does, where the order of the changes matters.
type fakeQueues struct {
	mu       sync.Mutex
	queues   map[string]jsonMap // the attributes, by name
	tags     map[string]jsonMap
	policies map[string]string // by role and name
	mappings map[string]jsonMap
	alarms   fakeAlarms
	used     map[string]bool // each action, which the deploy roles need as well
	calls    []string        // each change
	other    []string        // requests it does not know
}

const fakeQueueARN = "arn:aws:sqs:ap-southeast-2:123456789012:"

func (f *fakeQueues) seen() (calls, other []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	calls, f.calls = f.calls, nil
	return calls, slices.Clone(f.other)
}

func (f *fakeQueues) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	if action := cloudWatchAction(r); action != "" {
		f.note("cloudwatch", action, fmt.Sprint(fromCBOR(body)))
		if !f.alarms.answer(w, action, body) {
			f.other = append(f.other, action)
		}
		return
	}
	if _, action, ok := strings.Cut(r.Header.Get("X-Amz-Target"), "AmazonSQS."); ok {
		var in jsonMap
		if err := json.Unmarshal(body, &in); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.note("sqs", action, string(body))
		out, code := f.sqs(action, in)
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		if code != "" {
			w.Header().Set("X-Amzn-Query-Error", code+";Sender")
			w.WriteHeader(http.StatusBadRequest)
			out = jsonMap{"__type": "com.amazonaws.sqs#" + code[strings.LastIndexByte(code, '.')+1:], "message": code}
		}
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	if strings.Contains(r.URL.Path, "/event-source-mappings") || strings.Contains(r.URL.Path, "/tags/") {
		status, out := f.lambda(r, body)
		w.Header().Set("Content-Type", "application/json")
		if status == http.StatusNotFound {
			w.Header().Set("X-Amzn-Errortype", "ResourceNotFoundException")
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	form, _ := url.ParseQuery(string(body))
	w.Header().Set("Content-Type", "text/xml")
	key := form.Get("RoleName") + "/" + form.Get("PolicyName")
	action := form.Get("Action")
	result := ""
	switch action {
	case "GetCallerIdentity":
		_, _ = w.Write([]byte(`<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult>
<Arn>arn:aws:iam::123456789012:user/x</Arn><UserId>x</UserId><Account>123456789012</Account>
</GetCallerIdentityResult></GetCallerIdentityResponse>`))
		return
	case "GetUser": // the provider's first way to find the account, which a role is refused
		w.WriteHeader(http.StatusForbidden)
		return
	case "PutRolePolicy":
		f.policies[key] = form.Get("PolicyDocument")
	case "DeleteRolePolicy":
		delete(f.policies, key)
	case "GetRolePolicy":
		document, there := f.policies[key]
		if !there {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`<ErrorResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><Error><Type>Sender</Type><Code>NoSuchEntity</Code><Message>x</Message></Error></ErrorResponse>`))
			return
		}
		result = fmt.Sprintf(`<GetRolePolicyResult><RoleName>%s</RoleName><PolicyName>%s</PolicyName><PolicyDocument>%s</PolicyDocument></GetRolePolicyResult>`,
			form.Get("RoleName"), form.Get("PolicyName"), url.QueryEscape(document))
	default:
		f.other = append(f.other, r.Method+" "+r.URL.Path+" "+action)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	f.note("iam", action, key)
	_, _ = fmt.Fprintf(w, `<%[1]sResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">%[2]s</%[1]sResponse>`, action, result)
}

func (f *fakeQueues) note(service, action, said string) {
	f.used[service+":"+action] = true
	if !strings.HasPrefix(action, "Get") && !strings.HasPrefix(action, "List") {
		f.calls = append(f.calls, action+" "+said)
	}
}

func (f *fakeQueues) sqs(action string, in jsonMap) (jsonMap, string) {
	name, _ := in["QueueName"].(string)
	if at, ok := in["QueueUrl"].(string); ok {
		name = at[strings.LastIndexByte(at, '/')+1:]
	}
	q, there := f.queues[name]
	if !there && action != "CreateQueue" {
		return nil, "AWS.SimpleQueueService.NonExistentQueue"
	}
	change, _ := in["Attributes"].(jsonMap)
	switch action {
	case "CreateQueue", "SetQueueAttributes":
		if text, _ := change["RedrivePolicy"].(string); text != "" {
			var redrive struct {
				DeadLetterTargetArn string `json:"deadLetterTargetArn"`
			}
			_ = json.Unmarshal([]byte(text), &redrive)
			target := f.queues[strings.TrimPrefix(redrive.DeadLetterTargetArn, fakeQueueARN)]
			allow, _ := target["RedriveAllowPolicy"].(string)
			if target == nil || !strings.Contains(allow, `"`+fakeQueueARN+name+`"`) {
				return nil, "InvalidParameterValue"
			}
		}
		if !there {
			q = jsonMap{"QueueArn": fakeQueueARN + name, "VisibilityTimeout": "30", "DelaySeconds": "0", "MaximumMessageSize": "262144", "ReceiveMessageWaitTimeSeconds": "0"}
			f.queues[name], f.tags[name] = q, jsonMap{}
			if tags, ok := in["tags"].(jsonMap); ok {
				f.tags[name] = tags
			}
		}
		for k, v := range change {
			if q[k] = v; v == "" {
				delete(q, k)
			}
		}
		return jsonMap{"QueueUrl": "https://sqs.ap-southeast-2.amazonaws.com/123456789012/" + name}, ""
	case "GetQueueAttributes":
		return jsonMap{"Attributes": q}, ""
	case "ListQueueTags":
		return jsonMap{"Tags": f.tags[name]}, ""
	case "TagQueue":
		maps.Copy(f.tags[name], in["Tags"].(jsonMap))
		return jsonMap{}, ""
	case "UntagQueue":
		for _, k := range in["TagKeys"].([]any) {
			delete(f.tags[name], k.(string))
		}
		return jsonMap{}, ""
	case "DeleteQueue":
		if f.tags[name]["rdk:deletable"] != "true" {
			return nil, "AccessDenied" // as the apply role would be
		}
		delete(f.queues, name)
		return jsonMap{}, ""
	}
	f.other = append(f.other, action)
	return nil, "UnsupportedOperation"
}

func (f *fakeQueues) lambda(r *http.Request, body []byte) (int, jsonMap) {
	id := strings.Trim(r.URL.Path[strings.LastIndexByte(strings.TrimRight(r.URL.Path, "/"), '/'):], "/")
	mapping, there := f.mappings[id]
	if strings.Contains(r.URL.Path, "/tags/") {
		f.note("lambda", "ListTags", "")
		return http.StatusOK, jsonMap{"Tags": jsonMap{}}
	}
	action := map[string]string{http.MethodPost: "CreateEventSourceMapping", http.MethodGet: "GetEventSourceMapping", http.MethodPut: "UpdateEventSourceMapping", http.MethodDelete: "DeleteEventSourceMapping"}[r.Method]
	f.note("lambda", action, string(body))
	if r.Method != http.MethodPost && !there {
		return http.StatusNotFound, jsonMap{"Message": "not found"}
	}
	switch r.Method {
	case http.MethodPost:
		if len(f.policies) == 0 {
			return http.StatusBadRequest, jsonMap{"Message": "The function execution role does not have permissions to call ReceiveMessage on SQS"}
		}
		id = "11111111-2222-3333-4444-555555555555"
		mapping = jsonMap{"UUID": id, "State": "Enabled", "EventSourceMappingArn": "arn:aws:lambda:ap-southeast-2:123456789012:event-source-mapping:" + id}
		f.mappings[id] = mapping
	case http.MethodDelete:
		delete(f.mappings, id)
		return http.StatusAccepted, mapping
	case http.MethodGet:
		return http.StatusOK, mapping
	}
	var in jsonMap
	_ = json.Unmarshal(body, &in)
	maps.Copy(mapping, in)
	mapping["FunctionArn"] = in["FunctionName"]
	if on, ok := in["Enabled"].(bool); ok {
		mapping["State"] = map[bool]string{true: "Enabled", false: "Disabled"}[on]
	}
	return http.StatusAccepted, mapping
}

// A queue that gets a function, and loses it again. What only the real provider and an order
// of changes can show: the redrive policy goes with the function, no change replaces the
// queue, and nothing is left to change after an apply. The two halves run at once, as the
// provider waits 25 seconds after each change of a queue: the second one's queue has a
// function from the start.
func TestAQueueThroughItsChanges(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("the provider waits for SQS to settle")
	}
	tf := terraformBinary(t)
	const function = `, "function_arn": "arn:aws:lambda:ap-southeast-2:123456789012:function:demo-dev-worker", "function_role_name": "demo-dev-worker", "function_timeout_seconds": 60`
	gets := []string{`\"maxReceiveCount\":5`, `CreateEventSourceMapping`, `"VisibilityTimeout":"360"`, `rdk:deletable`, `AlarmName:demo-dev-jobs-set-aside`, `AlarmName:demo-dev-jobs-waiting`, `AlarmName:demo-dev-jobs-stopped`}
	t.Run("gets a function", func(t *testing.T) {
		t.Parallel()
		changeQueue(t, tf, []queueStep{
			{"alone, with a sender", `, "senders": {"0": {"rule": "arrived"}}`, []string{`"SqsManagedSseEnabled":"true"`, `rule/arrived`}, "2 added, 0 changed, 0 destroyed"},
			{"a function", function + `, "deletion_protection": false`, gets, "8 added, 1 changed, 1 destroyed"},
		})
	})
	// SQS changes a delay in place, so the messages stay.
	t.Run("a delay", func(t *testing.T) {
		t.Parallel()
		fake := changeQueue(t, tf, []queueStep{
			{"none", "", []string{`"SqsManagedSseEnabled":"true"`}, "1 added, 0 changed, 0 destroyed"},
			{"two minutes", `, "delay": {"delay_seconds": 120}`, []string{`"DelaySeconds":"120"`}, "0 added, 1 changed, 0 destroyed"},
			{"none again", "", []string{`"DelaySeconds":"0"`}, "0 added, 1 changed, 0 destroyed"},
		})
		if len(fake.queues) != 1 {
			t.Errorf("%v", fake.queues)
		}
	})
	t.Run("loses it", func(t *testing.T) {
		t.Parallel()
		fake := changeQueue(t, tf, []queueStep{
			{"new, with a function", function + `, "deletion_protection": false`, append(gets, `"SqsManagedSseEnabled":"true"`), "9 added, 0 changed, 0 destroyed"},
			{"no function again", `, "deletion_protection": false`, []string{`"RedrivePolicy":""`, `DeleteEventSourceMapping`, `DeleteQueue`, `DeleteAlarms`}, "0 added, 1 changed, 8 destroyed"},
		})
		if left := fake.queues["demo-dev-jobs"]; len(fake.queues) != 1 || left["RedrivePolicy"] != nil {
			t.Errorf("without a function there is still %v", fake.queues)
		}
		if len(fake.alarms) != 0 {
			t.Errorf("without a function there are still the alarms %v", fake.alarms)
		}
	})
}

type queueStep struct {
	name, inputs string
	want         []string // in the changes that AWS got
	summary      string
}

// changeQueue applies the module with each step's inputs, and returns what AWS then has.
func changeQueue(t *testing.T, tf string, steps []queueStep) *fakeQueues {
	t.Helper()
	fake := &fakeQueues{queues: map[string]jsonMap{}, tags: map[string]jsonMap{}, policies: map[string]string{}, mappings: map[string]jsonMap{}, alarms: fakeAlarms{}, used: map[string]bool{}}
	server := httptest.NewServer(fake)
	defer server.Close()
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "queue"), queue.New().ModuleFS()); err != nil {
		t.Fatal(err)
	}
	for i, s := range steps {
		writeFiles(t, dir, map[string]string{"main.tf.json": fmt.Sprintf(`{"terraform":{"required_providers":{"aws":{"source":"hashicorp/aws","version":"6.75.0"}}},
"provider":{"aws":{"region":"ap-southeast-2","access_key":"none","secret_key":"none","skip_credentials_validation":true,"skip_metadata_api_check":true,"max_retries":1}},
"module":{"jobs":{"source": "./queue", "name": "demo-dev-jobs", "set_aside_name": "demo-dev-jobs-set-aside", "set_aside_alarm_name": "demo-dev-jobs-set-aside", "waiting_alarm_name": "demo-dev-jobs-waiting", "stopped_alarm_name": "demo-dev-jobs-stopped", "alarm_topic": "arn:aws:sns:ap-southeast-2:123456789012:on-call", "description": "Jobs"%s}}}`, s.inputs)})
		if i == 0 {
			initTerraform(t, tf, dir)
		}
		out, err := terraformAt(server.URL, tf, dir, "apply", "-input=false", "-no-color", "-auto-approve")
		calls, other := fake.seen()
		if err != nil || len(other) > 0 {
			t.Fatalf("%s: %v\n%s\n%v\nnot known here: %v", s.name, err, out, calls, other)
		}
		for _, want := range s.want {
			if !strings.Contains(strings.Join(calls, "\n"), want) {
				t.Errorf("%s: want %s in %v", s.name, want, calls)
			}
		}
		if !strings.Contains(out, s.summary) {
			t.Errorf("%s: want %s:\n%s", s.name, s.summary, out)
		}
		if out, err := terraformAt(server.URL, tf, dir, "plan", "-input=false", "-no-color", "-detailed-exitcode"); err != nil {
			t.Errorf("%s: there is still something to change: %v\n%s", s.name, err, out)
		}
	}
	t.Logf("the actions that it takes: %v", slices.Sorted(maps.Keys(fake.used)))
	return fake
}

// An administrator switches the trigger off in AWS. No deployment switches it on again, also not one that
// changes something else about the trigger, and the comment on a pull request says that the queue
// is stopped. Only a new trigger is switched on. The comment is made here from what Terraform
// really says, which internal/pipeline's tests of the script cannot show.
func TestAStoppedQueueStaysStopped(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("the provider waits for SQS to settle")
	}
	tf, root := terraformBinary(t), t.TempDir()
	fake := &fakeQueues{queues: map[string]jsonMap{}, tags: map[string]jsonMap{}, policies: map[string]string{}, mappings: map[string]jsonMap{}, alarms: fakeAlarms{}, used: map[string]bool{}}
	server := httptest.NewServer(fake)
	defer server.Close()
	dir := filepath.Join(root, "terraform")
	if err := os.CopyFS(filepath.Join(dir, "modules", "queue"), queue.New().ModuleFS()); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(root, "pipeline"), os.DirFS("internal/pipeline/static/scripts")); err != nil {
		t.Fatal(err)
	}
	handled := `, "function_arn": "arn:aws:lambda:ap-southeast-2:123456789012:function:demo-dev-worker", "function_role_name": "demo-dev-worker", "function_timeout_seconds": 60`
	write := func(definition, name, inputs string) {
		t.Helper()
		writeFiles(t, dir, map[string]string{"main.tf.json": fmt.Sprintf(`{"terraform":{"required_providers":{"aws":{"source":"hashicorp/aws","version":"6.75.0"}}},
"provider":{"aws":{"region":"ap-southeast-2","access_key":"none","secret_key":"none","skip_credentials_validation":true,"skip_metadata_api_check":true,"max_retries":1}},
"module":{%q:{"source": "./modules/queue", "name": %q, "set_aside_name": "demo-dev-jobs-set-aside", "set_aside_alarm_name": "demo-dev-jobs-set-aside", "waiting_alarm_name": "demo-dev-jobs-waiting", "stopped_alarm_name": "demo-dev-jobs-stopped", "description": "Jobs", "deletion_protection": false%s}}}`, definition, name, inputs)})
	}
	terraform := func(args ...string) (string, []string) {
		t.Helper()
		out, err := terraformAt(server.URL, tf, dir, args...)
		calls, other := fake.seen()
		if err != nil || len(other) > 0 {
			t.Fatalf("%v: %v\n%s\n%v\nnot known here: %v", args, err, out, calls, other)
		}
		return out, calls
	}
	comment := func(name string, want ...string) {
		t.Helper()
		terraform("plan", "-input=false", "-no-color", "-out=plan")
		plan, _ := terraform("show", "-json", "plan")
		writeFiles(t, dir, map[string]string{"plan.json": plan})
		out, err := exec.Command("bash", filepath.Join(root, "pipeline", "plan-summary.sh"), "dev", "false", filepath.Join(dir, "plan.json")).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
		t.Logf("%s:\n%s", name, out)
		for _, w := range want {
			if !strings.Contains(string(out), w) {
				t.Errorf("%s: want %q in\n%s", name, w, out)
			}
		}
		if len(want) == 0 && strings.Contains(string(out), "is stopped") {
			t.Errorf("%s: no queue is stopped:\n%s", name, out)
		}
	}
	state := func() any {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		for _, m := range fake.mappings {
			return m["State"]
		}
		return nil
	}

	write("jobs", "demo-dev-jobs", handled)
	initTerraform(t, tf, dir)
	terraform("apply", "-input=false", "-no-color", "-auto-approve")
	if got := state(); got != "Enabled" {
		t.Fatalf("a new trigger is %v", got)
	}
	comment("on", "No changes.")

	fake.mu.Lock()
	for _, m := range fake.mappings {
		m["State"] = "Disabled"
	}
	fake.mu.Unlock()
	const stopped = "he queue `jobs` is stopped: its trigger is switched off in AWS. "
	comment("off", "No changes.", stopped+"This deployment leaves it so.")

	// The function gets versions in the same deployment, and the trigger is changed in place, not made again.
	before := len(fake.mappings)
	handled = strings.Replace(handled, "demo-dev-worker\"", "demo-dev-worker:live\"", 1)
	write("jobs", "demo-dev-jobs", handled+`, "max_concurrent": 9`)
	comment("off, and another change", "1 to change", stopped+"This deployment leaves it so.")
	_, calls := terraform("apply", "-input=false", "-no-color", "-auto-approve")
	if got := strings.Join(calls, "\n"); !strings.Contains(got, `"MaximumConcurrency":9`) || !strings.Contains(got, `demo-dev-worker:live"`) || strings.Contains(got, "CreateEventSourceMapping") || len(fake.mappings) != before || strings.Contains(got, `"Enabled"`) || state() != "Disabled" {
		t.Errorf("the trigger is %v after %s", state(), got)
	}

	write("jobs", "demo-dev-new", handled+`, "max_concurrent": 9`)
	comment("replaced", "**Warning:** t"+stopped+"This deployment makes a new trigger, which is switched on, so the queue starts again.")
	if b, err := os.ReadFile(filepath.Join(dir, "plan.json")); err != nil || !triggerWouldBeOn(t, b) {
		t.Errorf("the new trigger is not switched on: %v", err)
	}
	write("jobs", "demo-dev-jobs", "")
	comment("the connection is gone", "**Warning:** t"+stopped+"This deployment deletes that trigger.")
	write("work", "demo-dev-work", handled)
	terraform("get", "-no-color")
	comment("another definition", "**Warning:** t"+stopped+"This deployment deletes that trigger.")
}

// triggerWouldBeOn says whether every trigger is switched on after the plan.
func triggerWouldBeOn(t *testing.T, plan []byte) bool {
	t.Helper()
	var p struct {
		Changes []struct {
			Type   string
			Change struct{ After struct{ Enabled bool } }
		} `json:"resource_changes"`
	}
	if err := json.Unmarshal(plan, &p); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range p.Changes {
		if c.Type == "aws_lambda_event_source_mapping" {
			if !c.Change.After.Enabled {
				return false
			}
			found = true
		}
	}
	return found
}
