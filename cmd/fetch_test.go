package cmd

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

const theirDocument = `{"openapi": "3.1.0", "info": {"title": "t", "version": "VERSION"}, "components": {"securitySchemes": {"aws": {"type": "http", "scheme": "aws4-hmac-sha256"}}},
 "paths": {"/a": {"get": {"operationId": "getA", "security": [{"aws": []}], "responses": {"200": {"description": "d"}}}}}}`

func TestFetchCommand(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"rdk/config.yaml": "kind: config\nname: client\n",
		"rdk/core.yaml":   "kind: external-api\nname: core\ndescription: Notes\nproject: acme-core\naddress: api\nopenapi: https://core.example/openapi.json\n",
		"rdk/theirs.yaml": "kind: terraform\nname: theirs\ndescription: d\nconnections: { core: [{ calls: [getA] }] }\n",
		".gitignore":      "/rdk-fetched/\n",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	init := exec.Command("git", "init", "--quiet")
	init.Dir = dir
	if err := init.Run(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	document := strings.Replace(theirDocument, "VERSION", "1", 1)
	fetch := func(args ...string) (stdout, stderr string, status int) {
		t.Helper()
		a := &app{get: func(context.Context, string) ([]byte, error) { return []byte(document), nil }}
		root := a.rootCmd()
		var out, errOut bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&errOut)
		root.SetArgs(append([]string{"fetch"}, args...))
		err := root.Execute()
		if err != nil {
			status = diag.ExitCode(a.renderFailure(err, &out, &errOut))
		}
		return out.String(), errOut.String(), status
	}
	out, errOut, status := fetch()
	if status != 0 || !strings.Contains(out, "wrote 1 file") || !strings.Contains(errOut, "git ignores rdk-fetched/") {
		t.Errorf("%d\n%s\n%s", status, out, errOut)
	}
	if out, errOut, status = fetch("--check", "core"); status != 0 || errOut != "" || !strings.Contains(out, "of 1 copy, 1 the same") {
		t.Errorf("%d\n%s\n%s", status, out, errOut)
	}
	document = strings.Replace(theirDocument, "VERSION", "2", 1)
	if out, errOut, status = fetch("--check"); status != 0 || !strings.Contains(errOut, "warning") || !strings.Contains(out, "1 changed") {
		t.Errorf("%d\n%s\n%s", status, out, errOut)
	}
	document = strings.Replace(document, "getA", "getB", 1)
	if out, errOut, status = fetch("--check"); status != 1 || !strings.Contains(errOut, `the call "getA" is not there any more`) || out != "" {
		t.Errorf("%d\n%s\n%s", status, out, errOut)
	}
	if _, errOut, status = fetch("cor"); status != 1 || !strings.Contains(errOut, `did you mean "core"?`) {
		t.Errorf("%d\n%s", status, errOut)
	}
}
