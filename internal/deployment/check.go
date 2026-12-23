package deployment

import (
	"fmt"
	"sort"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// View is what Check needs of the definitions: each environment's name and the
// account name its definition uses.
type View struct {
	Environments []ViewEnvironment
}

// ViewEnvironment is one environment definition.
type ViewEnvironment struct {
	Name    string
	Account string // an account name, not a number
}

// Check compares one file with the definitions. A file is complete and exact:
// it must give a number for every account name an environment uses and an
// entry for every environment, and nothing else. Each problem names the file
// and the key. Several environments may use one account name, which is
// reported once, and two names may share a number. The result is in a fixed
// order (missing accounts, unused accounts, missing environments, unknown
// environments, each by name) whatever the order of the view.
func Check(f File, v View) []diag.Diagnostic {
	used := map[string]bool{}    // account name -> an environment uses it
	defined := map[string]bool{} // environment name -> defined
	for _, e := range v.Environments {
		used[e.Account] = true
		defined[e.Name] = true
	}
	var out []diag.Diagnostic
	for _, name := range sortedKeys(used) {
		if _, ok := f.Accounts[name]; !ok {
			out = append(out, diag.Diagnostic{
				Code:    diag.CodeDeploymentAccountMissing,
				File:    f.File,
				Field:   "aws.accounts." + name,
				Summary: fmt.Sprintf("the account %q is used by an environment but has no number in aws.accounts", name),
				Hint:    fmt.Sprintf("add %s: \"<12-digit account number>\" under aws.accounts", name),
			})
		}
	}
	for _, name := range sortedKeys(f.Accounts) {
		if !used[name] {
			out = append(out, diag.Diagnostic{
				Code:    diag.CodeDeploymentAccountUnused,
				File:    f.File,
				Field:   "aws.accounts." + name,
				Summary: fmt.Sprintf("aws.accounts gives a number for %q, but no environment uses that account", name),
				Hint:    "remove it, or point an environment's account at it",
			})
		}
	}
	for _, name := range sortedKeys(defined) {
		if _, ok := f.Environments[name]; !ok {
			out = append(out, diag.Diagnostic{
				Code:    diag.CodeDeploymentEnvironmentMissing,
				File:    f.File,
				Field:   "environments." + name,
				Summary: fmt.Sprintf("the environment %q is defined but has no entry in environments, so it has no region", name),
				Hint:    fmt.Sprintf("add %s: {region: <region>} under environments", name),
			})
		}
	}
	for _, name := range sortedKeys(f.Environments) {
		if !defined[name] {
			out = append(out, diag.Diagnostic{
				Code:    diag.CodeDeploymentEnvironmentUnknown,
				File:    f.File,
				Field:   "environments." + name,
				Summary: fmt.Sprintf("environments has an entry for %q, but no environment definition has that name", name),
				Hint:    "remove it, or define the environment",
			})
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
