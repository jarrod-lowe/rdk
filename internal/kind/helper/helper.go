// Package helper is the functions of rdk's own that a project gets once, however many of its
// definitions need them (DD-65). A helper is no kind, and nobody writes a definition for one: a
// kind says that its module needs it (kind.HelperUser), and the spine does the rest.
package helper

import (
	"io/fs"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/naming"
)

// Helper is one such function. Its module makes the function, with a role and a log group, from the
// inputs of NameNeeds and those of a kind.RoleCreator. It has the output Output.
type Helper struct {
	// Name is the directory of its module, and in the names of what it makes, such as cdn-numbers.
	Name string
	// Does says in the README what it is for, after "It".
	Does   string
	Module fs.FS
}

// Output is the output of a helper's module with the function's name. It is there only once
// the function can do its work, and may be called.
const Output = "function_name"

const callPrefix = "rdk_"

// Call is what the root calls the module, and what its names are under in the names variable. No
// definition can have this name, as theirs have no underscore. The pipeline's lib.sh goes by that.
func (h Helper) Call() string { return callPrefix + strings.ReplaceAll(h.Name, "-", "_") }

// NameInputs lists the inputs that NameNeeds fills.
func NameInputs() []string { return []string{"log_group_name", "name", "role_name"} }

// NameNeeds is the function, its role and its log group. The limits are AWS's, as for a lambda. The
// names are asked for as rdk's own, so that the qualifier is what tells helpers apart.
func (h Helper) NameNeeds(env naming.Environment) ([]naming.Need, error) {
	fn, err := naming.AWS("lambda-function", env.Account, env.Region)
	if err != nil {
		return nil, err
	}
	role, err := naming.AWS("iam-role", env.Account)
	if err != nil {
		return nil, err
	}
	logs, err := naming.AWS("log-group", env.Account, env.Region)
	if err != nil {
		return nil, err
	}
	flat := naming.NameShape{Style: naming.Flat, MinLength: 1, MaxLength: 64}
	return []naming.Need{
		{Input: "name", Label: "helper function", Namespace: fn, Qualifier: h.Name, Shape: flat},
		{Input: "role_name", Label: "helper function's role", Namespace: role, Qualifier: h.Name, Shape: flat},
		{Input: "log_group_name", Label: "helper function's log group", Namespace: logs, Qualifier: h.Name, Shape: naming.NameShape{Style: naming.Path, MinLength: 1, MaxLength: 512}},
	}, nil
}
