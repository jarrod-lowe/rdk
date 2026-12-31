package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/kind/dashboard"
	"github.com/jarrod-lowe/rdk/internal/kind/queue"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// dashboardModuleTests look at what the module makes of what the kinds give it.
var dashboardModuleTests = map[string]string{
	"page.tftest.hcl": `
mock_provider "aws" {
  mock_data "aws_region" {
    defaults = { region = "ap-southeast-2" }
  }
}

variables {
  name        = "demo-dev-health"
  project     = "demo"
  environment = "dev"
  shown       = {}
}

# What a kind can give with two Regions: CloudFront's numbers are only in us-east-1.
run "regions" {
  variables {
    shown = {
      site = { lines = { api_calls = [{ namespace = "AWS/CloudFront", metric = "Requests", dimensions = { Region = "Global", DistributionId = "E1" }, region = "us-east-1" }] } }
      core = { lines = { api_calls = [{ namespace = "AWS/ApiGateway", metric = "Count", dimensions = { ApiId = "a1" }, region = "ap-southeast-2" }], api_time = [] } }
      rows = { lines = { table_used = [
        { namespace = "AWS/DynamoDB", metric = "R", dimensions = { TableName = "t" }, region = "ap-southeast-2", part = "reads" },
        { namespace = "AWS/DynamoDB", metric = "W", dimensions = { TableName = "t" }, region = "ap-southeast-2", part = "writes" },
      ] } }
    }
  }
  assert {
    condition     = jsondecode(aws_cloudwatch_dashboard.this.dashboard_body).start == "-PT24H" && aws_cloudwatch_dashboard.this.dashboard_name == "demo-dev-health"
    error_message = "it does not open on the last 24 hours, or has another name"
  }
  assert {
    condition     = [for w in jsondecode(aws_cloudwatch_dashboard.this.dashboard_body).widgets : "${w.type} ${w.x},${w.y} ${w.width}x${w.height}"] == ["text 0,0 24x3", "metric 0,3 24x6", "metric 0,9 24x6"]
    error_message = "a graph without lines, or a row without graphs, is there"
  }
  assert {
    condition     = strcontains(jsondecode(aws_cloudwatch_dashboard.this.dashboard_body).widgets[0].properties.markdown, "# demo: dev\n")
    error_message = "the heading does not say what this is"
  }
  assert {
    condition     = jsondecode(aws_cloudwatch_dashboard.this.dashboard_body).widgets[1].properties.region == "ap-southeast-2"
    error_message = "the graph is of another Region than the environment's"
  }
  assert {
    condition = jsonencode(jsondecode(aws_cloudwatch_dashboard.this.dashboard_body).widgets[1].properties.metrics) == jsonencode([
      ["AWS/ApiGateway", "Count", "ApiId", "a1", { id = "m0", region = "ap-southeast-2", visible = false }],
      ["AWS/CloudFront", "Requests", "DistributionId", "E1", "Region", "Global", { id = "m1", region = "us-east-1", visible = false }],
      [{ expression = "FILL(m0, 0)", label = "core", region = "ap-southeast-2" }],
      [{ expression = "FILL(m1, 0)", label = "site", region = "us-east-1" }],
    ])
    error_message = "the lines are ${jsonencode(jsondecode(aws_cloudwatch_dashboard.this.dashboard_body).widgets[1].properties.metrics)}"
  }
  assert {
    condition     = [for m in jsondecode(aws_cloudwatch_dashboard.this.dashboard_body).widgets[2].properties.metrics : m[0].label if length(m) == 1] == ["rows reads", "rows writes"]
    error_message = "a table's two lines cannot be told apart"
  }
}

# No visits are no errors, so a percentage is 0 then too.
run "percentages" {
  variables {
    shown = { site = { lines = { cdn_errors = [{ namespace = "AWS/CloudFront", metric = "5xxErrorRate", dimensions = { DistributionId = "E1", Region = "Global" }, region = "us-east-1" }] } } }
  }
  assert {
    condition = jsonencode(jsondecode(aws_cloudwatch_dashboard.this.dashboard_body).widgets[1].properties.metrics) == jsonencode([
      ["AWS/CloudFront", "5xxErrorRate", "DistributionId", "E1", "Region", "Global", { id = "m0", region = "us-east-1", visible = false }],
      [{ expression = "FILL(m0, 0)", label = "site", region = "us-east-1" }],
    ]) && jsondecode(aws_cloudwatch_dashboard.this.dashboard_body).widgets[1].properties.stat == "Average"
    error_message = "the lines are ${jsonencode(jsondecode(aws_cloudwatch_dashboard.this.dashboard_body).widgets[1].properties.metrics)}"
  }
  assert {
    condition     = jsondecode(aws_cloudwatch_dashboard.this.dashboard_body).widgets[1].properties.yAxis.left == { min = 0, label = "% of visits", showUnits = false }
    error_message = "the graph does not say that these are percentages"
  }
}

# AWS takes 100 alarms in one widget.
run "many_alarms" {
  variables {
    shown = {
      a = { alarms = [for i in range(60) : "arn:a${i}"] }
      b = { alarms = [for i in range(141) : "arn:b${i}"], lines = { function_runs = [{ namespace = "n", metric = "m", dimensions = {}, region = "r" }] } }
    }
  }
  assert {
    condition     = [for w in jsondecode(aws_cloudwatch_dashboard.this.dashboard_body).widgets : "${w.type} ${w.x},${w.y} ${w.width}x${w.height} ${try(length(w.properties.alarms), 0)}"] == ["text 0,0 24x3 0", "alarm 0,3 24x27 100", "alarm 0,30 24x27 100", "alarm 0,57 24x3 1", "metric 0,60 24x6 0"]
    error_message = "the alarms are ${jsonencode([for w in jsondecode(aws_cloudwatch_dashboard.this.dashboard_body).widgets : "${w.type} ${w.x},${w.y} ${w.width}x${w.height}"])}"
  }
  assert {
    condition     = [for w in slice(jsondecode(aws_cloudwatch_dashboard.this.dashboard_body).widgets, 1, 4) : "${w.properties.title} ${w.properties.sortBy}"] == ["Alarms (1 of 3) stateUpdatedTimestamp", "Alarms (2 of 3) stateUpdatedTimestamp", "Alarms (3 of 3) stateUpdatedTimestamp"]
    error_message = "the widgets do not say that there are more, or do not have those that are on first"
  }
}

run "a_graph_that_is_not_there" {
  command = plan
  variables {
    shown = { site = { lines = { visitors = [{ namespace = "n", metric = "m", dimensions = {}, region = "r" }] } } }
  }
  expect_failures = [aws_cloudwatch_dashboard.this]
}
`,
}

func TestDashboardModule(t *testing.T) {
	t.Parallel()
	testModule(t, dashboard.New().ModuleFS(), dashboardModuleTests)
}

// widget is a part of a dashboard, as AWS gets it.
type widget struct {
	Type                string
	X, Y, Width, Height int
	Properties          struct {
		Title, Stat, Region string
		Alarms              []string
		Metrics             [][]any
	}
}

// pageOf is a dashboard's body in short: a line for each widget, with its place, and what it shows.
func pageOf(t *testing.T, body string) []string {
	t.Helper()
	var page struct{ Widgets []widget }
	if err := json.Unmarshal([]byte(body), &page); err != nil {
		t.Fatalf("%v:\n%s", err, body)
	}
	var out []string
	for _, w := range page.Widgets {
		line := fmt.Sprintf("%d,%d %dx%d %s", w.X, w.Y, w.Width, w.Height, w.Type)
		switch w.Type {
		case "alarm":
			line += fmt.Sprintf(" of %d", len(w.Properties.Alarms))
		case "metric":
			line += " " + w.Properties.Stat
			// A count has its label in the expression that fills it.
			filled := map[string]any{}
			for _, m := range w.Properties.Metrics {
				if o := m[len(m)-1].(map[string]any); len(m) == 1 {
					filled[o["expression"].(string)] = o["label"]
				}
			}
			for _, m := range w.Properties.Metrics {
				if len(m) == 1 {
					continue
				}
				o := m[len(m)-1].(map[string]any)
				label := o["label"]
				if o["visible"] == false {
					label = filled[fmt.Sprintf("FILL(%v, 0)", o["id"])]
				}
				line += fmt.Sprintf(" [%v %v %v]", m[1], m[len(m)-2], label)
			}
		}
		out = append(out, line)
	}
	return out
}

// wholeDashboardTest is the whole of a project's Terraform, with what each kind's own module has for the dashboard. The mock
// makes up every id and ARN.
const wholeDashboardTest = `
mock_provider "aws" {
  mock_data "aws_partition" {
    defaults = { partition = "aws" }
  }
  mock_data "aws_region" {
    defaults = { region = "ap-southeast-2" }
  }
  mock_data "aws_caller_identity" {
    defaults = { account_id = "123456789012" }
  }
  mock_data "aws_iam_policy_document" {
    defaults = { json = "{}" }
  }
  mock_resource "aws_iam_role" {
    defaults = { arn = "arn:aws:iam::123456789012:role/rdk/demo/dev/x" }
  }
  mock_resource "aws_lambda_function" {
    defaults = { arn = "arn:aws:lambda:ap-southeast-2:123456789012:function:x", region = "ap-southeast-2" }
  }
  mock_resource "aws_sqs_queue" {
    defaults = { arn = "arn:aws:sqs:ap-southeast-2:123456789012:x", region = "ap-southeast-2" }
  }
  mock_resource "aws_dynamodb_table" {
    defaults = { arn = "arn:aws:dynamodb:ap-southeast-2:123456789012:table/x", region = "ap-southeast-2" }
  }
  mock_resource "aws_apigatewayv2_api" {
    defaults = { id = "a1b2c3", arn = "arn:aws:apigateway:ap-southeast-2::/apis/a1b2c3", execution_arn = "arn:aws:execute-api:ap-southeast-2:123456789012:a1b2c3", region = "ap-southeast-2" }
  }
  mock_resource "aws_cloudfront_distribution" {
    defaults = { id = "E1", arn = "arn:aws:cloudfront::123456789012:distribution/E1", domain_name = "d1.cloudfront.net" }
  }
  mock_resource "aws_cloudfront_function" {
    defaults = { arn = "arn:aws:cloudfront::123456789012:function/x" }
  }
  mock_resource "aws_wafv2_web_acl" {
    defaults = { arn = "arn:aws:wafv2:us-east-1:123456789012:global/webacl/x/0f" }
  }
  mock_resource "aws_cloudwatch_log_group" {
    defaults = { arn = "arn:aws:logs:ap-southeast-2:123456789012:log-group:x" }
  }
  mock_resource "aws_cloudwatch_metric_alarm" {
    defaults = { arn = "arn:aws:cloudwatch:ap-southeast-2:123456789012:alarm:x" }
  }
}

mock_provider "aws" {
  alias = "untagged"
}

variables {
  deployment = { account = "123456789012", region = "ap-southeast-2", alarm_topic = "arn:aws:sns:ap-southeast-2:123456789012:on-call" }
}

run "stack" {
  assert {
    condition     = output.page == "x"
    error_message = "<<<${output.page}>>>"
  }
}
`

func TestADashboardOfAWholeProject(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	golden, work := filepath.Join("testdata", "golden", "dashboard"), t.TempDir()
	for _, dir := range []string{"rdk", "api"} {
		copyDir(t, filepath.Join(golden, dir), filepath.Join(work, dir))
	}
	mod, err := os.ReadFile(filepath.Join(golden, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, work, map[string]string{"go.mod": string(mod), ".rdk/build/api.zip": "x", ".rdk/build/worker.zip": "x"})
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply.Run(store, "golden"); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(work, apply.ManagedDir, "terraform")
	// A test runs in the default workspace, which the stack refuses.
	main, err := os.ReadFile(filepath.Join(dir, "main.tf.json"))
	if err != nil {
		t.Fatal(err)
	}
	main = regexp.MustCompile(`"condition": "\$\{terraform\.workspace[^\n]*",\n`).ReplaceAll(main, []byte(`"condition": "$${terraform.workspace == \"default\"}",`+"\n"))
	writeFiles(t, dir, map[string]string{
		"main.tf.json":              string(main),
		"stack.tftest.hcl":          wholeDashboardTest,
		"page.tf":                   "output \"page\" {\n  value = module.health.page\n}\n",
		"modules/dashboard/page.tf": "output \"page\" {\n  value = base64encode(aws_cloudwatch_dashboard.this.dashboard_body)\n}\n",
	})
	initTerraform(t, tf, dir, "-backend=false")
	// The assert fails always, which is how the test gets the page out.
	out, _ := terraformOutput(terraformCommand(tf, dir, "test", "-no-color", "-var-file=environments/dev.tfvars.json"))
	_, text, _ := strings.Cut(strings.NewReplacer("\n", "", " ", "", "│", "").Replace(out), "<<<")
	text, _, _ = strings.Cut(text, ">>>")
	page, err := base64.StdEncoding.DecodeString(text)
	if err != nil || len(page) == 0 {
		t.Fatalf("no page: %v\n%s", err, out)
	}
	t.Logf("%s", page)
	want := []string{
		"0,0 24x3 text",
		"0,3 24x4 alarm of 7",
		"0,7 8x6 metric Sum [Requests Global site]",
		"8,7 8x6 metric Average [5xxErrorRate Global site]",
		"16,7 8x6 metric Average [4xxErrorRate Global site]",
		"0,13 8x6 metric Sum [Count a1b2c3 core]",
		"8,13 8x6 metric Sum [5xx a1b2c3 core]",
		"16,13 8x6 metric p95 [Latency a1b2c3 core]",
		"0,19 6x6 metric Sum [Invocations demo-dev-api api] [Invocations demo-dev-worker worker]",
		"6,19 6x6 metric Sum [Errors demo-dev-api api] [Errors demo-dev-worker worker]",
		"12,19 6x6 metric Sum [Throttles demo-dev-api api] [Throttles demo-dev-worker worker]",
		"18,19 6x6 metric p95 [Duration demo-dev-api api] [Duration demo-dev-worker worker]",
		"0,25 8x6 metric Maximum [ApproximateNumberOfMessagesVisible demo-dev-archive archive] [ApproximateNumberOfMessagesVisible demo-dev-jobs jobs]",
		"8,25 8x6 metric Maximum [ApproximateAgeOfOldestMessage demo-dev-archive archive] [ApproximateAgeOfOldestMessage demo-dev-jobs jobs]",
		"16,25 8x6 metric Maximum [ApproximateNumberOfMessagesVisible demo-dev-jobs-set-aside jobs]",
		"0,31 12x6 metric Sum [ConsumedReadCapacityUnits demo-dev-main main reads] [ConsumedWriteCapacityUnits demo-dev-main main writes]",
		"12,31 12x6 metric Sum [ReadThrottleEvents demo-dev-main main reads] [WriteThrottleEvents demo-dev-main main writes]",
	}
	if diff := cmp.Diff(want, pageOf(t, string(page))); diff != "" {
		t.Error(diff)
	}
}

// A dashboard whose project changes. What only the real provider and an order of changes can show:
// it is made after what it shows, is changed in the same apply that adds or removes a queue, is gone
// before the rest at the end, and nothing is left to change after an apply.
func TestADashboardThroughItsProjectsChanges(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("the provider waits for SQS to settle")
	}
	tf, dir := terraformBinary(t), t.TempDir()
	fake := &fakeQueues{queues: map[string]jsonMap{}, tags: map[string]jsonMap{}, policies: map[string]string{}, mappings: map[string]jsonMap{}, alarms: fakeAlarms{}, used: map[string]bool{}}
	server := httptest.NewServer(fake)
	defer server.Close()
	for name, module := range map[string]fs.FS{"queue": queue.New().ModuleFS(), "dashboard": dashboard.New().ModuleFS()} {
		if err := os.CopyFS(filepath.Join(dir, name), module); err != nil {
			t.Fatal(err)
		}
	}
	const (
		archive  = `"archive": {"source": "./queue", "name": "demo-dev-archive", "set_aside_name": "demo-dev-archive-set-aside", "set_aside_alarm_name": "a", "waiting_alarm_name": "b", "stopped_alarm_name": "c", "description": "d", "deletion_protection": false}`
		jobs     = `, "jobs": {"source": "./queue", "name": "demo-dev-jobs", "set_aside_name": "demo-dev-jobs-set-aside", "set_aside_alarm_name": "demo-dev-jobs-set-aside", "waiting_alarm_name": "demo-dev-jobs-waiting", "stopped_alarm_name": "demo-dev-jobs-stopped", "description": "d", "deletion_protection": false, "function_arn": "arn:aws:lambda:ap-southeast-2:123456789012:function:demo-dev-worker", "function_role_name": "demo-dev-worker", "function_timeout_seconds": 60}`
		alone    = "[ApproximateNumberOfMessagesVisible demo-dev-archive archive]"
		together = alone + " [ApproximateNumberOfMessagesVisible demo-dev-jobs jobs]"
	)
	terraform := func(name string, args ...string) (string, []string) {
		t.Helper()
		out, err := terraformAt(server.URL, tf, dir, append(args, "-input=false", "-no-color")...)
		calls, other := fake.seen()
		if err != nil || len(other) > 0 {
			t.Fatalf("%s: %v\n%s\n%v\nnot known here: %v", name, err, out, calls, other)
		}
		return out, calls
	}
	at := func(calls []string, start string) int {
		return slices.IndexFunc(calls, func(c string) bool { return strings.HasPrefix(c, start) })
	}
	for i, s := range []struct {
		name, modules, shown, summary, last string
		alarms                              int
		waiting                             string
	}{
		{"new", archive, `"archive": "${module.archive.dashboard}"`, "2 added, 0 changed, 0 destroyed", "CreateQueue", 0, alone},
		{"a queue more", archive + jobs, `"archive": "${module.archive.dashboard}", "jobs": "${module.jobs.dashboard}"`, "9 added, 1 changed, 0 destroyed", "PutMetricAlarm", 3, together},
		{"without it again", archive, `"archive": "${module.archive.dashboard}"`, "0 added, 1 changed, 9 destroyed", "", 0, alone},
	} {
		writeFiles(t, dir, map[string]string{"main.tf.json": fmt.Sprintf(`{"terraform":{"required_providers":{"aws":{"source":"hashicorp/aws","version":"6.75.0"}}},
"provider":{"aws":{"region":"ap-southeast-2","access_key":"none","secret_key":"none","skip_credentials_validation":true,"skip_metadata_api_check":true,"max_retries":1}},
"module":{"health": {"source": "./dashboard", "name": "demo-dev-health", "project": "demo", "environment": "dev", "shown": {%s}}, %s}}`, s.shown, s.modules)})
		if i == 0 {
			initTerraform(t, tf, dir)
		} else {
			runTerraform(t, tf, dir, "get", "-no-color")
		}
		out, calls := terraform(s.name, "apply", "-auto-approve")
		if !strings.Contains(out, s.summary) {
			t.Errorf("%s: want %s:\n%s", s.name, s.summary, out)
		}
		if s.last != "" && at(calls, "PutDashboard") < at(calls, s.last) {
			t.Errorf("%s: the dashboard comes before what it shows: %v", s.name, calls)
		}
		fake.mu.Lock()
		body, _ := fake.alarms[dashboardKey("demo-dev-health")]["DashboardBody"].(string)
		fake.mu.Unlock()
		page := pageOf(t, body)
		if want := fmt.Sprintf("alarm of %d", s.alarms); strings.Contains(strings.Join(page, "\n"), "alarm of") != (s.alarms > 0) || s.alarms > 0 && !strings.HasSuffix(page[1], want) {
			t.Errorf("%s: want %s in %q", s.name, want, page)
		}
		if !strings.Contains(strings.Join(page, "\n"), "Maximum "+s.waiting) {
			t.Errorf("%s: want %s in %q", s.name, s.waiting, page)
		}
		terraform(s.name+", again", "plan", "-detailed-exitcode")
	}
	_, calls := terraform("the end", "destroy", "-auto-approve")
	if first, then := at(calls, "DeleteDashboards"), at(calls, "DeleteQueue"); first < 0 || then < first {
		t.Errorf("the dashboard does not go first: %v", calls)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.alarms) != 0 || len(fake.queues) != 0 {
		t.Errorf("there is still %v and %v", fake.alarms, fake.queues)
	}
	t.Logf("the actions that it takes: %v", fake.used)
}

// The check knows the project's dashboard by what terraform show says of the modules, so it is tried
// on real plans too: with one in the project's own Terraform, which it leaves alone.
func TestTheDashboardCheckOnRealPlans(t *testing.T) {
	t.Parallel()
	tf, dir, work := terraformBinary(t), t.TempDir(), goldenProject(t, "dashboard")
	applyNew(t, work)
	fake := &fakeQueues{queues: map[string]jsonMap{}, tags: map[string]jsonMap{}, policies: map[string]string{}, mappings: map[string]jsonMap{}, alarms: fakeAlarms{}, used: map[string]bool{}}
	server := httptest.NewServer(fake)
	defer server.Close()
	if err := os.CopyFS(filepath.Join(dir, "terraform", "modules", "dashboard"), dashboard.New().ModuleFS()); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "terraform")
	project := func(name string) {
		t.Helper()
		writeFiles(t, root, map[string]string{"main.tf.json": fmt.Sprintf(`{"terraform":{"required_providers":{"aws":{"source":"hashicorp/aws","version":"6.75.0"}}},
"variable":{"deployment":{"default":{"region":"ap-southeast-2"}}},
"provider":{"aws":{"region":"ap-southeast-2","access_key":"none","secret_key":"none","skip_credentials_validation":true,"skip_metadata_api_check":true,"skip_requesting_account_id":true,"max_retries":1}},
"module":{"health":{"source":"./modules/dashboard","name":%q,"project":"demo","environment":"dev","shown":{}}, "own":{"source":"../own"}}}`, name)})
	}
	writeFiles(t, filepath.Join(dir, "own"), map[string]string{"main.tf": "resource \"aws_cloudwatch_dashboard\" \"this\" {\n  dashboard_name = \"theirs\"\n  dashboard_body = jsonencode({ widgets = [] })\n}\n"})
	project("demo-dev-health")
	initTerraform(t, tf, root)
	run := func(args ...string) string {
		t.Helper()
		out, err := terraformAt(server.URL, tf, root, args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return out
	}
	// This aws has the dashboards that are in the file.
	bin, there := t.TempDir(), filepath.Join(t.TempDir(), "there")
	if err := testfile.Write(filepath.Join(bin, "aws"), []byte(`#!/bin/sh
[ "$1 $2 $3 $4 $5" = "cloudwatch get-dashboard --region ap-southeast-2 --dashboard-name" ] || exit 9
if grep -qx -- "$6" "`+there+`"; then echo '{}'; else echo "An error occurred (ResourceNotFound) when calling the GetDashboard operation: none" >&2; exit 254; fi
`), 0o755); err != nil {
		t.Fatal(err)
	}
	applied := false
	for _, s := range []struct {
		name, exists string
		stops        bool
	}{
		{"demo-dev-health", "theirs", false},
		{"demo-dev-health", "demo-dev-health", true},
		{"demo-dev-other", "demo-dev-health", false}, // from here, the first is the project's own
		{"demo-dev-other", "demo-dev-other", true},
		{"demo-dev-health", "demo-dev-health", false},
	} {
		if s.name == "demo-dev-other" && !applied {
			run("apply", "-input=false", "-no-color", "-auto-approve")
			applied = true
		}
		project(s.name)
		plan := filepath.Join(t.TempDir(), "plan")
		run("plan", "-input=false", "-no-color", "-out="+plan)
		writeFiles(t, filepath.Dir(plan), map[string]string{"plan.json": run("show", "-json", plan)})
		writeFiles(t, filepath.Dir(there), map[string]string{"there": s.exists + "\n"})
		cmd := exec.Command("bash", filepath.Join(work, apply.ManagedDir, "pipeline", "check-dashboards.sh"), "dev", plan+".json")
		cmd.Env = append(os.Environ(), "GITHUB_ACTIONS=", "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		if (err != nil) != s.stops || strings.Contains(string(out), "has one of that name already") != s.stops {
			t.Errorf("%s, and there is %s: %v\n%s", s.name, s.exists, err, out)
		}
	}
}
