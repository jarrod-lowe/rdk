package apply

import (
	"errors"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// Terraform keeps state in the working directory unless told otherwise, and
// the working directory is rdk-managed/terraform, which every apply replaces.
// The generated root points Terraform at .rdk/state, but state a person made
// before that, or by running a different configuration, must never be deleted
// silently: apply refuses until it is moved.
func TestApplyRefusesToReplaceStateInTheManagedDir(t *testing.T) {
	for _, path := range []string{
		"rdk-managed/terraform/terraform.tfstate",
		"rdk-managed/terraform/terraform.tfstate.backup",
		"rdk-managed/terraform/terraform.tfstate.d/dev/terraform.tfstate",
	} {
		t.Run(path, func(t *testing.T) {
			m := repoOf(t, map[string]string{"rdk/photos.yaml": photosYAML})
			if err := m.Seed(path, []byte("{}")); err != nil {
				t.Fatal(err)
			}
			_, err := Run(m, "v")
			wantCodes(t, err, diag.CodeStateInManagedDir)
			d := diagOf(t, err)
			if !strings.HasPrefix(path, d.File) || !strings.Contains(d.Hint, "mkdir -p .rdk/state") {
				t.Errorf("diagnostic = %+v", d)
			}
			if b, rerr := m.ReadFile(path); rerr != nil || string(b) != "{}" {
				t.Errorf("the state was touched: %q, %v", b, rerr)
			}
			if _, rerr := m.ReadFile("rdk-managed/terraform/main.tf.json"); rerr == nil {
				t.Error("apply published a tree beside the state")
			}
		})
	}
}

// The hint names exactly what exists, so it can be pasted.
func TestStateHintGivesTheMoveCommands(t *testing.T) {
	m := repoOf(t, map[string]string{"rdk/photos.yaml": photosYAML})
	for _, p := range []string{"terraform.tfstate", "terraform.tfstate.d/dev/terraform.tfstate"} {
		if err := m.Seed("rdk-managed/terraform/"+p, []byte("{}")); err != nil {
			t.Fatal(err)
		}
	}
	_, err := Run(m, "v")
	d := diagOf(t, err)
	for _, want := range []string{
		"mkdir -p .rdk/state",
		"mv rdk-managed/terraform/terraform.tfstate .rdk/state/default.tfstate",
		"mv rdk-managed/terraform/terraform.tfstate.d/* .rdk/state/",
	} {
		if !strings.Contains(d.Hint, want) {
			t.Errorf("hint lacks %q: %s", want, d.Hint)
		}
	}
}

func diagOf(t *testing.T, err error) diag.Diagnostic {
	t.Helper()
	var de *diag.Error
	if !errors.As(err, &de) {
		t.Fatalf("not a diagnostic: %v", err)
	}
	return de.Diagnostic
}

// Without state, and with Terraform's own working files, apply goes on.
func TestApplyIgnoresTerraformWorkingFiles(t *testing.T) {
	m := repoOf(t, map[string]string{"rdk/photos.yaml": photosYAML})
	if err := m.Seed("rdk-managed/terraform/.terraform.lock.hcl", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
}
