package apply

import (
	"errors"
	"io/fs"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

const goModFile = "module example.com/svc\n\ngo 1.25\n"

func seedAll(t *testing.T, m *repofs.Mem, files map[string]string) {
	t.Helper()
	for name, body := range files {
		if err := m.Seed(name, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
}

func orphanWarnings(res Result) []diag.Diagnostic {
	var out []diag.Diagnostic
	for _, w := range res.Warnings {
		if w.Code == diag.CodeOrphanedHandler {
			out = append(out, w)
		}
	}
	return out
}

func TestRunWarnsAboutAHandlerDirectoryWithNoDefinition(t *testing.T) {
	m := lambdaRepo(t, lambdaYAML, goModFile)
	seedAll(t, m, map[string]string{
		"handlers/old/handler.go":         "package old\n",
		"handlers/thumbnailer/handler.go": "package thumbnailer\n",
	})
	res, err := Run(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	ws := orphanWarnings(res)
	if len(ws) != 1 {
		t.Fatalf("orphan warnings = %+v", res.Warnings)
	}
	w := ws[0]
	if w.File != "handlers/old/" || !strings.Contains(w.Line(), "handlers/old/") {
		t.Errorf("warning does not name the directory: %+v", w)
	}
	if !strings.Contains(w.Hint, "delete it if you no longer need it; rdk never deletes your code") {
		t.Errorf("hint = %q", w.Hint)
	}
	if _, err := m.ReadFile("handlers/old/handler.go"); err != nil {
		t.Errorf("orphan was touched: %v", err)
	}
}

func TestRunIgnoresFilesAndHiddenAndUnderscoreDirsInHandlers(t *testing.T) {
	m := lambdaRepo(t, lambdaYAML, goModFile)
	seedAll(t, m, map[string]string{
		"handlers/README.md":        "x",
		"handlers/.cache/x":         "x",
		"handlers/_scratch/x":       "x",
		"handlers/thumbnailer/a.go": "package thumbnailer\n",
	})
	res, err := Run(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	if ws := orphanWarnings(res); len(ws) != 0 {
		t.Errorf("unexpected warnings: %+v", ws)
	}
}

func TestRunOnlyCountsLambdaKindAsOwningAHandlerDir(t *testing.T) {
	// "assets" is an s3-bucket: it owns no handler directory.
	m := lambdaRepo(t, lambdaYAML, goModFile)
	seedAll(t, m, map[string]string{
		"rdk/assets.yaml":      "kind: s3-bucket\nname: assets\ndescription: d\n",
		"handlers/assets/x.go": "package assets\n",
	})
	res, err := Run(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	if ws := orphanWarnings(res); len(ws) != 1 || ws[0].File != "handlers/assets/" {
		t.Errorf("warnings = %+v", ws)
	}
}

func TestRunOrphanWarningsAreSortedByName(t *testing.T) {
	m := lambdaRepo(t, lambdaYAML, goModFile)
	seedAll(t, m, map[string]string{
		"handlers/zeta/x.go":  "package zeta\n",
		"handlers/alpha/x.go": "package alpha\n",
		"handlers/mid/x.go":   "package mid\n",
	})
	res, err := Run(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, w := range orphanWarnings(res) {
		got = append(got, w.File)
	}
	if strings.Join(got, ",") != "handlers/alpha/,handlers/mid/,handlers/zeta/" {
		t.Errorf("order = %v", got)
	}
}

func TestRunWithNoHandlersDirectoryHasNoOrphanWarning(t *testing.T) {
	store, _ := setupRepo(t)
	res, err := Run(store, "v")
	if err != nil {
		t.Fatal(err)
	}
	if ws := orphanWarnings(res); len(ws) != 0 {
		t.Errorf("warnings = %+v", ws)
	}
}

// readDirErrStore fails ReadDir on one path with a non-"not exist" error.
type readDirErrStore struct {
	repofs.Store
	path string
}

func (s readDirErrStore) ReadDir(p string) ([]repofs.Entry, error) {
	if p == s.path {
		return nil, errors.New("boom: " + fs.ErrPermission.Error())
	}
	return s.Store.ReadDir(p)
}

func TestRunWarnsRatherThanFailsWhenHandlersCannotBeRead(t *testing.T) {
	m := lambdaRepo(t, lambdaYAML, goModFile)
	res, err := Run(readDirErrStore{m, "handlers"}, "v")
	if err != nil {
		t.Fatalf("an unreadable handlers/ must not fail a published apply: %v", err)
	}
	var found bool
	for _, w := range res.Warnings {
		if w.Code == diag.CodeHandlersUnreadable && w.File == "handlers" {
			found = true
		}
	}
	if !found {
		t.Errorf("warnings = %+v", res.Warnings)
	}
}

func TestRunEmitsNoOrphanWarningsWhenTheApplyFails(t *testing.T) {
	// Failure returns no Result at all; the check must not even run before
	// publish. A broken definition proves the early-return path.
	m := lambdaRepo(t, "kind: lambda\n", goModFile)
	seedAll(t, m, map[string]string{"handlers/old/x.go": "package old\n"})
	res, err := Run(m, "v")
	if err == nil || len(res.Warnings) != 0 {
		t.Errorf("res=%+v err=%v", res, err)
	}
}
