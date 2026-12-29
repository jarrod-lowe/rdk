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
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// What rdk writes to test another project's API compiles, and says after a deployment if the API
// is not as in the copy for that type of environment.
func TestTestsOfAnotherProjectsAPIEndToEnd(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"bash", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	work := goldenProject(t, "external-api")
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
	copyOf := func(name string) string {
		return string(mustRead(t, filepath.Join(work, schema.FetchedDir, filepath.FromSlash(name))))
	}

	var core, mailer atomic.Value // the live documents
	serve := func(document *atomic.Value) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			signed := strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ")
			text, _ := document.Load().(string)
			switch {
			case r.URL.Path == "/openapi.json" && !signed && text != "":
				_, _ = io.WriteString(w, text)
			case r.URL.Path == "/openapi.json":
				w.WriteHeader(http.StatusNotFound)
			case !signed:
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, `{"message":"Forbidden"}`)
			default:
				_, _ = io.WriteString(w, `{}`)
			}
		}))
	}
	coreServer, mailerServer := serve(&core), serve(&mailer)
	defer coreServer.Close()
	defer mailerServer.Close()
	account := map[string]string{"dev": "123456789012", "prod": "210987654321"}
	dev, prod, letters := copyOf("core/openapi.default.json"), copyOf("core/openapi.prod.json"), copyOf("mailer/openapi.json")
	for _, c := range []struct {
		name, environment, core, mailer string
		fails                           string
		says                            []string
	}{
		{"as in the copies", "dev", dev, letters, "", []string{"the tests smoke passed in dev", "TestCoreDocumentUnchanged", "TestMailerDocumentUnchanged"}},
		{"as in the copy for prod", "prod", prod, letters, "", []string{"the tests smoke passed in prod"}},
		{"another call is gone, and one API has no document", "dev", prod, "", "", []string{"the tests smoke passed in dev", `"deleteThread"`, "Run rdk fetch", "the API has no such address"}},
		{"a schema of a named call", "dev", strings.Replace(dev, `"subject"`, `"title"`, 1), letters, "found something wrong in dev: TestCoreDocumentUnchanged.", []string{`the call "getThread" has changed`}},
	} {
		outputs, err := json.Marshal(map[string]any{"smoke": map[string]any{"role_arn": "arn:aws:iam::" + account[c.environment] + ":role/rdk/demo/x/smoke",
			"values": map[string]string{"RDK_API_CORE_URL": coreServer.URL, "RDK_API_MAILER_URL": mailerServer.URL}}})
		if err != nil {
			t.Fatal(err)
		}
		writeFiles(t, work, map[string]string{"outputs.json": string(outputs)})
		core.Store(c.core)
		mailer.Store(c.mailer)
		cmd := exec.Command("bash", filepath.Join(work, "rdk-managed", "pipeline", "deploy-tests.sh"), c.environment, "--outputs", filepath.Join(work, "outputs.json"))
		cmd.Env = append(os.Environ(), "GITHUB_ACTIONS=", "GOFLAGS=-mod=mod", "AWS_REGION=ap-southeast-2", "AWS_ACCESS_KEY_ID=ASIAFAKE", "AWS_SECRET_ACCESS_KEY=fake", "AWS_SESSION_TOKEN=fake")
		b, err := cmd.CombinedOutput()
		out := string(b)
		if (err != nil) != (c.fails != "") || !strings.Contains(out, c.fails) {
			t.Errorf("%s: %v\n%s", c.name, err, out)
		}
		for _, want := range c.says {
			if !strings.Contains(out, want) {
				t.Errorf("%s: it does not say %q:\n%s", c.name, want, out)
			}
		}
	}
}
