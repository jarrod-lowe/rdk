package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/schema"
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
	}
	p := newDeployedProject(t, tf, server.URL, "demo", files)
	const (
		url, arn = "/published/dev/acme-core/api/url", "/published/dev/acme-core/api/arn"
		goodURL  = "https://abc123.execute-api.ap-southeast-2.amazonaws.com"
		goodARN  = "arn:aws:execute-api:ap-southeast-2:123456789012:abc123"
	)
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

	for step, c := range map[string]struct{ url, arn, says string }{
		"any API":               {goodURL, "arn:aws:execute-api:ap-southeast-2:123456789012:*", "This has to be the ARN of one HTTP API"},
		"one stage":             {goodURL, goodARN + "/$default", "This has to be the ARN of one HTTP API"},
		"another account":       {goodURL, strings.Replace(goodARN, "123456789012", "210987654321", 1), "This has to be the ARN of one HTTP API"},
		"another Region":        {goodURL, strings.Replace(goodARN, "ap-southeast-2", "us-east-1", 1), "This has to be the ARN of one HTTP API"},
		"another partition":     {goodURL, strings.Replace(goodARN, "arn:aws:", "arn:aws-cn:", 1), "This has to be the ARN of one HTTP API"},
		"another service":       {goodURL, strings.Replace(goodARN, "execute-api", "lambda", 1), "This has to be the ARN of one HTTP API"},
		"no https":              {"http://core.example", goodARN, "This has to be a plain https address"},
		"a path":                {goodURL + "/v1", goodARN, "This has to be a plain https address"},
		"a query":               {goodURL + "?a=b", goodARN, "This has to be a plain https address"},
		"a login":               {"https://me:secret@core.example", goodARN, "This has to be a plain https address"},
		"another API":           {strings.Replace(goodURL, "abc123", "def456", 1), goodARN, "This address is of another API than the ARN"},
		"the id is only a part": {strings.Replace(goodURL, "abc123", "abc1234", 1), goodARN, "This address is of another API than the ARN"},
	} {
		fake.set(url, "String", c.url)
		fake.set(arn, "String", c.arn)
		refused(step, c.says, terraform("plan"))
	}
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
