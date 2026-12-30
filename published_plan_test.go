package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// fakeParameters is SSM Parameter Store, as far as rdk's modules ask it anything. Its pages are
// short, as AWS may give fewer than asked for.
type fakeParameters struct {
	mu         sync.Mutex
	parameters map[string]jsonMap // with Type, Value and Tags
	reads      []string           // each lookup by path
	changes    []string           // each parameter made, changed or deleted
	other      []string           // requests it does not know
}

func (f *fakeParameters) set(name, kind, value string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.parameters[name] = jsonMap{"Type": kind, "Value": value, "Tags": jsonMap{}}
}

func (f *fakeParameters) remove(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.parameters, name)
}

// serve starts a server of Parameter Store, and of the other services that pools knows.
func (f *fakeParameters) serve(pools *fakePools) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if service, _, _ := strings.Cut(r.Header.Get("X-Amz-Target"), "."); service == "AmazonSSM" {
			f.ServeHTTP(w, r)
			return
		}
		pools.ServeHTTP(w, r)
	}))
}

func (f *fakeParameters) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, action, _ := strings.Cut(r.Header.Get("X-Amz-Target"), ".")
	var in jsonMap
	body, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(body, &in); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	out, code := f.call(action, in)
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	if code != "" {
		w.WriteHeader(http.StatusBadRequest)
		out = jsonMap{"__type": code, "message": action}
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (f *fakeParameters) call(action string, in jsonMap) (jsonMap, string) {
	name, _ := in["Name"].(string)
	if id, ok := in["ResourceId"].(string); ok {
		name = id
	}
	shown := func(name string) jsonMap {
		return jsonMap{"Name": name, "Type": f.parameters[name]["Type"], "Value": f.parameters[name]["Value"], "Version": 1, "DataType": "text", "Tier": "Standard",
			"ARN": "arn:aws:ssm:ap-southeast-2:123456789012:parameter" + name}
	}
	tag := func() {
		list, _ := in["Tags"].([]any)
		for _, t := range list {
			f.parameters[name]["Tags"].(jsonMap)[t.(jsonMap)["Key"].(string)] = t.(jsonMap)["Value"]
		}
	}
	_, there := f.parameters[name]
	switch action {
	case "GetParametersByPath":
		b, _ := json.Marshal(in)
		path, _ := in["Path"].(string)
		var found []any
		for _, n := range slices.Sorted(maps.Keys(f.parameters)) {
			if strings.HasPrefix(n, strings.TrimSuffix(path, "/")+"/") {
				found = append(found, shown(n))
			}
		}
		at := 0
		if token, ok := in["NextToken"].(string); ok {
			_, _ = fmt.Sscan(token, &at)
		} else {
			f.reads = append(f.reads, string(b))
		}
		const page = 2
		out := jsonMap{"Parameters": found[at:min(at+page, len(found))]}
		if at+page < len(found) {
			out["NextToken"] = fmt.Sprint(at + page)
		}
		return out, ""
	case "PutParameter":
		f.changes = append(f.changes, action+" "+name)
		if over, _ := in["Overwrite"].(bool); there && !over {
			return nil, "ParameterAlreadyExists"
		}
		if !there {
			f.parameters[name] = jsonMap{"Tags": jsonMap{}}
		}
		f.parameters[name]["Type"], f.parameters[name]["Value"] = in["Type"], in["Value"]
		tag()
		return jsonMap{"Version": 1}, ""
	case "GetParameter":
		if !there {
			return nil, "ParameterNotFound"
		}
		return jsonMap{"Parameter": shown(name)}, ""
	case "DescribeParameters":
		b, _ := json.Marshal(in)
		out := []any{}
		for n := range f.parameters {
			if strings.Contains(string(b), `"`+n+`"`) {
				out = append(out, shown(n))
			}
		}
		return jsonMap{"Parameters": out}, ""
	case "ListTagsForResource":
		out := []any{}
		for k, v := range f.parameters[name]["Tags"].(jsonMap) {
			out = append(out, jsonMap{"Key": k, "Value": v})
		}
		return jsonMap{"TagList": out}, ""
	case "AddTagsToResource":
		tag()
		return jsonMap{}, ""
	case "DeleteParameter":
		f.changes = append(f.changes, action+" "+name)
		delete(f.parameters, name)
		return jsonMap{}, ""
	}
	f.other = append(f.other, action)
	return nil, "ValidationException"
}

// deployedProject is a project of rdk's, with a pipeline that works except for S3: its state is a
// local file.
type deployedProject struct {
	work, bin, temp, api, tf, repository string
}

func newDeployedProject(t *testing.T, tf, api, project string, files map[string]string) deployedProject {
	t.Helper()
	p := deployedProject{work: t.TempDir(), bin: t.TempDir(), temp: t.TempDir(), api: api, tf: tf, repository: "acme-org/" + project}
	definitions, modules := map[string]string{
		"rdk/config.yaml": "kind: config\nname: " + project + "\n",
		"rdk/dev.yaml":    "kind: environment\nname: dev\ndescription: Development\ntype: dev\naccount: workloads-dev\n",
		"rdk/deployments/github.com/acme-org/" + project + ".yaml": "github:\n  repository_id: \"1508062318\"\n  owner_id: \"41766555\"\naws:\n" +
			"  accounts:\n    workloads-dev: \"123456789012\"\nenvironments:\n  dev: {region: ap-southeast-2, alarm_topic: \"arn:aws:sns:ap-southeast-2:123456789012:on-call\"}\n",
	}, map[string]string{}
	for name, text := range files {
		if strings.HasPrefix(name, "rdk/") || strings.HasPrefix(name, schema.FetchedDir+"/") || strings.HasPrefix(name, "api/") || name == "go.mod" {
			definitions[name] = text
		} else {
			modules[name] = text
		}
	}
	writeFiles(t, p.work, definitions)
	store, err := repofs.New(p.work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply.Run(store, "test"); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, p.work, modules)
	// The scripts run these. There is no state in S3, and none can be asked for.
	writeFiles(t, p.bin, map[string]string{
		"aws": "#!/bin/sh\necho '{}'\n",
		"terraform": `#!/usr/bin/env bash
args=()
for a in "$@"; do case $a in -backend-config=* | -reconfigure) ;; *) args+=("$a") ;; esac; done
exec '` + tf + `' "${args[@]}"
`})
	for _, name := range []string{"aws", "terraform"} {
		if err := os.Chmod(filepath.Join(p.bin, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	p.keepState(t)
	return p
}

// keepState puts the state outside of rdk's directory, which each rdk apply replaces.
func (p deployedProject) keepState(t *testing.T) {
	t.Helper()
	writeFiles(t, filepath.Join(p.work, apply.ManagedDir, "terraform"), map[string]string{
		"backend_override.tf.json": fmt.Sprintf(`{"terraform":{"backend":{"local":{"workspace_dir":%q}}}}`, filepath.Join(p.temp, "state"))})
}

// change writes definitions, or removes those with no text, and runs rdk apply again.
func (p deployedProject) change(t *testing.T, files map[string]string) {
	t.Helper()
	for name, text := range files {
		if text != "" {
			writeFiles(t, p.work, map[string]string{name: text})
		} else if err := os.Remove(filepath.Join(p.work, name)); err != nil {
			t.Fatal(err)
		}
	}
	store, err := repofs.New(p.work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply.Run(store, "test"); err != nil {
		t.Fatal(err)
	}
	p.keepState(t)
}

// run runs one of the pipeline's scripts, as a job does, and returns all that the job's log has.
func (p deployedProject) run(t *testing.T, script string) (string, error) {
	t.Helper()
	cmd := exec.Command("bash", filepath.Join(p.work, apply.ManagedDir, "pipeline", script), "dev")
	cmd.Dir = p.work
	cmd.Env = append(terraformCommand(p.tf, p.work).Env, "PATH="+p.bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"AWS_ENDPOINT_URL="+p.api, "AWS_ACCESS_KEY_ID=none", "AWS_SECRET_ACCESS_KEY=none", "RUNNER_TEMP="+p.temp,
		"GITHUB_REPOSITORY="+p.repository, "GITHUB_REPOSITORY_ID=1508062318", "GITHUB_REPOSITORY_OWNER_ID=41766555", "GITHUB_SERVER_URL=https://github.com", "TF_CLI_ARGS_init=-plugin-dir="+providerMirror(t, p.tf))
	return terraformOutput(cmd)
}

// again runs terraform as the script has done before, without what the script does around it.
func (p deployedProject) again(t *testing.T, command string, more ...string) (string, error) {
	t.Helper()
	cmd := terraformCommand(p.tf, filepath.Join(p.work, apply.ManagedDir, "terraform"), append([]string{command, "-input=false", "-no-color",
		"-var-file=environments/dev.tfvars.json", "-var-file=" + filepath.Join(p.temp, "rdk-deployment-dev.tfvars.json")}, more...)...)
	cmd.Env = append(cmd.Env, "AWS_ENDPOINT_URL="+p.api, "AWS_ACCESS_KEY_ID=none", "AWS_SECRET_ACCESS_KEY=none")
	return terraformOutput(cmd)
}

// One project publishes an address and another reads it, with the pipeline's own scripts. What
// is not published is a warning in the job's log that has the exact name, and an empty text. What is no
// address stops the deployment.
func TestAddressesFromOneProjectToAnother(t *testing.T) {
	// The scripts keep to the generated lock file, which has the provider of Terraform's registry
	// and not of OpenTofu's.
	tf, err := exec.LookPath("terraform")
	if err != nil {
		if os.Getenv("RDK_REQUIRE_TOOLS") != "" {
			t.Fatal("terraform is not installed")
		}
		t.Skip("terraform is not installed; CI installs it")
	}
	t.Parallel()
	fake := &fakeParameters{parameters: map[string]jsonMap{}}
	pools := newFakePools()
	server := fake.serve(pools)
	defer server.Close()
	// Terraform prints a long message on several lines.
	oneLine := func(out string) string { return strings.Join(strings.Fields(strings.ReplaceAll(out, "│", " ")), " ") }

	reader := newDeployedProject(t, tf, server.URL, "demo", map[string]string{
		"rdk/mail.yaml": "kind: external-addresses\nname: mail\ndescription: Emails\nproject: mail-core\naddresses:\n  raw-email: [url, arn]\n  login: [issuer]\n  people: [web-client-id]\n",
		"rdk/page.yaml": "kind: terraform\nname: page\ndescription: Shows what it got\noutputs:\n  got: { description: What it got }\nconnections:\n  mail: [{}]\n",
		"terraform/page/outputs.tf": `output "got" {
  value       = "url=${var.mail.raw_email_url} arn=${var.mail.raw_email_arn} issuer=${var.mail.login_issuer} client=${var.mail.people_web_client_id}"
  description = "What it got"
}`})
	const at = "/published/dev/mail-core/"
	const url, arn, issuer, clientID = at + "raw-email/url", at + "raw-email/arn", at + "login/issuer", at + "people/web-client-id"
	const about = "The project mail-core does not publish these here yet:"
	deploys := func(step, script, got string, missing ...string) {
		t.Helper()
		out, err := "", error(nil)
		if script == "" {
			out, err = reader.again(t, "apply", "-auto-approve")
		} else {
			out, err = reader.run(t, script)
		}
		if err != nil {
			t.Fatalf("%s: %v\n%s", step, err, out)
		}
		text := oneLine(out)
		if strings.Contains(text, about) != (len(missing) > 0) {
			t.Errorf("%s: a warning is there, or not, and %d are missing:\n%s", step, len(missing), out)
		}
		if len(missing) > 0 && !strings.Contains(text, about+" "+strings.Join(missing, " ")+" They are empty until it does") {
			t.Errorf("%s: the warning does not name %v:\n%s", step, missing, out)
		}
		if got != "" && !strings.Contains(out, `page_got = "`+got+`"`) {
			t.Errorf("%s: want %s:\n%s", step, got, out)
		}
	}
	deploys("nothing there, plan", "plan.sh", "", issuer, clientID, arn, url)
	deploys("nothing there, apply", "apply.sh", "url= arn= issuer= client=", issuer, clientID, arn, url)

	module := func(endpoint string) string {
		return "output \"endpoint_url\" {\n  value = " + endpoint + "\n}\noutput \"function_arn\" {\n  value = \"arn:aws:lambda:ap-southeast-2:123456789012:function:x\"\n}\n"
	}
	core := newDeployedProject(t, tf, server.URL, "mail-core", map[string]string{
		"rdk/raw-email.yaml":    "kind: terraform\nname: raw-email\ndescription: One email\noutputs:\n  endpoint_url: { description: Where }\n  function_arn: { description: Which }\n",
		"rdk/entry-points.yaml": "kind: published-addresses\nname: entry-points\ndescription: Where\naddresses:\n  raw-email: { target: raw-email, values: { url: endpoint_url, arn: function_arn } }\n  people: { target: people }\n",
		"rdk/people.yaml": "kind: user-pool\nname: people\ndescription: Everyone\nscopes: { api: Read your mail }\nclients:\n  web:\n    description: The app\n" +
			"    return_to: [https://app.example/callback]\n    log_out_to: [https://app.example/]\n    scopes: [api]\n",
		"terraform/raw-email/outputs.tf": module(`""`),
	})
	if out, err := core.run(t, "apply.sh"); err == nil || !strings.Contains(oneLine(out), "The address raw-email/url has to be 1 to 512 characters. The definition entry-points publishes it") {
		t.Errorf("an empty address is published: %v\n%s", err, out)
	}
	writeFiles(t, core.work, map[string]string{"terraform/raw-email/outputs.tf": module(`"https://mail.example/"`)})
	if out, err := core.again(t, "apply", "-auto-approve"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	fake.mu.Lock()
	p := fake.parameters[url]
	if tags, _ := p["Tags"].(jsonMap); p["Type"] != "String" || p["Value"] != "https://mail.example/" || tags["rdk:project"] != "mail-core" || tags["rdk:environment"] != "dev" || len(fake.parameters) != 5 {
		t.Errorf("published %+v", fake.parameters)
	}
	// What rdk's own kinds publish has no values to choose, and comes out of the module's outputs.
	id := slices.Collect(maps.Keys(pools.clients))
	if len(id) != 1 {
		t.Fatalf("the clients are %v", id)
	}
	for name, want := range map[string]string{"issuer": "https://issuer-cognito-idp.ap-southeast-2.amazonaws.com/ap-southeast-2_pool1",
		"login-url": "https://mail-core-dev-people.auth.ap-southeast-2.amazoncognito.com", "web-client-id": id[0]} {
		if got := fake.parameters[at+"people/"+name]; got["Value"] != want {
			t.Errorf("people/%s is %+v, want %s", name, got, want)
		}
	}
	fake.mu.Unlock()
	client := " client=" + id[0]

	const got = "url=https://mail.example/ arn=arn:aws:lambda:ap-southeast-2:123456789012:function:x"
	deploys("one address there", "", got+" issuer="+client, issuer)
	fake.set(issuer, "String", "https://login.example") // as a repository without rdk would
	fake.set("/published/dev/mail-core/other/secret", "SecureString", "x")
	deploys("all there", "", got+" issuer=https://login.example"+client)

	for step, c := range map[string]struct{ kind, value, says string }{
		"encrypted": {"SecureString", "AQICAHh", "These of the project mail-core are not: " + issuer + " (SecureString)"},
		"a list":    {"StringList", "a,b", issuer + " (StringList)"},
		"too long":  {"String", strings.Repeat("x", 513), "These of the project mail-core have more: " + issuer + " (513)"},
	} {
		fake.set(issuer, c.kind, c.value)
		if out, err := reader.again(t, "plan"); err == nil || !strings.Contains(oneLine(out), c.says) || strings.Contains(out, c.value) && step != "a list" {
			t.Errorf("%s: %v, want %q, and not the value:\n%s", step, err, c.says, out)
		}
	}
	fake.set(issuer, "String", strings.Repeat("x", 512))
	fake.remove(url)
	deploys("one gone, and one as long as can be", "", "url= arn=arn:aws:lambda:ap-southeast-2:123456789012:function:x issuer="+strings.Repeat("x", 512)+client, url)

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if _, other := pools.seen(); len(other) > 0 {
		t.Errorf("the pools' fake was asked for %v", other)
	}
	if len(fake.other) > 0 {
		t.Errorf("the provider asked for %v, which the deploy roles may lack too", fake.other)
	}
	for _, r := range fake.reads {
		if !strings.Contains(r, `"Path":"/published/dev/mail-core"`) || !strings.Contains(r, `"Recursive":true`) || !strings.Contains(r, `"WithDecryption":false`) {
			t.Errorf("the lookup is %s", r)
		}
	}
}

// What a published-addresses is called is nobody's business but the project's (DD-43). So an address
// moves to another file, or its file gets another name, and nothing changes in AWS. SSM has one
// parameter of a name, so a delete and a create of it would fail or lose it.
func TestAnAddressMovesToAnotherDefinition(t *testing.T) {
	tf, err := exec.LookPath("terraform")
	if err != nil {
		if os.Getenv("RDK_REQUIRE_TOOLS") != "" {
			t.Fatal("terraform is not installed")
		}
		t.Skip("terraform is not installed; CI installs it")
	}
	t.Parallel()
	fake := &fakeParameters{parameters: map[string]jsonMap{}}
	server := fake.serve(newFakePools())
	defer server.Close()
	publishes := func(name string, addresses ...string) string {
		text := "kind: published-addresses\nname: " + name + "\ndescription: Where\naddresses:\n"
		for _, a := range addresses {
			text += "  " + a + ": { target: mail, values: { url: " + a + " } }\n"
		}
		return text
	}
	const url = "https://mail.example/"
	p := newDeployedProject(t, tf, server.URL, "mail-core", map[string]string{
		"rdk/mail.yaml":             "kind: terraform\nname: mail\ndescription: Emails\noutputs:\n  one: { description: d }\n  two: { description: d }\n  three: { description: d }\n",
		"rdk/first.yaml":            publishes("first", "one", "two"),
		"terraform/mail/outputs.tf": "output \"one\" { value = \"" + url + "1\" }\noutput \"two\" { value = \"" + url + "2\" }\noutput \"three\" { value = \"" + url + "3\" }\n",
	})
	const at = "/published/dev/mail-core/"
	for _, s := range []struct {
		name  string
		files map[string]string
		want  []string // the changes in Parameter Store
		has   []string
	}{
		{"new", nil, []string{"PutParameter " + at + "one/url", "PutParameter " + at + "two/url"}, []string{at + "one/url", at + "two/url"}},
		{"one moves to another file", map[string]string{"rdk/first.yaml": publishes("first", "one"), "rdk/second.yaml": publishes("second", "two")}, nil, []string{at + "one/url", at + "two/url"}},
		{"a file gets another name", map[string]string{"rdk/second.yaml": "", "rdk/third.yaml": publishes("third", "two")}, nil, []string{at + "one/url", at + "two/url"}},
		{"all in one, and one more", map[string]string{"rdk/first.yaml": "", "rdk/third.yaml": publishes("third", "one", "two", "three")}, []string{"PutParameter " + at + "three/url"}, []string{at + "one/url", at + "three/url", at + "two/url"}},
		{"the last one goes", map[string]string{"rdk/third.yaml": ""}, []string{"DeleteParameter " + at + "one/url", "DeleteParameter " + at + "three/url", "DeleteParameter " + at + "two/url"}, nil},
	} {
		if s.files != nil {
			p.change(t, s.files)
		}
		out, err := p.run(t, "apply.sh")
		if err != nil {
			t.Errorf("%s: %v\n%s", s.name, err, out)
		}
		fake.mu.Lock()
		slices.Sort(fake.changes)
		if has := slices.Sorted(maps.Keys(fake.parameters)); !slices.Equal(fake.changes, s.want) || !slices.Equal(has, s.has) {
			t.Errorf("%s: the changes are %q, want %q; there is %q, want %q", s.name, fake.changes, s.want, has, s.has)
		}
		fake.changes = nil
		fake.mu.Unlock()
		if out, err := p.again(t, "plan", "-detailed-exitcode"); err != nil {
			t.Errorf("%s: there is still something to change: %v\n%s", s.name, err, out)
		}
	}
}
