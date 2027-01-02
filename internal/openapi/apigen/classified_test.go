package apigen

import (
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const classifiedData = "testdata/classified/"

func classifiedFiles(t *testing.T) map[string]string {
	t.Helper()
	paths, err := filepath.Glob(classifiedData + "schemas/*.yaml")
	if err != nil || len(paths) == 0 {
		t.Fatal(paths, err)
	}
	schemas := map[string]string{}
	for _, p := range paths {
		schemas[filepath.Base(p)] = read(t, p)
	}
	files, err := withFiles(t, read(t, classifiedData+"api.yaml.txt"), "shop", schemas)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func read(t *testing.T, file string) string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

var aStruct = regexp.MustCompile(`(?ms)^type (\w+) struct \{\n.*?^\}\n`)

// The structs of the design's full example, as it has them.
func TestTheStructsOfTheFullExample(t *testing.T) {
	got := map[string]string{}
	types := classifiedFiles(t)["rdk-managed/schemas/types.go"]
	for _, m := range aStruct.FindAllStringSubmatch(types, -1) {
		got[m[1]] = m[0]
	}
	want, err := format.Source([]byte("package schemas\n\n" + read(t, classifiedData+"want.go.txt")))
	if err != nil {
		t.Fatal(err)
	}
	all := aStruct.FindAllStringSubmatch(string(want), -1)
	if len(all) != 6 {
		t.Errorf("the example has %d structs", len(all))
	}
	for _, m := range all {
		if got[m[1]] != m[0] {
			t.Errorf("got\n%swant\n%s", got[m[1]], m[0])
		}
	}
	// A list has no struct, and so no place for a tag.
	if want := "// Names: The names of apps\n//\n// It is the schema in schemas/names.yaml.\n//\n// Its data classification is internal.\ntype Names []string\n"; !strings.Contains(types, want) {
		t.Errorf("no\n%sin\n%s", want, types)
	}
}

// The code is built, looked at by go vet, and used.
func TestCodeUsesClassifiedSchemas(t *testing.T) {
	files := classifiedFiles(t)
	files["rdk-managed/schemas/literal_test.go"] = "package schemas\n\nvar _ = Address{struct{}{}, \"NZ\", nil}\n"
	files["use/use_test.go"] = read(t, classifiedData+"use_test.go.txt")
	files["handlers/shop/handler.go"] = "package shop\n\ntype Handler struct{}\n"
	dir := newModule(t, files)
	goRun(t, dir, "vet", "./...")
	goRun(t, dir, "test", "./use")
}

// Outside the package, go vet has something against a literal without the names of its fields, and Go itself does too once
// the schema has a classification.
func TestALiteralWithoutNames(t *testing.T) {
	const use = "package use\n\nimport \"example.com/m/rdk-managed/schemas\"\n\nvar A = "
	for name, tc := range map[string]struct{ literal, command, says string }{
		"no classification":                  {`schemas.Plain{"NZ", nil}`, "vet", "unkeyed fields"},
		"no classification, and only builds": {`schemas.Plain{"NZ", nil}`, "build", ""},
		"a classification":                   {`schemas.Address{struct{}{}, "NZ", nil}`, "build", "implicit assignment to unexported field _"},
		"a classification, with names":       {`schemas.Address{Country: "NZ"}`, "vet", ""},
	} {
		t.Run(name, func(t *testing.T) {
			files, err := withFiles(t, read(t, classifiedData+"api.yaml.txt"), "shop", map[string]string{
				"address.yaml": read(t, classifiedData+"schemas/address.yaml"), "order-placed.yaml": "description: A\ntype: string\n",
				"plain.yaml": strings.Replace(read(t, classifiedData+"schemas/address.yaml"), "x-rdk-data-classification: protected\n", "", 1)})
			if err != nil {
				t.Fatal(err)
			}
			files["use/use.go"] = use + tc.literal + "\n"
			cmd := exec.Command("go", tc.command, "./use")
			cmd.Dir = newModule(t, files)
			cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local")
			out, err := cmd.CombinedOutput()
			if (err != nil) != (tc.says != "") || !strings.Contains(string(out), tc.says) {
				t.Errorf("%v\n%s", err, out)
			}
		})
	}
}
