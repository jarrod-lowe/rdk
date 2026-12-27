package apply

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/repofs"
)

const dependabotLambda = `kind: lambda
name: worker
description: Does work.
input: { aws: S3Event }
output: { type: Result }
`

// dependabotRepo applies a project with files, and returns its .github/dependabot.yml, or
// "" if there is none.
func dependabotRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	store, err := repofs.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	files["rdk/config.yaml"] = pipelineConfig
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 { // the second finds its own file there
		if _, err := Run(store, "test"); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile(filepath.Join(dir, ".github", "dependabot.yml"))
	return string(b)
}

func TestDependabotIsSeededForAProjectWithGo(t *testing.T) {
	if got := dependabotRepo(t, map[string]string{"go.mod": "module example.com/x\n", "rdk/w.yaml": dependabotLambda}); got == "" {
		t.Error("no .github/dependabot.yml")
	}
	if got := dependabotRepo(t, map[string]string{"rdk/dev.yaml": pipelineDev}); got != "" {
		t.Errorf("a project without Go has one:\n%s", got)
	}
}

func TestDependabotOfTheUserIsLeftAlone(t *testing.T) {
	const mine = "version: 2\nupdates: []\n"
	if got := dependabotRepo(t, map[string]string{"go.mod": "module example.com/x\n", "rdk/w.yaml": dependabotLambda, ".github/dependabot.yml": mine}); got != mine {
		t.Errorf("it is now:\n%s", got)
	}
	// Dependabot reads either name, and .yml first, so a second file would hide the user's.
	if got := dependabotRepo(t, map[string]string{"go.mod": "module example.com/x\n", "rdk/w.yaml": dependabotLambda, ".github/dependabot.yaml": mine}); got != "" {
		t.Errorf("a .yml hides the user's .yaml:\n%s", got)
	}
}
