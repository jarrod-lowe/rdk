package deployment

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
)

// CheckAcross reports an AWS account number that two different deployment
// files both give. Within one file several account names may share a number
// (dev and stage in one account); across files they may not, because two
// deployments in one account would collide on role names
// (<project>-<env>-rdk-plan and -apply) and on state keys
// (<project>/<env>/terraform.tfstate) until an instance name exists. It also
// catches a copy of another deployment's file with the numbers unchanged.
//
// The first file by path owns a number; each later file that gives it gets one
// diagnostic, at its first account name (by name) with that number, naming the
// owner. The result is in file order, and does not depend on the order of the
// input, which is not changed.
func CheckAcross(files []File) []diag.Diagnostic {
	sorted := slices.Clone(files)
	slices.SortStableFunc(sorted, func(a, b File) int { return strings.Compare(a.File, b.File) })
	type owner struct{ file, name string }
	owners := map[string]owner{} // number -> the first file and name that give it
	var out []diag.Diagnostic
	for _, f := range sorted {
		reported := map[string]bool{} // numbers already reported for this file
		for _, name := range sortedKeys(f.Accounts) {
			num := f.Accounts[name]
			first, seen := owners[num]
			if !seen {
				owners[num] = owner{f.File, name}
				continue
			}
			if first.file == f.File || reported[num] {
				continue
			}
			reported[num] = true
			out = append(out, diag.Diagnostic{
				Code:  diag.CodeDeploymentAccountShared,
				File:  f.File,
				Field: "aws.accounts." + name,
				Summary: fmt.Sprintf("account number %s is given for %q here and for %q in %s; two deployments cannot share an AWS account",
					num, name, first.name, first.file),
				Hint: "their role names and state keys would collide, and there is no instance name to tell them apart yet; use a different account, or if this file is a copy of the other, change its numbers",
			})
		}
	}
	return out
}
