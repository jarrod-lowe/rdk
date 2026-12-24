package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/pipeline"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// TestTerraformChecksTheProviderLock runs the pipeline's init, against the
// real registry, on a generated tree: it accepts the generated lock file
// without wanting to change it, and refuses a provider whose hashes differ.
//
// It needs terraform itself. OpenTofu takes the provider from its own registry,
// which this lock file does not cover, so it would test nothing here.
func TestTerraformChecksTheProviderLock(t *testing.T) {
	tf, err := exec.LookPath("terraform")
	if err != nil {
		t.Skip("terraform is not installed; CI installs it")
	}
	setup := func(t *testing.T) (tfDir, lock string) {
		t.Helper()
		work := t.TempDir()
		copyDir(t, filepath.Join("testdata", "golden", "basic", "rdk"), filepath.Join(work, "rdk"))
		store, err := repofs.New(work)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := apply.Run(store, "golden"); err != nil {
			t.Fatal(err)
		}
		tfDir = filepath.Join(work, apply.ManagedDir, "terraform")
		return tfDir, filepath.Join(tfDir, ".terraform.lock.hcl")
	}
	initialise := func(tfDir string) (string, error) {
		cmd := exec.Command(tf, "init", "-input=false", "-no-color", "-lockfile=readonly", "-backend=false")
		cmd.Dir = tfDir
		// A plugin cache or a CLI config could supply the provider from
		// somewhere other than the registry.
		cmd.Env = append(os.Environ(), "TF_PLUGIN_CACHE_DIR=", "TF_CLI_CONFIG_FILE="+os.DevNull, "TF_IN_AUTOMATION=1", "CHECKPOINT_DISABLE=1")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	t.Run("the generated lock is accepted unchanged", func(t *testing.T) {
		t.Parallel()
		tfDir, lock := setup(t)
		before, err := os.ReadFile(lock)
		if err != nil {
			t.Fatal(err)
		}
		out, err := initialise(tfDir)
		if err != nil {
			t.Fatalf("init: %v\n%s", err, out)
		}
		// Under -lockfile=readonly init never writes the file, so comparing it
		// is not enough: a wrong h1 for this platform only gets this warning,
		// since the zip still matches its zh.
		if strings.Contains(strings.Join(strings.Fields(out), " "), "Provider lock file not updated") {
			t.Errorf("init wanted to change the lock file:\n%s", out)
		}
		after, err := os.ReadFile(lock)
		if err != nil {
			t.Fatal(err)
		}
		if string(after) != string(before) {
			t.Errorf("init changed the lock file:\n%s\nwas:\n%s", after, before)
		}
	})

	t.Run("a provider with other hashes is refused", func(t *testing.T) {
		t.Parallel()
		tfDir, lock := setup(t)
		b, err := os.ReadFile(lock)
		if err != nil {
			t.Fatal(err)
		}
		// Every hash is replaced by another of the same form, as if rdk had
		// recorded a different build of this version.
		bad := regexp.MustCompile(`zh:[0-9a-f]{64}`).ReplaceAllString(string(b), "zh:"+strings.Repeat("0", 64))
		bad = regexp.MustCompile(`h1:[A-Za-z0-9+/]{43}=`).ReplaceAllString(bad, "h1:"+strings.Repeat("A", 43)+"=")
		if bad == string(b) {
			t.Fatal("no hash was replaced")
		}
		if err := os.WriteFile(lock, []byte(bad), 0o644); err != nil {
			t.Fatal(err)
		}
		out, err := initialise(tfDir)
		if err == nil {
			t.Fatalf("init accepted a provider that does not match the lock:\n%s", out)
		}
		if !strings.Contains(strings.Join(strings.Fields(out), " "), "checksums") {
			t.Errorf("init failed for another reason:\n%s", out)
		}
	})
}

// TestCIUsesThePipelinesTerraform keeps the Terraform that CI checks the lock
// file with the one the generated pipeline runs: the same action, at the same
// commit, installing the same version.
func TestCIUsesThePipelinesTerraform(t *testing.T) {
	uses := regexp.MustCompile(`uses: (hashicorp/setup-terraform@[0-9a-f]{40}) `)
	version := regexp.MustCompile(`terraform_version: '([^']+)'`)
	read := func(p string) (action, tfVersion string) {
		t.Helper()
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		u, v := uses.FindAllStringSubmatch(string(b), -1), version.FindAllStringSubmatch(string(b), -1)
		if len(u) != 1 || len(v) != 1 {
			t.Fatalf("%s: want one SHA-pinned setup-terraform step with one version, got %v and %v", p, u, v)
		}
		return u[0][1], v[0][1]
	}
	ciAction, ciVersion := read(filepath.Join(".github", "workflows", "ci.yml"))
	if ciVersion != pipeline.TerraformVersion {
		t.Errorf("CI installs Terraform %s, the pipeline %s", ciVersion, pipeline.TerraformVersion)
	}
	for _, a := range []string{"plan", "apply"} {
		p := filepath.Join("internal", "pipeline", "static", "actions", a, "action.yml")
		if action, _ := read(p); action != ciAction {
			t.Errorf("CI uses %s, the %s action %s", ciAction, a, action)
		}
	}
}
