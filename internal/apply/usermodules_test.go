package apply

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

const rawText = "kind: terraform\nname: nightly\ndescription: Nightly report\n"

func rawRepo(t *testing.T, rest string, extra map[string]string) *repofs.Mem {
	t.Helper()
	files := map[string]string{"rdk/nightly.yaml": rawText + rest, "rdk/photos.yaml": photosYAML, "rdk/dev.yaml": devYAML}
	maps.Copy(files, extra)
	return repoOf(t, files)
}

// diskRepo is a repository on disk with a raw definition, for what Mem cannot
// show: links and empty directories.
func diskRepo(t *testing.T) (repofs.Store, string) {
	t.Helper()
	root := t.TempDir()
	for name, text := range map[string]string{"config.yaml": "kind: config\nname: demo\n", "nightly.yaml": rawText} {
		if err := os.MkdirAll(filepath.Join(root, "rdk"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "rdk", name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	store, err := repofs.New(root)
	if err != nil {
		t.Fatal(err)
	}
	return store, root
}

func moduleFiles(m *repofs.Mem) map[string]string {
	out := map[string]string{}
	for p, b := range m.Files() {
		if strings.HasPrefix(p, "terraform/") {
			out[p] = string(b)
		}
	}
	return out
}

func TestRunSeedsAModuleOnce(t *testing.T) {
	m := rawRepo(t, "", nil)
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(moduleFiles(m))); !slices.Equal(got, []string{"terraform/nightly/main.tf", "terraform/nightly/outputs.tf", "terraform/nightly/variables.tf"}) {
		t.Fatalf("seeded %v", got)
	}
	manifest, err := m.ReadFile("rdk-managed/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(manifest), "terraform/nightly") {
		t.Error("the manifest claims the user's module")
	}

	// Edited, one file deleted, one added, and the definition changed: rdk
	// touches none of it.
	m.Files()["terraform/nightly/main.tf"] = []byte("# mine\n")
	delete(m.Files(), "terraform/nightly/outputs.tf")
	m.Files()["terraform/nightly/extra/x.tf"] = []byte("# also mine\n")
	m.Files()["rdk/nightly.yaml"] = []byte(rawText + "inputs:\n  days: { value: 1 }\n")
	want := moduleFiles(m)
	if _, err := Run(m, "v"); err != nil {
		t.Fatal(err)
	}
	if got := moduleFiles(m); !maps.Equal(got, want) {
		t.Errorf("the module changed: %v, want %v", got, want)
	}

	// Its definition is removed: the code stays, and the user is told.
	delete(m.Files(), "rdk/nightly.yaml")
	res, err := Run(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	if got := moduleFiles(m); !maps.Equal(got, want) {
		t.Errorf("removing the definition changed the module: %v", got)
	}
	if got := warningsOf(res, diag.CodeOrphanedModule); !slices.Equal(got, []string{"terraform/nightly/"}) {
		t.Errorf("orphans = %v", got)
	}
}

func warningsOf(res Result, code string) []string {
	var out []string
	for _, w := range res.Warnings {
		if w.Code == code {
			out = append(out, w.File)
		}
	}
	return out
}

func TestOnlyAModuleWrittenForRdkIsAnOrphan(t *testing.T) {
	ours := "\n  variable  \"rdk\" {\n}\n"
	m := repoOf(t, map[string]string{
		"rdk/photos.yaml":                 photosYAML,
		"terraform/old/variables.tf":      ours,
		"terraform/unquoted/variables.tf": "variable rdk {}\n",
		"terraform/network/main.tf":       "variable \"region\" {}\n# variable \"rdk\" {\n",
		"terraform/main.tf":               ours,
		"terraform/_drafts/main.tf":       ours,
		"terraform/.hidden/main.tf":       ours,
		"terraform/nested/deep/main.tf":   ours,
	})
	res, err := Run(m, "v")
	if err != nil {
		t.Fatal(err)
	}
	if got := warningsOf(res, diag.CodeOrphanedModule); !slices.Equal(got, []string{"terraform/old/", "terraform/unquoted/"}) {
		t.Errorf("orphans = %v", got)
	}
}

func TestUnreadableModulesAreAWarning(t *testing.T) {
	m := repoOf(t, map[string]string{"rdk/photos.yaml": photosYAML, "terraform/old/main.tf": "x"})
	for _, dir := range []string{"terraform", "terraform/old"} {
		res, err := Run(readDirErrStore{m, dir}, "v")
		if err != nil {
			t.Fatalf("%s: %v", dir, err)
		}
		if got := warningsOf(res, diag.CodeModulesUnreadable); !slices.Equal(got, []string{dir}) {
			t.Errorf("%s: warnings = %v", dir, got)
		}
	}
}

func TestRunRefusesAModuleDirectoryItCannotUse(t *testing.T) {
	outside := t.TempDir()
	for name, tc := range map[string]struct {
		make func(root string) error
		want string // the file the diagnostic names
	}{
		"terraform is a file":                       {func(r string) error { return os.WriteFile(filepath.Join(r, "terraform"), nil, 0o644) }, "terraform"},
		"terraform is a link out of the repository": {func(r string) error { return os.Symlink(outside, filepath.Join(r, "terraform")) }, "terraform"},
		"terraform is a link inside it": {func(r string) error {
			return errors.Join(os.Mkdir(filepath.Join(r, "tf"), 0o755), os.Symlink("tf", filepath.Join(r, "terraform")))
		}, "terraform"},
		"the module is a link": {func(r string) error {
			return errors.Join(os.Mkdir(filepath.Join(r, "terraform"), 0o755), os.Symlink(outside, filepath.Join(r, "terraform", "nightly")))
		}, "terraform/nightly"},
		"the module is a link to nothing": {func(r string) error {
			return errors.Join(os.Mkdir(filepath.Join(r, "terraform"), 0o755), os.Symlink("gone", filepath.Join(r, "terraform", "nightly")))
		}, "terraform/nightly"},
		"the module is a file": {func(r string) error {
			return errors.Join(os.Mkdir(filepath.Join(r, "terraform"), 0o755), os.WriteFile(filepath.Join(r, "terraform", "nightly"), nil, 0o644))
		}, "terraform/nightly"},
		"the module is empty": {func(r string) error { return os.MkdirAll(filepath.Join(r, "terraform", "nightly"), 0o755) }, "terraform/nightly"},
		"the module has no Terraform": {func(r string) error {
			return errors.Join(os.MkdirAll(filepath.Join(r, "terraform", "nightly", "sub.tf"), 0o755),
				os.WriteFile(filepath.Join(r, "terraform", "nightly", "README.md"), nil, 0o644), os.WriteFile(filepath.Join(r, "terraform", "nightly", ".x.tf"), nil, 0o644))
		}, "terraform/nightly"},
	} {
		t.Run(name, func(t *testing.T) {
			store, root := diskRepo(t)
			if err := tc.make(root); err != nil {
				t.Fatal(err)
			}
			_, err := Run(store, "v")
			wantCodes(t, err, diag.CodeModuleDirUnusable)
			var d *diag.Error
			if errors.As(err, &d); d.File != tc.want {
				t.Errorf("file = %q, want %q", d.File, tc.want)
			}
			if _, err := os.Lstat(filepath.Join(root, ManagedDir)); !os.IsNotExist(err) {
				t.Error("something was generated")
			}
			if entries, _ := os.ReadDir(outside); len(entries) != 0 {
				t.Errorf("wrote outside the repository: %v", entries)
			}
		})
	}
}

// With no raw definition a terraform/ of any sort is not rdk's business.
func TestRunIgnoresTerraformWithoutARawDefinition(t *testing.T) {
	store, root := diskRepo(t)
	if err := errors.Join(os.Remove(filepath.Join(root, "rdk", "nightly.yaml")), os.Symlink(t.TempDir(), filepath.Join(root, "terraform"))); err != nil {
		t.Fatal(err)
	}
	res, err := Run(store, "v")
	if err != nil {
		t.Fatal(err)
	}
	if got := append(warningsOf(res, diag.CodeOrphanedModule), warningsOf(res, diag.CodeModulesUnreadable)...); len(got) != 0 {
		t.Errorf("warnings = %v", got)
	}
}

// What the design leaves for later, or leaves out, is an error that names the
// field and never something that is silently ignored.
func TestRunRefusesWhatARawDefinitionMayNotSay(t *testing.T) {
	conn := func(settings string) string {
		return "outputs:\n  rule_arn: { description: The rule }\nconnections:\n  fn: [{ " + settings + " }]\n"
	}
	good := "profile: invoke, service: events.amazonaws.com, source: rule_arn"
	for name, tc := range map[string]struct {
		rest  string
		code  string
		field string
	}{
		"permissions":               {"permissions: [sqs]\n", diag.CodePermissionBadStatement, "permissions[0]"},
		"access offered":            {"access: { read: { description: d } }\n", diag.CodeNotSupportedYet, "access"},
		"access":                    {conn(good + ", access: [read]"), diag.CodeNotSupportedYet, "connections.fn[0].access"},
		"poll as it will be":        {conn("profile: poll, access: consume, source: queue_arn"), diag.CodeNotSupportedYet, "connections.fn[0].access"},
		"access on a bucket":        {"connections:\n  photos: [{ access: [read] }]\n", diag.CodeUnknownField, "connections.photos[0].access"},
		"poll":                      {conn("profile: poll, service: events.amazonaws.com, source: rule_arn"), diag.CodeNotSupportedYet, "connections.fn[0].profile"},
		"description on connection": {conn(good + ", description: x"), diag.CodeUnknownField, "connections.fn[0].description"},
		"no profile":                {conn("service: events.amazonaws.com, source: rule_arn"), diag.CodeMissingField, "connections.fn[0].profile"},
		"an undeclared output":      {conn("profile: invoke, service: events.amazonaws.com, source: other_arn"), diag.CodeReferenceOutputUnknown, "connections.fn[0].source"},
		"an account as the service": {conn("profile: invoke, service: \"123456789012\", source: rule_arn"), diag.CodeFieldBadFormat, "connections.fn[0].service"},
		"an expression as source":   {conn("profile: invoke, service: events.amazonaws.com, source: \"a/${x}\""), diag.CodeTemplateSyntax, "connections.fn[0].source"},
		"a list as a value":         {"inputs:\n  x: { value: [1] }\n", diag.CodeFieldNotScalar, "inputs.x.value"},
		"a template as a value":     {"inputs:\n  x: { value: \"${file(1)}\" }\n", diag.CodeTemplateSyntax, "inputs.x.value"},
		"an expression as a ref":    {"inputs:\n  x: { ref: \"photos.name}${path.module\" }\n", diag.CodeTemplateSyntax, "inputs.x.ref"},
		"a ref to a data source":    {"inputs:\n  x: { ref: data.aws_region.current }\n", diag.CodeFieldBadFormat, "inputs.x.ref"},
		"a ref to nothing":          {"inputs:\n  x: { ref: photo.name }\n", diag.CodeReferenceResourceUnknown, "inputs.x.ref"},
		"a ref to no output":        {"inputs:\n  x: { ref: photos.id }\n", diag.CodeReferenceOutputUnknown, "inputs.x.ref"},
		"a ref to an environment":   {"inputs:\n  x: { ref: dev.name }\n", diag.CodeReferenceOutputUnknown, "inputs.x.ref"},
		"a ref to itself":           {"inputs:\n  x: { ref: nightly.y }\n", diag.CodeReferenceSelf, "inputs.x.ref"},
		"a bad input name":          {"inputs:\n  \"x\\\" {\": { value: 1 }\n", diag.CodeFieldBadFormat, ""},
		"a bad output name":         {"outputs:\n  \"../x\": { description: d }\n", diag.CodeFieldBadFormat, ""},
		"an output undescribed":     {"outputs:\n  x: {}\n", diag.CodeMissingField, "outputs.x.description"},
	} {
		t.Run(name, func(t *testing.T) {
			m := rawRepo(t, tc.rest, map[string]string{"rdk/fn.yaml": lambdaYAMLNamed("fn"), "go.mod": goModText})
			_, err := Run(m, "v")
			wantCodes(t, err, tc.code)
			var d *diag.Error
			if errors.As(err, &d); tc.field != "" && d.Field != tc.field {
				t.Errorf("field = %q, want %q", d.Field, tc.field)
			}
			if len(moduleFiles(m)) != 0 {
				t.Error("a module was seeded")
			}
		})
	}
}

// A definition's name is its module's directory, so it must not climb.
func TestRunRefusesANameThatIsAPath(t *testing.T) {
	for _, name := range []string{"../x", "a/b", "..", ".", "/etc", "a\\b"} {
		m := repoOf(t, map[string]string{"rdk/x.yaml": "kind: terraform\nname: \"" + strings.ReplaceAll(name, `\`, `\\`) + "\"\ndescription: d\n"})
		if _, err := Run(m, "v"); err == nil {
			t.Errorf("%q: accepted", name)
		}
	}
}
