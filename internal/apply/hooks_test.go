package apply

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/repofs"
)

var hookNames = []string{"check", "pre-build", "post-build", "pre-plan", "pre-apply", "post-apply"}

func hookRepo(t *testing.T, withEnvironment bool) (repofs.Store, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := repofs.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		p := filepath.Join(dir, "rdk", name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("config.yaml", pipelineConfig)
	if withEnvironment {
		write("dev.yaml", pipelineDev)
	}
	return store, dir
}

func TestHooksAreNotSeededWithoutAnEnvironment(t *testing.T) {
	store, dir := hookRepo(t, false)
	if _, err := Run(store, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "hooks")); err == nil {
		t.Error("hooks/ was seeded with no environment")
	}
}

func TestHooksAreSeededExecutableOnceAndNeverRewritten(t *testing.T) {
	store, dir := hookRepo(t, true)
	if _, err := Run(store, "test"); err != nil {
		t.Fatal(err)
	}
	for _, n := range hookNames {
		p := filepath.Join(dir, "hooks", n)
		info, err := os.Stat(p)
		if err != nil {
			t.Fatalf("hook %s was not seeded: %v", n, err)
		}
		if info.Mode().Perm()&0o111 == 0 {
			t.Errorf("hook %s is not executable: %v", n, info.Mode())
		}
		b, _ := os.ReadFile(p)
		if !strings.HasPrefix(string(b), "#!/usr/bin/env bash\n") {
			t.Errorf("hook %s has no bash shebang", n)
		}
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "hooks"))
	if len(entries) != len(hookNames) {
		t.Errorf("hooks/ holds %d files, want %d", len(entries), len(hookNames))
	}

	// The user edits one and clears its executable bit; another gets a
	// stricter mode. A second apply touches neither (DD-3).
	edited := filepath.Join(dir, "hooks", "pre-build")
	if err := os.WriteFile(edited, []byte("#!/bin/sh\necho mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(edited, 0o644); err != nil {
		t.Fatal(err)
	}
	strict := filepath.Join(dir, "hooks", "post-apply")
	if err := os.Chmod(strict, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(store, "test"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(edited)
	info, _ := os.Stat(edited)
	if string(b) != "#!/bin/sh\necho mine\n" || info.Mode().Perm() != 0o644 {
		t.Errorf("an edited hook was rewritten: %q %v", b, info.Mode())
	}
	if info, _ := os.Stat(strict); info.Mode().Perm() != 0o700 {
		t.Errorf("a hook's mode was reset: %v", info.Mode())
	}
}

// A seed is created when missing: deleting a hook gets it back, as for any
// other seed. The README says so.
func TestADeletedHookIsSeededAgain(t *testing.T) {
	store, dir := hookRepo(t, true)
	if _, err := Run(store, "test"); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "hooks", "pre-plan")
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(store, "test"); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(p); err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Errorf("a deleted hook was not seeded again, executable: %v %v", info, err)
	}
}
