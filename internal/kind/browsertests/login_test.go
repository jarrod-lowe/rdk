package browsertests

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/testfile"
	"github.com/jarrod-lowe/rdk/internal/testkit"
)

func init() { testkit.OwnModule() }

// files takes what the kind gives a project's rdk-managed/, in a directory.
type files struct {
	emit.Emitter
	dir string
}

func (f files) Shared(name string, content []byte) error {
	file := filepath.Join(f.dir, name)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	return testfile.Write(file, content, 0o644)
}

// The program that gets a token is a module of its own in a project, with all that it needs and no
// more. go.sum has every package's hash, or this could not be built.
func TestTheLoginProgramIsAWholeModule(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := shareLogin(files{dir: dir}); err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(dir, LoginDir)
	before, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	run := func(goflags string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "go", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0", "GOFLAGS="+goflags)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	run("-mod=readonly", "build", "-o", filepath.Join(t.TempDir(), "x"), ".")
	run("", "mod", "tidy")
	after, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(string(before), string(after)); diff != "" {
		t.Errorf("go mod tidy changes go.mod, so loginDirect or loginIndirect is not right (-rdk's +tidy's):\n%s", diff)
	}
}
