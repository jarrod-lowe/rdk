package main

import (
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const poolsHere = "arn:aws:cognito-idp:ap-southeast-2:123456789012:userpool/"

// externalPoolProject is a Terraform project with rdk's module for a user pool of another project, once
// for each of these projects, all with the address login and the test login web. It returns how to run
// Terraform in it. Its log comes on one line, as Terraform breaks a long message.
func externalPoolProject(t *testing.T, tf, api string, root jsonMap, projects ...string) func(args ...string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	for _, module := range []string{"external-user-pool", "browser-tests"} {
		if err := os.CopyFS(filepath.Join(dir, module), os.DirFS(filepath.Join("testdata", "golden", "external-user-pool", "want", "terraform", "modules", module))); err != nil {
			t.Fatal(err)
		}
	}
	modules, outputs := jsonMap{}, jsonMap{}
	for _, name := range projects {
		at := "/published/dev/" + name + "/"
		modules[name] = jsonMap{"source": "./external-user-pool", "project": name, "address": "login", "test_logins": []string{"web"},
			"path": at, "names": jsonMap{"login/web-test-login": at + "login/web-test-login"}}
		outputs[name] = jsonMap{"value": "${module." + name + ".test_logins_arn[\"web\"]} ${module." + name + ".test_logins[\"web\"]}"}
	}
	if more, ok := root["module"].(jsonMap); ok {
		maps.Copy(modules, more)
	}
	text, err := json.Marshal(jsonMap{"module": modules, "output": outputs, "provider": jsonMap{"aws": jsonMap{"region": "ap-southeast-2"}},
		"terraform": jsonMap{"required_providers": jsonMap{"aws": jsonMap{"source": "hashicorp/aws"}}}})
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, map[string]string{"main.tf.json": string(text)})
	initTerraform(t, tf, dir)
	return func(args ...string) (string, error) {
		cmd := terraformCommand(tf, dir, append(args, "-input=false", "-no-color")...)
		cmd.Env = append(cmd.Env, "AWS_ENDPOINT_URL="+api, "AWS_ACCESS_KEY_ID=none", "AWS_SECRET_ACCESS_KEY=none")
		out, err := terraformOutput(cmd)
		return strings.Join(strings.Fields(strings.NewReplacer("│", " ", "╷", " ", "╵", " ").Replace(out)), " "), err
	}
}

// One project shares a test login, with the pipeline's own scripts, and what it publishes is what the
// tests of the other get. Until it does, the other's plan stops, and says what it looked for.
func TestATestLoginOfAnotherProject(t *testing.T) {
	tf, err := exec.LookPath("terraform")
	if err != nil {
		if os.Getenv("RDK_REQUIRE_TOOLS") != "" {
			t.Fatal("terraform is not installed")
		}
		t.Skip("terraform is not installed; CI installs it")
	}
	t.Parallel()
	fake, pools := &fakeParameters{parameters: map[string]jsonMap{}}, newFakePools()
	server := fake.serve(pools)
	defer server.Close()
	const name = "/published/dev/mail-core/login/web-test-login"

	// The role of the tests gets its leave from what the module found, as in a project of rdk's.
	run := externalPoolProject(t, tf, server.URL, jsonMap{"module": jsonMap{"pages": jsonMap{
		"source": "./browser-tests", "role_name": "demo-dev-pages", "role_path": "/rdk/demo/dev/", "role_boundary_name": "demo-dev-rdk-boundary", "environment": "dev",
		"repository": jsonMap{"owner": "acme", "name": "demo", "id": "1", "owner_id": "2"},
		"policy_statements": []jsonMap{{"effect": "Allow", "actions": []string{"cognito-idp:AddUserPoolClientSecret"},
			"resources": []string{"${module.mail-core.test_logins_arn[\"web\"]}"}}},
		"values": jsonMap{"RDK_LOGIN": "${module.mail-core.test_logins[\"web\"]}"},
	}}}, "mail-core")
	out, err := run("plan")
	if want := "The project mail-core does not publish a test login here that the tests of this project use. These parameters are not there: " + name + " That project has to name this one in used_by_projects"; err == nil || !strings.Contains(out, want) {
		t.Errorf("nothing there: %v, want %q:\n%s", err, want, out)
	}

	pool := func(login string) string {
		return "kind: user-pool\nname: people\ndescription: Everyone\nscopes: { api: Read your mail }\nclients:\n  web:\n    description: The app\n" +
			"    return_to: [https://app.example/callback]\n    log_out_to: [https://app.example/]\n    scopes: [api]\ntest_logins:\n  web: { description: The app's tests, scopes: [api]" + login + " }\n"
	}
	core := newDeployedProject(t, tf, server.URL, "mail-core", map[string]string{
		"rdk/people.yaml":       pool(", used_by_projects: [demo]"),
		"rdk/entry-points.yaml": "kind: published-addresses\nname: entry-points\ndescription: Where\naddresses:\n  login: { target: people }\n",
	})
	// After this the job replaces the login's secret, which takes AWS, so it does not end well here.
	if out, err := core.run(t, "apply.sh"); !strings.Contains(out, "Apply complete!") {
		t.Fatalf("%v\n%s", err, out)
	}
	fake.mu.Lock()
	published, _ := fake.parameters[name]["Value"].(string)
	fake.mu.Unlock()
	var how map[string]string
	if err := json.Unmarshal([]byte(published), &how); err != nil || !slices.Equal(slices.Sorted(maps.Keys(how)), []string{"client_id", "login_url", "pool_id"}) {
		t.Fatalf("it publishes %q", published)
	}
	pools.mu.Lock()
	tags, _ := json.Marshal(pools.pools[how["pool_id"]]["UserPoolTags"])
	login := pools.clients[how["client_id"]]["ClientName"]
	pools.mu.Unlock()
	if !strings.Contains(string(tags), `"rdk:test-logins-for":"/demo/"`) || login == nil || login == "web" {
		t.Errorf("the pool has the tags %s, and the client is of %v", tags, login)
	}

	out, err = run("plan")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{poolsHere + how["pool_id"], how["client_id"], how["login_url"]} {
		if !strings.Contains(out, want) {
			t.Errorf("the plan has no %s:\n%s", want, out)
		}
	}
	// The policy of the role, and the output.
	if n := strings.Count(out, poolsHere+how["pool_id"]); n != 2 {
		t.Errorf("the pool's ARN is there %d times:\n%s", n, out)
	}

	// Without other projects the parameter and the tag go, and the pool stays.
	core.change(t, map[string]string{"rdk/people.yaml": pool("")})
	if out, err := core.run(t, "apply.sh"); !strings.Contains(out, "0 added, 1 changed, 1 destroyed") {
		t.Fatalf("%v\n%s", err, out)
	}
	pools.mu.Lock()
	tags, _ = json.Marshal(pools.pools[how["pool_id"]]["UserPoolTags"])
	pools.mu.Unlock()
	if strings.Contains(string(tags), "test-logins-for") {
		t.Errorf("the pool has the tags %s", tags)
	}
	if out, err := run("plan"); err == nil || !strings.Contains(out, name) {
		t.Errorf("it is not shared any more: %v\n%s", err, out)
	}
	if _, other := pools.seen(); len(other) > 0 || len(fake.other) > 0 {
		t.Errorf("the fakes were asked for %v and %v", other, fake.other)
	}
}

// What another project publishes goes into a policy, and to a program that sends a secret to the address
// in it. So it is a test login of a pool in this account and Region, or off, or the plan stops. The log
// says which parameter is wrong and not what is in it, as that may be anything.
func TestWhatAnotherProjectPublishesIsATestLogin(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	fake := &fakeParameters{parameters: map[string]jsonMap{}}
	server := fake.serve(newFakePools())
	defer server.Close()
	const (
		good  = `{"client_id":"abc123","login_url":"https://acme-dev-people.auth.ap-southeast-2.amazoncognito.com","pool_id":"ap-southeast-2_Abc123"}`
		wrong = "This has to be a test login of a user pool in the Region ap-southeast-2, as rdk publishes it"
	)
	with := func(old, now string) string {
		if !strings.Contains(good, old) {
			t.Fatalf("no %s", old)
		}
		return strings.Replace(good, old, now, 1)
	}
	bad := map[string]string{
		"no-json":              "marker",
		"a-text":               `"marker"`,
		"a-list":               `["marker"]`,
		"null":                 "null",
		"off-in-capitals":      "OFF",
		"one-is-missing":       `{"client_id":"abc123","pool_id":"ap-southeast-2_Abc123"}`,
		"one-is-null":          with(`"abc123"`, "null"),
		"one-more":             with(`{`, `{"marker":"x",`),
		"any-pool":             with("_Abc123", "_*"),
		"a-part-is-any":        with("_Abc123", "_Abc12?"),
		"a-variable":           with("_Abc123", "_${aws:x}"),
		"another-region":       with("ap-southeast-2_Abc123", "us-east-1_Abc123"),
		"a-whole-arn":          with("ap-southeast-2_Abc123", poolsHere+"ap-southeast-2_Abc123"),
		"a-client-like-a-flag": with(`"abc123"`, `"--x"`),
		"two-lines":            with(`"abc123"`, `"abc123\nx"`),
		"no-https":             with("https:", "http:"),
		"a-port":               with("amazoncognito.com", "amazoncognito.com:8443"),
		"no-host":              with("acme-dev-people.auth.ap-southeast-2.amazoncognito.com", "marker"),
		"a-host-before":        with("https://", "https://marker.example/"),
		"a-login-in-it":        with("https://", "https://x@"),
		"a-path":               with("amazoncognito.com", "amazoncognito.com/marker"),
		"url-elsewhere":        with("auth.ap-southeast-2", "auth.us-east-1"),
	}
	run := externalPoolProject(t, tf, server.URL, nil, append(slices.Sorted(maps.Keys(bad)), "encrypted", "right", "own-name", "none")...)
	at := func(project string) string { return "/published/dev/" + project + "/login/web-test-login" }
	for project, value := range bad {
		fake.set(at(project), "String", value)
	}
	fake.set(at("encrypted"), "SecureString", good)
	fake.set(at("right"), "String", good)
	fake.set(at("own-name"), "String", with("acme-dev-people.auth.ap-southeast-2.amazoncognito.com", "login.example.com"))
	fake.set(at("none"), "String", "off")

	out, err := run("plan")
	if err == nil {
		t.Error("the plan passed")
	}
	for project := range bad {
		// Every message is of one project, and ends with its parameter.
		if strings.Count(out+" ", "or the word off: "+at(project)+" ") != 1 {
			t.Errorf("%s is not refused, once:\n%s", project, out)
		}
	}
	if !strings.Contains(out, wrong) || !strings.Contains(out, "These of the project encrypted are not: "+at("encrypted")+" (SecureString)") {
		t.Errorf("no message, or the encrypted one passed:\n%s", out)
	}
	if strings.Contains(out, "marker") || strings.Contains(out, at("right")) || strings.Contains(out, at("own-name")) || strings.Contains(out, at("none")) {
		t.Errorf("it shows a value, or refuses a good one:\n%s", out)
	}

	run = externalPoolProject(t, tf, server.URL, nil, "right", "none")
	out, err = run("apply", "-auto-approve")
	if err != nil || !strings.Contains(out, `right = "`+poolsHere+`ap-southeast-2_Abc123 {\"client_id\":\"abc123\"`) || !strings.Contains(out, `none = "`+poolsHere+`test-logins-are-off off"`) {
		t.Errorf("%v\n%s", err, out)
	}
}
