package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/dynamodbtable"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/kind/rawterraform"
	"github.com/jarrod-lowe/rdk/internal/kind/s3bucket"
	"github.com/jarrod-lowe/rdk/internal/kind/vectorbucket"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/perm"
)

// The policy that a function gets, as Terraform itself makes it: every placeholder
// filled in, IAM's own variables left alone, and nothing that an output or a condition
// holds able to end the text it is in.
func TestTerraformMakesThePolicyOfAccess(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	const statements = `permissions:
  - Effect: Allow
    Action: [dynamodb:Query, dynamodb:GetItem]
    Resource: ["${outputs.table_arn}", "${outputs.table_arn}/index/*"]
  - Effect: Allow
    Action: s3:GetObject
    Resource: "arn:aws:s3:::${prefix}-x/${project}/${environment}/${aws:userid}/${*}/%{y}/$z"
    Condition: { StringLike: { "aws:PrincipalArn": "arn:aws:iam::${account}:role/${region}/a\"b\\c<&>" } }
`
	node, _, err := perm.FromYAML([]byte(statements), perm.Field)
	if err != nil {
		t.Fatal(err)
	}
	parsed, problems := perm.ParseAccess(node, "access.x.statements")
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	policy, err := perm.ConsumerPolicy(parsed)
	if err != nil {
		t.Fatal(err)
	}
	expression, err := perm.Terraform(policy, "my-table", "acme")
	if err != nil {
		t.Fatal(err)
	}
	root, err := json.Marshal(map[string]any{
		"variable": map[string]any{
			"environment": map[string]any{"default": map[string]string{"name": "dev"}},
			"deployment":  map[string]any{"default": map[string]string{"account": "111122223333", "region": "eu-west-1", "alarm_topic": "arn:aws:sns:eu-west-1:111122223333:on-call"}},
		},
		"module": map[string]any{"my-table": map[string]string{"source": "./table"}},
		"output": map[string]any{"policy": map[string]string{"value": "${" + expression + "}"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"main.tf.json":     string(root),
		"table/outputs.tf": "output \"table_arn\" {\n  value = \"arn:x\\\",\\\"Action\\\":\\\"*\"\n}\n",
	})
	runTerraform(t, tf, dir, "init", "-input=false", "-no-color")
	runTerraform(t, tf, dir, "apply", "-auto-approve", "-input=false", "-no-color")
	out, err := terraformOutput(terraformCommand(tf, dir, "output", "-raw", "policy"))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	type statement struct {
		Sid, Effect, Action string
		Resource, Condition any
	}
	var got struct {
		Version   string
		Statement []statement
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	const table = `arn:x","Action":"*`
	both := []any{table, table + "/index/*"}
	want := map[string]statement{
		"dynamodb:Query":   {Resource: both},
		"dynamodb:GetItem": {Resource: both},
		"s3:GetObject": {Resource: "arn:aws:s3:::acme-dev-x/acme/dev/${aws:userid}/${*}/%{y}/$z",
			Condition: map[string]any{"StringLike": map[string]any{"aws:PrincipalArn": `arn:aws:iam::111122223333:role/eu-west-1/a"b\c<&>`}}},
	}
	if got.Version != "2012-10-17" || len(got.Statement) != len(want) {
		t.Fatalf("%s", out)
	}
	for _, s := range got.Statement {
		w := want[s.Action]
		w.Sid, w.Effect, w.Action = s.Sid, "Allow", s.Action
		if s.Sid == "" || !reflect.DeepEqual(s, w) {
			t.Errorf("got  %+v\nwant %+v", s, w)
		}
	}
}

// A connection's conditions get to IAM by both ways: the statements that a function's
// module makes a policy of, and the finished policy that a module of the user's gets.
func TestTerraformMakesThePolicyOfAConnectionWithConditions(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	var rendered []offer.Rendered
	for _, c := range []struct {
		target   kind.Offerer
		settings map[string]any
	}{
		{s3bucket.New(), map[string]any{"profile": "add-only", "folder": "mail"}},
		{s3bucket.New(), map[string]any{"profile": "read-only", "folder": "it's/(new) a&b"}},
		{dynamodbtable.New(), map[string]any{"profile": "read-only", "rows": []string{"LOGIN#*", "ACCTS"}}},
		{vectorbucket.New(), map[string]any{"profile": "fill", "index": "notes-*"}},
	} {
		effects, err := c.target.Effects("photos", nil, c.settings, nil, []offer.Capability{offer.Principal})
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range effects {
			r, err := e.Render(func(output, suffix string) string { return "${module.photos." + output + "}" + suffix })
			if err != nil {
				t.Fatal(err)
			}
			rendered = append(rendered, r.WithSource("photos"))
		}
	}
	function, err := lambda.New().ConnectionInputs(rendered)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := rawterraform.New().ConnectionInputs(rendered)
	if err != nil {
		t.Fatal(err)
	}
	root, err := json.Marshal(map[string]any{
		"module": map[string]any{
			"photos": map[string]any{"source": "./photos"},
			"fn":     map[string]any{"source": "./fn", "policy_statements": function["policy_statements"]},
		},
		"output": map[string]any{
			"function": map[string]any{"value": "${module.fn.json}"},
			"raw":      map[string]any{"value": raw["photos"].(map[string]any)["policy_json"]},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Only the part of the function's module that makes the policy: the rest needs AWS.
	part := func(file, start string) string {
		b, err := fs.ReadFile(lambda.New().ModuleFS(), file)
		if err != nil {
			t.Fatal(err)
		}
		text := string(b)
		i := strings.Index(text, start)
		if i < 0 {
			t.Fatalf("%s has no %s", file, start)
		}
		return text[i:i+strings.Index(text[i:], "\n}\n")] + "\n}\n"
	}
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"main.tf.json":      string(root),
		"pin.tf.json":       pinnedProvider,
		"provider.tf":       "provider \"aws\" {\n  region = \"ap-southeast-2\"\n  access_key = \"none\"\n  secret_key = \"none\"\n  skip_credentials_validation = true\n  skip_requesting_account_id = true\n  skip_metadata_api_check = true\n}\n",
		"photos/outputs.tf": "output \"arn\" {\n  value = \"arn:aws:s3:::b\"\n}\n",
		"fn/main.tf": part("main.tf", `data "aws_iam_policy_document" "connections"`) + part("variables.tf", `variable "policy_statements"`) +
			"output \"json\" {\n  value = data.aws_iam_policy_document.connections.json\n}\n",
	})
	initTerraform(t, tf, dir)
	runTerraform(t, tf, dir, "apply", "-auto-approve", "-input=false", "-no-color")

	// In IAM a list of one is the same as what it holds, and the order means nothing.
	one := func(v any) any {
		if l, ok := v.([]any); ok {
			if len(l) == 1 {
				return l[0]
			}
			slices.SortFunc(l, func(a, b any) int { return strings.Compare(a.(string), b.(string)) })
		}
		return v
	}
	want := []string{
		`s3:PutObject arn:aws:s3:::b/mail/* map[Null:map[s3:if-none-match:false]]`,
		`s3:PutObject arn:aws:s3:::b/mail/* map[Bool:map[s3:ObjectCreationOperation:false]]`,
		`s3:AbortMultipartUpload arn:aws:s3:::b/mail/* map[]`,
		`s3:GetObject arn:aws:s3:::b/it's/(new) a&b/* map[]`,
		`s3:ListBucket arn:aws:s3:::b map[StringLike:map[s3:prefix:it's/(new) a&b/*]]`,
		// The table's own ARN would be here: the target in this test is one, called photos.
		`[dynamodb:BatchGetItem dynamodb:ConditionCheckItem dynamodb:GetItem dynamodb:Query] arn:aws:s3:::b map[ForAllValues:StringLike:map[dynamodb:LeadingKeys:[ACCTS LOGIN#*]] Null:map[dynamodb:LeadingKeys:false]]`,
		`[s3vectors:DeleteVectors s3vectors:GetIndex s3vectors:PutVectors] arn:aws:s3:::b/index/notes-* map[]`,
	}
	for _, output := range []string{"function", "raw"} {
		out, err := terraformOutput(terraformCommand(tf, dir, "output", "-raw", output))
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		var doc struct {
			Statement []struct {
				Effect           string
				Action, Resource any
				Condition        map[string]map[string]any
			}
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		var got []string
		for _, s := range doc.Statement {
			for _, keys := range s.Condition {
				for k := range keys {
					keys[k] = one(keys[k])
				}
			}
			if s.Effect != "Allow" {
				t.Errorf("%s: %+v", output, s)
			}
			got = append(got, fmt.Sprintf("%v %v %v", one(s.Action), one(s.Resource), s.Condition))
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\ngot  %q\nwant %q", output, got, want)
		}
	}
}
