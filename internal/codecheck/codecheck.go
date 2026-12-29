// Package codecheck names the standard code checks. A kind says which suit what it puts
// in a repository (kind.CodeChecker), and the pipeline and code-checks.sh run those.
//
// The check itself is a script, internal/pipeline/static/scripts/checks/<name>.sh. A
// name is added here only together with its script: a test compares the two.
package codecheck

import "slices"

// Name is a check's name, as in the list that the pipeline reads, the name of its job
// and the argument of code-checks.sh. One that begins with go- gets Go in the pipeline.
type Name string

const (
	// GoLint finds usual mistakes in the Go code, and checks its format.
	GoLint Name = "go-lint"
	// GoTest builds and tests every Go module.
	GoTest Name = "go-test"
	// GoVuln looks for known vulnerabilities that the Go code reaches. It also runs every
	// week, as they become known without a change to the code.
	GoVuln Name = "go-vuln"
	// Markdown checks the Markdown files, and the links in them.
	Markdown Name = "markdown"
	// OpenAPI checks the OpenAPI documents of the APIs.
	OpenAPI Name = "openapi"
	// Secrets looks for secrets in the whole history.
	Secrets Name = "secrets"
	// Shell checks the shell scripts.
	Shell Name = "shell"
	// Terraform checks the user's Terraform modules.
	Terraform Name = "terraform"
	// Workflows checks the GitHub Actions workflows.
	Workflows Name = "workflows"
	// Hook is the project's own check, hooks/check (DD-10). Every repository has it, and
	// no kind asks for it.
	Hook Name = "hook-check"
)

// All lists every check there is, sorted.
func All() []Name {
	return Union([]Name{GoLint, GoTest, GoVuln, Hook, Markdown, OpenAPI, Secrets, Shell, Terraform, Workflows})
}

// Union is every name in the lists, once, sorted. It is never nil.
func Union(lists ...[]Name) []Name {
	out := slices.Concat(append([][]Name{{}}, lists...)...)
	slices.Sort(out)
	return append([]Name{}, slices.Compact(out)...)
}
