package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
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
	dirs  []string

	// gomod is what `go env GOMOD` answers; runIn defaults it to root/go.mod.
	gomod    string
	noModule bool
	// tidyOut and tidyErr are what `go mod tidy -diff` answers.
	tidyOut string
	tidyErr error
	// versions overrides what `go list -m` reports per module; "" means the
	// module is not in the build list. replaces reports a replace directive.
	versions map[string]string
	replaces map[string]replaceInfo
	listErr  error
	// buildErr maps a lambda package path suffix to a failure.
	buildErr map[string]error
}

func (f *fakeRunner) Run(dir string, env []string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	f.envs = append(f.envs, env)
	f.dirs = append(f.dirs, dir)
	switch {
	case args[0] == "env":
		if f.noModule {
			return []byte("\n"), nil
		}
		return []byte(f.gomod + "\n"), nil
	case len(args) >= 2 && args[0] == "mod" && args[1] == "tidy":
		return []byte(f.tidyOut), f.tidyErr
	case args[0] == "list":
		var out []byte
		for _, path := range args[4:] {
			m := listedModule{Path: path}
			v, over := f.versions[path]
			if !over {
				for _, p := range pinned {
					if p.Path == path {
						v = p.Version
					}
				}
			}
			if v == "" {
				m.Error = &struct{ Err string }{"module not a known dependency"}
			}
			m.Version = v
			if r, ok := f.replaces[path]; ok {
				r := r
				m.Replace = &r
			}
			b, _ := json.MarshalIndent(m, "", "\t")
			out = append(out, b...)
			out = append(out, '\n')
		}
		return out, f.listErr
	case args[0] == "build":
		target := args[len(args)-1]
		for suffix, err := range f.buildErr {
			if strings.HasSuffix(target, suffix) {
				return nil, err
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

// repo makes a module root holding a go.mod, an rdk-managed/ and one
// directory per named Lambda.
func repo(t *testing.T, lambdas ...string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/p\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "rdk-managed"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, l := range lambdas {
		if err := os.MkdirAll(filepath.Join(root, "rdk-managed", "lambda", l), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func runIn(root string, f *fakeRunner, args ...string) (int, string, string) {
	if f.gomod == "" {
		f.gomod = filepath.Join(root, "go.mod")
	}
	var out, errb bytes.Buffer
	code := run(args, &out, &errb, f)
	return code, out.String(), errb.String()
}

// lastEnv is the effective value of an environment variable: the last entry.
func lastEnv(env []string, key string) string {
	v := ""
	for _, e := range env {
		if strings.HasPrefix(e, key+"=") {
			v = strings.TrimPrefix(e, key+"=")
		}
	}
	return v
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
	if err := writeZip(&a, zipped{"bootstrap", payload}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond) // nothing may depend on the wall clock
	if err := writeZip(&b, zipped{"bootstrap", payload}); err != nil {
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
	root := repo(t, "zeta", "alpha")
	// A stray file in the directory is not a Lambda.
	if err := os.WriteFile(filepath.Join(root, "rdk-managed", "lambda", "README"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	f := &fakeRunner{}
	code, _, stderr := runIn(root, f)
	if code != 0 {
		t.Fatalf("exit = %d, stderr: %s", code, stderr)
	}

	if len(f.calls) != 5 {
		t.Fatalf("go ran %d times, want 5 (env, tidy, list, alpha, zeta): %v", len(f.calls), f.calls)
	}
	if want := []string{"env", "GOMOD"}; !reflect.DeepEqual(f.calls[0], want) {
		t.Errorf("first call = %v, want %v", f.calls[0], want)
	}
	if want := []string{"mod", "tidy", "-diff"}; !reflect.DeepEqual(f.calls[1], want) {
		t.Errorf("second call = %v, want %v", f.calls[1], want)
	}
	if f.calls[2][0] != "list" {
		t.Errorf("third call = %v, want go list", f.calls[2])
	}
	for i, d := range f.dirs[1:] {
		if d != root {
			t.Errorf("call %v ran in %q, want the module root %q", f.calls[i+1], d, root)
		}
	}
	// Every call sees the same pinned module graph and toolchain settings.
	for i, env := range f.envs {
		for k, v := range map[string]string{"GOWORK": "off", "GOFLAGS": "-mod=readonly"} {
			if lastEnv(env, k) != v {
				t.Errorf("call %v: %s = %q, want %q", f.calls[i], k, lastEnv(env, k), v)
			}
		}
	}
	for i, name := range []string{"alpha", "zeta"} {
		got := append([]string{}, f.calls[i+3]...)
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
		env := f.envs[i+3]
		for k, v := range map[string]string{
			"GOOS": "linux", "GOARCH": "arm64", "CGO_ENABLED": "0",
			"GOARM64": "v8.0", "GOEXPERIMENT": "", "GOFIPS140": "off",
		} {
			if lastEnv(env, k) != v {
				t.Errorf("env %s = %q, want %q", k, lastEnv(env, k), v)
			}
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

// A function with limits is started by the launcher, which takes its credentials away.
func TestAFunctionWithLimitsHasALauncher(t *testing.T) {
	root := repo(t, "limited", "plain")
	for _, dir := range []string{"rdk-managed/lambda/limited/limits", "rdk-managed/launcher"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(dir)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var zips [2][]byte
	for i := range zips {
		f := &fakeRunner{}
		if code, out, stderr := runIn(root, f); code != 0 || strings.Contains(out, "launcher") {
			t.Fatalf("exit = %d: %s%s", code, out, stderr)
		}
		for name, want := range map[string]string{
			"limited": "bootstrap: ELF for ./rdk-managed/launcher, function: ELF for ./rdk-managed/lambda/limited, ",
			"plain":   "bootstrap: ELF for ./rdk-managed/lambda/plain, ",
		} {
			b, err := os.ReadFile(filepath.Join(root, ".rdk", "build", name+".zip"))
			if err != nil {
				t.Fatal(err)
			}
			if name == "limited" {
				zips[i] = b
			}
			got := ""
			for _, e := range readZip(t, b).File {
				rc, err := e.Open()
				if err != nil {
					t.Fatal(err)
				}
				content, _ := io.ReadAll(rc)
				got += e.Name + ": " + string(content) + ", "
				if e.Mode().Perm() != 0o755 || e.ModifiedDate != 1<<5|1 || e.ModifiedTime != 0 {
					t.Errorf("%s in %s.zip has the mode %v and the time %v", e.Name, name, e.Mode(), e.Modified)
				}
			}
			if got != want {
				t.Errorf("%s.zip has %s; want %s", name, got, want)
			}
		}
		// The launcher gets the same environment and flags.
		for j, c := range f.calls {
			if c[0] == "build" && (lastEnv(f.envs[j], "GOARCH") != "arm64" || c[1] != "-trimpath" || c[5] != "-ldflags=-s -w -buildid=") {
				t.Errorf("%v is built otherwise", c)
			}
		}
	}
	if !bytes.Equal(zips[0], zips[1]) {
		t.Error("two builds gave different zips")
	}

	f := &fakeRunner{buildErr: map[string]error{"/launcher": errors.New("no launcher")}}
	if err := os.Remove(filepath.Join(root, ".rdk", "build", "limited.zip")); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runIn(root, f); code != 1 || !strings.Contains(stderr, "limited") || !strings.Contains(stderr, "no launcher") {
		t.Errorf("exit = %d: %s", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(root, ".rdk", "build", "limited.zip")); err == nil {
		t.Error("there is a zip without the launcher")
	}
}

// The user's environment must not change the binary: their GOARM64, GOFLAGS
// and so on are overridden, not appended to.
func TestUserEnvironmentCannotChangeTheBuild(t *testing.T) {
	t.Setenv("GOFLAGS", "-race -mod=mod")
	t.Setenv("GOARM64", "v9.0")
	t.Setenv("GOEXPERIMENT", "nogreenteagc")
	t.Setenv("GOFIPS140", "latest")
	t.Setenv("GOWORK", "/elsewhere/go.work")
	t.Setenv("GOARCH", "amd64")
	root := repo(t, "alpha")
	f := &fakeRunner{}
	if code, _, stderr := runIn(root, f); code != 0 {
		t.Fatalf("exit = %d: %s", code, stderr)
	}
	if len(f.envs) == 0 {
		t.Fatal("go never ran")
	}
	for i, env := range f.envs {
		for k, v := range map[string]string{
			"GOFLAGS": "-mod=readonly", "GOARM64": "v8.0", "GOEXPERIMENT": "",
			"GOFIPS140": "off", "GOWORK": "off",
		} {
			if lastEnv(env, k) != v {
				t.Errorf("call %v: %s = %q, want %q", f.calls[i], k, lastEnv(env, k), v)
			}
		}
	}
	if got := lastEnv(f.envs[len(f.envs)-1], "GOARCH"); got != "arm64" {
		t.Errorf("GOARCH = %q, want arm64", got)
	}
}

func TestOutsideAModuleIsAnError(t *testing.T) {
	for name, f := range map[string]*fakeRunner{
		"no go.mod":  {noModule: true},
		"/dev/null":  {gomod: os.DevNull},
		"go missing": nil,
	} {
		t.Run(name, func(t *testing.T) {
			root := repo(t, "alpha")
			var fr Runner = f
			var out, errb bytes.Buffer
			var code int
			if f == nil {
				fr = &failingRunner{errors.New("exec: go: not found")}
			}
			code = run(nil, &out, &errb, fr)
			_ = root
			if code != 1 {
				t.Fatalf("exit = %d, want 1", code)
			}
			if !strings.Contains(errb.String(), "not inside a Go module") && f != nil {
				t.Errorf("stderr = %q", errb.String())
			}
			if f == nil && !strings.Contains(errb.String(), "not found") {
				t.Errorf("stderr lacks the underlying error: %q", errb.String())
			}
			if f != nil && len(f.calls) != 1 {
				t.Errorf("go ran %d times, want only the GOMOD lookup", len(f.calls))
			}
		})
	}
}

type failingRunner struct{ err error }

func (r *failingRunner) Run(string, []string, ...string) ([]byte, error) { return nil, r.err }

// Silently building nothing would let CI go on to deploy stale zips.
func TestMissingRdkManagedIsAnError(t *testing.T) {
	root := repo(t)
	if err := os.Remove(filepath.Join(root, "rdk-managed")); err != nil {
		t.Fatal(err)
	}
	f := &fakeRunner{}
	code, _, stderr := runIn(root, f)
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(stderr, "no rdk-managed/ at "+root) || !strings.Contains(stderr, "rdk apply") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestHiddenAndUnderscoreDirsAreNotLambdas(t *testing.T) {
	root := repo(t, "alpha", ".git", "_scratch")
	f := &fakeRunner{}
	if code, _, stderr := runIn(root, f); code != 0 {
		t.Fatalf("exit = %d: %s", code, stderr)
	}
	builds := 0
	for _, c := range f.calls {
		if c[0] == "build" {
			builds++
			if !strings.HasSuffix(c[len(c)-1], "/alpha") {
				t.Errorf("built %v", c)
			}
		}
	}
	if builds != 1 {
		t.Errorf("built %d Lambdas, want 1", builds)
	}
}

func TestUntidyModuleStopsTheBuild(t *testing.T) {
	root := repo(t, "alpha")
	f := &fakeRunner{
		tidyOut: "diff current/go.mod tidy/go.mod\n--- current/go.mod\n+++ tidy/go.mod\n+\trequire x v1\n\ndiff current/go.sum tidy/go.sum\n--- current/go.sum\n+++ tidy/go.sum\n+SUMLINE x v1 h1:abc\n",
		tidyErr: errors.New("exit status 1"),
	}
	code, _, stderr := runIn(root, f)
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	for _, c := range f.calls {
		if c[0] == "build" || c[0] == "list" {
			t.Errorf("go ran %v after a failed tidy check", c)
		}
	}
	if _, err := os.Stat(filepath.Join(root, ".rdk", "build")); err == nil {
		t.Error("a build directory was created although nothing was built")
	}
	if !strings.Contains(stderr, "+\trequire x v1") {
		t.Errorf("the go.mod diff is missing from the message:\n%s", stderr)
	}
	if strings.Contains(stderr, "SUMLINE") {
		t.Errorf("go.sum hunks should be summarised, not printed:\n%s", stderr)
	}
	if !strings.Contains(stderr, "go.sum also needs updating") {
		t.Errorf("message does not say go.sum needs updating:\n%s", stderr)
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

// With no diff, the generated code is not to blame: go itself failed, and the
// pinned go get remedy would mislead.
func TestTidyFailureWithoutADiffIsNotBlamedOnGeneratedCode(t *testing.T) {
	root := repo(t, "alpha")
	f := &fakeRunner{tidyErr: errors.New("go: example.com/nope@v1.0.0: reading example.com/nope: unrecognized import path")}
	code, _, stderr := runIn(root, f)
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	for _, c := range f.calls {
		if c[0] == "build" || c[0] == "list" {
			t.Errorf("go ran %v after a failed tidy check", c)
		}
	}
	if !strings.Contains(stderr, "go mod tidy -diff failed:") || !strings.Contains(stderr, "unrecognized import path") {
		t.Errorf("message lacks go's own error:\n%s", stderr)
	}
	if strings.Contains(stderr, "go get") {
		t.Errorf("a go get remedy was offered for a failure that is not about the pinned modules:\n%s", stderr)
	}
}

func TestEveryProblemIsReportedInOneRun(t *testing.T) {
	root := repo(t, "alpha")
	a, b, c := pinned[0], pinned[1], pinned[2]
	f := &fakeRunner{versions: map[string]string{a.Path: "v0.0.1", b.Path: "", c.Path: "v0.0.2"}}
	code, _, stderr := runIn(root, f)
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	for _, c := range f.calls {
		if c[0] == "build" {
			t.Errorf("built despite a bad go.mod: %v", c)
		}
	}
	for _, p := range []pin{a, b, c} {
		if !strings.Contains(stderr, p.Path) {
			t.Errorf("message does not name %s:\n%s", p.Path, stderr)
		}
	}
	if !strings.Contains(stderr, "v0.0.1") || !strings.Contains(stderr, a.Version) {
		t.Errorf("message lacks the found and wanted versions:\n%s", stderr)
	}
	var gets []string
	for _, p := range pinned {
		gets = append(gets, p.Path+"@"+p.Version)
	}
	if strings.Count(stderr, "go get ") != 1 || !strings.Contains(stderr, "go get "+strings.Join(gets, " ")) {
		t.Errorf("want exactly one go get with every pinned module:\n%s", stderr)
	}
}

func TestNewerDependencyIsAccepted(t *testing.T) {
	root := repo(t, "alpha")
	f := &fakeRunner{versions: map[string]string{pinned[0].Path: "v99.0.0"}}
	if code, _, stderr := runIn(root, f); code != 0 {
		t.Fatalf("exit = %d: %s", code, stderr)
	}
}

// A replace directive decides what is really built, so the check must look
// at the selected version, not at what go.mod requires.
func TestReplaceDowngradeIsCaught(t *testing.T) {
	root := repo(t, "alpha")
	p := pinned[0]
	f := &fakeRunner{replaces: map[string]replaceInfo{p.Path: {Path: p.Path, Version: "v1.47.0"}}}
	code, _, stderr := runIn(root, f)
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(stderr, p.Path) || !strings.Contains(stderr, "v1.47.0") {
		t.Errorf("message does not name the replaced version:\n%s", stderr)
	}
}

func TestLocalReplaceIsSkippedWithANote(t *testing.T) {
	root := repo(t, "alpha")
	p := pinned[0]
	f := &fakeRunner{replaces: map[string]replaceInfo{p.Path: {Path: "../fork"}}, versions: map[string]string{p.Path: "v0.0.1"}}
	code, stdout, stderr := runIn(root, f)
	if code != 0 {
		t.Fatalf("exit = %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, p.Path) || !strings.Contains(stdout, "../fork") {
		t.Errorf("no note about the local replace on stdout: %q", stdout)
	}
}

func TestBuildFailureNamesTheLambda(t *testing.T) {
	root := repo(t, "alpha", "zeta")
	f := &fakeRunner{buildErr: map[string]error{"alpha": errors.New("rdk-managed/lambda/alpha/main.go:3:1: syntax error")}}
	code, _, stderr := runIn(root, f)
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	want := "build: lambda alpha: go build failed:\nrdk-managed/lambda/alpha/main.go:3:1: syntax error\n"
	if stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	if _, err := os.Stat(filepath.Join(root, ".rdk", "build", "alpha.zip")); err == nil {
		t.Error("a zip was written for the Lambda that failed to build")
	}
}

func TestFailedBuildLeavesTheOldZip(t *testing.T) {
	root := repo(t, "alpha")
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
	root := repo(t)
	f := &fakeRunner{}
	code, stdout, _ := runIn(root, f)
	if code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}
	if len(f.calls) != 1 {
		t.Errorf("go ran beyond the GOMOD lookup with nothing to build: %v", f.calls)
	}
	if !strings.Contains(stdout, "no Lambdas") {
		t.Errorf("stdout does not say there was nothing to build: %q", stdout)
	}
}

func TestArgumentsAreRejected(t *testing.T) {
	root := repo(t, "alpha")
	f := &fakeRunner{}
	code, _, stderr := runIn(root, f, "--oops")
	if code != 2 || len(f.calls) != 0 || !strings.Contains(stderr, "usage") {
		t.Errorf("exit = %d, calls = %d, stderr = %q", code, len(f.calls), stderr)
	}
}

// withTables adds the relay's module, with the settings of some tables.
func withTables(t *testing.T, root string, tables ...string) string {
	t.Helper()
	dir := filepath.Join(root, "rdk-managed", "table-relay", "tables")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range append(tables, ".hidden") {
		if err := os.WriteFile(filepath.Join(dir, name+".json"), []byte("settings of "+name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func unzip(t *testing.T, path string) map[string]string {
	t.Helper()
	r, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	out := map[string]string{}
	for _, f := range r.File {
		in, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(in)
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(b)
	}
	return out
}

func TestEachTableThatSendsEventsGetsTheRelayAndItsOwnSettings(t *testing.T) {
	root := withTables(t, repo(t, "alpha"), "orders", "items")
	f := &fakeRunner{}
	code, stdout, stderr := runIn(root, f)
	if code != 0 {
		t.Fatalf("exit = %d, stderr: %s", code, stderr)
	}
	builds := 0
	for i, call := range f.calls {
		relay := f.dirs[i] == filepath.Join(root, "rdk-managed", "table-relay")
		if call[0] == "build" && relay {
			builds++
		}
		// The relay can need a newer Go than the project, and nothing else gets one by surprise.
		if got := lastEnv(f.envs[i], "GOTOOLCHAIN"); relay && got != "auto" {
			t.Errorf("%v has GOTOOLCHAIN=%s", call, got)
		}
	}
	if builds != 1 {
		t.Errorf("the relay is built %d times, want once for all tables", builds)
	}
	for _, name := range []string{"orders", "items"} {
		want := map[string]string{"bootstrap": "ELF for .", "settings.json": "settings of " + name}
		if got := unzip(t, filepath.Join(root, ".rdk", "build", name+".zip")); !reflect.DeepEqual(got, want) {
			t.Errorf("%s has %v, want %v", name, got, want)
		}
		if !strings.Contains(stdout, "built .rdk/build/"+name+".zip") {
			t.Errorf("stdout: %s", stdout)
		}
	}
	if _, err := os.Stat(filepath.Join(root, ".rdk", "build", "alpha.zip")); err != nil {
		t.Error(err)
	}
}

func TestARepositoryWithNoGoOfItsOwnBuildsTheRelay(t *testing.T) {
	root := withTables(t, repo(t), "orders")
	if err := os.Remove(filepath.Join(root, "go.mod")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	f := &fakeRunner{noModule: true}
	if code, _, stderr := runIn(root, f); code != 0 {
		t.Fatalf("exit = %d, stderr: %s", code, stderr)
	}
	if len(f.calls) != 1 {
		t.Errorf("go ran %v, want only the build of the relay", f.calls)
	}
	if _, err := os.Stat(filepath.Join(root, ".rdk", "build", "orders.zip")); err != nil {
		t.Error(err)
	}
}

// Go looks for a go.mod in every folder above, and one there is another project's.
func TestAGoModAboveTheRepositoryIsNotItsOwn(t *testing.T) {
	above := t.TempDir()
	root := filepath.Join(above, "project")
	withTables(t, root, "orders")
	if err := os.WriteFile(filepath.Join(above, "go.mod"), []byte("module example.com/above\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	var stdout, stderr bytes.Buffer
	f := &fakeRunner{gomod: filepath.Join(above, "go.mod")}
	if code := run(nil, &stdout, &stderr, f); code != 0 {
		t.Fatalf("exit = %d, stderr: %s", code, &stderr)
	}
	if _, err := os.Stat(filepath.Join(root, ".rdk", "build", "orders.zip")); err != nil {
		t.Error(err)
	}
	// In a folder of a repository with a go.mod, that one still says where the root is.
	root = withTables(t, repo(t), "orders")
	below := filepath.Join(root, "handlers")
	if err := os.MkdirAll(below, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(below)
	if code, _, stderr := runIn(root, &fakeRunner{}); code != 0 {
		t.Errorf("exit = %d, stderr: %s", code, stderr)
	}
}

func TestARelayThatDoesNotBuildSaysSo(t *testing.T) {
	root := withTables(t, repo(t), "orders")
	code, _, stderr := runIn(root, &fakeRunner{buildErr: map[string]error{".": errors.New("no such toolchain")}})
	if code != 1 || !strings.Contains(stderr, "relay") || !strings.Contains(stderr, "no such toolchain") {
		t.Errorf("exit = %d, stderr: %s", code, stderr)
	}
}
