package main

import (
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind/httpapi"
)

// fakeAPIs is an API Gateway that knows what the order of the module's changes rests on: a
// route needs what it names, and nothing that a route names can be deleted.
type fakeAPIs struct {
	mu    sync.Mutex
	made  int
	parts map[string]map[string]jsonMap // by collection and ID
	calls []string                      // each change
	other []string                      // requests it does not know
}

// idFields is what each part answers with as its ID.
var idFields = map[string]string{"apis": "apiId", "integrations": "integrationId", "authorizers": "authorizerId", "routes": "routeId"}

func (f *fakeAPIs) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	refuse := func(status int, kind, message string) {
		w.Header().Set("X-Amzn-ErrorType", kind)
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(jsonMap{"message": message})
	}
	body, _ := io.ReadAll(r.Body)
	path := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/v2/"), "/"), "/")
	if len(path) > 2 { // below an API
		path = path[2:]
	}
	parts, known := f.parts[path[0]]
	if !known || len(path) > 2 {
		f.other = append(f.other, r.Method+" "+r.URL.Path)
		refuse(http.StatusNotFound, "NotFoundException", "not known here")
		return
	}
	if r.Method != http.MethodGet {
		f.calls = append(f.calls, r.Method+" "+path[0]+" "+string(body))
	}
	var in jsonMap
	_ = json.Unmarshal(body, &in)
	id := ""
	if len(path) == 2 {
		id = path[1]
		if parts[id] == nil {
			refuse(http.StatusNotFound, "NotFoundException", "it is not there")
			return
		}
	}
	part := jsonMap{}
	for k, v := range parts[id] {
		part[k] = v
	}
	for k, v := range in {
		part[k] = v
	}
	switch r.Method {
	case http.MethodDelete:
		for _, route := range f.parts["routes"] {
			if route["target"] == "integrations/"+id || route["authorizerId"] == id {
				refuse(http.StatusConflict, "ConflictException", "a route still uses it")
				return
			}
		}
		delete(parts, id)
		w.WriteHeader(http.StatusNoContent)
		return
	case http.MethodPost, http.MethodPatch:
		if path[0] == "routes" {
			target, _ := part["target"].(string)
			authorizer, _ := part["authorizerId"].(string)
			if f.parts["integrations"][strings.TrimPrefix(target, "integrations/")] == nil ||
				part["authorizationType"] == "JWT" && f.parts["authorizers"][authorizer] == nil {
				refuse(http.StatusBadRequest, "BadRequestException", "the route names what is not there")
				return
			}
		}
		if id == "" {
			f.made++
			id = path[0][:3] + strings.Repeat("x", f.made)
			part[idFields[path[0]]] = id
			w.WriteHeader(http.StatusCreated)
		}
		parts[id] = part
	}
	_ = json.NewEncoder(w).Encode(part)
}

func (f *fakeAPIs) seen() (calls, other []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	calls, f.calls = f.calls, nil
	return calls, slices.Clone(f.other)
}

// A call can go from a role to a login token and back, and to another pool, and functions can
// come and go with that, also the one that has the API's document: AWS never refuses a change
// for what a route still uses, and nothing is left to change after each.
func TestCallsThatChangeWhoMayMakeThem(t *testing.T) {
	t.Parallel()
	fake := &fakeAPIs{parts: map[string]map[string]jsonMap{"apis": {}, "integrations": {}, "authorizers": {}, "routes": {}}}
	server := httptest.NewServer(fake)
	defer server.Close()
	tf, dir := terraformBinary(t), t.TempDir()
	files := map[string]string{}
	for _, name := range []string{"main.tf", "variables.tf"} {
		b, err := fs.ReadFile(httpapi.New().ModuleFS(), name)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = string(b)
	}
	// The permissions, the log and the stage have no part in the order.
	routes, _, found := strings.Cut(files["main.tf"], "# This API may call the function")
	if !found {
		t.Fatal("the module's routes do not end where they did")
	}
	writeFiles(t, filepath.Join(dir, "api"), map[string]string{"main.tf": routes, "variables.tf": files["variables.tf"]})

	role := func(function string) jsonMap { return jsonMap{"function": function, "authorization": "AWS_IAM"} }
	person := func(function, pool string) jsonMap {
		return jsonMap{"function": function, "authorization": "JWT", "pool": pool, "scope": "demo/api"}
	}
	pool := func(name string) jsonMap {
		return jsonMap{name: jsonMap{"issuer": "https://issuer.example.com/" + name, "client_ids": jsonMap{"web": "id-" + name}}}
	}
	arn := func(names ...string) jsonMap {
		out := jsonMap{}
		for _, n := range names {
			out[n] = "arn:aws:lambda:ap-southeast-2:123456789012:function:" + n
		}
		return out
	}
	started := false
	for _, s := range []struct {
		name                     string
		functions, routes, pools jsonMap
		document                 string // the function that has it
	}{
		{"roles", arn("a", "b"), jsonMap{"GET /a": role("a"), "GET /b": role("b")}, jsonMap{}, "a"},
		{"one goes to a login", arn("a", "b"), jsonMap{"GET /a": person("a", "people"), "GET /b": role("b")}, pool("people"), "a"},
		{"another pool", arn("a", "b"), jsonMap{"GET /a": person("a", "others"), "GET /b": role("b")}, pool("others"), "a"},
		{"back to a role, and to another function", arn("b"), jsonMap{"GET /a": role("b"), "GET /b": role("b")}, jsonMap{}, "b"},
		{"a login again", arn("a", "b"), jsonMap{"GET /a": person("a", "people"), "GET /b": role("b")}, pool("people"), "a"},
		{"the call goes", arn("b"), jsonMap{"GET /b": role("b")}, jsonMap{}, "b"},
	} {
		b, err := json.Marshal(jsonMap{
			"terraform": jsonMap{"required_providers": jsonMap{"aws": jsonMap{"source": "hashicorp/aws", "version": "6.75.0"}}},
			"provider": jsonMap{"aws": []jsonMap{
				{"region": "ap-southeast-2", "access_key": "none", "secret_key": "none", "skip_credentials_validation": true, "skip_metadata_api_check": true, "skip_requesting_account_id": true, "max_retries": 1},
				{"alias": "untagged", "region": "ap-southeast-2", "access_key": "none", "secret_key": "none", "skip_credentials_validation": true, "skip_metadata_api_check": true, "skip_requesting_account_id": true, "max_retries": 1},
			}},
			"module": jsonMap{"api": jsonMap{"source": "./api", "providers": jsonMap{"aws": "aws", "aws.untagged": "aws.untagged"}, "name": "demo-dev-api", "description": "d", "log_group_name": "l",
				"errors_alarm_name": "demo-dev-api-errors", "alarm_topic": "arn:aws:sns:ap-southeast-2:123456789012:rdk-alarms",
				"functions": s.functions, "routes": s.routes, "pools": s.pools, "document_function": s.document}},
		})
		if err != nil {
			t.Fatal(err)
		}
		writeFiles(t, dir, map[string]string{"main.tf.json": string(b)})
		if !started {
			initTerraform(t, tf, dir)
			started = true
		}
		out, err := terraformAt(server.URL, tf, dir, "apply", "-auto-approve", "-input=false", "-no-color")
		calls, other := fake.seen()
		if err != nil || len(other) > 0 {
			t.Fatalf("%s: %v\n%s\n%v\nnot known: %v", s.name, err, out, calls, other)
		}
		t.Logf("%s:\n%s", s.name, strings.Join(calls, "\n"))
		if out, err := terraformAt(server.URL, tf, dir, "plan", "-detailed-exitcode", "-input=false", "-no-color"); err != nil {
			t.Errorf("%s: there is still something to change: %v\n%s", s.name, err, out)
		}
		open := 0
		for _, r := range fake.parts["routes"] {
			if r["routeKey"] == "GET /openapi.json" {
				target, _ := r["target"].(string)
				integration := fake.parts["integrations"][strings.TrimPrefix(target, "integrations/")]
				if r["authorizationType"] != "NONE" || integration["integrationUri"] != s.functions[s.document] {
					t.Errorf("%s: the document is %v, from %v", s.name, r, integration)
				}
				open++
				continue
			}
			want, _ := s.routes[r["routeKey"].(string)].(jsonMap)
			scopes, _ := r["authorizationScopes"].([]any)
			authorizer, _ := r["authorizerId"].(string)
			if isLogin := want["pool"] != nil; r["authorizationType"] != want["authorization"] || (len(scopes) == 1) != isLogin || (authorizer != "") != isLogin {
				t.Errorf("%s: a call is %v, want %v", s.name, r, want)
			}
		}
		if open != 1 || len(fake.parts["routes"]) != len(s.routes)+1 || len(fake.parts["authorizers"]) != len(s.pools) || len(fake.parts["integrations"]) != len(s.functions) {
			t.Errorf("%s: something is missing or left over: %v", s.name, fake.parts)
		}
	}
}
