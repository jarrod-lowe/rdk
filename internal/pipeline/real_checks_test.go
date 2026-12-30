package pipeline

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/goccy/go-yaml"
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

// The check takes what rdk adds to OpenAPI, stops at a mistake, and shows how to accept one. What
// each rule finds is in TestEveryOpenAPIRuleFindsItsMistake.
func TestRealOpenAPI(t *testing.T) {
	t.Parallel()
	needTools(t, "vacuum")
	good := openAPIDocument(t)
	s := realRepo(t, nil)
	const file = "api/openapi.yaml"
	change := func(from, to string) map[string]string {
		return map[string]string{file: replaceOnce(t, good, from, to)}
	}
	s.commit(map[string]string{file: good, "rdk-managed/pipeline/checks.json": `{"checks": ["openapi"], "openapi": ["api/openapi.yaml"]}`})
	s.wants("openapi", true, "using rdk's settings", "\n1 OpenAPI documents are correct\n")

	s.commit(change("required: [ids]", "required: [idz]"))
	s.wants("openapi", false, "required-fields-defined", "openapi.yaml:", "x-lint-ignore")
	s.commit(change("required: [ids]", "x-lint-ignore: required-fields-defined\n      required: [idz]"))
	s.wants("openapi", true)
	// One of rdk's own rules, and one that looks at what a $ref leads to.
	s.commit(change("size: { type: integer }\n        labels: { type: array, items: { type: string } }", "size: { type: integer }\n        labels: { type: array, x-lint-ignore: rdk-array-items }"))
	s.wants("openapi", true)
	s.commit(change("maxItems: 5, items", "x-lint-ignore: owasp-array-limit, items"))
	s.wants("openapi", true)

	// A warning passes, and is not lost when all the checks run and only the last line is shown.
	s.commit(change("    Word: {", "    Lost: { type: string }\n    Lost2: { type: string }\n    Word: {"))
	const says = "1 OpenAPI documents are correct, with 2 warnings: to see them, run code-checks.sh openapi"
	s.wants("openapi", true, "oas3-unused-component", says)
	if code, out := s.run("code-checks.sh"); code != 0 || !strings.Contains(out, "passed  openapi: "+says) {
		t.Errorf("all the checks: exit %d:\n%s", code, out)
	}

	bad := change("required: [ids]", "required: [idz]")
	bad[".vacuum.yaml"] = "extends: [[vacuum:oas, off]]\nrules: { oas3-schema: error }\n"
	s.commit(bad)
	s.wants("openapi", true, "own settings, .vacuum.yaml")
}

// openAPIMistake is one mistake: from, which is in the good document, becomes to.
type openAPIMistake struct {
	from, to string
	v30      bool // in the document as OpenAPI 3.0 has it
}

// openAPIMistakes has a mistake for each rule in config/vacuum.yml, by the rule's name.
var openAPIMistakes = map[string]openAPIMistake{
	"allof-conflicts":                    {from: "    Word: {", to: "    Both: { allOf: [{ type: object, properties: { a: { type: string } } }, { type: object, properties: { a: { type: integer } } }] }\n    Word: {"},
	"duplicated-entry-in-enum":           {from: "enum: [red, blue]", to: "enum: [red, red]"},
	"info-license-spdx":                  {from: `version: "1" }`, to: `version: "1", license: { name: X, identifier: MIT, url: "https://example.com" } }`},
	"no-eval-in-markdown":                {from: "summary: Make a thread", to: "summary: Make a thread\n      description: eval(1)"},
	"no-request-body":                    {from: "operationId: listThreads", to: `operationId: listThreads` + "\n" + `      requestBody: { $ref: "#/components/requestBodies/Change" }`},
	"no-script-tags-in-markdown":         {from: "summary: Make a thread", to: "summary: Make a thread\n      description: <script>x</script>"},
	"nullable-enum-contains-null":        {from: "type: { type: string, enum", to: "type: { type: string, nullable: true, enum", v30: true},
	"oas-missing-type":                   {from: "subject: { type: string }", to: "subject: { description: What it is about }"},
	"oas-schema-check":                   {from: "minimum: 1, maximum: 5", to: "minimum: 5, maximum: 1"},
	"oas3-document-relationships":        {from: "description: Done }", to: "description: Done, links: { next: { operationId: nobody } } }"},
	"oas3-example-external-check":        {from: "description: How many,", to: `description: How many, examples: { a: { value: 1, externalValue: "https://example.com/a" } },`},
	"oas3-operation-security-defined":    {from: "security: [{ aws: [] }]", to: "security: [{ gcp: [] }]"},
	"oas3-parameter-description":         {from: "description: How many, ", to: ""},
	"oas3-schema":                        {from: "operationId: getThread", to: "operationIdx: getThread"},
	"oas3-server-variable-default":       {from: "paths:\n", to: `servers: [{ url: "https://{h}.example.com", variables: { h: { default: c, enum: [a, b] } } }]` + "\npaths:\n", v30: true},
	"oas3-unused-component":              {from: "    Word: {", to: "    Lost: { type: string }\n    Word: {"},
	"oas3-valid-schema-example":          {from: "example: a", to: "example: 3"},
	"operation-description":              {from: "      summary: One thread\n", to: ""},
	"operation-operationId":              {from: "      operationId: getThread\n", to: ""},
	"operation-operationId-unique":       {from: "operationId: getThread", to: "operationId: makeThread"},
	"operation-operationId-valid-in-url": {from: "operationId: getThread", to: "operationId: get thread"},
	"operation-parameters":               {from: "{ name: score,", to: "{ name: size,"},
	"operation-success-response":         {from: "        \"204\": { description: Done }\n", to: ""},
	"operation-tag-defined":              {from: "tags: [threads]", to: "tags: [thread]"},
	"owasp-array-limit":                  {from: "maxItems: 5, ", to: ""},
	"owasp-string-limit":                 {from: ", maxLength: 20 }, example", to: " }, example"},
	"path-declarations-must-exist":       {from: "  /v1/{path+}:", to: "  /v1/{}/x:"},
	"path-item-refs":                     {from: "  /v1/{path+}:", to: `  /v1/other: { get: { $ref: "#/paths/~1v1~1threads/get" } }` + "\n  /v1/{path+}:"},
	"path-keys-no-trailing-slash":        {from: "  /v1/threads:\n", to: "  /v1/threads/:\n"},
	"path-not-include-query":             {from: "  /v1/threads:\n", to: "  /v1/threads?a=b:\n"},
	"rdk-array-items":                    {from: "labels: { type: array, items: { type: string } }", to: "labels: { type: array }"},
	"rdk-error-reply":                    {from: "        4XX: { $ref: \"#/components/responses/Problem\" }\n", to: ""},
	"rdk-reply-content":                  {from: `description: The thread, content: { application/json: { schema: { $ref: "#/components/schemas/Thread" } } } }`, to: "description: The thread }"},
	"rdk-request-integer-limit":          {from: ", minimum: 1, maximum: 9", to: ""},
	"required-fields-defined":            {from: "required: [ids]", to: "required: [idz]"},
	"typed-enum":                         {from: "enum: [red, blue]", to: "enum: [red, 3]"},
}

// moreOpenAPIMistakes are other ways to make some of them: each place where a request can have no
// limit, and each form of a reply.
var moreOpenAPIMistakes = []struct {
	rule string
	openAPIMistake
}{
	{"owasp-string-limit", openAPIMistake{from: ", maxLength: 10 }", to: " }"}},                                                                        // a path's own parameter
	{"owasp-string-limit", openAPIMistake{from: "items: { type: string, maxLength: 20 }", to: "items: { type: string }"}},                              // in a list of a body
	{"owasp-string-limit", openAPIMistake{from: "additionalProperties: { type: string, maxLength: 4 }", to: "additionalProperties: { type: string }"}}, // in a map of a body
	{"owasp-string-limit", openAPIMistake{from: ", maxLength: 9 }", to: " }"}},                                                                         // one that may be null
	{"owasp-array-limit", openAPIMistake{from: "maxItems: 3, ", to: ""}},
	{"owasp-array-limit", openAPIMistake{from: "schema: { type: integer, enum: [1, 2] }", to: "schema: { type: array, items: { type: boolean } }"}}, // a parameter
	{"rdk-request-integer-limit", openAPIMistake{from: "schema: { type: string, maxLength: 10 }", to: "schema: { type: integer }"}},                 // a path's own parameter
	{"rdk-request-integer-limit", openAPIMistake{from: ", minimum: 1, maximum: 5", to: ""}},                                                         // in a body, may be null
	{"rdk-request-integer-limit", openAPIMistake{from: ", maximum: 5", to: ""}},
	{"rdk-request-integer-limit", openAPIMistake{from: "minimum: 1, maximum: 5", to: "allOf: [{ minimum: 1 }]"}},
	{"rdk-request-integer-limit", openAPIMistake{from: "minimum: 1, maximum: 5", to: "exclusiveMaximum: 5"}},
	{"rdk-request-integer-limit", openAPIMistake{from: "additionalProperties: { type: string, maxLength: 4 }", to: "additionalProperties: { type: integer }"}},
	{"rdk-request-integer-limit", openAPIMistake{from: "minimum: 1, maximum: 5", to: "exclusiveMinimum: false, exclusiveMaximum: false", v30: true}}, // no limits in 3.0
	{"rdk-request-integer-limit", openAPIMistake{from: "notes: { type: object, additionalProperties: { type: string, maxLength: 4 } }", to: "notes: { oneOf: [{ type: integer }, { type: boolean }] }"}},
	{"rdk-array-items", openAPIMistake{from: "notes: { type: object, additionalProperties: { type: string, maxLength: 4 } }", to: "example: { type: array, maxItems: 2 }"}}, // a field called example
	{"rdk-array-items", openAPIMistake{from: "    Word: {", to: "    Lost: { type: array }\n    Word: {"}},
	{"rdk-reply-content", openAPIMistake{from: `description: Made, content: { application/json: { schema: { $ref: "#/components/schemas/Thread" } } } }`, to: "description: Made }"}},
	{"rdk-reply-content", openAPIMistake{from: `description: The threads, content: { application/json: { schema: { type: array, items: { $ref: "#/components/schemas/Thread" } } } } }`, to: "description: The threads }"}}, // by a $ref
	{"oas-missing-type", openAPIMistake{from: `description: The thread, content: { application/json: { schema: { $ref: "#/components/schemas/Thread" } } } }`, to: "description: The thread, content: { application/json: { schema: {} } } }"}},
	{"rdk-array-items", openAPIMistake{from: `maxItems: 3, items: { $ref: "#/components/schemas/Word" }`, to: "maxItems: 3"}},
	{"rdk-error-reply", openAPIMistake{from: "        \"204\": { description: Done }\n        \"404\": { description: There is no such thread }\n", to: "        \"204\": { description: Done }\n        5XX: { description: A fault }\n"}},
	{"operation-description", openAPIMistake{from: "      description: What to change\n", to: ""}}, // a request's body
}

// goodOpenAPI are changes that the rules have nothing to say about.
var goodOpenAPI = []openAPIMistake{
	{},
	{v30: true},
	// What looks like a schema and is only data.
	{from: "notes: { type: object, additionalProperties: { type: string, maxLength: 4 }", to: "notes: { type: object, example: { type: array }, default: { type: integer }, x-was: { type: array }, additionalProperties: { type: string, maxLength: 9 }"},
	{from: "size: { type: integer }", to: "size: { type: integer }\n        any: { type: object, enum: [{ type: array }], example: { type: array } }"},
	// The limits are in the schema that an allOf adds to.
	{from: `type: [integer, "null"], minimum: 1, maximum: 5`, to: "type: integer, description: x, allOf: [{ type: integer, minimum: 1, maximum: 5 }]"},
	{from: `type: [integer, "null"], minimum: 1, maximum: 5 }`, to: `type: integer, description: x, allOf: [{ $ref: "#/components/schemas/Priority" }] }` + "\n        rest: { $ref: \"#/components/schemas/Rest\" }\n    Priority: { type: integer, enum: [1, 2] }\n    Rest:\n      type: object\n      properties:"},
	{from: "labels: { type: array, items: { type: string } }", to: "labels: { type: array, description: x, allOf: [{ type: array, items: { type: string } }] }"},
	{from: "notes: { type: object, additionalProperties: { type: string, maxLength: 4 } }", to: "notes: { description: x, allOf: [{ type: string, maxLength: 4 }] }"},
	{from: "minimum: 1, maximum: 5", to: "minimum: 1, exclusiveMinimum: true, maximum: 5", v30: true},
	{from: "minimum: 1, maximum: 5", to: "exclusiveMinimum: 0, exclusiveMaximum: 6"},
	{from: "labels: { type: array, items: { type: string } }", to: "labels: { type: array, prefixItems: [{ type: string }] }"},
	{from: `"404": { description: There is no such thread }` + "\n  /v1/threads/{id}:", to: "default: { description: A fault }\n  /v1/threads/{id}:"},
	{from: "schema: { type: string, maxLength: 20 }, example", to: "schema: { type: string, format: uuid, maxLength: 36 }, x-was"},
}

// A rule that finds nothing looks like one that found nothing wrong. So each rule in rdk's settings
// has a document that breaks it here, and the real vacuum has to name that rule, with its severity.
// It gets all the documents at once, as starting it takes longer than reading one.
func TestEveryOpenAPIRuleFindsItsMistake(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("static/scripts/config/vacuum.yml")
	if err != nil {
		t.Fatal(err)
	}
	var settings struct{ Rules map[string]any }
	if err := yaml.Unmarshal(b, &settings); err != nil {
		t.Fatal(err)
	}
	for rule := range openAPIMistakes {
		if settings.Rules[rule] == nil {
			t.Errorf("there is a mistake for the rule %s, and config/vacuum.yml has no such rule", rule)
		}
	}
	good := openAPIDocument(t)
	files := map[string]string{}
	wants := map[string][2]string{} // by file, the mark of the severity and the rule
	add := func(name string, m openAPIMistake, mark, rule string) {
		document := good
		if m.v30 {
			document = asOpenAPI30(t, good)
		}
		if m.from != "" {
			document = replaceOnce(t, document, m.from, m.to)
		}
		files["api/"+name+".yaml"] = document
		wants["api/"+name+".yaml"] = [2]string{mark, rule}
	}
	marks := map[string]string{}
	for rule, setting := range settings.Rules {
		m, ok := openAPIMistakes[rule]
		if !ok {
			t.Errorf("no document breaks the rule %s: add one to openAPIMistakes, or leave out the rule if none can", rule)
			continue
		}
		if own, ok := setting.(map[string]any); ok {
			setting = own["severity"]
		}
		marks[rule] = map[any]string{"error": "✗", "warn": "▲"}[setting]
		if marks[rule] == "" {
			t.Errorf("the rule %s has the severity %v, which is neither error nor warn", rule, setting)
		}
		add("rule-"+rule, m, marks[rule], rule)
	}
	for i, m := range moreOpenAPIMistakes {
		add(fmt.Sprintf("more-%02d", i), m.openAPIMistake, marks[m.rule], m.rule)
	}
	for i, m := range goodOpenAPI {
		add(fmt.Sprintf("good-%02d", i), m, "", "")
	}
	needTools(t, "vacuum")
	s := realRepo(t, nil)
	list, err := json.Marshal(map[string]any{"checks": []string{"openapi"}, "openapi": slices.Sorted(maps.Keys(files))})
	if err != nil {
		t.Fatal(err)
	}
	files["rdk-managed/pipeline/checks.json"] = string(list)
	s.commit(files)
	_, out := s.run("code-checks.sh", "openapi")
	got := map[string][][2]string{}
	for _, m := range regexp.MustCompile(`(?m)^(\S+\.yaml):\d+:\d+ +(\S+) .*\n.*\nrule: (\S+)`).FindAllStringSubmatch(out, -1) {
		got[m[1]] = append(got[m[1]], [2]string{m[2], m[3]})
	}
	for file, want := range wants {
		switch {
		case want[1] == "" && len(got[file]) > 0:
			t.Errorf("%s has no mistake, and vacuum found %v", file, got[file])
		case want[1] != "" && !slices.Contains(got[file], want):
			t.Errorf("%s: vacuum found %v, want %v", file, got[file], want)
		}
	}
	if t.Failed() {
		t.Log(out)
	}
}

// asOpenAPI30 is the good document as OpenAPI 3.0 has it.
func asOpenAPI30(t *testing.T, document string) string {
	t.Helper()
	for _, change := range [][2]string{
		{"openapi: 3.1.0", "openapi: 3.0.3"},
		{`type: [string, "null"]`, "type: string, nullable: true"},
		{`type: [integer, "null"]`, "type: integer, nullable: true"},
		{`type: [array, "null"]`, "type: array, nullable: true"},
		{"{ const: mail }", "{ type: string, enum: [mail] }"},
	} {
		document = replaceOnce(t, document, change[0], change[1])
	}
	return document
}

// replaceOnce changes the first from, which has to be there.
func replaceOnce(t *testing.T, document, from, to string) string {
	t.Helper()
	if !strings.Contains(document, from) {
		t.Fatalf("the document has no %q", from)
	}
	return strings.Replace(document, from, to, 1)
}

func openAPIDocument(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
