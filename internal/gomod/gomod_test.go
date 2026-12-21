package gomod

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

func memWith(t *testing.T, content string) repofs.Store {
	t.Helper()
	m := repofs.NewMem()
	if err := m.Seed("go.mod", []byte(content)); err != nil {
		t.Fatal(err)
	}
	return m
}

func wantDiag(t *testing.T, err error, code string) *diag.Error {
	t.Helper()
	var d *diag.Error
	if !errors.As(err, &d) {
		t.Fatalf("error is not a diagnostic: %v", err)
	}
	if d.Code != code {
		t.Fatalf("code = %q, want %q", d.Code, code)
	}
	if d.File != "go.mod" {
		t.Errorf("file = %q, want go.mod", d.File)
	}
	return d
}

func TestModulePathReturnsTheModuleLine(t *testing.T) {
	got, err := ModulePath(memWith(t, "module github.com/acme/svc\n\ngo 1.24\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got != "github.com/acme/svc" {
		t.Errorf("path = %q", got)
	}
}

func TestModulePathMissing(t *testing.T) {
	_, err := ModulePath(repofs.NewMem())
	d := wantDiag(t, err, diag.CodeGoModMissing)
	if !strings.Contains(d.Hint, "rdk init --module <path>") || !strings.Contains(d.Hint, "go mod init <path>") {
		t.Errorf("hint = %q", d.Hint)
	}
}

func TestModulePathInvalid(t *testing.T) {
	for name, content := range map[string]string{
		"unparseable":    "module\n\tgo 1.24 (\n",
		"no module line": "go 1.24\n",
		"empty":          "",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ModulePath(memWith(t, content))
			d := wantDiag(t, err, diag.CodeGoModInvalid)
			if !strings.Contains(d.Hint, "rdk init --module <path>") || !strings.Contains(d.Hint, "go mod init <path>") {
				t.Errorf("hint = %q", d.Hint)
			}
		})
	}
}

func TestModulePathParseErrorIsTheCause(t *testing.T) {
	_, err := ModulePath(memWith(t, "module\n\tgo 1.24 (\n"))
	var d *diag.Error
	if !errors.As(err, &d) || d.Cause == nil {
		t.Fatalf("no cause on %v", err)
	}
}

// failingStore makes every ReadFile fail with err.
type failingStore struct {
	repofs.Store
	err error
}

func (s failingStore) ReadFile(string) ([]byte, error) { return nil, s.err }

// A permission failure must not be reported as "missing": the hint for that
// would send the reader to create a go.mod that already exists.
func TestModulePathUnreadableIsNotReportedAsMissing(t *testing.T) {
	_, err := ModulePath(failingStore{Store: repofs.NewMem(), err: fs.ErrPermission})
	d := wantDiag(t, err, diag.CodeReadFile)
	if !errors.Is(err, fs.ErrPermission) {
		t.Errorf("cause not preserved: %v", d)
	}
}

func TestModulePathValidatesTheImportPath(t *testing.T) {
	good := []string{"foo", "example.com/foo/v2", "github.com/acme/svc"}
	for _, p := range good {
		got, err := ModulePath(memWith(t, "module "+p+"\n"))
		if err != nil || got != p {
			t.Errorf("%q: got %q, %v", p, got, err)
		}
	}
	bad := []string{`"has space"`, `a/../b`, `-foo`, `"a\"b"`}
	for _, p := range bad {
		_, err := ModulePath(memWith(t, "module "+p+"\n"))
		d := wantDiag(t, err, diag.CodeGoModInvalid)
		if d.Cause == nil {
			t.Errorf("%s: no cause", p)
		}
	}
}

// Against the real store a directory named go.mod fails to read for a reason
// that is neither "missing" nor permissions.
func TestModulePathDirectoryIsAReadFileProblemWithAnAccurateHint(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "go.mod"), 0o755); err != nil {
		t.Fatal(err)
	}
	store, err := repofs.New(root)
	if err != nil {
		t.Fatal(err)
	}
	_, err = ModulePath(store)
	d := wantDiag(t, err, diag.CodeReadFile)
	if !strings.Contains(d.Hint, "not a directory") || !strings.Contains(d.Hint, "inside the repository") {
		t.Errorf("hint = %q", d.Hint)
	}
}
