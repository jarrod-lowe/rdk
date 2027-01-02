package apply

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// scheduled is a definition of deploy-tests as one of scheduled-tests, named health.
func scheduled(yaml string) string {
	return strings.NewReplacer("kind: deploy-tests", "kind: scheduled-tests", "name: smoke", "name: health").Replace(yaml)
}

// aboutScheduled changes files, applies, and returns the warnings about scheduled tests.
func aboutScheduled(t *testing.T, m *repofs.Mem, change map[string]string) []diag.Diagnostic {
	t.Helper()
	for name, text := range change {
		m.Files()[name] = []byte(text)
	}
	res, err := Run(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(res.Warnings, func(d diag.Diagnostic) bool {
		return !slices.Contains([]string{diag.CodeScheduledTestOutdated, diag.CodeOrphanedScheduledTest, diag.CodeScheduledTestsLogin, diag.CodeDeployTestOutdated, diag.CodeOrphanedDeployTest}, d.Code)
	})
}

func TestScheduledTestsComeAndGo(t *testing.T) {
	const list, add = "scheduled-tests/health/core_list_threads_call_test.go", "scheduled-tests/health/core_add_thread_call_test.go"
	m := repoOf(t, apiFiles(map[string]string{"rdk/health.yaml": scheduled(smoke("listThreads, addThread"))}))
	for range 2 { // the second time with the seeds there
		if ds := aboutScheduled(t, m, nil); len(ds) > 0 {
			t.Fatalf("%+v", ds)
		}
	}
	for _, name := range []string{list, add, "rdk-managed/deploytest/client.go", "rdk-managed/scheduled-tests/health/calls.go", "rdk-managed/testrunner/main.go", "rdk-managed/build/main.go"} {
		if !has(m, name) {
			t.Errorf("no %s", name)
		}
	}
	if has(m, "rdk-managed/testrunner/main_test.go") || has(m, "deploy-tests/health/core_list_threads_call_test.go") || has(m, "rdk-managed/pipeline/deploy-tests.sh") {
		t.Error("files that are not for the project")
	}

	// A call that is not named any more leaves its file, which rdk names.
	ds := aboutScheduled(t, m, map[string]string{"rdk/health.yaml": scheduled(smoke("listThreads"))})
	if len(ds) != 1 || ds[0].Code != diag.CodeScheduledTestOutdated || ds[0].File != add || !has(m, add) {
		t.Errorf("%+v", ds)
	}

	// Both kinds can be there, for the same call.
	delete(m.Files(), add)
	if ds := aboutScheduled(t, m, map[string]string{"rdk/smoke.yaml": smoke("addThread")}); len(ds) > 0 || !has(m, "deploy-tests/smoke/core_add_thread_call_test.go") || has(m, add) {
		t.Errorf("%+v", ds)
	}

	delete(m.Files(), "rdk/health.yaml")
	ds = aboutScheduled(t, m, nil)
	if len(ds) != 1 || ds[0].Code != diag.CodeOrphanedScheduledTest || ds[0].File != "scheduled-tests/health/" || !has(m, list) || has(m, "rdk-managed/testrunner/main.go") {
		t.Errorf("%+v", ds)
	}
}

// A site, and the bucket with its files.
const (
	theSite  = "kind: cdn\nname: site\ndescription: d\nconnections: { site-files: [{}] }\n"
	itsFiles = "kind: s3-bucket\nname: site-files\ndescription: d\nserved_by: site\n"
)

// A site can be all that there is to test. It gives its address, and no leave to do anything.
func TestScheduledTestsOfASite(t *testing.T) {
	const opens = "scheduled-tests/health/site_opens_test.go"
	health := func(c string) map[string]string {
		return map[string]string{"rdk/health.yaml": "kind: scheduled-tests\nname: health\ndescription: d\nconnections: { " + c + " }\n"}
	}
	m := repoOf(t, map[string]string{"go.mod": goModText, "rdk/site.yaml": theSite, "rdk/site-files.yaml": itsFiles})
	if ds := aboutScheduled(t, m, health("site: [{}]")); len(ds) > 0 || !has(m, opens) || !has(m, "rdk-managed/deploytest/site.go") {
		t.Fatalf("%+v", ds)
	}
	main := strings.Join(strings.Fields(string(m.Files()["rdk-managed/terraform/main.tf.json"])), "")
	for _, want := range []string{`"values":{"RDK_SITE_SITE_URL":"${module.site.url}"}`, `"policy_statements":[]`} {
		if !strings.Contains(main, want) {
			t.Errorf("no %s", want)
		}
	}
	if strings.Contains(main, `"logs_in"`) {
		t.Error("a site counts as a login")
	}

	// Without the site its file does not compile any more, which rdk says.
	files := apiFiles(health("core: [{ calls: [listThreads] }]"))
	ds := aboutScheduled(t, m, files)
	if len(ds) != 1 || ds[0].Code != diag.CodeScheduledTestOutdated || ds[0].File != opens || !strings.Contains(ds[0].Summary, "health.Site") || !has(m, opens) {
		t.Errorf("%+v", ds)
	}
}

func TestWhatScheduledTestsConnectTo(t *testing.T) {
	to := func(c string) string {
		return "kind: scheduled-tests\nname: health\ndescription: d\n" + c
	}
	for name, tt := range map[string]struct{ yaml, code, says, policy string }{
		"nothing":                {to(""), diag.CodeConnectionMissing, "core", ""},
		"a table":                {to("connections: { notes: [{}] }\n"), diag.CodeConnectionTargetRefused, "cdn or external-api or http-api or user-pool", ""},
		"no login":               {to("connections: { people: [{ test_login: nobody }] }\n"), diag.CodeConnectionTestLoginUnknown, "no test login of that name", ""},
		"no call":                {to("connections: { people: [{ test_login: tester }] }\n"), diag.CodeConnectionNoCalls, "http-api", ""},
		"a login for a site":     {to("connections: { site: [{}], people: [{ test_login: tester }] }\n"), diag.CodeConnectionNoCalls, "remove the connection", ""},
		"a site twice":           {to("connections: { site: [{}, {}] }\n"), diag.CodeConnectionMultiple, "keep one", ""},
		"a setting for a site":   {to("connections: { site: [{ path: / }] }\n"), "", "path", ""},
		"a site, once deployed":  {"kind: deploy-tests\nname: smoke\ndescription: d\nconnections: { site: [{}] }\n", diag.CodeConnectionTargetRefused, "external-api or http-api or user-pool", ""},
		"another call":           {scheduled(smoke("getThreads")), diag.CodeConnectionCallUnknown, "getThreads", ""},
		"a login that is needed": {scheduled(smoke("me")), diag.CodeConnectionTestLoginMissing, "people", ""},
		"a bad name":             {strings.Replace(scheduled(smoke("listThreads")), "name: health", "name: main", 1), diag.CodeBadScheduledTestsName, "main", ""},
		"too often":              {scheduled(smoke("listThreads")), "", "from 5", "kind: policy/scheduled-tests\nname: t\ndescription: d\nschedules: { s: { every: { default: 4 minutes } } }\n"},
		"too seldom":             {scheduled(smoke("listThreads")) + "schedule_policy: s\n", diag.CodeScheduledTestsWindow, "12 hours", "kind: policy/scheduled-tests\nname: t\ndescription: d\nschedules: { s: { every: { default: 12 hours } } }\n"},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"rdk/health.yaml": tt.yaml, "rdk/people.yaml": testedPool, "rdk/notes.yaml": "kind: dynamodb-table\nname: notes\ndescription: d\n", "rdk/site.yaml": theSite, "rdk/site-files.yaml": itsFiles}
			if tt.policy != "" {
				files["rdk/tests.yaml"] = tt.policy
			}
			_, err := Run(repoOf(t, loginFiles(files)), "v")
			var e *diag.Error
			if !errors.As(err, &e) || tt.code != "" && e.Code != tt.code || !strings.Contains(err.Error()+e.Hint, tt.says) {
				t.Errorf("%v", err)
			}
		})
	}
}

// Where a pool has no test logins, the tests that need one are skipped, and a broken login tells nobody.
func TestAWarningWhereScheduledTestsCannotLogIn(t *testing.T) {
	policy := func(says string) string {
		return "kind: policy/user-pool\nname: logins\ndescription: d\ndefaults: { allow_test_logins: { " + says + " } }\n"
	}
	dev, prod, other := envIn("dev", "dev", "main"), envIn("prod", "prod", "main"), envIn("nz", "prod", "main")
	health := scheduled(loggedIn("people", "me"))
	for name, tt := range map[string]struct {
		files map[string]string
		says  []string // nothing if there is no warning
	}{
		"no environment yet": {map[string]string{"rdk/health.yaml": health}, nil},
		"only dev":           {map[string]string{"rdk/health.yaml": health, "rdk/dev.yaml": dev}, nil},
		"prod":               {map[string]string{"rdk/health.yaml": health, "rdk/dev.yaml": dev, "rdk/prod.yaml": prod}, []string{`"people"`, `environment prod,`, "allow_test_logins: { prod: true }"}},
		"two":                {map[string]string{"rdk/health.yaml": health, "rdk/nz.yaml": other, "rdk/prod.yaml": prod}, []string{`environments nz and prod,`}},
		"allowed there too":  {map[string]string{"rdk/health.yaml": health, "rdk/prod.yaml": prod, "rdk/logins.yaml": policy("prod: true")}, nil},
		"off in dev":         {map[string]string{"rdk/health.yaml": health, "rdk/dev.yaml": dev, "rdk/logins.yaml": policy("dev: false")}, []string{`environment dev,`, "{ dev: true }"}},
		"off everywhere":     {map[string]string{"rdk/health.yaml": health, "rdk/dev.yaml": dev, "rdk/prod.yaml": prod, "rdk/logins.yaml": policy("dev: false")}, []string{"{ dev: true, prod: true }"}},
		"no login":           {map[string]string{"rdk/health.yaml": scheduled(smoke("listThreads")), "rdk/prod.yaml": prod}, nil},
		"deploy-tests":       {map[string]string{"rdk/smoke.yaml": loggedIn("people", "me"), "rdk/prod.yaml": prod}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			tt.files["rdk/people.yaml"] = testedPool
			ds := aboutScheduled(t, repoOf(t, loginFiles(tt.files)), nil)
			if len(tt.says) == 0 {
				if len(ds) > 0 {
					t.Errorf("%+v", ds)
				}
				return
			}
			if len(ds) != 1 || ds[0].Code != diag.CodeScheduledTestsLogin || ds[0].File != "health.yaml" || ds[0].Field != "connections.people" {
				t.Fatalf("%+v", ds)
			}
			for _, s := range tt.says {
				if !strings.Contains(ds[0].Summary+ds[0].Hint, s) {
					t.Errorf("no %s in %+v", s, ds[0])
				}
			}
		})
	}
}

// Without tests that call an API of the project, only alarms judge new code. It is said once, and not where nothing could be done.
func TestNoTestsOfNewVersions(t *testing.T) {
	const atOnce = "kind: policy/rollout\nname: r\ndescription: d\ndefaults: { rollout: { default: immediate } }\n"
	warned := func(files map[string]string) []diag.Diagnostic {
		t.Helper()
		files["rdk/dev.yaml"] = envIn("dev", "dev", "main")
		res, err := Run(repoOf(t, files), "v")
		if err != nil {
			t.Fatal(err)
		}
		return slices.DeleteFunc(res.Warnings, func(d diag.Diagnostic) bool { return d.Code != diag.CodeRolloutUntested })
	}
	ds := warned(apiFiles(nil))
	if len(ds) != 1 || ds[0].File != "core.yaml" || !strings.Contains(ds[0].Summary, "only alarms judge") || !strings.Contains(ds[0].Summary, " in dev") || !strings.Contains(ds[0].Hint, "connections: { core: ") {
		t.Errorf("%+v", ds)
	}
	for name, files := range map[string]map[string]string{
		"tests":       apiFiles(map[string]string{"rdk/health.yaml": scheduled(smoke("listThreads"))}),
		"all at once": apiFiles(map[string]string{"rdk/r.yaml": atOnce}),
	} {
		if ds := warned(files); len(ds) > 0 {
			t.Errorf("%s: %+v", name, ds)
		}
	}
	if ds := warned(apiFiles(map[string]string{"rdk/smoke.yaml": smoke("listThreads")})); len(ds) != 1 {
		t.Errorf("tests after a deployment are not for new versions: %+v", ds)
	}
}
