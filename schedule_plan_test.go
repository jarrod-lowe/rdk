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
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/kind/schedule"
)

// scheduleTest is a test of the schedule module. The provider is mocked. The documents are read from the
// module's own data sources, as the mock makes no policy of them.
func scheduleTest(variables, asserts string) string {
	return `
mock_provider "aws" {
  mock_data "aws_partition" {
    defaults = { partition = "aws-cn" }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  mock_data "aws_iam_policy_document" {
    defaults = { json = "{}" }
  }
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws-cn:iam::123456789012:role/rdk/demo/dev/demo-dev-sweep" }
  }
  mock_resource "aws_scheduler_schedule_group" {
    defaults = { arn = "arn:aws-cn:scheduler:cn-north-1:123456789012:schedule-group/demo-dev-sweep" }
  }
}

variables {
  name               = "demo-dev-sweep"
  description        = "Sweeps, at night!"
  expression         = "cron(30 3 * * ? *)"
  time_zone          = "Pacific/Auckland"
  function_arns      = { nightly = "arn:aws-cn:lambda:cn-north-1:123456789012:function:demo-dev-nightly:live" }
  queue_arns         = { jobs = "arn:aws-cn:sqs:cn-north-1:123456789012:demo-dev-jobs" }
  inputs             = { nightly = "{\"due_at\":\"<aws.scheduler.scheduled-time>\"}", jobs = "{\"task\":\"$${x}\"}" }
  schedule_names     = { nightly = "demo-dev-sweep-nightly", jobs = "demo-dev-sweep-jobs" }
  role_name          = "demo-dev-sweep"
  role_path          = "/rdk/demo/dev/"
  role_boundary_name = "demo-dev-rdk-boundary"
  errors_alarm_name  = "demo-dev-sweep-errors"
  alarm_topic        = "arn:aws-cn:sns:cn-north-1:123456789012:on-call"
}

run "schedule" {
  variables {
    ` + variables + `
  }
` + asserts + `
}
`
}

var scheduleModuleTests = map[string]string{
	"default.tftest.hcl": scheduleTest("", `
  assert {
    condition     = aws_scheduler_schedule_group.this.name == "demo-dev-sweep" && aws_scheduler_schedule_group.this.tags == tomap({ Purpose = "Sweeps at night" })
    error_message = "the group does not have its name and its tag"
  }
  assert {
    condition     = { for k, s in aws_scheduler_schedule.this : k => s.name } == { nightly = "demo-dev-sweep-nightly", jobs = "demo-dev-sweep-jobs" } && alltrue([for s in aws_scheduler_schedule.this : s.group_name == "demo-dev-sweep" && s.description == "Sweeps, at night!" && s.state == "ENABLED"])
    error_message = "there is not one schedule in the group for each connection"
  }
  assert {
    condition     = alltrue([for s in aws_scheduler_schedule.this : s.schedule_expression == "cron(30 3 * * ? *)" && s.schedule_expression_timezone == "Pacific/Auckland" && one(s.flexible_time_window).mode == "OFF"])
    error_message = "a schedule has another time"
  }
  assert {
    condition     = tomap({ for k, s in aws_scheduler_schedule.this : k => one(s.target).arn }) == tomap(merge(var.function_arns, var.queue_arns)) && tomap({ for k, s in aws_scheduler_schedule.this : k => one(s.target).input }) == tomap(var.inputs)
    error_message = "a schedule starts something else, or with something else"
  }
  assert {
    condition     = alltrue([for s in aws_scheduler_schedule.this : one(s.target).role_arn == aws_iam_role.this.arn && one(one(s.target).retry_policy).maximum_event_age_in_seconds == 86400 && one(one(s.target).retry_policy).maximum_retry_attempts == 185])
    error_message = "AWS does not try for 24 hours, or with another role"
  }
  assert {
    condition     = aws_iam_role.this.name == "demo-dev-sweep" && aws_iam_role.this.path == "/rdk/demo/dev/" && aws_iam_role.this.permissions_boundary == "arn:aws-cn:iam::123456789012:policy/demo-dev-rdk-boundary"
    error_message = "the role is not one of this environment's"
  }
  assert {
    condition     = one(one(data.aws_iam_policy_document.assume_role.statement).principals).identifiers == toset(["scheduler.amazonaws.com"]) && { for c in one(data.aws_iam_policy_document.assume_role.statement).condition : "${c.test} ${c.variable}" => one(c.values) } == { "StringEquals aws:SourceAccount" = "123456789012", "StringEquals aws:SourceArn" = aws_scheduler_schedule_group.this.arn }
    error_message = "something besides this group can use the role"
  }
  assert {
    condition     = { for s in data.aws_iam_policy_document.start.statement : one(s.actions) => s.resources } == { "lambda:InvokeFunction" = toset([var.function_arns.nightly, trimsuffix(var.function_arns.nightly, ":live")]), "sqs:SendMessage" = toset([var.queue_arns.jobs]) }
    error_message = "the role may do something else"
  }
  assert {
    condition     = aws_iam_role_policy.start.role == "demo-dev-sweep" && aws_iam_role_policy.start.name == "start-demo-dev-sweep"
    error_message = "the policy is not the role's"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.errors.alarm_name == "demo-dev-sweep-errors" && aws_cloudwatch_metric_alarm.errors.namespace == "AWS/Scheduler" && aws_cloudwatch_metric_alarm.errors.metric_name == "TargetErrorCount" && aws_cloudwatch_metric_alarm.errors.dimensions == tomap({ ScheduleGroup = "demo-dev-sweep" })
    error_message = "the alarm is about something else"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.errors.threshold == 1 && aws_cloudwatch_metric_alarm.errors.period == 300 && aws_cloudwatch_metric_alarm.errors.statistic == "Sum" && aws_cloudwatch_metric_alarm.errors.evaluation_periods == 1 && aws_cloudwatch_metric_alarm.errors.comparison_operator == "GreaterThanOrEqualToThreshold" && aws_cloudwatch_metric_alarm.errors.treat_missing_data == "notBreaching"
    error_message = "the alarm does not go off at one failure in 5 minutes"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.errors.actions_enabled && aws_cloudwatch_metric_alarm.errors.alarm_actions == toset([var.alarm_topic]) && aws_cloudwatch_metric_alarm.errors.ok_actions == toset([var.alarm_topic])
    error_message = "the alarm does not send when it goes off and when it is over"
  }
  assert {
    condition     = strcontains(aws_cloudwatch_metric_alarm.errors.alarm_description, "Within 5 minutes, AWS failed to start what the schedule demo-dev-sweep starts.")
    error_message = "the description does not say what is wrong"
  }
`),
	"key.tftest.hcl": scheduleTest(`queue_keys = { jobs = "arn:aws-cn:kms:cn-north-1:123456789012:key/a", more = "arn:aws-cn:kms:cn-north-1:123456789012:key/a" }`, `
  assert {
    condition     = [for s in data.aws_iam_policy_document.start.statement : "${one(s.resources)} ${join(" ", sort(s.actions))} ${one(s.condition).test} ${one(s.condition).variable} ${one(one(s.condition).values)}" if length(s.condition) > 0] == ["arn:aws-cn:kms:cn-north-1:123456789012:key/a kms:Decrypt kms:GenerateDataKey StringLike kms:ViaService sqs.*.amazonaws.com"]
    error_message = "the role cannot use the queue's key, or can do more with it"
  }
`),
	"given.tftest.hcl": scheduleTest(`
    enabled       = false
    description   = "Sweeps${join("", [for i in range(200) : "é"])}${join("", [for i in range(300) : "a"])}"
    function_arns = {}
    state_machine_arns = { close = "arn:aws-cn:states:cn-north-1:123456789012:stateMachine:demo-dev-close" }
    inputs             = { close = "{}", jobs = "{}" }
    schedule_names     = { close = "demo-dev-sweep-close", jobs = "demo-dev-sweep-jobs" }
    alarm_topic   = ""
    alarm         = { errors = 5, send = false }`, `
  assert {
    condition     = alltrue([for s in aws_scheduler_schedule.this : s.state == "DISABLED"]) && tomap({ for k, s in aws_scheduler_schedule.this : k => s.name }) == tomap(var.schedule_names) && one(aws_scheduler_schedule.this["close"].target).arn == var.state_machine_arns.close
    error_message = "the schedules are not there and switched off"
  }
  assert {
    condition     = aws_scheduler_schedule.this["jobs"].description == substr("Sweeps ${join("", [for i in range(300) : "a"])}", 0, 256) && aws_scheduler_schedule_group.this.tags == tomap({ Purpose = aws_scheduler_schedule.this["jobs"].description })
    error_message = "a description that is too long is not the tag's"
  }
  assert {
    condition     = { for s in data.aws_iam_policy_document.start.statement : one(s.actions) => one(s.resources) } == { "sqs:SendMessage" = var.queue_arns.jobs, "states:StartExecution" = var.state_machine_arns.close }
    error_message = "without a function the role may start one"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.errors.threshold == 5 && !aws_cloudwatch_metric_alarm.errors.actions_enabled && length(coalesce(aws_cloudwatch_metric_alarm.errors.alarm_actions, [])) == 0 && strcontains(aws_cloudwatch_metric_alarm.errors.alarm_description, "AWS failed 5 times or more to start")
    error_message = "the alarm's settings are not used"
  }
`),
}

func TestScheduleModule(t *testing.T) {
	t.Parallel()
	testModule(t, schedule.New().ModuleFS(), scheduleModuleTests)
}

// fakeSchedules keeps schedules, their groups, their roles and their alarms in memory. As AWS does, it takes
// a schedule only for a group and a role that are there, and only if the role has its policy.
type fakeSchedules struct {
	mu        sync.Mutex
	groups    map[string]jsonMap // the tags, by name
	schedules map[string]jsonMap // by group and name
	roles     map[string]url.Values
	policies  map[string]string // by role and name
	alarms    fakeAlarms
	used      map[string]bool // each action, which the deploy roles need as well
	calls     []string        // each change
	other     []string        // requests it does not know
}

const fakeGroupARN = "arn:aws:scheduler:ap-southeast-2:123456789012:schedule-group/"

func (f *fakeSchedules) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	if action := cloudWatchAction(r); action != "" {
		f.note("cloudwatch", action, "")
		if !f.alarms.answer(w, action, body) {
			f.other = append(f.other, action)
		}
		return
	}
	if r.URL.Path != "/" {
		status, out := f.scheduler(r, body)
		w.Header().Set("Content-Type", "application/json")
		if status == http.StatusNotFound {
			w.Header().Set("X-Amzn-Errortype", "ResourceNotFoundException")
		}
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	form, _ := url.ParseQuery(string(body))
	f.iam(w, form)
}

func (f *fakeSchedules) note(service, action, said string) {
	f.used[service+":"+action] = true
	if !strings.HasPrefix(action, "Get") && !strings.HasPrefix(action, "List") && !strings.HasPrefix(action, "Describe") {
		f.calls = append(f.calls, strings.TrimSpace(action+" "+said))
	}
}

func (f *fakeSchedules) scheduler(r *http.Request, body []byte) (int, any) {
	none := jsonMap{"Message": "x"}
	var in jsonMap
	_ = json.Unmarshal(body, &in)
	kind, name := "", ""
	if parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/"), "/", 2); len(parts) == 2 {
		kind, name = parts[0], parts[1]
	}
	switch r.Method + " " + kind {
	case "POST schedule-groups":
		f.note("scheduler", "CreateScheduleGroup", name)
		tags := jsonMap{}
		list, _ := in["Tags"].([]any)
		for _, t := range list {
			tag := t.(jsonMap)
			tags[tag["Key"].(string)] = tag["Value"]
		}
		f.groups[name] = tags
		return http.StatusOK, jsonMap{"ScheduleGroupArn": fakeGroupARN + name}
	case "GET schedule-groups":
		f.note("scheduler", "GetScheduleGroup", name)
		if f.groups[name] == nil {
			return http.StatusNotFound, none
		}
		return http.StatusOK, jsonMap{"Arn": fakeGroupARN + name, "Name": name, "State": "ACTIVE", "CreationDate": 1700000000, "LastModificationDate": 1700000000}
	case "DELETE schedule-groups":
		f.note("scheduler", "DeleteScheduleGroup", name)
		delete(f.groups, name)
		return http.StatusOK, jsonMap{}
	case "GET tags":
		f.note("scheduler", "ListTagsForResource", "")
		list := []any{}
		tags := f.groups[strings.TrimPrefix(name, fakeGroupARN)]
		for _, k := range slices.Sorted(maps.Keys(tags)) {
			list = append(list, jsonMap{"Key": k, "Value": tags[k]})
		}
		return http.StatusOK, jsonMap{"Tags": list}
	case "POST tags":
		f.note("scheduler", "TagResource", "")
		list, _ := in["Tags"].([]any)
		for _, t := range list {
			tag := t.(jsonMap)
			f.groups[strings.TrimPrefix(name, fakeGroupARN)][tag["Key"].(string)] = tag["Value"]
		}
		return http.StatusOK, jsonMap{}
	case "POST schedules", "PUT schedules":
		action := map[string]string{"POST": "CreateSchedule", "PUT": "UpdateSchedule"}[r.Method]
		f.note("scheduler", action, name)
		group, _ := in["GroupName"].(string)
		target, _ := in["Target"].(jsonMap)
		role, _ := target["RoleArn"].(string)
		role = role[strings.LastIndexByte(role, '/')+1:]
		if f.groups[group] == nil || !f.hasPolicy(role) {
			return http.StatusBadRequest, none
		}
		f.schedules[group+"/"+name] = in
		return http.StatusOK, jsonMap{"ScheduleArn": "arn:aws:scheduler:ap-southeast-2:123456789012:schedule/" + group + "/" + name}
	case "GET schedules", "DELETE schedules":
		at := r.URL.Query().Get("groupName") + "/" + name
		s := f.schedules[at]
		if s == nil {
			return http.StatusNotFound, none
		}
		if r.Method == "DELETE" {
			f.note("scheduler", "DeleteSchedule", name)
			delete(f.schedules, at)
			return http.StatusOK, jsonMap{}
		}
		f.note("scheduler", "GetSchedule", name)
		out := maps.Clone(s)
		delete(out, "ClientToken")
		out["Name"], out["Arn"] = name, "arn:aws:scheduler:ap-southeast-2:123456789012:schedule/"+at
		return http.StatusOK, out
	}
	f.other = append(f.other, r.Method+" "+r.URL.Path)
	return http.StatusBadRequest, none
}

// hasPolicy is whether a role may do anything. The fake forgets a policy that is deleted.
func (f *fakeSchedules) hasPolicy(role string) bool {
	for key := range f.policies {
		if strings.HasPrefix(key, role+"/start") {
			return true
		}
	}
	return false
}

func (f *fakeSchedules) iam(w http.ResponseWriter, form url.Values) {
	action, name := form.Get("Action"), form.Get("RoleName")
	key := name + "/" + form.Get("PolicyName")
	w.Header().Set("Content-Type", "text/xml")
	refuse := func(status int, code string) {
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, `<ErrorResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><Error><Type>Sender</Type><Code>%s</Code><Message>x</Message></Error></ErrorResponse>`, code)
	}
	role := func() string {
		r := f.roles[name]
		return fmt.Sprintf(`<Role><Path>%s</Path><RoleName>%s</RoleName><RoleId>AROA</RoleId><Arn>arn:aws:iam::123456789012:role%[1]s%[2]s</Arn><CreateDate>2027-01-01T00:00:00Z</CreateDate><AssumeRolePolicyDocument>%s</AssumeRolePolicyDocument><MaxSessionDuration>3600</MaxSessionDuration><PermissionsBoundary><PermissionsBoundaryType>Policy</PermissionsBoundaryType><PermissionsBoundaryArn>%s</PermissionsBoundaryArn></PermissionsBoundary></Role>`,
			r.Get("Path"), name, url.QueryEscape(r.Get("AssumeRolePolicyDocument")), r.Get("PermissionsBoundary"))
	}
	result := ""
	switch action {
	case "GetCallerIdentity":
		_, _ = w.Write([]byte(`<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult>
<Arn>arn:aws:iam::123456789012:user/x</Arn><UserId>x</UserId><Account>123456789012</Account>
</GetCallerIdentityResult></GetCallerIdentityResponse>`))
		return
	case "GetUser": // the provider's first way to find the account, which a role is refused
		refuse(http.StatusForbidden, "AccessDenied")
		return
	case "CreateRole":
		f.roles[name] = form
		result = role()
	case "GetRole":
		if f.roles[name] == nil {
			refuse(http.StatusNotFound, "NoSuchEntity")
			return
		}
		result = role()
	case "UpdateAssumeRolePolicy":
		f.roles[name].Set("AssumeRolePolicyDocument", form.Get("PolicyDocument"))
	case "DeleteRole":
		delete(f.roles, name)
	case "ListRolePolicies":
		result = "<IsTruncated>false</IsTruncated><PolicyNames></PolicyNames>"
	case "ListAttachedRolePolicies":
		result = "<IsTruncated>false</IsTruncated><AttachedPolicies></AttachedPolicies>"
	case "ListInstanceProfilesForRole":
		result = "<IsTruncated>false</IsTruncated><InstanceProfiles></InstanceProfiles>"
	case "PutRolePolicy":
		f.policies[key] = form.Get("PolicyDocument")
	case "GetRolePolicy":
		if f.policies[key] == "" {
			refuse(http.StatusNotFound, "NoSuchEntity")
			return
		}
		result = fmt.Sprintf(`<RoleName>%s</RoleName><PolicyName>%s</PolicyName><PolicyDocument>%s</PolicyDocument>`, name, form.Get("PolicyName"), url.QueryEscape(f.policies[key]))
	case "DeleteRolePolicy":
		delete(f.policies, key)
	default:
		f.other = append(f.other, "IAM "+action)
		refuse(http.StatusBadRequest, "InvalidAction")
		return
	}
	f.note("iam", action, "")
	_, _ = fmt.Fprintf(w, `<%[1]sResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><%[1]sResult>%[2]s</%[1]sResult></%[1]sResponse>`, action, result)
}

// What only the real provider can show: what AWS is sent, in which order things come and go, that nothing is
// left to change after an apply, and which actions the deploy roles need.
func TestAScheduleThroughItsChanges(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	fake := &fakeSchedules{groups: map[string]jsonMap{}, schedules: map[string]jsonMap{}, roles: map[string]url.Values{}, policies: map[string]string{}, alarms: fakeAlarms{}, used: map[string]bool{}}
	server := httptest.NewServer(fake)
	defer server.Close()
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "schedule"), schedule.New().ModuleFS()); err != nil {
		t.Fatal(err)
	}
	const (
		sweep = `"module":{"sweep":{"source": "./schedule", "name": "demo-dev-sweep", "description": "Sweeps",
"role_name": "demo-dev-sweep", "role_path": "/rdk/demo/dev/", "role_boundary_name": "demo-dev-rdk-boundary", "errors_alarm_name": "demo-dev-sweep-errors",
"schedule_names": {"nightly": "demo-dev-sweep-nightly", "jobs": "demo-dev-sweep-jobs"},
"inputs": {"nightly": "{\"due_at\":\"<aws.scheduler.scheduled-time>\"}", "jobs": "{\"at\":\"<aws.scheduler.scheduled-time>\",\"cost\":\"$${x} & %%{y}\"}"}, `
		three    = `"expression": "cron(30 3 * * ? *)", "time_zone": "Pacific/Auckland", `
		four     = `"expression": "cron(0 4 * * ? *)", "time_zone": "Pacific/Auckland", `
		bare     = `"function_arns": {"nightly": "arn:aws:lambda:ap-southeast-2:123456789012:function:demo-dev-nightly"}`
		function = `"function_arns": {"nightly": "arn:aws:lambda:ap-southeast-2:123456789012:function:demo-dev-nightly:live"}`
		queue    = `"queue_arns": {"jobs": "arn:aws:sqs:ap-southeast-2:123456789012:demo-dev-jobs"}`
	)
	for i, s := range []struct {
		name, module string
		calls        []string // sorted
		summary      string
	}{
		{"new", sweep + three + queue + `}},`, []string{"CreateRole", "CreateSchedule demo-dev-sweep-jobs", "CreateScheduleGroup demo-dev-sweep", "PutMetricAlarm", "PutRolePolicy"}, "5 added, 0 changed, 0 destroyed"},
		{"a function too", sweep + three + queue + `, ` + bare + `}},`, []string{"CreateSchedule demo-dev-sweep-nightly", "PutRolePolicy"}, "1 added, 1 changed, 0 destroyed"},
		// It has live as well, before its schedule asks for that.
		{"the function gets versions", sweep + three + queue + `, ` + function + `}},`, []string{"PutRolePolicy", "UpdateSchedule demo-dev-sweep-nightly"}, "0 added, 2 changed, 0 destroyed"},
		{"another time", sweep + four + queue + `, ` + function + `}},`, []string{"UpdateSchedule demo-dev-sweep-jobs", "UpdateSchedule demo-dev-sweep-nightly"}, "0 added, 2 changed, 0 destroyed"},
		{"switched off", sweep + four + queue + `, ` + function + `, "enabled": false}},`, []string{"UpdateSchedule demo-dev-sweep-jobs", "UpdateSchedule demo-dev-sweep-nightly"}, "0 added, 2 changed, 0 destroyed"},
		{"no function again", sweep + four + queue + `, "enabled": false}},`, []string{"DeleteSchedule demo-dev-sweep-nightly", "PutRolePolicy"}, "0 added, 1 changed, 1 destroyed"},
		{"gone", "", []string{"DeleteAlarms", "DeleteRole", "DeleteRolePolicy", "DeleteSchedule demo-dev-sweep-jobs", "DeleteScheduleGroup demo-dev-sweep"}, "0 added, 0 changed, 5 destroyed"},
	} {
		writeFiles(t, dir, map[string]string{"main.tf.json": `{"terraform":{"required_providers":{"aws":{"source":"hashicorp/aws","version":"6.75.0"}}},` + s.module + `
"provider":{"aws":{"region":"ap-southeast-2","access_key":"none","secret_key":"none","skip_credentials_validation":true,"skip_metadata_api_check":true,"max_retries":1}}}`})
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
		slices.Sort(calls)
		if diff := cmp.Diff(s.calls, calls); diff != "" || !strings.Contains(out, s.summary) {
			t.Errorf("%s: want %s\n%s\n%s", s.name, s.summary, out, diff)
		}
		if out, err := terraformAt(server.URL, tf, dir, "plan", "-input=false", "-no-color", "-detailed-exitcode"); err != nil {
			t.Errorf("%s: there is still something to change: %v\n%s", s.name, err, out)
		}
		switch s.name {
		case "new":
			got := fake.schedules["demo-dev-sweep/demo-dev-sweep-jobs"]
			delete(got, "ClientToken")
			want := jsonMap{
				"GroupName": "demo-dev-sweep", "Description": "Sweeps", "State": "ENABLED", "FlexibleTimeWindow": jsonMap{"Mode": "OFF"},
				"ScheduleExpression": "cron(30 3 * * ? *)", "ScheduleExpressionTimezone": "Pacific/Auckland",
				"Target": jsonMap{
					"Arn": "arn:aws:sqs:ap-southeast-2:123456789012:demo-dev-jobs", "RoleArn": "arn:aws:iam::123456789012:role/rdk/demo/dev/demo-dev-sweep",
					"Input":       `{"at":"<aws.scheduler.scheduled-time>","cost":"${x} & %{y}"}`,
					"RetryPolicy": jsonMap{"MaximumEventAgeInSeconds": 86400.0, "MaximumRetryAttempts": 185.0},
				},
			}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("AWS is sent another schedule: %s", diff)
			}
			if tags := fake.groups["demo-dev-sweep"]; tags["Purpose"] != "Sweeps" {
				t.Errorf("the group is made with the tags %v", tags)
			}
			if trust := fake.roles["demo-dev-sweep"].Get("AssumeRolePolicyDocument"); !strings.Contains(trust, `"`+fakeGroupARN+`demo-dev-sweep"`) || !strings.Contains(trust, `"aws:SourceAccount"`) || !strings.Contains(trust, `"scheduler.amazonaws.com"`) {
				t.Errorf("the role trusts %s", trust)
			}
		case "switched off":
			for name, s := range fake.schedules {
				if s["State"] != "DISABLED" {
					t.Errorf("%s is %v", name, s["State"])
				}
			}
		}
	}
	var got []string
	for a := range fake.used {
		if strings.HasPrefix(a, "scheduler:") {
			got = append(got, a)
		}
	}
	slices.Sort(got)
	want := []string{"scheduler:CreateSchedule", "scheduler:CreateScheduleGroup", "scheduler:DeleteSchedule", "scheduler:DeleteScheduleGroup", "scheduler:GetSchedule", "scheduler:GetScheduleGroup", "scheduler:ListTagsForResource", "scheduler:UpdateSchedule"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("the actions that it takes, which internal/bootstrap allows: %s", diff)
	}
}
