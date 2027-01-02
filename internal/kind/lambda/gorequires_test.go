package lambda

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"

	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/testkit"
)

func init() { testkit.OwnModule() }

// ownVersions is what rdk's go.mod requires, read here again, without ownmod.
func ownVersions(t *testing.T) map[string]string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	f, err := modfile.Parse("go.mod", b, nil)
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]string{}
	for _, r := range f.Require {
		have[r.Mod.Path] = r.Mod.Version
	}
	return have
}

// What apply tells the user to get, what the build program that a project gets asks for,
// and what lambdaruntime was compiled and tested with here, are the same versions.
func TestTheVersionsForProjectsAreThoseOfRdksGoMod(t *testing.T) {
	own := ownVersions(t)
	requires := Kind{}.GoRequires()
	if len(requires) == 0 || len(Kind{}.LimitGoRequires(true)) == 0 {
		t.Fatal("no requirements")
	}
	for _, r := range append(Kind{}.LimitGoRequires(true), requires...) {
		if r.Version == "" || r.Version != own[r.Path] {
			t.Errorf("%s is asked for at %q, and rdk's go.mod requires %q", r.Path, r.Version, own[r.Path])
		}
	}

	f, err := parser.ParseFile(token.NewFileSet(), "versions.go", gen(t, "thumbnailer", user("A"), user("B")).shared["build/versions.go"], 0)
	if err != nil {
		t.Fatal(err)
	}
	var words []string
	ast.Inspect(f, func(n ast.Node) bool {
		if l, ok := n.(*ast.BasicLit); ok {
			s, _ := strconv.Unquote(l.Value)
			words = append(words, s)
		}
		return true
	})
	var want []string
	for _, r := range requires {
		want = append(want, r.Path, r.Version)
	}
	if strings.Join(words, " ") != strings.Join(want, " ") {
		t.Errorf("the build program asks for %v, want %v", words, want)
	}
}

// Every module the generated code imports directly must be asked for, or a
// user's go.mod could satisfy the check at a version nobody tested. The
// imports come from lambdaruntime's real source plus the events package the
// main.go and handler templates import; each is mapped to its module by
// longest prefix against rdk's own go.mod, so a missing one is caught.
func TestEveryGeneratedImportIsPinned(t *testing.T) {
	usual := Kind{}.GoRequires()
	checkPinned(t, usual, eventsImport, "lambdaruntime/*.go")
	// queues.go is only for a function that a queue calls, and that kind asks for the client of SQS.
	// secrets.go is the same for one that connects to a secret, and sending.go for one that sends to a queue.
	limits := append(Kind{}.LimitGoRequires(true), usual...)
	checkPinned(t, limits, "github.com/aws/aws-sdk-go-v2/aws", "lambdalimits/[^qs]*.go", "lambdalimits/launch/*.go")
	// Without rows.go, the rest needs no client of DynamoDB.
	checkPinned(t, append(Kind{}.LimitGoRequires(false), usual...), "github.com/aws/aws-sdk-go-v2/aws", "lambdalimits/[^qrs]*.go", "lambdalimits/launch/*.go")
}

func checkPinned(t *testing.T, requires []emit.GoRequire, inTemplates string, patterns ...string) {
	t.Helper()
	imports := map[string]bool{inTemplates: true}
	var files []string
	for _, p := range patterns {
		found, err := filepath.Glob(p)
		if err != nil || len(found) == 0 {
			t.Fatalf("glob: %v %v", found, err)
		}
		files = append(files, found...)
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

	asked := map[string]bool{}
	for _, r := range requires {
		asked[r.Path] = true
	}
	own := ownVersions(t)
	for imp := range imports {
		if first, _, _ := strings.Cut(imp, "/"); !strings.Contains(first, ".") {
			continue // standard library
		}
		if strings.HasPrefix(imp, "github.com/jarrod-lowe/rdk/") {
			continue // the user's own module in the generated tree
		}
		best := ""
		for module := range own {
			if (imp == module || strings.HasPrefix(imp, module+"/")) && len(module) > len(best) {
				best = module
			}
		}
		if best == "" {
			t.Errorf("%s: no module in rdk's go.mod provides it", imp)
		} else if !asked[best] {
			t.Errorf("%s is imported by generated code (package %s) but not asked for", best, imp)
		}
	}
}
