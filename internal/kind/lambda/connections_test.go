package lambda

import (
	"fmt"
	"io/fs"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/offer"
)

func render(t *testing.T, effects ...offer.Effect) []offer.Rendered {
	t.Helper()
	var out []offer.Rendered
	for _, e := range effects {
		r, err := e.Render(func(o, s string) string { return "${module.t." + o + "}" + s })
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func TestIsAConsumerWithPrincipalAndKeyValue(t *testing.T) {
	k := New()
	if got, want := k.Capabilities(), []offer.Capability{offer.Principal, offer.KeyValue}; !reflect.DeepEqual(got, want) {
		t.Errorf("Capabilities = %v, want %v", got, want)
	}
}

func TestConnectionInputsShape(t *testing.T) {
	rendered := render(t,
		offer.Policy("Allow", []string{"s3:GetObject"}, []offer.Value{offer.RefTo("arn", "/*")}),
		offer.Policy("Allow", []string{"s3:ListBucket"}, []offer.Value{offer.RefTo("arn", "")}),
		offer.Pair("PHOTOS_BUCKET_NAME", offer.RefTo("name", ""), 63),
		offer.Pair("MODE", offer.Literal("fast"), 0),
	)
	got, err := New().ConnectionInputs(rendered)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"policy_statements": []map[string]any{
			{"effect": "Allow", "actions": []string{"s3:GetObject"}, "resources": []string{"${module.t.arn}/*"}},
			{"effect": "Allow", "actions": []string{"s3:ListBucket"}, "resources": []string{"${module.t.arn}"}},
		},
		"connection_values": map[string]string{
			"PHOTOS_BUCKET_NAME": "${module.t.name}",
			"MODE":               "fast",
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("inputs = %#v\nwant %#v", got, want)
	}
}

func TestConnectionInputsOmitsWhatIsAbsent(t *testing.T) {
	got, err := New().ConnectionInputs(nil)
	if err != nil || len(got) != 0 {
		t.Errorf("no effects: %v, %v; want no inputs", got, err)
	}
	got, err = New().ConnectionInputs(render(t, offer.Pair("A", offer.Literal("b"), 0)))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got["policy_statements"]; ok || len(got) != 1 {
		t.Errorf("pairs only: %v; want connection_values alone", got)
	}
}

func TestConnectionInputsRejectsAClashWithModuleCall(t *testing.T) {
	// ModuleCall sets neither name today, so the clash is exercised on the
	// merge helper with a reserved set that does.
	_, err := connectionInputs(map[string]any{"policy_statements": 1},
		render(t, offer.Pair("A", offer.Literal("b"), 0), offer.Policy("Allow", []string{"x:Y"}, []offer.Value{offer.Literal("*")})))
	if err == nil || !strings.Contains(err.Error(), "policy_statements") {
		t.Errorf("err = %v, want a clash naming policy_statements", err)
	}
	// And the real ModuleCall must not set either.
	in, err := New().ModuleCall(map[string]any{"name": "x", "description": "d"})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"policy_statements", "connection_values"} {
		if _, ok := in[k]; ok {
			t.Errorf("ModuleCall sets %q", k)
		}
	}
}

func TestConnectionsAreDocumentedOnTheKind(t *testing.T) {
	d := New().Schema().Description
	if !strings.Contains(d, "connections") {
		t.Errorf("kind description %q does not mention connections", d)
	}
}

func TestModuleDeclaresConnectionInputs(t *testing.T) {
	read := func(name string) string {
		b, err := fs.ReadFile(New().ModuleFS(), name)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	vars, main := read("variables.tf"), read("main.tf")
	for _, name := range []string{"policy_statements", "connection_values"} {
		_, rest, found := strings.Cut(vars, `variable "`+name+`" {`)
		block, _, _ := strings.Cut(rest, "\nvariable ")
		if !found || !regexp.MustCompile(`(?m)^\s+description\s+=`).MatchString(block) {
			t.Errorf("variables.tf lacks a described variable %q", name)
		}
	}
	for _, want := range []string{
		`data "aws_iam_policy_document" "connections"`,
		`dynamic "statement"`,
		`resource "aws_iam_role_policy" "connections"`,
		`count  = length(var.policy_statements) > 0 ? 1 : 0`,
		`dynamic "environment"`,
		`aws_iam_role_policy.connections`,
	} {
		if !strings.Contains(main, want) {
			t.Errorf("main.tf lacks %q", want)
		}
	}
}

// Lambda's grammar for environment variable names is [a-zA-Z]([a-zA-Z0-9_])+
// (at least two characters), and some names are reserved
// (https://docs.aws.amazon.com/lambda/latest/dg/configuration-envvars.html).
func TestCheckKey(t *testing.T) {
	for _, ok := range []string{"PHOTOS_BUCKET_NAME", "ab", "a1_", "Mixed_Case9"} {
		if err := New().CheckKey(ok); err != nil {
			t.Errorf("CheckKey(%q) = %v, want nil", ok, err)
		}
	}
	bad := map[string]string{
		"café_BUCKET_NAME": "grammar", // non-ASCII letter
		"CAFÉ_BUCKET_NAME": "grammar",
		"_x":               "grammar", // leading underscore
		"1ab":              "grammar",
		"a":                "grammar", // too short
		"":                 "grammar",
		"A-B":              "grammar",
		"AWS_REGION":       "reserved",
		"AWS_LAMBDA_X":     "reserved",
		"AWS_XRAY_FOO":     "reserved",
		"TZ":               "reserved",
		"_HANDLER":         "grammar", // also reserved, but fails the grammar first
		"LAMBDA_TASK_ROOT": "reserved",
	}
	for key, why := range bad {
		err := New().CheckKey(key)
		if err == nil {
			t.Errorf("CheckKey(%q) = nil, want a %s error", key, why)
		} else if !strings.Contains(err.Error(), why) {
			t.Errorf("CheckKey(%q) = %v, want it to mention %q", key, err, why)
		}
	}
}

// ModuleCall's inputs must all be in the static list ConnectionInputs checks
// clashes against, or a new input could be silently overwritten.
func TestModuleCallInputsAreInTheStaticList(t *testing.T) {
	in, err := New().ModuleCall(map[string]any{
		"name": "x", "description": "d", "memory_mb": 256, "timeout_seconds": 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	for k := range in {
		found := false
		for _, n := range moduleCallInputs {
			found = found || n == k
		}
		if !found {
			t.Errorf("ModuleCall sets %q, missing from moduleCallInputs", k)
		}
	}
}

// envEffects renders one literal pair per size: key "K<i>" (2 bytes for i<10)
// and a value of that many bytes, from the source named for the index.
func envEffects(t *testing.T, sources []string, sizes ...int) []offer.Rendered {
	t.Helper()
	var out []offer.Rendered
	for i, n := range sizes {
		r, err := offer.Pair(fmt.Sprintf("K%d", i), offer.Literal(strings.Repeat("v", n)), 0).Render(func(string, string) string { return "" })
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, r.WithSource(sources[i]))
	}
	return out
}

func TestEnvironmentExactlyAtTheQuotaIsAccepted(t *testing.T) {
	// 2 + 2046 + 2 + 2046 = 4096.
	if fe := New().CheckReceived(map[string]any{"name": "fn"}, envEffects(t, []string{"a", "b"}, 2046, 2046)); fe != nil {
		t.Fatalf("at the limit: %+v", fe)
	}
}

func TestEnvironmentOverTheQuotaIsRejectedBiggestFirst(t *testing.T) {
	fe := New().CheckReceived(map[string]any{"name": "fn"}, envEffects(t, []string{"small", "big", "mid-a", "mid-b"}, 100, 3000, 500, 500))
	// 102 + 3002 + 502 + 502 = 4108.
	if fe == nil {
		t.Fatal("4108 bytes accepted")
	}
	if fe.Code != diag.CodeEnvironmentTooLarge || fe.Field != "connections" {
		t.Errorf("code/field = %q / %q", fe.Code, fe.Field)
	}
	for _, want := range []string{"4108", "4096"} {
		if !strings.Contains(fe.Summary, want) {
			t.Errorf("summary %q lacks %q", fe.Summary, want)
		}
	}
	prev := -1
	for _, want := range []string{`"big" 3002`, `"mid-a" 502`, `"mid-b" 502`, `"small" 102`} {
		i := strings.Index(fe.Summary, want)
		if i < 0 || i < prev {
			t.Fatalf("%q missing or out of order in %q", want, fe.Summary)
		}
		prev = i
	}
	if !strings.Contains(fe.Hint, "remove") {
		t.Errorf("hint = %q", fe.Hint)
	}
}

func TestEnvironmentOneByteOver(t *testing.T) {
	if fe := New().CheckReceived(nil, envEffects(t, []string{"a", "b"}, 2046, 2047)); fe == nil || !strings.Contains(fe.Summary, "4097") {
		t.Fatalf("4097 bytes: %+v", fe)
	}
}

func TestOneTargetsPairsAreSummedIntoOneLine(t *testing.T) {
	fe := New().CheckReceived(nil, envEffects(t, []string{"a", "a"}, 3000, 3000))
	if fe == nil || strings.Count(fe.Summary, `"a"`) != 1 || !strings.Contains(fe.Summary, `"a" 6004`) {
		t.Fatalf("%+v", fe)
	}
}

func TestOwnEnvironmentIsEmptyForNow(t *testing.T) {
	if got := ownEnvironment(map[string]any{"name": "fn"}); len(got) != 0 {
		t.Errorf("ownEnvironment = %v, want none: the definition sets no variables yet", got)
	}
}

func TestPoliciesDoNotCountTowardsTheEnvironment(t *testing.T) {
	p, _ := offer.Policy("Allow", []string{strings.Repeat("a", 5000)}, []offer.Value{offer.Literal("r")}).Render(func(string, string) string { return "" })
	if fe := New().CheckReceived(nil, []offer.Rendered{p}); fe != nil {
		t.Errorf("%+v", fe)
	}
}
