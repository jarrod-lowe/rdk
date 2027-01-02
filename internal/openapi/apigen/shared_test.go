package apigen

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/openapi"
)

func schemasIn(t *testing.T, dir string) *openapi.Document {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no schemas in %s: %v", dir, err)
	}
	var files []openapi.SchemaFile
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, openapi.SchemaFile{Path: "schemas/" + filepath.Base(p), Raw: raw})
	}
	doc, err := openapi.ReadSchemas(files)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// The code is built, and used as a project uses it.
func TestSharedSchemasAreUsed(t *testing.T) {
	files, err := Schemas(schemasIn(t, "testdata/shared/schemas"), SharedPackage, "schemas")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name string, content []byte) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range files {
		write("schemas/"+f.Name, f.Content)
	}
	use, err := os.ReadFile("testdata/shared/use_test.go.txt")
	if err != nil {
		t.Fatal(err)
	}
	write("use/use_test.go", use)
	write("go.mod", []byte("module example.com/app\n\ngo 1.26\n"))
	for _, args := range [][]string{{"vet", "./..."}, {"test", "./use"}} {
		cmd := exec.Command("go", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GOFLAGS=", "GOWORK=off")
		if out, err := cmd.CombinedOutput(); err != nil {
			for _, f := range files {
				t.Logf("%s:\n%s", f.Name, f.Content)
			}
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
}

func readShared(t *testing.T, files map[string]string) *openapi.Document {
	t.Helper()
	var in []openapi.SchemaFile
	for name, text := range files {
		in = append(in, openapi.SchemaFile{Path: "schemas/" + name + ".yaml", Raw: []byte("description: A thing\n" + text)})
	}
	doc, err := openapi.ReadSchemas(in)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestSharedSchemasRefused(t *testing.T) {
	const object = "type: object\nproperties:\n"
	for name, tc := range map[string]struct {
		files map[string]string
		says  string
	}{
		"two of one name":    {map[string]string{"a-1b": "type: string", "a1b": "type: string"}, "the type A1b"},
		"rdk's own name":     {map[string]string{"optional": "type: string"}, "one that rdk makes"},
		"a function's name":  {map[string]string{"order": "type: string", "new-order": "type: string"}, "schemas/new-order.yaml"},
		"two fields":         {map[string]string{"a": object + "  b-c: {type: string}\n  bC: {type: string}"}, "the name becomes BC"},
		"no end":             {map[string]string{"a": object + "  b: {$ref: a.yaml}\nrequired: [b]"}, "without end"},
		"a default":          {map[string]string{"a": object + "  b: {type: string, maxLength: 1, default: two}"}, "does not fit its own schema"},
		"a name for its use": {map[string]string{"a": object + "  b: {const: x}", "a-b": "type: string"}, "schemas/a"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Schemas(readShared(t, tc.files), SharedPackage, "schemas")
			if err == nil || !strings.Contains(err.Error(), tc.says) || !strings.HasPrefix(err.Error(), "schemas/") {
				t.Errorf("want an error with %q and a file, got %v", tc.says, err)
			}
		})
	}
}

// Code for schemas that need neither has no Optional, and no function for fixed values.
func TestSharedSchemasHaveOnlyWhatTheyNeed(t *testing.T) {
	files, err := Schemas(readShared(t, map[string]string{"a": "type: string"}), SharedPackage, "schemas")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || strings.Contains(string(files[0].Content), "func fixed") {
		t.Errorf("%d files:\n%s", len(files), files[0].Content)
	}
}

func TestChecks(t *testing.T) {
	checks, err := Checks(schemasIn(t, "testdata/shared/schemas"))
	if err != nil {
		t.Fatal(err)
	}
	if err := checks["plain"].Validate(map[string]any{"zero": 0, "empty": ""}); err != nil {
		t.Error(err)
	}
	if checks["plain"].Validate(map[string]any{"zero": 1, "empty": ""}) == nil {
		t.Error("another value passes")
	}
	if checks["part"].Validate(map[string]any{"sort": "part", "inner": map[string]any{}}) == nil {
		t.Error("a schema that another one uses is not checked")
	}
}
