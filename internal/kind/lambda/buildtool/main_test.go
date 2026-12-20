package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// fakeRunner records every go invocation and answers from canned results, so
// the build program's logic is tested without compiling anything.
type fakeRunner struct {
	calls [][]string
	envs  [][]string
	// tidyOut and tidyErr are what `go mod tidy -diff` answers.
	tidyOut string
	tidyErr error
	// buildErr maps a lambda package path suffix to a failure.
	buildErr map[string]error
}

func (f *fakeRunner) Run(env []string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	f.envs = append(f.envs, env)
	switch {
	case len(args) >= 2 && args[0] == "mod" && args[1] == "tidy":
		return []byte(f.tidyOut), f.tidyErr
	case len(args) > 0 && args[0] == "build":
		target := args[len(args)-1]
		for suffix, err := range f.buildErr {
			if strings.HasSuffix(target, suffix) {
				return []byte("compile output for " + suffix + "\n"), err
			}
		}
		for i, a := range args {
			if a == "-o" {
				if err := os.WriteFile(args[i+1], []byte("ELF for "+target), 0o755); err != nil {
					return nil, err
				}
			}
		}
	}
	return nil, nil
}

func goModWith(versions map[string]string) string {
	var b strings.Builder
	b.WriteString("module example.com/p\n\ngo 1.26\n\nrequire (\n")
	for _, p := range pinned {
		v := p.Version
		if o, ok := versions[p.Path]; ok {
			v = o
		}
		b.WriteString("\t" + p.Path + " " + v + "\n")
	}
	b.WriteString(")\n")
	return b.String()
}

// repo makes a repo root holding a go.mod and one directory per named Lambda.
func repo(t *testing.T, gomod string, lambdas ...string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte(gomod), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, l := range lambdas {
		if err := os.MkdirAll(filepath.Join(root, "rdk-managed", "lambda", l), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func runIn(root string, r Runner, args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	code := run(args, &out, &errb, r, root)
	return code, out.String(), errb.String()
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v1.2.3", "v1.2.3", 0},
		{"v1.2.4", "v1.2.3", 1},
		{"v1.2.3", "v1.3.0", -1},
		{"v1.10.0", "v1.9.9", 1},
		{"v2.0.0", "v1.99.99", 1},
		{"v0.73.0", "v0.9.0", 1},
		{"v1.0.0-rc.1", "v1.0.0", -1},
		{"v1.0.0", "v1.0.0-rc.1", 1},
		{"v1.0.0-alpha", "v1.0.0-alpha.1", -1},
		{"v1.0.0-alpha.1", "v1.0.0-alpha.beta", -1},
		{"v1.0.0-rc.2", "v1.0.0-rc.10", -1},
		{"v1.0.0-1", "v1.0.0-alpha", -1},
		{"v1.0.0+incompatible", "v1.0.0", 0},
		{"v0.0.0-20240101000000-abcdefabcdef", "v0.0.0", -1},
	}
	for _, c := range cases {
		got, err := compareVersions(c.a, c.b)
		if err != nil {
			t.Errorf("compareVersions(%q, %q): %v", c.a, c.b, err)
			continue
		}
		if got != c.want {
			t.Errorf("compareVersions(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
		if back, _ := compareVersions(c.b, c.a); back != -c.want {
			t.Errorf("compareVersions(%q, %q) = %d, want %d (antisymmetry)", c.b, c.a, back, -c.want)
		}
	}
	for _, bad := range []string{"", "1.2.3", "v1.2", "v1.x.3", "latest"} {
		if _, err := compareVersions(bad, "v1.0.0"); err == nil {
			t.Errorf("compareVersions(%q, ...) accepted a malformed version", bad)
		}
	}
}

func TestParseRequires(t *testing.T) {
	gomod := `module example.com/p

go 1.26

require example.com/single v1.0.0

require (
	example.com/a v1.2.3
	example.com/b v0.4.5 // indirect
	// example.com/commented v9.9.9
)

replace example.com/a => ../a
`
	want := map[string]string{
		"example.com/single": "v1.0.0",
		"example.com/a":      "v1.2.3",
		"example.com/b":      "v0.4.5",
	}
	if got := parseRequires([]byte(gomod)); !reflect.DeepEqual(got, want) {
		t.Errorf("parseRequires = %v, want %v", got, want)
	}
}

func readZip(t *testing.T, b []byte) *zip.Reader {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	return zr
}

func TestZipIsMinimalAndReproducible(t *testing.T) {
	payload := bytes.Repeat([]byte("bootstrap bytes "), 500)
	var a, b bytes.Buffer
	if err := writeZip(&a, payload); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond) // nothing may depend on the wall clock
	if err := writeZip(&b, payload); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Error("zipping the same bytes twice gave different archives")
	}

	zr := readZip(t, a.Bytes())
	if len(zr.File) != 1 {
		t.Fatalf("zip has %d entries, want 1", len(zr.File))
	}
	f := zr.File[0]
	if f.Name != "bootstrap" {
		t.Errorf("entry name = %q, want bootstrap", f.Name)
	}
	if got := f.Mode().Perm(); got != 0o755 {
		t.Errorf("entry mode = %o, want 755", got)
	}
	if f.Method != zip.Deflate {
		t.Errorf("entry method = %d, want Deflate", f.Method)
	}
	if want := time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC); !f.Modified.Equal(want) {
		t.Errorf("entry modified = %v, want %v", f.Modified, want)
	}
	// The DOS fields are what readers without the extended-timestamp extra
	// field see: they must say 1980-01-01 00:00 too.
	if f.ModifiedDate != 1<<5|1 || f.ModifiedTime != 0 {
		t.Errorf("DOS date/time = %#x/%#x, want 1980-01-01 00:00", f.ModifiedDate, f.ModifiedTime)
	}
	rc, err := f.Open()
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(rc)
	if !bytes.Equal(got, payload) {
		t.Error("zip content does not round-trip")
	}
}

func TestBuildsEachLambdaInOrder(t *testing.T) {
	root := repo(t, goModWith(nil), "zeta", "alpha")
	// A stray file in the directory is not a Lambda.
	if err := os.WriteFile(filepath.Join(root, "rdk-managed", "lambda", "README"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOFLAGS", "-tags=custom")
	f := &fakeRunner{}
	code, _, stderr := runIn(root, f)
	if code != 0 {
		t.Fatalf("exit = %d, stderr: %s", code, stderr)
	}

	if len(f.calls) != 3 {
		t.Fatalf("go ran %d times, want 3 (tidy, alpha, zeta): %v", len(f.calls), f.calls)
	}
	if want := []string{"mod", "tidy", "-diff"}; !reflect.DeepEqual(f.calls[0], want) {
		t.Errorf("first call = %v, want %v", f.calls[0], want)
	}
	for i, name := range []string{"alpha", "zeta"} {
		got := append([]string{}, f.calls[i+1]...)
		if len(got) != 9 || got[6] != "-o" || filepath.Base(got[7]) != "bootstrap" {
			t.Fatalf("build argv = %q", got)
		}
		tmp := filepath.Dir(got[7])
		got[7] = "<tmp>/bootstrap"
		want := []string{"build", "-trimpath", "-buildvcs=false", "-tags", "lambda.norpc", "-ldflags=-s -w -buildid=", "-o", "<tmp>/bootstrap", "./rdk-managed/lambda/" + name}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("build argv = %q, want %q", got, want)
		}
		if _, err := os.Stat(tmp); err == nil {
			t.Errorf("temporary build dir %s was not removed", tmp)
		}

		env := f.envs[i+1]
		last := func(key string) string {
			v := ""
			for _, e := range env {
				if strings.HasPrefix(e, key+"=") {
					v = strings.TrimPrefix(e, key+"=")
				}
			}
			return v
		}
		for k, v := range map[string]string{"GOOS": "linux", "GOARCH": "arm64", "CGO_ENABLED": "0"} {
			if last(k) != v {
				t.Errorf("env %s = %q, want %q", k, last(k), v)
			}
		}
		// go.mod must never be edited by a build, whatever the user's GOFLAGS
		// say; their other flags survive.
		if fl := last("GOFLAGS"); fl != "-tags=custom -mod=readonly" {
			t.Errorf("GOFLAGS = %q, want the user's flags then -mod=readonly", fl)
		}

		zb, err := os.ReadFile(filepath.Join(root, ".rdk", "build", name+".zip"))
		if err != nil {
			t.Fatal(err)
		}
		zr := readZip(t, zb)
		if len(zr.File) != 1 || zr.File[0].Name != "bootstrap" {
			t.Errorf("%s.zip entries = %v", name, zr.File)
		}
	}

	// The scratch dir is created self-ignoring, and no temp files are left.
	gi, err := os.ReadFile(filepath.Join(root, ".rdk", ".gitignore"))
	if err != nil || string(gi) != scratchGitignore {
		t.Errorf(".rdk/.gitignore = %q, %v", gi, err)
	}
	ents, _ := os.ReadDir(filepath.Join(root, ".rdk", "build"))
	if len(ents) != 2 {
		t.Errorf(".rdk/build holds %d entries, want exactly the two zips", len(ents))
	}
}

func TestUntidyModuleStopsTheBuild(t *testing.T) {
	root := repo(t, goModWith(nil), "alpha")
	f := &fakeRunner{tidyOut: "--- go.mod\n+++ go.mod.tidy\n+\trequire x v1\n", tidyErr: errors.New("exit status 1")}
	code, _, stderr := runIn(root, f)
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if len(f.calls) != 1 {
		t.Errorf("go ran %d times, want only the tidy check: %v", len(f.calls), f.calls)
	}
	if _, err := os.Stat(filepath.Join(root, ".rdk", "build")); err == nil {
		t.Error("a build directory was created although nothing was built")
	}
	if !strings.Contains(stderr, "+\trequire x v1") {
		t.Errorf("the diff is missing from the message:\n%s", stderr)
	}
	var gets []string
	for _, p := range pinned {
		gets = append(gets, p.Path+"@"+p.Version)
	}
	if !strings.Contains(stderr, "go get "+strings.Join(gets, " ")) {
		t.Errorf("message lacks the exact go get command for every pinned dependency:\n%s", stderr)
	}
	if i, j := strings.Index(stderr, "go get "), strings.LastIndex(stderr, "go mod tidy"); j < i || i < 0 {
		t.Errorf("remedy must be go get, then go mod tidy:\n%s", stderr)
	}
}

func TestTidyThatCannotRunStopsTheBuildToo(t *testing.T) {
	root := repo(t, goModWith(nil), "alpha")
	f := &fakeRunner{tidyErr: errors.New("exec: go: not found")}
	code, _, stderr := runIn(root, f)
	if code != 1 || len(f.calls) != 1 {
		t.Fatalf("exit = %d with %d calls, want 1 and only the tidy check", code, len(f.calls))
	}
	if !strings.Contains(stderr, "not found") {
		t.Errorf("the underlying error is lost:\n%s", stderr)
	}
}

func TestTooOldDependencyIsNamed(t *testing.T) {
	old := pinned[0]
	root := repo(t, goModWith(map[string]string{old.Path: "v0.0.1"}), "alpha")
	f := &fakeRunner{}
	code, _, stderr := runIn(root, f)
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if len(f.calls) != 1 {
		t.Errorf("go ran %d times, want only the tidy check", len(f.calls))
	}
	for _, want := range []string{old.Path, "v0.0.1", old.Version} {
		if !strings.Contains(stderr, want) {
			t.Errorf("message lacks %q:\n%s", want, stderr)
		}
	}
}

func TestNewerDependencyIsAccepted(t *testing.T) {
	root := repo(t, goModWith(map[string]string{pinned[0].Path: "v99.0.0"}), "alpha")
	if code, _, stderr := runIn(root, &fakeRunner{}); code != 0 {
		t.Fatalf("exit = %d: %s", code, stderr)
	}
}

func TestMissingDependencyIsNamed(t *testing.T) {
	root := repo(t, "module example.com/p\n\ngo 1.26\n", "alpha")
	code, _, stderr := runIn(root, &fakeRunner{})
	if code != 1 || !strings.Contains(stderr, pinned[0].Path) {
		t.Fatalf("exit = %d, stderr: %s", code, stderr)
	}
}

func TestBuildFailureNamesTheLambda(t *testing.T) {
	root := repo(t, goModWith(nil), "alpha", "zeta")
	f := &fakeRunner{buildErr: map[string]error{"alpha": errors.New("exit status 1")}}
	code, _, stderr := runIn(root, f)
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	first := strings.SplitN(stderr, "\n", 2)[0]
	if !strings.Contains(first, "alpha") || !strings.Contains(first, "exit status 1") {
		t.Errorf("first line does not name the Lambda and the failure: %q", first)
	}
	if !strings.Contains(stderr, "compile output for alpha") {
		t.Errorf("the go build output is lost:\n%s", stderr)
	}
	if _, err := os.Stat(filepath.Join(root, ".rdk", "build", "alpha.zip")); err == nil {
		t.Error("a zip was written for the Lambda that failed to build")
	}
}

func TestFailedBuildLeavesTheOldZip(t *testing.T) {
	root := repo(t, goModWith(nil), "alpha")
	zp := filepath.Join(root, ".rdk", "build", "alpha.zip")
	if err := os.MkdirAll(filepath.Dir(zp), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(zp, []byte("previous"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &fakeRunner{buildErr: map[string]error{"alpha": errors.New("exit status 1")}}
	if code, _, _ := runIn(root, f); code != 1 {
		t.Fatalf("exit = %d", code)
	}
	if b, _ := os.ReadFile(zp); string(b) != "previous" {
		t.Errorf("the previous zip was disturbed: %q", b)
	}
}

func TestNoLambdasIsNotAnError(t *testing.T) {
	root := repo(t, goModWith(nil))
	f := &fakeRunner{}
	code, stdout, _ := runIn(root, f)
	if code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}
	if len(f.calls) != 0 {
		t.Errorf("go ran with nothing to build: %v", f.calls)
	}
	if !strings.Contains(stdout, "no Lambdas") {
		t.Errorf("stdout does not say there was nothing to build: %q", stdout)
	}
}

func TestArgumentsAreRejected(t *testing.T) {
	root := repo(t, goModWith(nil), "alpha")
	f := &fakeRunner{}
	code, _, stderr := runIn(root, f, "--oops")
	if code != 2 || len(f.calls) != 0 || !strings.Contains(stderr, "usage") {
		t.Errorf("exit = %d, calls = %d, stderr = %q", code, len(f.calls), stderr)
	}
}
