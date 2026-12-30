package apply

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

func smoke(calls string) string {
	return "kind: deploy-tests\nname: smoke\ndescription: d\nconnections: { core: [{ calls: [" + calls + "] }] }\n"
}

// aboutTests changes files, applies, and returns the warnings of these codes.
func aboutTests(t *testing.T, m *repofs.Mem, change map[string]string) []diag.Diagnostic {
	t.Helper()
	for name, text := range change {
		m.Files()[name] = []byte(text)
	}
	res, err := Run(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(res.Warnings, func(d diag.Diagnostic) bool {
		return d.Code != diag.CodeDeployTestOutdated && d.Code != diag.CodeOrphanedDeployTest
	})
}

func fileText(t *testing.T, m *repofs.Mem, name string) string {
	t.Helper()
	b, err := m.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// What happens to the user's tests as the definition and the API's document change.
func TestTestsComeAndGo(t *testing.T) {
	const list, add = "deploy-tests/smoke/core_list_threads_call_test.go", "deploy-tests/smoke/core_add_thread_call_test.go"
	m := repoOf(t, apiFiles(map[string]string{"rdk/smoke.yaml": smoke("listThreads")}))
	for range 2 { // the second time with the seeds there
		if ds := aboutTests(t, m, nil); len(ds) > 0 {
			t.Fatalf("%+v", ds)
		}
	}
	if !has(m, list) || has(m, add) || !has(m, "rdk-managed/deploytest/client.go") || !has(m, "rdk-managed/deploy-tests/smoke/calls.go") {
		t.Fatal("not the files of the one call")
	}

	// Another call has its own file, though the user has changed the first.
	mine := strings.Replace(fileText(t, m, list), "package smoke_test", "package smoke_test\n\n// Mine.", 1)
	if ds := aboutTests(t, m, map[string]string{list: mine, "rdk/smoke.yaml": smoke("listThreads, addThread")}); len(ds) > 0 {
		t.Errorf("%+v", ds)
	}
	if fileText(t, m, list) != mine || !has(m, add) {
		t.Error("the first file was changed, or there is none for the second call")
	}

	// A call that is not named any more leaves its file, which rdk names.
	theirs := fileText(t, m, add)
	ds := aboutTests(t, m, map[string]string{"rdk/smoke.yaml": smoke("listThreads")})
	if len(ds) != 1 || ds[0].Code != diag.CodeDeployTestOutdated || ds[0].File != add || !strings.Contains(ds[0].Hint, "delete the file") || fileText(t, m, add) != theirs {
		t.Errorf("%+v", ds)
	}

	// A file that was deleted comes back, but not when another has the tests.
	delete(m.Files(), add)
	delete(m.Files(), list)
	if ds := aboutTests(t, m, nil); len(ds) > 0 || !has(m, list) || has(m, add) {
		t.Errorf("%+v", ds)
	}
	delete(m.Files(), list)
	if ds := aboutTests(t, m, map[string]string{"deploy-tests/smoke/all_test.go": mine}); len(ds) > 0 || has(m, list) {
		t.Errorf("%+v, and the call has two files with the same tests: %v", ds, has(m, list))
	}
	delete(m.Files(), "deploy-tests/smoke/all_test.go")
	if ds := aboutTests(t, m, map[string]string{list: "package smoke_test\n"}); len(ds) > 0 || fileText(t, m, list) != "package smoke_test\n" {
		t.Errorf("a file with no tests is not left alone: %+v", ds)
	}

	// No definition at all.
	delete(m.Files(), "rdk/smoke.yaml")
	ds = aboutTests(t, m, nil)
	if len(ds) != 1 || ds[0].Code != diag.CodeOrphanedDeployTest || ds[0].File != "deploy-tests/smoke/" || !has(m, list) || has(m, "rdk-managed/deploytest/client.go") {
		t.Errorf("%+v", ds)
	}
}

func TestWhatTestsConnectTo(t *testing.T) {
	for name, tt := range map[string]struct{ yaml, code, says string }{
		"nothing":         {"kind: deploy-tests\nname: smoke\ndescription: d\n", diag.CodeConnectionMissing, "core"},
		"a table":         {"kind: deploy-tests\nname: smoke\ndescription: d\nconnections: { notes: [{}] }\n", diag.CodeConnectionTargetRefused, "external-api or http-api or user-pool"},
		"a queue":         {"kind: deploy-tests\nname: smoke\ndescription: d\nconnections: { jobs: [{}] }\n", diag.CodeConnectionTargetRefused, "external-api or http-api or user-pool"},
		"a user pool":     {"kind: deploy-tests\nname: smoke\ndescription: d\nconnections: { people: [{ test_login: tester }] }\n", diag.CodeConnectionTestLoginUnknown, "add it to people: test_logins"},
		"other addresses": {"kind: deploy-tests\nname: smoke\ndescription: d\nconnections: { elsewhere: [{}] }\n", diag.CodeConnectionTargetRefused, "external-api or http-api or user-pool"},
		"another call":    {smoke("getThreads"), diag.CodeConnectionCallUnknown, "getThreads"},
		"a bad name":      {strings.Replace(smoke("listThreads"), "name: smoke", "name: main", 1), diag.CodeBadDeployTestsName, "main"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Run(repoOf(t, apiFiles(map[string]string{"rdk/smoke.yaml": tt.yaml,
				"rdk/notes.yaml":     "kind: dynamodb-table\nname: notes\ndescription: d\n",
				"rdk/jobs.yaml":      "kind: queue\nname: jobs\ndescription: d\n",
				"rdk/people.yaml":    "kind: user-pool\nname: people\ndescription: d\nscopes: { api: Use it }\nclients: { cli: { description: d, return_to: [\"http://localhost:8400/\"], log_out_to: [\"http://localhost:8400/\"] } }\n",
				"rdk/elsewhere.yaml": "kind: external-addresses\nname: elsewhere\ndescription: d\nproject: other\naddresses: { login: [issuer] }\n",
			})), "v")
			var e *diag.Error
			if !errors.As(err, &e) || e.Code != tt.code || !strings.Contains(err.Error()+e.Hint, tt.says) {
				t.Errorf("%v", err)
			}
		})
	}
}

// The root module gives the pipeline the tests' role and addresses, and takes the repository
// from the deployment. A project without tests has neither.
func TestTheRootModuleWithTests(t *testing.T) {
	root := func(files map[string]string) (outputs map[string]any, deployment string) {
		m := repoOf(t, files)
		if _, err := Run(m, "v"); err != nil {
			t.Fatal(err)
		}
		var main struct{ Output map[string]any }
		if err := json.Unmarshal([]byte(fileText(t, m, "rdk-managed/terraform/main.tf.json")), &main); err != nil {
			t.Fatal(err)
		}
		return main.Output, fileText(t, m, "rdk-managed/terraform/variables.tf.json")
	}
	outputs, variables := root(apiFiles(map[string]string{"rdk/smoke.yaml": smoke("listThreads")}))
	out, _ := outputs["rdk_deploy_tests"].(map[string]any)
	if v, _ := out["value"].(map[string]any); v["smoke"] != "${module.smoke.tests}" || !strings.Contains(variables, "repository=object(") {
		t.Errorf("%v", outputs)
	}
	if outputs, variables = root(apiFiles(nil)); len(outputs) != 0 || strings.Contains(variables, "repository") {
		t.Errorf("%v", outputs)
	}
}
