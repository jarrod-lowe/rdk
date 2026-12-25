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

// Permissions is everything the definitions ask for, as one policy.
func Permissions(defs []parse.Definition) (perm.Policy, error) { return perm.Build(Declared(defs)) }
