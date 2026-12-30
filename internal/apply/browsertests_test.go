package apply

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

const pagesYAML = "kind: browser-tests\nname: pages\ndescription: d\nconnections: { site: [{}] }\n"

// siteFiles is a repository with a site, tests that open it, and these files. "" leaves one out.
func siteFiles(more map[string]string) map[string]string {
	files := map[string]string{
		"rdk/config.yaml": "kind: config\nname: acme\n",
		"rdk/dev.yaml":    "kind: environment\nname: dev\ndescription: d\ntype: dev\naccount: workloads\n",
		"rdk/deployments/github.com/acme/web.yaml": "github: { repository_id: \"1\", owner_id: \"2\" }\naws: { accounts: { workloads: \"111111111111\" } }\n" +
			"environments: { dev: { region: ap-southeast-2 } }\n",
		"rdk/files.yaml": "kind: s3-bucket\nname: files\ndescription: d\nserved_by: site\n",
		"rdk/site.yaml":  "kind: cdn\nname: site\ndescription: d\nbucket: files\n",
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
		"nothing":            {map[string]string{"rdk/pages.yaml": "kind: browser-tests\nname: pages\ndescription: d\n"}, diag.CodeConnectionMissing, "site"},
		"a bucket":           {map[string]string{"rdk/pages.yaml": tests("{ files: [{}] }")}, diag.CodeConnectionTargetRefused, "cdn"},
		"twice":              {map[string]string{"rdk/pages.yaml": tests("{ site: [{}, {}] }")}, diag.CodeConnectionMultiple, "site"},
		"a setting":          {map[string]string{"rdk/pages.yaml": tests("{ site: [{ path: /x }] }")}, "", "path"},
		"a name too long":    {map[string]string{"rdk/pages.yaml": strings.Replace(pagesYAML, "pages", strings.Repeat("a", 33), 1)}, diag.CodeStringTooLong, "32"},
		"a name with a dash": {map[string]string{"rdk/pages.yaml": strings.Replace(pagesYAML, "name: pages", "name: pages-", 1)}, "", "pages-"},
		"two sites": {map[string]string{"rdk/pages.yaml": tests("{ site: [{}], admin: [{}] }"), "rdk/more.yaml": "kind: s3-bucket\nname: more\ndescription: d\nserved_by: admin\n",
			"rdk/admin.yaml": "kind: cdn\nname: admin\ndescription: d\nbucket: more\n"}, diag.CodeConnectionKeyCollision, `"admin" and "site"`},
		"a function": {map[string]string{"go.mod": "module example.com/x\n", "rdk/f.yaml": "kind: lambda\nname: f\ndescription: d\nconnections: { site: [{}] }\n"}, diag.CodeConnectionCapabilityMissing, "opens-site"},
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
