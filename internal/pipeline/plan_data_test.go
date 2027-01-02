package pipeline

import (
	"encoding/json"
	"fmt"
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
		"a database is replaced":            {[]change{{"module.news.aws_db_instance.this", "aws_db_instance", replace}}, []string{"aws_db_instance"}, false},
		"replaced, the new one first":       {[]change{{"module.news.aws_db_instance.this", "aws_db_instance", `"create", "delete"`}}, []string{"aws_db_instance"}, false},
		"two of one type, and another":      {[]change{{"module.news.aws_rds_cluster.a", "aws_rds_cluster", destroy}, {"module.news.aws_rds_cluster.b", "aws_rds_cluster", replace}, {`module.news.module.deep["a.b"].aws_db_instance.x[0]`, "aws_db_instance", destroy}}, []string{"aws_db_instance", "aws_rds_cluster"}, false},
		"a type nobody has heard of":        {[]change{{"module.news.acme_box.this", "acme_box", destroy}}, []string{"acme_box"}, false},
		"the definition is gone":            {[]change{{"module.gone.aws_sns_topic.this", "aws_sns_topic", destroy}, {"module.gone.aws_sns_topic_policy.this", "aws_sns_topic_policy", destroy}}, []string{"aws_sns_topic"}, false},
		"gone, with a function":             {[]change{{"module.gone.aws_lambda_function.this", "aws_lambda_function", destroy}, {"module.gone.aws_db_instance.this", "aws_db_instance", destroy}}, []string{"aws_db_instance"}, false},
		"gone, with only a log group":       {[]change{{"module.gone.aws_cloudwatch_log_group.this", "aws_cloudwatch_log_group", destroy}}, []string{"aws_cloudwatch_log_group"}, false},
		"created":                           {[]change{{"module.news.aws_db_instance.this", "aws_db_instance", `"create"`}}, nil, false},
		"updated":                           {[]change{{"module.news.aws_db_instance.this", "aws_db_instance", `"update"`}}, nil, false},
		"forgotten":                         {[]change{{"module.news.aws_db_instance.this", "aws_db_instance", `"forget"`}}, nil, false},
		"one of rdk's functions":            {[]change{{"module.worker.aws_lambda_function.this", "aws_lambda_function", replace}, {"module.worker.aws_cloudwatch_log_group.this", "aws_cloudwatch_log_group", replace}}, nil, false},
		"one of rdk's functions, gone":      {[]change{{"module.old.aws_lambda_function.this", "aws_lambda_function", destroy}, {"module.old.aws_cloudwatch_log_group.this", "aws_cloudwatch_log_group", destroy}, {"module.old.aws_iam_role.this", "aws_iam_role", destroy}, {`module.old.aws_iam_role_policy.connections[0]`, "aws_iam_role_policy", destroy}}, nil, false},
		"one of rdk's buckets, gone":        {[]change{{"module.old.aws_s3_bucket.this", "aws_s3_bucket", destroy}, {"module.old.aws_s3_bucket_abac.this", "aws_s3_bucket_abac", destroy}}, nil, true},
		"rdk's own, in no module":           {[]change{{"terraform_data.workspace_guard", "terraform_data", destroy}}, nil, false},
		"a custom module is now a function": {[]change{{"module.worker.aws_db_instance.this", "aws_db_instance", destroy}, {"module.worker.aws_lambda_function.this", "aws_lambda_function", replace}}, []string{"aws_db_instance"}, false},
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
			{"module.news.aws_apigatewayv2_authorizer.a", "aws_apigatewayv2_authorizer", destroy},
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
	t.Parallel()
	b, err := os.ReadFile("static/scripts/plan-summary.sh")
	if err != nil {
		t.Fatal(err)
	}
	ofNames := map[string]bool{"aws_route53_record": true, "aws_acm_certificate": true, "aws_acm_certificate_validation": true, "aws_apigatewayv2_domain_name": true, "aws_apigatewayv2_api_mapping": true}
	var want []string
	for _, kind := range []string{"alarms", "cdn", "cdnnumbers", "dashboard", "dnszone", "dynamodbtable", "encryptionkey", "eventbus", "lambda", "listening", "liveupdates", "publishedaddresses", "queue", "s3bucket", "schedule", "scheduledtests", "secret", "stepfunction", "userpool", "vectorbucket"} {
		files, _ := filepath.Glob("../kind/" + kind + "/module/*.tf")
		inside, _ := filepath.Glob("../kind/" + kind + "/module/*/*.tf")
		files = append(files, inside...)
		for _, f := range files {
			tf, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range regexp.MustCompile(`(?m)^resource "([a-z0-9_]+)" "([a-z0-9_]+)"`).FindAllStringSubmatch(string(tf), -1) {
				if ofNames[m[1]] {
					continue // the script knows these by their type (of_names)
				}
				want = append(want, m[1]+"."+m[2])
			}
		}
	}
	slices.Sort(want)
	want = slices.Compact(want) // more than one kind has a role, and an alarm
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

// All that is published is in one module, so the summary and the errors have to say which definition
// it is of. One that is gone has none, and is no resource of the user's own.
func TestWhatIsPublishedNamesItsDefinition(t *testing.T) {
	t.Parallel()
	const at = `module.rdk_published_addresses.aws_ssm_parameter.this["mail/%s"]`
	arn, url := strings.Replace(at, "%s", "arn", 1), strings.Replace(at, "%s", "url", 1)
	const main = `{"module": {"rdk_published_addresses": {"source": "./modules/published-addresses", "parameters": {"mail/url": {"definition": "entry-points"}}}}}`
	for name, root := range map[string]string{"one is gone": main, "all are gone": `{"module": {}}`} {
		s := newSandbox(t, sample())
		s.write("rdk-managed/terraform/main.tf.json", root)
		var changes []string
		for _, c := range [][2]string{{arn, "delete"}, {url, "update"}} {
			changes = append(changes, fmt.Sprintf(`{"address": %q, "type": "aws_ssm_parameter", "change": {"actions": [%q]}}`, c[0], c[1]))
		}
		_, out := s.run("plan-summary.sh", "dev", "false", s.write("plan.json", `{"resource_changes": [`+strings.Join(changes, ", ")+`]}`))
		mustContain(t, name, out, "- `"+arn+"` (destroy)\n")
		mustNotContain(t, name, out, "Warning")
		of, said := "", ")"
		if root == main {
			of, said = ", of the definition entry-points", `, of the definition "entry-points")`
		}
		mustContain(t, name, out, "- `"+url+"` (update)"+of+"\n")

		s.set("FAKE_TF_FAIL=apply", "FAKE_LIST=exact", "FAKE_TF_STDERR="+s.write("stderr", "Error: no such thing\n\n  with "+url+",\n\nError: nor this\n\n  with "+arn+",\n"))
		_, out = s.run("apply.sh", "dev")
		mustContain(t, name, out, "no such thing ("+url+said+"\n")
		mustContain(t, name, out, "nor this ("+arn+")\n")
	}
}

// A pool is what the Cloud Control API makes, so what it is, and whether it is protected, is
// in its values. One that somebody's own Terraform makes counts too, either way.
func TestPlanSummaryWarnsAboutUserPools(t *testing.T) {
	const (
		deleted  = "**Warning:** this deletes or replaces a user pool, with all the users in it: "
		loses    = "**Warning:** this turns off the deletion protection of a user pool, or may do so."
		noLogin  = "**Warning:** this deletes or replaces a login address. "
		stops    = "the pipeline stops that before it changes anything"
		cloud    = "`module.people.aws_cloudcontrolapi_resource.pool`"
		custom   = "`module.news.aws_cloudcontrolapi_resource.x`"
		ordinary = "`module.news.aws_cognito_user_pool.x`"
		domain   = "`module.people.aws_cognito_user_pool_domain.this`"
	)
	state := func(protection string) string {
		return `{"type_name": "AWS::Cognito::UserPool", "desired_state": "{\"UserPoolName\": \"hunter2\", \"DeletionProtection\": \"` + protection + `\"}"}`
	}
	on, off := state("ACTIVE"), state("INACTIVE")
	const sessions = `{"type_name": "AWS::Cognito::UserPoolSessionConfigurationAttachment", "desired_state": "{}"}`
	for name, c := range map[string]struct {
		address, change                string
		wantDeleted, wantLoss, wantOut bool
	}{
		"deleted":                 {cloud, `"actions": ["delete"], "before": ` + on + `, "after": null`, true, false, false},
		"deleted, not protected":  {cloud, `"actions": ["delete"], "before": ` + off + `, "after": null`, true, false, false},
		"replaced":                {cloud, `"actions": ["delete", "create"], "before": ` + on + `, "after": ` + on, true, false, false},
		"replaced, new first":     {cloud, `"actions": ["create", "delete"], "before": ` + on + `, "after": ` + off, true, false, false},
		"protection off":          {cloud, `"actions": ["update"], "before": ` + on + `, "after": ` + off, false, true, false},
		"protection not said":     {cloud, `"actions": ["update"], "before": ` + on + `, "after": {"type_name": "AWS::Cognito::UserPool", "desired_state": "{}"}`, false, true, false},
		"protection not known":    {cloud, `"actions": ["update"], "before": ` + on + `, "after": {"type_name": "AWS::Cognito::UserPool"}, "after_unknown": {"desired_state": true}`, false, true, false},
		"protection on":           {cloud, `"actions": ["update"], "before": ` + off + `, "after": ` + on, false, false, false},
		"another change":          {cloud, `"actions": ["update"], "before": ` + on + `, "after": ` + on, false, false, false},
		"no change":               {cloud, `"actions": ["no-op"], "before": ` + on + `, "after": ` + on, false, false, false},
		"new":                     {cloud, `"actions": ["create"], "before": null, "after": ` + off, false, false, false},
		"what is no pool":         {"`module.people.aws_cloudcontrolapi_resource.sessions`", `"actions": ["delete"], "before": ` + sessions + `, "after": null`, false, false, false},
		"a custom one":            {custom, `"actions": ["delete"], "before": ` + off + `, "after": null`, true, false, false},
		"an ordinary one":         {ordinary, `"actions": ["delete"], "before": {"name": "hunter2"}, "after": null`, true, false, false},
		"an ordinary one, off":    {ordinary, `"actions": ["update"], "before": {"deletion_protection": "ACTIVE"}, "after": {"deletion_protection": "INACTIVE"}`, false, true, false},
		"a login address deleted": {domain, `"actions": ["delete"], "before": {"domain": "hunter2"}, "after": null`, false, false, true},
		"another login address":   {domain, `"actions": ["delete", "create"], "before": {"domain": "hunter2"}, "after": {"domain": "x"}`, false, false, true},
		"a custom one's address":  {"`module.news.aws_cognito_user_pool_domain.x`", `"actions": ["delete"], "before": {"domain": "hunter2"}, "after": null`, false, false, true},
		"a new login address":     {domain, `"actions": ["create"], "before": null, "after": {"domain": "x"}`, false, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t, sample())
			s.write("rdk-managed/terraform/main.tf.json", `{"module": {"news": {"source": "../../terraform/news"}}}`)
			address := strings.Trim(c.address, "`")
			code, out := s.run("plan-summary.sh", "dev", "false", s.write("p.json",
				`{"resource_changes": [{"address": "`+address+`", "type": "`+strings.Split(address, ".")[2]+`", "change": {`+c.change+`}}]}`))
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			for warning, want := range map[string]bool{deleted: c.wantDeleted, loses: c.wantLoss, noLogin: c.wantOut} {
				if got := strings.Contains(out, warning); got != want || want && !strings.Contains(out, ": "+c.address+".") {
					t.Errorf("%q: %v, want %v\n%s", warning, got, want, out)
				}
			}
			if got := strings.Contains(out, stops); got != (c.wantDeleted || c.wantOut) {
				t.Errorf("it says what the pipeline does with a protected one: %v\n%s", got, out)
			}
			mustNotContain(t, "summary", out, "hunter2", dataWarning) // one warning for one pool
		})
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
			if name == "sensitive" {
				mustNotContain(t, "summary", out, "365", "30 days")
			}
		})
	}
}

// Every log that a definition makes follows the same policy (DD-90), so a shorter time is said of each.
func TestPlanSummaryWarnsAboutTheLogsOfEveryKind(t *testing.T) {
	s := newSandbox(t, sample())
	s.write("rdk-managed/terraform/main.tf.json", `{"module": {"notes": {"source": "./modules/dynamodb-table"}, "totals": {"source": "./modules/stepfunction"}, "core": {"source": "./modules/http-api"}, "rdk_cdn_numbers": {"source": "./modules/cdn-numbers"}}}`)
	groups := []string{"module.notes.aws_cloudwatch_log_group.relay[0]", "module.totals.aws_cloudwatch_log_group.this[0]", "module.core.aws_cloudwatch_log_group.this", "module.rdk_cdn_numbers.aws_cloudwatch_log_group.this"}
	var changes []string
	for _, g := range groups {
		changes = append(changes, fmt.Sprintf(`{"address": %q, "type": "aws_cloudwatch_log_group", "change": {"actions": ["update"], "before": {"retention_in_days": 30}, "after": {"retention_in_days": 7}}}`, g))
	}
	code, out := s.run("plan-summary.sh", "dev", "false", s.write("p.json", `{"resource_changes": [`+strings.Join(changes, ", ")+`]}`))
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	for _, g := range groups {
		if want := "`" + g + "` (from 30 days to 7 days)"; !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
}

// The rules of a bucket as a plan has them: files and old versions by the days until each
// is removed, for the start of the names. The provider gives empty values for the rest.
func rules(rs ...string) string {
	return `"rule": [` + strings.Join(append(rs,
		`{"id": "unfinished uploads", "status": "Enabled", "prefix": "", "filter": [{"prefix": "", "tag": [], "and": []}], "expiration": [], "noncurrent_version_expiration": [], "abort_incomplete_multipart_upload": [{"days_after_initiation": 7}]}`,
		`{"id": "markers of deleted files", "status": "Enabled", "prefix": "", "filter": [{"prefix": ""}], "expiration": [{"date": null, "days": 0, "expired_object_delete_marker": true}]}`), ", ") + `]`
}

func filesRule(prefix string, days int) string {
	return fmt.Sprintf(`{"id": "x", "status": "Enabled", "prefix": "", "filter": [{"prefix": %q, "tag": [], "and": [], "object_size_greater_than": null}], "expiration": [{"date": null, "days": %d, "expired_object_delete_marker": false}], "noncurrent_version_expiration": []}`, prefix, days)
}

func oldRule(prefix string, days int) string {
	return fmt.Sprintf(`{"id": "x", "status": "Enabled", "filter": [{"prefix": %q}], "expiration": [], "noncurrent_version_expiration": [{"newer_noncurrent_versions": null, "noncurrent_days": %d}]}`, prefix, days)
}

// Files are lost when a rule removes them sooner, and "(update)" does not say so. It can
// come from an edit far from the bucket, in a policy.
func TestPlanSummaryWarnsWhenFilesAreRemovedSooner(t *testing.T) {
	const (
		warning = "**Warning:** this removes files from a bucket sooner than now, or may do so."
		config  = "`module.photos.aws_s3_bucket_lifecycle_configuration.this`"
		bucket  = `"bucket": "demo-dev-photos-hunter2", `
	)
	change := func(before, after string) string {
		return `"actions": ["update"], "before": {` + bucket + before + `}, "after": {` + bucket + after + `}, "after_unknown": {"rule": [{"filter": [{}]}]}, "before_sensitive": {"rule": [{}]}, "after_sensitive": {"rule": [{}]}`
	}
	create := func(after string) string {
		return `"actions": ["create"], "before": null, "after": {` + bucket + after + `}, "after_unknown": {"id": true, "rule": [{"filter": [{}]}]}, "before_sensitive": false, "after_sensitive": {}`
	}
	tagged := strings.Replace(filesRule("", 30), `"tag": []`, `"tag": [{"key": "a", "value": "hunter2"}]`, 1)
	for name, c := range map[string]struct {
		change string
		more   string // other resources
		want   string // after the address, or nothing at all
	}{
		"files, sooner":               {change(rules(filesRule("", 90)), rules(filesRule("", 30))), "", " (files from 90 days to 30 days)."},
		"files, later":                {change(rules(filesRule("", 30)), rules(filesRule("", 90))), "", ""},
		"the same, in another order":  {change(rules(filesRule("", 30), oldRule("", 7)), rules(oldRule("", 7), filesRule("", 30))), "", ""},
		"a new rule":                  {change(rules(), rules(filesRule("", 90))), "", " (files from for ever to 90 days)."},
		"a rule that is gone":         {change(rules(filesRule("", 90)), rules()), "", ""},
		"old versions, sooner":        {change(rules(oldRule("", 30)), rules(oldRule("", 7))), "", " (old versions from 30 days to 7 days)."},
		"both":                        {change(rules(filesRule("", 9), oldRule("", 30)), rules(filesRule("", 8), oldRule("", 7))), "", " (files from 9 days to 8 days; old versions from 30 days to 7 days)."},
		"a new folder":                {change(rules(filesRule("", 90)), rules(filesRule("", 90), filesRule("mail/", 7))), "", " (files in `mail/` from 90 days to 7 days)."},
		"a new folder, no sooner":     {change(rules(filesRule("", 7)), rules(filesRule("", 7), filesRule("mail/", 7))), "", ""},
		"a folder's rule is not mail": {change(rules(filesRule("mail/", 7)), rules(filesRule("mail/", 7), filesRule("mailbox/", 8))), "", " (files in `mailbox/` from for ever to 8 days)."},
		"the bucket, under a folder":  {change(rules(filesRule("mail/", 7)), rules(filesRule("mail/", 7), filesRule("", 30))), "", " (files from for ever to 30 days)."},
		"a folder that is gone":       {change(rules(filesRule("", 90), filesRule("mail/", 7)), rules(filesRule("", 90))), "", ""},
		"a rule that is turned off":   {change(rules(), rules(strings.Replace(filesRule("", 9), "Enabled", "Disabled", 1))), "", ""},
		"a rule that is turned on":    {change(rules(strings.Replace(filesRule("", 9), "Enabled", "Disabled", 1)), rules(filesRule("", 9))), "", " (files from for ever to 9 days)."},
		"for a tag":                   {change(rules(), rules(tagged)), "", " (files, for some of them, from for ever to 30 days)."},
		"for a tag, and then for all": {change(rules(tagged), rules(filesRule("", 30))), "", " (files from for ever to 30 days)."},
		"for all, and then for a tag": {change(rules(filesRule("", 30)), rules(tagged)), "", ""},
		"a date":                      {change(rules(), rules(strings.Replace(filesRule("", 0), `"date": null`, `"date": "2027-01-01T00:00:00Z"`, 1))), "", " (files, for some of them, from a date)."},
		"many folders": {change(rules(), rules(filesRule("a/", 1), filesRule("b/", 1), filesRule("c/", 1), filesRule("d/", 1), filesRule("e/", 1), filesRule("f/", 1), filesRule("g/", 1))), "",
			"files in `e/` from for ever to 1 day; 2 more)."},
		"no rules before, on a bucket that there is": {create(rules(oldRule("", 30))), "", " (old versions from for ever to 30 days)."},
		"a new bucket": {create(rules(oldRule("", 30))),
			`, {"address": "module.photos.aws_s3_bucket.this", "type": "aws_s3_bucket", "change": {"actions": ["create"], "before": null, "after": {"bucket": "demo-dev-photos-hunter2"}}}`, ""},
		"another new bucket": {create(rules(oldRule("", 30))),
			`, {"address": "module.x.aws_s3_bucket.this", "type": "aws_s3_bucket", "change": {"actions": ["create"], "before": null, "after": {"bucket": "demo-dev"}}}`, " (old versions from for ever to 30 days)."},
		"a bucket whose name is not known": {`"actions": ["create"], "before": null, "after": {` + rules(filesRule("", 1)) + `}, "after_unknown": {"bucket": true}`, "", ""},
		"not known": {`"actions": ["update"], "before": {` + bucket + rules() + `}, "after": {` + bucket + `"rule": [{"status": "Enabled", "expiration": [{}]}]}, "after_unknown": {"rule": [{"id": true, "expiration": [{"days": true}]}]}`, "",
			"the plan does not know all the new numbers)."},
		"no rule is known": {`"actions": ["update"], "before": {` + bucket + rules() + `}, "after": {` + bucket[:len(bucket)-2] + `}, "after_unknown": {"rule": true}`, "",
			" (the plan does not know all the new numbers)."},
		"only an id is not known": {`"actions": ["update"], "before": {` + bucket + rules() + `}, "after": {` + bucket + rules() + `}, "after_unknown": {"rule": [{"id": true, "transition": [{"days": true}]}]}`, "", ""},
		"sensitive":               {`"actions": ["update"], "before": {` + bucket + rules(filesRule("", 90)) + `}, "after": {` + bucket + rules(filesRule("secret/", 30)) + `}, "after_sensitive": {"rule": true}`, "", "."},
		"replaced":                {strings.Replace(change(rules(filesRule("", 90)), rules(filesRule("", 30))), `["update"]`, `["delete", "create"]`, 1), "", " (files from 90 days to 30 days)."},
		"no change":               {strings.Replace(change(rules(), rules()), `["update"]`, `["no-op"]`, 1), "", ""},
		"gone":                    {`"actions": ["delete"], "before": {` + bucket + rules(filesRule("", 90)) + `}, "after": null`, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t, sample())
			code, out := s.run("plan-summary.sh", "dev", "false", s.write("p.json",
				`{"resource_changes": [{"address": "module.photos.aws_s3_bucket_lifecycle_configuration.this", "type": "aws_s3_bucket_lifecycle_configuration", "change": {`+c.change+`}}`+c.more+`]}`))
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			if got := strings.Count(out, warning); got != 0 && c.want == "" || got != 1 && c.want != "" {
				t.Errorf("%d warnings:\n%s", got, out)
			}
			if c.want != "" && !strings.Contains(out, c.want+"\n") || strings.HasPrefix(c.want, " (") && !strings.Contains(out, config+c.want) {
				t.Errorf("want %s in\n%s", c.want, out)
			}
			mustNotContain(t, "summary", out, "hunter2", dataWarning)
			if name == "sensitive" {
				mustNotContain(t, "summary", out, "secret", "90", "30")
			}
		})
	}
}

// Versions are what brings a file back. To pause them looks like one resource less.
func TestPlanSummaryWarnsWhenVersionsArePaused(t *testing.T) {
	const (
		warning  = "**Warning:** this pauses the versions of a bucket, or may do so."
		enabled  = `{"bucket": "b", "versioning_configuration": [{"status": "Enabled"}]}`
		paused   = `{"bucket": "b", "versioning_configuration": [{"status": "Suspended"}]}`
		deleted  = `, {"address": "module.photos.aws_s3_bucket.this", "type": "aws_s3_bucket", "change": {"actions": ["delete"], "before": {"bucket": "BUCKET"}, "after": null}}`
		resource = "module.photos.aws_s3_bucket_versioning.this[0]"
	)
	for name, c := range map[string]struct {
		change, more string
		want         bool
	}{
		"gone":                 {`"actions": ["delete"], "before": ` + enabled + `, "after": null`, "", true},
		"with its bucket":      {`"actions": ["delete"], "before": ` + enabled + `, "after": null`, strings.Replace(deleted, "BUCKET", "b", 1), false},
		"with another bucket":  {`"actions": ["delete"], "before": ` + enabled + `, "after": null`, strings.Replace(deleted, "BUCKET", "c", 1), true},
		"suspended":            {`"actions": ["update"], "before": ` + enabled + `, "after": ` + paused, "", true},
		"not known":            {`"actions": ["update"], "before": ` + enabled + `, "after": {"bucket": "b", "versioning_configuration": [{}]}, "after_unknown": {"versioning_configuration": [{"status": true}]}`, "", true},
		"turned on":            {`"actions": ["update"], "before": ` + paused + `, "after": ` + enabled, "", false},
		"new":                  {`"actions": ["create"], "before": null, "after": ` + enabled, "", false},
		"gone, and was paused": {`"actions": ["delete"], "before": ` + paused + `, "after": null`, "", false},
		"forgotten":            {`"actions": ["forget"], "before": ` + enabled + `, "after": null`, "", false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t, sample())
			code, out := s.run("plan-summary.sh", "dev", "false", s.write("p.json",
				`{"resource_changes": [{"address": "`+resource+`", "type": "aws_s3_bucket_versioning", "change": {`+c.change+`}}`+c.more+`]}`))
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			if got := strings.Contains(out, warning) && strings.Contains(out, "until their time: `"+resource+"`."); got != c.want || !c.want && strings.Contains(out, warning) {
				t.Errorf("it warns: %v, want %v\n%s", got, c.want, out)
			}
			mustNotContain(t, "summary", out, dataWarning)
		})
	}
}

// Rows go with their table, whoever's module it is in, and nothing brings them back.
func TestPlanSummaryWarnsAboutTables(t *testing.T) {
	const (
		deleted = "**Warning:** this deletes or replaces a DynamoDB table, with all the rows in it: "
		loses   = "**Warning:** this turns off the deletion protection of a table, or may do so."
		on, off = `{"name": "hunter2", "deletion_protection_enabled": true}`, `{"name": "hunter2", "deletion_protection_enabled": false}`
		table   = "`module.main.aws_dynamodb_table.this`"
		custom  = "`module.news.aws_dynamodb_table.rows`"
	)
	for name, c := range map[string]struct {
		address, change       string
		wantDeleted, wantLoss bool
	}{
		"deleted":                {table, `"actions": ["delete"], "before": ` + on + `, "after": null`, true, false},
		"deleted, not protected": {table, `"actions": ["delete"], "before": ` + off + `, "after": null`, true, false},
		"replaced":               {table, `"actions": ["delete", "create"], "before": ` + on + `, "after": ` + on, true, false},
		"replaced, new first":    {table, `"actions": ["create", "delete"], "before": ` + on + `, "after": ` + off, true, false},
		"protection off":         {table, `"actions": ["update"], "before": ` + on + `, "after": ` + off, false, true},
		"protection not known":   {table, `"actions": ["update"], "before": ` + on + `, "after": {}, "after_unknown": {"deletion_protection_enabled": true}`, false, true},
		"protection on":          {table, `"actions": ["update"], "before": ` + off + `, "after": ` + on, false, false},
		"another change":         {table, `"actions": ["update"], "before": ` + on + `, "after": ` + on, false, false},
		"never protected":        {table, `"actions": ["update"], "before": ` + off + `, "after": ` + off, false, false},
		"no change":              {table, `"actions": ["no-op"], "before": ` + on + `, "after": ` + on, false, false},
		"new":                    {table, `"actions": ["create"], "before": null, "after": ` + off, false, false},
		"forgotten":              {table, `"actions": ["forget"], "before": ` + on + `, "after": null`, false, false},
		"deleted, a custom one":  {custom, `"actions": ["delete"], "before": ` + off + `, "after": null`, true, false},
		"off, a custom one":      {custom, `"actions": ["update"], "before": ` + on + `, "after": ` + off, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t, sample())
			s.write("rdk-managed/terraform/main.tf.json", `{"module": {"news": {"source": "../../terraform/news"}}}`)
			code, out := s.run("plan-summary.sh", "dev", "false", s.write("p.json",
				`{"resource_changes": [{"address": "`+strings.Trim(c.address, "`")+`", "type": "aws_dynamodb_table", "change": {`+c.change+`}}]}`))
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			if got := strings.Contains(out, deleted+c.address+"."); got != c.wantDeleted || strings.Contains(out, deleted) != c.wantDeleted {
				t.Errorf("it warns of a table that is deleted: %v, want %v\n%s", got, c.wantDeleted, out)
			}
			if got := strings.Contains(out, "with all its rows: "+c.address+"."); got != c.wantLoss || strings.Contains(out, loses) != c.wantLoss {
				t.Errorf("it warns of lost protection: %v, want %v\n%s", got, c.wantLoss, out)
			}
			mustNotContain(t, "summary", out, "hunter2", dataWarning) // one warning for one table
		})
	}
}

// AWS keeps no copy of vectors, and refuses to delete a vector bucket that has an index.
func TestPlanSummaryWarnsAboutVectorBuckets(t *testing.T) {
	const (
		deleted = "**Warning:** this deletes or replaces a vector bucket: "
		bucket  = "`module.search.aws_s3vectors_vector_bucket.this`"
		custom  = "`module.news.aws_s3vectors_vector_bucket.x`"
	)
	for name, c := range map[string]struct {
		address, actions string
		want             bool
	}{
		"deleted":               {bucket, `"delete"`, true},
		"replaced":              {bucket, `"delete", "create"`, true},
		"deleted, a custom one": {custom, `"delete"`, true},
		"another change":        {bucket, `"update"`, false},
		"new":                   {bucket, `"create"`, false},
		"forgotten":             {bucket, `"forget"`, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t, sample())
			s.write("rdk-managed/terraform/main.tf.json", `{"module": {"news": {"source": "../../terraform/news"}}}`)
			code, out := s.run("plan-summary.sh", "dev", "false", s.write("p.json",
				`{"resource_changes": [{"address": "`+strings.Trim(c.address, "`")+`", "type": "aws_s3vectors_vector_bucket", "change": {"actions": [`+c.actions+`], "before": {"vector_bucket_name": "hunter2"}}}]}`))
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			if strings.Contains(out, deleted+c.address+". While it has an index, AWS refuses that") != c.want || strings.Contains(out, deleted) != c.want {
				t.Errorf("want a warning: %v\n%s", c.want, out)
			}
			mustNotContain(t, "summary", out, "hunter2", dataWarning) // one warning for one bucket
		})
	}
}

// The address of a CDN goes with it. The pipeline goes by the same tag as for a queue.
func TestPlanSummaryWarnsAboutCDNs(t *testing.T) {
	const (
		deleted = "**Warning:** this deletes or replaces a CDN, and its address is then gone for good: "
		loses   = "**Warning:** this turns off the deletion protection of a CDN, or may do so."
		custom  = "module.news.aws_cloudfront_distribution.x"
	)
	for name, c := range map[string]struct {
		change                string
		address               string
		wantDeleted, wantLoss bool
	}{
		"deleted":                {cdnChange(cdnAddress, undeletableTags, "", "delete"), cdnAddress, true, false},
		"deleted, not protected": {cdnChange(cdnAddress, deletableTags, "", "delete"), cdnAddress, true, false},
		"replaced":               {cdnChange(cdnAddress, undeletableTags, undeletableTags, "delete", "create"), cdnAddress, true, false},
		"deleted, a custom one":  {cdnChange(custom, undeletableTags, "", "delete"), custom, true, false},
		"protection off":         {cdnChange(cdnAddress, undeletableTags, deletableTags, "update"), cdnAddress, false, true},
		"protection on":          {cdnChange(cdnAddress, deletableTags, undeletableTags, "update"), cdnAddress, false, false},
		"another change":         {cdnChange(cdnAddress, undeletableTags, undeletableTags, "update"), cdnAddress, false, false},
		"new":                    {cdnChange(cdnAddress, "", deletableTags, "create"), cdnAddress, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t, sample())
			s.write("rdk-managed/terraform/main.tf.json", `{"module": {"news": {"source": "../../terraform/news"}}}`)
			// The parts of rdk's own CDN go with it, and need no warning of their own.
			parts := ""
			if c.address == cdnAddress && c.wantDeleted {
				for _, part := range []string{"aws_cloudfront_function", "aws_cloudfront_origin_access_control", "aws_wafv2_web_acl", "aws_pricingplanmanager_subscription"} {
					parts += `, {"address": "module.site.` + part + `.this", "type": "` + part + `", "change": {"actions": ["delete"], "before": {}, "after": null}}`
				}
			}
			code, out := s.run("plan-summary.sh", "dev", "false", s.write("p.json", `{"resource_changes": [`+c.change+parts+`]}`))
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			if got := strings.Contains(out, deleted+"`"+c.address+"`."); got != c.wantDeleted || strings.Contains(out, deleted) != c.wantDeleted {
				t.Errorf("it warns of a CDN that is deleted: %v, want %v\n%s", got, c.wantDeleted, out)
			}
			if got := strings.Contains(out, "gone for good: `"+c.address+"`.") && strings.Contains(out, loses); got != c.wantLoss || strings.Contains(out, loses) != c.wantLoss {
				t.Errorf("it warns of lost protection: %v, want %v\n%s", got, c.wantLoss, out)
			}
			mustNotContain(t, "summary", out, "hunter2", dataWarning)
		})
	}
}

// A new name for a CDN that is there takes over its old address at once, and works a little later.
func TestPlanSummaryWarnsAboutTheNameOfACDN(t *testing.T) {
	const (
		gets, loses = "**Warning:** this gives a CDN that exists a domain name that it did not have: `", "**Warning:** this changes or removes a domain name of a CDN: `"
		app, www    = "app.example.com", "www.example.com"
		custom      = "module.news.aws_cloudfront_distribution.x"
		slow        = "The deployment will probably fail at its end"
	)
	certificate := func(address string, actions ...string) string {
		return ", " + change(address, "aws_acm_certificate", map[string]any{"domain_name": app}, nil, actions...)
	}
	const its = "module.site.aws_acm_certificate.this[0]"
	for name, c := range map[string]struct {
		change, address string
		gets, loses     bool
		slow            bool // AWS will hold the certificate for longer than the deployment waits
	}{
		"removed, and its certificate":       {cdnNamed(cdnAddress, undeletableTags, app, "", "update") + certificate(its, "delete"), cdnAddress, false, true, true},
		"changed, and its certificate":       {cdnNamed(cdnAddress, undeletableTags, app, www, "update") + certificate(its, "create", "delete"), cdnAddress, true, true, false},
		"removed, and another's certificate": {cdnNamed(cdnAddress, undeletableTags, app, "", "update") + certificate("module.people.aws_acm_certificate.login[0]", "delete"), cdnAddress, false, true, false},
		"deleted, and its certificate":       {cdnNamed(cdnAddress, undeletableTags, app, "-", "delete") + certificate(its, "delete"), cdnAddress, false, false, false},
		"a custom one, and its certificate":  {cdnNamed(custom, undeletableTags, app, "", "update") + certificate("module.news.aws_acm_certificate.x", "delete"), custom, false, true, true},
		"added":                              {cdnNamed(cdnAddress, undeletableTags, "", app, "update"), cdnAddress, true, false, false},
		"changed":                            {cdnNamed(cdnAddress, undeletableTags, app, www, "update"), cdnAddress, true, true, false},
		"removed":                            {cdnNamed(cdnAddress, undeletableTags, app, "", "update"), cdnAddress, false, true, false},
		"new":                                {cdnNamed(cdnAddress, undeletableTags, "-", app, "create"), cdnAddress, false, false, false},
		"deleted":                            {cdnNamed(cdnAddress, undeletableTags, app, "-", "delete"), cdnAddress, false, false, false},
		"another change":                     {cdnNamed(cdnAddress, undeletableTags, app, "App.example.com", "update"), cdnAddress, false, false, false},
		"added to a custom one":              {cdnNamed(custom, undeletableTags, "", app, "update"), custom, false, false, false},
		"a custom one loses it":              {cdnNamed(custom, undeletableTags, app, "", "update"), custom, false, true, false},
	} {
		s := newSandbox(t, sample())
		s.write("rdk-managed/terraform/main.tf.json", `{"module": {"site": {"source": "./modules/cdn"}, "news": {"source": "../../terraform/news"}}}`)
		code, out := s.run("plan-summary.sh", "dev", "false", s.write("p.json", planOf(c.change)))
		if code != 0 || strings.Contains(out, gets+c.address+"`.") != c.gets || strings.Contains(out, loses+c.address+"`.") != c.loses ||
			strings.Contains(out, gets) != c.gets || strings.Contains(out, loses) != c.loses || strings.Contains(out, slow) != c.slow {
			t.Errorf("%s: exit %d, gets one: %v, loses one: %v, fails at its end: %v\n%s", name, code, c.gets, c.loses, c.slow, out)
		}
		mustNotContain(t, name, out, "hunter2", app, www, dataWarning)
	}
}

// A secret goes with its value. The pipeline goes by the same tag as for a queue, and the rest of
// what counts as losing protection is tested there.
func TestPlanSummaryWarnsAboutSecrets(t *testing.T) {
	const (
		address = "`module.push-key.aws_secretsmanager_secret.this`"
		deleted = "**Warning:** this deletes or replaces a secret, with its value: " + address + "."
		loses   = "**Warning:** this turns off the deletion protection of a secret, or may do so."
		on, off = `{"name": "hunter2", "tags_all": {"Purpose": "hunter2"}}`, `{"name": "hunter2", "tags_all": {"rdk:deletable": "true"}}`
	)
	for name, c := range map[string]struct {
		change                string
		wantDeleted, wantLoss bool
	}{
		"deleted":        {`"actions": ["delete"], "before": ` + off + `, "after": null`, true, false},
		"replaced":       {`"actions": ["delete", "create"], "before": ` + on + `, "after": ` + on, true, false},
		"protection off": {`"actions": ["update"], "before": ` + on + `, "after": ` + off, false, true},
		"another change": {`"actions": ["update"], "before": ` + on + `, "after": ` + on, false, false},
		"new":            {`"actions": ["create"], "before": null, "after": ` + on, false, false},
	} {
		s := newSandbox(t, sample())
		s.write("rdk-managed/terraform/main.tf.json", `{"module": {"push-key": {"source": "../../terraform/push-key"}}}`)
		code, out := s.run("plan-summary.sh", "dev", "false", s.write("p.json",
			`{"resource_changes": [{"address": "`+strings.Trim(address, "`")+`", "type": "aws_secretsmanager_secret", "change": {`+c.change+`}}]}`))
		if code != 0 || strings.Contains(out, deleted) != c.wantDeleted || strings.Contains(out, loses) != c.wantLoss {
			t.Errorf("%s: exit %d:\n%s", name, code, out)
		}
		mustNotContain(t, name, out, "hunter2", dataWarning)
	}
}

// Whatever a key encrypted goes with it. It is protected as a secret is.
func TestPlanSummaryWarnsAboutEncryptionKeys(t *testing.T) {
	const (
		address = "`module.mail-key.aws_kms_key.this`"
		deleted = "**Warning:** this deletes or replaces an encryption key: " + address + "."
		loses   = "**Warning:** this turns off the deletion protection of an encryption key, or may do so."
		on, off = `{"description": "hunter2", "tags_all": {"Purpose": "hunter2"}}`, `{"description": "hunter2", "tags_all": {"rdk:deletable": "true"}}`
	)
	for name, c := range map[string]struct {
		change                string
		wantDeleted, wantLoss bool
	}{
		"deleted":        {`"actions": ["delete"], "before": ` + off + `, "after": null`, true, false},
		"protection off": {`"actions": ["update"], "before": ` + on + `, "after": ` + off, false, true},
		"another change": {`"actions": ["update"], "before": ` + on + `, "after": ` + on, false, false},
		"new":            {`"actions": ["create"], "before": null, "after": ` + on, false, false},
	} {
		s := newSandbox(t, sample())
		s.write("rdk-managed/terraform/main.tf.json", `{"module": {"mail-key": {"source": "../../terraform/mail-key"}}}`)
		code, out := s.run("plan-summary.sh", "dev", "false", s.write("p.json",
			`{"resource_changes": [{"address": "`+strings.Trim(address, "`")+`", "type": "aws_kms_key", "change": {`+c.change+`}}]}`))
		if code != 0 || strings.Contains(out, deleted) != c.wantDeleted || strings.Contains(out, loses) != c.wantLoss {
			t.Errorf("%s: exit %d:\n%s", name, code, out)
		}
		mustNotContain(t, name, out, "hunter2", dataWarning)
	}
}

// Messages go with their queue. Its protection is that it lacks a tag, so that is what counts,
// whoever's module it is in.
func TestPlanSummaryWarnsAboutQueues(t *testing.T) {
	const (
		deleted = "**Warning:** this deletes or replaces a queue, with all the messages in it: "
		loses   = "**Warning:** this turns off the deletion protection of a queue, or may do so."
		on, off = `{"name": "hunter2", "tags": {"Purpose": "hunter2"}, "tags_all": {"rdk:project": "acme"}}`, `{"name": "hunter2", "tags": {"rdk:deletable": "true"}, "tags_all": {"rdk:deletable": "true"}}`
		none    = `{"name": "hunter2", "tags": null, "tags_all": null}`
		main    = "`module.jobs.aws_sqs_queue.this`"
		aside   = "`module.jobs.aws_sqs_queue.set_aside[0]`"
		custom  = "`module.news.aws_sqs_queue.rows`"
	)
	for name, c := range map[string]struct {
		address, change       string
		wantDeleted, wantLoss bool
	}{
		"deleted":                {main, `"actions": ["delete"], "before": ` + on + `, "after": null`, true, false},
		"deleted, not protected": {main, `"actions": ["delete"], "before": ` + off + `, "after": null`, true, false},
		"the set-aside one":      {aside, `"actions": ["delete"], "before": ` + off + `, "after": null`, true, false},
		"replaced":               {main, `"actions": ["delete", "create"], "before": ` + on + `, "after": ` + on, true, false},
		"protection off":         {main, `"actions": ["update"], "before": ` + on + `, "after": ` + off, false, true},
		"off, with no tags":      {main, `"actions": ["update"], "before": ` + none + `, "after": ` + off, false, true},
		"protection not known":   {main, `"actions": ["update"], "before": ` + on + `, "after": {}, "after_unknown": {"tags_all": true}`, false, true},
		"one tag not known":      {main, `"actions": ["update"], "before": ` + on + `, "after": {}, "after_unknown": {"tags_all": {"rdk:deletable": true}}`, false, true},
		"another not known":      {main, `"actions": ["update"], "before": ` + on + `, "after": ` + on + `, "after_unknown": {"tags_all": {"x": true}}`, false, false},
		"protection on":          {main, `"actions": ["update"], "before": ` + off + `, "after": ` + on, false, false},
		"another change":         {main, `"actions": ["update"], "before": ` + on + `, "after": ` + on, false, false},
		"never protected":        {main, `"actions": ["update"], "before": ` + off + `, "after": ` + off, false, false},
		"no change":              {main, `"actions": ["no-op"], "before": ` + on + `, "after": ` + on, false, false},
		"new":                    {main, `"actions": ["create"], "before": null, "after": ` + off, false, false},
		"deleted, a custom one":  {custom, `"actions": ["delete"], "before": ` + on + `, "after": null`, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t, sample())
			s.write("rdk-managed/terraform/main.tf.json", `{"module": {"news": {"source": "../../terraform/news"}}}`)
			code, out := s.run("plan-summary.sh", "dev", "false", s.write("p.json",
				`{"resource_changes": [{"address": "`+strings.Trim(c.address, "`")+`", "type": "aws_sqs_queue", "change": {`+c.change+`}}]}`))
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			if got := strings.Contains(out, deleted+c.address+"."); got != c.wantDeleted || strings.Contains(out, deleted) != c.wantDeleted {
				t.Errorf("it warns of a queue that is deleted: %v, want %v\n%s", got, c.wantDeleted, out)
			}
			if got := strings.Contains(out, "with all its messages: "+c.address+"."); got != c.wantLoss || strings.Contains(out, loses) != c.wantLoss {
				t.Errorf("it warns of lost protection: %v, want %v\n%s", got, c.wantLoss, out)
			}
			mustNotContain(t, "summary", out, "hunter2", dataWarning) // one warning for one queue
		})
	}
}

// Events go with their bus, which has the same protection as a queue.
func TestPlanSummaryWarnsAboutEventBuses(t *testing.T) {
	const (
		deleted = "**Warning:** this deletes or replaces an event bus, with all the events that it keeps: "
		loses   = "**Warning:** this turns off the deletion protection of an event bus, or may do so."
		on, off = `{"name": "hunter2", "tags": {}, "tags_all": {"rdk:project": "acme"}}`, `{"name": "hunter2", "tags": {"rdk:deletable": "true"}, "tags_all": {"rdk:deletable": "true"}}`
		main    = "module.events.aws_eventbridgev2_event_bus.this"
		custom  = "module.news.aws_eventbridgev2_event_bus.rows"
	)
	for name, c := range map[string]struct {
		address, change       string
		wantDeleted, wantLoss bool
	}{
		"deleted":               {main, `"actions": ["delete"], "before": ` + on + `, "after": null`, true, false},
		"replaced":              {main, `"actions": ["delete", "create"], "before": ` + on + `, "after": ` + on, true, false},
		"protection off":        {main, `"actions": ["update"], "before": ` + on + `, "after": ` + off, false, true},
		"protection not known":  {main, `"actions": ["update"], "before": ` + on + `, "after": {}, "after_unknown": {"tags_all": true}`, false, true},
		"protection on":         {main, `"actions": ["update"], "before": ` + off + `, "after": ` + on, false, false},
		"another change":        {main, `"actions": ["update"], "before": ` + on + `, "after": ` + on, false, false},
		"new":                   {main, `"actions": ["create"], "before": null, "after": ` + off, false, false},
		"deleted, a custom one": {custom, `"actions": ["delete"], "before": ` + on + `, "after": null`, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t, sample())
			s.write("rdk-managed/terraform/main.tf.json", `{"module": {"news": {"source": "../../terraform/news"}}}`)
			code, out := s.run("plan-summary.sh", "dev", "false", s.write("p.json",
				`{"resource_changes": [{"address": "`+c.address+`", "type": "aws_eventbridgev2_event_bus", "change": {`+c.change+`}}]}`))
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			if got := strings.Contains(out, deleted+"`"+c.address+"`."); got != c.wantDeleted || strings.Contains(out, deleted) != c.wantDeleted {
				t.Errorf("it warns of a bus that is deleted: %v, want %v\n%s", got, c.wantDeleted, out)
			}
			if got := strings.Contains(out, "with all its events: `"+c.address+"`."); got != c.wantLoss || strings.Contains(out, loses) != c.wantLoss {
				t.Errorf("it warns of lost protection: %v, want %v\n%s", got, c.wantLoss, out)
			}
			mustNotContain(t, "summary", out, "hunter2", dataWarning) // one warning for one bus
		})
	}
}

// Terraform puts no order in a route that goes and the one that takes over its requests. So those may
// fail for a moment: when web pages are first listed for a live API, or no longer (DD-57), and
// when a path's variable gets another name.
func TestPlanSummaryWarnsWhenACallMayBeAwayForAMoment(t *testing.T) {
	t.Parallel()
	const warning = "**Warning:** requests of these calls of an API may fail for a moment, as their routes are deleted and made again: "
	type route struct{ api, before, after string }
	for name, c := range map[string]struct {
		routes []route
		want   string // the calls, or nothing at all
	}{
		"web pages are listed":          {[]route{{"a", "ANY /v1/{path+}", ""}, {"a", "", "GET /v1/{path+}"}, {"a", "", "PUT /v1/{path+}"}}, "`ANY /v1/{path+}`."},
		"and no longer":                 {[]route{{"a", "", "ANY /v1/{path+}"}, {"a", "GET /v1/{path+}", ""}, {"a", "PUT /v1/{path+}", ""}}, "`GET /v1/{path+}`, `PUT /v1/{path+}`."},
		"a variable gets another name":  {[]route{{"a", "GET /threads/{id}", ""}, {"a", "", "GET /threads/{thread}"}}, "`GET /threads/{id}`."},
		"a route is replaced":           {[]route{{"a", "GET /threads", "GET /threads"}}, "`GET /threads`."},
		"another method":                {[]route{{"a", "GET /threads", ""}, {"a", "", "POST /threads"}}, ""},
		"another path":                  {[]route{{"a", "GET /threads", ""}, {"a", "", "GET /thread"}}, ""},
		"one segment, and then the all": {[]route{{"a", "GET /threads/{id}", ""}, {"a", "", "GET /threads/{id+}"}}, ""},
		"another API":                   {[]route{{"a", "GET /threads", ""}, {"b", "", "GET /threads"}}, ""},
		"the first deployment":          {[]route{{"a", "", "ANY /v1/{path+}"}, {"a", "", "GET /v1/a"}}, ""},
		"all go":                        {[]route{{"a", "ANY /v1/{path+}", ""}, {"a", "GET /v1/a", ""}}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var changes []map[string]any
			for _, r := range c.routes {
				change := map[string]any{"before": nil, "after": nil}
				var actions []string
				if r.before != "" {
					actions, change["before"] = append(actions, "delete"), map[string]any{"api_id": r.api, "route_key": r.before}
				}
				if r.after != "" {
					actions, change["after"] = append(actions, "create"), map[string]any{"api_id": r.api, "route_key": r.after}
				}
				change["actions"] = actions
				changes = append(changes, map[string]any{"address": fmt.Sprintf("module.core.aws_apigatewayv2_route.this[%q]", r.before+r.after), "type": "aws_apigatewayv2_route", "change": change})
			}
			plan, err := json.Marshal(map[string]any{"resource_changes": changes})
			if err != nil {
				t.Fatal(err)
			}
			s := newSandbox(t, sample())
			code, out := s.run("plan-summary.sh", "dev", "false", s.write("p.json", string(plan)))
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			if c.want == "" {
				mustNotContain(t, "summary", out, "may fail for a moment")
			} else {
				mustContain(t, "summary", out, warning+c.want)
			}
		})
	}
}

// A custom module can mark a route's key as sensitive. Then only the resource is named.
func TestPlanSummaryHidesASensitiveRoute(t *testing.T) {
	t.Parallel()
	for _, marked := range []string{`{"route_key": true}`, `true`} {
		s := newSandbox(t, sample())
		code, out := s.run("plan-summary.sh", "dev", "false", s.write("p.json", `{"resource_changes": [
			{"address": "module.news.aws_apigatewayv2_route.old", "type": "aws_apigatewayv2_route", "change": {"actions": ["delete"], "before": {"api_id": "a", "route_key": "ANY /hunter2"}, "after": null, "before_sensitive": `+marked+`}},
			{"address": "module.news.aws_apigatewayv2_route.new", "type": "aws_apigatewayv2_route", "change": {"actions": ["create"], "before": null, "after": {"api_id": "a", "route_key": "GET /hunter2"}, "after_sensitive": `+marked+`}}]}`))
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		mustContain(t, "summary", out, "made again: `module.news.aws_apigatewayv2_route.old`.")
		mustNotContain(t, "summary", out, "hunter2")
	}
}

// An administrator stops a queue with AWS's switch, and no deployment touches that. So each plan says
// so, also one with nothing to change, or it would be forgotten.
func TestPlanSummarySaysWhichQueuesAreStopped(t *testing.T) {
	t.Parallel()
	const (
		stopped = "he queue `summaries` is stopped: its trigger is switched off in AWS. "
		leaves  = "The queue `summaries` is stopped: its trigger is switched off in AWS. This deployment leaves it so.\n"
		again   = "**Warning:** the queue `summaries` is stopped: its trigger is switched off in AWS. This deployment makes a new trigger, which is switched on, so the queue starts again.\n"
		deletes = "**Warning:** the queue `summaries` is stopped: its trigger is switched off in AWS. This deployment deletes that trigger."
		trigger = "module.summaries.aws_lambda_event_source_mapping.this[0]"
		off, on = `{"enabled": false, "uuid": "hunter2"}`, `{"enabled": true, "uuid": "hunter2"}`
		rdks    = `"./modules/queue"`
	)
	aside := func(actions string) string {
		return `, {"address": "module.summaries.aws_sqs_queue.set_aside[0]", "type": "aws_sqs_queue", "change": {"actions": [` + actions + `], "before": {"name": "hunter2"}}}`
	}
	for name, c := range map[string]struct {
		source, address, change, more string // no source: the definition is gone
		want                          []string
	}{
		"no change":               {rdks, trigger, `"actions": ["no-op"], "before": ` + off + `, "after": ` + off, "", []string{"No changes.\n\n" + leaves}},
		"another change":          {rdks, trigger, `"actions": ["update"], "before": ` + off + `, "after": ` + off, "", []string{"1 to change", leaves}},
		"replaced":                {rdks, trigger, `"actions": ["delete", "create"], "before": ` + off + `, "after": ` + on, "", []string{again}},
		"replaced, new first":     {rdks, trigger, `"actions": ["create", "delete"], "before": ` + off + `, "after": ` + on, "", []string{again}},
		"the connection is gone":  {rdks, trigger, `"actions": ["delete"], "before": ` + off + `, "after": null`, aside(`"delete"`), []string{deletes}},
		"the definition is gone":  {"", trigger, `"actions": ["delete"], "before": ` + off + `, "after": null`, aside(`"delete"`), []string{deletes}},
		"another kind now":        {`"./modules/s3-bucket"`, trigger, `"actions": ["delete"], "before": ` + off + `, "after": null`, aside(`"delete"`), []string{deletes}},
		"never a queue":           {`"./modules/s3-bucket"`, trigger, `"actions": ["delete"], "before": ` + off + `, "after": null`, "", nil},
		"it runs":                 {rdks, trigger, `"actions": ["no-op"], "before": ` + on + `, "after": ` + on, "", nil},
		"it runs, and is deleted": {rdks, trigger, `"actions": ["delete"], "before": ` + on + `, "after": null`, "", nil},
		"new":                     {rdks, trigger, `"actions": ["create"], "before": null, "after": ` + on, "", nil},
		"sensitive":               {rdks, trigger, `"actions": ["no-op"], "before": ` + off + `, "after": ` + off + `, "before_sensitive": {"enabled": true}`, "", nil},
		"a custom module's":       {`"../../terraform/summaries"`, trigger, `"actions": ["no-op"], "before": ` + off + `, "after": ` + off, aside(`"no-op"`), nil},
		"a custom one, gone":      {"", trigger, `"actions": ["delete"], "before": ` + off + `, "after": null`, "", nil},
		"a custom one with a queue, gone": {"", trigger, `"actions": ["delete"], "before": ` + off + `, "after": null`,
			aside(`"delete"`) + `, {"address": "module.summaries.aws_db_instance.this", "type": "aws_db_instance", "change": {"actions": ["delete"]}}`, nil},
		"a table's relay":  {`"./modules/dynamodb-table"`, "module.summaries.aws_lambda_event_source_mapping.waiting[0]", `"actions": ["no-op"], "before": ` + off + `, "after": ` + off, "", nil},
		"deeper in rdk's?": {rdks, "module.summaries.module.x.aws_lambda_event_source_mapping.this[0]", `"actions": ["no-op"], "before": ` + off + `, "after": ` + off, "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, sample())
			modules := ""
			if c.source != "" {
				modules = `"summaries": {"source": ` + c.source + `}`
			}
			s.write("rdk-managed/terraform/main.tf.json", `{"module": {`+modules+`}}`)
			address, _ := json.Marshal(c.address)
			code, out := s.run("plan-summary.sh", "dev", "false", s.write("p.json",
				`{"resource_changes": [{"address": `+string(address)+`, "type": "aws_lambda_event_source_mapping", "change": {`+c.change+`}}`+c.more+`]}`))
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			mustContain(t, "summary", out, c.want...)
			if n := strings.Count(out, stopped); n != min(len(c.want), 1) {
				t.Errorf("it says %d times that the queue is stopped:\n%s", n, out)
			}
			mustNotContain(t, "summary", out, "hunter2")
		})
	}
}

func TestPlanSummaryCutsAListOfStoppedQueues(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, sample())
	var modules, changes []string
	for i := range 150 {
		name := fmt.Sprintf("q%d-%s", i, strings.Repeat("x", 100))
		modules = append(modules, fmt.Sprintf(`%q: {"source": "./modules/queue"}`, name))
		changes = append(changes, fmt.Sprintf(`{"address": "module.%s.aws_lambda_event_source_mapping.this[0]", "type": "aws_lambda_event_source_mapping", "change": {"actions": ["no-op"], "before": {"enabled": false}, "after": {"enabled": false}}}`, name))
	}
	s.write("rdk-managed/terraform/main.tf.json", `{"module": {`+strings.Join(modules, ",")+`}}`)
	code, out := s.run("plan-summary.sh", "dev", "false", s.write("p.json", `{"resource_changes": [`+strings.Join(changes, ",")+`]}`))
	if shown := strings.Count(out, "is stopped: "); code != 0 || shown == 0 || len(out) > 6000 || !strings.Contains(out, fmt.Sprintf("And %d more queues are stopped.", 150-shown)) {
		t.Errorf("exit %d, %d bytes:\n%s", code, len(out), out)
	}
}

// A lock cannot be undone, and with one in compliance mode a wrong number of days cannot be put
// right. A lock that goes, or gets weaker, leaves new files with less than there was.
func TestPlanSummaryWarnsOfLocks(t *testing.T) {
	const (
		resource  = "module.photos.aws_s3_bucket_object_lock_configuration.this[0]"
		permanent = "**Warning:** this locks the new files of a bucket, and that is permanent"
		strict    = "**Warning:** nobody can delete a new file of this bucket for good before its days are over"
		weaker    = "**Warning:** this locks the new files of a bucket for a shorter time than now, or less strictly, or no longer, or may do so."
		deleted   = `, {"address": "module.photos.aws_s3_bucket.this", "type": "aws_s3_bucket", "change": {"actions": ["delete", "create"], "before": {"bucket": "b"}, "after": {"bucket": "b2"}}}`
	)
	lock := func(mode string, days int) string {
		return fmt.Sprintf(`{"bucket": "b", "rule": [{"default_retention": [{"mode": %q, "days": %d, "years": null, "default_event_hold": []}]}]}`, mode, days)
	}
	change := func(action, before, after string) string {
		return `"actions": ` + action + `, "before": ` + before + `, "after": ` + after
	}
	const create, update, gone = `["create"]`, `["update"]`, `["delete"]`
	for name, c := range map[string]struct {
		change, more string
		want         map[string]string // the warnings, with what each ends in
	}{
		"new":             {change(create, "null", lock("GOVERNANCE", 1)), "", map[string]string{permanent: " (1 day, governance)."}},
		"new, and strict": {change(create, "null", lock("COMPLIANCE", 3650)), "", map[string]string{permanent: " (3650 days, compliance).", strict: " (3650 days)."}},
		"in years":        {change(create, "null", `{"rule": [{"default_retention": [{"mode": "GOVERNANCE", "days": null, "years": 2}]}]}`), "", map[string]string{permanent: " (730 days, governance)."}},
		// The provider's state has zero days for a lock in years, and not null.
		"in years, gone":  {change(gone, `{"rule": [{"default_retention": [{"mode": "GOVERNANCE", "days": 0, "years": 2}]}]}`, "null"), "", map[string]string{weaker: " (no lock)."}},
		"longer":          {change(update, lock("GOVERNANCE", 1), lock("GOVERNANCE", 30)), "", nil},
		"shorter":         {change(update, lock("GOVERNANCE", 30), lock("GOVERNANCE", 1)), "", map[string]string{weaker: " (from 30 days to 1 day)."}},
		"now strict":      {change(update, lock("GOVERNANCE", 30), lock("COMPLIANCE", 30)), "", map[string]string{strict: " (30 days)."}},
		"longer, strict":  {change(update, lock("COMPLIANCE", 30), lock("COMPLIANCE", 300)), "", map[string]string{strict: " (300 days)."}},
		"shorter, strict": {change(update, lock("COMPLIANCE", 30), lock("COMPLIANCE", 3)), "", map[string]string{weaker: " (from 30 days to 3 days)."}},
		"less strict": {change(update, lock("COMPLIANCE", 30), lock("GOVERNANCE", 60)), "",
			map[string]string{weaker: " (from 30 days to 60 days, and from compliance to governance)."}},
		"removed":         {change(gone, lock("GOVERNANCE", 30), "null"), "", map[string]string{weaker: " (no lock)."}},
		"rule removed":    {change(update, lock("GOVERNANCE", 30), `{"bucket": "b", "rule": []}`), "", map[string]string{weaker: " (no lock)."}},
		"with its bucket": {change(gone, lock("GOVERNANCE", 30), "null"), deleted, nil},
		"on a new bucket": {change(`["delete", "create"]`, lock("GOVERNANCE", 30), lock("GOVERNANCE", 30)), deleted, nil},
		"forgotten":       {change(`["forget"]`, lock("GOVERNANCE", 30), "null"), "", nil},
		"not known, new":  {change(create, "null", `{"rule": [{"default_retention": [{"mode": "GOVERNANCE"}]}]}`) + `, "after_unknown": {"rule": [{"default_retention": [{"days": true}]}]}`, "", map[string]string{permanent: " (the plan does not know for how long)."}},
		"not known":       {change(update, lock("GOVERNANCE", 30), `{"rule": [{"default_retention": [{"mode": "GOVERNANCE"}]}]}`) + `, "after_unknown": {"rule": [{"default_retention": [{"days": true}]}]}`, "", map[string]string{weaker: " (from 30 days, and the plan does not know the new lock)."}},
		"sensitive":       {change(update, lock("GOVERNANCE", 30), lock("GOVERNANCE", 1)) + `, "before_sensitive": {"rule": true}`, "", map[string]string{weaker: "`" + resource + "`."}},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSandbox(t, sample())
			code, out := s.run("plan-summary.sh", "dev", "false", s.write("p.json",
				`{"resource_changes": [{"address": "`+resource+`", "type": "aws_s3_bucket_object_lock_configuration", "change": {`+c.change+`}}`+c.more+`]}`))
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, out)
			}
			for _, w := range []string{permanent, strict, weaker} {
				var line string
				for _, l := range strings.Split(out, "\n") {
					if strings.HasPrefix(l, w) {
						line = l
					}
				}
				ends, want := c.want[w]
				if (line != "") != want || !strings.HasSuffix(line, ends) || want && !strings.Contains(line, "`"+resource+"`") {
					t.Errorf("%q\nwant it: %v, with %q", line, want, ends)
				}
			}
			mustNotContain(t, "summary", out, dataWarning)
		})
	}
}
