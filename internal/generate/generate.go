// Package generate builds the rdk-managed file set from parsed definitions.
// Build is pure: same definitions, same rdk binary -> identical FileSet.
package generate

import (
	_ "embed"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/environment"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

// readme is the banner dropped at the root of the managed directory. It lives
// on disk under static/ so it reads as the Markdown it is, rather than as a
// string literal spliced around its own backticks.

//go:embed static/README.md
var readme string

// Context is everything Build needs besides the definitions. It is the same
// type kinds receive in Generate; emit owns it so that kind packages can name
// it without importing this one.
type Context = emit.Context

// Build produces the managed file set for the given definitions. The resolved
// connection graph is an argument, not a Context field: Context lives in emit,
// which kind packages import, and connect imports kind, so a graph in Context
// would make a cycle. It also keeps Context to what kinds receive. The same
// goes for the names table: kinds never see another environment's names.
func Build(defs []parse.Definition, graph connect.Graph, names naming.Table, ctx Context) (*repofs.FileSet, error) {
	set := repofs.NewFileSet()
	if err := set.Bytes(repofs.Managed("README.md"), []byte(readme+environmentsSection(defs)+namesSection(defs, names)+deploySection(defs)+connectionsSection(graph))); err != nil {
		return nil, err
	}

	doc, err := tfDoc(defs, graph)
	if err != nil {
		return nil, err
	}
	if err := set.JSON(repofs.Managed("terraform/main.tf.json"), doc); err != nil {
		return nil, err
	}

	if err := set.JSON(repofs.Managed("terraform/variables.tf.json"), variablesDoc()); err != nil {
		return nil, err
	}
	if err := set.JSON(repofs.Managed("terraform/providers.tf.json"), providersDoc()); err != nil {
		return nil, err
	}
	// One variables file per environment definition (not per environment that
	// has a name: one with no named resource still needs its account and region).
	for _, env := range Environments(defs) {
		if err := checkNames(defs, env, names); err != nil {
			return nil, err
		}
		if err := set.JSON(repofs.Managed(path.Join("terraform/environments", env.Name+".tfvars.json")), tfvarsDoc(env, names)); err != nil {
			return nil, err
		}
	}

	// Vendor each distinct resource kind's module once. Non-resource kinds
	// (config) have no module and are skipped structurally.
	seen := map[string]bool{}
	for _, d := range defs {
		if seen[d.Kind] {
			continue
		}
		seen[d.Kind] = true
		r, ok, err := resource(d)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if err := vendorModule(d.Kind, r.ModuleFS(), set); err != nil {
			return nil, err
		}
	}

	// Code generation runs in definition order (parse sorts by file name), but
	// the result does not depend on it: the emitter rejects any path two
	// definitions would fill differently.
	out := newEmitter(set)
	for _, d := range defs {
		k, ok := kind.Lookup(d.Kind)
		if !ok {
			continue // tfDoc has already rejected an unknown kind
		}
		cg, ok := k.(kind.CodeGen)
		if !ok {
			continue
		}
		if err := cg.Generate(d.Attrs, ctx, out); err != nil {
			return nil, fmt.Errorf("%s: %w", d.File, err)
		}
	}
	return set, nil
}

// Environments returns the declared environments sorted by name, so nothing
// downstream depends on file order (DD-1). Here, not in apply, because both
// generate and apply need it and apply imports generate.
func Environments(defs []parse.Definition) []naming.Environment {
	var out []naming.Environment
	for _, d := range defs {
		if d.Kind == "environment" {
			out = append(out, environment.FromAttrs(d.Attrs))
		}
	}
	slices.SortFunc(out, func(a, b naming.Environment) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// resource resolves d to its Resource kind. ok is false for a non-resource kind
// (e.g. config, which produces no module); err is non-nil only for a kind that
// is not registered at all.
func resource(d parse.Definition) (r kind.Resource, ok bool, err error) {
	k, found := kind.Lookup(d.Kind)
	if !found {
		return nil, false, fmt.Errorf("%s: unknown kind %q", d.File, d.Kind)
	}
	r, ok = k.(kind.Resource)
	return r, ok, nil
}

// vendorModule copies a resource kind's embedded module (fsys, rooted at the
// module dir) into the set under terraform/modules/<name>/, preserving
// subdirectories. Subdir preservation is currently only exercised by flat
// modules (s3-bucket); when a module first ships nested files, add a golden
// fixture covering them.
func vendorModule(name string, fsys fs.FS, set *repofs.FileSet) error {
	return fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("embedded module %q: %w", name, err)
		}
		if d.IsDir() {
			return nil
		}
		content, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		return set.Bytes(repofs.Managed(path.Join("terraform/modules", name, p)), content)
	})
}
