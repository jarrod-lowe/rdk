package rawterraform

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/perm"
)

func attrs(inputs, outputs map[string]any) map[string]any {
	a := map[string]any{"name": "nightly", "description": "d"}
	if inputs != nil {
		a["inputs"] = inputs
	}
	if outputs != nil {
		a["outputs"] = outputs
	}
	return a
}

func value(v any) map[string]any  { return map[string]any{"value": v} }
func ref(s string) map[string]any { return map[string]any{"ref": s} }

// received is what the resolver would give for a connection to target.
func received(t *testing.T, target string, effects ...offer.Effect) []offer.Rendered {
	t.Helper()
	var out []offer.Rendered
	for _, e := range effects {
		r, err := e.RenderWith(
			func(o, s string) string { return "${module." + target + "." + o + "}" + s },
			func(o, s string) string { return "${module.nightly." + o + "}" + s })
		if err != nil {
			t.Fatal(err)
		}
		r = r.WithSource(target)
		if p, ok := r.Pair(); ok {
			r = r.WithKey(New().DeliveredKey(target, p.Key))
		}
		out = append(out, r)
	}
	return out
}

func bucketEffects() []offer.Effect {
	return []offer.Effect{
		offer.Policy("Allow", []string{"s3:GetObject"}, []offer.Value{offer.RefTo("arn", "/*")}),
		offer.Policy("Allow", []string{"s3:ListBucket"}, []offer.Value{offer.RefTo("arn", "")}),
		offer.Pair("bucket_name", offer.RefTo("name", ""), offer.UnknownLength()),
		offer.Pair("bucket_arn", offer.RefTo("arn", ""), offer.UnknownLength()),
	}
}

func functionEffects() []offer.Effect {
	return []offer.Effect{
		offer.Permission(offer.ServicePermission{Output: "function_arn", Action: "lambda:InvokeFunction", Service: "events.amazonaws.com", Source: offer.RefTo("rule_arn", "")}),
		offer.Pair("function_arn", offer.RefTo("function_arn", ""), offer.UnknownLength()),
		offer.Pair("function_name", offer.RefTo("function_name", ""), offer.UnknownLength()),
	}
}

func TestValidateInputs(t *testing.T) {
	for name, tc := range map[string]struct {
		inputs map[string]any
		code   string
	}{
		"a value":              {map[string]any{"days": value(14)}, ""},
		"false is a value":     {map[string]any{"on": value(false)}, ""},
		"empty text is too":    {map[string]any{"text": value("")}, ""},
		"a ref":                {map[string]any{"b": ref("photos.name")}, ""},
		"neither":              {map[string]any{"b": map[string]any{}}, diag.CodeInputValueOrRef},
		"both":                 {map[string]any{"b": map[string]any{"value": 1, "ref": "photos.name"}}, diag.CodeInputValueOrRef},
		"rdk's own":            {map[string]any{"rdk": value(1)}, diag.CodeInputNameReserved},
		"the module's source":  {map[string]any{"source": value("git::https://example.com/x")}, diag.CodeInputNameReserved},
		"its providers":        {map[string]any{"providers": value("x")}, diag.CodeInputNameReserved},
		"depends_on":           {map[string]any{"depends_on": value("x")}, diag.CodeInputNameReserved},
		"no inputs whatsoever": {nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			got := ""
			if e := validate(attrs(tc.inputs, nil)); e != nil {
				got = e.Code
			}
			if got != tc.code {
				t.Errorf("code = %q, want %q", got, tc.code)
			}
		})
	}
}

func TestInputsAreValuesAndReferences(t *testing.T) {
	a := attrs(map[string]any{"days": value(14), "on": value(false), "bucket": ref("photos.name")},
		map[string]any{"rule_arn": map[string]any{"description": "The rule"}, "a": map[string]any{"description": "A"}})
	got, err := New().ModuleCall(a)
	if err != nil || !reflect.DeepEqual(got, map[string]any{"days": 14, "on": false}) {
		t.Errorf("ModuleCall = %v, %v", got, err)
	}
	want := []offer.Reference{{Field: "inputs.bucket.ref", Input: "bucket", Resource: "photos", Output: "name", Carries: offer.CarriesNoData}}
	if got := New().References(a); !reflect.DeepEqual(got, want) {
		t.Errorf("References = %+v", got)
	}
	if got := New().Outputs(a); !reflect.DeepEqual(got, []string{"a", "rule_arn"}) {
		t.Errorf("Outputs = %v", got)
	}
	if got := New().OutputDescriptions(a); !reflect.DeepEqual(got, map[string]string{"a": "A", "rule_arn": "The rule"}) {
		t.Errorf("OutputDescriptions = %v", got)
	}
}

// Each target is an input of its own: one for all would make every user of it
// wait for every target.
func TestConnectionInputsAreOneObjectForEachTarget(t *testing.T) {
	effects := append(received(t, "photo-store", bucketEffects()...), received(t, "report", functionEffects()...)...)
	got, err := New().ConnectionInputs(effects)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"photo_store": map[string]any{
			"bucket_name": "${module.photo-store.name}",
			"bucket_arn":  "${module.photo-store.arn}",
			"policy_statements": []map[string]any{
				{"effect": "Allow", "actions": []string{"s3:GetObject"}, "resources": []string{"${module.photo-store.arn}/*"}},
				{"effect": "Allow", "actions": []string{"s3:ListBucket"}, "resources": []string{"${module.photo-store.arn}"}},
			},
		},
		"report": map[string]any{
			"function_arn":  "${module.report.function_arn}",
			"function_name": "${module.report.function_name}",
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("inputs = %#v\nwant %#v", got, want)
	}
}

// addEffects is what an add-only connection has: a statement with a condition, and one
// without.
func addEffects() []offer.Effect {
	on := []offer.Value{offer.RefTo("arn", "/mail/*")}
	return []offer.Effect{
		offer.PolicyWith(offer.IdentityPolicy{Effect: "Allow", Actions: []string{"s3:PutObject"}, Resources: on,
			Condition: []perm.Operator{{Name: "Null", Keys: []perm.Key{{Name: "s3:if-none-match", Values: []string{"false"}}}}}}),
		offer.Policy("Allow", []string{"s3:AbortMultipartUpload"}, on),
	}
}

// A module that was written for statements without conditions would drop one in silence, so
// it gets no statements then, but a whole policy, which such a module refuses.
func TestAConditionMakesOneFinishedPolicy(t *testing.T) {
	effects := append(received(t, "photo-store", addEffects()...), received(t, "other", bucketEffects()...)...)
	got, err := New().ConnectionInputs(effects)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"policy_json": `${jsonencode({"Version":"2012-10-17","Statement":[` +
		`{"Effect":"Allow","Action":"s3:PutObject","Resource":"${module.photo-store.arn}/mail/*","Condition":{"Null":{"s3:if-none-match":"false"}}},` +
		`{"Effect":"Allow","Action":"s3:AbortMultipartUpload","Resource":"${module.photo-store.arn}/mail/*"}]})}`}
	if !reflect.DeepEqual(got["photo_store"], want) {
		t.Errorf("%v", got["photo_store"])
	}
	if other, _ := got["other"].(map[string]any); other["policy_statements"] == nil || other["policy_json"] != nil {
		t.Errorf("a target without conditions gives %v", other)
	}
	files := New().Skeleton("nightly.yaml", attrs(nil, nil), effects)
	if vars := string(files["variables.tf"]); !strings.Contains(vars, "variable \"photo_store\" {\n  type = object({\n    policy_json = string\n  })") {
		t.Errorf("variables.tf:\n%s", vars)
	}
	if main := string(files["main.tf"]); !strings.Contains(main, "#   policy = var.photo_store.policy_json") || strings.Contains(main, "var.photo_store.policy_statements") {
		t.Errorf("main.tf:\n%s", main)
	}
}

// The same goes for a denial, which a module's author could leave out.
func TestADenialMakesOneFinishedPolicy(t *testing.T) {
	got, err := New().ConnectionInputs(received(t, "core",
		offer.Policy("Allow", []string{"execute-api:Invoke"}, []offer.Value{offer.RefTo("execution_arn", "/$default/GET/a/*")}),
		offer.Policy("Deny", []string{"execute-api:Invoke"}, []offer.Value{offer.RefTo("execution_arn", "/$default/GET/a/b")})))
	want := map[string]any{"policy_json": `${jsonencode({"Version":"2012-10-17","Statement":[` +
		`{"Effect":"Allow","Action":"execute-api:Invoke","Resource":"${module.core.execution_arn}/$default/GET/a/*"},` +
		`{"Effect":"Deny","Action":"execute-api:Invoke","Resource":"${module.core.execution_arn}/$default/GET/a/b"}]})}`}
	if err != nil || !reflect.DeepEqual(got["core"], want) {
		t.Errorf("%v, %v", got["core"], err)
	}
}

func TestCheckReceived(t *testing.T) {
	for name, tc := range map[string]struct {
		inputs map[string]any
		target string
		want   string
	}{
		"fine":                       {map[string]any{"days": value(1)}, "photo-store", ""},
		"the input of that name":     {map[string]any{"photo_store": value(1)}, "photo-store", diag.CodeInputNameClash + " inputs.photo_store"},
		"a target called rdk":        {nil, "rdk", diag.CodeInputNameReserved + " connections.rdk"},
		"a target called for-each":   {nil, "for-each", diag.CodeInputNameReserved + " connections.for-each"},
		"a target called source":     {nil, "source", diag.CodeInputNameReserved + " connections.source"},
		"a target called depends-on": {nil, "depends-on", diag.CodeInputNameReserved + " connections.depends-on"},
	} {
		t.Run(name, func(t *testing.T) {
			got := ""
			for _, e := range New().CheckReceived(attrs(tc.inputs, nil), received(t, tc.target, bucketEffects()...), nil) {
				got += e.Code + " " + e.Field
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNameNeeds(t *testing.T) {
	needs, err := New().NameNeeds(nil, naming.Environment{Name: "dev", Account: "workloads-dev", Region: "ap-southeast-2"})
	if err != nil || len(needs) != 2 || needs[0].Input != "name" || needs[0].Shape.MaxLength != 64 {
		t.Fatalf("needs = %+v, %v", needs, err)
	}
	// In the same namespace as a function's log group, so two cannot be the same.
	ns, err := naming.AWS("log-group", "workloads-dev", "ap-southeast-2")
	if err != nil || needs[1].Input != "log_group_name" || needs[1].Namespace != ns || needs[1].Shape.Style != naming.Path {
		t.Errorf("log group = %+v, %v", needs[1], err)
	}
}

func TestModuleDir(t *testing.T) {
	if got := New().ModuleDir("nightly"); got != "terraform/nightly" {
		t.Errorf("got %q", got)
	}
}

// The skeleton declares a variable for everything the call passes, or Terraform
// refuses it.
func TestSkeletonDeclaresEveryVariable(t *testing.T) {
	a := attrs(map[string]any{"days": value(14), "on": value(true), "text": value("x"), "bucket": ref("photos.name")},
		map[string]any{"rule_arn": map[string]any{"description": "The rule"}})
	effects := append(received(t, "photo-store", bucketEffects()...), received(t, "report", functionEffects()...)...)
	files := New().Skeleton("nightly.yaml", a, effects)
	vars := string(files["variables.tf"])
	for name, typ := range map[string]string{"days": "number", "on": "bool", "text": "string", "bucket": "string"} {
		if !strings.Contains(vars, "variable \""+name+"\" {\n  type        = "+typ+"\n") {
			t.Errorf("no variable %s of type %s:\n%s", name, typ, vars)
		}
	}
	for _, want := range []string{"variable \"rdk\" {", "variable \"photo_store\" {", "variable \"report\" {", "policy_statements = list(object({", "function_name = string"} {
		if !strings.Contains(vars, want) {
			t.Errorf("variables.tf lacks %q", want)
		}
	}
	if !strings.Contains(string(files["main.tf"]), `data "aws_iam_policy_document" "photo_store"`) || strings.Contains(string(files["main.tf"]), `"report"`) {
		t.Errorf("main.tf:\n%s", files["main.tf"])
	}
	if !strings.Contains(string(files["outputs.tf"]), `# output "rule_arn" {`) {
		t.Errorf("outputs.tf:\n%s", files["outputs.tf"])
	}
}

// Text from the definition, and the file's own name, must never leave the string
// or the comment it is written in.
func TestSkeletonCannotBeInjectedInto(t *testing.T) {
	evil := "x\"\n}\nresource \"null_resource\" \"pwned\" {}\r\u2028${file(\"/etc/passwd\")}%{if true}\\"
	a := attrs(nil, map[string]any{"rule_arn": map[string]any{"description": evil}})
	for name, b := range New().Skeleton("a\nresource \"null_resource\" \"x\" {}\u2028.yaml", a, nil) {
		text := string(b)
		if strings.Contains(strings.ReplaceAll(text, "$${", ""), "${file") || strings.Contains(strings.ReplaceAll(text, "%%{", ""), "%{") {
			t.Errorf("%s has a live template:\n%s", name, text)
		}
		if strings.ContainsAny(text, "\r\u2028\u0085") {
			t.Errorf("%s holds a line break other than a newline", name)
		}
		for _, line := range strings.Split(text, "\n") {
			if regexp.MustCompile(`^\s*resource|pwned`).MatchString(line) && !strings.HasPrefix(line, "#") {
				t.Errorf("%s: a line outside a comment: %q", name, line)
			}
		}
	}
}

func TestQuote(t *testing.T) {
	for in, want := range map[string]string{
		`plain`:       `"plain"`,
		`a "b" \`:     `"a \"b\" \\"`,
		"a\nb":        `"a\nb"`,
		`${x} %{y}`:   `"$${x} %%{y}"`,
		`$${x}`:       `"$$${x}"`,
		`<a & b>`:     `"<a & b>"`,
		`$ 5 100% {}`: `"$ 5 100% {}"`,
	} {
		if got := quote(in); got != want {
			t.Errorf("quote(%q) = %s, want %s", in, got, want)
		}
	}
}

// What the author must know of a trigger is where the source is written.
func TestSkeletonExplainsATrigger(t *testing.T) {
	a := attrs(nil, map[string]any{"rule_arn": map[string]any{"description": "The rule"}})
	text := string(New().Skeleton("nightly.yaml", a, received(t, "report", functionEffects()...))["outputs.tf"])
	for _, want := range []string{"every environment", "events.amazonaws.com", "report"} {
		if !strings.Contains(text, want) {
			t.Errorf("outputs.tf does not say %q:\n%s", want, text)
		}
	}
	if text := string(New().Skeleton("nightly.yaml", a, nil)["outputs.tf"]); strings.Contains(text, "every environment") {
		t.Errorf("it explains a trigger that is not there:\n%s", text)
	}
}

// A fraction is written as text, and the author chooses whether it is a number: a
// version like 1.10 is not one.
func TestSkeletonSaysHowAFractionBecomesANumber(t *testing.T) {
	text := string(New().Skeleton("nightly.yaml", attrs(map[string]any{"ratio": value("0.25"), "name_like": value("x")}, nil), nil)["variables.tf"])
	if !strings.Contains(text, "# To have a number, change the type to number") || strings.Count(text, "change the type") != 1 {
		t.Errorf("variables.tf:\n%s", text)
	}
}
