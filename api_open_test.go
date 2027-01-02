package main

import (
	"io/fs"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind/httpapi"
)

// AWS takes a stage's settings only for routes that are there. So an open call's route comes before
// the stage has its limit. A route that goes leaves its settings, which the provider then deletes.
// Each change is one apply, which AWS never refuses, but for a new name for a path's variable.
// Nothing is left to change after it.
func TestOpenCallsComeAndGo(t *testing.T) {
	t.Parallel()
	fake := &fakeAPIs{parts: map[string]map[string]jsonMap{"apis": {}, "integrations": {}, "authorizers": {}, "routes": {}, "stages": {}}}
	server := httptest.NewServer(fake)
	defer server.Close()
	tf, dir := terraformBinary(t), t.TempDir()
	writeFiles(t, filepath.Join(dir, "api"), routesAndStage(t))

	role := jsonMap{"function": "a", "authorization": "AWS_IAM"}
	open := func(function string) jsonMap { return jsonMap{"function": function, "authorization": "NONE"} }
	arns := jsonMap{"a": "arn:aws:lambda:ap-southeast-2:123456789012:function:a"}
	both := jsonMap{"a": arns["a"], "b": "arn:aws:lambda:ap-southeast-2:123456789012:function:b"}
	const document = "GET /openapi.json"
	for i, s := range []struct {
		name                    string
		functions, routes, open jsonMap
		order                   []string // the changes that have to come in this order
	}{
		{"no open call", arns, jsonMap{"GET /a": role, "GET /b": role}, nil, []string{"POST routes", "POST stages"}},
		{"one is opened", both, jsonMap{"GET /a": role, "GET /b": open("b")}, jsonMap{"GET /b": jsonMap{}}, []string{"PATCH routes", "PATCH stages"}},
		{"another is added", both, jsonMap{"GET /a": role, "GET /b": open("b"), "GET /c": open("b")}, jsonMap{"GET /b": jsonMap{}, "GET /c": jsonMap{"requests_per_second": 7, "burst": 9}}, []string{"POST routes", "PATCH stages"}},
		{"one is closed", both, jsonMap{"GET /a": role, "GET /b": role, "GET /c": open("b")}, jsonMap{"GET /c": jsonMap{}}, []string{"PATCH routes", "PATCH stages"}},
		{"one is opened, and another removed", both, jsonMap{"GET /a": role, "GET /b": open("b")}, jsonMap{"GET /b": jsonMap{}}, []string{"DELETE routes", "DELETE settings GET /c", "PATCH stages"}},
		{"the last is removed, with its function", arns, jsonMap{"GET /a": role}, nil, []string{"DELETE routes", "DELETE settings GET /b", "PATCH stages"}},
		{"one is added with its function", both, jsonMap{"GET /a": role, "GET /c": open("b")}, jsonMap{"GET /c": jsonMap{}}, []string{"POST integrations", "POST routes", "PATCH stages"}},
		{"the last is closed", both, jsonMap{"GET /a": role, "GET /c": jsonMap{"function": "b", "authorization": "AWS_IAM"}}, nil, []string{"PATCH routes", "DELETE settings GET /c", "PATCH stages"}},
		{"a call with a variable is opened", both, jsonMap{"GET /a/{id}": role, "GET /c/{id}": open("b")}, jsonMap{"GET /c/{id}": jsonMap{}}, []string{"POST routes", "PATCH stages"}},
		// Terraform puts no order in the old route and the new one, so AWS may refuse the first try. The
		// second has to work.
		{"the variables get other names", both, jsonMap{"GET /a/{name}": role, "GET /c/{name}": open("b")}, jsonMap{"GET /c/{name}": jsonMap{}}, []string{"DELETE settings GET /c/{id}", "PATCH stages"}},
		{"one is opened again, to be there at the end", both, jsonMap{"GET /a": role, "GET /c": open("b")}, jsonMap{"GET /c": jsonMap{}}, []string{"POST routes", "PATCH stages"}},
	} {
		inputs := jsonMap{"functions": s.functions, "routes": s.routes, "document_function": "a"}
		if s.open != nil {
			inputs["open_routes"] = s.open
		}
		writeFiles(t, dir, map[string]string{"main.tf.json": apiRoot(t, inputs)})
		if i == 0 {
			initTerraform(t, tf, dir)
		}
		out, err := terraformAt(server.URL, tf, dir, "apply", "-auto-approve", "-input=false", "-no-color")
		if strings.HasPrefix(s.name, "the variables") && err != nil && strings.Contains(out, "has a conflicting variable") {
			t.Logf("%s: refused at first", s.name)
			out, err = terraformAt(server.URL, tf, dir, "apply", "-auto-approve", "-input=false", "-no-color")
		}
		calls, other := fake.seen()
		if err != nil || len(other) > 0 {
			t.Fatalf("%s: %v\n%s\n%v\nnot known: %v", s.name, err, out, calls, other)
		}
		t.Logf("%s:\n%s", s.name, strings.Join(calls, "\n"))
		apiCallsInOrder(t, s.name, calls, s.order)
		if out, err := terraformAt(server.URL, tf, dir, "plan", "-detailed-exitcode", "-input=false", "-no-color"); err != nil {
			t.Errorf("%s: there is still something to change: %v\n%s", s.name, err, out)
		}
		fake.mu.Lock() // the server may still be in its last answer
		settings := settingsOf(fake.parts["stages"]["$default"])
		if canary := settingsOf(fake.parts["stages"]["canary"]); !reflect.DeepEqual(canary, settings) {
			t.Errorf("%s: the stage canary has the limits %v, and the normal one %v", s.name, canary, settings)
		}
		if len(settings) != len(s.open)+1 || settings[document] == nil {
			t.Errorf("%s: the limits are %v", s.name, settings)
		}
		for key, limits := range s.open {
			rate, burst := any(5.0), any(20.0)
			if of := limits.(jsonMap); len(of) > 0 {
				rate, burst = 7.0, 9.0
			}
			got, _ := settings[key].(map[string]any)
			if got["throttlingRateLimit"] != rate || got["throttlingBurstLimit"] != burst {
				t.Errorf("%s: the limits of %s are %v", s.name, key, got)
			}
		}
		if len(fake.parts["routes"]) != len(s.routes)+1 {
			t.Errorf("%s: the routes are %v", s.name, fake.parts["routes"])
		}
		for _, r := range fake.parts["routes"] {
			key, _ := r["routeKey"].(string)
			if isOpen := r["authorizationType"] == "NONE"; isOpen != (key == document || s.open[key] != nil) {
				t.Errorf("%s: %s is %v", s.name, key, r)
			}
		}
		fake.mu.Unlock()
	}
	out, err := terraformAt(server.URL, tf, dir, "destroy", "-auto-approve", "-input=false", "-no-color")
	calls, _ := fake.seen()
	if err != nil {
		t.Fatalf("destroy: %v\n%s\n%v", err, out, calls)
	}
	apiCallsInOrder(t, "destroy", calls, []string{"DELETE stages", "DELETE routes", "DELETE integrations", "DELETE apis"})
	fake.mu.Lock()
	defer fake.mu.Unlock()
	for name, parts := range fake.parts {
		if len(parts) > 0 {
			t.Errorf("destroy leaves %s: %v", name, parts)
		}
	}
}

// routesAndStage is the http-api module without the permissions, the log and the alarm, which have
// no part in the order of its changes.
func routesAndStage(t *testing.T) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, name := range []string{"main.tf", "variables.tf", "classification.tf"} {
		b, err := fs.ReadFile(httpapi.New().ModuleFS(), name)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = string(b)
	}
	const waits = "  depends_on = [aws_lambda_permission.live, aws_lambda_permission.canary]\n"
	whole := strings.Replace(files["main.tf"], waits, "", 1)
	if whole == files["main.tf"] {
		t.Fatal("no integration waits for the permission to call its function")
	}
	routes, rest, found := strings.Cut(whole, "# This API may call the function")
	stage := regexp.MustCompile(`(?ms)^resource "aws_apigatewayv2_stage" "this" \{.*?^\}\n`).FindString(rest)
	withoutLog := regexp.MustCompile(`(?ms)^  access_log_settings \{.*?^  \}\n`).ReplaceAllString(stage, "")
	alone := strings.Replace(withoutLog, ", aws_lambda_permission.live, aws_lambda_permission.canary, aws_lambda_permission.this, aws_cloudwatch_log_resource_policy.this]", "]", 1)
	if !found || withoutLog == stage || alone == withoutLog {
		t.Fatalf("the module's routes or its stage are not as they were:\n%s", stage)
	}
	return map[string]string{"main.tf": routes + alone, "variables.tf": files["variables.tf"], "classification.tf": files["classification.tf"]}
}

// inOrder checks that each change is there, and that no change of its sort comes after the first of
// the next. The API has two stages, which Terraform changes at the same time, so it looks at each without the other.
func apiCallsInOrder(t *testing.T, name string, all, order []string) {
	t.Helper()
	for _, other := range []string{" at $default", " at canary"} {
		calls := slices.DeleteFunc(slices.Clone(all), func(call string) bool { return strings.HasSuffix(call, other) })
		stageCallsInOrder(t, name+", without what is"+other, calls, order)
	}
}

func stageCallsInOrder(t *testing.T, name string, calls, order []string) {
	t.Helper()
	is := func(want string) func(string) bool {
		return func(call string) bool { return strings.HasPrefix(call, want) }
	}
	for i, want := range order {
		if !slices.ContainsFunc(calls, is(want)) {
			t.Errorf("%s: there is no %q in\n%s", name, want, strings.Join(calls, "\n"))
			continue
		}
		if i+1 == len(order) {
			continue
		}
		next := slices.IndexFunc(calls, is(order[i+1]))
		if next >= 0 && slices.ContainsFunc(calls[next:], is(want)) {
			t.Errorf("%s: %q does not all come before %q in\n%s", name, want, order[i+1], strings.Join(calls, "\n"))
		}
	}
}
