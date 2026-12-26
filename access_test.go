package main

import (
	"encoding/json"
	"reflect"
	"testing"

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
			"deployment":  map[string]any{"default": map[string]string{"account": "111122223333", "region": "eu-west-1"}},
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
