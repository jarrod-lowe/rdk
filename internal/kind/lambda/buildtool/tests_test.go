package main

import (
	"bytes"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// withTests is a repository with real tests for the definition health, and a runner that does nothing.
func withTests(t *testing.T, more map[string]string) string {
	t.Helper()
	root := repo(t)
	files := map[string]string{
		"rdk-managed/scheduled-tests/health/calls.go":   "package health\n",
		"rdk-managed/testrunner/main.go":                "package main\n\nfunc main() {}\n",
		"scheduled-tests/health/a_test.go":              "package health_test\n\nimport \"testing\"\n\nfunc TestA(*testing.T) {}\n",
		"scheduled-tests/health/testdata/b.txt":         "b",
		"scheduled-tests/health/testdata/a/a.txt":       "a",
		"scheduled-tests/health/helpers/helpers.go":     "package helpers\n",
		"scheduled-tests/health/more/more_test.go":      "package more\n\nimport \"testing\"\n\nfunc TestMore(*testing.T) {}\n",
		"scheduled-tests/health/only/only_windows.go":   "package only\n",
		"scheduled-tests/health/only/x_windows_test.go": "package only\n\nimport \"testing\"\n\nfunc TestX(*testing.T) {}\n",
	}
	maps.Copy(files, more)
	for name, text := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if text == "" {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestTheTestsThatRunOnASchedule(t *testing.T) {
	var zips [][]byte
	for range 2 { // in another directory each time, which must make no difference
		root := withTests(t, nil)
		if err := buildTests(root, "health", goRunner{}); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(root, ".rdk", "build", "health.zip"))
		if err != nil {
			t.Fatal(err)
		}
		zips = append(zips, b)
	}
	if !bytes.Equal(zips[0], zips[1]) {
		t.Error("the same tests gave two different zips")
	}
	var names []string
	content := map[string]string{}
	for _, f := range readZip(t, zips[0]).File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		names, content[f.Name] = append(names, f.Name), string(b)
	}
	if want := []string{"bootstrap", "programs/0", "files/0/testdata/a/a.txt", "files/0/testdata/b.txt", "programs/1", "tests.json"}; !slices.Equal(names, want) {
		t.Errorf("the zip has %v", names)
	}
	if want := `[
  {
    "package": "scheduled-tests/health",
    "program": "programs/0",
    "dir": "files/0"
  },
  {
    "package": "scheduled-tests/health/more",
    "program": "programs/1",
    "dir": ""
  }
]
`; content["tests.json"] != want {
		t.Errorf("the list is %s", content["tests.json"])
	}
	for _, program := range []string{"bootstrap", "programs/0", "programs/1"} {
		if c := content[program]; !strings.HasPrefix(c, "\x7fELF\x02\x01") || c[18] != 183 { // EM_AARCH64
			t.Errorf("%s is no program for Linux on arm64", program)
		}
	}
}

func TestTestsThatCannotBeBuilt(t *testing.T) {
	for name, tt := range map[string]struct {
		files map[string]string
		also  func(root string) error
		says  string
	}{
		"no directory": {nil, func(root string) error { return os.RemoveAll(filepath.Join(root, "scheduled-tests")) },
			"there is no directory scheduled-tests/health: run rdk apply, and commit the tests that it writes"},
		"no tests": {map[string]string{"scheduled-tests/health/a_test.go": "", "scheduled-tests/health/more/more_test.go": ""}, nil,
			"there are no tests in scheduled-tests/health: write one, or remove the definition"},
		"does not compile": {map[string]string{"scheduled-tests/health/a_test.go": "package health_test\n\nvar a int = \"no\"\n"}, nil, "go test failed:"},
		"a link": {nil, func(root string) error {
			return os.Symlink("b.txt", filepath.Join(root, "scheduled-tests", "health", "testdata", "c.txt"))
		}, "c.txt is not a file, and only files can go to AWS"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := withTests(t, tt.files)
			if tt.also != nil {
				if err := tt.also(root); err != nil {
					t.Fatal(err)
				}
			}
			if err := buildTests(root, "health", goRunner{}); err == nil || !strings.Contains(err.Error(), tt.says) {
				t.Errorf("%v", err)
			}
			if _, err := os.Stat(filepath.Join(root, ".rdk", "build", "health.zip")); err == nil {
				t.Error("there is a zip")
			}
		})
	}
}

// The tests are built with the functions, or alone, and what fails is named.
func TestTheBuildHasTheTestsToo(t *testing.T) {
	root := withTests(t, map[string]string{"rdk-managed/lambda/api/main.go": "package main\n"})
	code, _, stderr := runIn(root, &fakeRunner{})
	// The pretend go lists no package.
	if code != 1 || !strings.Contains(stderr, "build: scheduled-tests health: there are no tests in scheduled-tests/health") {
		t.Errorf("%d: %s", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(root, ".rdk", "build", "api.zip")); err != nil {
		t.Error(err)
	}
}
