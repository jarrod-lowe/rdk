package main

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind/httpapi"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/kind/stepfunction"
)

// fakeVersions keeps functions with their versions, aliases and permissions in memory, beside an API, step
// functions and roles. Like AWS, it makes no version if nothing changed since the last one.
type fakeVersions struct {
	fakeStepFunctions
	apis      *fakeAPIs
	functions map[string]*fakeVersioned
	logPolicy any             // of the API's log group
	attached  map[string]bool // AWS's own policies, by role and ARN
	refuse    string          // the action that fails once
	order     []string
}

type fakeVersioned struct {
	settings jsonMap
	code     string
	versions []string // what each one was made of, the first being version 1
	aliases  map[string]string
	about    map[string]any                // the aliases' descriptions
	split    jsonMap                       // of live
	policies map[string]map[string]jsonMap // the statements, by qualifier and ID
}

const fakeFunctionARN = "arn:aws:lambda:ap-southeast-2:123456789012:function:"

func newFakeVersions() *fakeVersions {
	return &fakeVersions{
		fakeStepFunctions: fakeStepFunctions{fakeSchedules: fakeSchedules{roles: map[string]url.Values{}, policies: map[string]string{}, alarms: fakeAlarms{}, used: map[string]bool{}}, machines: map[string]jsonMap{}, logs: map[string]bool{}},
		apis:              &fakeAPIs{parts: map[string]map[string]jsonMap{"apis": {}, "integrations": {}, "authorizers": {}, "routes": {}, "stages": {}}},
		functions:         map[string]*fakeVersioned{},
		attached:          map[string]bool{},
	}
}

func (f *fakeVersions) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasPrefix(r.URL.Path, "/v2/"):
		f.noteAPI(r)
		f.apis.ServeHTTP(w, r)
	case strings.Contains(r.URL.Path, "/functions"):
		f.lambda(w, r)
	case strings.HasPrefix(r.Header.Get("X-Amz-Target"), "AWSStepFunctions.CreateStateMachine"):
		f.add("CreateStateMachine")
		f.fakeStepFunctions.ServeHTTP(w, r)
	case strings.HasSuffix(r.Header.Get("X-Amz-Target"), "ResourcePolicy"), strings.HasSuffix(r.Header.Get("X-Amz-Target"), "ResourcePolicies"):
		f.logPolicies(w, r)
	default:
		raw, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(strings.NewReader(string(raw)))
		form, _ := url.ParseQuery(string(raw))
		if action := form.Get("Action"); strings.HasSuffix(action, "AttachRolePolicy") || strings.HasSuffix(action, "DetachRolePolicy") || action == "ListAttachedRolePolicies" {
			f.attachments(w, form)
			return
		}
		f.fakeStepFunctions.ServeHTTP(w, r)
	}
}

func (f *fakeVersions) logPolicies(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var in jsonMap
	_ = json.NewDecoder(r.Body).Decode(&in)
	all := []any{}
	switch _, action, _ := strings.Cut(r.Header.Get("X-Amz-Target"), "."); action {
	case "PutResourcePolicy":
		f.logPolicy = jsonMap{"policyDocument": in["policyDocument"], "resourceArn": in["resourceArn"], "policyScope": "RESOURCE", "revisionId": "1"}
	case "DeleteResourcePolicy":
		f.logPolicy = nil
	}
	if f.logPolicy != nil {
		all = append(all, f.logPolicy)
	}
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	_ = json.NewEncoder(w).Encode(jsonMap{"resourcePolicies": all, "resourcePolicy": f.logPolicy, "revisionId": "1"})
}

// attachments keeps which of AWS's policies a role has.
func (f *fakeVersions) attachments(w http.ResponseWriter, form url.Values) {
	f.mu.Lock()
	defer f.mu.Unlock()
	action, key := form.Get("Action"), form.Get("RoleName")+" "+form.Get("PolicyArn")
	result := ""
	switch action {
	case "AttachRolePolicy":
		f.attached[key] = true
	case "DetachRolePolicy":
		delete(f.attached, key)
	default:
		for _, k := range slices.Sorted(maps.Keys(f.attached)) {
			if role, arn, _ := strings.Cut(k, " "); role == form.Get("RoleName") {
				result += "<member><PolicyName>x</PolicyName><PolicyArn>" + arn + "</PolicyArn></member>"
			}
		}
		result = "<IsTruncated>false</IsTruncated><AttachedPolicies>" + result + "</AttachedPolicies>"
	}
	w.Header().Set("Content-Type", "text/xml")
	_, _ = fmt.Fprintf(w, `<%[1]sResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><%[1]sResult>%[2]s</%[1]sResult></%[1]sResponse>`, action, result)
}

func (f *fakeVersions) add(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.order = append(f.order, call)
}

// noteAPI notes what an integration leads to.
func (f *fakeVersions) noteAPI(r *http.Request) {
	if r.Method == http.MethodGet || !strings.Contains(r.URL.Path, "/integrations") {
		return
	}
	raw, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(strings.NewReader(string(raw)))
	var in jsonMap
	_ = json.Unmarshal(raw, &in)
	f.add(fmt.Sprintf("integration to %v", strings.TrimPrefix(fmt.Sprint(in["integrationUri"]), fakeFunctionARN)))
}

func (fn *fakeVersioned) text() string {
	b, _ := json.Marshal(fn.settings)
	return string(b) + fn.code
}

func (fn *fakeVersioned) publish() string {
	if n := len(fn.versions); n == 0 || fn.versions[n-1] != fn.text() {
		fn.versions = append(fn.versions, fn.text())
	}
	return strconv.Itoa(len(fn.versions))
}

func (fn *fakeVersioned) answer(name, version string) jsonMap {
	out := maps.Clone(fn.settings)
	if arns, ok := out["Layers"].([]any); ok { // named in a request, described in an answer
		layers := []any{}
		for _, arn := range arns {
			layers = append(layers, jsonMap{"Arn": arn})
		}
		out["Layers"] = layers
	}
	maps.Copy(out, jsonMap{"FunctionName": name, "FunctionArn": fakeFunctionARN + name, "Version": version, "State": "Active", "LastUpdateStatus": "Successful", "CodeSha256": fn.code, "CodeSize": 1, "PackageType": "Zip", "LastModified": "2027-01-01T00:00:00.000+0000"})
	if version != "$LATEST" {
		out["FunctionArn"] = fakeFunctionARN + name + ":" + version
	}
	return out
}

func (f *fakeVersions) lambda(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	say := func(status int, out any) {
		w.WriteHeader(status)
		if out != nil {
			_ = json.NewEncoder(w).Encode(out)
		}
	}
	fail := func(status int, kind string) {
		w.Header().Set("X-Amzn-Errortype", kind)
		say(status, jsonMap{"Message": "no"})
	}
	var in jsonMap
	raw, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(raw, &in)
	_, rest, _ := strings.Cut(r.URL.Path, "/functions")
	rest, _ = url.PathUnescape(rest)
	path := strings.Split(strings.Trim(rest, "/"), "/")
	name, version, _ := strings.Cut(strings.TrimPrefix(path[0], fakeFunctionARN), ":")
	at, last := "", ""
	if len(path) > 1 {
		at = path[1]
	}
	if len(path) > 2 {
		last = path[2]
	}
	action := strings.TrimSpace(r.Method + " " + at)
	qualifier := r.URL.Query().Get("Qualifier")
	if f.refuse == action {
		f.refuse = ""
		fail(http.StatusForbidden, "AccessDeniedException")
		return
	}
	if name == "" && r.Method == http.MethodPost {
		name = in["FunctionName"].(string)
		code, _ := json.Marshal(in["Code"])
		publish := in["Publish"] == true
		for _, k := range []string{"Code", "Publish", "FunctionName", "Tags"} {
			delete(in, k)
		}
		fn := &fakeVersioned{settings: in, code: string(code), aliases: map[string]string{}, about: map[string]any{}, policies: map[string]map[string]jsonMap{}}
		f.functions[name] = fn
		f.order = append(f.order, "function "+name)
		version = "$LATEST"
		if publish {
			version = fn.publish()
		}
		say(http.StatusCreated, fn.answer(name, version))
		return
	}
	fn := f.functions[name]
	if fn == nil {
		fail(http.StatusNotFound, "ResourceNotFoundException")
		return
	}
	switch action {
	case "GET":
		say(http.StatusOK, jsonMap{"Configuration": fn.answer(name, "$LATEST"), "Code": jsonMap{"RepositoryType": "S3", "Location": "x"}, "Tags": jsonMap{}})
	case "GET configuration":
		if version == "" {
			version = "$LATEST"
		}
		say(http.StatusOK, fn.answer(name, version))
	case "DELETE":
		if qualifier != "" {
			break
		}
		delete(f.functions, name)
		f.order = append(f.order, "no function "+name)
		say(http.StatusNoContent, nil)
		return
	case "GET code-signing-config":
		say(http.StatusOK, jsonMap{"FunctionName": name})
	case "GET versions":
		all := []any{fn.answer(name, "$LATEST")}
		for i := range fn.versions {
			all = append(all, fn.answer(name, strconv.Itoa(i+1)))
		}
		say(http.StatusOK, jsonMap{"Versions": all})
	case "PUT configuration":
		maps.Copy(fn.settings, in)
		f.order = append(f.order, "settings "+name)
		say(http.StatusOK, fn.answer(name, "$LATEST"))
	case "PUT code":
		fn.code = string(raw)
		f.order = append(f.order, "code "+name)
		say(http.StatusOK, fn.answer(name, "$LATEST"))
	case "POST versions":
		version = fn.publish()
		f.order = append(f.order, "version "+version+" of "+name)
		say(http.StatusCreated, fn.answer(name, version))
	case "POST aliases", "PUT aliases", "GET aliases", "DELETE aliases":
		if r.Method == http.MethodPost {
			last = in["Name"].(string)
		} else if fn.aliases[last] == "" {
			fail(http.StatusNotFound, "ResourceNotFoundException")
			return
		}
		if r.Method == http.MethodDelete {
			delete(fn.aliases, last)
			say(http.StatusNoContent, nil)
			return
		}
		if r.Method != http.MethodGet {
			fn.aliases[last], fn.about[last] = in["FunctionVersion"].(string), in["Description"]
			f.order = append(f.order, name+":"+last+" is "+fn.aliases[last])
		}
		routing := fn.split
		if last != "live" {
			routing = nil
		}
		say(http.StatusOK, jsonMap{"RoutingConfig": routing, "AliasArn": fakeFunctionARN + name + ":" + last, "Name": last, "FunctionVersion": fn.aliases[last], "Description": fn.about[last]})
	case "POST policy":
		if qualifier != "" && fn.aliases[qualifier] == "" {
			fail(http.StatusNotFound, "ResourceNotFoundException")
			return
		}
		resource := strings.TrimSuffix(fakeFunctionARN+name+":"+qualifier, ":")
		statement := jsonMap{"Sid": in["StatementId"], "Effect": "Allow", "Action": in["Action"], "Resource": resource,
			"Principal": jsonMap{"Service": in["Principal"]}, "Condition": jsonMap{"ArnLike": jsonMap{"AWS:SourceArn": in["SourceArn"]}}}
		if fn.policies[qualifier] == nil {
			fn.policies[qualifier] = map[string]jsonMap{}
		}
		fn.policies[qualifier][in["StatementId"].(string)] = statement
		f.order = append(f.order, "may call "+strings.TrimPrefix(resource, fakeFunctionARN))
		text, _ := json.Marshal(statement)
		say(http.StatusCreated, jsonMap{"Statement": string(text)})
	case "GET policy":
		if len(fn.policies[qualifier]) == 0 {
			fail(http.StatusNotFound, "ResourceNotFoundException")
			return
		}
		text, _ := json.Marshal(jsonMap{"Version": "2012-10-17", "Statement": slices.Collect(maps.Values(fn.policies[qualifier]))})
		say(http.StatusOK, jsonMap{"Policy": string(text), "RevisionId": "1"})
	case "DELETE policy":
		delete(fn.policies[qualifier], last)
		f.order = append(f.order, "may not call "+strings.TrimSuffix(name+":"+qualifier, ":"))
		say(http.StatusNoContent, nil)
	default:
		f.other = append(f.other, r.Method+" "+r.URL.String())
		fail(http.StatusBadRequest, "ValidationException")
	}
}

// versionsProject is a directory with the real modules of a function, an API and a step function.
type versionsProject struct {
	t       *testing.T
	tf, dir string
	fake    *fakeVersions
	server  *httptest.Server
}

func newVersionsProject(t *testing.T) *versionsProject {
	t.Helper()
	p := &versionsProject{t: t, tf: terraformBinary(t), dir: t.TempDir(), fake: newFakeVersions()}
	p.server = httptest.NewServer(p.fake)
	t.Cleanup(p.server.Close)
	return p
}

func moduleFiles(t *testing.T, module fs.FS) map[string]string {
	t.Helper()
	files := map[string]string{}
	names, err := fs.Glob(module, "*.tf")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		b, err := fs.ReadFile(module, name)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = string(b)
	}
	return files
}

// The modules as they were in earlier releases.
const (
	now            = iota
	beforeCanary   // DD-86: callers always got the newest version
	beforeVersions // DD-83
)

// modules writes the modules as rdk has them now, or as they were.
func (p *versionsProject) modules(release int) {
	p.t.Helper()
	fn, api := moduleFiles(p.t, lambda.New().ModuleFS()), moduleFiles(p.t, httpapi.New().ModuleFS())
	permission := moduleFiles(p.t, os.DirFS("internal/generate/static/invoke-permission"))
	cut := func(files map[string]string, name, old, now string) {
		p.t.Helper()
		if strings.Count(files[name], old) != 1 {
			p.t.Fatalf("%s does not have %q once", name, old)
		}
		files[name] = strings.Replace(files[name], old, now, 1)
	}
	without := func(files map[string]string, block string) {
		p.t.Helper()
		start := strings.Index(files["main.tf"], block+" {\n")
		if start < 0 {
			p.t.Fatalf("there is no %s", block)
		}
		end := start + strings.Index(files["main.tf"][start:], "\n}\n") + 3
		files["main.tf"] = files["main.tf"][:start] + files["main.tf"][end:]
	}
	if release >= beforeCanary {
		without(fn, `resource "aws_lambda_alias" "canary"`)
		api["outputs.tf"] = regexp.MustCompile(`(?s)output "canary_url" \{.*?\n\}\n`).ReplaceAllLiteralString(api["outputs.tf"], "")
		cut(fn, "main.tf", `"What calls this function calls."`, `"What calls this function calls: the newest version."`)
		cut(fn, "main.tf", "\n  lifecycle {\n    ignore_changes = [function_version, routing_config]\n  }\n", "")
		cut(fn, "main.tf", "  depends_on = [aws_lambda_alias.canary]\n", "")
		cut(fn, "main.tf", "\n    Resource     = \"${aws_lambda_function.this.function_name}:${aws_lambda_alias.live.name}\"", "")
		without(api, `resource "aws_lambda_permission" "canary"`)
		without(api, "moved")
		api["main.tf"] = regexp.MustCompile(`(?m)^  integration_uri .*$`).ReplaceAllLiteralString(api["main.tf"], "  integration_uri = each.value")
		cut(api, "main.tf", "[aws_lambda_permission.live, aws_lambda_permission.canary]", "[aws_lambda_permission.live]")
		cut(api, "main.tf", "aws_lambda_permission.live, aws_lambda_permission.canary, aws_lambda_permission.this,", "aws_lambda_permission.live, aws_lambda_permission.this,")
		cut(api, "main.tf", "  for_each = local.stages\n", "")
		cut(api, "main.tf", "= each.key\n  auto_deploy     = true\n  stage_variables = { rdk_alias = each.value }\n", "= \"$default\"\n  auto_deploy     = true\n")
		api["main.tf"] = strings.ReplaceAll(api["main.tf"], `aws_apigatewayv2_stage.this["$default"]`, "aws_apigatewayv2_stage.this")
		cut(api, "main.tf", ", Stage = aws_apigatewayv2_stage.this.name }", " }")
	}
	if release == beforeVersions {
		cut(fn, "main.tf", "  publish = true\n", "")
		without(fn, `resource "aws_lambda_alias" "live"`)
		cut(fn, "outputs.tf", `"${aws_lambda_function.this.arn}:${aws_lambda_alias.live.name}"`, "aws_lambda_function.this.arn")
		without(api, `resource "aws_lambda_permission" "live"`)
		cut(api, "main.tf", "  depends_on = [aws_lambda_permission.live]\n", "")
		cut(api, "main.tf", "aws_lambda_permission.live, aws_lambda_permission.this,", "aws_lambda_permission.this,")
		without(permission, `resource "aws_lambda_permission" "live"`)
		cut(permission, "main.tf", "  depends_on = [aws_lambda_permission.live]\n", "")
		cut(permission, "outputs.tf", "[aws_lambda_permission.live, aws_lambda_permission.this]", "[aws_lambda_permission.this]")
	}
	for module, files := range map[string]map[string]string{"lambda": fn, "http-api": api, "invoke-permission": permission, "stepfunction": moduleFiles(p.t, stepfunction.New().ModuleFS())} {
		for name, text := range files {
			writeFiles(p.t, p.dir, map[string]string{filepath.Join(module, name): text})
		}
	}
}

const versionsFunction = `"source": "./lambda", "name": "demo-dev-api", "role_name": "demo-dev-api", "role_path": "/rdk/demo/dev/", "role_boundary_name": "boundary", "log_group_name": "/demo/dev/api", "description": %q,
"memory_mb": 128, "timeout_seconds": 3, "zip_path": "code.zip", "environment": {"name": "dev", "type": "dev"}, "errors_alarm_name": "demo-dev-api-errors", "alarm_topic": ""`

// root writes the root module, with the function's description, more of its inputs, and more modules.
func (p *versionsProject) root(description, inputs, modules string) {
	p.t.Helper()
	const provider = `"region":"ap-southeast-2","access_key":"none","secret_key":"none","skip_credentials_validation":true,"skip_metadata_api_check":true,"max_retries":1`
	writeFiles(p.t, p.dir, map[string]string{"main.tf.json": `{"terraform":{"required_providers":{"aws":{"source":"hashicorp/aws","version":"6.75.0"}}},
"provider":{"aws":[{` + provider + `},{"alias":"untagged",` + provider + `}]},
"module":{"api":{` + fmt.Sprintf(versionsFunction, description) + inputs + `}` + modules + `}}`})
}

const versionsAPI = `, "core": {"source": "./http-api", "providers": {"aws": "aws", "aws.untagged": "aws.untagged"}, "name": "demo-dev-core", "description": "d", "log_group_name": "/demo/dev/core", "errors_alarm_name": "demo-dev-core-errors", "alarm_topic": "",
"functions": {"api": "${module.api.function_arn}"}, "routes": {"GET /x": {"function": "api", "authorization": "AWS_IAM"}}, "document_function": "api"}`

func (p *versionsProject) terraform(command string, args ...string) (string, error) {
	return terraformAt(p.server.URL, p.tf, p.dir, append([]string{command, "-input=false", "-no-color"}, args...)...)
}

// took is what AWS was asked to change since the last time, in its order. Terraform adds permissions at the same time, so
// those beside each other are sorted.
func (p *versionsProject) took() []string {
	p.fake.mu.Lock()
	defer p.fake.mu.Unlock()
	out := p.fake.order
	p.fake.order = nil
	for i := 0; i < len(out); i++ {
		end := i
		for end < len(out) && strings.HasPrefix(out[end], "may call ") {
			end++
		}
		slices.Sort(out[i:end])
		i = max(i, end-1)
	}
	if len(p.fake.other)+len(p.fake.apis.other) > 0 {
		p.t.Errorf("not known here: %v %v", p.fake.other, p.fake.apis.other)
	}
	return out
}

// apply applies, and checks that nothing is then left to change.
func (p *versionsProject) apply(name string, want ...string) {
	p.t.Helper()
	if out, err := p.terraform("apply", "-auto-approve"); err != nil {
		p.t.Fatalf("%s: %v\n%s\n%v", name, err, out, p.took())
	}
	got := p.took()
	if !slices.Equal(got, want) {
		p.t.Errorf("%s: AWS was asked to change\n%s\nwant\n%s", name, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if out, err := p.terraform("plan", "-detailed-exitcode"); err != nil {
		p.t.Errorf("%s: there is still something to change: %v\n%s", name, err, out)
	}
}

func (p *versionsProject) init() {
	p.t.Helper()
	writeFiles(p.t, p.dir, map[string]string{"code.zip": "one"})
	initTerraform(p.t, p.tf, p.dir)
}

// stageVariables is the variables of a stage of the API.
func (p *versionsProject) stageVariables(stage string) any {
	p.fake.mu.Lock()
	defer p.fake.mu.Unlock()
	p.fake.apis.mu.Lock()
	defer p.fake.apis.mu.Unlock()
	return p.fake.apis.parts["stages"][stage]["stageVariables"]
}

const byStage = "arn:aws:apigateway:ap-southeast-2:lambda:path/2015-03-31/functions/" + fakeFunctionARN + "demo-dev-api:${stageVariables.rdk_alias}/invocations"

// An API and its function from before functions had versions are upgraded, and the function changes. At each moment the
// API may call what it leads to, and what it led to, which AWS still calls for some seconds after. Terraform moves canary and
// never live (DD-86): canary.sh does. A deployment that stops before it publishes is put right by the next one, once the
// pipeline has published what was left (versions.sh): without that, Terraform sees nothing to do.
func TestAFunctionGetsVersions(t *testing.T) {
	t.Parallel()
	p := newVersionsProject(t)
	p.modules(beforeVersions)
	p.root("one", "", versionsAPI)
	p.init()
	if out, err := p.terraform("apply", "-auto-approve"); err != nil {
		t.Fatalf("%v\n%s\n%v", err, out, p.took())
	}
	p.took()

	p.modules(now)
	plan, err := p.terraform("plan")
	if err != nil || !strings.Contains(plan, `-> "`+byStage+`"`) {
		t.Errorf("the plan of an upgrade does not say where the API will lead: %v\n%s", err, plan)
	}
	if strings.Contains(plan, "aws_apigatewayv2_stage.this[\"$default\"] will be created") {
		t.Errorf("the API's stage is made again:\n%s", plan)
	}
	p.apply("the upgrade", "version 1 of demo-dev-api", "demo-dev-api:canary is 1", "demo-dev-api:live is 1", "may call demo-dev-api:canary", "may call demo-dev-api:live", "integration to "+byStage)
	for stage, want := range map[string]string{"$default": "map[rdk_alias:live]", "canary": "map[rdk_alias:canary]"} {
		if got := fmt.Sprint(p.stageVariables(stage)); got != want {
			t.Errorf("the variables of the stage %s are %s", stage, got)
		}
	}

	p.root("two", "", versionsAPI)
	p.apply("other settings", "settings demo-dev-api", "version 2 of demo-dev-api", "demo-dev-api:canary is 2")
	writeFiles(t, p.dir, map[string]string{"code.zip": "two"})
	p.apply("other code", "code demo-dev-api", "version 3 of demo-dev-api", "demo-dev-api:canary is 3")

	writeFiles(t, p.dir, map[string]string{"code.zip": "three"})
	p.fake.mu.Lock()
	p.fake.refuse = "POST versions"
	p.fake.mu.Unlock()
	if out, err := p.terraform("apply", "-auto-approve"); err == nil || !strings.Contains(out, "publishing Lambda Function") {
		t.Fatalf("it should stop before it publishes: %v\n%s", err, out)
	}
	p.took()
	if out, err := p.terraform("plan", "-detailed-exitcode"); err != nil {
		t.Errorf("Terraform now sees what was not published, so versions.sh need not publish: %v\n%s", err, out)
	}
	p.fake.mu.Lock()
	p.fake.functions["demo-dev-api"].publish()
	p.fake.mu.Unlock()
	p.apply("after versions.sh", "demo-dev-api:canary is 4")

	// Wherever live is, and a split of it too, is no business of Terraform's.
	p.fake.mu.Lock()
	p.fake.functions["demo-dev-api"].aliases["live"] = "2"
	p.fake.functions["demo-dev-api"].split = jsonMap{"AdditionalVersionWeights": jsonMap{"4": 0.1}}
	p.fake.mu.Unlock()
	p.apply("in a rollout")

	if out, err := p.terraform("destroy", "-auto-approve"); err != nil || len(p.fake.functions) != 0 {
		t.Errorf("%v, still %v\n%s", err, p.fake.functions, out)
	}
}

// A project whose callers use live already: that stays at the old code through the upgrade, and nothing else of the API is
// made again. The stage has the variable before the API uses it, as canary.sh --prepare set it.
func TestAnUpgradeToRollouts(t *testing.T) {
	t.Parallel()
	p := newVersionsProject(t)
	p.modules(beforeCanary)
	p.root("one", "", versionsAPI)
	p.init()
	p.apply("before", "function demo-dev-api", "demo-dev-api:live is 1", "may call demo-dev-api", "may call demo-dev-api:live", "integration to demo-dev-api:live")
	p.fake.apis.mu.Lock()
	p.fake.apis.parts["stages"]["$default"]["stageVariables"] = jsonMap{"rdk_alias": "live"}
	p.fake.apis.mu.Unlock()

	p.modules(now)
	writeFiles(t, p.dir, map[string]string{"code.zip": "two"})
	p.apply("the upgrade", "code demo-dev-api", "version 2 of demo-dev-api", "demo-dev-api:canary is 2", "demo-dev-api:live is 1", "may call demo-dev-api:canary", "integration to "+byStage)
}

// What a module of the project's own makes keeps its permission too, when the function gets versions.
func TestAConnectionOfAModuleGetsLive(t *testing.T) {
	t.Parallel()
	p := newVersionsProject(t)
	const connection = `, "on_upload": {"source": "./invoke-permission", "consumer": "on-upload", "function_arn": "${module.api.function_arn}", "service": "events.amazonaws.com", "source_arn": "arn:aws:events:ap-southeast-2:123456789012:rule/x"}`
	p.modules(beforeVersions)
	p.root("one", "", connection)
	p.init()
	if out, err := p.terraform("apply", "-auto-approve"); err != nil {
		t.Fatalf("%v\n%s\n%v", err, out, p.took())
	}
	if got := p.took(); !slices.Contains(got, "may call demo-dev-api") {
		t.Fatalf("before the upgrade, nothing may call the function: %v", got)
	}
	p.modules(now)
	p.apply("the upgrade", "version 1 of demo-dev-api", "demo-dev-api:canary is 1", "demo-dev-api:live is 1", "may call demo-dev-api:live")
}

// On a first deployment the step function waits for the alias, though its steps name it without that: AWS checks them
// in the plan. So it does where the function also starts the jobs that call it, which must be no cycle.
func TestAStepFunctionWaitsForLive(t *testing.T) {
	t.Parallel()
	for name, inputs := range map[string]string{
		"a function that does a step":             "",
		"one that also starts the jobs with that": `, "connection_values": {"JOB_STATE_MACHINE_ARN": "${module.job.arn_by_name}"}, "policy_statements": [{"effect": "Allow", "actions": ["states:StartExecution"], "resources": ["${module.job.arn_by_name}"]}]`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newVersionsProject(t)
			p.modules(now)
			p.root("one", inputs, `, "job": {"source": "./stepfunction", "name": "demo-dev-job", "description": "d", "role_name": "demo-dev-job", "role_path": "/rdk/demo/dev/", "role_boundary_name": "boundary", "failed_alarm_name": "demo-dev-job-failed", "log_group_name": "/demo/dev/job",
"project": "demo", "function_arns": {"api": "${module.api.function_arn}"}, "definition": {"StartAt": "Do", "States": {"Do": {"Type": "Task", "Resource": "arn:@rdk-partition@:states:::lambda:invoke", "Arguments": {"FunctionName": "${module.api.arn_by_name}"}, "End": true}}}}`)
			p.init()
			out, err := p.terraform("plan")
			p.fake.mu.Lock()
			checked := p.fake.used["states:ValidateStateMachineDefinition"]
			p.fake.mu.Unlock()
			if err != nil || !checked {
				t.Errorf("AWS does not check the steps in the first plan: %v\n%s", err, out)
			}
			p.apply("new", "function demo-dev-api", "demo-dev-api:canary is 1", "demo-dev-api:live is 1", "CreateStateMachine")
			p.fake.mu.Lock()
			defer p.fake.mu.Unlock()
			if got := fmt.Sprint(p.fake.machines["demo-dev-job"]["definition"]); !strings.Contains(got, `"`+fakeFunctionARN+`demo-dev-api:live"`) {
				t.Errorf("the steps are %s", got)
			}
			if got := p.fake.policies["demo-dev-job/steps-demo-dev-job"]; !strings.Contains(got, `"`+fakeFunctionARN+`demo-dev-api:live"`) || !strings.Contains(got, `"`+fakeFunctionARN+`demo-dev-api"`) {
				t.Errorf("the steps' role may %s", got)
			}
		})
	}
}
