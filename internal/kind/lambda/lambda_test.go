package lambda

import (
	"fmt"
	"io/fs"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/schema"
)

func TestName(t *testing.T) {
	if got := New().Name(); got != "lambda" {
		t.Errorf("Name() = %q, want lambda", got)
	}
}

func TestSchemaFields(t *testing.T) {
	s := New().Schema()
	type want struct {
		typ      schema.FieldType
		required bool
		min, max *int
	}
	ip := func(n int) *int { return &n }
	cases := map[string]want{
		"name":               {schema.IdentifierType, true, nil, nil},
		"description":        {schema.StringType, true, nil, nil},
		"input":              {schema.TypeRefType, false, nil, nil},
		"output":             {schema.TypeRefType, false, nil, nil},
		"size_policy":        {schema.IdentifierType, false, nil, nil},
		"memory_mb":          {schema.IntType, false, ip(128), ip(10240)},
		"timeout_seconds":    {schema.IntType, false, ip(1), ip(900)},
		"log_retention_days": {schema.IntType, false, nil, nil},
		"alarm_policy":       {schema.IdentifierType, false, nil, nil},
		"variables":          {schema.MapType, false, nil, nil},

		"data_classification": {schema.IdentifierType, false, nil, nil},
	}
	if len(s.Fields) != len(cases) {
		t.Errorf("schema has %d fields, want %d", len(s.Fields), len(cases))
	}
	for name, w := range cases {
		f, ok := s.Field(name)
		if !ok {
			t.Errorf("missing field %q", name)
			continue
		}
		if f.Type != w.typ || f.Required != w.required {
			t.Errorf("%s: type/required = %s/%v, want %s/%v", name, f.Type, f.Required, w.typ, w.required)
		}
		if !reflect.DeepEqual(f.Min, w.min) || !reflect.DeepEqual(f.Max, w.max) {
			t.Errorf("%s: bounds differ from want", name)
		}
		if f.Description == "" || f.Example == "" {
			t.Errorf("%s: description and example are both required (DD-13)", name)
		}
	}
}

func TestInputOutputChoicesAreTheAWSTypes(t *testing.T) {
	s := New().Schema()
	for _, n := range []string{"input", "output"} {
		f, _ := s.Field(n)
		if !reflect.DeepEqual(f.Choices, AWSTypeNames()) {
			t.Errorf("%s choices = %v, want %v", n, f.Choices, AWSTypeNames())
		}
	}
}

func TestAWSTypesSortedAndComplete(t *testing.T) {
	names := AWSTypeNames()
	if !sort.StringsAreSorted(names) {
		t.Errorf("names not sorted: %v", names)
	}
	want := map[string]string{
		"S3Event":                  "events.S3Event",
		"SQSEvent":                 "events.SQSEvent",
		"SNSEvent":                 "events.SNSEvent",
		"EventBridgeEvent":         "events.CloudWatchEvent",
		"APIGatewayV2HTTPRequest":  "events.APIGatewayV2HTTPRequest",
		"APIGatewayV2HTTPResponse": "events.APIGatewayV2HTTPResponse",
	}
	if len(names) != len(want) {
		t.Errorf("got %d types, want %d", len(names), len(want))
	}
	for n, expr := range want {
		got, ok := AWSType(n)
		if !ok {
			t.Errorf("missing %s", n)
			continue
		}
		if got.GoType != expr || got.ImportPath != "github.com/aws/aws-lambda-go/events" {
			t.Errorf("%s = %+v, want %s from aws-lambda-go/events", n, got, expr)
		}
	}
	if _, ok := AWSType("Nope"); ok {
		t.Error("AWSType(Nope) found something")
	}
}

func TestSnakeCase(t *testing.T) {
	for in, want := range map[string]string{
		"ResizeRequest": "resize_request",
		"HTTPRequest":   "http_request",
		"S3Object":      "s3_object",
		"Handler":       "handler",
		"HandlerV2":     "handler_v2",
	} {
		if got := SnakeCase(in); got != want {
			t.Errorf("SnakeCase(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestModuleCallAppliesDefaults(t *testing.T) {
	attrs := map[string]any{
		"name": "thumbnailer", "description": "Makes thumbnails",
		"input":  schema.TypeRef{Type: "ResizeRequest"},
		"output": schema.TypeRef{Type: "ResizeResult"},
	}
	got, err := New().ModuleCall(attrs)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"description": "Makes thumbnails",
		"memory_mb":   128, "timeout_seconds": 10,
		"environment": "${var.environment}",
		"zip_path":    "${path.module}/../../.rdk/build/thumbnailer.zip",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ModuleCall = %v, want %v", got, want)
	}
	got["description"] = "mutated"
	if attrs["description"] != "Makes thumbnails" {
		t.Error("ModuleCall aliased attrs")
	}
}

// With nothing said, the module's own default holds, and main.tf.json has no value.
func TestLogRetentionDefaultIsTheModules(t *testing.T) {
	b, err := fs.ReadFile(New().ModuleFS(), "variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf(`variable "log_retention_days" { type = number default = %d `, defaultLogRetentionDays)
	if !strings.Contains(strings.Join(strings.Fields(string(b)), " "), want) {
		t.Errorf("variables.tf has no %s", want)
	}
}

func TestModuleCallPassesExplicitValues(t *testing.T) {
	got, err := New().ModuleCall(map[string]any{
		"name": "t", "description": "d", "memory_mb": 256, "timeout_seconds": 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got["memory_mb"] != 256 || got["timeout_seconds"] != 30 {
		t.Errorf("explicit values lost: %v", got)
	}
	for _, k := range []string{"input", "output"} {
		if _, ok := got[k]; ok {
			t.Errorf("%s must not reach the module", k)
		}
	}
}

func TestModuleFSHasExpectedFiles(t *testing.T) {
	var got []string
	err := fs.WalkDir(New().ModuleFS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			got = append(got, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(got)
	if want := []string{"classification.tf", "main.tf", "outputs.tf", "regions.tf", "variables.tf"}; !reflect.DeepEqual(got, want) {
		t.Errorf("module files = %v, want %v", got, want)
	}
}

func TestTypeFileName(t *testing.T) {
	for in, want := range map[string]string{
		"ResizeRequest": "resize_request_type.go",
		"MainTest":      "main_test_type.go", // never a _test.go file
		"FooWindows":    "foo_windows_type.go",
	} {
		if got := TypeFileName(in); got != want {
			t.Errorf("TypeFileName(%q) = %q, want %q", in, got, want)
		}
	}
}

func attrsWith(over map[string]any) map[string]any {
	a := map[string]any{
		"name": "thumbnailer", "description": "d",
		"input":  schema.TypeRef{Type: "ResizeRequest"},
		"output": schema.TypeRef{Type: "ResizeResult"},
	}
	for k, v := range over {
		a[k] = v
	}
	return a
}

func TestValidateNames(t *testing.T) {
	v := New().Schema().Validate
	for _, ok := range []string{"thumbnailer", "resize-images", "a", strings.Repeat("a", 32)} {
		if fe := v(attrsWith(map[string]any{"name": ok})); fe != nil {
			t.Errorf("%q rejected: %+v", ok, fe)
		}
	}
	for _, bad := range []string{"café", "Foo", "9lives", "-x", strings.Repeat("a", 33), "under_score", "x-", "abc-", strings.Repeat("a", 31) + "-", "type", "ran-ge", "main", "ma-in", ""} {
		fe := v(attrsWith(map[string]any{"name": bad}))
		if fe == nil {
			t.Errorf("%q accepted", bad)
			continue
		}
		if fe.Code != "bad-lambda-name" || fe.Field != "name" || !strings.Contains(fe.Summary, bad) || fe.Hint == "" {
			t.Errorf("%q: %+v", bad, fe)
		}
	}
}

func TestValidateTypeNames(t *testing.T) {
	v := New().Schema().Validate
	ref := func(n string) schema.TypeRef { return schema.TypeRef{Type: n} }
	for _, bad := range []string{"Handler", "New", "Été", "Ünï"} {
		fe := v(attrsWith(map[string]any{"input": ref(bad)}))
		if fe == nil || fe.Code != "bad-type-ref" || fe.Field != "input" {
			t.Errorf("input %q: %+v", bad, fe)
		}
		fe = v(attrsWith(map[string]any{"output": ref(bad)}))
		if fe == nil || fe.Code != "bad-type-ref" || fe.Field != "output" {
			t.Errorf("output %q: %+v", bad, fe)
		}
	}
	for _, ok := range []string{"HandlerV2", "Newer", "ResizeRequest"} {
		if fe := v(attrsWith(map[string]any{"input": ref(ok)})); fe != nil {
			t.Errorf("%q rejected: %+v", ok, fe)
		}
	}
}

// The module's wiring is checked as text because plan and apply need AWS; the
// terraform validate test covers that it is well formed.
func TestModuleDeclaresLogGroupAndPartition(t *testing.T) {
	b, err := fs.ReadFile(New().ModuleFS(), "main.tf")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"logging_config", "log_group", "data.aws_partition.current.partition"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("main.tf lacks %q", want)
		}
	}
}

// IAM policies are built with aws_iam_policy_document, not jsonencode: the
// data source checks the policy's shape at plan time and normalises its JSON,
// so a policy can't show a spurious diff.
func TestModuleBuildsPoliciesWithPolicyDocuments(t *testing.T) {
	b, err := fs.ReadFile(New().ModuleFS(), "main.tf")
	if err != nil {
		t.Fatal(err)
	}
	// What the function's callers tell it is no policy.
	if strings.Contains(strings.Replace(string(b), "RDK_CALLERS = jsonencode(var.callers)", "", 1), "jsonencode") {
		t.Error("main.tf uses jsonencode; build policies with data \"aws_iam_policy_document\"")
	}
	if !strings.Contains(string(b), `data "aws_iam_policy_document" "assume_role"`) {
		t.Error(`main.tf lacks data "aws_iam_policy_document" "assume_role"`)
	}
}
