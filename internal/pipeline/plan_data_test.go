package pipeline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const dataWarning = "of your own Terraform"

// What a custom module holds goes with it, and rdk does not know which types hold
// data. So the comment names them, and leaves out those that are often replaced and
// hold nothing, or people would stop reading it.
func TestPlanSummaryNamesWhatMayHoldData(t *testing.T) {
	t.Parallel()
	type change struct{ address, typ, actions string }
	const forced = `"delete", "forced"` // deleted, with force_destroy
	const (
		replace = `"delete", "create"`
		destroy = `"delete"`
	)
	for name, c := range map[string]struct {
		changes []change
		want    []string // types, or nothing at all
		bucket  bool
	}{
		"a table is replaced":               {[]change{{"module.news.aws_dynamodb_table.this", "aws_dynamodb_table", replace}}, []string{"aws_dynamodb_table"}, false},
		"replaced, the new one first":       {[]change{{"module.news.aws_dynamodb_table.this", "aws_dynamodb_table", `"create", "delete"`}}, []string{"aws_dynamodb_table"}, false},
		"two of one type, and another":      {[]change{{"module.news.aws_kms_key.a", "aws_kms_key", destroy}, {"module.news.aws_kms_key.b", "aws_kms_key", replace}, {`module.news.module.deep["a.b"].aws_db_instance.x[0]`, "aws_db_instance", destroy}}, []string{"aws_db_instance", "aws_kms_key"}, false},
		"a type nobody has heard of":        {[]change{{"module.news.acme_box.this", "acme_box", destroy}}, []string{"acme_box"}, false},
		"the definition is gone":            {[]change{{"module.gone.aws_sqs_queue.this", "aws_sqs_queue", destroy}, {"module.gone.aws_sqs_queue_policy.this", "aws_sqs_queue_policy", destroy}}, []string{"aws_sqs_queue"}, false},
		"gone, with a function":             {[]change{{"module.gone.aws_lambda_function.this", "aws_lambda_function", destroy}, {"module.gone.aws_dynamodb_table.this", "aws_dynamodb_table", destroy}}, []string{"aws_dynamodb_table"}, false},
		"gone, with only a log group":       {[]change{{"module.gone.aws_cloudwatch_log_group.this", "aws_cloudwatch_log_group", destroy}}, []string{"aws_cloudwatch_log_group"}, false},
		"created":                           {[]change{{"module.news.aws_dynamodb_table.this", "aws_dynamodb_table", `"create"`}}, nil, false},
		"updated":                           {[]change{{"module.news.aws_dynamodb_table.this", "aws_dynamodb_table", `"update"`}}, nil, false},
		"forgotten":                         {[]change{{"module.news.aws_dynamodb_table.this", "aws_dynamodb_table", `"forget"`}}, nil, false},
		"one of rdk's functions":            {[]change{{"module.worker.aws_lambda_function.this", "aws_lambda_function", replace}, {"module.worker.aws_cloudwatch_log_group.this", "aws_cloudwatch_log_group", replace}}, nil, false},
		"one of rdk's functions, gone":      {[]change{{"module.old.aws_lambda_function.this", "aws_lambda_function", destroy}, {"module.old.aws_cloudwatch_log_group.this", "aws_cloudwatch_log_group", destroy}, {"module.old.aws_iam_role.this", "aws_iam_role", destroy}, {`module.old.aws_iam_role_policy.connections[0]`, "aws_iam_role_policy", destroy}}, nil, false},
		"one of rdk's buckets, gone":        {[]change{{"module.old.aws_s3_bucket.this", "aws_s3_bucket", destroy}, {"module.old.aws_s3_bucket_abac.this", "aws_s3_bucket_abac", destroy}}, nil, true},
		"rdk's own, in no module":           {[]change{{"terraform_data.workspace_guard", "terraform_data", destroy}}, nil, false},
		"a custom module is now a function": {[]change{{"module.worker.aws_dynamodb_table.this", "aws_dynamodb_table", destroy}, {"module.worker.aws_lambda_function.this", "aws_lambda_function", replace}}, []string{"aws_dynamodb_table"}, false},
		"a function's log group, alone":     {[]change{{"module.worker.aws_cloudwatch_log_group.this", "aws_cloudwatch_log_group", replace}}, nil, false},
		"one of rdk's connections, gone":    {[]change{{"module.worker_from_news.aws_lambda_permission.this", "aws_lambda_permission", destroy}}, nil, false},
		"a bucket with force_destroy":       {[]change{{"module.news.aws_s3_bucket.this", "aws_s3_bucket", forced}}, nil, true},
		"two buckets, one warning":          {[]change{{"module.news.aws_s3_bucket.a", "aws_s3_bucket", forced}, {"module.news.aws_s3_bucket.b", "aws_s3_bucket", replace}}, nil, true},
		"a bucket has its own warning":      {[]change{{"module.news.aws_s3_bucket.this", "aws_s3_bucket", replace}}, nil, true},
		"what holds nothing": {[]change{
			{"module.news.aws_sns_topic_policy.a", "aws_sns_topic_policy", replace}, {"module.news.aws_iam_role_policy_attachment.a", "aws_iam_role_policy_attachment", replace},
			{"module.news.aws_route_table_association.a", "aws_route_table_association", replace}, {"module.news.aws_lambda_permission.a", "aws_lambda_permission", replace},
			{"module.news.aws_api_gateway_deployment.a", "aws_api_gateway_deployment", replace}, {"module.news.aws_cloudwatch_event_target.a", "aws_cloudwatch_event_target", replace},
			{"module.news.aws_lambda_event_source_mapping.a", "aws_lambda_event_source_mapping", replace}, {"module.news.aws_cloudwatch_event_rule.a", "aws_cloudwatch_event_rule", replace},
			{"module.news.aws_route53_record.a", "aws_route53_record", replace}, {"module.news.terraform_data.a", "terraform_data", replace},
			{"module.news.null_resource.a", "null_resource", replace}, {"module.news.random_password.a", "random_password", replace},
		}, nil, false},
		"what cannot hold data": {[]change{
			{"module.news.aws_iam_role.a", "aws_iam_role", replace}, {"module.news.aws_security_group.a", "aws_security_group", replace},
			{"module.news.aws_vpc_security_group_ingress_rule.a", "aws_vpc_security_group_ingress_rule", replace}, {"module.news.aws_lambda_function.a", "aws_lambda_function", replace},
			{"module.news.aws_cloudwatch_metric_alarm.a", "aws_cloudwatch_metric_alarm", replace}, {"module.news.aws_route_table.a", "aws_route_table", destroy},
			{"module.news.aws_apigatewayv2_integration.a", "aws_apigatewayv2_integration", replace},
		}, nil, false},
		"in doubt it is named": {[]change{{"module.news.aws_sns_topic.a", "aws_sns_topic", replace}, {"module.news.aws_instance.a", "aws_instance", replace}, {"module.news.aws_iam_role.a", "aws_iam_role", replace},
			{"module.news.aws_iam_role_x.a", "aws_iam_role_x", replace}}, []string{"aws_iam_role_x", "aws_instance", "aws_sns_topic"}, false},
		"a type that is not one": {[]change{{"module.news.x.y", "a`\\n**b** <c>", destroy}}, []string{"abc"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t, sample())
			s.write("rdk-managed/terraform/main.tf.json", `{"module": {"news": {"source": "../../terraform/news"}, "worker": {"source": "./modules/lambda"}}}`)
			var items []string
			for _, c := range c.changes {
				b, _ := json.Marshal(c.address)
				items = append(items, `{"address": `+string(b)+`, "type": "`+c.typ+`", "change": {"actions": [`+strings.TrimSuffix(c.actions, `, "forced"`)+`], "before": {"x": "hunter2", "force_destroy": `+strconv.FormatBool(c.actions == forced)+`}}}`)
			}
			code, out := s.run("plan-summary.sh", "dev", "false", s.write("p.json", `{"resource_changes": [`+strings.Join(items, ",")+`]}`))
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			line := ""
			for _, l := range strings.Split(out, "\n") {
				if strings.Contains(l, dataWarning) && strings.Contains(l, "**Warning:**") && !strings.Contains(l, "S3 bucket") {
					line = l
				}
			}
			if (line != "") != (c.want != nil) {
				t.Fatalf("the warning is %q:\n%s", line, out)
			}
			if c.want != nil {
				if got := "`" + strings.Join(c.want, "`, `") + "`."; !strings.Contains(line, got) || !strings.Contains(line, "If they hold data, it is lost unless you have moved it.") {
					t.Errorf("want %s in %s", got, line)
				}
			}
			n := 0
			if c.bucket {
				n = 1
			}
			if strings.Count(out, "this deletes an S3 bucket") != n || strings.Count(out, "normally makes the deployment fail until it is emptied. With `force_destroy`, do not count on that to protect the objects") != n {
				t.Errorf("want the buckets' own warning %d times:\n%s", n, out)
			}
			mustNotContain(t, "summary", out, "hunter2")
		})
	}
}

// A plan does not say what a definition that is gone was. The script knows rdk's own
// modules by their resources, which must be all of them.
func TestPlanSummaryKnowsRdksOwnResources(t *testing.T) {
	b, err := os.ReadFile("static/scripts/plan-summary.sh")
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, kind := range []string{"lambda", "s3bucket"} {
		files, _ := filepath.Glob("../kind/" + kind + "/module/*.tf")
		for _, f := range files {
			tf, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range regexp.MustCompile(`(?m)^resource "([a-z0-9_]+)" "([a-z0-9_]+)"`).FindAllStringSubmatch(string(tf), -1) {
				want = append(want, m[1]+"."+m[2])
			}
		}
	}
	slices.Sort(want)
	_, list, _ := strings.Cut(string(b), "def rdks: [")
	list, _, _ = strings.Cut(list, "]")
	var got []string
	for _, m := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(list, -1) {
		got = append(got, m[1])
	}
	if len(want) < 9 || !slices.Equal(got, want) {
		t.Errorf("the script has\n%v\nand the modules have\n%v", got, want)
	}
}

// Logs are lost when a log group keeps them for a shorter time, and "(update)" does not
// say so. It can come from an edit far from the function, such as a policy that is gone.
func TestPlanSummaryWarnsWhenLogsAreDeleted(t *testing.T) {
	const (
		shorter = "**Warning:** this keeps logs for a shorter time"
		deleted = "**Warning:** this deletes log groups, with all the logs in them: "
		group   = "`module.worker.aws_cloudwatch_log_group.this`"
	)
	for name, c := range map[string]struct {
		module, change string
		want           string // with the group, or nothing at all
	}{
		"down":                   {"worker", `"actions": ["update"], "before": {"retention_in_days": 365, "name": "hunter2"}, "after": {"retention_in_days": 30}, "after_unknown": {}, "before_sensitive": {}, "after_sensitive": {"tags_all": {}}`, "are deleted: " + group + " (from 365 days to 30 days)."},
		"from for ever":          {"worker", `"actions": ["update"], "before": {"retention_in_days": 0}, "after": {"retention_in_days": 3653}`, group + " (from for ever to 3653 days)."},
		"up":                     {"worker", `"actions": ["update"], "before": {"retention_in_days": 30}, "after": {"retention_in_days": 365}`, ""},
		"to for ever":            {"worker", `"actions": ["update"], "before": {"retention_in_days": 30}, "after": {"retention_in_days": 0}`, ""},
		"another change":         {"worker", `"actions": ["update"], "before": {"retention_in_days": 30}, "after": {"retention_in_days": 30}`, ""},
		"no change":              {"worker", `"actions": ["no-op"], "before": {"retention_in_days": 30}, "after": {"retention_in_days": 30}`, ""},
		"new":                    {"worker", `"actions": ["create"], "before": null, "after": {"retention_in_days": 7}`, ""},
		"forgotten":              {"worker", `"actions": ["forget"], "before": {"retention_in_days": 7}, "after": null`, ""},
		"not known yet":          {"worker", `"actions": ["update"], "before": {"retention_in_days": 365}, "after": {}, "after_unknown": {"retention_in_days": true}`, group + " (365 days now, and the plan does not know the new number)."},
		"another is not known":   {"worker", `"actions": ["update"], "before": {"retention_in_days": 365}, "after": {"retention_in_days": 365}, "after_unknown": {"arn": true}`, ""},
		"sensitive":              {"worker", `"actions": ["update"], "before": {"retention_in_days": 365}, "after": {"retention_in_days": 30}, "before_sensitive": false, "after_sensitive": {"retention_in_days": true}`, "are deleted: " + group + "."},
		"all of it is sensitive": {"worker", `"actions": ["update"], "before": {"retention_in_days": 365}, "after": {"retention_in_days": 30}, "before_sensitive": {}, "after_sensitive": true`, "are deleted: " + group + "."},
		"it was sensitive":       {"worker", `"actions": ["update"], "before": {"retention_in_days": 365}, "after": {"retention_in_days": 30}, "before_sensitive": true, "after_sensitive": false`, "are deleted: " + group + "."},
		"nothing is known yet":   {"worker", `"actions": ["update"], "before": {"retention_in_days": 365}, "after_unknown": true`, group + " (365 days now, and the plan does not know the new number)."},
		"replaced":               {"worker", `"actions": ["delete", "create"], "before": {"retention_in_days": 30}, "after": {"retention_in_days": 7}`, deleted + group + "."},
		"destroyed":              {"worker", `"actions": ["delete"], "before": {"retention_in_days": 30}, "after": null`, deleted + group + "."},
		"down, in a custom one":  {"news", `"actions": ["update"], "before": {"retention_in_days": 14}, "after": {"retention_in_days": 7}`, "`module.news.aws_cloudwatch_log_group.this` (from 14 days to 7 days)."},
		"destroyed, in a custom": {"news", `"actions": ["delete"], "before": {"retention_in_days": 14}, "after": null`, ""}, // in the other warning
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t, sample())
			s.write("rdk-managed/terraform/main.tf.json", `{"module": {"news": {"source": "../../terraform/news"}, "worker": {"source": "./modules/lambda"}}}`)
			code, out := s.run("plan-summary.sh", "dev", "false", s.write("p.json",
				`{"resource_changes": [{"address": "module.`+c.module+`.aws_cloudwatch_log_group.this", "type": "aws_cloudwatch_log_group", "change": {`+c.change+`}}]}`))
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			if got := strings.Count(out, shorter) + strings.Count(out, deleted); got != 0 && c.want == "" || got != 1 && c.want != "" {
				t.Errorf("%d warnings about logs:\n%s", got, out)
			}
			if !strings.Contains(out, c.want) {
				t.Errorf("want %s in\n%s", c.want, out)
			}
			if custom := name == "destroyed, in a custom"; strings.Contains(out, dataWarning) != custom {
				t.Errorf("the warning about a custom module's resources: want %v:\n%s", custom, out)
			}
			mustNotContain(t, "summary", out, "hunter2")
			if strings.Contains(name, "sensitive") {
				mustNotContain(t, "summary", out, "365", "30 days")
			}
		})
	}
}
