package apply

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

const (
	pipelineConfig = "kind: config\nname: acme\nrepository: Acme-Org/acme\nrepository_id: \"1508062318\"\nrepository_owner_id: \"41766555\"\n"
	pipelineDev    = "kind: environment\nname: dev\ndescription: Development\ntype: development\naccount: \"111111111111\"\nregion: ap-southeast-2\n"
)

func TestWorkflowIsOnTheAllowListWithItsDoorAndHistory(t *testing.T) {
	o := defaultOutside()
	if d := o.door(".github/workflows/rdk.yml"); !strings.Contains(d, "hooks") {
		t.Errorf("the workflow's door = %q, want the hooks", d)
	}
	if !slices.Contains(everWrittenOutside, ".github/workflows/rdk.yml") {
		t.Error("the workflow is not in everWrittenOutside, so a later rdk could not delete it")
	}
}

// The workflow follows the environments: written with the first one, removed
// as stale when the last goes, by DD-14's machinery.
func TestWorkflowIsWrittenWithEnvironmentsAndRemovedWithoutThem(t *testing.T) {
	dir := t.TempDir()
	store, err := repofs.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	put := func(name, content string) {
		t.Helper()
		p := filepath.Join(dir, "rdk", name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	wf := filepath.Join(dir, ".github", "workflows", "rdk.yml")

	put("config.yaml", pipelineConfig)
	res, err := Run(store, "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wf); err == nil || len(res.Outside) != 0 {
		t.Errorf("a workflow was written with no environment (%v)", res.Outside)
	}

	put("dev.yaml", pipelineDev)
	res, err = Run(store, "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wf); err != nil {
		t.Fatalf("no workflow with an environment: %v", err)
	}
	if len(res.Outside) != 1 || !strings.Contains(res.Outside[0].Summary, "wrote .github/workflows/rdk.yml (outside rdk-managed/)") {
		t.Errorf("apply was not loud about the workflow: %v", res.Outside)
	}
	if info, err := os.Stat(filepath.Join(dir, "rdk-managed", "pipeline", "plan.sh")); err != nil || info.Mode()&0o111 == 0 {
		t.Errorf("plan.sh is not executable: %v %v", info, err)
	}

	if err := os.WriteFile(wf, []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = Run(store, "test")
	var de *diag.Error
	if !errors.As(err, &de) || de.Code != diag.CodeOutsideFileEdited || !strings.Contains(de.Hint, "the hooks in hooks/ (DD-10)") {
		t.Errorf("editing the workflow was not refused with its door: %v", err)
	}
	if err := os.Remove(wf); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(store, "test"); err != nil {
		t.Fatalf("a deleted workflow is not regenerated: %v", err)
	}

	if err := os.Remove(filepath.Join(dir, "rdk", "dev.yaml")); err != nil {
		t.Fatal(err)
	}
	res, err = Run(store, "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wf); err == nil {
		t.Error("the workflow survived the last environment")
	}
	if len(res.Outside) != 1 || !strings.Contains(res.Outside[0].Summary, "removed .github/workflows/rdk.yml") {
		t.Errorf("removal was not reported: %v", res.Outside)
	}
}
