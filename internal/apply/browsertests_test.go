package apply

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

const pagesYAML = "kind: browser-tests\nname: pages\ndescription: d\nconnections: { site: [{}] }\n"

// loginYAML is the tests with a login of the pool peopleYAML.
const loginYAML = "kind: browser-tests\nname: pages\ndescription: d\nconnections: { site: [{}], people: [{ test_login: tester }] }\n"

// theirPoolYAML is a pool of another project, for the tests of loginYAML.
const theirPoolYAML = "kind: external-user-pool\nname: people\ndescription: d\nproject: core\naddress: login\n"

const peopleYAML = "kind: user-pool\nname: people\ndescription: d\nscopes: { api: Use it, admin: Change it }\nclients: { web: { description: d, return_to: [\"https://a.example.com/\"], log_out_to: [\"https://a.example.com/\"] } }\n" +
	"test_logins: { tester: { description: d, scopes: [api] }, other: { description: d } }\n"

// siteFiles is a repository with a site, tests that open it, and these files. "" leaves one out.
func siteFiles(more map[string]string) map[string]string {
	files := map[string]string{
		"rdk/config.yaml": "kind: config\nname: acme\n",
		"rdk/dev.yaml":    "kind: environment\nname: dev\ndescription: d\ntype: dev\naccount: workloads\n",
		"rdk/deployments/github.com/acme/web.yaml": "github: { repository_id: \"1\", owner_id: \"2\" }\naws: { accounts: { workloads: \"111111111111\" } }\n" +
			"environments: { dev: { region: ap-southeast-2, alarm_topic: \"arn:aws:sns:ap-southeast-2:111111111111:rdk-alarms\" } }\n",
		"rdk/files.yaml": "kind: s3-bucket\nname: files\ndescription: d\nserved_by: site\n",
		"rdk/site.yaml":  "kind: cdn\nname: site\ndescription: d\nconnections: { files: [{}] }\n",
		"rdk/pages.yaml": pagesYAML,
	}
	for name, text := range more {
		if text == "" {
			delete(files, name)
		} else {
			files[name] = text
		}
	}
	return files
}

// What the pipeline and the project get. None of it is Go, so there is no go.mod.
func TestBrowserTestsOfASite(t *testing.T) {
	const webApp = "kind: typescript\nname: web\ndescription: d\nbucket: files\nsettings_source: https://a.example.com/s.json\nsettings_allowed_addresses: [https://api.example.com]\n"
	for name, tt := range map[string]struct {
		more map[string]string
		want string
	}{
		"a site with an app": {map[string]string{"rdk/web.yaml": webApp}, `[{"name":"pages","app":"web"}]`},
		"files of the user":  {nil, `[{"name":"pages"}]`},
	} {
		m := repoOf(t, siteFiles(tt.more))
		res, err := Run(m, "v")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, w := range res.Warnings {
			t.Errorf("%s: %+v", name, w)
		}
		var environments struct {
			BrowserTests json.RawMessage `json:"browser_tests"`
			DeployTests  json.RawMessage `json:"deploy_tests"`
		}
		if err := json.Unmarshal([]byte(fileText(t, m, "rdk-managed/pipeline/environments.json")), &environments); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(strings.Fields(string(environments.BrowserTests)), ""); got != tt.want || environments.DeployTests != nil {
			t.Errorf("%s: the pipeline has %s, want %s", name, got, tt.want)
		}
		root := fileText(t, m, "rdk-managed/terraform/main.tf.json")
		for _, want := range []string{`"rdk_browser_tests"`, `"${module.pages.tests}"`, `"RDK_SITE_URL": "${module.site.url}"`} {
			if !strings.Contains(root, want) {
				t.Errorf("%s: main.tf.json has no %s:\n%s", name, want, root)
			}
		}
		for _, file := range []string{"browser-tests/pages/opens.spec.ts", "rdk-managed/browser-tests/rdk.ts", "rdk-managed/browser-tests/pnpm-lock.yaml", "rdk-managed/typescript/oxlintrc.json", "rdk-managed/typescript/pnpm-workspace.yaml"} {
			if !has(m, file) {
				t.Errorf("%s: there is no %s", name, file)
			}
		}
		if has(m, "rdk-managed/typescript/package.json") != (tt.more != nil) || has(m, "go.mod") || has(m, "deploy-tests") {
			t.Errorf("%s: it has files of another kind", name)
		}
	}
}

func TestTheFirstBrowserTestComesAndGoes(t *testing.T) {
	const opens = "browser-tests/pages/opens.spec.ts"
	m := repoOf(t, siteFiles(nil))
	apply := func() []diag.Diagnostic {
		t.Helper()
		res, err := Run(m, "v")
		if err != nil {
			t.Fatal(err)
		}
		return res.Warnings
	}
	apply()
	seed := fileText(t, m, opens)
	if !strings.Contains(seed, "the site site,") || strings.Contains(seed, "@SITE@") {
		t.Errorf("it does not name the site:\n%s", seed)
	}
	// The user's change stays, and a deleted file comes back, but not when another has the test.
	m.Files()[opens] = []byte("// mine\n")
	if apply(); fileText(t, m, opens) != "// mine\n" {
		t.Error("it changed the user's file")
	}
	delete(m.Files(), opens)
	if apply(); fileText(t, m, opens) != seed {
		t.Error("the file did not come back")
	}
	delete(m.Files(), opens)
	m.Files()["browser-tests/pages/all.spec.ts"] = []byte(seed)
	if apply(); has(m, opens) {
		t.Error("the test is there twice")
	}
	m.Files()["browser-tests/pages/all.spec.ts"] = []byte("// another test\n")
	if apply(); !has(m, opens) {
		t.Error("another file, without the test, keeps it away")
	}
	if !has(m, opens) || has(m, "browser-tests/pages/logs-in.spec.ts") || has(m, "rdk-managed/browser-login/main.go") {
		t.Error("there is something for a login, and no login")
	}
	delete(m.Files(), "rdk/pages.yaml")
	ds := apply()
	if len(ds) != 1 || ds[0].Code != diag.CodeOrphanedBrowserTest || ds[0].File != "browser-tests/pages/" || !has(m, opens) || has(m, "rdk-managed/browser-tests/rdk.ts") {
		t.Errorf("%+v", ds)
	}
}

func TestWhatBrowserTestsConnectTo(t *testing.T) {
	tests := func(connections string) string {
		return strings.Replace(pagesYAML, "{ site: [{}] }", connections, 1)
	}
	for name, tt := range map[string]struct {
		more       map[string]string
		code, says string
	}{
		"nothing":      {map[string]string{"rdk/pages.yaml": "kind: browser-tests\nname: pages\ndescription: d\n"}, diag.CodeConnectionMissing, "site"},
		"a bucket":     {map[string]string{"rdk/pages.yaml": tests("{ files: [{}] }")}, diag.CodeConnectionTargetRefused, "cdn"},
		"twice":        {map[string]string{"rdk/pages.yaml": tests("{ site: [{}, {}] }")}, diag.CodeConnectionMultiple, "site"},
		"only a login": {map[string]string{"rdk/pages.yaml": tests("{ people: [{ test_login: tester }] }"), "rdk/people.yaml": peopleYAML}, diag.CodeConnectionMissing, "no site"},
		"two logins":   {map[string]string{"rdk/pages.yaml": tests("{ site: [{}], people: [{ test_login: tester }, { test_login: other }] }"), "rdk/people.yaml": peopleYAML}, diag.CodeConnectionMultiple, "more than one login"},
		"two pools": {map[string]string{"rdk/pages.yaml": tests("{ site: [{}], people: [{ test_login: tester }], staff: [{ test_login: tester }] }"), "rdk/people.yaml": peopleYAML,
			"rdk/staff.yaml": strings.Replace(peopleYAML, "name: people", "name: staff", 1)}, diag.CodeConnectionKeyCollision, `"people" and "staff"`},
		"an unknown login":   {map[string]string{"rdk/pages.yaml": tests("{ site: [{}], people: [{ test_login: nobody }] }"), "rdk/people.yaml": peopleYAML}, diag.CodeConnectionTestLoginUnknown, "other, tester"},
		"an app":             {map[string]string{"rdk/pages.yaml": tests("{ site: [{}], people: [{ apps: [web] }] }"), "rdk/people.yaml": peopleYAML}, diag.CodeConnectionAppsRefused, "test_login: other"},
		"no login named":     {map[string]string{"rdk/pages.yaml": tests("{ site: [{}], people: [{}] }"), "rdk/people.yaml": peopleYAML}, diag.CodeMissingField, "test_login"},
		"a setting":          {map[string]string{"rdk/pages.yaml": tests("{ site: [{ path: /x }] }")}, "", "path"},
		"a name too long":    {map[string]string{"rdk/pages.yaml": strings.Replace(pagesYAML, "pages", strings.Repeat("a", 33), 1)}, diag.CodeStringTooLong, "32"},
		"a name with a dash": {map[string]string{"rdk/pages.yaml": strings.Replace(pagesYAML, "name: pages", "name: pages-", 1)}, "", "pages-"},
		"two sites": {map[string]string{"rdk/pages.yaml": tests("{ site: [{}], admin: [{}] }"), "rdk/more.yaml": "kind: s3-bucket\nname: more\ndescription: d\nserved_by: admin\n",
			"rdk/admin.yaml": "kind: cdn\nname: admin\ndescription: d\nconnections: { more: [{}] }\n"}, diag.CodeConnectionKeyCollision, `"admin" and "site"`},
		"a function": {map[string]string{"go.mod": "module example.com/x\n", "rdk/f.yaml": "kind: lambda\nname: f\ndescription: d\nconnections: { site: [{}] }\n"}, diag.CodeConnectionCapabilityMissing, "visits-site"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Run(repoOf(t, siteFiles(tt.more)), "v")
			var e *diag.Error
			if !errors.As(err, &e) || tt.code != "" && e.Code != tt.code || !strings.Contains(err.Error()+e.Hint, tt.says) {
				t.Errorf("%v", err)
			}
		})
	}
}

// Two definitions share what runs them, and each has its own directory.
func TestTwoBrowserTestsOfASite(t *testing.T) {
	m := repoOf(t, siteFiles(map[string]string{"rdk/more.yaml": strings.Replace(pagesYAML, "pages", "more", 1)}))
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	var checks struct {
		Checks       []string
		BrowserTests []string `json:"browser_tests"`
	}
	if err := json.Unmarshal([]byte(fileText(t, m, "rdk-managed/pipeline/checks.json")), &checks); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(checks.BrowserTests, []string{"more", "pages"}) || !slices.Contains(checks.Checks, "ts-lint") || !slices.Contains(checks.Checks, "ts-vuln") || slices.Contains(checks.Checks, "ts-test") {
		t.Errorf("%+v", checks)
	}
	if !has(m, "browser-tests/more/opens.spec.ts") || !has(m, "browser-tests/pages/opens.spec.ts") {
		t.Error("a definition has no test")
	}
}

// With a login there is a role, with the leave to get a token and no more, and what gets one. Without,
// nothing of that is there, not even a name for the role.
func TestBrowserTestsThatLogIn(t *testing.T) {
	read := func(files map[string]string) (*repofs.Mem, map[string]any, string) {
		m := repoOf(t, files)
		if _, err := Run(m, "v"); err != nil {
			t.Fatal(err)
		}
		var main struct{ Module map[string]map[string]any }
		if err := json.Unmarshal([]byte(fileText(t, m, "rdk-managed/terraform/main.tf.json")), &main); err != nil {
			t.Fatal(err)
		}
		return m, main.Module["pages"], fileText(t, m, "rdk-managed/terraform/variables.tf.json")
	}

	m, module, variables := read(siteFiles(map[string]string{"rdk/pages.yaml": loginYAML, "rdk/people.yaml": peopleYAML}))
	raw, _ := json.Marshal(module)
	for _, want := range []string{`"actions":["cognito-idp:AddUserPoolClientSecret","cognito-idp:DeleteUserPoolClientSecret","cognito-idp:ListUserPoolClientSecrets"]`,
		`"resources":["${module.people.test_logins_arn}"]`, `"RDK_LOGIN":"${module.people.test_logins[\"tester\"]}"`, `"RDK_SITE_URL":"${module.site.url}"`,
		`"repository":"${var.deployment.repository}"`, `"environment":"${var.environment.name}"`, `"role_name":`, `"role_path":"${var.roles.path}"`, `"role_boundary_name":"${var.roles.boundary}"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the module does not get %s:\n%s", want, raw)
		}
	}
	if n := strings.Count(string(raw), `"effect"`); n != 1 {
		t.Errorf("the role may do %d things", n)
	}
	if !strings.Contains(variables, "repository=object(") || !strings.Contains(fileText(t, m, "rdk-managed/terraform/environments/dev.tfvars.json"), `"acme-dev-pages"`) {
		t.Error("the role has no repository to trust, or no name")
	}
	if !strings.Contains(fileText(t, m, "rdk-managed/pipeline/environments.json"), `"login": true`) {
		t.Error("the pipeline does not know of the login")
	}
	if !strings.Contains(fileText(t, m, "rdk-managed/terraform/modules/browser-tests/role/main.tf"), "rdk-tests-${var.environment}") {
		t.Error("the role is not made as that of deploy-tests")
	}
	for _, file := range []string{"main.go", "go.mod", "go.sum", "deploytest/login.go", "deploytest/token.go"} {
		if !has(m, "rdk-managed/browser-login/"+file) {
			t.Errorf("there is no %s", file)
		}
	}
	if has(m, "go.mod") || has(m, "rdk-managed/deploytest/token.go") {
		t.Error("the project has Go code of its own for it")
	}

	// The second test comes and goes as the first does.
	const seed, moved = "browser-tests/pages/logs-in.spec.ts", "browser-tests/pages/all.spec.ts"
	text := fileText(t, m, seed)
	if !strings.Contains(text, "the test login tester of people.") || !strings.Contains(text, "the token has these scopes: api.") || strings.Contains(text, "@") {
		t.Errorf("it does not say what it logs in to:\n%s", text)
	}
	m.Files()[moved] = []byte(text)
	delete(m.Files(), seed)
	if _, err := Run(m, "v"); err != nil || has(m, seed) || !has(m, "browser-tests/pages/opens.spec.ts") {
		t.Errorf("%v, or the test is there twice, or the other is gone", err)
	}

	m, module, variables = read(siteFiles(map[string]string{"rdk/people.yaml": peopleYAML}))
	if len(module) != 2 || strings.Contains(variables, "repository") || strings.Contains(fileText(t, m, "rdk-managed/terraform/environments/dev.tfvars.json"), "acme-dev-pages") ||
		strings.Contains(fileText(t, m, "rdk-managed/pipeline/environments.json"), `"login"`) {
		t.Errorf("there is something of a role without a login: %v", module)
	}
}

// A login of another project's pool is as one of this project's own, except for where the module finds it.
func TestBrowserTestsThatLogInAtAnotherProject(t *testing.T) {
	m := repoOf(t, siteFiles(map[string]string{"rdk/pages.yaml": loginYAML, "rdk/people.yaml": theirPoolYAML}))
	res, err := Run(m, "v")
	if err != nil || len(res.Warnings) > 0 {
		t.Fatalf("%v %+v", err, res)
	}
	var main struct{ Module map[string]map[string]any }
	if err := json.Unmarshal([]byte(fileText(t, m, "rdk-managed/terraform/main.tf.json")), &main); err != nil {
		t.Fatal(err)
	}
	pages, _ := json.Marshal(main.Module["pages"])
	for _, want := range []string{`"actions":["cognito-idp:AddUserPoolClientSecret","cognito-idp:DeleteUserPoolClientSecret","cognito-idp:ListUserPoolClientSecrets"]`,
		`"resources":["${module.people.test_logins_arn[\"tester\"]}"]`, `"RDK_LOGIN":"${module.people.test_logins[\"tester\"]}"`} {
		if !strings.Contains(string(pages), want) {
			t.Errorf("the module does not get %s:\n%s", want, pages)
		}
	}
	if n := strings.Count(string(pages), `"effect"`); n != 1 {
		t.Errorf("the role may do %d things", n)
	}
	if people, _ := json.Marshal(main.Module["people"]); !strings.Contains(string(people), `"test_logins":["tester"]`) {
		t.Errorf("the module of the pool gets %s", people)
	}
	names := fileText(t, m, "rdk-managed/terraform/environments/dev.tfvars.json")
	if !strings.Contains(names, `"/published/dev/core/login/tester-test-login"`) || !strings.Contains(names, `"acme-dev-pages"`) {
		t.Errorf("the names are %s", names)
	}
	if !strings.Contains(fileText(t, m, "rdk-managed/pipeline/environments.json"), `"login": true`) || !has(m, "rdk-managed/browser-login/main.go") {
		t.Error("the pipeline does not know of the login")
	}
	if text := fileText(t, m, "browser-tests/pages/logs-in.spec.ts"); !strings.Contains(text, "the test login tester of people.") || !strings.Contains(text, "the project core gives the login.") || strings.Contains(text, "@") {
		t.Errorf("it does not say what it logs in to:\n%s", text)
	}

	// Two tests that share a login look it up once.
	m = repoOf(t, siteFiles(map[string]string{"rdk/pages.yaml": loginYAML, "rdk/more.yaml": strings.Replace(loginYAML, "pages", "more", 1), "rdk/people.yaml": theirPoolYAML}))
	if _, err := Run(m, "v"); err != nil || strings.Count(fileText(t, m, "rdk-managed/terraform/environments/dev.tfvars.json"), "tester-test-login\":") != 1 {
		t.Errorf("%v, or it is there twice", err)
	}

	// Without a connection there is nothing to look for, so no plan stops for it.
	m = repoOf(t, siteFiles(map[string]string{"rdk/people.yaml": theirPoolYAML}))
	if _, err := Run(m, "v"); err != nil || strings.Contains(fileText(t, m, "rdk-managed/terraform/environments/dev.tfvars.json"), "test-login") {
		t.Errorf("%v, or it looks for a login that nothing uses", err)
	}
}

func TestWhatMayUseALoginOfAnotherProject(t *testing.T) {
	tests := func(connections string) string {
		return strings.Replace(pagesYAML, "{ site: [{}] }", connections, 1)
	}
	for name, tt := range map[string]struct {
		more       map[string]string
		code, says string
	}{
		"no login named":  {map[string]string{"rdk/pages.yaml": tests("{ site: [{}], people: [{}] }")}, diag.CodeMissingField, "test_login"},
		"no name":         {map[string]string{"rdk/pages.yaml": tests("{ site: [{}], people: [{ test_login: \"A b\" }] }")}, "", "test_logins"},
		"an app":          {map[string]string{"rdk/pages.yaml": tests("{ site: [{}], people: [{ test_login: a, apps: [web] }] }")}, "", "apps"},
		"two logins":      {map[string]string{"rdk/pages.yaml": tests("{ site: [{}], people: [{ test_login: a }, { test_login: b }] }")}, diag.CodeConnectionMultiple, "takes one"},
		"and one of ours": {map[string]string{"rdk/pages.yaml": tests("{ site: [{}], people: [{ test_login: a }], staff: [{ test_login: tester }] }"), "rdk/staff.yaml": strings.Replace(peopleYAML, "name: people", "name: staff", 1)}, diag.CodeConnectionKeyCollision, `"people" and "staff"`},
		"this project":    {map[string]string{"rdk/people.yaml": strings.Replace(theirPoolYAML, "core", "acme", 1)}, diag.CodeExternalOwnProject, "acme"},
		"deploy-tests":    {map[string]string{"go.mod": "module example.com/x\n", "rdk/smoke.yaml": "kind: deploy-tests\nname: smoke\ndescription: d\nconnections: { people: [{ test_login: a }] }\n"}, diag.CodeConnectionTargetRefused, "external-user-pool"},
		"a function":      {map[string]string{"go.mod": "module example.com/x\n", "rdk/f.yaml": "kind: lambda\nname: f\ndescription: d\nconnections: { people: [{ test_login: a }] }\n"}, diag.CodeConnectionCapabilityMissing, "test-login"},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"rdk/people.yaml": theirPoolYAML}
			maps.Copy(files, tt.more)
			_, err := Run(repoOf(t, siteFiles(files)), "v")
			var e *diag.Error
			if !errors.As(err, &e) || tt.code != "" && e.Code != tt.code || !strings.Contains(err.Error()+e.Hint, tt.says) {
				t.Errorf("%v", err)
			}
		})
	}
}
