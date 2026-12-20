package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"

	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// The pinned versions are what lambdaruntime was compiled and tested against
// in rdk's own module, so they must be rdk's own go.mod versions, exactly.
func TestPinnedVersionsMatchRdksGoMod(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	f, err := modfile.Parse("go.mod", b, nil)
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]string{}
	for _, r := range f.Require {
		if !r.Indirect {
			have[r.Mod.Path] = r.Mod.Version
		}
	}
	for _, p := range pinned {
		if have[p.Path] != p.Version {
			t.Errorf("%s pinned at %q, rdk's go.mod requires %q", p.Path, p.Version, have[p.Path])
		}
	}
}

// Every module lambdaruntime imports directly must be pinned, or a user's
// go.mod could satisfy the tidy check at a version nobody tested.
func TestEveryRuntimeImportIsPinned(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "lambdaruntime", "lambdaruntime.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pinned {
		if !strings.Contains(string(src), `"`+p.Path) {
			t.Errorf("%s is pinned but lambdaruntime does not import it", p.Path)
		}
	}
	// The module paths lambdaruntime imports from, packages mapped to modules.
	for _, mod := range []string{
		"github.com/aws/aws-lambda-go",
		"go.opentelemetry.io/contrib/instrumentation/github.com/aws/aws-lambda-go/otellambda",
		"go.opentelemetry.io/contrib/instrumentation/github.com/aws/aws-lambda-go/otellambda/xrayconfig",
		"go.opentelemetry.io/contrib/propagators/aws",
		"go.opentelemetry.io/otel",
		"go.opentelemetry.io/otel/trace",
	} {
		found := false
		for _, p := range pinned {
			found = found || p.Path == mod
		}
		if !found {
			t.Errorf("%s is imported by lambdaruntime but not pinned", mod)
		}
	}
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
