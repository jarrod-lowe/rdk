package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/repofs"
)

func init() {
	pinned = []pin{{"example.com/a", "v1.55.1"}, {"example.com/b/c", "v0.73.0"}, {"example.com/d", "v1.48.0"}}
}

// The build program creates .rdk itself when it is missing, so its
// .gitignore must be exactly the one rdk writes.
func TestScratchGitignoreMatchesRepofs(t *testing.T) {
	root := t.TempDir()
	s, err := repofs.New(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Seed("rdk/x.yaml", []byte("x")); err != nil { // any call that makes the scratch dir
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(root, repofs.ScratchDir, ".gitignore"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != scratchGitignore {
		t.Errorf("repofs writes %q, build program writes %q", b, scratchGitignore)
	}
	if repofs.ScratchDir != ".rdk" {
		t.Errorf("repofs.ScratchDir = %q; the build program hardcodes .rdk", repofs.ScratchDir)
	}
}
