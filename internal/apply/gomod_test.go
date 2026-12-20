package apply

import (
	"errors"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/generate"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

func memRepo(t *testing.T) *repofs.Mem {
	t.Helper()
	m := repofs.NewMem()
	for name, body := range map[string]string{
		"rdk/config.yaml": "kind: config\nname: demo\n",
		"rdk/assets.yaml": "kind: s3-bucket\nname: assets\ndescription: Static assets\n",
	} {
		if err := m.Seed(name, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

// readRecorder notes every path read, so a test can prove go.mod was not.
type readRecorder struct {
	repofs.Store
	reads []string
}

func (r *readRecorder) ReadFile(name string) ([]byte, error) {
	r.reads = append(r.reads, name)
	return r.Store.ReadFile(name)
}

// forceNeedsGoModule makes the gate answer true, standing in for a kind that
// generates code until one is registered.
func forceNeedsGoModule(t *testing.T) {
	t.Helper()
	old := needsGoModule
	needsGoModule = func([]parse.Definition) bool { return true }
	t.Cleanup(func() { needsGoModule = old })
}

func TestRunNeverReadsGoModWhenNoKindGeneratesCode(t *testing.T) {
	rec := &readRecorder{Store: memRepo(t)}
	if _, err := Run(rec, "v"); err != nil {
		t.Fatalf("apply without a go.mod failed: %v", err)
	}
	for _, p := range rec.reads {
		if p == "go.mod" {
			t.Fatal("go.mod was read though no definition generates code")
		}
	}
}

func TestRunFailsWithoutGoModWhenCodeIsGenerated(t *testing.T) {
	forceNeedsGoModule(t)
	m := memRepo(t)
	_, err := Run(m, "v")
	var d *diag.Error
	if !errors.As(err, &d) || d.Code != diag.CodeGoModMissing {
		t.Fatalf("err = %v, want go-mod-missing", err)
	}
	if _, ok := m.Files()[ManagedDir+"/manifest.json"]; ok {
		t.Error("something was published despite the failure")
	}
}

func TestRunPassesTheModulePathToBuild(t *testing.T) {
	forceNeedsGoModule(t)
	var got generate.Context
	old := build
	build = func(defs []parse.Definition, ctx generate.Context) (*repofs.FileSet, error) {
		got = ctx
		return old(defs, ctx)
	}
	t.Cleanup(func() { build = old })

	m := memRepo(t)
	if err := m.Seed("go.mod", []byte("module github.com/acme/svc\n\ngo 1.24\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	if got.ModulePath != "github.com/acme/svc" {
		t.Errorf("Build saw ModulePath %q", got.ModulePath)
	}
}
