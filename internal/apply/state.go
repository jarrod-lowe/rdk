package apply

import (
	"errors"
	"io/fs"
	pathpkg "path"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// StateDir is where the generated Terraform keeps its state until the S3
// backend from bootstrap replaces it (DD-15). It is outside ManagedDir, which
// every apply replaces, and under .rdk/, which git never sees.
const StateDir = ".rdk/state"

// terraformDir is the generated root, where Terraform is run by hand.
var terraformDir = pathpkg.Join(ManagedDir, "terraform")

// stateInManagedDir refuses an apply that would delete Terraform state. State
// under rdk-managed/terraform/ (the default file, its backup or the workspace
// directory) was made by a run that did not use the generated local backend;
// replacing the managed dir would silently destroy it, so rdk stops and says
// how to move it. It returns nil when there is none.
func stateInManagedDir(store repofs.Store) error {
	entries, err := store.ReadDir(terraformDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return diag.Wrap(err, diag.Diagnostic{
			Code:    diag.CodeReadFile,
			File:    terraformDir,
			Summary: "cannot list it, so rdk cannot tell whether it holds Terraform state that this apply would delete",
			Hint:    "fix the problem named above, then re-run",
		})
	}
	var found []string
	var moves []string
	for _, e := range entries {
		switch {
		case e.Name == "terraform.tfstate" && !e.IsDir:
			moves = append(moves, "mv "+terraformDir+"/terraform.tfstate "+StateDir+"/default.tfstate")
		case e.Name == "terraform.tfstate.backup" && !e.IsDir:
			moves = append(moves, "mv "+terraformDir+"/terraform.tfstate.backup "+StateDir+"/default.tfstate.backup")
		case e.Name == "terraform.tfstate.d" && e.IsDir:
			moves = append(moves, "mv "+terraformDir+"/terraform.tfstate.d/* "+StateDir+"/")
		default:
			continue
		}
		found = append(found, pathpkg.Join(terraformDir, e.Name))
	}
	if len(found) == 0 {
		return nil
	}
	return diag.New(diag.Diagnostic{
		Code:    diag.CodeStateInManagedDir,
		File:    found[0],
		Summary: "Terraform state is in " + ManagedDir + "/, which every apply replaces, so applying would delete it (found: " + strings.Join(found, ", ") + ")",
		Hint: "move it out first, then re-run rdk apply and terraform init: mkdir -p " + StateDir + " && " + strings.Join(moves, " && ") +
			"; the generated Terraform keeps its state in " + StateDir + "/",
	})
}
