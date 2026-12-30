package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/generate"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// A whole project with tests of its deployment: what rdk writes for them compiles, does nothing
// among the project's other tests, and passes and fails as it should when deploy-tests.sh runs
// it against an API.
func TestDeployTestsEndToEnd(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"bash", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	work := projectThatBuilds(t, "deploy-tests")
	if out := mustGo(t, work, nil, "test", "-v", "./deploy-tests/..."); strings.Count(out, "--- SKIP") != 6 || strings.Contains(out, "--- PASS") {
		t.Errorf("with nothing deployed, some test ran:\n%s", out)
	}

	// An API whose functions are not written yet, and one that lets anybody in.
	var open atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !open.Load() && !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=ASIAFAKE/") {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"message":"Forbidden"}`)
			return
		}
		w.WriteHeader(http.StatusNotImplemented)
		_, _ = io.WriteString(w, `{"title":"not implemented"}`)
	}))
	defer server.Close()
	outputs, err := json.Marshal(map[string]any{"smoke": map[string]any{
		"role_arn": "arn:aws:iam::123456789012:role/rdk/demo/dev/demo-dev-smoke", "values": map[string]string{"RDK_API_CORE_URL": server.URL}}})
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, work, map[string]string{"outputs.json": string(outputs)})
	run := func() (string, error) {
		cmd := exec.Command("bash", filepath.Join(work, "rdk-managed", "pipeline", "deploy-tests.sh"), "dev", "--outputs", filepath.Join(work, "outputs.json"))
		cmd.Env = append(os.Environ(), "GITHUB_ACTIONS=", "GOFLAGS=-mod=mod", "AWS_REGION=ap-southeast-2", "AWS_ACCESS_KEY_ID=ASIAFAKE", "AWS_SECRET_ACCESS_KEY=fake", "AWS_SESSION_TOKEN=fake")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	out, err := run()
	if want := "the tests smoke passed in dev: TestCoreGetStartupAnswers, TestCoreGetStartupRefusesUnsigned, TestCoreGetThreadAnswers, TestCoreGetThreadRefusesUnsigned, TestCoreModifyThreadsRefusesUnsigned. Skipped: TestCoreModifyThreadsAnswers"; err != nil || !strings.Contains(out, want) {
		t.Errorf("%v\n%s", err, out)
	}
	open.Store(true)
	out, err = run()
	if want := "found something wrong in dev: TestCoreGetStartupRefusesUnsigned, TestCoreGetThreadRefusesUnsigned, TestCoreModifyThreadsRefusesUnsigned."; err == nil || !strings.Contains(out, want) {
		t.Errorf("%v\n%s", err, out)
	}
}

// A call that anyone may make is tested with a request that nobody signed, also by tests that may
// make no other call and so have no leave at all.
func TestDeployTestsOfAnOpenCall(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"bash", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	work := projectThatBuilds(t, "open-call")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		signed := r.Header.Get("Authorization") != ""
		if isOpen := strings.HasPrefix(r.URL.Path, "/clients/"); isOpen && signed || !isOpen && !signed {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"message":"Forbidden"}`)
			return
		}
		w.WriteHeader(http.StatusNotImplemented)
		_, _ = io.WriteString(w, `{"title":"not implemented"}`)
	}))
	defer server.Close()
	all := map[string]any{}
	for _, name := range []string{"anyone", "smoke"} {
		all[name] = map[string]any{"role_arn": "arn:aws:iam::123456789012:role/rdk/demo/dev/demo-dev-" + name, "values": map[string]string{"RDK_API_CORE_URL": server.URL}}
	}
	outputs, err := json.Marshal(all)
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, work, map[string]string{"outputs.json": string(outputs)})
	cmd := exec.Command("bash", filepath.Join(work, "rdk-managed", "pipeline", "deploy-tests.sh"), "dev", "--outputs", filepath.Join(work, "outputs.json"))
	cmd.Env = append(os.Environ(), "GITHUB_ACTIONS=", "GOFLAGS=-mod=mod", "AWS_REGION=ap-southeast-2", "AWS_ACCESS_KEY_ID=ASIAFAKE", "AWS_SECRET_ACCESS_KEY=fake", "AWS_SESSION_TOKEN=fake")
	out, err := cmd.CombinedOutput()
	for _, want := range []string{
		"the tests anyone passed in dev: TestCoreGetClientAnswers",
		"the tests smoke passed in dev: TestCoreGetClientAnswers, TestCoreGetStartupAnswers, TestCoreGetStartupRefusesUnsigned. Skipped: TestCoreReportErrorAnswers",
	} {
		if err != nil || !strings.Contains(string(out), want) {
			t.Errorf("no %q: %v\n%s", want, err, out)
		}
	}
}

// projectThatBuilds is a golden case's project, with its Go modules.
func projectThatBuilds(t *testing.T, name string) string {
	t.Helper()
	work := t.TempDir()
	caseDir := filepath.Join("testdata", "golden", name)
	if err := os.MkdirAll(filepath.Join(work, "rdk"), 0o755); err != nil {
		t.Fatal(err)
	}
	copyDefinitions(t, caseDir, work)
	writeFiles(t, work, map[string]string{"go.mod": string(mustRead(t, filepath.Join(caseDir, "go.mod")))})
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply.Run(store, "golden"); err != nil {
		t.Fatal(err)
	}
	defs, _, err := parse.Dir(store, apply.DefsDir)
	if err != nil {
		t.Fatal(err)
	}
	get := []string{"get"}
	for _, r := range generate.GoRequires(defs) {
		get = append(get, r.Path+"@"+r.Version)
	}
	mustGo(t, work, nil, get...)
	mustGo(t, work, nil, "mod", "tidy")
	mustGo(t, work, nil, "vet", "./...")
	return work
}

// Where the user pool has no test logins, the tests that log in are skipped, and the others
// still see that an API lets nobody in without a login.
func TestDeployTestsWhereTestLoginsAreOff(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"bash", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	work := projectThatBuilds(t, "test-login")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		status, answer := http.StatusUnauthorized, "Unauthorized"
		if strings.HasSuffix(r.URL.Path, "/count") { // the one call for roles
			if status, answer = http.StatusForbidden, "Forbidden"; strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
				status, answer = http.StatusNotImplemented, "not implemented"
			}
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"message":"`+answer+`"}`)
	}))
	defer server.Close()
	outputs, err := json.Marshal(map[string]any{"smoke": map[string]any{
		"role_arn": "arn:aws:iam::123456789012:role/rdk/demo/dev/demo-dev-smoke",
		"values":   map[string]string{"RDK_API_CORE_URL": server.URL, "RDK_API_PEOPLE_TEST_LOGIN_TESTER": "off"}}})
	if err != nil {
		t.Fatal(err)
	}
	writeFiles(t, work, map[string]string{"outputs.json": string(outputs)})
	cmd := exec.Command("bash", filepath.Join(work, "rdk-managed", "pipeline", "deploy-tests.sh"), "dev", "--outputs", filepath.Join(work, "outputs.json"))
	cmd.Env = append(os.Environ(), "GITHUB_ACTIONS=", "GOFLAGS=-mod=mod", "AWS_REGION=ap-southeast-2", "AWS_ACCESS_KEY_ID=ASIAFAKE", "AWS_SECRET_ACCESS_KEY=fake", "AWS_SESSION_TOKEN=fake")
	out, err := cmd.CombinedOutput()
	if want := "the tests smoke passed in dev: TestCoreAddNoteRefusesNoLogin, TestCoreCountNotesAnswers, TestCoreCountNotesRefusesUnsigned, TestCoreStartupRefusesNoLogin. Skipped: TestCoreAddNoteAnswers, TestCoreStartupAnswers"; err != nil || !strings.Contains(string(out), want) {
		t.Errorf("%v\n%s", err, out)
	}
}

// The role of the tests trusts the repository that the deployment names, so Terraform stops
// without one, or with one that could change the meaning of the role's trust.
func TestTerraformChecksTheRepositoryThatTestsTrust(t *testing.T) {
	t.Parallel()
	tf := terraformBinary(t)
	work := goldenProject(t, "deploy-tests")
	store, err := repofs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := apply.Run(store, "golden"); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(work, apply.ManagedDir, "terraform")
	writeFiles(t, dir, map[string]string{"backend_override.tf.json": `{"terraform":{"backend":{"local":{}}}}`})
	initTerraform(t, tf, dir)
	runTerraform(t, tf, dir, "workspace", "select", "-or-create", "dev")
	vars := func(repository string) string {
		p := filepath.Join(t.TempDir(), "deployment.tfvars.json")
		if err := os.WriteFile(p, []byte(`{"deployment": {"account": "123456789012", "region": "ap-southeast-2", "alarm_topic": "arn:aws:sns:ap-southeast-2:123456789012:rdk-alarms"`+repository+`}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	const good = `, "repository": {"owner": "acme-org", "owner_id": "111", "name": "my.app", "id": "222"}`
	if got := terraformConsole(t, tf, dir, "var.deployment.repository.id", "environments/dev.tfvars.json", vars(good)); got != `"222"` {
		t.Errorf("the repository's id is %s", got)
	}
	// Terraform drops what the type of the variable does not have, and says nothing.
	if got := terraformConsole(t, tf, dir, "var.deployment.alarm_topic", "environments/dev.tfvars.json", vars(good)); got != `"arn:aws:sns:ap-southeast-2:123456789012:rdk-alarms"` {
		t.Errorf("the alarms go to %s", got)
	}
	for name, bad := range map[string]string{
		"none":          "",
		"no id":         strings.Replace(good, `"222"`, `""`, 1),
		"any owner":     strings.Replace(good, "acme-org", "*", 1),
		"another claim": strings.Replace(good, "my.app", "app:x", 1),
	} {
		out, err := terraformOutput(terraformCommand(tf, dir, "plan", "-input=false", "-refresh=false", "-lock=false", "-no-color", "-var-file=environments/dev.tfvars.json", "-var-file="+vars(bad)))
		if err == nil || !strings.Contains(out, "repository") || strings.Contains(out, "credentials") {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
	}
}
