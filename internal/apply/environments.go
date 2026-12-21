package apply

import (
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/environment"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// environments returns the declared environments sorted by name, so nothing
// downstream depends on file order (DD-1).
func environments(defs []parse.Definition) []naming.Environment {
	var out []naming.Environment
	for _, d := range defs {
		if d.Kind == "environment" {
			out = append(out, environment.FromAttrs(d.Attrs))
		}
	}
	slices.SortFunc(out, func(a, b naming.Environment) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// noEnvironments is the warning for a repo that declares none: rdk still
// generates everything, but no names exist yet and nothing can be deployed.
func noEnvironments() diag.Diagnostic {
	return diag.Diagnostic{
		Code:    diag.CodeNoEnvironments,
		File:    DefsDir,
		Summary: "no environment is defined, so no physical names or variables files are generated and nothing can be deployed yet",
		Hint:    "add a definition such as rdk/dev.yaml with kind: environment, name, description, type, account and region",
	}
}
