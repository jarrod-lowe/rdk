package initialize

import (
	"fmt"
	"go/version"

	"errors"
	"golang.org/x/mod/modfile"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// runInit is plain `rdk init`; a repo with no remote just gets the warning.
func runInit(store repofs.Store, dir string) error {
	_, err := Run(store, dir, Options{GoVersion: "go1.26.1"})
	return err
}

func newStore(t *testing.T, dir string) repofs.Store {
	t.Helper()
	s, err := repofs.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestInitCreatesLayout(t *testing.T) {
	dir := t.TempDir()
	if err := runInit(newStore(t, dir), dir); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		t.Errorf("expected git repo: %v", err)
	}
	cfg, err := os.ReadFile(filepath.Join(dir, "rdk", "config.yaml"))
	if err != nil {
		t.Fatalf("config.yaml: %v", err)
	}
	if !strings.Contains(string(cfg), "kind: config") {
		t.Errorf("config.yaml missing kind: config")
	}
}

func TestInitIsSeedOnce(t *testing.T) {
	dir := t.TempDir()
	store := newStore(t, dir)
	if err := runInit(store, dir); err != nil {
		t.Fatal(err)
	}
	custom := "kind: config\nname: customized\n"
	cfgPath := filepath.Join(dir, "rdk", "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runInit(store, dir); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(cfgPath)
	if string(got) != custom {
		t.Error("init overwrote a user-owned seeded file")
	}
}

func TestInitDoesNotCommit(t *testing.T) {
	dir := t.TempDir()
	if err := runInit(newStore(t, dir), dir); err != nil {
		t.Fatal(err)
	}
	heads := filepath.Join(dir, ".git", "refs", "heads")
	if entries, err := os.ReadDir(heads); err == nil && len(entries) != 0 {
		t.Error("init created a commit")
	}
}

// The failure path had no test, and it now has rendering worth pinning: git's
// output is folded into the cause, and is absent entirely when git never ran.
func TestGitInitFailureCarriesGitsOutput(t *testing.T) {
	stub := t.TempDir()
	script := "#!/bin/sh\necho 'fatal: cannot mkdir' >&2\necho 'hint: check perms' >&2\nexit 128\n"
	if err := os.WriteFile(filepath.Join(stub, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", stub)

	dir := t.TempDir()
	store, err := repofs.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	err = runInit(store, dir)
	var d *diag.Error
	if !errors.As(err, &d) {
		t.Fatalf("error is not a diagnostic: %v", err)
	}
	if d.Code != diag.CodeGitInit {
		t.Errorf("code = %q, want %q", d.Code, diag.CodeGitInit)
	}
	// One line, so git's own "hint:" cannot masquerade as rdk's output.
	if got := d.Error(); strings.Contains(got, "\n") {
		t.Errorf("error spans several lines: %q", got)
	}
	if !strings.Contains(d.Error(), "cannot mkdir") || !strings.Contains(d.Error(), "check perms") {
		t.Errorf("error does not carry git's output: %q", d.Error())
	}
}

// The dubious-ownership shape: rev-parse always fails (safe.directory
// rejects the repo), but git documents that init on an existing repository
// is safe, so init succeeds regardless. Without a recheck, rdk would seed the
// config and report the repo ready while every later git command still
// fails.
func TestGitInitSucceedsButRepoStaysUnusable(t *testing.T) {
	stub := t.TempDir()
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = rev-parse ]; then\n" +
		"  echo 'fatal: detected dubious ownership in repository' >&2\n" +
		"  echo 'hint: git config --global --add safe.directory /repo' >&2\n" +
		"  exit 128\n" +
		"fi\n" +
		"if [ \"$1\" = init ]; then\n" +
		"  echo 'Reinitialized existing Git repository'\n" +
		"  exit 0\n" +
		"fi\n" +
		"exit 1\n"
	if err := os.WriteFile(filepath.Join(stub, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", stub)

	dir := t.TempDir()
	store, err := repofs.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	err = runInit(store, dir)
	var d *diag.Error
	if !errors.As(err, &d) {
		t.Fatalf("error is not a diagnostic: %v", err)
	}
	if d.Code != diag.CodeGitUnusable {
		t.Errorf("code = %q, want %q", d.Code, diag.CodeGitUnusable)
	}
	if got := diag.ExitCode(err); got != 1 {
		t.Errorf("ExitCode = %d, want 1", got)
	}
	if !strings.Contains(d.Error(), "dubious ownership") || !strings.Contains(d.Error(), "safe.directory") {
		t.Errorf("error does not carry git's explanation: %q", d.Error())
	}
}

// A .git that git cannot use was indistinguishable from a healthy one by
// stat, so rdk seeded the config and reported success on a broken repo.
func TestMalformedGitIsNotTreatedAsARepository(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: /nowhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := repofs.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	err = runInit(store, dir)
	if err == nil {
		t.Fatal("want an error for a .git git cannot use, got success")
	}
	var d *diag.Error
	if !errors.As(err, &d) {
		t.Fatalf("error is not a diagnostic: %v", err)
	}
	if d.Code != diag.CodeGitInit {
		t.Errorf("code = %q, want %q", d.Code, diag.CodeGitInit)
	}
}

// `rdk -> docs` in the checkout used to let MkdirAll resolve straight through
// the symlink and seed config.yaml into docs/, reporting success while never
// touching the rdk/ the user meant. init must now refuse instead, name the
// symlink, and leave docs/ without a config.yaml.
func TestInitRefusesASymlinkedDefsDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("docs", filepath.Join(dir, "rdk")); err != nil {
		t.Fatal(err)
	}
	err := runInit(newStore(t, dir), dir)
	if err == nil {
		t.Fatal("want an error when rdk/ is a symlink, got success")
	}
	var d *diag.Error
	if !errors.As(err, &d) {
		t.Fatalf("error is not a diagnostic: %v", err)
	}
	if d.Code != diag.CodeUnsafePath {
		t.Errorf("code = %q, want %q", d.Code, diag.CodeUnsafePath)
	}
	if !strings.Contains(d.Error(), "rdk") {
		t.Errorf("rendered message %q does not name rdk", d.Error())
	}
	if !strings.Contains(d.Hint, "remove or rename the path named above") {
		t.Errorf("hint %q does not say to remove or rename the path", d.Hint)
	}
	if got := diag.ExitCode(err); got != 1 {
		t.Errorf("ExitCode = %d, want 1", got)
	}
	if _, statErr := os.Lstat(filepath.Join(dir, "docs", "config.yaml")); statErr == nil {
		t.Error("init wrote through the symlink into docs/config.yaml")
	}
}

// A directory at rdk/config.yaml is indistinguishable from an already-seeded
// file by EEXIST alone, so without a mode check init would report success and
// leave the failure for a later apply, far from its cause.
func TestConfigPathIsADirectoryIsNotTreatedAsSeeded(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "rdk", "config.yaml"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := runInit(newStore(t, dir), dir)
	if err == nil {
		t.Fatal("want an error when rdk/config.yaml is a directory, got success")
	}
	var d *diag.Error
	if !errors.As(err, &d) {
		t.Fatalf("error is not a diagnostic: %v", err)
	}
	if d.Code != diag.CodeSeedNotAFile {
		t.Errorf("code = %q, want %q", d.Code, diag.CodeSeedNotAFile)
	}
	if got := diag.ExitCode(err); got != 1 {
		t.Errorf("ExitCode = %d, want 1", got)
	}
}

// repoToplevel used to run git with CombinedOutput and parse the merged
// stream as the path. Git writes to stderr even when it succeeds — GIT_TRACE
// is a real-world example, and advice/hint lines are another — so any such
// output landing before the path text corrupted it. Confirm the parsed path
// is stdout alone by making git as noisy as possible on stderr.
func TestRepoToplevelParsesStdoutOnly(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	t.Setenv("GIT_TRACE", "1")

	top, _, err := repoToplevel(dir)
	if err != nil {
		t.Fatalf("repoToplevel: %v", err)
	}
	if strings.Contains(top, "trace:") {
		t.Fatalf("parsed path contains git trace output: %q", top)
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	realTop, err := filepath.EvalSymlinks(top)
	if err != nil {
		t.Fatalf("EvalSymlinks(%q): %v", top, err)
	}
	if realTop != realDir {
		t.Errorf("top = %q, want %q", realTop, realDir)
	}
}

// repoToplevel used to TrimSpace the whole of stdout, which eats a real
// trailing/leading space in the directory name as readily as it eats git's
// line terminator — git preserves such a name faithfully. isRepoRoot then
// compared the mangled path against dir, they never matched, and a healthy
// repository whose name ends in a space was reported as not a repository at
// all. Confirm only git's "\n" is stripped, not a trailing space that is
// genuinely part of the path.
func TestRepoToplevelPreservesTrailingSpace(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo ")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Skipf("filesystem rejected a directory name ending in a space: %v", err)
	}
	if out, err := exec.Command("git", "init", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}

	top, _, err := repoToplevel(dir)
	if err != nil {
		t.Fatalf("repoToplevel: %v", err)
	}
	if !strings.HasSuffix(top, " ") {
		t.Fatalf("top = %q, lost the trailing space that is genuinely part of the path", top)
	}
}

// The end-to-end version of the same bug: rdk init on a perfectly healthy
// repository whose directory name ends in a space used to run `git init`
// again (isRepoRoot wrongly said "not a repo") and then report the
// directory git-unusable, because the same mangled comparison failed a
// second time. Neither should happen for a repository git itself is happy
// with.
func TestInitAcceptsDirectoryWithTrailingSpaceInName(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo ")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Skipf("filesystem rejected a directory name ending in a space: %v", err)
	}
	if out, err := exec.Command("git", "init", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}

	if err := runInit(newStore(t, dir), dir); err != nil {
		t.Fatalf("Run reported a healthy repository unusable: %v", err)
	}
}

// The end-to-end version of the bug: with GIT_TRACE=1 in the environment
// (exec.Command inherits the parent's env unless cmd.Env is set, and
// repoToplevel never sets it), rev-parse's trace lines used to corrupt the
// parsed toplevel enough that it no longer matched dir, so isRepoRoot
// reported a healthy repository as not a repository at all.
func TestIsRepoRootIgnoresGitTraceOnStderr(t *testing.T) {
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	t.Setenv("GIT_TRACE", "1")

	if !isRepoRoot(dir) {
		t.Fatal("isRepoRoot reported a healthy repository as not a repository while GIT_TRACE was set")
	}
}

func TestGoDirectiveVersion(t *testing.T) {
	for in, want := range map[string]string{
		"go1.26.1":                      "1.26.1",
		"go1.26":                        "1.26",
		"go1.26rc1":                     "1.26rc1",
		"go1.27beta2":                   "1.27beta2",
		"go1.26.1 X:aliastypeparams":    "1.26.1",
		"devel go1.27-abcdef Mon Jan 1": "1.27",
		"devel +abcdef Mon Jan 1 00:00": fallbackGoVersion,
		"":                              fallbackGoVersion,
	} {
		if got := goDirectiveVersion(in); got != want {
			t.Errorf("goDirectiveVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestModulePathFromRemote(t *testing.T) {
	good := []string{
		"git@github.com:acme/svc.git",
		"https://github.com/acme/svc.git",
		"https://github.com/acme/svc",
		"ssh://git@github.com/acme/svc.git",
		"ssh://git@github.com:2222/acme/svc.git",
		"https://user:token@github.com/acme/svc.git",
		"https://GitHub.com/acme/svc.GIT",
	}
	for _, in := range good {
		got, ok := modulePathFromRemote(in)
		if !ok || got != "github.com/acme/svc" {
			t.Errorf("modulePathFromRemote(%q) = %q, %v", in, got, ok)
		}
	}
	if got, ok := modulePathFromRemote("https://GitHub.com/Acme/Svc.git"); !ok || got != "github.com/Acme/Svc" {
		t.Errorf("case handling: %q, %v", got, ok)
	}
	for _, in := range []string{"file:///tmp/x", "/tmp/x", "", "garbage", "https://github.com/", "https://", "ftp://github.com/a/b"} {
		if got, ok := modulePathFromRemote(in); ok {
			t.Errorf("modulePathFromRemote(%q) = %q, want not derivable", in, got)
		}
	}
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func TestInitSeedsGoModFromFlag(t *testing.T) {
	dir := t.TempDir()
	_, err := Run(newStore(t, dir), dir, Options{Module: "github.com/acme/svc", ModuleGiven: true, GoVersion: "go1.26.1"})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "go.mod"))
	if want := "module github.com/acme/svc\n\ngo 1.26.1\n"; string(got) != want {
		t.Errorf("go.mod = %q, want %q", got, want)
	}
}

func TestInitDerivesModuleFromRemoteWithoutLeakingCredentials(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init")
	gitIn(t, dir, "remote", "add", "origin", "https://user:s3cret@github.com/acme/svc.git")
	if _, err := Run(newStore(t, dir), dir, Options{GoVersion: "go1.26.1"}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "go.mod"))
	if want := "module github.com/acme/svc\n\ngo 1.26.1\n"; string(got) != want {
		t.Errorf("go.mod = %q, want %q", got, want)
	}
	if strings.Contains(string(got), "s3cret") {
		t.Error("credentials leaked into go.mod")
	}
}

func TestInitNoRemoteWarnsAndSeedsConfig(t *testing.T) {
	dir := t.TempDir() // fresh: init creates the repo, so there is no remote at all
	res, err := Run(newStore(t, dir), dir, Options{})
	if err != nil {
		t.Fatalf("no module path must not fail init: %v", err)
	}
	if len(res.Warnings) != 1 || res.Warnings[0].Code != diag.CodeModulePathUnknown {
		t.Fatalf("warnings = %+v", res.Warnings)
	}
	if res.Warnings[0].Hint != "rdk init --module <path>" {
		t.Errorf("hint = %q", res.Warnings[0].Hint)
	}
	if res.GoModSeeded {
		t.Error("GoModSeeded set with no go.mod")
	}
	if _, err := os.Stat(filepath.Join(dir, "rdk", "config.yaml")); err != nil {
		t.Errorf("config.yaml not seeded: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
		t.Error("go.mod created without a module path")
	}
}

func TestInitUnusableRemoteWarns(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init")
	gitIn(t, dir, "remote", "add", "origin", "file:///tmp/x")
	res, err := Run(newStore(t, dir), dir, Options{})
	if err != nil || len(res.Warnings) != 1 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

// DD-18: "does go.mod exist" must be the store's answer, as Seed's is. A
// symlink counts as present (Seed will not replace it), and a go.mod held only
// in a Mem store is seen.
func TestInitSeesSymlinkedGoModThroughTheStore(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "real.mod")
	if err := os.WriteFile(target, []byte("module x.example/y\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "go.mod")); err != nil {
		t.Fatal(err)
	}
	res, err := Run(newStore(t, dir), dir, Options{})
	if err != nil || len(res.Warnings) != 0 || res.GoModSeeded {
		t.Errorf("no flag: res=%+v err=%v", res, err)
	}
	res, err = Run(newStore(t, dir), dir, Options{Module: "github.com/acme/svc", ModuleGiven: true})
	if err != nil || !res.ModuleIgnored {
		t.Errorf("flag: res=%+v err=%v", res, err)
	}
	if got, _ := os.ReadFile(target); string(got) != "module x.example/y\n" {
		t.Errorf("target changed: %q", got)
	}
}

func TestGoModExistsReadsTheStore(t *testing.T) {
	m := repofs.NewMem()
	if ok, err := goModExists(m); err != nil || ok {
		t.Errorf("empty: ok=%v err=%v", ok, err)
	}
	if err := m.Seed("go.mod", []byte("module a\n")); err != nil {
		t.Fatal(err)
	}
	if ok, err := goModExists(m); err != nil || !ok {
		t.Errorf("held in Mem: ok=%v err=%v", ok, err)
	}
	d := repofs.NewMem()
	if err := d.Seed("go.mod/x", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if ok, _ := goModExists(d); ok {
		t.Error("a directory is not a go.mod")
	}
}

func TestFallbackGoVersionMatchesOwnGoMod(t *testing.T) {
	b, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	f, err := modfile.ParseLax("go.mod", b, nil)
	if err != nil || f.Go == nil {
		t.Fatalf("parse: %v", err)
	}
	if want := strings.TrimPrefix(version.Lang("go"+f.Go.Version), "go"); fallbackGoVersion != want {
		t.Errorf("fallbackGoVersion = %q, rdk's go.mod language version is %q", fallbackGoVersion, want)
	}
}

func TestInitLeavesExistingGoModAlone(t *testing.T) {
	dir := t.TempDir()
	orig := "module example.com/mine\n\ngo 1.22\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Run(newStore(t, dir), dir, Options{Module: "github.com/acme/svc", ModuleGiven: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.ModuleIgnored {
		t.Error("ModuleIgnored not set")
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "go.mod")); string(got) != orig {
		t.Errorf("go.mod changed: %q", got)
	}
	// With no flag, an existing go.mod needs no module path and is no error.
	if res, err := Run(newStore(t, dir), dir, Options{}); err != nil || res.ModuleIgnored {
		t.Errorf("no flag: res=%+v err=%v", res, err)
	}
}

func TestInitRejectsInvalidModuleFlag(t *testing.T) {
	for _, m := range []string{"", "not a path"} {
		dir := t.TempDir()
		_, err := Run(newStore(t, dir), dir, Options{Module: m, ModuleGiven: true})
		var d *diag.Error
		if !errors.As(err, &d) || d.Code != diag.CodeInvalidFlag {
			t.Errorf("module %q: err = %v, want %s", m, err, diag.CodeInvalidFlag)
		}
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			t.Errorf("module %q: touched the directory before validating", m)
		}
	}
}

func TestInitGoModSeedErrorsAreMapped(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "go.mod"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Run(newStore(t, dir), dir, Options{Module: "example.com/x", ModuleGiven: true})
	var d *diag.Error
	if !errors.As(err, &d) || d.Code != diag.CodeSeedNotAFile || d.File != "go.mod" {
		t.Fatalf("err = %v (%+v), want seed-not-a-file for go.mod", err, d)
	}
}

func TestProjectNameIsAValidSlugOfTheDirectory(t *testing.T) {
	for dir, want := range map[string]string{
		"rdk":                            "rdk",
		"my-service":                     "my-service",
		"My Repo":                        "my-repo",
		"123abc":                         "project-123abc",
		"café":                           "cafe",
		"cafe\u0301":                     "cafe",
		strings.Repeat("a", 25):          strings.Repeat("a", 20),
		strings.Repeat("a", 19) + "-bcd": strings.Repeat("a", 19),
		"  --x--  ":                      "x",
		"A__B..C":                        "a-b-c",
		"日本語":                            "project",
		"":                               "project",
		"-9":                             "project-9",
		"aws":                            "project-aws", // the config refuses these two
		"SSM":                            "project-ssm",
		"aws-tools":                      "project-aws-tools",
		"awsome-long-service":            "project-awsome-long",
		"Published":                      "project-published", // nor this one
	} {
		got := projectName(dir)
		if got != want {
			t.Errorf("projectName(%q) = %q, want %q", dir, got, want)
		}
		if !regexp.MustCompile(`^[a-z]([a-z0-9-]*[a-z0-9])?$`).MatchString(got) {
			t.Errorf("projectName(%q) = %q breaks the resource-name rule", dir, got)
		}
	}
}

func TestInitSeedsTheProjectNameFromTheDirectory(t *testing.T) {
	for dirName, want := range map[string]string{"My Repo": "my-repo", "rdk": "rdk", "123abc": "project-123abc", "café": "cafe", "cafe\u0301": "cafe", strings.Repeat("a", 25): strings.Repeat("a", 20), strings.Repeat("a", 19) + "-bcd": strings.Repeat("a", 19)} {
		t.Run(dirName, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), dirName)
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			res, err := Run(newStore(t, dir), dir, Options{GoVersion: "go1.26.1"})
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := os.ReadFile(filepath.Join(dir, "rdk", "config.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(cfg), "\nname: "+want+"\n") && !strings.Contains(string(cfg), "\nname: "+want+" ") {
				t.Errorf("config.yaml = %q, want name %q", cfg, want)
			}
			if res.ProjectName != want {
				t.Errorf("ProjectName = %q, want %q", res.ProjectName, want)
			}
			if differs := want != dirName; res.ProjectNameDiffers != differs {
				t.Errorf("ProjectNameDiffers = %v, want %v", res.ProjectNameDiffers, differs)
			}
		})
	}
}

func TestSeedConfigIsRenderedWithTheName(t *testing.T) {
	got, err := renderSeedConfig(seedConfig, "my-repo")
	if err != nil || !strings.Contains(got, "\nname: my-repo ") {
		t.Fatalf("renderSeedConfig = %q, %v", got, err)
	}
	if strings.Contains(got, "my-project") {
		t.Errorf("placeholder left behind: %q", got)
	}
}

func TestSeedConfigWithoutThePlaceholderFailsLoudly(t *testing.T) {
	_, err := renderSeedConfig("kind: config\nname: something-else\n", "my-repo")
	var d *diag.Error
	if !errors.As(err, &d) || d.Code != diag.CodeInternal {
		t.Fatalf("err = %v, want an internal diagnostic", err)
	}
}

// The repository and its ids are a deployment's, not the config's: init seeds
// none of them whatever origin says, and never prints a remote's credentials.
// (They go in the deployment file, which has its own tests.)
func TestInitSeedsNoRepositoryIntoTheConfig(t *testing.T) {
	for label, remote := range map[string]string{
		"github":     "https://user:s3cret@github.com/acme-org/acme.git",
		"no remote":  "",
		"gitlab":     "https://u:s3cret@gitlab.com/acme/acme.git",
		"local":      "file:///tmp/x",
		"scp-like":   "git@github.com:acme-org/acme.git",
		"capitalise": "https://github.com/Acme-Org/Acme",
	} {
		t.Run(label, func(t *testing.T) {
			dir := t.TempDir()
			gitIn(t, dir, "init")
			if remote != "" {
				gitIn(t, dir, "remote", "add", "origin", remote)
			}
			res, err := Run(newStore(t, dir), dir, Options{GoVersion: "go1.26.1", LookupIDs: func(string) (string, string, error) {
				return "7771", "8882", nil
			}})
			if err != nil {
				t.Fatalf("init failed: %v", err)
			}
			cfg, _ := os.ReadFile(filepath.Join(dir, "rdk", "config.yaml"))
			for _, not := range []string{"repository:", "repository_id", "owner/name", "acme-org", "Acme-Org", "s3cret", "state:", "7771", "8882"} {
				if strings.Contains(strings.ReplaceAll(string(cfg), "rdk/deployments/<host>/<owner>/<repo>.yaml", ""), not) {
					t.Errorf("the seeded config holds %q:\n%s", not, cfg)
				}
			}
			if !strings.Contains(string(cfg), "rdk/deployments/<host>/<owner>/<repo>.yaml") {
				t.Errorf("the seeded config does not say where deployment data goes:\n%s", cfg)
			}
			if strings.Contains(fmt.Sprintf("%+v", res), "s3cret") {
				t.Error("credentials leaked")
			}
			checkSeededConfigParses(t, string(cfg))
		})
	}
}

func TestSeedConfigIsRenderedOnlyWithTheName(t *testing.T) {
	got, err := renderSeedConfig(seedConfig, "p")
	if err != nil || !strings.Contains(got, "\nname: p ") {
		t.Fatalf("got %q, %v", got, err)
	}
}

func checkSeededConfigParses(t *testing.T, cfg string) {
	t.Helper()
	m := repofs.NewMem()
	if err := m.Seed("rdk/config.yaml", []byte(cfg)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := parse.Dir(m, "rdk"); err != nil {
		t.Errorf("seeded config does not parse: %v\n%s", err, cfg)
	}
}

// ids is a LookupIDs that finds ids and records what it was asked.
func idsLookup(asked *[]string) func(string) (string, string, error) {
	return func(repository string) (string, string, error) {
		*asked = append(*asked, repository)
		return "1508062318", "41766555", nil
	}
}

func initWithOrigin(t *testing.T, remote string, opts Options) (string, Result) {
	t.Helper()
	dir := t.TempDir()
	gitIn(t, dir, "init")
	if remote != "" {
		gitIn(t, dir, "remote", "add", "origin", remote)
	}
	opts.GoVersion = "go1.26.1"
	res, err := Run(newStore(t, dir), dir, opts)
	if err != nil {
		t.Fatalf("init failed: %v", err)
	}
	return dir, res
}

const acmeDeployment = "rdk/deployments/github.com/Acme-Org/acme.yaml"

// loadSeeded reads the seeded file back through the real loader.
func loadSeeded(t *testing.T, dir string) deployment.File {
	t.Helper()
	files, _, err := deployment.Load(newStore(t, dir), "rdk/deployments")
	if err != nil || len(files) != 1 {
		t.Fatalf("Load = %v, %v", files, err)
	}
	return files[0]
}

func TestInitSeedsTheOriginsDeploymentFileWithIDs(t *testing.T) {
	var asked []string
	dir, res := initWithOrigin(t, "https://user:s3cret@github.com/Acme-Org/acme.git", Options{LookupIDs: idsLookup(&asked)})
	if len(asked) != 1 || asked[0] != "Acme-Org/acme" {
		t.Errorf("asked for %v", asked)
	}
	if res.Deployment != (Deployment{Outcome: DeploymentSeeded, File: acmeDeployment}) {
		t.Errorf("Deployment = %+v", res.Deployment)
	}
	got, err := os.ReadFile(filepath.Join(dir, acmeDeployment))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"github:\n  repository_id: \"1508062318\"\n  owner_id: \"41766555\"\n", "accounts: {}", "environments: {}", "EDIT", "workloads-dev", "ap-southeast-2"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("the file lacks %q:\n%s", want, got)
		}
	}
	for _, not := range []string{"s3cret", "user:"} {
		if strings.Contains(string(got), not) || strings.Contains(fmt.Sprintf("%+v", res), not) {
			t.Errorf("credentials leaked (%q)", not)
		}
	}
	f := loadSeeded(t, dir)
	if f.RepositoryID != "1508062318" || f.OwnerID != "41766555" || len(f.Accounts) != 0 || len(f.Environments) != 0 {
		t.Errorf("loaded %+v", f)
	}
	if f.Path.Host != "github.com" || f.Path.Owner != "Acme-Org" || f.Path.Name != "acme" {
		t.Errorf("path %+v", f.Path)
	}
}

// The examples in the seeded file work as the comments say: with each
// 'accounts: {}' / 'environments: {}' line deleted and its example uncommented,
// the file is valid YAML and loads with the examples' entries.
func TestSeededDeploymentExamplesUncomment(t *testing.T) {
	dir, _ := initWithOrigin(t, "https://github.com/Acme-Org/acme.git", Options{LookupIDs: idsLookup(new([]string))})
	path := filepath.Join(dir, acmeDeployment)
	seeded, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	inExample := false
	for _, line := range strings.Split(string(seeded), "\n") {
		trim := strings.TrimSpace(line)
		switch {
		case trim == "accounts: {}" || trim == "environments: {}":
			continue
		case trim == "# accounts:" || trim == "# environments:":
			inExample = true
		case inExample && !strings.HasPrefix(trim, "#  "):
			inExample = false
		}
		if inExample {
			line = strings.Replace(line, "# ", "", 1)
		}
		out = append(out, line)
	}
	if err := os.WriteFile(path, []byte(strings.Join(out, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	f := loadSeeded(t, dir)
	if len(f.Accounts) != 2 || len(f.Environments) != 2 {
		t.Errorf("loaded %+v from:\n%s", f, strings.Join(out, "\n"))
	}
	if f.Environments["prod"].Region != "ap-southeast-2" {
		t.Errorf("prod = %+v", f.Environments["prod"])
	}
}

func TestInitSeedsTheDeploymentFileWithoutIDsWhenTheLookupFails(t *testing.T) {
	lookups := map[string]func(string) (string, string, error){
		"nil":     nil,
		"failing": func(string) (string, string, error) { return "", "", errors.New("HTTP 401 token ghp_s3cret") },
		"garbage": func(string) (string, string, error) { return "abc", "0123", nil },
	}
	for label, lookup := range lookups {
		t.Run(label, func(t *testing.T) {
			dir, res := initWithOrigin(t, "git@github.com:Acme-Org/acme.git", Options{LookupIDs: lookup})
			if res.Deployment != (Deployment{Outcome: DeploymentSeededWithoutIDs, File: acmeDeployment}) {
				t.Errorf("Deployment = %+v", res.Deployment)
			}
			got, _ := os.ReadFile(filepath.Join(dir, acmeDeployment))
			for _, want := range []string{"# github:\n#   repository_id: \"...\"", "gh api repos/Acme-Org/acme --jq .id", "gh api repos/Acme-Org/acme --jq .owner.id", "EDIT"} {
				if !strings.Contains(string(got), want) {
					t.Errorf("the file lacks %q:\n%s", want, got)
				}
			}
			for _, not := range []string{"ghp_s3cret", "abc", "0123", "\ngithub:"} {
				if strings.Contains(string(got), not) {
					t.Errorf("the file holds %q:\n%s", not, got)
				}
			}
			// It loads without ids; apply asks for them once the file lists
			// an account or an environment (deployment.Check).
			files, _, err := deployment.Load(newStore(t, dir), "rdk/deployments")
			if err != nil || len(files) != 1 || files[0].RepositoryID != "" {
				t.Errorf("a file without ids: %v, %v", files, err)
			}
		})
	}
}

func TestInitSeedsNoDeploymentFileWithoutAGitHubOrigin(t *testing.T) {
	for label, c := range map[string]struct {
		remote string
		want   DeploymentOutcome
	}{
		"no origin":  {"", DeploymentNoOrigin},
		"gitlab":     {"https://u:s3cret@gitlab.com/acme/acme.git", DeploymentUnsupportedOrigin},
		"local":      {"file:///tmp/x", DeploymentUnsupportedOrigin},
		"enterprise": {"git@ghe.example.com:acme/acme.git", DeploymentUnsupportedOrigin},
	} {
		t.Run(label, func(t *testing.T) {
			var asked []string
			dir, res := initWithOrigin(t, c.remote, Options{LookupIDs: idsLookup(&asked)})
			if res.Deployment != (Deployment{Outcome: c.want}) || len(asked) != 0 {
				t.Errorf("Deployment = %+v, asked %v", res.Deployment, asked)
			}
			if _, err := os.Stat(filepath.Join(dir, "rdk", "deployments")); err == nil {
				t.Error("a deployments directory was made")
			}
		})
	}
}

// DD-3: the file is the user's once written.
func TestInitNeverOverwritesTheDeploymentFile(t *testing.T) {
	var asked []string
	dir, _ := initWithOrigin(t, "https://github.com/Acme-Org/acme", Options{LookupIDs: idsLookup(&asked)})
	path := filepath.Join(dir, acmeDeployment)
	mine := []byte("# mine\n")
	if err := os.WriteFile(path, mine, 0o644); err != nil {
		t.Fatal(err)
	}
	asked = nil
	res, err := Run(newStore(t, dir), dir, Options{GoVersion: "go1.26.1", LookupIDs: idsLookup(&asked)})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != string(mine) {
		t.Errorf("the file was rewritten: %q", got)
	}
	if res.Deployment != (Deployment{Outcome: DeploymentExists, File: acmeDeployment}) || len(asked) != 0 {
		t.Errorf("Deployment = %+v, asked %v", res.Deployment, asked)
	}
}

func TestInitLeavesACaseOnlyMatchAloneAndWarns(t *testing.T) {
	dir := t.TempDir()
	gitIn(t, dir, "init")
	gitIn(t, dir, "remote", "add", "origin", "https://github.com/Acme-Org/acme")
	other := "rdk/deployments/github.com/acme-org/ACME.yaml"
	if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(other)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, other), []byte("# mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var asked []string
	res, err := Run(newStore(t, dir), dir, Options{GoVersion: "go1.26.1", LookupIDs: idsLookup(&asked)})
	if err != nil {
		t.Fatal(err)
	}
	if res.Deployment != (Deployment{Outcome: DeploymentCaseDiffers, File: other}) || len(asked) != 0 {
		t.Errorf("Deployment = %+v, asked %v", res.Deployment, asked)
	}
	var warned bool
	for _, w := range res.Warnings {
		if w.Code == diag.CodeDeploymentMissingForOrigin && w.File == other {
			warned = true
		}
	}
	if !warned {
		t.Errorf("no case warning: %+v", res.Warnings)
	}
	// Listed rather than stat-ed: a case-insensitive file system would answer
	// for the other capitalisation.
	owners, _ := os.ReadDir(filepath.Join(dir, "rdk/deployments/github.com"))
	files, _ := os.ReadDir(filepath.Join(dir, "rdk/deployments/github.com/acme-org"))
	if len(owners) != 1 || len(files) != 1 {
		t.Errorf("a second, differently capitalised file was written: %v %v", owners, files)
	}
}

func TestInitDeploymentFileIsDeterministic(t *testing.T) {
	var a, b []string
	d1, _ := initWithOrigin(t, "https://github.com/Acme-Org/acme", Options{LookupIDs: idsLookup(&a)})
	d2, _ := initWithOrigin(t, "git@github.com:Acme-Org/acme.git", Options{LookupIDs: idsLookup(&b)})
	x, _ := os.ReadFile(filepath.Join(d1, acmeDeployment))
	y, _ := os.ReadFile(filepath.Join(d2, acmeDeployment))
	if len(x) == 0 || string(x) != string(y) {
		t.Errorf("the seeded files differ:\n%s\n---\n%s", x, y)
	}
}
