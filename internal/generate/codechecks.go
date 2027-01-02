package generate

import (
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/codecheck"
	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/pipeline"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// codeChecks is what the kinds of the definitions ask for. The pipeline adds the
// project's own check to it.
func codeChecks(defs []parse.Definition) []codecheck.Name {
	var asked [][]codecheck.Name
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind) // tfDoc rejects an unknown kind
		if c, ok := k.(kind.CodeChecker); ok {
			asked = append(asked, c.CodeChecks())
		}
	}
	return codecheck.Union(asked...)
}

// openAPIDocuments is the paths of the OpenAPI documents that definitions name, sorted.
func openAPIDocuments(defs []parse.Definition) []string {
	var out []string
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		r, ok := k.(kind.DocumentReader)
		if c, checks := k.(kind.CodeChecker); ok && checks && slices.Contains(c.CodeChecks(), codecheck.OpenAPI) {
			file, _ := r.DocumentPath(d.Attrs)
			out = append(out, file)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// openAPICopies is what the check of those documents looks at in place of each that uses the project's schemas, by its path.
func openAPICopies(defs []parse.Definition) map[string]pipeline.OpenAPICopy {
	out := map[string]pipeline.OpenAPICopy{}
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		if u, ok := k.(kind.SchemaUser); ok {
			if document, places := u.LintCopy(d.Attrs); document != nil {
				file, _ := u.DocumentPath(d.Attrs)
				out[file] = pipeline.OpenAPICopy{Document: document, Places: places}
			}
		}
	}
	return out
}

// typeScriptApps is the apps that the pipeline checks and builds, sorted by name.
func typeScriptApps(defs []parse.Definition) []codecheck.TypeScriptApp {
	var out []codecheck.TypeScriptApp
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		if t, ok := k.(kind.TypeScriptApp); ok {
			out = append(out, t.TypeScriptApp(d.Attrs))
		}
	}
	slices.SortFunc(out, func(a, b codecheck.TypeScriptApp) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// publishedApps is the apps that the pipeline publishes to a bucket, sorted by name.
func publishedApps(defs []parse.Definition) []schema.PublishedApp {
	var out []schema.PublishedApp
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		if t, ok := k.(kind.TypeScriptApp); ok {
			if app, published := t.PublishedApp(d.Attrs); published {
				out = append(out, app)
			}
		}
	}
	slices.SortFunc(out, func(a, b schema.PublishedApp) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// browserTests is the definitions of tests in a browser, sorted by name, each with the published app
// that its site serves.
func browserTests(defs []parse.Definition, graph connect.Graph) []schema.BrowserTests {
	byName := map[string]parse.Definition{}
	for _, d := range defs {
		byName[d.Name] = d
	}
	var out []schema.BrowserTests
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		t, ok := k.(kind.BrowserTester)
		if !ok {
			continue
		}
		node, _ := graph.Node(d.Name)
		bucket, tests := t.SiteBucket(connectedTo(node, byName)), schema.BrowserTests{Name: d.Name, Login: !connect.WithoutRole(d, defs, kind.Lookup)}
		for _, app := range publishedApps(defs) {
			if app.Bucket == bucket {
				tests.App = app.Name // a bucket has one at most
			}
		}
		out = append(out, tests)
	}
	slices.SortFunc(out, func(a, b schema.BrowserTests) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// checkDescriptions says in the README what each check does, and what it needs on a
// laptop. A test holds it to the list of checks.
var checkDescriptions = map[codecheck.Name]string{
	codecheck.GoLint:    "golangci-lint finds no usual mistakes in the Go code, security among them, and gofmt nothing to change. It needs Go. Your settings: `.golangci.yml`. To accept a finding: `//nolint:<linter> // <reason>` at the end of the line.",
	codecheck.GoTest:    "every Go module that git tracks, outside `testdata` and `vendor`, builds, and its tests pass with the race detector. `go mod tidy` has nothing to change, and the downloaded modules are those in `go.sum`. It needs Go and a C compiler.",
	codecheck.GoVuln:    "the Go code reaches no known vulnerability, in a dependency or in Go itself, says govulncheck. It needs Go. To accept one for now: a line in `.govulncheck-accept`, below.",
	codecheck.Hook:      "your own, `hooks/check`. Until you write one it does nothing.",
	codecheck.Markdown:  "rumdl finds no mistakes in the Markdown files, or in the links in them to files and headings here. Your settings: `.rumdl.toml`. To accept a finding: `<!-- rumdl-disable-next-line MD000 -->` on the line before, and the reason in a comment above that.",
	codecheck.OpenAPI:   "vacuum finds no mistakes in the OpenAPI documents of your APIs, and nothing missing: what each call does and answers, examples, whom to ask, and what a request may be. All of what it finds are errors. `rdk apply` has checked by then that rdk and AWS can do what they say. Your rules: `.vacuum.yaml`, or Spectral's `.spectral.yaml`, which can use the functions in `rdk-managed/pipeline/config/vacuum-functions`. To accept a finding: `x-lint-ignore: <rule>` in the part of the document that it is about, and the reason in a comment above that.",
	codecheck.Secrets:   "betterleaks finds no passwords, tokens or private keys in any commit that led to this one. What was removed later counts, as the history still has it. On your computer it also looks in what is not committed. Your settings: `.betterleaks.toml`. To accept a finding: its fingerprint on a line in `.betterleaksignore`, and the reason on the line before, after a `#`.",
	codecheck.Shell:     "shellcheck finds no mistakes in the shell scripts, and shfmt nothing to format. Your settings: `.shellcheckrc` and `.editorconfig`. To accept a finding: `# shellcheck disable=SC0000 # <reason>` on the line before.",
	codecheck.Terraform: "the modules in `terraform/` are formatted, Terraform accepts them where `rdk-managed/terraform` calls them, tflint finds no mistakes, and trivy nothing that is not safe. It uses no AWS credentials. Your settings: `.tflint.hcl` and `trivy.yaml`. To accept a finding: `# tflint-ignore: <rule>` or `#trivy:ignore:<id>` on the line before, and the reason in a comment above that.",
	codecheck.TSLint:    "the TypeScript apps in `typescript/`, and the tests in `browser-tests/`, are formatted, oxlint finds no usual mistakes in them, and TypeScript no wrong types. The settings are always rdk's. `rdk-managed/pipeline/typescript.sh format` corrects the format. To accept a finding: `// oxlint-disable-next-line <rule> -- <reason>` on the line before. Without a reason, that is a finding too.",
	codecheck.TSTest:    "the tests of the TypeScript apps, `src/**/*.test.ts` and `.test.tsx`, pass, with Vitest and a simulated page. An app with no test fails. It needs Docker or Podman.",
	codecheck.TSVuln:    "no npm package that a TypeScript app uses, or that rdk brings for one or for browser tests, has a known vulnerability or is known to be malicious, says osv-scanner. It sends the names and versions of the packages to Google's osv.dev, and nothing else. To accept a vulnerability for now: a line in `.osv-accept`, below.",
	codecheck.Workflows: "actionlint finds no mistakes in the workflows in `.github`, and zizmor no danger. Your settings: `.github/actionlint.yaml` and `.github/zizmor.yml`. To accept what zizmor finds: `# zizmor: ignore[<rule>] <reason>` at the end of the line.",
}

// checksSection documents the code checks of this repository. Empty when there are no
// environments, since there is no pipeline then.
func checksSection(envs []naming.Environment, asked []codecheck.Name, shared string) string {
	if len(envs) == 0 {
		return ""
	}
	names := codecheck.Union(asked, []codecheck.Name{codecheck.Hook})
	var b strings.Builder
	b.WriteString("\n## Code checks\n\n")
	b.WriteString("The pipeline checks the code on every pull request, and again on `main`, where\n")
	b.WriteString("nothing is deployed until all of them pass. Which ones run depends on the kinds of\n")
	b.WriteString("your definitions: `rdk apply` writes the list, `rdk-managed/pipeline/checks.json`.\n")
	b.WriteString("Those of Go also run whenever git tracks a `go.mod` outside `rdk-managed/`, and\n")
	b.WriteString("`terraform` whenever there is a `terraform/` directory. The list is:\n")
	b.WriteString("\n")
	for _, n := range names {
		b.WriteString("- `" + string(n) + "`: " + checkDescriptions[n] + "\n")
	}
	b.WriteString("\nTo run them all on your computer (Linux or macOS), at the same time, use\n")
	b.WriteString("`rdk-managed/pipeline/code-checks.sh`. It needs `git` and `jq`. It prints what failed,\n")
	b.WriteString("and a line for each. With a name, such as\n")
	b.WriteString("`rdk-managed/pipeline/code-checks.sh hook-check`, it runs only that one. A check that\n")
	b.WriteString("cannot run, as when a tool is missing, fails.\n\n")
	b.WriteString("The checks look at the files that git tracks, and not in `rdk-managed/`, except that\n")
	b.WriteString("`secrets` looks everywhere, and the Go code there is built, tested and searched for\n")
	b.WriteString("vulnerabilities with yours. They change no files. A file with your own settings, in the\n")
	b.WriteString("place named above, is used instead of rdk's, which are in\n")
	b.WriteString("`rdk-managed/pipeline/config/`, and each check says whose it uses.\n\n")
	b.WriteString("The first time, they download the tools that `rdk-managed/pipeline/tools.txt` lists, from\n")
	b.WriteString("GitHub and HashiCorp, with `curl`, `tar`, `xz` and `unzip`. A download is used only if it\n")
	b.WriteString("has the hash that is there. On your computer they are kept in `~/.cache/rdk/tools`, which\n")
	b.WriteString("you can delete at any time. A tool of yours, of another version, is not used, so that the\n")
	b.WriteString("results are the same everywhere.\n")
	if slices.Contains(names, codecheck.TSVuln) {
		b.WriteString("Those for TypeScript get pnpm, TypeScript and tsgolint from the npm registry, in the\n")
		b.WriteString("same way.\n")
	}
	if slices.Contains(names, codecheck.GoVuln) {
		b.WriteString("\n### Vulnerabilities\n\n")
		b.WriteString("`go-vuln` can fail with no change to the code, as vulnerabilities become known every day.\n")
		b.WriteString("Raise the version of the dependency, or of Go in `go.mod`, as it says. If that is not\n")
		b.WriteString("possible yet, accept it with a line in `.govulncheck-accept`, a file of yours in the root:\n")
		b.WriteString("its id, the last day that you accept it, and the reason.\n\n")
		b.WriteString("```text\nGO-2026-1234 2026-12-31 there is no release with the fix yet\n```\n\n")
		b.WriteString("After that day the check fails again. A line without a date or a reason is an error.\n")
	}
	if slices.Contains(names, codecheck.TSVuln) {
		b.WriteString("\n### Vulnerabilities in npm packages\n\n")
		b.WriteString("`ts-vuln` can also fail with no change to the code. `rdk-managed/pipeline/typescript.sh update\n")
		b.WriteString("<app>` raises the versions. If no version has the fix yet, accept it with a line in\n")
		b.WriteString("`.osv-accept`, a file of yours in the root: its id, the last day that you accept it, and the\n")
		b.WriteString("reason.\n\n")
		b.WriteString("```text\nGHSA-29mw-wpgm-hmr9 2026-12-31 we do not use this part of it\n```\n\n")
		b.WriteString("One in a package that only the development uses is a warning, as it is not published. A\n")
		b.WriteString("package that is known to be malicious always fails, and cannot be accepted.\n")
	}
	b.WriteString("\n")
	jobs := "four"
	if shared != "" {
		jobs = "five"
	}
	b.WriteString("### The weekly run\n")
	b.WriteString("\n")
	b.WriteString("`.github/workflows/rdk-security.yml` runs every week, early on Tuesday in New Zealand, and\n")
	b.WriteString("when you start it in the **Actions** tab. rdk owns the file, like `rdk.yml`. It has " + jobs + "\n")
	b.WriteString("jobs:\n")
	b.WriteString("\n")
	b.WriteString("- `go-vuln` is the check of that name. Vulnerabilities become known with no change to the\n")
	b.WriteString("  code. With no Go code it passes.\n")
	b.WriteString("- `ts-vuln` is the check of that name, for the npm packages of TypeScript apps. With none it\n")
	b.WriteString("  passes.\n")
	b.WriteString("- `vulnerable-actions` fails if an action that a workflow uses has a known vulnerability,\n")
	b.WriteString("  which Dependabot's alerts do not see when a hash is pinned. If the action is in a workflow\n")
	b.WriteString("  of yours, raise it. If it is in one of rdk's files, upgrade rdk. It cannot tell for a hash\n")
	b.WriteString("  that no version of the action has, and does not look in a job with `if: false`.\n")
	b.WriteString("- `rdk-release` keeps an issue open while there is a newer release of rdk, with the commands\n")
	b.WriteString("  to upgrade, and closes it when you have upgraded. If you close it yourself, the next run\n")
	b.WriteString("  opens another. If issues are switched off, or GitHub does not answer, it says so and\n")
	b.WriteString("  passes. With a version of rdk that is not a release, it compares nothing.\n")
	if shared != "" {
		b.WriteString("- `policy-versions` does the same for the shared " + shared + ": it keeps an issue open while there\n")
		b.WriteString("  is a newer version than a definition names, with the steps to take it. It cannot look in a\n")
		b.WriteString("  private repository, and then only warns, in the run. If you remove the last definition of\n")
		b.WriteString("  shared " + shared + ", the job goes too, so close its issue yourself.\n")
	}
	b.WriteString("\n")
	b.WriteString("Two things about it are GitHub's:\n")
	b.WriteString("\n")
	b.WriteString("- **Only one person is told of a failure**: whoever last changed the schedule in the file,\n")
	b.WriteString("  which is often who committed what `rdk apply` wrote. Others have to look in the\n")
	b.WriteString("  **Actions** tab. Dependabot's alerts, below, and the issue reach more people.\n")
	b.WriteString("- **In a public repository it stops** after 60 days without activity. The **Actions** tab\n")
	b.WriteString("  says so, and has a button to switch it on again.\n")
	return b.String()
}
