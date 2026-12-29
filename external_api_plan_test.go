package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/schema"
)

const (
	goodURL = "https://abc123.execute-api.ap-southeast-2.amazonaws.com"
	goodARN = "arn:aws:execute-api:ap-southeast-2:123456789012:abc123"
)

// Another project's API is only used where that project publishes it, and only if what it
// publishes is one API here. Otherwise the plan stops, with nothing changed. A project that
// wants no more of it can always say so, or be destroyed.
func TestAnAPIOfAnotherProject(t *testing.T) {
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
	oneLine := func(out string) string { return strings.Join(strings.Fields(strings.ReplaceAll(out, "│", " ")), " ") }

	const (
		page      = "kind: terraform\nname: page\ndescription: Shows what it got\noutputs:\n  got: { description: What it got }\n"
		connected = page + "connections:\n  core: [{ calls: [listThreads] }]\n"
		module    = "resource \"terraform_data\" \"made\" {\n  input = VALUE\n}\noutput \"got\" {\n  value       = terraform_data.made.output\n  description = \"What it got\"\n}\n"
	)
	uses := strings.Replace(module, "VALUE", `"${var.core.url} ${jsonencode(var.core.policy_statements)}"`, 1)
	document := string(mustRead(t, filepath.Join("testdata", "golden", "external-api", schema.FetchedDir, "core", "openapi.prod.json")))
	files := map[string]string{
		"rdk/core.yaml":                 "kind: external-api\nname: core\ndescription: Threads\nproject: acme-core\naddress: api\nopenapi: https://example.com/openapi.json\n",
		"rdk-fetched/core/openapi.json": document,
		"rdk/page.yaml":                 connected,
		"terraform/page/main.tf":        uses,
		"terraform/page/outputs.tf":     "",
		"terraform/page/variables.tf":   "variable \"rdk\" {\n  type = any\n}\nvariable \"core\" {\n  type    = any\n  default = null\n}\n",
	}
	p := newDeployedProject(t, tf, server.URL, "demo", files)
	const url, arn = "/published/dev/acme-core/api/url", "/published/dev/acme-core/api/arn"
	refused := func(step, says string, run func() (string, error)) {
		t.Helper()
		out, err := run()
		if err == nil || !strings.Contains(oneLine(out), says) || strings.Contains(out, "Apply complete") || strings.Contains(out, "Creating...") {
			t.Errorf("%s: %v, want %q:\n%s", step, err, says, out)
		}
	}
	script := func(name string) func() (string, error) {
		return func() (string, error) { return p.run(t, name) }
	}
	terraform := func(command string, more ...string) func() (string, error) {
		return func() (string, error) { return p.again(t, command, more...) }
	}
	works := func(step, has string, run func() (string, error)) {
		t.Helper()
		if out, err := run(); err != nil || !strings.Contains(out, has) {
			t.Fatalf("%s: %v, want %q\n%s", step, err, has, out)
		}
	}

	missing := "The project acme-core does not publish its API here. These parameters are not there: " + arn + " " + url
	first := newDeployedProject(t, tf, server.URL, "demo", files) // of its own, as a first plan has its state elsewhere
	refused("nothing there, plan", missing, func() (string, error) { return first.run(t, "plan.sh") })
	refused("nothing there, apply", missing, script("apply.sh"))
	fake.set(url, "String", goodURL)
	refused("no arn", "These parameters are not there: "+arn+" Deploy", script("apply.sh"))
	fake.set(arn, "String", goodARN)
	works("both there", goodURL+` [{\"actions\":[\"execute-api:Invoke\"],\"effect\":\"Allow\",\"resources\":[\"`+goodARN+`/$default/GET/threads\"]}]`, script("apply.sh"))

	fake.set(arn, "String", goodARN)
	fake.set(url, "SecureString", "AQICAHh")
	refused("encrypted", "These of the project acme-core are not: "+url+" (SecureString)", terraform("plan"))
	fake.set(url, "String", "https://api.core.example")
	works("a name of its own", "https://api.core.example [{", script("apply.sh"))

	// The other project has gone, with its API.
	fake.remove(url)
	fake.remove(arn)
	refused("gone", missing, terraform("plan"))
	writeFiles(t, p.work, map[string]string{"terraform/page/main.tf": strings.Replace(module, "VALUE", `"nothing"`, 1)})
	p.change(t, map[string]string{"rdk/page.yaml": page})
	refused("nothing connects to it, and it is still wanted", missing, script("apply.sh"))
	p.change(t, map[string]string{"rdk/core.yaml": "", "rdk-fetched/core/openapi.json": ""})
	works("the definition has gone", `page_got = "nothing"`, script("apply.sh"))

	fake.set(url, "String", goodURL)
	fake.set(arn, "String", goodARN)
	writeFiles(t, p.work, map[string]string{"terraform/page/main.tf": uses})
	p.change(t, map[string]string{"rdk/core.yaml": files["rdk/core.yaml"], "rdk-fetched/core/openapi.json": document, "rdk/page.yaml": connected})
	works("it is back", goodURL, script("apply.sh"))
	fake.remove(url)
	fake.remove(arn)
	works("destroy", "Destroy complete! Resources: 2 destroyed", terraform("destroy", "-auto-approve"))

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.other) > 0 || len(fake.changes) > 0 {
		t.Errorf("the provider asked for %v, and changed %v", fake.other, fake.changes)
	}
}

// What another project publishes is one API of this account and Region, and its address, or the plan
// says what is wrong with it. One plan has every case, each as a module of its own.
func TestWhatAnotherProjectPublishesIsOneAPI(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	fake := &fakeParameters{parameters: map[string]jsonMap{}}
	server := fake.serve(newFakePools())
	defer server.Close()
	const (
		badARN  = "This has to be the ARN of one HTTP API in this account and Region, which starts with arn:aws:execute-api:ap-southeast-2:123456789012: and ends with the API's id:"
		badURL  = "This has to be a plain https address, in small letters, with nothing after the name, not even a slash:"
		another = "This address is of another API than the ARN:"
	)
	replaced := func(s, old, now string) string { return strings.Replace(s, old, now, 1) }
	cases := map[string]struct{ url, arn, says string }{
		"any-api":           {goodURL, replaced(goodARN, "abc123", "*"), badARN},
		"a-part-is-any":     {goodURL, replaced(goodARN, "abc123", "abc12?"), badARN},
		"one-stage":         {goodURL, goodARN + "/$default", badARN},
		"another-account":   {goodURL, replaced(goodARN, "123456789012", "210987654321"), badARN},
		"any-account":       {goodURL, replaced(goodARN, "123456789012", "*"), badARN},
		"another-region":    {goodURL, replaced(goodARN, "ap-southeast-2", "us-east-1"), badARN},
		"another-partition": {goodURL, replaced(goodARN, "arn:aws:", "arn:aws-cn:"), badARN},
		"another-service":   {goodURL, replaced(goodARN, "execute-api", "lambda"), badARN},
		"no-https":          {"http://core.example", goodARN, badURL},
		"a-path":            {goodURL + "/v1", goodARN, badURL},
		"a-slash":           {goodURL + "/", goodARN, badURL},
		"a-query":           {goodURL + "?a=b", goodARN, badURL},
		"a-login":           {"https://me:secret@core.example", goodARN, badURL},
		"a-port":            {"https://core.example:8443", goodARN, badURL},
		"two-lines":         {goodURL + "\nx", goodARN, badURL},
		"another-api":       {replaced(goodURL, "abc123", "def456"), goodARN, another},
		"a-longer-id":       {replaced(goodURL, "abc123", "abc1234"), goodARN, another},
		"url-elsewhere":     {replaced(goodURL, "ap-southeast-2", "us-east-1"), goodARN, another},
		"right":             {goodURL, goodARN, ""},
		"a-name-of-its-own": {"https://api.core.example", goodARN, ""},
	}
	source, err := filepath.Abs(filepath.Join("testdata", "golden", "external-api", "want", "terraform", "modules", "external-api"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "api"), os.DirFS(source)); err != nil {
		t.Fatal(err)
	}
	modules, outputs := jsonMap{}, jsonMap{}
	for name, c := range cases {
		at := "/published/dev/" + name + "/"
		fake.set(at+"api/url", "String", c.url)
		fake.set(at+"api/arn", "String", c.arn)
		modules[name] = jsonMap{"source": "./api", "project": name, "address": "api", "path": at, "names": jsonMap{"api/url": at + "api/url", "api/arn": at + "api/arn"}}
		outputs[name] = jsonMap{"value": "${module." + name + ".url} ${module." + name + ".execution_arn}"}
	}
	root, err := json.Marshal(jsonMap{"module": modules, "output": outputs, "provider": jsonMap{"aws": jsonMap{"region": "ap-southeast-2"}},
		"terraform": jsonMap{"required_providers": jsonMap{"aws": jsonMap{"source": "hashicorp/aws"}}}})
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, map[string]string{"main.tf.json": string(root)})
	initTerraform(t, tf, dir)
	cmd := terraformCommand(tf, dir, "plan", "-input=false", "-no-color")
	cmd.Env = append(cmd.Env, "AWS_ENDPOINT_URL="+server.URL, "AWS_ACCESS_KEY_ID=none", "AWS_SECRET_ACCESS_KEY=none")
	out, err := terraformOutput(cmd)
	if err == nil {
		t.Error("the plan passed")
	}
	text := strings.Join(strings.Fields(strings.NewReplacer("│", " ", "╷", " ", "╵", " ").Replace(out)), " ")
	for name, c := range cases {
		of := "/published/dev/" + name + "/api/"
		if c.says == "" {
			if strings.Contains(text, of) {
				t.Errorf("%s: it is refused:\n%s", name, out)
			}
			continue
		}
		value := "arn"
		if c.says != badARN {
			value = "url"
		}
		if want := c.says + " " + of + value + " has "; strings.Count(text, of+value+" has ") != 1 || !strings.Contains(text, want) {
			t.Errorf("%s: want %q, once:\n%s", name, want, out)
		}
	}
}
