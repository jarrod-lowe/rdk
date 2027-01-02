package main

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/kind/scheduledtests"
)

// scheduledTest is a test of the module of scheduled-tests. The provider is mocked. The documents are read from
// the module's own data sources, as the mock makes no policy of them.
func scheduledTest(variables, asserts string) string {
	return `
mock_provider "aws" {
  mock_data "aws_partition" {
    defaults = { partition = "aws-cn" }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  mock_data "aws_region" {
    defaults = { region = "cn-north-1" }
  }
  mock_data "aws_iam_policy_document" {
    defaults = { json = "{}" }
  }
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws-cn:iam::123456789012:role/rdk/demo/dev/some-role" }
  }
  mock_resource "aws_cloudwatch_log_group" {
    defaults = { arn = "arn:aws-cn:logs:cn-north-1:123456789012:log-group:/demo/dev/health" }
  }
  mock_resource "aws_lambda_function" {
    defaults = { arn = "arn:aws-cn:lambda:cn-north-1:123456789012:function:demo-dev-health" }
  }
  mock_resource "aws_scheduler_schedule_group" {
    defaults = { arn = "arn:aws-cn:scheduler:cn-north-1:123456789012:schedule-group/demo-dev-health" }
  }
}

variables {
  tests               = "health"
  description         = "Checks, all the time!"
  environment         = { name = "dev", type = "dev" }
  zip_path            = "./health.zip"
  policy_statements   = [{ effect = "Allow", actions = ["execute-api:Invoke"], resources = ["arn:aws-cn:execute-api:x/*"] }]
  values              = { RDK_API_CORE_URL = "https://example.com" }
  name                = "demo-dev-health"
  role_name           = "demo-dev-health"
  log_group_name      = "/demo/dev/health"
  schedule_group_name = "demo-dev-health"
  schedule_name       = "demo-dev-health"
  scheduler_role_name = "demo-dev-health-scheduler"
  failures_alarm_name = "demo-dev-health-failures"
  role_path           = "/rdk/demo/dev/"
  role_boundary_name  = "demo-dev-rdk-boundary"
  alarm_topic         = "arn:aws-cn:sns:cn-north-1:123456789012:on-call"
}

run "tests" {
  variables {
    ` + variables + `
  }
` + asserts + `
}
`
}

var scheduledTestsModuleTests = map[string]string{
	"health.zip": "not really a zip",
	"default.tftest.hcl": scheduledTest("", `
  assert {
    condition     = aws_lambda_function.this.function_name == "demo-dev-health" && aws_lambda_function.this.runtime == "provided.al2023" && aws_lambda_function.this.architectures == tolist(["arm64"]) && aws_lambda_function.this.memory_size == 256 && aws_lambda_function.this.timeout == 120 && length(coalesce(aws_lambda_function.this.layers, [])) == 0
    error_message = "it is another function"
  }
  assert {
    condition     = tomap(one(aws_lambda_function.this.environment).variables) == tomap({ RDK_API_CORE_URL = "https://example.com", RDK_DEPLOY_TESTS = "yes", RDK_SCHEDULED_TESTS = "yes", RDK_ENVIRONMENT = "dev", RDK_ENVIRONMENT_TYPE = "dev" })
    error_message = "the tests get other variables"
  }
  assert {
    condition     = aws_cloudwatch_log_group.this.name == "/demo/dev/health" && aws_cloudwatch_log_group.this.retention_in_days == 30 && one(aws_lambda_function.this.logging_config).log_group == "/demo/dev/health" && one(aws_lambda_function.this.logging_config).log_format == "Text"
    error_message = "the log is another"
  }
  assert {
    condition     = aws_lambda_function_event_invoke_config.this.function_name == "demo-dev-health" && aws_lambda_function_event_invoke_config.this.maximum_retry_attempts == 0 && aws_lambda_function_event_invoke_config.this.maximum_event_age_in_seconds == 60
    error_message = "Lambda tries a failed run again"
  }
  assert {
    condition     = alltrue([for r in [aws_iam_role.this, aws_iam_role.scheduler] : r.path == "/rdk/demo/dev/" && r.permissions_boundary == "arn:aws-cn:iam::123456789012:policy/demo-dev-rdk-boundary"]) && aws_iam_role.this.name == "demo-dev-health" && aws_iam_role.scheduler.name == "demo-dev-health-scheduler"
    error_message = "a role is not one of this environment's"
  }
  assert {
    condition     = one(one(data.aws_iam_policy_document.assume_role.statement).principals).identifiers == toset(["lambda.amazonaws.com"]) && { for c in one(data.aws_iam_policy_document.assume_role.statement).condition : "${c.test} ${c.variable}" => join(" ", c.values) } == { "StringEquals aws:SourceAccount" = "123456789012", "ArnLike aws:SourceArn" = "arn:aws-cn:lambda:cn-north-1:123456789012:function:demo-dev-health arn:aws-cn:lambda:cn-north-1:123456789012:function:demo-dev-health:*" }
    error_message = "something besides this function can use the tests' role"
  }
  assert {
    condition     = one(one(data.aws_iam_policy_document.assume_scheduler_role.statement).principals).identifiers == toset(["scheduler.amazonaws.com"]) && { for c in one(data.aws_iam_policy_document.assume_scheduler_role.statement).condition : "${c.test} ${c.variable}" => one(c.values) } == { "StringEquals aws:SourceAccount" = "123456789012", "StringEquals aws:SourceArn" = aws_scheduler_schedule_group.this.arn }
    error_message = "something besides this group can use the scheduler's role"
  }
  assert {
    condition     = one(one(data.aws_iam_policy_document.start.statement).actions) == "lambda:InvokeFunction" && one(one(data.aws_iam_policy_document.start.statement).resources) == "arn:aws-cn:lambda:cn-north-1:123456789012:function:demo-dev-health" && aws_iam_role_policy.start.role == "demo-dev-health-scheduler"
    error_message = "the scheduler may do something else"
  }
  assert {
    condition     = length(aws_iam_role_policy.regions) == 0
    error_message = "tests with data that may be anywhere have a limit"
  }
  assert {
    condition     = one(data.aws_iam_policy_document.log.statement).actions == toset(["logs:CreateLogStream", "logs:PutLogEvents"]) && one(one(data.aws_iam_policy_document.log.statement).resources) == "${aws_cloudwatch_log_group.this.arn}:*" && one(aws_iam_role_policy.connections).role == "demo-dev-health" && one(one(data.aws_iam_policy_document.connections.statement).resources) == "arn:aws-cn:execute-api:x/*"
    error_message = "the tests may do something else"
  }
  assert {
    condition     = aws_scheduler_schedule.this.name == "demo-dev-health" && aws_scheduler_schedule.this.group_name == "demo-dev-health" && aws_scheduler_schedule.this.state == "ENABLED" && aws_scheduler_schedule.this.schedule_expression == "rate(60 minutes)" && aws_scheduler_schedule.this.start_date == null && one(aws_scheduler_schedule.this.flexible_time_window).mode == "OFF"
    error_message = "the tests do not run each hour from now on"
  }
  assert {
    condition     = one(aws_scheduler_schedule.this.target).arn == aws_lambda_function.this.arn && one(aws_scheduler_schedule.this.target).role_arn == aws_iam_role.scheduler.arn && one(one(aws_scheduler_schedule.this.target).retry_policy).maximum_event_age_in_seconds == 60 && one(one(aws_scheduler_schedule.this.target).retry_policy).maximum_retry_attempts == 1
    error_message = "the schedule starts something else, or tries for too long"
  }
  assert {
    condition     = aws_scheduler_schedule_group.this.tags == tomap({ Purpose = "Checks all the time" }) && aws_scheduler_schedule.this.description == "Checks, all the time!"
    error_message = "the group does not say what it is for"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.failures.alarm_name == "demo-dev-health-failures" && aws_cloudwatch_metric_alarm.failures.comparison_operator == "LessThanThreshold" && aws_cloudwatch_metric_alarm.failures.threshold == 1 && aws_cloudwatch_metric_alarm.failures.evaluation_periods == 1 && aws_cloudwatch_metric_alarm.failures.treat_missing_data == "missing"
    error_message = "the alarm does not go off when no run passed"
  }
  assert {
    condition     = { for q in aws_cloudwatch_metric_alarm.failures.metric_query : q.id => try("${one(q.metric).namespace} ${one(q.metric).metric_name} ${one(q.metric).stat} ${one(q.metric).period} ${one(q.metric).dimensions.FunctionName}", "${q.expression} ${q.return_data}") } == { passed = "IF(runs < 2, 1, runs - failures) true", runs = "AWS/Lambda Invocations Sum 7440 demo-dev-health", failures = "AWS/Lambda Errors Sum 7440 demo-dev-health" }
    error_message = "the alarm counts something else, or for another time than two runs of an hour, one of two minutes and two more"
  }
  assert {
    condition     = aws_cloudwatch_metric_alarm.failures.actions_enabled && alltrue([for a in [aws_cloudwatch_metric_alarm.failures.alarm_actions, aws_cloudwatch_metric_alarm.failures.ok_actions, aws_cloudwatch_metric_alarm.failures.insufficient_data_actions] : a == toset([var.alarm_topic])])
    error_message = "the alarm does not send when it goes off, when it is over and when the tests stop"
  }
  assert {
    condition     = alltrue([for s in ["scheduled tests health", "in 124 minutes", "2 failures in a row", "every 1 hour", "/demo/dev/health", "INSUFFICIENT_DATA means"] : strcontains(aws_cloudwatch_metric_alarm.failures.alarm_description, s)])
    error_message = "the description does not say what is wrong and where to look"
  }
  assert {
    condition     = length(aws_lambda_function.canary) + length(aws_iam_role.canary) + length(aws_iam_role.canary_starter) + length(aws_cloudwatch_log_group.canary) + length(aws_iam_role_policy.canary_connections) == 0
    error_message = "tests that call no API of the project have something for new versions"
  }
  assert {
    condition     = length(output.dashboard.alarms) == 1 && one(output.dashboard.lines.test_runs).metric == "Invocations" && one(output.dashboard.lines.test_failures).metric == "Errors"
    error_message = "the dashboard shows something else"
  }
`),
	"login.tftest.hcl": scheduledTest(`
    logs_in           = true
    schedule          = { every = "5 minutes", every_with_login = "15 minutes" }
    alarm             = { failures_in_a_row = 1, send = false }
    alarm_topic       = ""
    policy_statements = []
    description       = "${join("", [for i in range(256) : "é"])}"`, `
  assert {
    condition     = aws_lambda_function.this.timeout == 480 && aws_scheduler_schedule.this.schedule_expression == "rate(15 minutes)"
    error_message = "tests that log in do not have their own times"
  }
  assert {
    condition     = length(aws_iam_role_policy.connections) == 0
    error_message = "there is a policy with nothing in it"
  }
  assert {
    condition     = aws_scheduler_schedule_group.this.tags == tomap({ Purpose = "health" }) && length(aws_scheduler_schedule.this.description) > 0 && length(aws_scheduler_schedule.this.description) <= 256
    error_message = "a description that AWS takes nothing of is not replaced"
  }
  assert {
    condition     = alltrue([for q in aws_cloudwatch_metric_alarm.failures.metric_query : try(one(q.metric).period, 1500) == 1500]) && one([for q in aws_cloudwatch_metric_alarm.failures.metric_query : q.expression if q.id == "passed"]) == "IF(runs < 1, 1, runs - failures)" && strcontains(aws_cloudwatch_metric_alarm.failures.alarm_description, "one failure:")
    error_message = "the alarm looks back for another time than 15, 8 and 2 minutes"
  }
  assert {
    condition     = !aws_cloudwatch_metric_alarm.failures.actions_enabled && alltrue([for a in [aws_cloudwatch_metric_alarm.failures.alarm_actions, aws_cloudwatch_metric_alarm.failures.ok_actions, aws_cloudwatch_metric_alarm.failures.insufficient_data_actions] : length(coalesce(a, [])) == 0])
    error_message = "the alarm sends"
  }
`),
	"regions.tftest.hcl": scheduledTest(`
    regions = ["cn-northwest-1"]`, `
  assert {
    condition     = jsondecode(one(aws_iam_role_policy.regions).policy).Statement[0].Condition == { StringNotEquals = { "aws:RequestedRegion" = ["cn-north-1", "cn-northwest-1"] } } && jsondecode(one(aws_iam_role_policy.regions).policy).Statement[0].Effect == "Deny" && one(aws_iam_role_policy.regions).role == "demo-dev-health"
    error_message = "the tests' role is not held to the Regions"
  }
`),
	// Another API, a denial, and what a login needs, beside an API of the project.
	"canary.tftest.hcl": scheduledTest(`
    policy_statements = [
      { effect = "Allow", actions = ["execute-api:Invoke"], resources = ["arn:core/$default/GET/a", "arn:core/$default/GET/$default/*"] },
      { effect = "Deny", actions = ["execute-api:Invoke"], resources = ["arn:core/$default/GET/a/b"] },
      { effect = "Allow", actions = ["execute-api:Invoke"], resources = ["arn:shop/$default/GET/c"] },
      { effect = "Allow", actions = ["cognito-idp:AddUserPoolClientSecret"], resources = ["arn:pool"] },
    ]
    values                = { RDK_API_CORE_URL = "https://example.com", RDK_API_SHOP_URL = "https://shop.example.com" }
    canary_apis           = { RDK_API_CORE_URL = { execution_arn = "arn:core", url = "https://aws.example.com/canary" } }
    canary_name           = "demo-dev-health-canary"
    canary_role_name      = "demo-dev-health-canary"
    canary_log_group_name = "/demo/dev/health-canary"
    canary_starter_name   = "demo-dev-health-starter"
    repository            = { owner = "acme", owner_id = "2", name = "shop", id = "1" }
    logs_in               = true
    regions               = ["cn-northwest-1"]`, `
  assert {
    condition     = one(aws_lambda_function.canary).function_name == "demo-dev-health-canary" && one(aws_lambda_function.canary).filename == aws_lambda_function.this.filename && one(aws_lambda_function.canary).memory_size == 256 && one(aws_lambda_function.canary).timeout == 600 && one(one(aws_lambda_function.canary).logging_config).log_group == "/demo/dev/health-canary" && one(aws_cloudwatch_log_group.canary).retention_in_days == 30
    error_message = "the function for new versions is not the same tests, with more time and a log of its own"
  }
  assert {
    condition     = tomap(one(one(aws_lambda_function.canary).environment).variables) == tomap({ RDK_API_CORE_URL = "https://aws.example.com/canary", RDK_API_SHOP_URL = "https://shop.example.com", RDK_DEPLOY_TESTS = "yes", RDK_ENVIRONMENT = "dev", RDK_ENVIRONMENT_TYPE = "dev" })
    error_message = "the tests of new versions call something else"
  }
  assert {
    condition     = [for s in one(data.aws_iam_policy_document.canary_connections).statement : "${s.effect} ${join(",", sort(s.resources))}"] == ["Allow arn:core/canary/GET/$default/*,arn:core/canary/GET/a", "Deny arn:core/canary/GET/a/b", "Allow arn:shop/$default/GET/c", "Allow arn:pool"] && one(aws_iam_role_policy.canary_connections).role == "demo-dev-health-canary"
    error_message = "the tests of new versions may make other calls"
  }
  assert {
    condition     = !anytrue([for s in data.aws_iam_policy_document.connections.statement : strcontains(join(",", s.resources), "/canary/")]) && one(one(aws_lambda_function.this.environment[*]).variables[*]).RDK_API_CORE_URL == "https://example.com"
    error_message = "the tests that run all the time call the new versions"
  }
  assert {
    condition     = { for c in one(one(data.aws_iam_policy_document.assume_canary_role).statement).condition : "${c.test} ${c.variable}" => join(" ", c.values) } == { "StringEquals aws:SourceAccount" = "123456789012", "ArnLike aws:SourceArn" = "arn:aws-cn:lambda:cn-north-1:123456789012:function:demo-dev-health-canary arn:aws-cn:lambda:cn-north-1:123456789012:function:demo-dev-health-canary:*" } && one(aws_iam_role_policy.canary_regions).policy == one(aws_iam_role_policy.regions).policy && one(one(one(data.aws_iam_policy_document.canary_log).statement).resources) == "${one(aws_cloudwatch_log_group.canary).arn}:*"
    error_message = "the role of the tests of new versions is not as narrow as the other"
  }
  assert {
    condition     = one(one(data.aws_iam_policy_document.assume_canary_starter).statement).actions == toset(["sts:AssumeRoleWithWebIdentity"]) && one(one(one(data.aws_iam_policy_document.assume_canary_starter).statement).principals).identifiers == toset(["arn:aws-cn:iam::123456789012:oidc-provider/token.actions.githubusercontent.com"]) && { for c in one(one(data.aws_iam_policy_document.assume_canary_starter).statement).condition : "${c.test} ${c.variable}" => one(c.values) } == { "StringEquals token.actions.githubusercontent.com:aud" = "sts.amazonaws.com", "StringEquals token.actions.githubusercontent.com:sub" = "repo:acme@2/shop@1:environment:dev", "StringEquals token.actions.githubusercontent.com:ref" = "refs/heads/main", "StringEquals token.actions.githubusercontent.com:repository_id" = "1" }
    error_message = "something besides the job that deploys this environment can start the tests"
  }
  assert {
    condition     = one(one(one(data.aws_iam_policy_document.canary_start).statement).actions) == "lambda:InvokeFunction" && one(one(one(data.aws_iam_policy_document.canary_start).statement).resources) == "arn:aws-cn:lambda:cn-north-1:123456789012:function:demo-dev-health-canary" && one(aws_iam_role_policy.canary_start).role == "demo-dev-health-starter"
    error_message = "the pipeline can start something else with the role"
  }
  assert {
    condition     = alltrue([for r in concat(aws_iam_role.canary, aws_iam_role.canary_starter) : r.path == "/rdk/demo/dev/" && r.permissions_boundary == "arn:aws-cn:iam::123456789012:policy/demo-dev-rdk-boundary"]) && one(aws_iam_role.canary_starter).name == "demo-dev-health-starter"
    error_message = "a role is not one of this environment's"
  }
  assert {
    condition     = length(output.dashboard.alarms) == 1 && [for l in output.dashboard.lines.test_failures : l.dimensions.FunctionName] == ["demo-dev-health", "demo-dev-health-canary"] && [for l in output.dashboard.lines.test_runs : "${l.metric} ${try(l.part, "")}"] == ["Invocations ", "Invocations (new versions)"]
    error_message = "the dashboard does not show both apart"
  }
`),
	"log.tftest.hcl": scheduledTest(`
    classification = "protected"
    logs           = { keep_days = 7, classification = "internal", encryption_key_arn = "arn:aws-cn:kms:cn-north-1:123456789012:key/a" }
    canary_apis    = { RDK_API_CORE_URL = { execution_arn = "arn:core", url = "https://aws.example.com/canary" } }
    repository     = { owner = "acme", owner_id = "2", name = "shop", id = "1" }`, `
  assert {
    condition     = aws_cloudwatch_log_group.this.retention_in_days == 7 && aws_cloudwatch_log_group.this.kms_key_id == var.logs.encryption_key_arn && aws_cloudwatch_log_group.this.tags == tomap({ "rdk:classification" = "internal" })
    error_message = "the log does not follow its policy, or has the classification of the definition"
  }
  assert {
    condition     = aws_lambda_function.this.tags == tomap({ "rdk:classification" = "protected" }) && aws_iam_role.this.tags == tomap({ "rdk:classification" = "protected" })
    error_message = "the classification of the log is on something else"
  }
  assert {
    condition     = one(aws_cloudwatch_log_group.canary).retention_in_days == 7 && one(aws_cloudwatch_log_group.canary).kms_key_id == var.logs.encryption_key_arn && one(aws_cloudwatch_log_group.canary).tags == aws_cloudwatch_log_group.this.tags && one(aws_lambda_function.canary).tags == aws_lambda_function.this.tags && one(aws_iam_role.canary).tags == aws_iam_role.this.tags
    error_message = "the log of the tests of new versions does not follow the same policy"
  }
`),
	"patient.tftest.hcl": scheduledTest(`
    alarm = { failures_in_a_row = 3 }`, `
  assert {
    condition     = one([for q in aws_cloudwatch_metric_alarm.failures.metric_query : "${q.expression} ${q.label}" if q.id == "passed"]) == "IF(runs < 3, 1, runs - failures) Runs that passed, or 1 if there were fewer than 3 runs"
    error_message = "two failures, which are all the runs of a new environment, would set the alarm off"
  }
`),
	"toofar.tftest.hcl": scheduledTest(`
    schedule = { every = "12 hours" }`, `
  command         = plan
  expect_failures = [aws_cloudwatch_metric_alarm.failures]
`),
}

func TestScheduledTestsModule(t *testing.T) {
	t.Parallel()
	testModule(t, scheduledtests.New().ModuleFS(), scheduledTestsModuleTests)
}

// fakeTests is AWS for the kind scheduled-tests: what a schedule has, a function and its log.
type fakeTests struct {
	schedules *fakeSchedules
	functions *fakeFunctions
	mu        sync.Mutex
	logs      map[string]jsonMap // groups, by name
	invoke    map[string]jsonMap // what Lambda does with a run that it was asked for, by function
}

func (f *fakeTests) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(body))
	target := r.Header.Get("X-Amz-Target")
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case strings.HasPrefix(target, "Logs_20140328."):
		f.log(w, strings.TrimPrefix(target, "Logs_20140328."), body)
	case len(parts) > 3 && parts[3] == "event-invoke-config":
		f.onEvents(w, r.Method, parts[2], body)
	case len(parts) > 1 && parts[1] == "functions":
		action := map[string]string{"POST": "CreateFunction", "GET": "GetFunction", "PUT": "UpdateFunctionConfiguration", "DELETE": "DeleteFunction"}[r.Method]
		if len(parts) > 3 && r.Method == http.MethodGet {
			action = map[string]string{"configuration": "GetFunctionConfiguration", "versions": "ListVersionsByFunction", "code-signing-config": "GetFunctionCodeSigningConfig"}[parts[3]]
		}
		if len(parts) > 3 && r.Method == http.MethodPut && parts[3] == "code" {
			action = "UpdateFunctionCode"
		}
		f.note("lambda", action)
		f.functions.ServeHTTP(w, r)
	default:
		f.schedules.ServeHTTP(w, r)
	}
}

func (f *fakeTests) note(service, action string) {
	f.schedules.mu.Lock()
	defer f.schedules.mu.Unlock()
	f.schedules.note(service, action, "")
}

func (f *fakeTests) log(w http.ResponseWriter, action string, body []byte) {
	f.note("logs", action)
	f.mu.Lock()
	defer f.mu.Unlock()
	var in jsonMap
	_ = json.Unmarshal(body, &in)
	name, _ := in["logGroupName"].(string)
	out := jsonMap{}
	switch action {
	case "CreateLogGroup":
		f.logs[name] = jsonMap{"logGroupName": name, "arn": "arn:aws:logs:ap-southeast-2:123456789012:log-group:" + name + ":*", "logGroupClass": "STANDARD"}
	case "PutRetentionPolicy":
		f.logs[name]["retentionInDays"] = in["retentionInDays"]
	case "DescribeLogGroups":
		found := []any{}
		prefix, _ := in["logGroupNamePrefix"].(string)
		for at, g := range f.logs {
			if strings.HasPrefix(at, prefix) {
				found = append(found, g)
			}
		}
		out["logGroups"] = found
	case "ListTagsForResource":
		out["tags"] = jsonMap{}
	case "DeleteLogGroup":
		delete(f.logs, name)
	default:
		f.schedules.mu.Lock()
		f.schedules.other = append(f.schedules.other, "logs "+action)
		f.schedules.mu.Unlock()
		w.WriteHeader(http.StatusBadRequest)
	}
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	_ = json.NewEncoder(w).Encode(out)
}

func (f *fakeTests) onEvents(w http.ResponseWriter, method, function string, body []byte) {
	f.note("lambda", map[string]string{"PUT": "PutFunctionEventInvokeConfig", "GET": "GetFunctionEventInvokeConfig", "DELETE": "DeleteFunctionEventInvokeConfig"}[method])
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if method == http.MethodPut {
		var in jsonMap
		_ = json.Unmarshal(body, &in)
		in["FunctionArn"] = "arn:aws:lambda:ap-southeast-2:123456789012:function:" + function + ":$LATEST"
		f.invoke[function] = in
	}
	config := f.invoke[function]
	if config == nil {
		w.Header().Set("X-Amzn-Errortype", "ResourceNotFoundException")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"Message":"none"}`)
		return
	}
	if method == http.MethodDelete {
		delete(f.invoke, function)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	_ = json.NewEncoder(w).Encode(config)
}

var updatedInPlace = regexp.MustCompile(`# module\.health\.(\S+) will be updated in-place`)

// What only the real provider can show: what AWS is sent, in which order things come, that nothing is left to
// change after an apply, and which actions the deploy roles need.
func TestScheduledTestsThroughTheirChanges(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	schedules := &fakeSchedules{groups: map[string]jsonMap{}, schedules: map[string]jsonMap{}, roles: map[string]url.Values{}, policies: map[string]string{}, alarms: fakeAlarms{}, used: map[string]bool{}}
	fake := &fakeTests{schedules: schedules, functions: &fakeFunctions{functions: map[string]map[string]any{}}, logs: map[string]jsonMap{}, invoke: map[string]jsonMap{}}
	server := httptest.NewServer(fake)
	defer server.Close()
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "tests"), scheduledtests.New().ModuleFS()); err != nil {
		t.Fatal(err)
	}
	const (
		health = `"module":{"health":{"source": "./tests", "tests": "health", "description": "Checks", "environment": {"name": "dev", "type": "dev"}, "zip_path": "health.zip",
"name": "demo-dev-health", "role_name": "demo-dev-health", "log_group_name": "/demo/dev/health", "schedule_group_name": "demo-dev-health", "schedule_name": "demo-dev-health",
"scheduler_role_name": "demo-dev-health-scheduler", "failures_alarm_name": "demo-dev-health-failures", "role_path": "/rdk/demo/dev/", "role_boundary_name": "demo-dev-rdk-boundary",
"alarm_topic": "arn:aws:sns:ap-southeast-2:123456789012:on-call", "values": {"RDK_API_CORE_URL": "https://example.com"}, `
		nothing = `"policy_statements": []`
		calls   = `"policy_statements": [{"effect": "Allow", "actions": ["execute-api:Invoke"], "resources": ["arn:aws:execute-api:ap-southeast-2:123456789012:x/*"]}]`
		canary  = `, "canary_apis": {"RDK_API_CORE_URL": {"execution_arn": "arn:aws:execute-api:ap-southeast-2:123456789012:x", "url": "https://example.com/canary"}}, "canary_name": "demo-dev-health-canary", "canary_role_name": "demo-dev-health-canary",
"canary_log_group_name": "/demo/dev/health-canary", "canary_starter_name": "demo-dev-health-starter", "repository": {"owner": "acme", "owner_id": "2", "name": "shop", "id": "1"}`
	)
	for i, s := range []struct {
		name, module string
		calls        []string // sorted
		summary      string
		updates      []string // what the plan before it says that it changes, sorted
	}{
		{"new", health + nothing + `}},`, []string{"CreateFunction", "CreateLogGroup", "CreateRole", "CreateRole", "CreateSchedule demo-dev-health", "CreateScheduleGroup demo-dev-health",
			"PutFunctionEventInvokeConfig", "PutMetricAlarm", "PutRetentionPolicy", "PutRolePolicy", "PutRolePolicy"}, "10 added, 0 changed, 0 destroyed", nil},
		{"a call for roles", health + calls + `}},`, []string{"PutRolePolicy"}, "1 added, 0 changed, 0 destroyed", nil},
		{"an API of the project", health + calls + canary + `}},`, []string{"CreateFunction", "CreateLogGroup", "CreateRole", "CreateRole", "PutRetentionPolicy", "PutRolePolicy", "PutRolePolicy", "PutRolePolicy"}, "7 added, 0 changed, 0 destroyed", nil},
		{"no such API again", health + calls + `}},`, []string{"DeleteFunction", "DeleteLogGroup", "DeleteRole", "DeleteRole", "DeleteRolePolicy", "DeleteRolePolicy", "DeleteRolePolicy"}, "0 added, 0 changed, 7 destroyed", nil},
		{"another test", health + calls + `}},`, []string{"UpdateFunctionCode"}, "0 added, 1 changed, 0 destroyed", []string{"aws_lambda_function.this"}},
		{"only some Regions", health + calls + `, "regions": ["ap-southeast-4"]}},`, []string{"PutRolePolicy"}, "1 added, 0 changed, 0 destroyed", nil},
		{"any Region again", health + calls + `}},`, []string{"DeleteRolePolicy"}, "0 added, 0 changed, 1 destroyed", nil},
		{"another policy", health + calls + `, "schedule": {"every": "5 minutes"}, "alarm": {"failures_in_a_row": 3}}},`, []string{"PutMetricAlarm", "UpdateSchedule demo-dev-health"}, "0 added, 2 changed, 0 destroyed", []string{"aws_cloudwatch_metric_alarm.failures", "aws_scheduler_schedule.this"}},
		{"a login", health + calls + `, "logs_in": true}},`, []string{"PutMetricAlarm", "UpdateFunctionConfiguration", "UpdateSchedule demo-dev-health"}, "0 added, 3 changed, 0 destroyed",
			[]string{"aws_cloudwatch_metric_alarm.failures", "aws_lambda_function.this", "aws_scheduler_schedule.this"}},
		{"gone", "", []string{"DeleteAlarms", "DeleteFunction", "DeleteFunctionEventInvokeConfig", "DeleteLogGroup", "DeleteRole", "DeleteRole", "DeleteRolePolicy", "DeleteRolePolicy", "DeleteRolePolicy",
			"DeleteSchedule demo-dev-health", "DeleteScheduleGroup demo-dev-health"}, "0 added, 0 changed, 11 destroyed", nil},
	} {
		if i == 0 || s.name == "another test" {
			writeFiles(t, dir, map[string]string{"health.zip": "not really a zip: " + s.name})
		}
		writeFiles(t, dir, map[string]string{"main.tf.json": `{"terraform":{"required_providers":{"aws":{"source":"hashicorp/aws","version":"6.75.0"}}},` + s.module + `
"provider":{"aws":{"region":"ap-southeast-2","access_key":"none","secret_key":"none","skip_credentials_validation":true,"skip_metadata_api_check":true,"max_retries":1}}}`})
		if i == 0 {
			initTerraform(t, tf, dir)
		}
		// A plan that lists more than AWS gets would have people look for a change that there is not.
		plan, err := terraformAt(server.URL, tf, dir, "plan", "-input=false", "-no-color")
		if err != nil {
			t.Fatalf("%s: %v\n%s", s.name, err, plan)
		}
		var updates []string
		for _, m := range updatedInPlace.FindAllStringSubmatch(plan, -1) {
			updates = append(updates, m[1])
		}
		if diff := cmp.Diff(s.updates, updates); diff != "" {
			t.Errorf("%s: the plan changes something else: %s\n%s", s.name, diff, plan)
		}
		schedules.mu.Lock()
		schedules.calls = nil
		schedules.mu.Unlock()
		out, err := terraformAt(server.URL, tf, dir, "apply", "-input=false", "-no-color", "-auto-approve")
		schedules.mu.Lock()
		calls, other := schedules.calls, schedules.other
		schedules.calls = nil
		schedules.mu.Unlock()
		_, unknown := fake.functions.seen()
		if other = append(other, unknown...); err != nil || len(other) > 0 {
			t.Fatalf("%s: %v\n%s\n%v\nnot known here: %v", s.name, err, out, calls, other)
		}
		if s.name == "new" {
			// The first run is at once, so all that it needs has to be there. The last two are the alarm and the schedule.
			at := slices.Index(calls, "CreateSchedule demo-dev-health")
			for _, before := range []string{"PutRetentionPolicy", "PutRolePolicy", "PutFunctionEventInvokeConfig", "CreateFunction"} {
				if slices.Contains(calls[at:], before) {
					t.Errorf("%s comes after the schedule: %v", before, calls)
				}
			}
			checkNewTests(t, fake)
		}
		slices.Sort(calls)
		if diff := cmp.Diff(s.calls, calls); diff != "" || !strings.Contains(out, s.summary) {
			t.Errorf("%s: want %s\n%s\n%s", s.name, s.summary, out, diff)
		}
		if out, err := terraformAt(server.URL, tf, dir, "plan", "-input=false", "-no-color", "-detailed-exitcode"); err != nil {
			t.Errorf("%s: there is still something to change: %v\n%s", s.name, err, out)
		}
	}
	got := slices.DeleteFunc(slices.Sorted(maps.Keys(schedules.used)), func(a string) bool { return strings.HasPrefix(a, "iam:") })
	want := []string{
		"cloudwatch:DeleteAlarms", "cloudwatch:DescribeAlarms", "cloudwatch:ListTagsForResource", "cloudwatch:PutMetricAlarm",
		"lambda:CreateFunction", "lambda:DeleteFunction", "lambda:DeleteFunctionEventInvokeConfig", "lambda:GetFunction", "lambda:GetFunctionCodeSigningConfig", "lambda:GetFunctionEventInvokeConfig",
		"lambda:ListVersionsByFunction", "lambda:PutFunctionEventInvokeConfig", "lambda:UpdateFunctionCode", "lambda:UpdateFunctionConfiguration",
		"logs:CreateLogGroup", "logs:DeleteLogGroup", "logs:DescribeLogGroups", "logs:ListTagsForResource", "logs:PutRetentionPolicy",
		"scheduler:CreateSchedule", "scheduler:CreateScheduleGroup", "scheduler:DeleteSchedule", "scheduler:DeleteScheduleGroup", "scheduler:GetSchedule", "scheduler:GetScheduleGroup", "scheduler:ListTagsForResource", "scheduler:UpdateSchedule",
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("the actions that it takes, which internal/bootstrap allows: %s", diff)
	}
}

// checkNewTests looks at what AWS has after the first apply.
func checkNewTests(t *testing.T, fake *fakeTests) {
	t.Helper()
	schedule := fake.schedules.schedules["demo-dev-health/demo-dev-health"]
	delete(schedule, "ClientToken")
	if diff := cmp.Diff(jsonMap{
		"GroupName": "demo-dev-health", "Description": "Checks", "State": "ENABLED", "FlexibleTimeWindow": jsonMap{"Mode": "OFF"},
		"ScheduleExpression": "rate(60 minutes)", "ScheduleExpressionTimezone": "UTC",
		"Target": jsonMap{
			"Arn": "arn:aws:lambda:ap-southeast-2:123456789012:function:demo-dev-health", "RoleArn": "arn:aws:iam::123456789012:role/rdk/demo/dev/demo-dev-health-scheduler",
			"RetryPolicy": jsonMap{"MaximumEventAgeInSeconds": 60.0, "MaximumRetryAttempts": 1.0},
		},
	}, schedule); diff != "" {
		t.Errorf("AWS is sent another schedule: %s", diff)
	}
	invoke := fake.invoke["demo-dev-health"]
	if invoke["MaximumRetryAttempts"] != 0.0 || invoke["MaximumEventAgeInSeconds"] != 60.0 {
		t.Errorf("Lambda tries a failed run again: %v", invoke)
	}
	trust := fake.schedules.roles["demo-dev-health"].Get("AssumeRolePolicyDocument")
	for _, want := range []string{`"lambda.amazonaws.com"`, `"ArnLike"`, `"arn:aws:lambda:ap-southeast-2:123456789012:function:demo-dev-health"`, `"StringEquals"`} {
		if !strings.Contains(trust, want) {
			t.Errorf("the tests' role trusts %s", trust)
		}
	}
	alarm := fake.schedules.alarms["demo-dev-health-failures"]
	queries := map[string]any{}
	list, _ := alarm["Metrics"].([]any)
	for _, q := range list {
		query := q.(jsonMap)
		if e, ok := query["Expression"]; ok {
			queries[query["Id"].(string)] = e
			continue
		}
		stat := query["MetricStat"].(jsonMap)
		queries[query["Id"].(string)] = stat["Metric"].(jsonMap)["MetricName"]
	}
	if diff := cmp.Diff(map[string]any{"passed": "IF(runs < 2, 1, runs - failures)", "runs": "Invocations", "failures": "Errors"}, queries); diff != "" {
		t.Errorf("the alarm counts something else: %s", diff)
	}
	if topics, _ := alarm["InsufficientDataActions"].([]any); len(topics) != 1 || alarm["TreatMissingData"] != "missing" {
		t.Errorf("nobody hears of it if the tests stop: %v", alarm)
	}
}
