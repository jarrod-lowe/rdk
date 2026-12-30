package main

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// An API that gets web pages swaps the route of a call for any method for one for each method, and
// back if they go. The new ones are there before the old one goes, so a request always finds one.
// AWS is told of the pages, and that there are none any more.
func TestWebPagesComeAndGo(t *testing.T) {
	t.Parallel()
	fake := &fakeAPIs{slow: 300 * time.Millisecond, parts: map[string]map[string]jsonMap{"apis": {}, "integrations": {}, "authorizers": {}, "routes": {}, "stages": {}}}
	server := httptest.NewServer(fake)
	defer server.Close()
	tf, dir := terraformBinary(t), t.TempDir()
	writeFiles(t, filepath.Join(dir, "api"), routesAndStage(t))

	role := jsonMap{"function": "a", "authorization": "AWS_IAM"}
	anyMethod := jsonMap{"GET /a": role, "ANY /{path+}": role}
	each := jsonMap{"GET /a": role}
	for _, method := range []string{"DELETE", "GET", "HEAD", "PATCH", "POST", "PUT"} {
		each[method+" /{path+}"] = role
	}
	pages := func(origins ...string) jsonMap {
		return jsonMap{"cors_origins": origins, "cors_methods": []string{"DELETE", "GET", "HEAD", "PATCH", "POST", "PUT"}, "cors_request_headers": []string{"authorization", "content-type"}}
	}
	swapped := []string{"POST routes", "PATCH stages", "DELETE routes"}
	for i, s := range []struct {
		name          string
		routes, pages jsonMap
		origins       []any
		order         []string
	}{
		{"no web page", anyMethod, nil, nil, []string{"POST routes", "POST stages"}},
		{"a page", each, pages("https://app.example.com"), []any{"https://app.example.com"}, swapped},
		{"none in this environment", each, pages(), nil, []string{"DELETE cors"}},
		{"two pages", each, pages("https://app.example.com", "http://localhost:5173"), []any{"https://app.example.com", "http://localhost:5173"}, []string{"PATCH apis"}},
		{"the field is taken out", anyMethod, nil, nil, append([]string{"DELETE cors"}, swapped...)},
	} {
		inputs := jsonMap{"functions": jsonMap{"a": "arn:aws:lambda:ap-southeast-2:123456789012:function:a"}, "routes": s.routes, "document_function": "a"}
		for name, v := range s.pages {
			inputs[name] = v
		}
		writeFiles(t, dir, map[string]string{"main.tf.json": apiRoot(t, inputs)})
		if i == 0 {
			initTerraform(t, tf, dir)
		}
		out, err := terraformAt(server.URL, tf, dir, "apply", "-auto-approve", "-input=false", "-no-color")
		calls, other := fake.seen()
		if err != nil || len(other) > 0 {
			t.Fatalf("%s: %v\n%s\n%v\nnot known: %v", s.name, err, out, calls, other)
		}
		t.Logf("%s:\n%s", s.name, strings.Join(calls, "\n"))
		apiCallsInOrder(t, s.name, calls, s.order)
		if out, err := terraformAt(server.URL, tf, dir, "plan", "-detailed-exitcode", "-input=false", "-no-color"); err != nil {
			t.Errorf("%s: there is still something to change: %v\n%s", s.name, err, out)
		}
		var origins []any
		for _, api := range fake.parts["apis"] {
			if c, ok := api["corsConfiguration"].(map[string]any); ok {
				origins, _ = c["allowOrigins"].([]any)
			}
		}
		if diff := cmp.Diff(s.origins, origins); diff != "" {
			t.Errorf("%s: the pages are not right:\n%s", s.name, diff)
		}
		if len(fake.parts["routes"]) != len(s.routes)+1 {
			t.Errorf("%s: the routes are %v", s.name, fake.parts["routes"])
		}
	}
}
