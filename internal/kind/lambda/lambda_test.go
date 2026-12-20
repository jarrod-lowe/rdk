package lambda

import (
	"io/fs"
	"reflect"
	"sort"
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
		"name":            {schema.IdentifierType, true, nil, nil},
		"description":     {schema.StringType, true, nil, nil},
		"input":           {schema.TypeRefType, true, nil, nil},
		"output":          {schema.TypeRefType, true, nil, nil},
		"memory_mb":       {schema.IntType, false, ip(128), ip(10240)},
		"timeout_seconds": {schema.IntType, false, ip(1), ip(900)},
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
		"name": "thumbnailer", "description": "Makes thumbnails",
		"memory_mb": 128, "timeout_seconds": 10,
		"zip_path": "${path.root}/../../.rdk/build/thumbnailer.zip",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ModuleCall = %v, want %v", got, want)
	}
	got["name"] = "mutated"
	if attrs["name"] != "thumbnailer" {
		t.Error("ModuleCall aliased attrs")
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
	if _, ok := got["input"]; ok {
		t.Error("input must not reach the module")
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
	if want := []string{"main.tf", "outputs.tf", "variables.tf"}; !reflect.DeepEqual(got, want) {
		t.Errorf("module files = %v, want %v", got, want)
	}
}
