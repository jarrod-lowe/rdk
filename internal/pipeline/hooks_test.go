package pipeline

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/testfile"
)

func TestHooksAreTheSixNoOpScripts(t *testing.T) {
	t.Parallel()
	hooks := Hooks()
	var names []string
	for _, h := range hooks {
		names = append(names, h.Name)
		c := string(h.Content)
		if !strings.HasPrefix(c, "#!/usr/bin/env bash\n") || !strings.Contains(c, "\nset -euo pipefail\n") {
			t.Errorf("%s: want a bash script with set -euo pipefail", h.Name)
		}
		if !strings.HasSuffix(c, "\nexit 0\n") {
			t.Errorf("%s: a seeded hook must do nothing, ending in exit 0", h.Name)
		}
		if h.Path() != "hooks/"+h.Name {
			t.Errorf("%s: path = %s", h.Name, h.Path())
		}
		for _, want := range []string{"non-zero exit", "Working directory: the repository root"} {
			if !strings.Contains(c, want) {
				t.Errorf("%s: comments do not mention %q", h.Name, want)
			}
		}
		if plan := h.Name == "pre-plan" || h.Name == "pre-apply" || h.Name == "post-apply"; plan {
			for _, v := range []string{"RDK_ENVIRONMENT ", "RDK_ENVIRONMENT_TYPE", "RDK_ACCOUNT", "RDK_REGION"} {
				if !strings.Contains(c, v) {
					t.Errorf("%s: does not document %s", h.Name, v)
				}
			}
		} else {
			if !strings.Contains(c, "none of the") || !strings.Contains(c, "no AWS credentials") {
				t.Errorf("%s: does not say that it has no environment variables or credentials", h.Name)
			}
			for _, v := range []string{"RDK_ENVIRONMENT ", "RDK_ENVIRONMENT_TYPE", "RDK_ACCOUNT", "RDK_REGION"} {
				if strings.Contains(c, v) {
					t.Errorf("%s: names %s, which it does not get", h.Name, v)
				}
			}
		}
	}
	if want := "check pre-build post-build pre-plan pre-apply post-apply"; strings.Join(names, " ") != want {
		t.Errorf("hooks = %v, want %s", names, want)
	}
	for _, want := range []string{"read-only", "what is stored in the account", "nor call a Lambda function"} {
		if c := string(hooks[3].Content); !strings.Contains(c, want) {
			t.Errorf("pre-plan does not say what the plan role can do: no %q", want)
		}
	}
	for _, h := range hooks {
		if strings.Contains(string(h.Content), "ReadOnlyAccess") {
			t.Errorf("%s names ReadOnlyAccess, which no role has", h.Name)
		}
	}
	for _, want := range []string{"laptop", "rdk-managed/pipeline/code-checks.sh", "Linux and macOS", "before anything is deployed", "change no files"} {
		if c := string(hooks[0].Content); !strings.Contains(c, want) {
			t.Errorf("check does not say %q:\n%s", want, c)
		}
	}
	for _, h := range hooks[4:] {
		for _, want := range []string{"the apply role", "tagged for", "nothing else", "what is stored in the account", "Nor can it call a Lambda function"} {
			if !strings.Contains(string(h.Content), want) {
				t.Errorf("%s does not say what the apply role can do: no %q", h.Name, want)
			}
		}
		if strings.Contains(string(h.Content), "administrator") {
			t.Errorf("%s promises administrator access, which the apply role does not have", h.Name)
		}
	}
}

func TestHooksPassShellcheck(t *testing.T) {
	t.Parallel()
	sc, err := exec.LookPath("shellcheck")
	if err != nil {
		t.Log("shellcheck is not installed; CI installs it")
		return
	}
	dir := t.TempDir()
	var files []string
	for _, h := range Hooks() {
		f := filepath.Join(dir, h.Name)
		if err := testfile.Write(f, h.Content, 0o755); err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	if out, err := exec.Command(sc, append([]string{"-s", "bash"}, files...)...).CombinedOutput(); err != nil {
		t.Errorf("shellcheck: %v\n%s", err, out)
	}
}

// The hooks are what run-hook.sh runs: they exit 0 and so never fail a job
// until edited.
func TestSeededHooksRunAndSucceed(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, h := range Hooks() {
		f := filepath.Join(dir, h.Name)
		if err := testfile.Write(f, h.Content, 0o755); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(f).CombinedOutput(); err != nil || len(out) != 0 {
			t.Errorf("%s: %v %q", h.Name, err, out)
		}
	}
}
