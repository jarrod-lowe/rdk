package pipeline

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/jarrod-lowe/rdk/internal/codecheck"
	"github.com/jarrod-lowe/rdk/internal/testfile"
)

// The logic of the standard checks, with fake tools: what each looks at, whose settings
// it uses, and that it fails when its tool cannot run. real_checks_test.go has the tools.

// fakeTool logs what it was asked, and does what the test says.
const fakeTool = `#!/bin/sh
echo "$(basename "$0") $*" >> "$CALLS"
env | grep -E "^($LOOK_FOR)=" >> "$CALLS"
echo "$FAKE_SAYS"
case " $FAKE_FAILS " in *" $(basename "$0")=$1 "* | *" $(basename "$0") "*) exit "${FAKE_CODE:-1}" ;; esac
`

// fakeChecks is a repository with these files, all tracked and committed, where every tool
// is a fake.
func fakeChecks(t *testing.T, files map[string]string) *sandbox {
	t.Helper()
	s := checksRepo(t, nil)
	for f, content := range files {
		s.write(f, content)
	}
	gitIn(t, s.repo, "add", "-A")
	gitIn(t, s.repo, "commit", "-qm", "x")
	for _, r := range toolTable(t) {
		if err := testfile.Write(filepath.Join(s.bin, r.name), []byte(fakeTool), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := testfile.Write(filepath.Join(s.bin, "go"), []byte(fakeGoList), 0o755); err != nil {
		t.Fatal(err)
	}
	s.exe("rdk-managed/pipeline/install-tool.sh", "#!/bin/sh\n[ \"$FAKE_FAILS\" != install ] || { echo 'no download' >&2; exit 1; }\necho "+s.bin+"/$1\n")
	s.set("LOOK_FOR=none", "GITHUB_ACTIONS=")
	return s
}

const fakeGoList = `#!/bin/sh
case "$1 $2" in
"list -f") printf 'example.com/x example.com/x\nexample.com/x example.com/x/a\nexample.com/x example.com/x/rdk-managed/lambda/a\n' ;;
"env GOVERSION") echo go1.99.1 ;;
esac
`

// calls are the lines of the log that begin with one of the words.
func (s *sandbox) callsOf(tool string) string {
	var out []string
	for line := range strings.Lines(s.log()) {
		if strings.HasPrefix(line, tool+" ") {
			out = append(out, strings.TrimSuffix(line, "\n"))
		}
	}
	return strings.Join(out, "\n")
}

// everySort is a file for each check to look at.
var everySort = map[string]string{
	"README.md": "# x\n", "x.sh": "#!/bin/sh\n", "go.mod": "module example.com/x\n",
	"terraform/m/main.tf": "", "rdk-managed/terraform/main.tf.json": "{}",
	"api/openapi.yaml": "", "rdk-managed/pipeline/checks.json": `{"checks": ["openapi"], "openapi": ["api/openapi.yaml"]}`,
}

var downloadedChecks = []codecheck.Name{codecheck.GoLint, codecheck.Markdown, codecheck.OpenAPI, codecheck.Secrets, codecheck.Shell, codecheck.Terraform, codecheck.Workflows}

func TestACheckWhoseToolCannotRunFails(t *testing.T) {
	t.Parallel()
	for _, c := range downloadedChecks {
		s := fakeChecks(t, everySort)
		if code, out := s.run("code-checks.sh", string(c)); code != 0 {
			t.Errorf("%s: exit %d when nothing is wrong:\n%s", c, code, out)
		}
		s.set("FAKE_FAILS=install")
		if code, out := s.run("code-checks.sh", string(c)); code == 0 || !strings.Contains(out, "no download") {
			t.Errorf("%s passed without its tool:\n%s", c, out)
		}
	}
}

// Whichever tool of a check it is that finds something, the check fails, and ends with how
// to go on. A crash looks the same.
func TestEveryToolOfACheckCounts(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		check codecheck.Name
		tool  string
		ends  string
	}{
		{codecheck.GoLint, "golangci-lint", "//nolint:<linter> // <reason>"},
		{codecheck.Markdown, "rumdl", "rumdl-disable-next-line"},
		{codecheck.OpenAPI, "vacuum", ".vacuum.yaml"},
		{codecheck.Secrets, "betterleaks", ".betterleaksignore"},
		{codecheck.Shell, "shellcheck", "# shellcheck disable="},
		{codecheck.Shell, "shfmt", "# shellcheck disable="},
		{codecheck.Terraform, "terraform=fmt", "tflint-ignore"},
		{codecheck.Terraform, "terraform=-chdir=rdk-managed/terraform", "tflint-ignore"},
		{codecheck.Terraform, "tflint", "tflint-ignore"},
		{codecheck.Terraform, "trivy", "#trivy:ignore:<id>"},
		{codecheck.Workflows, "actionlint", ".github/actionlint.yaml"},
		{codecheck.Workflows, "zizmor", "# zizmor: ignore[<rule>]"},
	} {
		for _, exit := range []string{"1", "2", "139"} {
			s := fakeChecks(t, everySort)
			s.set("FAKE_FAILS="+tt.tool, "FAKE_CODE="+exit, "FAKE_SAYS=what it says")
			code, out := s.run("code-checks.sh", string(tt.check))
			lines := strings.Split(strings.TrimSpace(out), "\n")
			if last := lines[len(lines)-1]; code == 0 || !strings.HasPrefix(last, "error: ") || !strings.Contains(last, tt.ends) || !strings.Contains(out, "what it says") {
				t.Errorf("%s, when %s exits with %s: exit %d, and the last line should have %q:\n%s", tt.check, tt.tool, exit, code, tt.ends, out)
			}
		}
	}
}

func TestChecksPassWhenThereIsNothingToLookAt(t *testing.T) {
	t.Parallel()
	for check, says := range map[codecheck.Name]string{
		codecheck.GoLint: "no go.mod is tracked", codecheck.GoVuln: "no go.mod is tracked",
		codecheck.Markdown: "git tracks no Markdown files", codecheck.Shell: "git tracks no shell scripts",
		codecheck.OpenAPI:   "this repository has no API",
		codecheck.Terraform: "there is no terraform directory", codecheck.Workflows: "git tracks nothing in .github",
	} {
		// What there is, is where they do not look, or not tracked.
		s := fakeChecks(t, map[string]string{".gitignore": "/new*\n", "testdata/a.md": "x", "vendor/v/b.md": "x", "c/testdata/c.sh": "#!/bin/sh\n", "testdata/go.mod": "module x\n"})
		gitIn(t, s.repo, "rm", "-q", "-r", "--cached", ".github")
		s.write("new.md", "x")
		s.write("new.sh", "#!/bin/sh\n")
		code, out := s.run("code-checks.sh", string(check))
		if code != 0 || !strings.Contains(out, says) || s.log() != "" {
			t.Errorf("%s: exit %d, want %q and no tool:\n%s%s", check, code, says, out, s.log())
		}
	}
}

func TestChecksFailOutsideARepository(t *testing.T) {
	t.Parallel()
	for _, c := range []codecheck.Name{codecheck.GoLint, codecheck.GoVuln, codecheck.Markdown, codecheck.Secrets, codecheck.Shell, codecheck.Workflows} {
		s := fakeChecks(t, everySort)
		if err := os.RemoveAll(filepath.Join(s.repo, ".git")); err != nil {
			t.Fatal(err)
		}
		s.set("GIT_CEILING_DIRECTORIES=" + filepath.Dir(s.repo))
		if code, out := s.run("code-checks.sh", string(c)); code == 0 || !strings.Contains(out, "error: git c") {
			t.Errorf("%s: exit %d:\n%s", c, code, out)
		}
	}
}

func TestWhatTheChecksLookAt(t *testing.T) {
	t.Parallel()
	s := fakeChecks(t, map[string]string{
		"README.md": "x", "a b/c.md": "x", "-d.md": "x", "docs/testdata/e.md": "x", "vendor/f.md": "x", "gone.md": "x",
		"x.sh": "echo\n", "y.bash": "", "bin/env": "#!/usr/bin/env bash\n", "bin/plain": "#! /bin/sh -e\n", "bin/s": "#!/usr/bin/env -S bash -e\n",
		"z.sh": "#!/bin/zsh\n", "p": "#!/usr/bin/env python3\n", "text": "bash\n", "testdata/t.sh": "", "picture": "\x89\x00\x01#!/bin/sh",
		"go.mod":                       "module example.com/x\n",
		".github/workflows/mine.yaml":  "x",
		".github/workflows/deep/n.yml": "x", ".github/actions/a/action.yml": "x",
	})
	if err := os.Symlink("README.md", filepath.Join(s.repo, "link.md")); err != nil {
		t.Fatal(err)
	}
	gitIn(t, s.repo, "add", "-A")
	if err := os.Remove(filepath.Join(s.repo, "gone.md")); err != nil {
		t.Fatal(err)
	}
	var out string
	for _, c := range []codecheck.Name{codecheck.Markdown, codecheck.Shell, codecheck.Workflows, codecheck.GoLint} {
		code, o := s.run("code-checks.sh", string(c))
		if out += o; code != 0 {
			t.Fatalf("%s: exit %d:\n%s", c, code, o)
		}
	}
	mustContain(t, "output", out, "z.sh is for another shell, so it was skipped")
	for tool, want := range map[string]string{
		"rumdl":         "rumdl check --no-cache --color never --isolated --disable MD013,MD076 -- -d.md README.md a b/c.md",
		"shellcheck":    "shellcheck -x -P SCRIPTDIR --color=never --norc -- ./bin/env ./bin/plain ./bin/s ./x.sh ./y.bash",
		"shfmt":         "shfmt -d -i 2 -ci -- ./bin/env ./bin/plain ./bin/s ./x.sh ./y.bash",
		"actionlint":    "actionlint -no-color -shellcheck " + s.bin + "/shellcheck -pyflakes= .github/workflows/mine.yaml .github/workflows/rdk-security.yml .github/workflows/rdk.yml",
		"zizmor":        "zizmor --offline --no-progress --color never --min-severity medium .github",
		"golangci-lint": "golangci-lint run --allow-parallel-runners --color never --config " + s.repo + "/rdk-managed/pipeline/config/golangci.yml . ./a",
	} {
		if got := s.callsOf(tool); got != want {
			t.Errorf("%s was asked\n%s\nwant\n%s", tool, got, want)
		}
	}
}

func TestTheRepositorysOwnSettingsWin(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		check      codecheck.Name
		file, tool string
		want, not  string
	}{
		{codecheck.GoLint, ".golangci.yml", "golangci-lint", "--config @/.golangci.yml ", "rdk-managed"},
		{codecheck.GoLint, ".golangci.toml", "golangci-lint", "--config @/.golangci.toml ", "rdk-managed"},
		{codecheck.Markdown, ".rumdl.toml", "rumdl", " --config .rumdl.toml ", "--disable"},
		{codecheck.Markdown, ".markdownlint.json", "rumdl", " --config .markdownlint.json ", "--isolated"},
		{codecheck.OpenAPI, ".vacuum.yaml", "vacuum", " --ruleset @/.vacuum.yaml ", "config/vacuum.yml"},
		{codecheck.OpenAPI, ".spectral.yaml", "vacuum", " --ruleset @/.spectral.yaml ", "config/vacuum.yml"},
		{codecheck.Secrets, ".betterleaks.toml", "betterleaks", " --config .betterleaks.toml", "\x00"},
		{codecheck.Secrets, ".gitleaks.toml", "betterleaks", " --config .gitleaks.toml", "\x00"},
		{codecheck.Shell, ".shellcheckrc", "shellcheck", " --color=never -- ", "--norc"},
		{codecheck.Shell, ".editorconfig", "shfmt", "shfmt -d -- ", "-i 2"},
		{codecheck.Terraform, ".tflint.hcl", "tflint", "--config=@/.tflint.hcl", "rdk-managed"},
		{codecheck.Terraform, "trivy.yaml", "trivy", " --config trivy.yaml ", "--severity"},
		{codecheck.Workflows, ".github/zizmor.yml", "zizmor", " --config .github/zizmor.yml ", "\x00"},
		{codecheck.Workflows, "zizmor.yml", "zizmor", " --config zizmor.yml ", "\x00"},
	} {
		s := fakeChecks(t, everySort)
		_, out := s.run("code-checks.sh", string(tt.check))
		mustContain(t, "output", out, "using rdk's settings")
		mustNotContain(t, tt.tool, s.callsOf(tt.tool), strings.ReplaceAll(tt.want, "@", s.repo))
		_ = os.Remove(s.calls)
		s.write(tt.file, "")
		code, out := s.run("code-checks.sh", string(tt.check))
		if code != 0 || !strings.Contains(out, "using this repository's own settings, "+tt.file) {
			t.Errorf("%s: exit %d:\n%s", tt.file, code, out)
		}
		mustContain(t, tt.tool, s.callsOf(tt.tool), strings.ReplaceAll(tt.want, "@", s.repo))
		mustNotContain(t, tt.tool, s.callsOf(tt.tool), tt.not)
	}
}

// What a laptop has in its environment would give it other results than the pipeline.
func TestSettingsInTheEnvironmentAreNotUsed(t *testing.T) {
	t.Parallel()
	for check, names := range map[codecheck.Name][]string{
		codecheck.GoLint: {"GOLANGCI_LINT_CACHE"}, codecheck.Markdown: {"RUMDL_CONFIG"},
		codecheck.OpenAPI: {"VACUUM_RULESET", "VACUUM_SKIP_CHECK"},
		codecheck.Secrets: {"BETTERLEAKS_CONFIG", "GITLEAKS_CONFIG_TOML"}, codecheck.Shell: {"SHELLCHECK_OPTS"},
		codecheck.Terraform: {"TF_CLI_ARGS_validate", "TF_VAR_x", "TF_WORKSPACE", "TFLINT_CONFIG_FILE", "TRIVY_SEVERITY"},
		codecheck.Workflows: {"ZIZMOR_MIN_SEVERITY", "GH_TOKEN", "GITHUB_TOKEN", "SHELLCHECK_OPTS"},
	} {
		s := fakeChecks(t, everySort)
		s.set("LOOK_FOR=" + strings.Join(names, "|"))
		for _, n := range names {
			s.set(n + "=mine")
		}
		code, out := s.run("code-checks.sh", string(check))
		if code != 0 || strings.Contains(s.log(), "=mine") {
			t.Errorf("%s: exit %d:\n%s%s", check, code, out, s.log())
		}
	}
}

func TestExitCodesThatMeanNothingToLookAt(t *testing.T) {
	t.Parallel()
	s := fakeChecks(t, everySort)
	s.set("FAKE_FAILS=zizmor", "FAKE_CODE=3")
	if code, out := s.run("code-checks.sh", "workflows"); code != 0 || !strings.Contains(out, "no workflows for zizmor") {
		t.Errorf("zizmor: exit %d:\n%s", code, out)
	}
	s.set("FAKE_FAILS=golangci-lint", "FAKE_CODE=5")
	if code, out := s.run("code-checks.sh", "go-lint"); code != 0 || !strings.Contains(out, "no Go packages of its own yet") {
		t.Errorf("golangci-lint: exit %d:\n%s", code, out)
	}
}

// --- secrets ---

func TestSecretsLooksInTheWholeHistoryAndWhatIsNotCommitted(t *testing.T) {
	t.Parallel()
	s := fakeChecks(t, map[string]string{".gitignore": "ignored\n", "old": "x", "staged": "x", "deleted": "x"})
	const git = `betterleaks git --log-opts --full-history --diff-merges=remerge HEAD . --no-banner --no-color --redact=100 --verbose --legacy-print --validation=false`
	// The fake installer is a change. Without it, nothing is.
	gitIn(t, s.repo, "commit", "-qam", "y")
	if code, out := s.run("code-checks.sh", "secrets"); code != 0 || s.callsOf("betterleaks") != git {
		t.Errorf("exit %d:\n%s\n%s", code, out, s.log())
	}
	_ = os.Remove(s.calls)
	s.write("ignored", "x")
	s.write("a new one", "x")
	s.write("staged", "y")
	gitIn(t, s.repo, "add", "staged")
	s.write("old", "y")
	if err := os.Remove(filepath.Join(s.repo, "deleted")); err != nil {
		t.Fatal(err)
	}
	code, out := s.run("code-checks.sh", "secrets")
	if want := git + "\nbetterleaks dir ./a new one ./old ./staged" + strings.TrimPrefix(git, "betterleaks git --log-opts --full-history --diff-merges=remerge HEAD ."); code != 0 || s.callsOf("betterleaks") != want {
		t.Errorf("exit %d:\n%s\n%s\nwant\n%s", code, out, s.log(), want)
	}
	for _, sub := range []string{"betterleaks=git", "betterleaks=dir"} {
		s.set("FAKE_FAILS=" + sub)
		if code, _ := s.run("code-checks.sh", "secrets"); code == 0 {
			t.Errorf("%s failed, and the check passed", sub)
		}
	}
}

func TestSecretsNeedsTheHistory(t *testing.T) {
	t.Parallel()
	s := fakeChecks(t, map[string]string{"a": "x"})
	gitIn(t, s.repo, "commit", "-qam", "y")
	shallow := filepath.Join(t.TempDir(), "shallow")
	gitIn(t, s.repo, "clone", "-q", "--depth", "1", "file://"+s.repo, shallow)
	s.repo = shallow
	if code, out := s.run("code-checks.sh", "secrets"); code != 0 || !strings.Contains(out, "git fetch --unshallow") {
		t.Errorf("on a laptop: exit %d:\n%s", code, out)
	}
	_ = os.Remove(s.calls)
	s.set("GITHUB_ACTIONS=true")
	if code, out := s.run("code-checks.sh", "secrets"); code == 0 || !strings.Contains(out, "::error::the checkout has only a part of the history") || s.log() != "" {
		t.Errorf("in the pipeline: exit %d:\n%s", code, out)
	}
}

func TestSecretsBeforeTheFirstCommit(t *testing.T) {
	t.Parallel()
	s := checksRepo(t, nil)
	if err := testfile.Write(filepath.Join(s.bin, "betterleaks"), []byte(fakeTool), 0o755); err != nil {
		t.Fatal(err)
	}
	s.exe("rdk-managed/pipeline/install-tool.sh", "#!/bin/sh\necho "+s.bin+"/$1\n")
	if code, out := s.run("code-checks.sh", "secrets"); code != 0 || !strings.Contains(out, "no commits yet") || !strings.HasPrefix(s.log(), "betterleaks dir ") {
		t.Errorf("exit %d:\n%s%s", code, out, s.log())
	}
}

// --- terraform ---

func TestTerraformCheckIsOfflineAndWritesNothing(t *testing.T) {
	t.Parallel()
	s := fakeChecks(t, everySort)
	s.write(".trivyignore", "AWS-0001 # mine")
	s.set("LOOK_FOR=TF_DATA_DIR|TF_PLUGIN_CACHE_DIR|HTTPS_PROXY|GIT_ALLOW_PROTOCOL|CHECKPOINT_DISABLE|TFLINT_PLUGIN_DIR", "HTTPS_PROXY=")
	code, out := s.run("code-checks.sh", "terraform")
	if code != 0 || !strings.Contains(out, "with this repository's own .trivyignore, beside rdk's") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	mustContain(t, "calls", s.log(),
		"terraform fmt -check -diff -recursive -no-color terraform\n",
		"terraform -chdir=rdk-managed/terraform init -backend=false -lockfile=readonly -input=false -no-color\n",
		"terraform -chdir=rdk-managed/terraform validate -no-color\n",
		"--skip-check-update --skip-version-check --disable-telemetry ", " --severity HIGH,CRITICAL terraform\n",
		"\nHTTPS_PROXY=http://127.0.0.1:9\n", "\nGIT_ALLOW_PROTOCOL=none\n", "TF_DATA_DIR="+os.TempDir(), "\nCHECKPOINT_DISABLE=1\n",
		"\nTFLINT_PLUGIN_DIR="+s.bin+"\n")
	// The runner is thrown away, and a laptop keeps the provider.
	mustNotContain(t, "calls", s.log(), "TF_PLUGIN_CACHE_DIR")
	home := t.TempDir()
	s.set("RUNNER_TEMP=", "XDG_CACHE_HOME="+home)
	if code, out := s.run("code-checks.sh", "terraform"); code != 0 {
		t.Errorf("exit %d:\n%s", code, out)
	}
	mustContain(t, "calls", s.log(), "TF_PLUGIN_CACHE_DIR="+home+"/rdk/tools/terraform-providers\n")
}

func TestTerraformCheckNeedsTheRootModule(t *testing.T) {
	t.Parallel()
	s := fakeChecks(t, map[string]string{"terraform/m/main.tf": ""})
	if err := os.RemoveAll(filepath.Join(s.repo, "rdk-managed", "terraform")); err != nil {
		t.Fatal(err)
	}
	if code, out := s.run("code-checks.sh", "terraform"); code == 0 || !strings.Contains(out, "run rdk apply") {
		t.Errorf("exit %d:\n%s", code, out)
	}
}

// --- go-vuln ---

const (
	vulnHead = `{"config":{"protocol_version":"v1.0.0","scan_level":"symbol","scan_mode":"source"}}
{"SBOM":{"go_version":"go1.99.1"}}
{"progress":{"message":"looking"}}
`
	vulnOne = `{"osv":{"id":"GO-2099-0001","summary":"A bad\tthing"}}
{"finding":{"osv":"GO-2099-0001","fixed_version":"v1.2.3","trace":[{"module":"example.com/dep","version":"v1.0.0"}]}}
{"finding":{"osv":"GO-2099-0001","fixed_version":"v1.2.3","trace":[{"module":"example.com/dep","version":"v1.0.0","package":"example.com/dep/p","function":"Bad"},{"module":"example.com/x","package":"example.com/x","function":"main"}]}}
`
	vulnUnreached = `{"osv":{"id":"GO-2099-0002","summary":"Far away"}}
{"finding":{"osv":"GO-2099-0002","fixed_version":"","trace":[{"module":"example.com/far","version":"v1.0.0"}]}}
`
	vulnStdlib = `{"osv":{"id":"GO-2099-0003","details":"No summary"}}
{"finding":{"osv":"GO-2099-0003","fixed_version":"v1.99.2","trace":[{"module":"stdlib","version":"v1.99.1","package":"net/http","receiver":"*Client","function":"Do"},{"module":"example.com/x","package":"example.com/x","function":"main"}]}}
`
)

// vulnRepo has modules, and a go whose install makes a govulncheck that answers with the
// file govulncheck.json of the module, or of the root.
func vulnRepo(t *testing.T, modules ...string) *sandbox {
	t.Helper()
	s := checksRepo(t, nil)
	fake := `#!/bin/sh
echo "$(basename "$PWD"): go $* ($GOTOOLCHAIN)" >> "$CALLS"
case "$1 $2" in
"list ./...") [ -e empty ] || echo example.com/x ;;
"env GOVERSION") echo "${FAKE_GOVERSION:-go1.99.1}" ;;
"install "*)
  [ -z "$FAKE_NO_INSTALL" ] || exit 1
  cat >"$GOBIN/govulncheck" <<'X'
#!/bin/sh
echo "govulncheck $*" >> "$CALLS"
cat govulncheck.json
exit "${FAKE_VULN_CODE:-0}"
X
  chmod +x "$GOBIN/govulncheck" ;;
esac
`
	if err := testfile.Write(filepath.Join(s.bin, "go"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, m := range modules {
		s.write(filepath.Join(m, "go.mod"), "module x\n")
		s.write(filepath.Join(m, "govulncheck.json"), vulnHead)
	}
	gitIn(t, s.repo, "add", "-A")
	s.set("GITHUB_ACTIONS=", "GOVULNDB=")
	return s
}

// govulncheckVersion is the one in the script, which scripts/update-versions.sh raises.
func govulncheckVersion(t *testing.T) string {
	t.Helper()
	raw, err := static.ReadFile("static/scripts/checks/go-vuln.sh")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^version=(v\d+\.\d+\.\d+)$`).FindSubmatch(raw)
	if m == nil {
		t.Fatal("go-vuln.sh has no exact version of govulncheck")
	}
	return string(m[1])
}

func TestGoVulnFailsForWhatTheCodeReaches(t *testing.T) {
	t.Parallel()
	s := vulnRepo(t, ".")
	code, out := s.run("code-checks.sh", "go-vuln")
	if code != 0 || !strings.HasSuffix(out, "the code reaches no vulnerability that is not accepted\n") {
		t.Errorf("none: exit %d:\n%s", code, out)
	}
	// In JSON it exits with 0 whatever it finds.
	mustContain(t, "calls", s.log(), "go install golang.org/x/vuln/cmd/govulncheck@"+govulncheckVersion(t)+" (go1.99.1+auto)", "govulncheck -format json ./...\n")

	s.write("govulncheck.json", vulnHead+vulnUnreached)
	if code, out = s.run("code-checks.sh", "go-vuln"); code != 0 || strings.Count(out, "GO-2099-0002") != 1 || !strings.Contains(out, "nothing to do: GO-2099-0002\n") {
		t.Errorf("not reached: exit %d:\n%s", code, out)
	}

	s.write("govulncheck.json", vulnHead+vulnOne+vulnUnreached+vulnStdlib)
	code, out = s.run("code-checks.sh", "go-vuln")
	if code == 0 {
		t.Errorf("reached, and it passed:\n%s", out)
	}
	mustContain(t, "output", out,
		"GO-2099-0001: A bad thing\n", "in example.com/dep@v1.0.0, which the module of go.mod uses",
		"go get example.com/dep@v1.2.3, then go mod tidy", "the code reaches it: x.main -> p.Bad", "https://pkg.go.dev/vuln/GO-2099-0001",
		"GO-2099-0003: No summary\n", "fixed in Go 1.99.2: raise the go line of go.mod", "x.main -> http.*Client.Do",
		"nothing to do: GO-2099-0002\n", "error: the code reaches vulnerabilities: GO-2099-0001 GO-2099-0003.", ".govulncheck-accept: its id, the last day")
	// Installed once.
	if n := strings.Count(s.log(), "go install"); n != 1 {
		t.Errorf("govulncheck was installed %d times", n)
	}
	s.set("GOVULNDB=file:///db")
	_, _ = s.run("code-checks.sh", "go-vuln")
	mustContain(t, "calls", s.log(), "govulncheck -db file:///db -format json ./...\n")
}

// A module with another Go version needs a govulncheck that can read its code.
func TestGoVulnIsBuiltWithTheProjectsGo(t *testing.T) {
	t.Parallel()
	s := vulnRepo(t, ".")
	for version, want := range map[string]string{
		"go1.99.2": "(go1.99.2+auto)", "go1.99.3 X:something": "(go1.99.3+auto)", "devel go1.100-abc": "(local+auto)",
	} {
		s.set("FAKE_GOVERSION=" + version)
		if code, out := s.run("code-checks.sh", "go-vuln"); code != 0 {
			t.Errorf("%s: exit %d:\n%s", version, code, out)
		}
		mustContain(t, "calls", s.log(), "go install golang.org/x/vuln/cmd/govulncheck@"+govulncheckVersion(t)+" "+want)
	}
}

func TestGoVulnFailsWhenItDoesNotKnow(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		json string
		env  string
		want string
	}{
		"a crash":                       {vulnHead, "FAKE_VULN_CODE=2", "could not look"},
		"a crash after a finding":       {vulnHead + vulnOne, "FAKE_VULN_CODE=1", "could not look"},
		"nothing":                       {"", "", "cannot read"},
		"cut off":                       {vulnHead + vulnOne[:200], "", "cannot read"},
		"not JSON":                      {"panic: x\n", "", "cannot read"},
		"no list of modules":            {strings.Split(vulnHead, "\n")[0], "", "cannot read"},
		"no settings":                   {strings.Split(vulnHead, "\n")[1], "", "cannot read"},
		"another sort of scan":          {strings.Replace(vulnHead, "symbol", "module", 1), "", "cannot read"},
		"a finding of nothing":          {vulnHead + strings.SplitN(vulnOne, "\n", 2)[1], "", "cannot read"},
		"a finding with no trace":       {vulnHead + `{"osv":{"id":"GO-1"}}{"finding":{"osv":"GO-1"}}`, "", "cannot read"},
		"govulncheck cannot be made":    {vulnHead, "FAKE_NO_INSTALL=1", "could not be checked"},
		"a scan that is of two answers": {vulnHead + vulnHead, "", "cannot read"},
	} {
		s := vulnRepo(t, "m", "ok")
		s.write("m/govulncheck.json", tt.json)
		if tt.env != "" {
			s.set(tt.env)
		}
		code, out := s.run("code-checks.sh", "go-vuln")
		if code == 0 || !strings.Contains(out, tt.want) || !strings.Contains(out, "error: these Go modules could not be checked for vulnerabilities: m") {
			t.Errorf("%s: exit %d, want a failure with %q:\n%s", name, code, tt.want, out)
		}
	}
}

func TestGoVulnAcceptsForATime(t *testing.T) {
	t.Parallel()
	day := func(days int) string { return time.Now().UTC().AddDate(0, 0, days).Format("2006-01-02") }
	run := func(accept string) (int, string) {
		s := vulnRepo(t, ".", "other")
		s.write("govulncheck.json", vulnHead+vulnOne)
		s.write("other/govulncheck.json", vulnHead+vulnUnreached)
		s.write(".govulncheck-accept", accept)
		return s.run("code-checks.sh", "go-vuln")
	}
	for name, accept := range map[string]string{
		"until later":     "GO-2099-0001 " + day(30) + " no release has the fix\n",
		"the last day":    "# why\n\nGO-2099-0001 " + day(0) + " no release has the fix\n",
		"with a CR":       "GO-2099-0001 " + day(1) + " a reason\r\n",
		"no last newline": "GO-2099-0001\t" + day(1) + "  a reason",
	} {
		if code, out := run(accept); code != 0 || !strings.Contains(out, "GO-2099-0001 is accepted until ") || strings.Contains(out, "can go") {
			t.Errorf("%s: exit %d:\n%s", name, code, out)
		}
	}
	if code, out := run("GO-2099-0001 " + day(-1) + " a reason\n"); code == 0 || !strings.Contains(out, "it was accepted until "+day(-1)+", which has passed") {
		t.Errorf("after the last day: exit %d:\n%s", code, out)
	}
	// Another one is not accepted by it, and a line for nothing is mentioned.
	code, out := run("GO-2099-0009 " + day(9) + " a reason\nGO-2099-0002 " + day(9) + " a reason\n")
	if code == 0 || !strings.Contains(out, ".govulncheck-accept has GO-2099-0009, which the code does not reach") || !strings.Contains(out, "has GO-2099-0002, which") {
		t.Errorf("another: exit %d:\n%s", code, out)
	}
	for name, line := range map[string]string{
		"no date":         "GO-2099-0001 no release has the fix",
		"no reason":       "GO-2099-0001 " + day(9),
		"only spaces":     "GO-2099-0001 " + day(9) + "   ",
		"another date":    "GO-2099-0001 31/12/2099 a reason",
		"no such day":     "GO-2099-0001 2099-02-30 a reason",
		"no such month":   "GO-2099-0001 2099-13-01 a reason",
		"an id of others": "CVE-2099-0001 " + day(9) + " a reason",
		"only an id":      "GO-2099-0001",
		"twice":           "GO-2099-0001 " + day(9) + " a\nGO-2099-0001 " + day(99) + " b",
		"a good one too":  "GO-2099-0001 " + day(9) + " a reason\nnonsense",
	} {
		if code, out := run(line + "\n"); code == 0 || !strings.Contains(out, "error: .govulncheck-accept cannot be used") || !strings.Contains(out, ".govulncheck-accept:") {
			t.Errorf("%s: exit %d:\n%s", name, code, out)
		}
	}
}

func TestGoTestWantsTidyModulesThatAreWhatTheyWere(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ fails, want string }{{"tidy", "run go mod tidy here, and commit the result"}, {"verify", "error: these Go modules failed: go.mod"}} {
		s := goTestRepo(t, "go.mod")
		if err := testfile.Write(filepath.Join(s.bin, "go"), []byte("#!/bin/sh\necho \"go $*\" >>\"$CALLS\"\n[ \"$1\" != list ] || echo x\n[ \"$2\" != "+tt.fails+" ]\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		gitIn(t, s.repo, "add", "-A")
		if code, out := s.run("code-checks.sh", "go-test"); code == 0 || !strings.Contains(out, tt.want) || strings.Contains(s.log(), "go test") {
			t.Errorf("%s: exit %d:\n%s%s", tt.fails, code, out, s.log())
		}
	}
}

// --- the workflows ---

func TestSecurityWorkflow(t *testing.T) {
	t.Parallel()
	spec := sample() // no kind of it asks for go-vuln
	raw := render(t, spec).outside[SecurityWorkflowPath]
	if raw == nil {
		t.Fatal("it is not there")
	}
	var w struct {
		On struct {
			Schedule []struct {
				Cron string `yaml:"cron"`
			} `yaml:"schedule"`
		} `yaml:"on"`
		Permissions map[string]string `yaml:"permissions"`
		Concurrency any               `yaml:"concurrency"`
		Jobs        map[string]job    `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &w); err != nil {
		t.Fatal(err)
	}
	if len(w.On.Schedule) != 1 || w.On.Schedule[0].Cron != "43 17 * * 1" || !strings.Contains(string(raw), "\n  workflow_dispatch:\n") {
		t.Errorf("on = %+v", w.On)
	}
	if len(w.Permissions) != 0 || w.Concurrency != nil || len(w.Jobs) != 4 {
		t.Errorf("%+v", w)
	}
	for name, want := range map[string]struct {
		uses        string
		check       any
		permissions map[string]string
	}{
		"go-vuln":            {"code-checks", "go-vuln", map[string]string{"contents": "read"}},
		"ts-vuln":            {"code-checks", "ts-vuln", map[string]string{"contents": "read"}},
		"vulnerable-actions": {"vulnerable-actions", nil, map[string]string{"contents": "read"}},
		"rdk-release":        {"rdk-release", nil, map[string]string{"contents": "read", "issues": "write"}},
	} {
		j := w.Jobs[name]
		if !maps.Equal(j.Permissions, want.permissions) || len(j.Steps) != 2 || j.If != "" || j.Needs != nil ||
			j.Steps[0].With["persist-credentials"] != false || j.Steps[1].Uses != "./rdk-managed/pipeline/actions/"+want.uses || j.Steps[1].With["check"] != want.check {
			t.Errorf("%s = %+v", name, j)
		}
	}
	// The same versions of the actions as the other workflow has.
	for _, u := range usesLines(string(raw)) {
		if !strings.HasPrefix(u[0], "./") && !slices.Contains(usesLines(string(workflow)), u) {
			t.Errorf("%v is not in the main workflow", u)
		}
	}
	spec.Environments = nil
	if out := render(t, spec).outside; len(out) != 0 {
		t.Errorf("with no environment there is %v", keys(out))
	}
}

func TestOnlyTheSearchForSecretsGetsTheWholeHistory(t *testing.T) {
	t.Parallel()
	j := parseWorkflow(t).Jobs["code-checks"]
	if got := j.Steps[0].With["fetch-depth"]; got != "${{ matrix.check != 'secrets' && 1 || 0 }}" {
		t.Errorf("fetch-depth = %v", got)
	}
}

// A pull request's run may read a cache, and only main's may write one. Nothing that is
// deployed comes from a cache of the checks.
func TestCachesOfTheChecks(t *testing.T) {
	t.Parallel()
	type action struct {
		Runs struct {
			Steps []step `yaml:"steps"`
		} `yaml:"runs"`
	}
	r := render(t, sample())
	for _, name := range []string{"apply", "bootstrap-check", "build", "check", "plan", "setup"} {
		if raw := string(r.managed["pipeline/actions/"+name+"/action.yml"]); strings.Contains(raw, "actions/cache") {
			t.Errorf("the action %s has a cache", name)
		}
	}
	var a action
	if err := yaml.Unmarshal(r.managed["pipeline/actions/code-checks/action.yml"], &a); err != nil {
		t.Fatal(err)
	}
	var paths []any
	for _, s := range a.Runs.Steps {
		switch {
		case strings.HasPrefix(s.Uses, "actions/setup-go@"):
			// Its own cache would have the build job's key.
			if s.With["cache"] != false {
				t.Errorf("setup-go = %+v", s)
			}
		case strings.HasPrefix(s.Uses, "actions/cache/restore@"):
			for _, k := range []string{"key", "restore-keys"} {
				if v, _ := s.With[k].(string); !strings.HasPrefix(v, "rdk-${{ inputs.check }}-") {
					t.Errorf("%s = %v, want one for each check", k, v)
				}
			}
			paths = append(paths, s.With["path"])
		case strings.HasPrefix(s.Uses, "actions/cache/save@"):
			if !strings.Contains(s.If, "&& github.ref == 'refs/heads/main' &&") {
				t.Errorf("a cache is saved if %s", s.If)
			}
			paths = append(paths, s.With["path"])
		case strings.HasPrefix(s.Uses, "actions/cache"):
			t.Errorf("%s saves a cache wherever it runs", s.Uses)
		}
	}
	if len(paths) != 2 || paths[0] != paths[1] {
		t.Fatalf("paths = %v", paths)
	}
	// Downloaded tools are checked every time, and not kept.
	if p := paths[0].(string); strings.Count(p, "rdk-tools") != 1 || !strings.Contains(p, "/rdk-tools/govulncheck-*") {
		t.Errorf("paths = %s", p)
	}
}

// --- openapi ---

func TestOpenAPILooksAtTheDocumentsOfTheAPIs(t *testing.T) {
	t.Parallel()
	const list = "rdk-managed/pipeline/checks.json"
	s := fakeChecks(t, map[string]string{"api/a.yaml": "", "api/b.json": "", "api/of-nobody.yaml": "", "vacuum.conf.yaml": "errors: true",
		list: `{"checks": ["openapi"], "openapi": ["api/a.yaml", "api/b.json"]}`})
	code, out := s.run("code-checks.sh", "openapi")
	got := regexp.MustCompile(`--config \S+/options.yaml`).ReplaceAllString(s.callsOf("vacuum"), "--config OPTIONS")
	if want := "vacuum lint --config OPTIONS --ruleset " + s.repo + "/rdk-managed/pipeline/config/vacuum.yml --remote=false --no-update-check --functions " + s.repo + "/rdk-managed/pipeline/config/vacuum-functions --no-banner --no-style --no-clip --details --min-score 0 -- ./api/a.yaml ./api/b.json"; code != 0 || got != want {
		t.Errorf("exit %d, and vacuum was asked\n%s\nwant\n%s\n%s", code, got, want, out)
	}
	for name, content := range map[string]string{"no such file": `{"checks": [], "openapi": ["api/c.yaml"]}`, "not a list": `{"checks": [], "openapi": "api/a.yaml"}`, "damaged": "<<<<"} {
		s.write(list, content)
		if code, out := s.run("code-checks.sh", "openapi"); code == 0 || !strings.Contains(out, "run rdk apply") {
			t.Errorf("%s: exit %d:\n%s", name, code, out)
		}
	}
}
