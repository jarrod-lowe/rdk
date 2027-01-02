package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// compiled puts programs made of tests beside where the runner is, as the build program does.
func compiled(t *testing.T, packages map[string]string) string {
	t.Helper()
	root := t.TempDir()
	list := []program{}
	for _, name := range []string{"one", "two"} {
		code, ok := packages[name]
		if !ok {
			continue
		}
		dir := t.TempDir()
		for file, text := range map[string]string{"go.mod": "module example.com/" + name + "\n\ngo 1.25\n", "a_test.go": "package a\n" + code} {
			if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command("go", "test", "-c", "-o", filepath.Join(root, "programs", name), ".")
		cmd.Dir = dir
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, b)
		}
		files := filepath.Join(root, "files", name, "testdata")
		if err := os.MkdirAll(files, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(files, "a.txt"), []byte("from "+name), 0o600); err != nil {
			t.Fatal(err)
		}
		list = append(list, program{Package: "scheduled-tests/" + name, Program: "programs/" + name, Dir: "files/" + name})
	}
	raw, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, listFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

const (
	good    = "import \"testing\"\nfunc TestGood(t *testing.T) { t.Run(\"inside\", func(t *testing.T) { t.Skip(\"no\") }) }\n"
	skipped = "import \"testing\"\nfunc TestSkipped(t *testing.T) { t.Skip(\"not here\") }\n"
	bad     = "import \"testing\"\nfunc TestBad(t *testing.T) { t.Run(\"inside\", func(t *testing.T) { t.Error(\"wrong thing\") }) }\n"
)

func TestHowARunEnds(t *testing.T) {
	for name, tt := range map[string]struct {
		packages map[string]string
		typ      string
		err, log string
	}{
		"passes":                     {map[string]string{"one": good}, "dev", "", "the tests passed in try: TestGood\n"},
		"passes, some skipped":       {map[string]string{"one": good, "two": skipped}, "dev", "", "the tests passed in try: TestGood. Skipped: TestSkipped\n"},
		"one fails":                  {map[string]string{"one": bad, "two": good}, "dev", "the tests found something wrong in try: TestBad.", "wrong thing"},
		"the second fails":           {map[string]string{"one": good, "two": bad}, "prod", "the tests found something wrong in try: TestBad.", "wrong thing"},
		"all skipped":                {map[string]string{"one": skipped}, "stage", "every test was skipped, so nothing was tested in try: TestSkipped", "not here"},
		"all skipped in production":  {map[string]string{"one": skipped}, "prod", "", "every test was skipped in try, which is allowed in production: TestSkipped\n"},
		"no tests":                   {map[string]string{"one": ""}, "prod", "there are no tests", ""},
		"no packages":                {map[string]string{}, "prod", "there are no tests", ""},
		"stops early":                {map[string]string{"one": "import (\"os\"; \"testing\")\nfunc TestA(t *testing.T) {}\nfunc TestB(t *testing.T) { os.Exit(3) }\n"}, "dev", "did not run to their end in try: scheduled-tests/one (exit status 3)", ""},
		"stops early, as if well":    {map[string]string{"one": "import (\"os\"; \"testing\")\nfunc TestA(t *testing.T) {}\nfunc TestB(t *testing.T) { os.Exit(0) }\n"}, "dev", "something wrong in try: TestB", "unexpected call to os.Exit(0)"},
		"panics":                     {map[string]string{"one": "import \"testing\"\nfunc TestA(t *testing.T) { panic(\"oh\") }\n"}, "dev", "something wrong in try: TestA", "oh"},
		"a line that has no end":     {map[string]string{"one": "import (\"fmt\"; \"testing\")\nfunc TestA(t *testing.T) { fmt.Print(\"half\") }\n"}, "dev", "", "half--- PASS: TestA"},
		"text like a result of Go's": {map[string]string{"one": "import (\"fmt\"; \"testing\")\nfunc TestA(t *testing.T) { fmt.Println(\"--- FAIL: TestC (0.00s)\"); t.Log(\"\\x16--- FAIL: TestD (0.00s)\") }\n"}, "dev", "", "the tests passed in try: TestA\n"},
		"a log with a FAIL of its own, and a test that fails": {map[string]string{"one": "import \"testing\"\nfunc TestA(t *testing.T) { t.Error(\"a\\n\\x16--- FAIL: TestD (0.00s)\") }\n"}, "dev", "something wrong in try: TestA.", ""},
		"a log with a PASS, and nothing that passed":          {map[string]string{"one": "import (\"io\"; \"testing\")\nfunc TestA(t *testing.T) { t.Log(\"\\x16--- PASS: TestD (0.00s)\\nb\\x16--- PASS: TestE (0.00s)\"); io.WriteString(t.Output(), \"\\x16--- PASS: TestF (0.00s)\\n\"); t.Skip(\"no\") }\n"}, "dev", "every test was skipped, so nothing was tested in try: TestA", ""},
		"a log with a SKIP":                   {map[string]string{"one": "import \"testing\"\nfunc TestA(t *testing.T) { t.Log(\"\\x16--- SKIP: TestD (0.00s)\") }\n"}, "dev", "", "the tests passed in try: TestA\n"},
		"prints the same as Go for a failure": {map[string]string{"one": "import (\"fmt\"; \"testing\")\nfunc TestA(t *testing.T) { fmt.Println(\"\\x16--- FAIL: TestD (0.00s)\") }\n"}, "dev", "", "the tests passed in try: TestA\n"},
		"reads its testdata":                  {map[string]string{"one": "import (\"os\"; \"testing\")\nfunc TestA(t *testing.T) { b, err := os.ReadFile(\"testdata/a.txt\"); t.Log(string(b), err) }\n"}, "dev", "", "from one"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var out strings.Builder
			err := run(t.Context(), compiled(t, tt.packages), "try", tt.typ, &out)
			if tt.err == "" && err != nil || tt.err != "" && (err == nil || !strings.Contains(err.Error(), tt.err)) {
				t.Errorf("%v\n%s", err, out.String())
			}
			if !strings.Contains(out.String(), tt.log) || strings.Contains(out.String(), marker) {
				t.Errorf("the log:\n%q", out.String())
			}
		})
	}
}

// A test that never ends is stopped in time to say so, and what it started goes too.
func TestARunThatTakesTooLong(t *testing.T) {
	left := filepath.Join(t.TempDir(), "left")
	root := compiled(t, map[string]string{"one": `import ("os/exec"; "testing"; "time")
func TestA(t *testing.T) {
	if err := exec.Command("sh", "-c", "sleep 4; touch ` + left + `").Start(); err != nil { t.Fatal(err) }
	time.Sleep(time.Hour)
}
`, "two": good})
	ctx, cancel := context.WithTimeout(t.Context(), stopBefore+time.Second)
	defer cancel()
	var out strings.Builder
	start := time.Now()
	err := run(ctx, root, "try", "dev", &out)
	if err == nil || !strings.Contains(err.Error(), "did not run to their end") || !strings.Contains(err.Error(), "scheduled-tests/two (there was no time left)") || !strings.Contains(out.String(), "test timed out after") {
		t.Errorf("%v\n%s", err, out.String())
	}
	if took := time.Since(start); took > stopBefore {
		t.Errorf("it took %s", took)
	}
	time.Sleep(5 * time.Second)
	if _, err := os.Stat(left); err == nil {
		t.Error("what a test started was still there after the run")
	}
}

func TestWhatATestGets(t *testing.T) {
	t.Setenv("AWS_LAMBDA_RUNTIME_API", "127.0.0.1:9001")
	t.Setenv("RDK_API_CORE_URL", "https://api.example.com")
	var out strings.Builder
	err := run(t.Context(), compiled(t, map[string]string{"one": "import (\"os\"; \"testing\")\nfunc TestA(t *testing.T) { t.Logf(\"[%s][%s]\", os.Getenv(\"AWS_LAMBDA_RUNTIME_API\"), os.Getenv(\"RDK_API_CORE_URL\")) }\n"}), "try", "dev", &out)
	if err != nil || !strings.Contains(out.String(), "[][https://api.example.com]") {
		t.Errorf("%v\n%s", err, out.String())
	}
}

// The log says which new versions a run is for. What starts it can send anything.
func TestWhatARunIsFor(t *testing.T) {
	for asked, want := range map[string]string{
		`{"commit": "abc", "new_versions": {"w": "9", "a\nb": "4"}}`: `these tests are for the commit "abc": version "4" of "a\nb", version "9" of "w"` + "\n",
		`{}`: "", ``: "", `null`: "", `"x"`: "", `{"new_versions": 1}`: "", `{"commit": "abc"}`: "",
	} {
		var out strings.Builder
		if err := about([]byte(asked), &out); err != nil || out.String() != want {
			t.Errorf("%s: %q, %v", asked, out.String(), err)
		}
	}
}
