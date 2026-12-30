package apply

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// An app is not Go, so it needs no go.mod. Its files are the user's: the directory is made
// once, and a file that the user removed does not come back.
func TestATypeScriptAppIsMadeOnce(t *testing.T) {
	m := memRepo(t)
	rec := &readRecorder{Store: m}
	m.Files()["rdk/web.yaml"] = []byte("kind: typescript\nname: web\ndescription: d\n")
	orphans := func() []diag.Diagnostic {
		t.Helper()
		res, err := Run(rec, "v")
		if err != nil {
			t.Fatal(err)
		}
		return slices.DeleteFunc(res.Warnings, func(d diag.Diagnostic) bool { return d.Code != diag.CodeOrphanedTypeScript })
	}
	if ds := orphans(); len(ds) > 0 {
		t.Errorf("%+v", ds)
	}
	if !has(m, "typescript/web/src/app.ts") || !has(m, "typescript/web/.gitignore") || !has(m, "rdk-managed/typescript/pnpm-lock.yaml") {
		t.Fatal("the app or its settings are not there")
	}
	if slices.Contains(rec.reads, "go.mod") {
		t.Error("go.mod was read")
	}

	delete(m.Files(), "typescript/web/src/app.ts")
	m.Files()["typescript/web/src/main.ts"] = []byte("mine")
	if ds := orphans(); len(ds) > 0 || has(m, "typescript/web/src/app.ts") || fileText(t, m, "typescript/web/src/main.ts") != "mine" {
		t.Errorf("rdk changed the user's app: %+v", ds)
	}

	// Another name is another app, and rdk says that the first has no definition.
	m.Files()["rdk/web.yaml"] = []byte("kind: typescript\nname: site\ndescription: d\n")
	ds := orphans()
	if len(ds) != 1 || ds[0].File != "typescript/web/" || !strings.Contains(ds[0].Summary, `no kind: typescript definition is named "web"`) || !has(m, "typescript/web/src/main.ts") || !has(m, "typescript/site/src/app.ts") {
		t.Errorf("%+v", ds)
	}
}

func TestPackagesThatMayBeNewNeedAReason(t *testing.T) {
	for entry, code := range map[string]string{
		"{package: react@19.2.9, reason: r}": "", "{package: react@19.2.9}": diag.CodeMissingField,
		"{package: react@latest, reason: r}": diag.CodeFieldBadFormat, "react@19.2.9": diag.CodeFieldNotObject,
	} {
		m := memRepo(t)
		m.Files()["rdk/web.yaml"] = []byte("kind: typescript\nname: web\ndescription: d\nnew_packages: [" + entry + "]\n")
		_, err := Run(m, "v")
		var d *diag.Error
		got := ""
		if errors.As(err, &d) {
			got = d.Code
		}
		if got != code || (err != nil) != (code != "") {
			t.Errorf("%s: %v, want %q", entry, err, code)
		}
	}
}
