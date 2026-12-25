package generate

import (
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/perm"
)

// Declared is what each definition asks the deployment to be allowed, for those
// that ask, in the definitions' order.
func Declared(defs []parse.Definition) []perm.Declared {
	var out []perm.Declared
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		p, ok := k.(kind.Permitter)
		if !ok {
			continue
		}
		if s := p.Permissions(d.Attrs); len(s) > 0 {
			out = append(out, perm.Declared{Definition: d.Name, File: d.File, Statements: s})
		}
	}
	return out
}

// Profiles is what the definitions' `access` declares, in the definitions' order and
// then by name.
func Profiles(defs []parse.Definition) []perm.Profile {
	var out []perm.Profile
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		a, ok := k.(kind.Accessor)
		if !ok {
			continue
		}
		for _, p := range a.Access(d.Attrs) {
			p.Definition, p.File = d.Name, d.File
			out = append(out, p)
		}
	}
	return out
}

// Permissions is everything the definitions ask an administrator to approve.
func Permissions(defs []parse.Definition) (perm.Policy, error) {
	policy, err := perm.Build(Declared(defs))
	if err != nil {
		return perm.Policy{}, err
	}
	policy.Access, err = perm.BuildAccess(Profiles(defs))
	return policy, err
}
