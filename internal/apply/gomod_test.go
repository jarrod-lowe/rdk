package apply

import (
	"errors"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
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

func TestGenerateContextMissingGoMod(t *testing.T) {
	_, err := generateContext(repofs.NewMem(), true)
	var d *diag.Error
	if !errors.As(err, &d) || d.Code != diag.CodeGoModMissing {
		t.Fatalf("err = %v, want go-mod-missing", err)
	}
}

func TestGenerateContextCarriesTheModulePath(t *testing.T) {
	m := repofs.NewMem()
	if err := m.Seed("go.mod", []byte("module github.com/acme/svc\n\ngo 1.24\n")); err != nil {
		t.Fatal(err)
	}
	gctx, err := generateContext(m, true)
	if err != nil {
		t.Fatal(err)
	}
	if gctx.ModulePath != "github.com/acme/svc" {
		t.Errorf("ModulePath = %q", gctx.ModulePath)
	}
}

func TestGenerateContextNotNeededNeverReads(t *testing.T) {
	rec := &readRecorder{Store: repofs.NewMem()}
	gctx, err := generateContext(rec, false)
	if err != nil || gctx.ModulePath != "" {
		t.Fatalf("got %+v, %v", gctx, err)
	}
	if len(rec.reads) != 0 {
		t.Errorf("reads = %v", rec.reads)
	}
}
