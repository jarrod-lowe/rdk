package pipeline

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Each standard check, with the real tools: something bad fails, and something good
// passes. They download the tools, into the cache that code-checks.sh has on a laptop.

// needTools skips the test if a tool cannot be had, as with no network. With
// RDK_REQUIRE_TOOLS set, as CI should, that is a failure.
func needTools(t *testing.T, names ...string) {
	t.Helper()
	for _, n := range names {
		cmd := exec.Command("static/scripts/install-tool.sh", n)
		cmd.Env = append(os.Environ(), "RUNNER_TEMP=", "GITHUB_ACTIONS=")
		if out, err := cmd.CombinedOutput(); err != nil {
			missing(t, n, string(out))
		}
	}
}

func missing(t *testing.T, tool, why string) {
	t.Helper()
	if os.Getenv("RDK_REQUIRE_TOOLS") != "" {
		t.Fatalf("RDK_REQUIRE_TOOLS is set, and %s cannot be had:\n%s", tool, why)
	}
	t.Skipf("NOT TESTED: %s cannot be had. Set RDK_REQUIRE_TOOLS=1 to make this a failure.\n%s", tool, why)
}

// realRepo is a repository that rdk made, with these files, committed.
func realRepo(t *testing.T, files map[string]string) *sandbox {
	t.Helper()
	s := checksRepo(t, nil)
	for _, fake := range []string{"go", "terraform"} {
		if err := os.Remove(filepath.Join(s.bin, fake)); err != nil {
			t.Fatal(err)
		}
	}
	s.set("RUNNER_TEMP=", "GITHUB_ACTIONS=", "GOFLAGS=-modcacherw")
	s.commit(files)
	return s
}

func (s *sandbox) commit(files map[string]string) {
	s.t.Helper()
	for f, content := range files {
		if strings.HasPrefix(content, "#!") {
			s.exe(f, content)
		} else {
			s.write(f, content)
		}
	}
	gitIn(s.t, s.repo, "add", "-A")
	gitIn(s.t, s.repo, "commit", "-q", "--allow-empty", "-m", "x")
}

// wants runs a check, which must say these, and fail or pass, and change nothing.
func (s *sandbox) wants(check string, pass bool, says ...string) {
	s.t.Helper()
	before := s.status()
	code, out := s.run("code-checks.sh", check)
	if (code == 0) != pass {
		s.t.Errorf("%s: exit %d, want it to pass: %v\n%s", check, code, pass, out)
	}
	mustContain(s.t, check, out, says...)
	if after := s.status(); after != before {
		s.t.Errorf("%s changed files:\n%s", check, after)
	}
}

func (s *sandbox) status() string {
	s.t.Helper()
	cmd := exec.Command("git", "status", "--porcelain", "--ignored")
	cmd.Dir = s.repo
	out, err := cmd.CombinedOutput()
	if err != nil {
		s.t.Fatalf("%v\n%s", err, out)
	}
	return string(out)
}

// privateKey is a new one each time, and in no file of this repository.
func privateKey(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("openssl", "genpkey", "-algorithm", "ed25519").Output()
	if err != nil {
		missing(t, "openssl", err.Error())
	}
	return string(out)
}

func TestRealSecrets(t *testing.T) {
	t.Parallel()
	needTools(t, "betterleaks")
	key := privateKey(t)
	secret := strings.Split(key, "\n")[1]
	s := realRepo(t, map[string]string{"README.md": "# x\n"})
	s.wants("secrets", true, "betterleaks found no secrets")

	// Not committed yet.
	s.write("id.pem", key)
	s.wants("secrets", false, "id.pem:private-key:1", "revoke it first")
	if _, out := s.run("code-checks.sh", "secrets"); strings.Contains(out, secret) {
		t.Error("the secret itself is in the output")
	}
	// Committed, and removed in a later commit. Also in rdk-managed.
	s.commit(map[string]string{"rdk-managed/key.pem": key})
	for _, f := range []string{"id.pem", "rdk-managed/key.pem"} {
		if err := os.Remove(filepath.Join(s.repo, f)); err != nil {
			t.Fatal(err)
		}
	}
	s.commit(nil)
	s.wants("secrets", false, ":id.pem:private-key:1", ":rdk-managed/key.pem:private-key:1")
	_, out := s.run("code-checks.sh", "secrets")
	if strings.Contains(out, secret) {
		t.Error("the secret itself is in the output")
	}
	// As the message says to accept them.
	var accept string
	for line := range strings.Lines(out) {
		if f, ok := strings.CutPrefix(line, "Fingerprint: "); ok {
			accept += "# made for a test\n" + f
		}
	}
	s.commit(map[string]string{".betterleaksignore": accept})
	s.wants("secrets", true)

	// Another branch's is not this one's.
	gitIn(t, s.repo, "checkout", "-q", "-b", "other")
	s.commit(map[string]string{"other.pem": privateKey(t)})
	s.wants("secrets", false, "other.pem")
	gitIn(t, s.repo, "checkout", "-q", "-")
	s.wants("secrets", true)
	// One that is only in a merge commit is.
	gitIn(t, s.repo, "checkout", "-q", "-b", "side")
	s.commit(map[string]string{"side": "x"})
	gitIn(t, s.repo, "checkout", "-q", "-")
	s.commit(map[string]string{"main": "x"})
	gitIn(t, s.repo, "merge", "-q", "--no-commit", "side")
	s.commit(map[string]string{"merged.pem": privateKey(t)})
	s.wants("secrets", false, "merged.pem")
}

func TestRealMarkdown(t *testing.T) {
	t.Parallel()
	needTools(t, "rumdl")
	good := map[string]string{
		"README.md":     "# Title\n\nSee [the docs](docs/a.md), [a part](docs/a.md#the-part) and [below](#more).\n\n## More\n\n" + strings.Repeat("long ", 60) + "end.\n\n- a\n\n- b\n- c\n",
		"docs/a.md":     "# A\n\n## The part\n\nText.\n",
		"testdata/x.md": "bad",
	}
	s := realRepo(t, good)
	s.wants("markdown", true, "2 Markdown files are correct")
	for bad, rule := range map[string]string{
		"# T\n\n[gone](docs/gone.md)\n":       "[MD057]",
		"# T\n\n[no heading](docs/a.md#no)\n": "[MD051]",
		"# T\n\n[no heading here](#no)\n":     "[MD051]",
		"# T\n\n```\nno language\n```\n":      "[MD040]",
	} {
		s.commit(map[string]string{"README.md": bad})
		s.wants("markdown", false, rule, "README.md:3:", "rumdl-disable-next-line")
	}
	s.commit(map[string]string{"README.md": "# T\n\n<!-- it has none -->\n\n<!-- rumdl-disable-next-line MD040 -->\n```\nno language\n```\n"})
	s.wants("markdown", true)
	s.commit(map[string]string{"README.md": "# T\n\n```\nno language\n```\n", ".rumdl.toml": "[global]\ndisable = [\"MD040\"]\n"})
	s.wants("markdown", true, "own settings, .rumdl.toml")
}

func TestRealWorkflows(t *testing.T) {
	t.Parallel()
	needTools(t, "actionlint", "shellcheck", "zizmor")
	s := realRepo(t, nil)
	// The generated workflows, and nothing else.
	spec := sample()
	spec.Checks = append(spec.Checks, "go-vuln")
	s.commit(map[string]string{SecurityWorkflowPath: string(render(t, spec).outside[SecurityWorkflowPath])})
	s.wants("workflows", true)

	const head = "name: mine\non: push\npermissions: {}\njobs:\n  a:\n    runs-on: ubuntu-latest\n    steps:\n"
	s.commit(map[string]string{".github/workflows/mine.yml": head + "      - run: echo \"${{ nope.x }}\"\n"})
	s.wants("workflows", false, `undefined variable "nope"`)
	s.commit(map[string]string{".github/workflows/mine.yml": head + "      - run: echo $HOME/*\n"})
	s.wants("workflows", false, "shellcheck reported issue")
	s.commit(map[string]string{".github/workflows/mine.yml": head + "      - uses: actions/setup-go@v7\n"})
	s.wants("workflows", false, "unpinned-uses")
	s.commit(map[string]string{".github/workflows/mine.yml": head + "      - uses: actions/setup-go@v7 # zizmor: ignore[unpinned-uses] a test\n"})
	s.wants("workflows", true)
	// An action of the project's own.
	s.commit(map[string]string{".github/actions/a/action.yml": "name: a\ndescription: a\nruns:\n  using: composite\n  steps:\n    - shell: bash\n      run: echo ${{ github.event.issue.title }}\n"})
	s.wants("workflows", false, "template-injection")
	if err := os.RemoveAll(filepath.Join(s.repo, ".github")); err != nil {
		t.Fatal(err)
	}
	s.commit(map[string]string{".github/CODEOWNERS": "* @me\n"})
	s.wants("workflows", true, "no workflows for zizmor")
}

func TestRealShell(t *testing.T) {
	t.Parallel()
	needTools(t, "shellcheck", "shfmt")
	hooks := map[string]string{}
	for _, h := range Hooks() {
		hooks[h.Path()] = string(h.Content)
	}
	s := realRepo(t, hooks)
	s.wants("shell", true, "6 shell scripts are correct and formatted")
	s.commit(map[string]string{"hooks/check": "#!/usr/bin/env bash\nrm $1\n"})
	s.wants("shell", false, "SC2086", "hooks/check")
	s.commit(map[string]string{"hooks/check": "#!/usr/bin/env bash\n# shellcheck disable=SC2086 # it is one word\nrm $1\n"})
	s.wants("shell", true)
	s.commit(map[string]string{"hooks/check": "#!/usr/bin/env bash\nif true; then\n    echo x\nfi\n"})
	s.wants("shell", false, "-    echo x\n+  echo x")
	s.commit(map[string]string{".editorconfig": "root = true\n[*]\nindent_style = space\nindent_size = 4\n"})
	s.wants("shell", true, "own settings, .editorconfig")
	// A file that sources another, from where it is.
	s.commit(map[string]string{"lib/a.sh": "#!/usr/bin/env bash\n# shellcheck source=b.sh\n. ./lib/b.sh\necho \"$b\"\n", "lib/b.sh": "# shellcheck shell=bash\nexport b=1\n"})
	s.wants("shell", true)
}

func TestRealGoLint(t *testing.T) {
	t.Parallel()
	needTools(t, "golangci-lint")
	const mod = "module example.com/x\n\ngo 1.26\n"
	s := realRepo(t, map[string]string{
		"go.mod": mod, "a/a.go": "package a\n\n// F is one.\nfunc F() int { return 1 }\n",
		"rdk-managed/lambda/a/main.go": "package main\n\nimport \"os\"\n\nfunc main() { os.Chdir(\"x\") }\n",
		"empty/go.mod":                 "module example.com/empty\n\ngo 1.26\n",
	})
	s.wants("go-lint", true, "it has no Go packages of its own yet", "found nothing, in 1 of the Go modules")
	for bad, says := range map[string]string{
		"package a\n\nimport \"os\"\n\n// F is one.\nfunc F() { os.Chdir(\"x\") }\n":                            "(errcheck)",
		"package a\n\n// F is one.\nfunc  F() {}\n":                                                             "(gofmt)",
		"package a\n\nimport \"fmt\"\n\n// F is one.\nfunc F() { fmt.Printf(\"%d\", \"x\") }\n":                 "(govet)",
		"package a\n\nimport \"os\"\n\n// F is one.\nfunc F() {\n\tos.Chdir(\"x\") //nolint:errcheck\n}\n":      "(nolintlint)",
		"package a\n\nimport \"crypto/md5\"\n\n// F is one.\nfunc F(b []byte) [16]byte { return md5.Sum(b) }\n": "(gosec)",
		"package a\n\n// F is one.\nfunc F() { undefined() }\n":                                                 "undefined: undefined",
	} {
		s.commit(map[string]string{"a/a.go": bad})
		s.wants("go-lint", false, says, "a/a.go:", "these Go modules, or could not check them: go.mod")
	}
	s.commit(map[string]string{"a/a.go": "package a\n\nimport \"os\"\n\n// F is one.\nfunc F() {\n\tos.Chdir(\"x\") //nolint:errcheck // a test\n}\n"})
	s.wants("go-lint", true)
	s.commit(map[string]string{"a/a.go": "package a\n\nimport \"os\"\n\n// F is one.\nfunc F() { os.Chdir(\"x\") }\n", ".golangci.yml": "version: \"2\"\nlinters:\n  default: none\n  enable: [govet]\n"})
	s.wants("go-lint", true, "own settings, .golangci.yml")
}

func TestRealGoVuln(t *testing.T) {
	t.Parallel()
	db, err := filepath.Abs("testdata/vulndb")
	if err != nil {
		t.Fatal(err)
	}
	mod := func(version string) string {
		return "module example.com/x\n\ngo 1.26\n\nrequire golang.org/x/text " + version + "\n"
	}
	const calls = "package main\n\nimport \"golang.org/x/text/language\"\n\nfunc main() { _, _, _ = language.ParseAcceptLanguage(\"en\") }\n"
	s := realRepo(t, map[string]string{"go.mod": mod("v0.3.6"), "main.go": calls})
	s.set("GOVULNDB=file://" + db)
	tidy := func() {
		t.Helper()
		cmd := exec.Command("go", "mod", "tidy")
		cmd.Dir = s.repo
		if out, err := cmd.CombinedOutput(); err != nil {
			missing(t, "golang.org/x/text", string(out))
		}
		s.commit(nil)
	}
	tidy()
	if code, out := s.run("code-checks.sh", "go-vuln"); code != 0 && strings.Contains(out, "could not be checked") {
		missing(t, "govulncheck", out)
	}
	s.wants("go-vuln", false, "GO-2021-0113: Out-of-bounds read", "golang.org/x/text@v0.3.6", "go get golang.org/x/text@v0.3.7", "x.main -> language.ParseAcceptLanguage")
	s.commit(map[string]string{".govulncheck-accept": "GO-2021-0113 " + time.Now().UTC().AddDate(0, 0, 9).Format("2006-01-02") + " a test\n"})
	s.wants("go-vuln", true, "GO-2021-0113 is accepted until")
	s.commit(map[string]string{".govulncheck-accept": "GO-2021-0113 2021-12-31 a test\n"})
	s.wants("go-vuln", false, "it was accepted until 2021-12-31, which has passed")
	// Used, and not reached.
	s.commit(map[string]string{".govulncheck-accept": "", "main.go": "package main\n\nimport \"golang.org/x/text/language\"\n\nfunc main() { _ = language.English }\n"})
	s.wants("go-vuln", true, "nothing to do: GO-2021-0113")
	s.commit(map[string]string{"go.mod": mod("v0.3.7"), "main.go": calls})
	tidy()
	s.wants("go-vuln", true)
	// A database that does not answer, and code that does not build, are not all right.
	s.commit(map[string]string{"main.go": "package main\n\nfunc main() { undefined() }\n"})
	s.wants("go-vuln", false, "could not be checked for vulnerabilities: go.mod")
	s.commit(map[string]string{"main.go": calls})
	s.set("GOVULNDB=file:///nowhere")
	s.wants("go-vuln", false, "could not be checked for vulnerabilities: go.mod")
}

func TestRealGoTestModules(t *testing.T) {
	t.Parallel()
	s := realRepo(t, map[string]string{"go.mod": "module example.com/x\n\ngo 1.26\n", "a.go": "package x\n"})
	s.wants("go-test", true)
	s.commit(map[string]string{"go.mod": "module example.com/x\n\ngo 1.26\n\nrequire golang.org/x/text v0.3.7\n"})
	s.wants("go-test", false, "-require golang.org/x/text v0.3.7", "run go mod tidy here")
}

// The root module is a small one, as rdk's needs the whole of the definitions: the golden
// projects are checked with theirs (TestGoldenProjectsPassTheirChecks).
func TestRealTerraform(t *testing.T) {
	t.Parallel()
	needTools(t, "terraform", "tflint", "tflint-ruleset-aws", "trivy")
	const good = "variable \"rdk\" {\n  type = string\n}\n\noutput \"name\" {\n  value = \"x\"\n}\n"
	s := realRepo(t, map[string]string{
		"terraform/m/main.tf":        good,
		"rdk-managed/terraform/m.tf": "module \"m\" {\n  source = \"../../terraform/m\"\n  rdk    = \"x\"\n}\n",
	})
	s.wants("terraform", true, "The configuration is valid", "the Terraform modules are correct")
	// There is no provider, and so no lock file.
	for bad, says := range map[string][]string{
		"variable \"rdk\" {\n  type    = string\n    default = \"x\"\n}\n": {"-    default = \"x\"", "says terraform fmt: see above"},
		strings.Replace(good, "rdk", "other", 1):                           {"Unsupported argument", "says terraform init: see above"},
		good + "\noutput \"bad\" {\n  value = var.nope\n}\n":               {"undeclared input variable", "says terraform validate: see above"},
		good + "\nmodule \"gone\" {\n  source = \"./gone\"\n}\n":           {"terraform init"},
	} {
		s.commit(map[string]string{"terraform/m/main.tf": bad})
		s.wants("terraform", false, append(says, "tflint-ignore")...)
	}
	s.commit(map[string]string{"terraform/m/main.tf": good})

	// With resources the root module needs the AWS provider, which is large, and the
	// golden projects' tests have it. Here these are in a module that nothing calls.
	s.commit(map[string]string{"terraform/n/main.tf": "resource \"aws_instance\" \"x\" {\n  instance_type = \"t2.bogus\"\n  metadata_options {\n    http_tokens = \"required\"\n  }\n  root_block_device {\n    encrypted = true\n  }\n}\n"})
	s.wants("terraform", false, `"t2.bogus" is an invalid value as instance_type`, "says tflint: see above")
	group := func(comment string) string {
		return "resource \"aws_security_group\" \"x\" {\n  description = \"x\"\n}\n\n" +
			"resource \"aws_vpc_security_group_ingress_rule\" \"x\" {\n  security_group_id = aws_security_group.x.id\n  description       = \"x\"\n  ip_protocol       = \"tcp\"\n  from_port         = 22\n  to_port           = 22\n\n" + comment + "  cidr_ipv4 = \"0.0.0.0/0\"\n}\n"
	}
	s.commit(map[string]string{"terraform/n/main.tf": group("")})
	s.wants("terraform", false, "AWS-0107 (HIGH)", "says trivy: see above")
	s.commit(map[string]string{"terraform/n/main.tf": group("  # A test.\n  #trivy:ignore:AWS-0107\n")})
	s.wants("terraform", true)
	s.commit(map[string]string{"terraform/n/main.tf": group(""), ".trivyignore": "AWS-0107\n"})
	s.wants("terraform", true, "own .trivyignore")
	// What rdk does not ask for.
	s.commit(map[string]string{"terraform/n/main.tf": "resource \"aws_sqs_queue\" \"x\" {\n  name = \"x\"\n}\n"})
	s.wants("terraform", true)
}

// Two checks that want the same tool, and nothing is there yet.
func TestRealToolInstalledTwiceAtOnce(t *testing.T) {
	t.Parallel()
	needTools(t, "shellcheck")
	home := t.TempDir()
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			cmd := exec.Command("static/scripts/install-tool.sh", "shellcheck")
			cmd.Env = append(os.Environ(), "RUNNER_TEMP="+home)
			var said strings.Builder
			cmd.Stderr = &said
			path, err := cmd.Output()
			if err != nil {
				t.Errorf("%v\n%s", err, said.String())
				return
			}
			if out, err := exec.Command(strings.TrimSpace(string(path)), "--version").CombinedOutput(); err != nil || !strings.Contains(string(out), "version: 0.12.0") {
				t.Errorf("%v\n%s", err, out)
			}
		})
	}
	wg.Wait()
	if left, _ := filepath.Glob(filepath.Join(home, "rdk-tools", "*")); len(left) != 1 {
		t.Errorf("there is %v, want one", left)
	}
}

// rdk's own rules take what rdk adds to OpenAPI, and still find mistakes.
func TestRealOpenAPI(t *testing.T) {
	t.Parallel()
	needTools(t, "vacuum")
	good := openAPIDocument(t)
	s := realRepo(t, nil)
	const file = "api/openapi.yaml"
	s.commit(map[string]string{file: good, "rdk-managed/pipeline/checks.json": `{"checks": ["openapi"], "openapi": ["api/openapi.yaml"]}`})
	s.wants("openapi", true, "using rdk's settings", "1 OpenAPI documents are correct")
	for rule, change := range map[string][2]string{
		"required-fields-defined":         {"required: [ids]", "required: [idz]"},
		"oas3-valid-schema-example":       {"example: a", "example: 3"},
		"oas3-schema":                     {"operationId: getThread", "operationIdx: getThread"},
		"oas3-operation-security-defined": {"security: [{ aws: [] }]", "security: [{ gcp: [] }]"},
	} {
		if !strings.Contains(good, change[0]) {
			t.Fatalf("the document has no %q", change[0])
		}
		s.commit(map[string]string{file: strings.Replace(good, change[0], change[1], 1)})
		s.wants("openapi", false, rule, "openapi.yaml:", "x-lint-ignore")
	}
	s.commit(map[string]string{file: strings.Replace(good, "required: [ids]", "x-lint-ignore: required-fields-defined\n      required: [idz]", 1)})
	s.wants("openapi", true)
	s.commit(map[string]string{file: strings.Replace(good, "required: [ids]", "required: [idz]", 1), ".vacuum.yaml": "extends: [[vacuum:oas, off]]\nrules: { oas3-schema: error }\n"})
	s.wants("openapi", true, "own settings, .vacuum.yaml")
}

func openAPIDocument(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
