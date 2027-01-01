package main

import (
	"encoding/json"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/kind/dynamodbtable"
	"github.com/jarrod-lowe/rdk/internal/kind/queue"
	"github.com/jarrod-lowe/rdk/internal/kind/s3bucket"
	"github.com/jarrod-lowe/rdk/internal/kind/stepfunction"
	"github.com/jarrod-lowe/rdk/internal/kind/vectorbucket"
)

// stepFunctionTest is a test of the stepfunction module. The provider is mocked. The documents are read from the
// module's own data sources, as the mock makes no policy of them.
func stepFunctionTest(variables, asserts string) string {
	return `
mock_provider "aws" {
  mock_data "aws_partition" {
    defaults = { partition = "aws-cn" }
  }
  mock_data "aws_region" {
    defaults = { region = "cn-north-1" }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  mock_data "aws_iam_policy_document" {
    defaults = { json = "{}" }
  }
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws-cn:iam::123456789012:role/rdk/demo/dev/demo-dev-close" }
  }
  mock_resource "aws_sfn_state_machine" {
    defaults = { arn = "arn:aws-cn:states:cn-north-1:123456789012:stateMachine:demo-dev-close" }
  }
  mock_resource "aws_cloudwatch_log_group" {
    defaults = { arn = "arn:aws-cn:logs:cn-north-1:123456789012:log-group:/demo/dev/close" }
  }
}

variables {
  name               = "demo-dev-close"
  description        = "Closes, for good!"
  function_arns      = { erase = "arn:aws-cn:lambda:cn-north-1:123456789012:function:demo-dev-erase:live", ask = "arn:aws-cn:lambda:cn-north-1:123456789012:function:demo-dev-ask:live" }
  definition = {
    StartAt = "Ask"
    States = {
      Ask   = { Type = "Task", Resource = "arn:@rdk-partition@:states:::lambda:invoke.waitForTaskToken", Retry = "@rdk-retry@waiting:ask@", Next = "Erase" }
      Erase = { Type = "Task", Resource = "b", Retry = "@rdk-retry@erase@", Next = "Own" }
      Own   = { Type = "Task", Resource = "c \"quoted\" $${x} @", Retry = [{ ErrorEquals = ["States.ALL"] }], End = true }
    }
  }
  project            = "demo"
  role_name          = "demo-dev-close"
  role_path          = "/rdk/demo/dev/"
  role_boundary_name = "demo-dev-rdk-boundary"
  log_group_name     = "/demo/dev/close"
  failed_alarm_name  = "demo-dev-close-failed"
  alarm_topic        = "arn:aws-cn:sns:cn-north-1:123456789012:on-call"
}

run "step_function" {
  variables {
    ` + variables + `
  }
` + asserts + `
}
`
}

const states = `jsondecode(aws_sfn_state_machine.this.definition).States`

var stepFunctionModuleTests = map[string]string{
	"standard.tftest.hcl": stepFunctionTest("", `
  assert {
    condition     = aws_sfn_state_machine.this.name == "demo-dev-close" && aws_sfn_state_machine.this.type == "STANDARD" && aws_sfn_state_machine.this.tags == tomap({ Purpose = "Closes for good" }) && aws_sfn_state_machine.this.role_arn == aws_iam_role.this.arn
    error_message = "the step function does not have its name, type, tag and role"
  }
  assert {
    condition     = length(aws_sfn_state_machine.this.logging_configuration) == 0 && length(aws_cloudwatch_log_group.this) == 0
    error_message = "a standard step function writes a log"
  }
  assert {
    condition     = [for r in `+states+`.Erase.Retry : [r.ErrorEquals[0], r.IntervalSeconds, r.MaxAttempts, r.BackoffRate, try(r.MaxDelaySeconds, 0)]] == [["Lambda.AWSLambdaException", 2, 6, 2, 0], ["States.ALL", 60, 4, 4, 3600]]
    error_message = "a step does not have rdk's retries: 6 from 2 seconds if AWS was unavailable, and else after 1, 4, 16 and 60 minutes"
  }
  assert {
    condition     = `+states+`.Ask.Retry[0] == { ErrorEquals = ["States.HeartbeatTimeout", "States.Timeout"], MaxAttempts = 0 } && slice(`+states+`.Ask.Retry, 1, 3) == `+states+`.Erase.Retry
    error_message = "a step that waits asks again after its time ran out"
  }
  assert {
    condition     = `+states+`.Ask.Resource == "arn:aws-cn:states:::lambda:invoke.waitForTaskToken"
    error_message = "a step's ARN is not one of this partition"
  }
  assert {
    condition     = `+states+`.Own == { Type = "Task", Resource = "c \"quoted\" $${x} @", Retry = [{ ErrorEquals = ["States.ALL"] }], End = true } && `+states+`.Erase.Next == "Own"
    error_message = "the rest of the steps has changed"
  }
  assert {
    condition     = aws_iam_role.this.name == "demo-dev-close" && aws_iam_role.this.path == "/rdk/demo/dev/" && aws_iam_role.this.permissions_boundary == "arn:aws-cn:iam::123456789012:policy/demo-dev-rdk-boundary"
    error_message = "the role is not one of this environment's"
  }
  assert {
    condition     = one(one(data.aws_iam_policy_document.assume_role.statement).principals).identifiers == toset(["states.amazonaws.com"]) && { for c in one(data.aws_iam_policy_document.assume_role.statement).condition : "${c.test} ${c.variable}" => one(c.values) } == { "StringEquals aws:SourceAccount" = "123456789012", "ArnLike aws:SourceArn" = aws_sfn_state_machine.this.arn }
    error_message = "something besides this step function can use the role"
  }
  assert {
    condition     = one(data.aws_iam_policy_document.steps.statement).actions == toset(["lambda:InvokeFunction"]) && one(data.aws_iam_policy_document.steps.statement).resources == toset(flatten([for arn in values(var.function_arns) : [arn, trimsuffix(arn, ":live")]]))
    error_message = "the steps may do something else than call their functions"
  }
  assert {
    condition     = output.arn_by_name == aws_sfn_state_machine.this.arn
    error_message = "the ARN that is made of the name is another one"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.failed.alarm_name == "demo-dev-close-failed" && toset([for q in aws_cloudwatch_metric_alarm.failed.metric_query : one(q.metric).metric_name if length(q.metric) > 0]) == toset(["ExecutionsFailed", "ExecutionsTimedOut"]) && alltrue([for q in aws_cloudwatch_metric_alarm.failed.metric_query : one(q.metric).dimensions == tomap({ StateMachineArn = aws_sfn_state_machine.this.arn }) && one(q.metric).period == 300 if length(q.metric) > 0])
    error_message = "the alarm is about something else"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.failed.threshold == 1 && aws_cloudwatch_metric_alarm.failed.evaluation_periods == 1 && aws_cloudwatch_metric_alarm.failed.comparison_operator == "GreaterThanOrEqualToThreshold" && aws_cloudwatch_metric_alarm.failed.treat_missing_data == "notBreaching" && aws_cloudwatch_metric_alarm.failed.actions_enabled && aws_cloudwatch_metric_alarm.failed.alarm_actions == toset([var.alarm_topic]) && aws_cloudwatch_metric_alarm.failed.ok_actions == toset([var.alarm_topic])
    error_message = "the alarm does not go off, and send, at one failed job in 5 minutes"
  }
  assert {
    condition     = strcontains(aws_cloudwatch_metric_alarm.failed.alarm_description, "Within 5 minutes, a job of the step function demo-dev-close failed") && strcontains(aws_cloudwatch_metric_alarm.failed.alarm_description, "redrive")
    error_message = "the description does not say what is wrong and what to do"
  }
`),
	"express.tftest.hcl": stepFunctionTest(`
    type                = "express"
    deletion_protection = false
    retries             = { erase = { first_wait_seconds = 5, more_tries = 1, longest_wait_seconds = 5 } }
    alarm_topic         = ""
    logs                = { keep_days = 7, classification = "internal", encryption_key_arn = "arn:aws-cn:kms:cn-north-1:123456789012:key/a" }
    alarm               = { failed = 5, send = false }`, `
  assert {
    condition     = aws_sfn_state_machine.this.type == "EXPRESS" && aws_sfn_state_machine.this.tags == tomap({ Purpose = "Closes for good", "rdk:deletable" = "true" })
    error_message = "the step function is not one of the type express that can be deleted"
  }
  assert {
    condition     = { for c in one(data.aws_iam_policy_document.assume_role.statement).condition : "${c.test} ${c.variable}" => one(c.values) } == { "StringEquals aws:SourceAccount" = "123456789012", "ArnLike aws:SourceArn" = "arn:aws-cn:states:cn-north-1:123456789012:stateMachine:*" }
    error_message = "AWS cannot use the role for an express job, or more than a step function of this account and Region can"
  }
  assert {
    condition     = one(aws_sfn_state_machine.this.logging_configuration).level == "ERROR" && !one(aws_sfn_state_machine.this.logging_configuration).include_execution_data && one(aws_sfn_state_machine.this.logging_configuration).log_destination == "arn:aws-cn:logs:cn-north-1:123456789012:log-group:/demo/dev/close:*" && one(aws_cloudwatch_log_group.this).name == "/demo/dev/close" && one(aws_cloudwatch_log_group.this).retention_in_days == 7 && one(aws_cloudwatch_log_group.this).kms_key_id == var.logs.encryption_key_arn && one(aws_cloudwatch_log_group.this).tags == tomap({ "rdk:classification" = "internal" })
    error_message = "errors are not in the log, or with what a job was given, or the log's settings are not used"
  }
  assert {
    condition     = [for r in `+states+`.Erase.Retry : [r.ErrorEquals[0], r.IntervalSeconds, r.MaxAttempts, r.BackoffRate]] == [["Lambda.AWSLambdaException", 1, 3, 2], ["States.ALL", 5, 1, 1]] && [for r in `+states+`.Ask.Retry : try([r.IntervalSeconds, r.MaxAttempts, r.MaxDelaySeconds], [])][2] == [1, 3, 60]
    error_message = "the retries are not the policy's, or rdk's for express"
  }
  assert {
    condition     = length(data.aws_iam_policy_document.steps.statement) == 2 && alltrue([for a in data.aws_iam_policy_document.steps.statement[1].actions : startswith(a, "logs:")]) && !contains(data.aws_iam_policy_document.steps.statement[1].actions, "logs:GetLogEvents")
    error_message = "the role cannot have its errors written, or can do more"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.failed.threshold == 5 && !aws_cloudwatch_metric_alarm.failed.actions_enabled && length(coalesce(aws_cloudwatch_metric_alarm.failed.alarm_actions, [])) == 0 && strcontains(aws_cloudwatch_metric_alarm.failed.alarm_description, "5 jobs or more") && strcontains(aws_cloudwatch_metric_alarm.failed.alarm_description, "/demo/dev/close")
    error_message = "the alarm's settings are not used"
  }
`),
	"no-functions.tftest.hcl": stepFunctionTest(`
    function_arns = {}
    definition    = { StartAt = "Done", States = { Done = { Type = "Succeed" } } }`, `
  assert {
    condition     = length(aws_iam_role_policy.steps) + length(aws_iam_role_policy.access) + length(aws_iam_role_policy.extra) == 0 && jsondecode(aws_sfn_state_machine.this.definition) == var.definition
    error_message = "steps that call nothing need a policy, or are others"
  }
`),
	// The use of a store's key (DD-84) beside the limit on Regions (DD-78). KMS is asked in the store's Region, which is the
	// step function's own, so the denial must always leave that out, and must not stop at the service that asks.
	"keys-and-regions.tftest.hcl": stepFunctionTest(`
    function_arns     = {}
    regions           = ["eu-west-1"]
    policy_statements = [{ effect = "Allow", actions = ["kms:Decrypt"], resources = ["arn:key", "arn:old"], conditions = [{ test = "StringLike", variable = "kms:ViaService", values = ["s3.*.amazonaws.com"] }] }]
    definition        = { StartAt = "Done", States = { Done = { Type = "Succeed" } } }`, `
  assert {
    condition     = one(data.aws_iam_policy_document.steps.statement).actions == toset(["kms:Decrypt"]) && one(data.aws_iam_policy_document.steps.statement).resources == toset(["arn:key", "arn:old"]) && one(one(data.aws_iam_policy_document.steps.statement).condition).variable == "kms:ViaService"
    error_message = "the role may not use the keys, or not only through the store"
  }
  assert {
    condition     = jsondecode(aws_iam_role_policy.regions[0].policy).Statement[0].Condition == { StringNotEquals = { "aws:RequestedRegion" = ["cn-north-1", "eu-west-1"] } }
    error_message = "the limit on Regions denies a key of the step function's own Region, or has another condition"
  }
`),
	"connections.tftest.hcl": stepFunctionTest(`
    function_arns     = {}
    retries           = { direct_steps = { first_wait_seconds = 5 } }
    connection_values = { "notes/table_name" = "demo-dev-notes", "core/url" = "https://abc.execute-api.cn-north-1.amazonaws.com.cn", "news/topic" = "a \"quoted\" \\ topic", "odd/value" = "@rdk-value@notes/table_name@ @rdk-project@ @rdk-" }
    policy_statements = [{ effect = "Allow", actions = ["dynamodb:PutItem"], resources = ["arn:table"], conditions = [{ test = "Null", variable = "dynamodb:LeadingKeys", values = ["false"] }] }]
    extra_permissions = "{\"Resource\":\"arn:@rdk-partition@:sns:::@rdk-project@-dev-x\",\"Like\":\"*@rdk-value@@project@\"}"
    access_policies   = { news = "{\"Statement\":[]}" }
    definition = {
      StartAt = "Put"
      States = {
        Put  = { Type = "Task", Resource = "arn:@rdk-partition@:states:::dynamodb:putItem", Arguments = { TableName = "@rdk-value@notes/table_name@", Item = { "a@b" = "x" } }, Next = "Call" }
        Call = { Type = "Task", Resource = "b", Arguments = { ApiEndpoint = "@rdk-host@core/url@" }, Retry = [{ ErrorEquals = ["x"], MaxAttempts = 0 }, "@rdk-retry@direct_steps@"], Next = "Tell" }
        Tell = { Type = "Task", Resource = "c", Arguments = { TopicArn = "@rdk-value@news/topic@", Message = "to @rdk-value@news/topic@ and @rdk-value@notes/table_name@.", From = "@rdk-project@ in @rdk-partition@", Odd = "@rdk-value@odd/value@", "@rdk-value@@key" = "team@rdk-value@@example.com @rdk-value@@project@ @rdk-value@@retry@x@ @rdk-value@@value@notes/table_name@" }, End = true }
      }
    }`, `
  assert {
    condition     = `+states+`.Put.Arguments == { TableName = "demo-dev-notes", Item = { "a@b" = "x" } } && `+states+`.Put.Resource == "arn:aws-cn:states:::dynamodb:putItem"
    error_message = "the table's name is not in the step, or something else has changed"
  }
  assert {
    condition     = `+states+`.Call.Arguments.ApiEndpoint == "abc.execute-api.cn-north-1.amazonaws.com.cn"
    error_message = "the API's host is not in the step"
  }
  assert {
    condition     = `+states+`.Call.Retry == [{ ErrorEquals = ["x"], MaxAttempts = 0 }, { ErrorEquals = ["States.ALL"], IntervalSeconds = 5, MaxAttempts = 4, BackoffRate = 4, MaxDelaySeconds = 3600 }]
    error_message = "a step that calls no function does not have the policy's waits after its own entries"
  }
  assert {
    condition     = `+states+`.Tell.Arguments == { TopicArn = "a \"quoted\" \\ topic", Message = "to a \"quoted\" \\ topic and demo-dev-notes.", From = "demo in aws-cn", Odd = "@rdk-value@notes/table_name@ @rdk-project@ @rdk-", "@rdk-key" = "team@rdk-example.com @rdk-project@ @rdk-retry@x@ @rdk-value@notes/table_name@" }
    error_message = "a value in a longer text, or one with signs, is not right, or something is put in the place of the author's own text"
  }
  assert {
    condition     = one(aws_iam_role_policy.steps).name == "steps-demo-dev-close" && one(data.aws_iam_policy_document.steps.statement).actions == toset(["dynamodb:PutItem"]) && one(one(data.aws_iam_policy_document.steps.statement).condition).variable == "dynamodb:LeadingKeys"
    error_message = "the role may do something else with the table"
  }
  assert {
    condition     = { for k, p in aws_iam_role_policy.access : p.name => p.policy } == { access-news = "{\"Statement\":[]}" }
    error_message = "the role does not have the module's policy"
  }
  assert {
    condition     = one(aws_iam_role_policy.extra).name == "extra-demo-dev-close" && one(aws_iam_role_policy.extra).policy == "{\"Resource\":\"arn:aws-cn:sns:::demo-dev-x\",\"Like\":\"*@rdk-project@\"}"
    error_message = "the role does not have the extra permissions, for this partition and project"
  }
`),
}

// What a step function that gets events has besides: the role that starts it, and what it needs to keep what did not start.
func init() {
	const names = `{ role = "r", undelivered = "demo-dev-close-undelivered", undelivered_alarm = "u", unrecorded_alarm = "n", "news/0" = "demo-dev-close-news-0" }`
	stepFunctionModuleTests["events.tftest.hcl"] = stepFunctionTest(`
    events        = { "news/0" = { bus = "arn:aws-cn:events:cn-north-1:123456789012:event-busv2/demo-dev-news/1", names = "n", data = "d" } }
    event_names   = `+names+`
    event_retries = { "news/0" = { keep_trying_minutes = 60 } }
    subscribers   = { "news/0" = "arn:aws-cn:events:cn-north-1:123456789012:subscriber/demo-dev-close-news-0/2" }
    listeners     = { news = "arn:last" }
    alarm         = { undelivered = 3, unrecorded = 4, send = true }`, `
  override_resource {
    target = aws_sqs_queue.undelivered
    values = { arn = "arn:aws-cn:sqs:cn-north-1:123456789012:demo-dev-close-undelivered" }
  }
  assert {
    condition     = [for s in data.aws_iam_policy_document.delivery[0].statement : [one(s.actions), one(s.resources)]] == [["states:StartExecution", "arn:aws-cn:states:cn-north-1:123456789012:stateMachine:demo-dev-close"], ["sqs:SendMessage", "arn:aws-cn:sqs:cn-north-1:123456789012:demo-dev-close-undelivered"]]
    error_message = "the role that starts jobs can do something else"
  }
  assert {
    condition     = aws_iam_role.delivery[0].permissions_boundary == aws_iam_role.this.permissions_boundary && aws_iam_role.delivery[0].path == "/rdk/demo/dev/" && toset(flatten([for c in one(data.aws_iam_policy_document.delivery_trust[0].statement).condition : c.values])) == toset(["123456789012", "arn:aws-cn:events:cn-north-1:123456789012:subscriber/demo-dev-close-news-0/*", "arn:aws-cn:events:cn-north-1:123456789012:subscriber/demo-dev-close-replay/*"])
    error_message = "something besides the subscribers can use the role"
  }
  assert {
    condition     = output.subscriptions["news/0"] == { sort = "step_function", target = output.arn_by_name, name = "demo-dev-close-news-0", bus = var.events["news/0"].bus, names = "n", data = "d", undelivered = aws_sqs_queue.undelivered[0].arn, role = aws_iam_role.delivery[0].arn, keep_trying_minutes = 60 }
    error_message = "the subscriber is another one"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.undelivered[0].threshold == 3 && aws_cloudwatch_metric_alarm.unrecorded[0].threshold == 4 && strcontains(aws_cloudwatch_metric_alarm.undelivered[0].alarm_description, "3 events or more did not reach the step function demo-dev-close") && length(output.dashboard.alarms) == 3 && one(output.dashboard.lines.queue_set_aside).dimensions.QueueName == "demo-dev-close-undelivered"
    error_message = "the alarms are not as the policy says, or not on the dashboard"
  }
`)
	const starters = `
    starters    = { "0" = { rule = "default/closed" }, "1" = { rule = "mail/closed-$${region}" }, "2" = { role = "arn:$${partition}:iam::$${account}:role/teams/billing" }, "3" = { role = "arn:aws:iam::210987654321:role/x" } }
    event_names = { "starter/0" = "a", "starter/1" = "b", "starter/2" = "c", "starter/3" = "d" }`
	stepFunctionModuleTests["starters.tftest.hcl"] = stepFunctionTest(starters, `
  assert {
    condition     = { for k, d in data.aws_iam_policy_document.starter_trust : k => concat([one(one(d.statement).principals).type, one(one(one(d.statement).principals).identifiers)], sort([for c in one(d.statement).condition : "${c.test} ${c.variable} ${one(c.values)}"])) } == {
      a = ["Service", "events.amazonaws.com", "StringEquals aws:SourceAccount 123456789012", "StringEquals aws:SourceArn arn:aws-cn:events:cn-north-1:123456789012:rule/closed"]
      b = ["Service", "events.amazonaws.com", "StringEquals aws:SourceAccount 123456789012", "StringEquals aws:SourceArn arn:aws-cn:events:cn-north-1:123456789012:rule/mail/closed-cn-north-1"]
      c = ["AWS", "arn:aws-cn:iam::123456789012:role/teams/billing"]
      d = ["AWS", "arn:aws:iam::210987654321:role/x"]
    }
    error_message = "something besides the one rule or role can use a role, or that one cannot"
  }
  assert {
    condition     = alltrue([for k, r in aws_iam_role.starter : r.name == k && r.path == "/rdk/demo/dev/" && r.permissions_boundary == aws_iam_role.this.permissions_boundary && aws_iam_role_policy.starter[k].role == k])
    error_message = "a role is not one of this environment's"
  }
  assert {
    condition     = alltrue([for d in data.aws_iam_policy_document.starter : one(d.statement).actions == toset(["states:StartExecution"]) && one(d.statement).resources == toset([output.arn_by_name])])
    error_message = "a role can do something else than start a job of this step function"
  }
`)
	stepFunctionModuleTests["starters-express.tftest.hcl"] = stepFunctionTest(starters+`
    type = "express"`, `
  assert {
    condition     = [for d in data.aws_iam_policy_document.starter : length(one(d.statement).actions)] == [1, 1, 2, 2] && contains(one(data.aws_iam_policy_document.starter["c"].statement).actions, "states:StartSyncExecution")
    error_message = "only a role can start a short job and wait for its result"
  }
`)
	stepFunctionModuleTests["no-events.tftest.hcl"] = stepFunctionTest("", `
  assert {
    condition     = length(aws_iam_role.delivery) + length(aws_sqs_queue.undelivered) + length(aws_cloudwatch_metric_alarm.undelivered) + length(aws_cloudwatch_metric_alarm.unrecorded) + length(output.subscriptions) == 0 && length(output.dashboard.alarms) == 1
    error_message = "a step function without events has something for them"
  }
`)
}

func TestStepFunctionModule(t *testing.T) {
	t.Parallel()
	testModule(t, stepfunction.New().ModuleFS(), stepFunctionModuleTests)
}

// fakeStepFunctions keeps step functions in memory, beside roles, alarms and a log group. As AWS does, it takes
// one only for a role that is there.
type fakeStepFunctions struct {
	fakeSchedules
	machines map[string]jsonMap // by name
	logs     map[string]bool
}

const fakeMachineARN = "arn:aws:states:ap-southeast-2:123456789012:stateMachine:"

func (f *fakeStepFunctions) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	service, action, _ := strings.Cut(r.Header.Get("X-Amz-Target"), ".")
	if action == "" {
		f.fakeSchedules.ServeHTTP(w, r)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var in jsonMap
	body, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(body, &in)
	answer := f.logGroups
	if service == "AWSStepFunctions" {
		answer = f.states
	}
	status, out := answer(action, in)
	w.Header().Set("Content-Type", "application/x-amz-json-1.0")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(out)
}

func (f *fakeStepFunctions) states(action string, in jsonMap) (int, any) {
	arn, _ := in["stateMachineArn"].(string)
	if arn == "" {
		arn, _ = in["resourceArn"].(string)
	}
	name := strings.TrimPrefix(arn, fakeMachineARN)
	m := f.machines[name]
	note := func() { f.note("states", action, name) }
	switch action {
	case "ValidateStateMachineDefinition":
		f.used["states:"+action] = true
		return http.StatusOK, jsonMap{"result": "OK", "diagnostics": []any{}}
	case "CreateStateMachine":
		name = in["name"].(string)
		note()
		role := in["roleArn"].(string)
		if f.roles[role[strings.LastIndexByte(role, '/')+1:]] == nil {
			return http.StatusBadRequest, jsonMap{"__type": "InvalidArn"}
		}
		f.machines[name] = in
		return http.StatusOK, jsonMap{"stateMachineArn": fakeMachineARN + name, "creationDate": 1700000000}
	}
	if m == nil {
		return http.StatusBadRequest, jsonMap{"__type": "StateMachineDoesNotExist"}
	}
	switch action {
	case "DescribeStateMachine":
		note()
		out := maps.Clone(m)
		delete(out, "tags")
		out["stateMachineArn"], out["status"], out["creationDate"] = arn, "ACTIVE", 1700000000
		return http.StatusOK, out
	case "ListTagsForResource":
		note()
		return http.StatusOK, jsonMap{"tags": m["tags"]}
	case "ListStateMachineVersions":
		note()
		return http.StatusOK, jsonMap{"stateMachineVersions": []any{}}
	case "UpdateStateMachine":
		note()
		maps.Copy(m, in)
		return http.StatusOK, jsonMap{"updateDate": 1700000000}
	case "TagResource":
		note()
		have := m["tags"].([]any)
		m["tags"] = append(have, in["tags"].([]any)...)
		return http.StatusOK, jsonMap{}
	case "DeleteStateMachine":
		note()
		delete(f.machines, name)
		return http.StatusOK, jsonMap{}
	}
	f.other = append(f.other, "states "+action)
	return http.StatusBadRequest, jsonMap{"__type": "InvalidAction"}
}

func (f *fakeStepFunctions) logGroups(action string, in jsonMap) (int, any) {
	f.note("logs", action, "")
	name, _ := in["logGroupName"].(string)
	switch action {
	case "CreateLogGroup":
		f.logs[name] = true
	case "DeleteLogGroup":
		delete(f.logs, name)
	case "DescribeLogGroups":
		groups := []any{}
		for name := range f.logs {
			groups = append(groups, jsonMap{"logGroupName": name, "retentionInDays": 30, "logGroupClass": "STANDARD", "arn": "arn:aws:logs:ap-southeast-2:123456789012:log-group:" + name + ":*"})
		}
		return http.StatusOK, jsonMap{"logGroups": groups}
	case "ListTagsForResource":
		return http.StatusOK, jsonMap{"tags": jsonMap{}}
	case "PutRetentionPolicy":
	default:
		f.other = append(f.other, "logs "+action)
	}
	return http.StatusOK, jsonMap{}
}

// AWS checks the steps in the first plan only if all in them is known there, and so are the names and the address of
// what rdk makes beside the step function.
func TestTheStepsAreKnownInTheFirstPlan(t *testing.T) {
	t.Parallel()
	tf, dir := terraformBinary(t), t.TempDir()
	fake := &fakeStepFunctions{fakeSchedules: fakeSchedules{roles: map[string]url.Values{}, policies: map[string]string{}, alarms: fakeAlarms{}, used: map[string]bool{}}, machines: map[string]jsonMap{}, logs: map[string]bool{}}
	server := httptest.NewServer(fake)
	defer server.Close()
	for name, k := range map[string]interface{ ModuleFS() fs.FS }{"stepfunction": stepfunction.New(), "table": dynamodbtable.New(), "bucket": s3bucket.New(), "vectors": vectorbucket.New(), "queue": queue.New()} {
		if err := os.CopyFS(filepath.Join(dir, name), k.ModuleFS()); err != nil {
			t.Fatal(err)
		}
	}
	writeFiles(t, dir, map[string]string{"pin.tf.json": pinnedProvider, "main.tf": `
provider "aws" {
  region                      = "ap-southeast-2"
  access_key                  = "none"
  secret_key                  = "none"
  skip_credentials_validation = true
  skip_metadata_api_check     = true
  max_retries                 = 1
}

module "table" {
  source      = "./table"
  name        = "demo-dev-table"
  description = "d"
  partition_key = "id"
  sort_key      = "at"
  expiry        = "expires"
}

module "bucket" {
  source      = "./bucket"
  name        = "demo-dev-bucket"
  description = "d"
  account_local = false
}

module "vectors" {
  source      = "./vectors"
  name        = "demo-dev-vectors"
  description = "d"
}

module "queue" {
  source      = "./queue"
  name        = "demo-dev-queue"
  description = "d"
  set_aside_name       = "demo-dev-queue-set-aside"
  set_aside_alarm_name = "a"
  waiting_alarm_name   = "b"
  stopped_alarm_name   = "c"
}

module "job" {
  source             = "./stepfunction"
  name               = "demo-dev-close"
  description        = "Closes"
  project            = "demo"
  role_name          = "demo-dev-close"
  role_path          = "/rdk/demo/dev/"
  role_boundary_name = "demo-dev-rdk-boundary"
  failed_alarm_name  = "demo-dev-close-failed"
  log_group_name     = "/demo/dev/close"
  connection_values = {
    table = module.table.name, table_arn = module.table.arn, bucket = module.bucket.name, vectors = module.vectors.name, queue = module.queue.url_by_name
  }
  definition = {
    StartAt = "A"
    States  = { A = { Type = "Pass", Output = [for k in ["table", "bucket", "vectors", "queue"] : "@rdk-value@${k}@"], End = true } }
  }
}
`})
	initTerraform(t, tf, dir)
	out, err := terraformAt(server.URL, tf, dir, "plan", "-input=false", "-no-color")
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if err != nil || !fake.used["states:ValidateStateMachineDefinition"] || !strings.Contains(out, "https://sqs.ap-southeast-2.amazonaws.com/123456789012/demo-dev-queue") {
		t.Errorf("AWS does not check the steps in the first plan: %v\n%s", err, out)
	}
}

// What only the real provider can show: what AWS is sent, in which order things come and go, that nothing is
// left to change after an apply, that AWS checks the steps before anything is made, and which actions the deploy
// roles need.
func TestAStepFunctionThroughItsChanges(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	fake := &fakeStepFunctions{fakeSchedules: fakeSchedules{roles: map[string]url.Values{}, policies: map[string]string{}, alarms: fakeAlarms{}, used: map[string]bool{}}, machines: map[string]jsonMap{}, logs: map[string]bool{}}
	server := httptest.NewServer(fake)
	defer server.Close()
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "stepfunction"), stepfunction.New().ModuleFS()); err != nil {
		t.Fatal(err)
	}
	const (
		module = `"module":{"job":{"source": "./stepfunction", "name": "demo-dev-close", "description": "Closes", "project": "demo",
"role_name": "demo-dev-close", "role_path": "/rdk/demo/dev/", "role_boundary_name": "demo-dev-rdk-boundary", "failed_alarm_name": "demo-dev-close-failed", "log_group_name": "/demo/dev/close",
"function_arns": {"erase": "arn:aws:lambda:ap-southeast-2:123456789012:function:demo-dev-erase:live"}`
		steps = `, "definition": {"StartAt": "Erase", "States": {"Erase": {"Type": "Task", "Resource": "arn:@rdk-partition@:states:::lambda:invoke", "Comment": "$${x} & %%{y}", "Retry": "@rdk-retry@erase@", "End": true}}}`
	)
	other := strings.Replace(steps, "%%{y}", "z", 1)
	// The same two, in either order, have the same names.
	const (
		starters = `, "starters": {"0": {"rule": "mail/closed"}, "1": {"role": "arn:$${partition}:iam::$${account}:role/billing"}}, "event_names": {"starter/0": "demo-dev-close-starter-a", "starter/1": "demo-dev-close-starter-b"}`
		turned   = `, "starters": {"1": {"rule": "mail/closed"}, "0": {"role": "arn:$${partition}:iam::$${account}:role/billing"}}, "event_names": {"starter/1": "demo-dev-close-starter-a", "starter/0": "demo-dev-close-starter-b"}`
	)
	for i, s := range []struct {
		name, module string
		calls        []string // sorted
		summary      string
	}{
		{"new", module + steps + `}},`, []string{"CreateRole", "CreateStateMachine demo-dev-close", "PutMetricAlarm", "PutRolePolicy"}, "4 added, 0 changed, 0 destroyed"},
		{"another step", module + other + `}},`, []string{"UpdateStateMachine demo-dev-close"}, "0 added, 1 changed, 0 destroyed"},
		{"starters", module + other + starters + `}},`, []string{"CreateRole", "CreateRole", "PutRolePolicy", "PutRolePolicy"}, "4 added, 0 changed, 0 destroyed"},
		{"starters in another order", module + other + turned + `}},`, nil, "0 added, 0 changed, 0 destroyed"},
		{"no starters", module + other + `}},`, []string{"DeleteRole", "DeleteRole", "DeleteRolePolicy", "DeleteRolePolicy"}, "0 added, 0 changed, 4 destroyed"},
		{"may be deleted", module + other + `, "deletion_protection": false}},`, []string{"TagResource demo-dev-close"}, "0 added, 1 changed, 0 destroyed"},
		{"express", module + other + `, "deletion_protection": false, "type": "express"}},`,
			[]string{"CreateLogGroup", "CreateStateMachine demo-dev-close", "DeleteStateMachine demo-dev-close", "PutMetricAlarm", "PutRetentionPolicy", "PutRolePolicy", "UpdateAssumeRolePolicy"}, "2 added, 3 changed, 1 destroyed"},
		{"gone", "", []string{"DeleteAlarms", "DeleteLogGroup", "DeleteRole", "DeleteRolePolicy", "DeleteStateMachine demo-dev-close"}, "0 added, 0 changed, 5 destroyed"},
	} {
		writeFiles(t, dir, map[string]string{"main.tf.json": `{"terraform":{"required_providers":{"aws":{"source":"hashicorp/aws","version":"6.75.0"}}},` + s.module + `
"provider":{"aws":{"region":"ap-southeast-2","access_key":"none","secret_key":"none","skip_credentials_validation":true,"skip_metadata_api_check":true,"max_retries":1}}}`})
		if i == 0 {
			initTerraform(t, tf, dir)
			out, err := terraformAt(server.URL, tf, dir, "plan", "-input=false", "-no-color")
			fake.mu.Lock()
			checked := fake.used["states:ValidateStateMachineDefinition"] && len(fake.calls) == 0
			fake.mu.Unlock()
			if err != nil || !checked {
				t.Fatalf("AWS does not check the steps in the first plan: %v\n%s", err, out)
			}
		}
		out, err := terraformAt(server.URL, tf, dir, "apply", "-input=false", "-no-color", "-auto-approve")
		fake.mu.Lock()
		calls, unknown := fake.calls, fake.other
		fake.calls = nil
		fake.mu.Unlock()
		if err != nil || len(unknown) > 0 {
			t.Fatalf("%s: %v\n%s\n%v\nnot known here: %v", s.name, err, out, calls, unknown)
		}
		slices.Sort(calls)
		if diff := cmp.Diff(s.calls, calls); diff != "" || !strings.Contains(out, s.summary) {
			t.Errorf("%s: want %s\n%s\n%s", s.name, s.summary, out, diff)
		}
		if out, err := terraformAt(server.URL, tf, dir, "plan", "-input=false", "-no-color", "-detailed-exitcode"); err != nil {
			t.Errorf("%s: there is still something to change: %v\n%s", s.name, err, out)
		}
		// Nothing changes these until the next apply, but the last call to the server must be seen to be over.
		fake.mu.Lock()
		got := fake.machines["demo-dev-close"]
		fake.mu.Unlock()
		switch s.name {
		case "new":
			definition, _ := got["definition"].(string)
			if got["type"] != "STANDARD" || got["roleArn"] != "arn:aws:iam::123456789012:role/rdk/demo/dev/demo-dev-close" || !strings.Contains(definition, "${x} ") || !strings.Contains(definition, "%{y}") || !strings.Contains(definition, `"Retry":[{`) || !strings.Contains(definition, `"arn:aws:states:::lambda:invoke"`) || strings.Contains(definition, "@rdk") {
				t.Errorf("AWS is sent %v", got)
			}
			if trust := fake.roles["demo-dev-close"].Get("AssumeRolePolicyDocument"); !strings.Contains(trust, `"`+fakeMachineARN+`demo-dev-close"`) || !strings.Contains(trust, `"states.amazonaws.com"`) {
				t.Errorf("the role trusts %s", trust)
			}
		case "starters":
			rule, role := fake.roles["demo-dev-close-starter-a"].Get("AssumeRolePolicyDocument"), fake.roles["demo-dev-close-starter-b"].Get("AssumeRolePolicyDocument")
			if !strings.Contains(rule, `"arn:aws:events:ap-southeast-2:123456789012:rule/mail/closed"`) || !strings.Contains(rule, `"events.amazonaws.com"`) || !strings.Contains(role, `{"AWS":"arn:aws:iam::123456789012:role/billing"}`) {
				t.Errorf("the roles trust %s and %s", rule, role)
			}
		case "express":
			log, _ := got["loggingConfiguration"].(jsonMap)
			if got["type"] != "EXPRESS" || log["level"] != "ERROR" || log["includeExecutionData"] == true {
				t.Errorf("AWS is sent %v", got)
			}
			if trust := fake.roles["demo-dev-close"].Get("AssumeRolePolicyDocument"); !strings.Contains(trust, `"`+fakeMachineARN+`*"`) {
				t.Errorf("the role trusts %s", trust)
			}
		}
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	var got []string
	for a := range fake.used {
		if strings.HasPrefix(a, "states:") {
			got = append(got, a)
		}
	}
	slices.Sort(got)
	want := []string{"states:CreateStateMachine", "states:DeleteStateMachine", "states:DescribeStateMachine", "states:ListStateMachineVersions", "states:ListTagsForResource", "states:TagResource", "states:UpdateStateMachine", "states:ValidateStateMachineDefinition"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("the actions that it takes, which internal/bootstrap allows: %s", diff)
	}
}
