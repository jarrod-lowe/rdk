package pipeline

import (
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/jarrod-lowe/rdk/internal/codecheck"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind/typescript"
	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// The logic of the scripts for TypeScript, with a fake docker and nothing downloaded.
// real_typescript_test.go has the tools, the packages and the box.

// intoRepo writes what the kind generates into a repository.
type intoRepo struct{ s *sandbox }

func (r intoRepo) Managed(p string, b []byte) error {
	r.s.write(path.Join("rdk-managed", p), string(b))
	return nil
}
func (r intoRepo) Shared(p string, b []byte) error         { return r.Managed(p, b) }
func (r intoRepo) Seed(p string, b []byte) error           { r.s.write(p, string(b)); return nil }
func (r intoRepo) SeedExecutable(p string, b []byte) error { r.s.exe(p, string(b)); return nil }
func (r intoRepo) SeedDir(p string, files map[string][]byte) error {
	for name, b := range files {
		r.s.write(path.Join(p, name), string(b))
	}
	return nil
}

// withApps puts the starter of each app in a repository, with rdk's settings and the list.
func (s *sandbox) withApps(checksJSON string, names ...string) {
	s.t.Helper()
	for _, name := range names {
		if err := typescript.New().Generate(map[string]any{"name": name}, emit.Context{}, intoRepo{s}); err != nil {
			s.t.Fatal(err)
		}
	}
	s.write("rdk-managed/pipeline/checks.json", checksJSON)
	s.write(".gitignore", ".rdk/\n")
}

const oneApp = `{"checks": ["ts-lint", "ts-test", "ts-vuln"], "typescript": [{"name": "web"}]}`

// lib runs a script that has what is in packages-lib.sh.
func (s *sandbox) lib(script string) (int, string) {
	s.t.Helper()
	s.exe("rdk-managed/pipeline/driver.sh", "#!/usr/bin/env bash\nset -euo pipefail\n"+
		"here=$(cd \"$(dirname \"$0\")\" && pwd)\ncd \"$here/../..\"\n. \"$here/checks-lib.sh\"\n. \"$here/packages-lib.sh\"\n"+script)
	return s.run("driver.sh")
}

func TestWithNoTypeScriptNothingRuns(t *testing.T) {
	t.Parallel()
	for name, list := range map[string]string{"a project of today": `{"checks": []}`, "an empty list": `{"checks": [], "typescript": []}`} {
		s := fakeChecks(t, map[string]string{"rdk-managed/pipeline/checks.json": list})
		s.fakeBox("docker", "exit 1")
		for _, c := range []codecheck.Name{codecheck.TSLint, codecheck.TSTest, codecheck.TSVuln} {
			if code, out := s.run("code-checks.sh", string(c)); code != 0 || !strings.Contains(out, "there is no typescript definition") {
				t.Errorf("%s: %s: exit %d:\n%s", name, c, code, out)
			}
		}
		if code, out := s.run("typescript.sh", "build"); code != 0 || !strings.Contains(out, "there is no typescript definition, so there is nothing to build") {
			t.Errorf("%s: build: exit %d:\n%s", name, code, out)
		}
		if s.log() != "" {
			t.Errorf("%s: something ran:\n%s", name, s.log())
		}
	}
	// A list that cannot be read is not the same as none.
	for _, list := range []string{`{"checks": []`, `{"checks": [], "typescript": "web"}`, `{"checks": [], "typescript": [{"name": "../x"}]}`,
		`{"checks": [], "typescript": [{"name": "web", "new_packages": ["*"]}]}`, `{"checks": [], "typescript": [{"name": "web", "new_packages": ["a@1.0.0'\n  - '*"]}]}`} {
		s := fakeChecks(t, map[string]string{"rdk-managed/pipeline/checks.json": list})
		if code, out := s.run("code-checks.sh", "ts-test"); code == 0 || !strings.Contains(out, "cannot read the list of typescript definitions") {
			t.Errorf("%s: exit %d:\n%s", list, code, out)
		}
	}
}

func TestTheAppsAreAnOutputOfSetup(t *testing.T) {
	t.Parallel()
	for list, want := range map[string]string{
		`{"checks": []}`: "[]", oneApp: `["web"]`,
		`{"checks": [], "typescript": [{"name": "admin", "new_packages": ["a@1.0.0"]}, {"name": "web"}]}`: `["admin","web"]`,
	} {
		s := checksRepo(t, nil)
		s.write("rdk-managed/pipeline/checks.json", list)
		if code, out := s.run("matrices.sh"); code != 0 || !strings.Contains(s.outputs(), "\ntypescript="+want+"\n") {
			t.Errorf("%s: exit %d, want %s:\n%s%s", list, code, want, out, s.outputs())
		}
	}
	s := checksRepo(t, nil)
	s.write("rdk-managed/pipeline/checks.json", `{"checks": [], "typescript": {}}`)
	if code, out := s.run("matrices.sh"); code == 0 || !strings.Contains(out, "cannot read the list of typescript definitions") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

func TestTheScriptsArguments(t *testing.T) {
	t.Parallel()
	s := fakeChecks(t, nil)
	s.withApps(oneApp, "web")
	for args, want := range map[string]string{
		"": "usage: ", "nope": "usage: ", "add": "usage: ", "add web": "usage: ", "remove web": "usage: ", "add web --dev": "usage: ",
		"add nope react": `there is no typescript definition "nope": there is web`, "build nope": `there is no typescript definition "nope"`, "test ../web": "there is no typescript definition",
		"add web git+https://example.com/x": "is not the name of a package", "add web ../x": "is not the name of a package", "add web --config.x=y": "is not the name of a package",
		"add web x@npm:react@1.0.0": "is not the name of a package", "add web https://example.com/x.tgz": "is not the name of a package", "remove web react@19.0.0": "without a version",
		"add web vite": "vite comes with rdk", "add web --dev vitest@5.0.0": "vitest comes with rdk", "update web happy-dom": "happy-dom comes with rdk",
	} {
		if code, out := s.run("typescript.sh", strings.Fields(args)...); code == 0 || !strings.Contains(out, want) {
			t.Errorf("%q: exit %d, want %q:\n%s", args, code, want, out)
		}
	}
	if s.callsOf("pnpm") != "" {
		t.Errorf("pnpm ran:\n%s", s.log())
	}
}

func TestALockFileThatIsALinkIsNotWrittenTo(t *testing.T) {
	t.Parallel()
	s := fakeChecks(t, nil)
	s.withApps(oneApp, "web")
	lock := filepath.Join(s.repo, "typescript/web/pnpm-lock.yaml")
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../other", lock); err != nil {
		t.Fatal(err)
	}
	if code, out := s.run("typescript.sh", "update", "web"); code == 0 || !strings.Contains(out, "is a link") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	if s.callsOf("pnpm") != "" {
		t.Errorf("pnpm ran:\n%s", s.log())
	}
}

// --- what an app may say of packages ---

func TestAnAppHasNoSettingsForPackages(t *testing.T) {
	t.Parallel()
	pkg := func(more string) string { return `{"name": "web", "private": true` + more + `}` }
	for name, tt := range map[string]struct{ file, content, want string }{
		".npmrc":               {".npmrc", "registry=https://example.com\n", "remove the file"},
		"pnpm-workspace.yaml":  {"pnpm-workspace.yaml", "minimumReleaseAge: 0\n", "remove the file"},
		".pnpmfile.cjs":        {".pnpmfile.cjs", "", "remove the file"},
		".pnpmfile.mjs":        {".pnpmfile.mjs", "", "remove the file"},
		"pnpm":                 {"package.json", pkg(`, "pnpm": {"overrides": {}}`), "pnpm is not used"},
		"overrides":            {"package.json", pkg(`, "overrides": {}`), "overrides is not used"},
		"resolutions":          {"package.json", pkg(`, "resolutions": {}`), "resolutions is not used"},
		"workspaces":           {"package.json", pkg(`, "workspaces": ["x"]`), "workspaces is not used"},
		"rdk's own":            {"package.json", pkg(`, "devDependencies": {"vitest": "5.0.0"}`), "vitest comes with rdk"},
		"rdk's own, hidden":    {"package.json", pkg(`, "peerDependencies": {"vite": "8"}`), "vite comes with rdk"},
		"a list that is not":   {"package.json", pkg(`, "dependencies": ["react"]`), "is not an object"},
		"not JSON":             {"package.json", "{", "cannot be read as JSON"},
		"git":                  {"package.json", pkg(`, "dependencies": {"x": "git+ssh://example.com/x"}`), "x is not a version from the npm registry"},
		"git, for short":       {"package.json", pkg(`, "devDependencies": {"x": "someone/x"}`), "x is not a version from the npm registry"},
		"an address":           {"package.json", pkg(`, "optionalDependencies": {"x": "https://example.com/x.tgz"}`), "x is not a version from the npm registry"},
		"a directory":          {"package.json", pkg(`, "dependencies": {"x": "file:../../x"}`), "x is not a version from the npm registry"},
		"another package":      {"package.json", pkg(`, "dependencies": {"x": "npm:evil@1.0.0"}`), "x is not a version from the npm registry"},
		"no version":           {"package.json", pkg(`, "dependencies": {"x": 1}`), "x is not a version from the npm registry"},
		"no lock file":         {"pnpm-lock.yaml", "", "update web makes one"},
		"a lock file with git": {"pnpm-lock.yaml", "lockfileVersion: '9.0'\npackages:\n  x@git+https://example.com:\n", "something in it that rdk does not accept"},
	} {
		s := fakeChecks(t, nil)
		s.withApps(oneApp, "web")
		if tt.content == "" && name == "no lock file" {
			if err := os.Remove(filepath.Join(s.repo, "typescript/web", tt.file)); err != nil {
				t.Fatal(err)
			}
		} else {
			s.write("typescript/web/"+tt.file, tt.content)
		}
		for _, c := range []string{"ts-lint", "ts-vuln"} {
			if code, out := s.run("code-checks.sh", c); code == 0 || !strings.Contains(out, tt.want) {
				t.Errorf("%s: %s: exit %d, want %q:\n%s", name, c, code, tt.want, out)
			}
		}
		if s.callsOf("pnpm") != "" {
			t.Errorf("%s: pnpm ran:\n%s", name, s.log())
		}
	}
}

// lockFile is one that pnpm wrote, for a package with a package of its own, and one with a
// peer.
const lockFile = `lockfileVersion: '9.0'

settings:
  autoInstallPeers: true
  excludeLinksFromLockfile: false

importers:

  .:
    dependencies:
      '@types/react':
        specifier: 19.3.4
        version: 19.3.4
      is-odd:
        specifier: ^3.0.0
        version: 3.0.1
      react-dom:
        specifier: 19.3.1
        version: 19.3.1(react@19.3.1)

packages:

  '@types/react@19.3.4':
    resolution: {integrity: sha512-HASH==}
    engines: {node: '>=4'}

  is-odd@3.0.1:
    resolution: {integrity: sha512-HASH==}
    engines: {node: '>=4'}
    cpu: [x64]
    os: [linux]

  react-dom@19.3.1:
    resolution: {integrity: sha512-HASH==}
    peerDependencies:
      react: ^19.3.1

snapshots:

  '@types/react@19.3.4':
    dependencies:
      csstype: 3.2.3

  is-odd@3.0.1:
    dependencies:
      is-number: 6.0.0
      strip-ansi-cjs: strip-ansi@6.0.1

  react-dom@19.3.1(react@19.3.1):
    dependencies:
      react: 19.3.1
    optional: true
`

func TestTheTextOfALockFile(t *testing.T) {
	t.Parallel()
	good := strings.ReplaceAll(lockFile, "HASH", strings.Repeat("a", 86))
	check := func(name, text string, pass bool) {
		t.Helper()
		file := filepath.Join(t.TempDir(), "pnpm-lock.yaml")
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command("awk", "-f", "static/scripts/typescript/pnpm-lock.awk", file).CombinedOutput()
		if (err == nil) != pass || pass != (len(out) == 0) {
			t.Errorf("%s: %v, want it to pass: %v\n%s", name, err, pass, out)
		}
	}
	check("what pnpm wrote", good, true)
	check("no packages", "lockfileVersion: '9.0'\n\nsettings:\n  autoInstallPeers: true\n  excludeLinksFromLockfile: false\n\nimporters:\n\n  .: {}\n", true)
	hash := "{integrity: sha512-" + strings.Repeat("a", 86) + "==}"
	for name, change := range map[string][2]string{
		"another version of the file": {"lockfileVersion: '9.0'", "lockfileVersion: '10.0'"},
		"a setting":                   {"autoInstallPeers: true", "autoInstallPeers: false"},
		"an override":                 {"importers:\n", "overrides:\n  is-number: npm:evil@1.0.0\n\nimporters:\n"},
		"a patch":                     {"importers:\n", "patchedDependencies:\n  is-odd: x\n\nimporters:\n"},
		"a part twice":                {"packages:\n", "importers:\n\npackages:\n"},
		"another importer":            {"\npackages:", "\n  ../other: {}\n\npackages:"},
		"a link":                      {"version: 3.0.1\n", "version: link:../x\n"},
		"a file":                      {"version: 3.0.1\n", "version: file:../x\n"},
		"a workspace":                 {"specifier: ^3.0.0", "specifier: workspace:*"},
		"a specifier of git":          {"specifier: ^3.0.0", "specifier: github:x/y"},
		"an alias":                    {"specifier: ^3.0.0", "specifier: npm:evil@1.0.0"},
		"another package's version":   {"version: 3.0.1\n", "version: evil@3.0.1\n"},
		"an address of the package":   {"  is-odd@3.0.1:\n    resolution", "  is-odd@https://example.com/x.tgz:\n    resolution"},
		"git":                         {"is-odd@3.0.1:\n    resolution: " + hash, "is-odd@3.0.1:\n    resolution: {type: git, repo: https://example.com, commit: abc}"},
		"another address":             {"is-odd@3.0.1:\n    resolution: " + hash, "is-odd@3.0.1:\n    resolution: {integrity: sha512-" + strings.Repeat("a", 86) + "==, tarball: https://example.com/x.tgz}"},
		"a directory":                 {"is-odd@3.0.1:\n    resolution: " + hash, "is-odd@3.0.1:\n    resolution: {directory: ../x, type: directory}"},
		"no hash":                     {"is-odd@3.0.1:\n    resolution: " + hash + "\n", "is-odd@3.0.1:\n"},
		"no hash of the last":         {"react-dom@19.3.1:\n    resolution: " + hash + "\n", "react-dom@19.3.1:\n"},
		"a weak hash":                 {"is-odd@3.0.1:\n    resolution: " + hash, "is-odd@3.0.1:\n    resolution: {integrity: sha1-aaaa}"},
		"half a hash":                 {"is-odd@3.0.1:\n    resolution: " + hash, "is-odd@3.0.1:\n    resolution: {integrity: sha512-aaaa==}"},
		"a patched package":           {"  is-odd@3.0.1:\n    dep", "  is-odd@3.0.1(patch_hash=x) :\n    dep"},
		"a link of a package's":       {"is-number: 6.0.0", "is-number: link:../../x"},
		"an address of a package's":   {"is-number: 6.0.0", "is-number: https://example.com/x.tgz"},
		"git of a package's":          {"strip-ansi@6.0.1", "strip-ansi@git+https://example.com/x"},
		"something new":               {"    cpu: [x64]", "    postinstall: x"},
		"a carriage return":           {"is-number: 6.0.0", "is-number: 6.0.0\r"},
	} {
		changed := strings.Replace(good, change[0], change[1], 1)
		if changed == good {
			t.Fatalf("%s: nothing was changed", name)
		}
		check(name, changed, false)
	}
	check("nothing", "", false)
}

func TestACommentThatSwitchesARuleOffHasAReason(t *testing.T) {
	t.Parallel()
	for line, good := range map[string]bool{
		"const x = 1;": true,
		"// oxlint-disable-next-line no-eval -- the text is ours":        true,
		"// eslint-disable-next-line no-eval --- it is ours":             true,
		"/* oxlint-disable no-eval -- it is ours */":                     true,
		"{/* eslint-disable-next-line react/no-danger -- it is ours */}": true,
		"f(); // oxlint-disable-line no-eval -- ours":                    true,
		"// oxlint-disable-next-line no-eval":                            false,
		"// eslint-disable-next-line no-eval --":                         false,
		"/* oxlint-disable */":                                           false,
		"/* oxlint-disable-next-line no-eval -- */ eval(x) -- y;":        false,
		"/* oxlint-disable a -- why */ f(); /* oxlint-disable b */":      false,
		"f(); // oxlint-disable-line no-eval":                            false,
	} {
		cmd := exec.Command("awk", "-f", "static/scripts/typescript/suppressions.awk")
		cmd.Stdin = strings.NewReader("a\n" + line + "\n")
		out, err := cmd.CombinedOutput()
		if (err == nil) != good || !good && !strings.Contains(string(out), ":2: "+line) {
			t.Errorf("%s: %v\n%s", line, err, out)
		}
	}
}

// --- the box ---

// fakeBox is a docker or podman that logs each argument on a line, with run as the test says.
func (s *sandbox) fakeBox(name, ps string) {
	s.t.Helper()
	body := `#!/bin/sh
printf '` + name + ` %s\n' "$1" >>"$CALLS"
case $1 in
ps) ` + ps + ` ;;
image) [ -n "${FAKE_IMAGE:-}" ] || exit 1; echo arm64 ;;
pull) [ -z "${FAKE_PULL:-}" ] || { echo "$FAKE_PULL" >&2; exit 1; } ;;
run) printf 'arg %s\n' "$@" >>"$CALLS"; printf '%b' "${FAKE_RUN:-}"; exit "${FAKE_RUN_CODE:-0}" ;;
esac
`
	if err := testfile.Write(filepath.Join(s.bin, name), []byte(body), 0o755); err != nil {
		s.t.Fatal(err)
	}
}

func boxRepo(t *testing.T) *sandbox {
	t.Helper()
	s := checksRepo(t, nil)
	s.withApps(oneApp, "web")
	s.set("GITHUB_ACTIONS=", "HOME="+s.tmp, "RUNNER_TEMP=")
	return s
}

func TestWhichProgramForContainers(t *testing.T) {
	t.Parallel()
	const down = "echo 'Cannot connect to the daemon' >&2; exit 1"
	for name, tt := range map[string]struct {
		docker, podman string // what ps does; not there if empty
		env            []string
		pass           bool
		want           []string
	}{
		"docker":                  {"exit 0", "exit 0", nil, true, []string{"uses docker\n"}},
		"only podman":             {"", "exit 0", nil, true, []string{"uses podman\n"}},
		"docker is not running":   {down, "exit 0", nil, true, []string{"uses podman\n"}},
		"neither is installed":    {"", "", nil, false, []string{"there is no docker or podman here", "Docker Desktop, Colima", "Podman"}},
		"docker is there only":    {down, "", nil, false, []string{"docker did not answer", "colima start", "Cannot connect to the daemon"}},
		"neither is running":      {down, down, nil, false, []string{"docker and podman did not answer", "podman machine start"}},
		"the image is there":      {"exit 0", "", []string{"FAKE_IMAGE=1"}, true, nil},
		"the image cannot be had": {"exit 0", "", []string{"FAKE_PULL=toomanyrequests"}, false, []string{"could not get the image docker.io/library/node@sha256:", "toomanyrequests"}},
	} {
		s := boxRepo(t)
		s.set(tt.env...)
		if tt.docker != "" {
			s.fakeBox("docker", tt.docker)
		}
		if tt.podman != "" {
			s.fakeBox("podman", tt.podman)
		}
		// Only these two are looked for, so the computer's own docker is not found.
		code, out := s.lib("sleep() { :; }\nread_apps\nstart_work\ntrue_path=$PATH\nPATH=" + s.bin + ":/nowhere\nfor tool in tail bash env rm; do eval \"$tool() { PATH=\\$true_path command $tool \\\"\\$@\\\"; }\"; done\nfind_box\necho \"uses $box_tool\"\n")
		if (code == 0) != tt.pass {
			t.Errorf("%s: exit %d, want it to pass: %v\n%s", name, code, tt.pass, out)
		}
		mustContain(t, name, out, tt.want...)
		if pulled := strings.Contains(s.log(), " pull\n"); pulled != (name != "the image is there" && (tt.pass || name == "the image cannot be had")) {
			t.Errorf("%s: pulled the image: %v\n%s", name, pulled, s.log())
		}
	}
}

// What the box does not have. The real tests put a bad package in it.
func TestTheBoxIsClosed(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"docker", "podman"} {
		s := boxRepo(t)
		s.fakeBox(tool, "exit 0")
		s.set("HTTPS_PROXY=http://user:"+"password@proxy", "GITHUB_TOKEN=planted", "FAKE_IMAGE=1")
		code, out := s.lib("read_apps; start_work; box_tool=" + tool + "\nmkdir \"$work/a\" \"$work/b\"; box \"$work/a\" \"$work/b\" yes x.mjs run\n")
		if code != 0 {
			t.Fatalf("%s: exit %d:\n%s", tool, code, out)
		}
		log := s.log()
		pairs := []string{"--network\narg none", "--cap-drop\narg ALL", "--security-opt\narg no-new-privileges", "--read-only", "--rm", "--pull\narg never", "--memory\narg 2g", "--memory-swap\narg 2g",
			"--pids-limit\narg 1024", "--ulimit\narg fsize=52428800:52428800", "--env\narg HTTPS_PROXY=\n", "--env\narg NO_PROXY=\n", "--env\narg https_proxy=\n", "RDK_WORKER=yes"}
		if tool == "podman" {
			pairs = append(pairs, "--http-proxy=false")
		}
		for _, want := range pairs {
			if !strings.Contains(log, "arg "+want) {
				t.Errorf("%s: there is no %q:\n%s", tool, want, log)
			}
		}
		mustNotContain(t, tool, log, "password", "planted", "arg -v", "--volume", "--privileged", "docker.sock", "arg --user\narg 0:", "arg --user\narg root")
		mounts := regexp.MustCompile(`arg type=bind,src=(\S+),dst=(/w,readonly|/out)(,relabel=private)?\n`).FindAllStringSubmatch(log, -1)
		if len(mounts) != 2 || strings.Count(log, "arg --mount\n") != 2 || mounts[0][2] != "/w,readonly" || mounts[1][2] != "/out" {
			t.Errorf("%s: mounts = %q:\n%s", tool, mounts, log)
		}
		for _, m := range mounts {
			// Colima shares the home directory only.
			if !strings.HasPrefix(m[1], filepath.Join(s.tmp, ".cache/rdk/typescript")+"/") {
				t.Errorf("%s: %s is not in the cache in the home directory", tool, m[1])
			}
		}
		if !regexp.MustCompile(`arg docker\.io/library/node@sha256:[0-9a-f]{64}\narg x\.mjs\narg run\n`).MatchString(log) || !strings.Contains(log, "arg --entrypoint\narg node\n") {
			t.Errorf("%s: it does not run node alone, by the image's hash:\n%s", tool, log)
		}
		if !strings.Contains(log, tool+" rm\n") {
			t.Errorf("%s: a container that goes on is not removed:\n%s", tool, log)
		}
		if left, _ := filepath.Glob(filepath.Join(s.tmp, ".cache/rdk/typescript/work.*")); len(left) != 0 {
			t.Errorf("%s: %v is left", tool, left)
		}
		s.set("FAKE_RUN_CODE=125")
		if code, out := s.lib("read_apps; start_work; box_tool=" + tool + "\nmkdir \"$work/a\" \"$work/b\"; box \"$work/a\" \"$work/b\" no x\n"); code != 1 || !strings.Contains(out, "could not start the container") {
			t.Errorf("%s: exit %d:\n%s", tool, code, out)
		}
	}
}

// What a test or a package prints is no command for GitHub, or for a terminal.
func TestTheBoxGivesGitHubNoCommands(t *testing.T) {
	t.Parallel()
	s := boxRepo(t)
	s.fakeBox("docker", "exit 0")
	s.set("GITHUB_ACTIONS=true", `FAKE_RUN=::error::planted\n::add-path::/x\n\033[31mred\ra\tb\n`)
	stops := map[string]bool{}
	for range 2 {
		code, out := s.lib("read_apps; start_work; box_tool=docker; mkdir \"$work/a\" \"$work/b\"; box \"$work/a\" \"$work/b\" no x || true; echo after\n")
		m := regexp.MustCompile(`(?s)^::stop-commands::(rdk-[0-9a-f]{32})\n(.*)\n::(rdk-[0-9a-f]{32})::\nafter\n$`).FindStringSubmatch(out)
		if code != 0 || m == nil || m[1] != m[3] || !strings.Contains(m[2], "::error::planted\n") {
			t.Fatalf("exit %d:\n%q", code, out)
		}
		if strings.ContainsAny(m[2], "\x1b\r") || !strings.Contains(m[2], "a\tb") {
			t.Errorf("%q", m[2])
		}
		stops[m[1]] = true
	}
	if len(stops) != 2 {
		t.Error("the word that ends it is the same each time, so a package could know it")
	}
	s.set("GITHUB_ACTIONS=")
	if _, out := s.lib("read_apps; start_work; box_tool=docker; mkdir \"$work/a\" \"$work/b\"; box \"$work/a\" \"$work/b\" no x || true\n"); strings.Contains(out, "stop-commands") {
		t.Errorf("on a laptop:\n%s", out)
	}
}

func TestOnlyPlainFilesAreCopiedOut(t *testing.T) {
	t.Parallel()
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("planted"), 0o644); err != nil {
		t.Fatal(err)
	}
	file := func(name, content string) func(string) error {
		return func(dir string) error {
			if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0o755); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644)
		}
	}
	big := func(name string, size int64) func(string) error {
		return func(dir string) error {
			if err := file(name, "")(dir); err != nil {
				return err
			}
			return os.Truncate(filepath.Join(dir, name), size)
		}
	}
	for name, tt := range map[string]struct {
		make []func(dir string) error
		want string // "" if it is copied
	}{
		"files":               {[]func(string) error{file("assets/a-B_1.js", "x"), file(".well-known/security.txt", "y"), file("a@2x+1.png", "")}, ""},
		"a link to a file":    {[]func(string) error{func(d string) error { return os.Symlink(secret, filepath.Join(d, "a.txt")) }}, "neither a file nor a directory"},
		"a link to a place":   {[]func(string) error{func(d string) error { return os.Symlink(filepath.Dir(secret), filepath.Join(d, "assets")) }}, "neither a file nor a directory"},
		"a pipe":              {[]func(string) error{func(d string) error { return syscall.Mkfifo(filepath.Join(d, "a"), 0o644) }}, "neither a file nor a directory"},
		"a hidden file":       {[]func(string) error{file(".env", "x")}, "a name that rdk does not publish"},
		"a name with a space": {[]func(string) error{file("a b.js", "x")}, "a name that rdk does not publish"},
		"a name with a line":  {[]func(string) error{file("a\n::error::x", "x")}, "a name that rdk does not publish"},
		"a name like a flag":  {[]func(string) error{file("-rf", "x")}, "a name that rdk does not publish"},
		"a huge file":         {[]func(string) error{big("a.js", 50<<20+1)}, "more than 50 MB: a.js"},
		"a lot in all":        {[]func(string) error{big("a", 50<<20), big("b", 50<<20), big("c", 50<<20), big("d", 50<<20), file("e", "x")}, "at most 5000 files and 200 MB"},
		"nothing":             {nil, "made no files"},
	} {
		s := boxRepo(t)
		from := t.TempDir()
		for _, f := range tt.make {
			if err := f(from); err != nil {
				t.Fatal(err)
			}
		}
		to := filepath.Join(s.repo, ".rdk/typescript/web")
		code, out := s.lib("copy_out " + from + " " + to + "\necho \"copied $copied\"\n")
		if (code == 0) != (tt.want == "") || !strings.Contains(out, tt.want) || strings.Contains(out, "\n::error::x") {
			t.Errorf("%s: exit %d, want %q:\n%s", name, code, tt.want, out)
		}
		_, err := os.Stat(to)
		if (err == nil) != (tt.want == "") {
			t.Errorf("%s: it is there: %v", name, err == nil)
		}
		if tt.want == "" {
			if b, err := os.ReadFile(filepath.Join(to, "assets/a-B_1.js")); err != nil || string(b) != "x" || !strings.Contains(out, "copied 3 files, 2 bytes") {
				t.Errorf("%s: %v %q\n%s", name, err, b, out)
			}
			if code, out := s.lib("copy_out " + from + " " + to + "\n"); code == 0 || !strings.Contains(out, "is there already") {
				t.Errorf("a second time: exit %d:\n%s", code, out)
			}
		}
	}
}

func TestAnAppsFilesInTheBox(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		make func(app string) error
		want string
	}{
		"a link in src": {func(app string) error { return os.Symlink("/etc/passwd", filepath.Join(app, "src/x.ts")) }, "typescript/web/src/x.ts is neither a file nor a directory"},
		"src is a link": {func(app string) error {
			if err := os.Rename(filepath.Join(app, "src"), filepath.Join(app, "other")); err != nil {
				return err
			}
			return os.Symlink("other", filepath.Join(app, "src"))
		}, "typescript/web/src is neither a file nor a directory"},
		"two service workers": {func(app string) error {
			for _, f := range []string{"src/service-worker.ts", "public/service-worker.js"} {
				if err := os.WriteFile(filepath.Join(app, f), nil, 0o644); err != nil {
					return err
				}
			}
			return nil
		}, "both would be /service-worker.js"},
		// Both would spoil the publishing of the app (publish.sh).
		"public/assets":          {func(app string) error { return os.Mkdir(filepath.Join(app, "public/assets"), 0o755) }, "typescript/web/public/assets would be published among the files with a hash"},
		"public/.rdk":            {func(app string) error { return os.Mkdir(filepath.Join(app, "public/.rdk"), 0o755) }, "typescript/web/public/.rdk has the name of rdk's own files"},
		"public/settings.1.json": {func(app string) error { return os.WriteFile(filepath.Join(app, "public/settings.1.json"), nil, 0o644) }, "typescript/web/public/settings.1.json has a name that rdk keeps for the settings"},
		"public/Settings.b.JSON": {func(app string) error { return os.WriteFile(filepath.Join(app, "public/Settings.b.JSON"), nil, 0o644) }, "typescript/web/public/Settings.b.JSON has a name that rdk keeps"},
		"the sample":             {func(app string) error { return os.WriteFile(filepath.Join(app, "settings.sample.json"), nil, 0o644) }, ""},
		"other files": {func(app string) error {
			for _, f := range []string{".env", "secret.txt", "src/.DS_Store", "vite.config.ts", "tsconfig.json"} {
				if err := os.WriteFile(filepath.Join(app, f), []byte("planted"), 0o644); err != nil {
					return err
				}
			}
			return nil
		}, ""},
	} {
		s := boxRepo(t)
		if err := tt.make(filepath.Join(s.repo, "typescript/web")); err != nil {
			t.Fatal(err)
		}
		code, out := s.lib("read_apps; start_work\ninstall_tools() { mkdir -- \"$1\"; }\ninstall_packages() { :; }\n" +
			"stage_app web \"$work/app-web\"\ncd \"$work/app-web\"; find . -type f | LC_ALL=C sort\ngrep -rl planted . || true\n")
		if (code == 0) != (tt.want == "") || !strings.Contains(out, tt.want) {
			t.Errorf("%s: exit %d, want %q:\n%s", name, code, tt.want, out)
		}
		if want := "./app/index.html\n./app/package.json\n./app/public/icon.svg\n./app/src/app.css\n./app/src/app.test.ts\n./app/src/app.ts\n./app/src/main.ts\n./tsconfig.json\n./vite.config.mjs\n"; tt.want == "" && out != want {
			t.Errorf("%s: the box has\n%swant\n%s", name, out, want)
		}
	}
}

// What typescript.sh dev starts: Vite as closed as a build is, and a relay that is as closed but
// for its port. The real tests put a bad package in it.
func TestTheBoxesOfDevAreClosed(t *testing.T) {
	t.Parallel()
	for _, tool := range []string{"docker", "podman"} {
		s := boxRepo(t)
		s.fakeBox(tool, "exit 0")
		s.set("HTTPS_PROXY=http://user:"+"password@proxy", "GITHUB_TOKEN=planted", "FAKE_IMAGE=1")
		s.write("typescript/web/.env", "planted\n")
		const start = "read_apps; start_work; mkdir \"$work/a\"\n"
		code, out := s.lib(start + "box_tool=" + tool + "\nlive_boxes web \"$work/a\"; wait \"$vite\"; echo \"name=$box_name\"\n")
		if code != 0 {
			t.Fatalf("%s: exit %d:\n%s", tool, code, out)
		}
		name := regexp.MustCompile(`name=(\S+)`).FindStringSubmatch(out)[1]
		runs := strings.Split(s.log(), tool+" run\n")
		if len(runs) != 3 {
			t.Fatalf("%s: %d containers, want 2:\n%s", tool, len(runs)-1, s.log())
		}
		relay, vite := runs[1], runs[2]
		for what, log := range map[string]string{"relay": relay, "vite": vite} {
			mustContain(t, tool+" "+what, log, "arg --cap-drop\narg ALL\n", "arg --security-opt\narg no-new-privileges\n", "arg --read-only\n", "arg --rm\n", "arg --pull\narg never\n",
				"arg --pids-limit\n", "arg --memory\n", "arg --memory-swap\n", "arg --ulimit\narg fsize=52428800:52428800\n", "arg --env\narg HTTPS_PROXY=\n", "arg --entrypoint\narg node\n")
			mustNotContain(t, tool+" "+what, log, "password", "planted", "arg -v", "--volume", "--privileged", "docker.sock", ".env", "arg --user\narg 0:", "arg --user\narg root")
			if (tool == "podman") != strings.Contains(log, "arg --http-proxy=false\n") {
				t.Errorf("%s: %s: --http-proxy:\n%s", tool, what, log)
			}
		}
		mustContain(t, tool, relay, "arg --publish\narg 127.0.0.1:51", ":8080\n", "arg --network\narg "+name+"\n", "arg relay.mjs\n", "arg type=volume,src="+name+",dst=/run/rdk,readonly\n")
		mustContain(t, tool, vite, "arg --network\narg none\n", "arg dev.mjs\n", "arg type=volume,src="+name+",dst=/run/rdk\n")
		mustNotContain(t, tool, vite, "--publish")
		mounts := regexp.MustCompile(`type=bind,\S+`)
		// SELinux is Linux's: on a Mac there is no label.
		label := ""
		if tool == "podman" && runtime.GOOS == "linux" {
			label = ",relabel="
		}
		if got := mounts.FindAllString(relay, -1); len(got) != 1 || !strings.Contains(got[0], "/relay,dst=/w,readonly") {
			t.Errorf("%s: the relay has %q", tool, got)
		}
		got := mounts.FindAllString(vite, -1)
		if len(got) != 3 || !strings.Contains(got[0], "/a,dst=/w,readonly") || !strings.HasPrefix(got[1]+"\n", "type=bind,src="+s.repo+"/typescript/web/src,dst=/w/app/src,readonly"+label) ||
			!strings.HasPrefix(got[2]+"\n", "type=bind,src="+s.repo+"/typescript/web/public,dst=/w/app/public,readonly"+label) {
			t.Errorf("%s: vite has %q", tool, got)
		}
		after := vite[strings.Index(vite, "arg dev.mjs"):]
		if n := strings.Count(after, tool+" rm\n"); n != 2 || !strings.Contains(after, tool+" volume\n") || !strings.Contains(after, tool+" network\n") {
			t.Errorf("%s: not all of it is removed:\n%s", tool, after)
		}

		// A port that is taken in the meantime is not the end, and anything else is.
		for said, want := range map[string]string{
			"driver failed: Bind for 127.0.0.1:5173 failed: port is already allocated":                                                                  "the ports 5173 to 5192 of this computer are all in use",
			"Error: ports are not available: exposing port TCP 127.0.0.1:5173 -> 127.0.0.1:0: listen tcp4 127.0.0.1:5173: bind: address already in use": "are all in use",
			"no Support here": "could not start the relay: no Support here",
		} {
			s.set("FAKE_RUN_CODE=125", "FAKE_RUN="+said+"\\n")
			if code, out := s.lib(start + "box_tool=" + tool + "\nlive_boxes web \"$work/a\"\n"); code != 1 || !strings.Contains(out, want) {
				t.Errorf("%s: %s: exit %d:\n%s", tool, said, code, out)
			}
		}
	}
}

// A virtual machine is not told of every change of a file, so there Vite looks for them.
func TestWhenViteLooksForChanges(t *testing.T) {
	t.Parallel()
	for of, want := range map[string]string{"Linux 6.18.4 Ubuntu 26.04": "no", "Darwin 27.1.0 Ubuntu 26.04": "yes", "Linux 6.18.4 Docker Desktop": "yes", "Linux 6.6.87-microsoft-standard-WSL2 Ubuntu": "yes"} {
		s := boxRepo(t)
		f := strings.SplitN(of, " ", 3)
		code, out := s.lib("uname() { echo '" + f[0] + " " + f[1] + "'; }\ninfo() { echo '" + f[2] + "'; }\nbox_tool=info\nif changes_are_not_told; then echo yes; else echo no; fi\n")
		if code != 0 || out != want+"\n" {
			t.Errorf("%s: exit %d, %q, want %s", of, code, out, want)
		}
	}
}

func TestDevShowsOneApp(t *testing.T) {
	t.Parallel()
	s := checksRepo(t, nil)
	s.withApps(`{"checks": [], "typescript": [{"name": "admin"}, {"name": "web"}]}`, "admin", "web")
	for _, args := range [][]string{{"dev"}, {"dev", "admin", "web"}} {
		if code, out := s.run("typescript.sh", args...); code != 1 || !strings.Contains(out, "dev shows one app: name it") {
			t.Errorf("%v: exit %d:\n%s", args, code, out)
		}
	}
}
