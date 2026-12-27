package generate

import (
	"strings"

	"github.com/jarrod-lowe/rdk/internal/codecheck"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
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

// checkDescriptions says in the README what each check does, and what it needs on a
// laptop. A test holds it to the list of checks.
var checkDescriptions = map[codecheck.Name]string{
	codecheck.GoTest: "every Go module that git tracks, outside `testdata` and `vendor`, builds, and its tests pass with the race detector. It needs Go and a C compiler.",
	codecheck.Hook:   "your own, `hooks/check`. Until you write one it does nothing.",
}

// checksSection documents the code checks of this repository. Empty when there are no
// environments, since there is no pipeline then.
func checksSection(envs []naming.Environment, asked []codecheck.Name) string {
	if len(envs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n## Code checks\n\n")
	b.WriteString("The pipeline checks the code on every pull request, and again on `main`, where\n")
	b.WriteString("nothing is deployed until all of them pass. Which ones run depends on the kinds of\n")
	b.WriteString("your definitions: `rdk apply` writes the list, `rdk-managed/pipeline/checks.json`.\n")
	b.WriteString("Here they are:\n\n")
	for _, n := range codecheck.Union(asked, []codecheck.Name{codecheck.Hook}) {
		b.WriteString("- `" + string(n) + "`: " + checkDescriptions[n] + "\n")
	}
	b.WriteString("\nTo run them all on your computer (Linux or macOS), at the same time, use\n")
	b.WriteString("`rdk-managed/pipeline/code-checks.sh`. It needs `git` and `jq`. It prints what failed,\n")
	b.WriteString("and a line for each. With a name, such as\n")
	b.WriteString("`rdk-managed/pipeline/code-checks.sh hook-check`, it runs only that one. A check that\n")
	b.WriteString("cannot run, as when a tool is missing, fails.\n")
	return b.String()
}
