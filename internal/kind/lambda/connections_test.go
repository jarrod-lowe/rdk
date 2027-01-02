package lambda

import (
	"io/fs"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/schema"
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

func TestWhatAFunctionCanReceive(t *testing.T) {
	k := New()
	if got, want := k.Capabilities(), []offer.Capability{offer.Principal, offer.KeyValue, offer.Secret}; !reflect.DeepEqual(got, want) {
		t.Errorf("Capabilities = %v, want %v", got, want)
	}
}

func TestConnectionInputsShape(t *testing.T) {
	rendered := render(t,
		offer.Policy("Allow", []string{"s3:GetObject"}, []offer.Value{offer.RefTo("arn", "/*")}),
		offer.Policy("Allow", []string{"s3:ListBucket"}, []offer.Value{offer.RefTo("arn", "")}),
		offer.Pair("PHOTOS_BUCKET_NAME", offer.RefTo("name", ""), offer.AtMost(63)),
		offer.Pair("MODE", offer.Literal("fast"), offer.UnknownLength()),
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

// A condition reaches the module, and only a statement that has one says so: a project
// without any is generated as before.
func TestConnectionInputsHaveConditions(t *testing.T) {
	got, err := New().ConnectionInputs(render(t,
		offer.PolicyWith(offer.IdentityPolicy{Effect: "Allow", Actions: []string{"s3:PutObject"}, Resources: []offer.Value{offer.RefTo("arn", "/*")},
			Condition: []perm.Operator{{Name: "Null", Keys: []perm.Key{{Name: "a", Values: []string{"false"}}, {Name: "b", Values: []string{"x", "y"}}}}}}),
		offer.Policy("Allow", []string{"s3:ListBucket"}, []offer.Value{offer.RefTo("arn", "")}),
	))
	if err != nil {
		t.Fatal(err)
	}
	want := []map[string]any{
		{"effect": "Allow", "actions": []string{"s3:PutObject"}, "resources": []string{"${module.t.arn}/*"}, "conditions": []map[string]any{
			{"test": "Null", "variable": "a", "values": []string{"false"}}, {"test": "Null", "variable": "b", "values": []string{"x", "y"}}}},
		{"effect": "Allow", "actions": []string{"s3:ListBucket"}, "resources": []string{"${module.t.arn}"}},
	}
	if !reflect.DeepEqual(got["policy_statements"], want) {
		t.Errorf("%#v", got)
	}
}

func TestConnectionInputsOmitsWhatIsAbsent(t *testing.T) {
	got, err := New().ConnectionInputs(nil)
	if err != nil || len(got) != 0 {
		t.Errorf("no effects: %v, %v; want no inputs", got, err)
	}
	got, err = New().ConnectionInputs(render(t, offer.Pair("A", offer.Literal("b"), offer.UnknownLength())))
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
		render(t, offer.Pair("A", offer.Literal("b"), offer.UnknownLength()), offer.Policy("Allow", []string{"x:Y"}, []offer.Value{offer.Literal("*")})))
	if err == nil || !strings.Contains(err.Error(), "policy_statements") {
		t.Errorf("err = %v, want a clash naming policy_statements", err)
	}
	// And the real ModuleCall must not set either.
	in, err := New().ModuleCall(map[string]any{"name": "x", "description": "d"})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"policy_statements", "connection_values", "variables"} {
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
		"environment {",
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
	for _, ok := range []string{"PHOTOS_BUCKET_NAME", "ab", "a1_", "Mixed_Case9", "RDK_PHOTOS_BUCKET_NAME", "RDK_ENVIRONMENT_BUCKET_NAME"} {
		if err := New().CheckKey(ok); err != nil {
			t.Errorf("CheckKey(%q) = %v, want nil", ok, err)
		}
	}
	bad := map[string]string{
		"café_BUCKET_NAME":  "grammar", // non-ASCII letter
		"CAFÉ_BUCKET_NAME":  "grammar",
		"_x":                "grammar", // leading underscore
		"1ab":               "grammar",
		"a":                 "grammar", // too short
		"":                  "grammar",
		"A-B":               "grammar",
		"AWS_REGION":        "reserved",
		"AWS_LAMBDA_X":      "reserved",
		"AWS_XRAY_FOO":      "reserved",
		"TZ":                "reserved",
		"RDK_ENVIRONMENT":   "reserved by rdk", // the module's would replace a connection's
		"RDK_CALLERS":       "reserved by rdk",
		"RDK_LOWEST_LEVEL":  "reserved by rdk",
		"RDK_RECORD_TRACES": "reserved by rdk",
		// The output `type` of a target called rdk-environment.
		New().DeliveredKey("rdk-environment", "type"): "reserved by rdk",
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
		"variables": map[string]any{"GREETING": "Kia ora"},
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

// pair renders one pair with the given length, as if it came from source.
func pair(t *testing.T, source, key string, l offer.Length) offer.Rendered {
	t.Helper()
	r, err := offer.Pair(key, offer.RefTo("x", ""), l).Render(func(string, string) string { return "${x}" })
	if err != nil {
		t.Fatal(err)
	}
	return r.WithSource(source)
}

// literal renders a literal pair of n value bytes.
func literal(t *testing.T, source, key string, n int) offer.Rendered {
	t.Helper()
	r, err := offer.Pair(key, offer.Literal(strings.Repeat("v", n)), offer.UnknownLength()).Render(func(string, string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	return r.WithSource(source)
}

func codes(fes []schema.FieldError) []string {
	var out []string
	for _, f := range fes {
		out = append(out, f.Code)
	}
	return out
}

// dev is one environment. rdk's own variables have rdkBytes there.
var dev = []naming.Environment{{Name: "dev", Type: "dev"}}

const rdkBytes = len("RDK_ENVIRONMENT" + "dev" + "RDK_ENVIRONMENT_TYPE" + "dev" + "RDK_RECORD_TRACES" + "false" + "RDK_LOWEST_LEVEL" + "debug")

func TestEnvironmentExactlyAtTheQuotaIsAccepted(t *testing.T) {
	// 2 + 2046 + 2 + 2046 = 4096.
	if fes := New().CheckReceived(map[string]any{"name": "fn"}, []offer.Rendered{literal(t, "a", "K0", 2046), literal(t, "b", "K1", 2046-rdkBytes)}, dev); fes != nil {
		t.Fatalf("at the limit: %+v", fes)
	}
}

func TestEnvironmentOneByteOverTheQuotaWillExceedIt(t *testing.T) {
	fes := New().CheckReceived(nil, []offer.Rendered{literal(t, "a", "K0", 2046), literal(t, "b", "K1", 2047-rdkBytes)}, dev)
	if len(fes) != 1 || fes[0].Code != diag.CodeEnvironmentTooLarge || fes[0].Field != "connections" {
		t.Fatalf("%+v", fes)
	}
	for _, want := range []string{"will exceed", "4097", "4096"} {
		if !strings.Contains(fes[0].Summary, want) {
			t.Errorf("summary %q lacks %q", fes[0].Summary, want)
		}
	}
}

func TestEnvironmentThatCouldExceedTheQuotaGivesTheRange(t *testing.T) {
	// Keys 2+2 = 4. With rdk's: min 4+100+100+84 = 288 fits; max 4+4000+100 = 4104 does not.
	fes := New().CheckReceived(nil, []offer.Rendered{
		pair(t, "a", "K0", offer.Between(100, 4000-rdkBytes)),
		pair(t, "b", "K1", offer.Exactly(100)),
	}, dev)
	if len(fes) != 1 || fes[0].Code != diag.CodeEnvironmentTooLarge {
		t.Fatalf("%+v", fes)
	}
	for _, want := range []string{"could exceed", "288–4104", "4096"} {
		if !strings.Contains(fes[0].Summary, want) {
			t.Errorf("summary %q lacks %q", fes[0].Summary, want)
		}
	}
}

func TestEnvironmentAtTheMaximumIsAcceptedEvenIfItCouldVary(t *testing.T) {
	// With rdk's, max 2+4094 = 4096 exactly.
	if fes := New().CheckReceived(nil, []offer.Rendered{pair(t, "a", "K0", offer.Between(2000, 4094-rdkBytes))}, dev); fes != nil {
		t.Fatalf("%+v", fes)
	}
}

func TestEnvironmentContributionsAreListedLargestFirstWithRanges(t *testing.T) {
	fes := New().CheckReceived(nil, []offer.Rendered{
		literal(t, "small", "K0", 100), literal(t, "big", "K1", 3000),
		pair(t, "mid-a", "K2", offer.Between(400, 500)), literal(t, "mid-b", "K3", 500),
	}, dev)
	if len(fes) != 1 {
		t.Fatalf("%+v", fes)
	}
	prev := -1
	for _, want := range []string{"big: 3002 bytes", "mid-a: 402–502 bytes", "mid-b: 502 bytes", "small: 102 bytes"} {
		i := strings.Index(fes[0].Summary, want)
		if i < 0 || i < prev {
			t.Fatalf("%q missing or out of order in %q", want, fes[0].Summary)
		}
		prev = i
	}
	if strings.Contains(fes[0].Hint, "bucket") || !strings.Contains(fes[0].Hint, "remove") {
		t.Errorf("hint = %q", fes[0].Hint)
	}
}

func TestOneSourcesPairsAreSummedIntoOneLine(t *testing.T) {
	fes := New().CheckReceived(nil, []offer.Rendered{literal(t, "a", "K0", 3000), literal(t, "a", "K1", 3000)}, dev)
	if len(fes) != 1 || strings.Count(fes[0].Summary, "a:") != 1 || !strings.Contains(fes[0].Summary, "a: 6004 bytes") {
		t.Fatalf("%+v", fes)
	}
}

func TestUnknownMaximumWithinTheMinimumIsAWarningNamingTheSources(t *testing.T) {
	effects := []offer.Rendered{pair(t, "zed", "K0", offer.AtLeast(10)), pair(t, "amy", "K1", offer.UnknownLength()), literal(t, "own", "K2", 10)}
	if fes := New().CheckReceived(nil, effects, dev); len(fes) != 0 {
		t.Errorf("a warning with 512 bytes for each value within the limit: %+v", fes)
	}
	effects = append(effects, literal(t, "own", "K3", 4096-2*512-4*2-10-rdkBytes+1))
	fes := New().CheckReceived(nil, effects, dev)
	if got := codes(fes); !reflect.DeepEqual(got, []string{diag.CodeEnvironmentSizeUnchecked}) {
		t.Fatalf("codes = %v (%+v)", got, fes)
	}
	if !diag.IsWarning(fes[0].Code) {
		t.Error("must be a warning")
	}
	for _, want := range []string{"amy", "zed", "4096"} {
		if !strings.Contains(fes[0].Summary, want) {
			t.Errorf("summary %q lacks %q", fes[0].Summary, want)
		}
	}
	if strings.Contains(fes[0].Summary, `"own"`) || strings.Contains(fes[0].Summary, "own,") {
		t.Errorf("a source with a known maximum is named: %q", fes[0].Summary)
	}
}

func TestUnknownMaximumWithMinimumOverTheQuotaIsStillAnError(t *testing.T) {
	fes := New().CheckReceived(nil, []offer.Rendered{pair(t, "a", "K0", offer.AtLeast(4100))}, dev)
	if got := codes(fes); !reflect.DeepEqual(got, []string{diag.CodeEnvironmentTooLarge}) || !strings.Contains(fes[0].Summary, "will exceed") {
		t.Fatalf("%+v", fes)
	}
}

func TestNoEffectsMeansNoFindings(t *testing.T) {
	if fes := New().CheckReceived(map[string]any{"name": "fn"}, nil, dev); fes != nil {
		t.Errorf("%+v", fes)
	}
}

func TestPoliciesDoNotCountTowardsTheEnvironment(t *testing.T) {
	p, _ := offer.Policy("Allow", []string{strings.Repeat("a", 5000)}, []offer.Value{offer.Literal("r")}).Render(func(string, string) string { return "" })
	if fes := New().CheckReceived(nil, []offer.Rendered{p}, dev); fes != nil {
		t.Errorf("%+v", fes)
	}
}
