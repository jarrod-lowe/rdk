package main

import (
	"archive/zip"
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// A project passes its own code checks as rdk made it, with the real tools: the hooks, the
// handlers, the modules and the workflows are all rdk's, and nobody should have to correct
// them first. The checks change nothing in it.
//
// The vulnerabilities are a small copy, with one in it, so that this does not fail on the
// day that one is found in what a new project uses.
//
// Each new project makes this longer, so there are three groups, which CI runs in different parts.
func TestGoldenProjectsPassTheirChecks(t *testing.T) { goldenProjectsPassTheirChecks(t, 0) }

func TestOtherGoldenProjectsPassTheirChecks(t *testing.T) { goldenProjectsPassTheirChecks(t, 1) }

func TestMoreGoldenProjectsPassTheirChecks(t *testing.T) { goldenProjectsPassTheirChecks(t, 2) }

// goldenProjectsPassTheirChecks tests every third project: those of a group, from 0 to 2.
func goldenProjectsPassTheirChecks(t *testing.T, group int) {
	t.Helper()
	t.Parallel()
	db, err := filepath.Abs("internal/pipeline/testdata/vulndb")
	if err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "GOVULNDB=file://"+db, "OSV_SCANNER_LOCAL_DB_CACHE_DIRECTORY="+npmVulnerabilities(t), "RUNNER_TEMP=", "GITHUB_ACTIONS=", "GOFLAGS=", "GOWORK=off",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	noTool := func(t *testing.T, tool string, out []byte) {
		t.Helper()
		if os.Getenv("RDK_REQUIRE_TOOLS") != "" {
			t.Fatalf("RDK_REQUIRE_TOOLS is set, and %s cannot be had:\n%s", tool, out)
		}
		t.Skipf("NOT TESTED: %s cannot be had. Set RDK_REQUIRE_TOOLS=1 to make this a failure.\n%s", tool, out)
	}
	// Terraform's cache of providers is not safe for two inits that fill it at once, so
	// it is full before the projects, which run at the same time, get it.
	install := exec.Command("internal/pipeline/static/scripts/install-tool.sh", "terraform")
	install.Env = env
	var said bytes.Buffer
	install.Stderr = &said
	terraform, err := install.Output()
	if err != nil {
		noTool(t, "terraform", said.Bytes())
	}
	env = append(env, "TF_PLUGIN_CACHE_DIR="+providerMirror(t, strings.TrimSpace(string(terraform))))
	cases, err := os.ReadDir("testdata/golden")
	if err != nil {
		t.Fatal(err)
	}
	ran := 0
	for _, c := range cases {
		caseDir := filepath.Join("testdata", "golden", c.Name())
		if _, err := os.Stat(filepath.Join(caseDir, "want", "pipeline")); err != nil {
			continue // it has no environment, and so no pipeline
		}
		ran++
		if ran%3 != group {
			continue
		}
		t.Run(c.Name(), func(t *testing.T) {
			t.Parallel()
			work := t.TempDir()
			copyDefinitions(t, caseDir, work)
			mod, err := os.ReadFile(filepath.Join(caseDir, "go.mod"))
			if hasGo := err == nil; hasGo {
				if err := os.WriteFile(filepath.Join(work, "go.mod"), mod, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			store, err := repofs.New(work)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := apply.Run(store, "golden"); err != nil {
				t.Fatal(err)
			}
			// The outputs of a module, which its author writes.
			if filled := filepath.Join(caseDir, "filled"); dirExists(filled) {
				copyDir(t, filled, work)
			}
			if err := os.WriteFile(filepath.Join(work, "README.md"), []byte("# A project\n\nIt is [explained](rdk-managed/README.md).\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if mod != nil {
				mustGo(t, work, nil, "mod", "tidy")
			}
			run := func(name string, args ...string) (string, error) {
				cmd := exec.Command(name, args...)
				cmd.Dir = work
				cmd.Env = env
				out, err := cmd.CombinedOutput()
				return string(out), err
			}
			for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}, {"commit", "-qm", "Made by rdk"}} {
				if out, err := run("git", args...); err != nil {
					t.Fatalf("git %v: %v\n%s", args, err, out)
				}
			}
			for _, tool := range []string{"actionlint", "betterleaks", "golangci-lint", "osv-scanner", "oxfmt", "oxlint", "pnpm", "rumdl", "shellcheck", "shfmt", "terraform", "tflint", "tflint-ruleset-aws", "trivy", "tsgolint", "typescript", "vacuum", "zizmor"} {
				if out, err := run("rdk-managed/pipeline/install-tool.sh", tool); err != nil {
					noTool(t, tool, []byte(out))
				}
			}
			if dirExists(filepath.Join(work, "typescript")) {
				needBox(t, noTool)
			}
			out, err := run("rdk-managed/pipeline/code-checks.sh")
			if err != nil {
				t.Errorf("the project does not pass its own checks: %v\n%s", err, out)
			}
			if changed, err := run("git", "status", "--porcelain"); err != nil || strings.TrimSpace(changed) != "" {
				t.Errorf("the checks changed the project: %v\n%s", err, changed)
			}
		})
	}
	if ran == 0 {
		t.Error("no golden project has a pipeline")
	}
}

// needBox needs a program for containers, which the tests of a web app run in.
func needBox(t *testing.T, noTool func(*testing.T, string, []byte)) {
	t.Helper()
	docker, err := exec.Command("docker", "ps", "-q").CombinedOutput()
	if err == nil {
		return
	}
	podman, err := exec.Command("podman", "ps", "-q").CombinedOutput()
	if err != nil {
		noTool(t, "docker or podman", append(docker, podman...))
	}
}

// npmVulnerabilities is a copy of osv.dev's database that has one, in a package that nobody
// uses.
func npmVulnerabilities(t *testing.T) string {
	t.Helper()
	const id = "GHSA-9999-9999-9999"
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	entry, err := z.Create(id + ".json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte(`{"id": "` + id + `", "modified": "2026-01-01T00:00:00Z", "affected": [
		{"package": {"ecosystem": "npm", "name": "nobody-uses-this"}, "ranges": [{"type": "SEMVER", "events": [{"introduced": "0"}]}]}
	]}`)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "osv-scalibr", "npm"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "osv-scalibr", "npm", "all.zip"), out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}
