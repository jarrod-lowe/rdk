package main

import (
	"go/parser"
	"go/token"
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

// Every module the generated code imports directly must be pinned, or a
// user's go.mod could satisfy the check at a version nobody tested. The
// imports come from lambdaruntime's real source plus the events package the
// main.go and handler templates import; each is mapped to its module by
// longest prefix against rdk's own go.mod, so a missing pin is caught.
func TestEveryGeneratedImportIsPinned(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	f, err := modfile.Parse("go.mod", b, nil)
	if err != nil {
		t.Fatal(err)
	}
	imports := map[string]bool{"github.com/aws/aws-lambda-go/events": true}
	files, err := filepath.Glob(filepath.Join("..", "lambdaruntime", "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("glob: %v %v", files, err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range af.Imports {
			imports[strings.Trim(imp.Path.Value, `"`)] = true
		}
	}

	pinnedPaths := map[string]bool{}
	for _, p := range pinned {
		pinnedPaths[p.Path] = true
	}
	for imp := range imports {
		if !strings.Contains(strings.SplitN(imp, "/", 2)[0], ".") {
			continue // standard library
		}
		if strings.HasPrefix(imp, "github.com/jarrod-lowe/rdk/") {
			continue // the user's own module in the generated tree
		}
		best := ""
		for _, r := range f.Require {
			if (imp == r.Mod.Path || strings.HasPrefix(imp, r.Mod.Path+"/")) && len(r.Mod.Path) > len(best) {
				best = r.Mod.Path
			}
		}
		if best == "" {
			t.Errorf("%s: no module in rdk's go.mod provides it", imp)
		} else if !pinnedPaths[best] {
			t.Errorf("%s is imported by generated code (package %s) but not pinned", best, imp)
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
