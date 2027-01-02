package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
)

// fakeFunctions keeps functions as Lambda's API does, in memory.
type fakeFunctions struct {
	mu        sync.Mutex
	functions map[string]map[string]any
	published map[string][]map[string]any // the versions of each function, the oldest first
	aliases   map[string]map[string]any   // the aliases, each by "<function>:<its name>"
	calls     []string                    // each change, and the variables that it left
	other     []string                    // requests it does not know
}

// seen returns the changes and the unknown requests so far.
func (f *fakeFunctions) seen() (calls, other []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls), slices.Clone(f.other)
}

func (f *fakeFunctions) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path == "/" { // STS
		w.Header().Set("Content-Type", "text/xml")
		_, _ = w.Write([]byte(`<GetCallerIdentityResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><GetCallerIdentityResult>
<Arn>arn:aws:iam::123456789012:user/x</Arn><UserId>x</UserId><Account>123456789012</Account>
</GetCallerIdentityResult></GetCallerIdentityResponse>`))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/") // <version>/functions/<name>/<what>
	for len(parts) < 4 {
		parts = append(parts, "")
	}
	// A name or an ARN, which can have a version at its end.
	name, qualifier, _ := strings.Cut(strings.TrimPrefix(parts[2], fakeFunctionARN), ":")
	if qualifier == "" {
		qualifier = r.URL.Query().Get("Qualifier")
	}
	what := parts[3]
	var in map[string]any
	if body, _ := io.ReadAll(r.Body); len(body) > 0 {
		if err := json.Unmarshal(body, &in); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
	}
	if name == "" && r.Method == http.MethodPost {
		name = in["FunctionName"].(string)
		delete(in, "Code")
		arn := "arn:aws:lambda:ap-southeast-2:123456789012:function:" + name
		f.functions[name] = map[string]any{"FunctionArn": arn, "Version": "$LATEST", "State": "Active", "LastUpdateStatus": "Successful",
			"LastModified": "2026-01-01T00:00:00.000+0000", "PackageType": "Zip", "CodeSha256": "x"}
		publish := in["Publish"] == true
		delete(in, "Publish")
		f.change("create", name, in)
		answer := f.functions[name]
		if publish {
			answer = f.publish(name)
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(answer)
		return
	}
	function, ok := f.functions[name]
	if n, err := strconv.Atoi(qualifier); err == nil && n > 0 && n <= len(f.published[name]) {
		function = f.published[name][n-1]
	}
	switch {
	case !ok:
		w.Header().Set("X-Amzn-Errortype", "ResourceNotFoundException")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"Message":"none"}`))
	case r.Method == http.MethodGet && what == "":
		_ = json.NewEncoder(w).Encode(map[string]any{"Configuration": function, "Code": map[string]string{}, "Tags": function["Tags"]})
	case r.Method == http.MethodGet && what == "configuration":
		_ = json.NewEncoder(w).Encode(function)
	case r.Method == http.MethodGet && what == "versions":
		_ = json.NewEncoder(w).Encode(map[string]any{"Versions": append([]map[string]any{function}, f.published[name]...)})
	case r.Method == http.MethodPost && what == "versions":
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(f.publish(name))
	case r.Method == http.MethodPost && what == "aliases", r.Method == http.MethodPut && what == "aliases":
		if f.aliases == nil {
			f.aliases = map[string]map[string]any{}
		}
		alias, _ := in["Name"].(string)
		if r.Method == http.MethodPut {
			alias = parts[4]
		}
		f.aliases[name+":"+alias] = map[string]any{"Name": alias, "AliasArn": fmt.Sprint(function["FunctionArn"], ":", alias), "FunctionVersion": in["FunctionVersion"], "Description": in["Description"]}
		_ = json.NewEncoder(w).Encode(f.aliases[name+":"+alias])
	case r.Method == http.MethodGet && what == "aliases" && len(parts) > 4 && f.aliases[name+":"+parts[4]] != nil:
		_ = json.NewEncoder(w).Encode(f.aliases[name+":"+parts[4]])
	case r.Method == http.MethodGet && what == "code-signing-config":
		_ = json.NewEncoder(w).Encode(map[string]string{"FunctionName": name})
	case r.Method == http.MethodPut && what == "configuration":
		f.change("update", name, in)
		_ = json.NewEncoder(w).Encode(function)
	case r.Method == http.MethodPut && what == "code":
		f.change("code", name, map[string]any{})
		_ = json.NewEncoder(w).Encode(function)
	case r.Method == http.MethodDelete && what == "":
		delete(f.functions, name)
		w.WriteHeader(http.StatusNoContent)
	default:
		f.other = append(f.other, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
	}
}

// publish makes a version of what the function is now.
func (f *fakeFunctions) publish(name string) map[string]any {
	version := maps.Clone(f.functions[name])
	version["Version"] = strconv.Itoa(len(f.published[name]) + 1)
	version["FunctionArn"] = fmt.Sprint(version["FunctionArn"], ":", version["Version"])
	if f.published == nil {
		f.published = map[string][]map[string]any{}
	}
	f.published[name] = append(f.published[name], version)
	return version
}

// change applies in to a function. Lambda leaves what a request does not name.
func (f *fakeFunctions) change(what, name string, in map[string]any) {
	function := f.functions[name]
	if arns, ok := in["Layers"].([]any); ok { // named in a request, described in an answer
		var layers []any
		for _, arn := range arns {
			layers = append(layers, map[string]any{"Arn": arn})
		}
		in["Layers"] = layers
	}
	maps.Copy(function, in)
	environment, _ := function["Environment"].(map[string]any)
	variables, _ := json.Marshal(environment["Variables"])
	f.calls = append(f.calls, what+" "+string(variables))
}

// lambdaRoot gives a function values that Terraform cannot know until it applies
// (terraform_data's output, when its input changes), as a connection's are when
// what it connects to is new.
const lambdaRoot = `
variable "text" { default = "" }
variable "description" { default = "d" }
variable "known" { default = false }
variable "own" {
  type    = map(string)
  default = {}
}
variable "names" {
  type    = list(string)
  default = []
}

provider "aws" {
  region                      = "ap-southeast-2"
  access_key                  = "none"
  secret_key                  = "none"
  skip_credentials_validation = true
  skip_requesting_account_id  = true
  skip_metadata_api_check     = true
  max_retries                 = 1
}

resource "terraform_data" "source" { input = var.text }

module "function" {
  source             = "./lambda"
  name               = "f"
  role_name          = "r"
  role_path          = "/"
  role_boundary_name = "b"
  log_group_name     = "/g"
  errors_alarm_name  = "f-errors"
  alarm_topic        = "arn:aws:sns:ap-southeast-2:123456789012:on-call"
  description        = var.description
  memory_mb          = 128
  timeout_seconds    = 3
  zip_path           = "function.zip"
  environment        = { name = "live", type = "prod" }
  variables          = var.own
  connection_values  = merge({ for n in var.names : n => terraform_data.source.output }, length(var.names) > 0 || var.known ? { KNOWN = "known" } : {})
}
`

// deployedFunction is what a function's module was given.
type deployedFunction struct {
	module, name, role, path, boundary, logs string
	tags                                     map[string]any
}

// lambdaState has the rest of the module, which is not tested here, as deployed.
// Nothing asks AWS about it.
func lambdaState(provider string, f deployedFunction) string {
	resource := func(kind, name string, version int, attributes map[string]any) map[string]any {
		return map[string]any{"module": "module." + f.module, "mode": "managed", "type": kind, "name": name, "provider": `provider["` + provider + `"]`,
			"instances": []any{map[string]any{"schema_version": version, "attributes": attributes}}}
	}
	attachment := func(name, policy string) map[string]any {
		arn := "arn:aws:iam::aws:policy/" + policy
		return resource("aws_iam_role_policy_attachment", name, 0, map[string]any{"id": f.role + "/" + arn, "role": f.role, "policy_arn": arn})
	}
	b, _ := json.Marshal(map[string]any{"version": 4, "terraform_version": "1.10.0", "serial": 1, "lineage": "x", "outputs": map[string]any{}, "resources": []any{
		resource("aws_cloudwatch_log_group", "this", 0, map[string]any{"id": f.logs, "name": f.logs, "arn": "arn:aws:logs:ap-southeast-2:123456789012:log-group:" + f.logs,
			"region": "ap-southeast-2", "retention_in_days": 30, "skip_destroy": false, "deletion_protection_enabled": false, "log_group_class": "STANDARD", "name_prefix": "", "tags_all": f.tags}),
		resource("aws_iam_role", "this", 0, map[string]any{"id": f.role, "name": f.role, "arn": "arn:aws:iam::123456789012:role" + f.path + f.role, "path": f.path,
			"permissions_boundary": "arn:aws:iam::123456789012:policy/" + f.boundary, "force_detach_policies": false, "max_session_duration": 3600, "name_prefix": "", "description": "",
			"assume_role_policy":  `{"Statement":[{"Action":"sts:AssumeRole","Effect":"Allow","Principal":{"Service":"lambda.amazonaws.com"}}],"Version":"2012-10-17"}`,
			"managed_policy_arns": []any{}, "inline_policy": []any{}, "tags_all": f.tags, "unique_id": "x", "create_date": "2026-01-01T00:00:00Z"}),
		attachment("basic_execution", "service-role/AWSLambdaBasicExecutionRole"),
		attachment("xray", "AWSXRayDaemonWriteAccess"),
		resource("aws_iam_role_policy", "traces", 0, map[string]any{"id": f.role + ":traces", "role": f.role, "name": "traces", "name_prefix": "", "policy": lambda.TracesPolicy}),
		resource("aws_cloudwatch_metric_alarm", "errors", 1, map[string]any{"id": f.name + "-errors", "alarm_name": f.name + "-errors", "arn": "arn:aws:cloudwatch:ap-southeast-2:123456789012:alarm:" + f.name + "-errors",
			"alarm_description": "The function " + f.name + " crashed, ran out of time or returned an error to AWS in 5 minutes. See its log, " + f.logs + ".",
			"region":            "ap-southeast-2", "namespace": "AWS/Lambda", "metric_name": "Errors", "dimensions": map[string]any{"FunctionName": f.name, "Resource": f.name + ":live"}, "statistic": "Sum", "period": 300,
			"comparison_operator": "GreaterThanOrEqualToThreshold", "threshold": 1, "evaluation_periods": 1, "treat_missing_data": "notBreaching", "actions_enabled": true,
			"alarm_actions": []any{"arn:aws:sns:ap-southeast-2:123456789012:on-call"}, "ok_actions": []any{"arn:aws:sns:ap-southeast-2:123456789012:on-call"}, "tags_all": f.tags}),
	}})
	return string(b)
}

// The provider hides a function's first environment variables from the plan if any
// of them is not known until the apply. The apply then succeeded without them, or
// failed ("inconsistent final plan") if anything else about the function changed.
func TestAFunctionGetsItsVariablesInOneApply(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	registry := "registry.terraform.io/hashicorp/aws"
	if filepath.Base(tf) == "tofu" {
		registry = "registry.opentofu.org/hashicorp/aws"
	}
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "lambda"), lambda.New().ModuleFS()); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, map[string]string{"main.tf": lambdaRoot, "pin.tf.json": pinnedProvider, "function.zip": "not really a zip",
		"terraform.tfstate": lambdaState(registry, deployedFunction{"function", "f", "r", "/", "b", "/g", map[string]any{}})})
	initTerraform(t, tf, dir)

	// The module as it was, by the start of the test's name: a function that it deployed
	// must be updated once, in place, and have its variables at once.
	module := filepath.Join("lambda", "main.tf")
	now, err := os.ReadFile(filepath.Join(dir, module))
	if err != nil {
		t.Fatal(err)
	}
	before := map[string]string{}
	for from, block := range map[string]string{
		"upgrade from none": `  dynamic "environment" {
    for_each = length(var.connection_values) > 0 ? [var.connection_values] : []
    content {
      variables = environment.value
    }
  }
`,
		"upgrade from v0.3.9": `  environment {
    variables = length(var.connection_values) > 0 ? var.connection_values : { RDK_CONNECTIONS = "none" }
  }
`,
		"upgrade from own": `  environment {
    variables = length(var.variables) + length(var.connection_values) > 0 ? merge(var.variables, var.connection_values) : { RDK_CONNECTIONS = "none" }
  }
`,
	} {
		before[from] = regexp.MustCompile(`(?m)^  environment \{\n.*\n  \}\n`).ReplaceAllLiteralString(string(now), block)
		if before[from] == string(now) {
			t.Fatal("the module has no environment block to replace")
		}
	}

	type step struct {
		name string
		vars []string
		want string // the change to the function, if any
	}
	const (
		rdk  = `"RDK_ENVIRONMENT":"live","RDK_ENVIRONMENT_TYPE":"prod","RDK_LOWEST_LEVEL":"info","RDK_RECORD_TRACES":"true"}`
		none = `{` + rdk // no others
		old  = `{"RDK_CONNECTIONS":"none"}`
	)
	for name, steps := range map[string][]step{
		"later": {
			{"no connection", nil, "create " + none},
			{"the first", []string{`-var=text=one`, `-var=names=["A"]`}, `update {"A":"one","KNOWN":"known",` + rdk},
			{"others", []string{`-var=text=two`, `-var=names=["B","C"]`}, `update {"B":"two","C":"two","KNOWN":"known",` + rdk},
			{"the last is removed", []string{`-var=text=two`}, "update " + none},
			{"the first, with another change", []string{`-var=text=three`, `-var=names=["A"]`, `-var=description=e`}, `update {"A":"three","KNOWN":"known",` + rdk},
		},
		// What the definition itself sets is always known.
		"own variables": {
			{"only those", []string{`-var=own={"OWN":"1"}`}, `create {"OWN":"1",` + rdk},
			{"the first connection", []string{`-var=own={"OWN":"1"}`, `-var=text=one`, `-var=names=["A"]`}, `update {"A":"one","KNOWN":"known","OWN":"1",` + rdk},
			{"an own one changes", []string{`-var=own={"OWN":"2"}`, `-var=text=one`, `-var=names=["A"]`}, `update {"A":"one","KNOWN":"known","OWN":"2",` + rdk},
			{"the last connection is removed", []string{`-var=own={"OWN":"2"}`, `-var=text=one`}, `update {"OWN":"2",` + rdk},
			{"the first connection, with another change", []string{`-var=own={"OWN":"2"}`, `-var=text=two`, `-var=names=["A"]`, `-var=description=e`}, `update {"A":"two","KNOWN":"known","OWN":"2",` + rdk},
			{"none at all", []string{`-var=text=two`, `-var=description=e`}, "update " + none},
			{"the first own one", []string{`-var=own={"OWN":"3"}`, `-var=text=two`, `-var=description=e`}, `update {"OWN":"3",` + rdk},
		},
		"from the start": {
			{"new", []string{`-var=text=one`, `-var=names=["A"]`}, `create {"A":"one","KNOWN":"known",` + rdk},
		},
		// From here, the first step is with an old module.
		"upgrade from none, connected": {
			{"old", []string{`-var=text=one`, `-var=names=["A"]`}, `create {"A":"one","KNOWN":"known"}`},
			{"new", []string{`-var=text=one`, `-var=names=["A"]`}, `update {"A":"one","KNOWN":"known",` + rdk},
		},
		"upgrade from none, no connection": {
			{"old", nil, "create null"},
			{"new", nil, "update " + none},
		},
		"upgrade from none, with the first": { // which is known, as a bucket's are
			{"old", nil, "create null"},
			{"new", []string{`-var=known=true`}, `update {"KNOWN":"known",` + rdk},
		},
		"upgrade from v0.3.9, no connection": {
			{"old", nil, "create " + old},
			{"new", nil, "update " + none},
		},
		"upgrade from v0.3.9, with the first, and another change": {
			{"old", nil, "create " + old},
			{"new", []string{`-var=text=one`, `-var=names=["A"]`, `-var=own={"OWN":"1"}`, `-var=description=e`}, `update {"A":"one","KNOWN":"known","OWN":"1",` + rdk},
		},
		"upgrade from v0.3.9, connected, with the first own one": {
			{"old", []string{`-var=text=one`, `-var=names=["A"]`}, `create {"A":"one","KNOWN":"known"}`},
			{"new", []string{`-var=text=one`, `-var=names=["A"]`, `-var=own={"OWN":"1"}`}, `update {"A":"one","KNOWN":"known","OWN":"1",` + rdk},
		},
		"upgrade from own": {
			{"old", []string{`-var=own={"OWN":"1"}`}, `create {"OWN":"1"}`},
			{"new", []string{`-var=own={"OWN":"1"}`}, `update {"OWN":"1",` + rdk},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := cloneTerraform(t, dir)
			from, _, _ := strings.Cut(name, ",")
			was, upgrade := before[from]
			if upgrade != strings.HasPrefix(name, "upgrade") {
				t.Fatalf("there is no old module for %q", from)
			}
			if upgrade {
				writeFiles(t, dir, map[string]string{module: was})
			}
			var want []string
			api := &fakeFunctions{functions: map[string]map[string]any{}}
			server := httptest.NewServer(api)
			defer server.Close()
			for i, s := range steps {
				if upgrade && i == 1 {
					writeFiles(t, dir, map[string]string{module: string(now)})
				}
				if s.want != "" {
					want = append(want, s.want)
				}
				args := append([]string{"-input=false", "-no-color", "-refresh=false"}, s.vars...)
				out, err := terraformAt(server.URL, tf, dir, append([]string{"apply", "-auto-approve"}, args...)...)
				calls, other := api.seen()
				if err != nil || len(other) != 0 {
					t.Fatalf("%s: %v, unexpected requests %v\n%s", s.name, err, other, out)
				}
				if !slices.Equal(calls, want) {
					t.Fatalf("%s: the changes were %q, want %q\n%s", s.name, calls, want, out)
				}
				if strings.Contains(out, "must be replaced") {
					t.Errorf("%s: something was replaced\n%s", s.name, out)
				}
				// Nothing is left to do.
				if out, err := terraformAt(server.URL, tf, dir, append([]string{"plan", "-detailed-exitcode"}, args...)...); err != nil {
					t.Fatalf("%s: the plan after it: %v\n%s", s.name, err, out)
				}
			}
		})
	}
}
