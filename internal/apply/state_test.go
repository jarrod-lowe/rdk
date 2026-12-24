package apply

import (
	"errors"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// Terraform keeps state in the working directory unless told otherwise, and
// the working directory is rdk-managed/terraform, which every apply replaces.
// The generated root uses the S3 backend, but state a person made by running
// Terraform with another backend in the directory must never be deleted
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
			if !strings.HasPrefix(path, d.File) || strings.Contains(d.Hint, ".rdk/state") || !strings.Contains(d.Hint, "outside "+ManagedDir) {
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

// The hint names where state belongs now, and never the retired local
// directory.
func TestStateHintPointsAtTheRemoteBackend(t *testing.T) {
	m := repoOf(t, map[string]string{"rdk/photos.yaml": photosYAML})
	if err := m.Seed("rdk-managed/terraform/terraform.tfstate", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	_, err := Run(m, "v")
	d := diagOf(t, err)
	for _, want := range []string{"outside rdk-managed/", "S3 backend"} {
		if !strings.Contains(d.Hint, want) {
			t.Errorf("hint lacks %q: %s", want, d.Hint)
		}
	}
	if strings.Contains(d.Hint+d.Summary, ".rdk/state") {
		t.Errorf("diagnostic still names .rdk/state: %+v", d)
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

// Without state, and with Terraform's own working files, apply goes on. A lock
// file someone changed (terraform init -upgrade) is put back to rdk's.
func TestApplyIgnoresTerraformWorkingFiles(t *testing.T) {
	m := repoOf(t, map[string]string{"rdk/photos.yaml": photosYAML})
	if err := m.Seed("rdk-managed/terraform/.terraform.lock.hcl", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	lock, err := m.ReadFile("rdk-managed/terraform/.terraform.lock.hcl")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(lock), "registry.terraform.io/hashicorp/aws") {
		t.Errorf("the lock file is not rdk's: %q", lock)
	}
}
