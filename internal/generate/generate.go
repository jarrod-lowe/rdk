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

	"github.com/jarrod-lowe/rdk/internal/bootstrap"
	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/pipeline"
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
//
// The definitions say what exists; deps say where it runs. Everything a
// deployment owns (repository and ids, state prefix, account numbers, regions,
// reviewers) is read from deps and written only to that deployment's own JSON
// file, one for each; every other file is the same for any deployment and holds
// none of it, so with no deployment (or another one) they do not change. A
// deployment need not cover every environment: apply refuses that, and a
// caller that does not check gets a JSON file with the environments it has.
func Build(defs []parse.Definition, deps []deployment.Deployment, graph connect.Graph, names naming.Table, ctx Context) (*repofs.FileSet, error) {
	envs := environmentsOf(defs)
	set := repofs.NewFileSet()
	asked := Declared(defs)
	if err := set.Bytes(repofs.Managed("README.md"), []byte(readme+environmentsSection(defs, envs)+deploymentsSection()+namesSection(envs, names)+bootstrapSection(envs)+pipelineSection(envs)+githubSection(envs)+hooksSection(envs, len(asked) > 0)+deploySection(envs)+userModulesSection(defs, asked)+connectionsSection(graph))); err != nil {
		return nil, err
	}

	doc, err := tfDoc(defs, graph)
	if err != nil {
		return nil, err
	}
	if err := set.JSON(repofs.Managed(RootModule), doc); err != nil {
		return nil, err
	}

	if err := set.Bytes(repofs.Managed("terraform/.terraform.lock.hcl"), []byte(providerLockFile())); err != nil {
		return nil, err
	}
	if err := set.JSON(repofs.Managed("terraform/variables.tf.json"), variablesDoc()); err != nil {
		return nil, err
	}
	if err := set.JSON(repofs.Managed("terraform/providers.tf.json"), providersDoc(projectOf(defs))); err != nil {
		return nil, err
	}
	// One variables file per environment definition (not per environment that
	// has a name: one with no named resource still needs its name and type).
	for _, env := range envs {
		if err := checkNames(defs, env, names); err != nil {
			return nil, err
		}
		doc, err := tfvarsDoc(env, names)
		if err != nil {
			return nil, err
		}
		if err := set.JSON(repofs.Managed(path.Join("terraform/environments", env.Name+".tfvars.json")), doc); err != nil {
			return nil, err
		}
	}

	spec, err := bootstrapSpec(defs, deps, envs, names)
	if err != nil {
		return nil, err
	}
	if len(spec.Environments) > 0 {
		if err := set.Bytes(repofs.Managed("terraform/backend.s3.tfbackend"), []byte(backendFile(spec))); err != nil {
			return nil, err
		}
	}
	// One JSON file per deployment, at its own path, holding its resolved data.
	for _, dep := range deps {
		out, err := dep.Output(spec.Project, names)
		if err != nil {
			return nil, err
		}
		if err := set.JSON(repofs.Managed(dep.ManagedPath()), out); err != nil {
			return nil, err
		}
	}
	if err := bootstrap.Add(set, spec); err != nil {
		return nil, err
	}
	pipe, err := pipelineSpec(spec)
	if err != nil {
		return nil, err
	}
	if err := pipeline.Add(set, pipe); err != nil {
		return nil, err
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

	if err := addUserModules(defs, graph, set); err != nil {
		return nil, err
	}

	// Code generation runs in definition order (parse sorts by file name), but
	// the result does not depend on it: the emitter rejects any path two
	// definitions would fill differently.
	out := newEmitter(set)
	// The hooks (DD-10) are seeds like a handler's, through the same emitter
	// so a kind cannot seed the same path. Only with an environment: with
	// none there is no pipeline to call them.
	if len(envs) > 0 {
		for _, h := range pipeline.Hooks() {
			if err := out.SeedExecutable(h.Path(), h.Content); err != nil {
				return nil, err
			}
		}
	}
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

// environmentsOf is the declared environments sorted by name, each with its
// name and type and the name of its account, all from the definition. The
// account's number and the region are a deployment's, so they are not set.
func environmentsOf(defs []parse.Definition) []naming.Environment {
	var out []naming.Environment
	for _, d := range defs {
		if d.Kind != "environment" {
			continue
		}
		e, _ := d.Attrs["name"].(string)
		typ, _ := d.Attrs["type"].(string)
		account, _ := d.Attrs["account"].(string)
		out = append(out, naming.Environment{Name: e, Type: typ, Account: account})
	}
	slices.SortFunc(out, func(a, b naming.Environment) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// projectOf is the project's name, from the config.
func projectOf(defs []parse.Definition) string {
	name := ""
	for _, d := range defs {
		if d.Kind == "config" {
			name, _ = d.Attrs["name"].(string)
		}
	}
	return name
}

// bootstrapSpec gathers what bootstrap needs from the definitions (the
// project's name, each environment's account name) and the names table. It
// holds nothing of any deployment: bootstrap writes the same files for all of
// them. With no environments the spec has none, and bootstrap writes nothing.
// The names must be there: the naming run asks for them with every other name,
// so a missing one is an rdk bug and not the author's. The state profile is the
// one every deployment must use (only one exists); a deployment that names
// another is an rdk bug too, since its schema allows only that choice.
func bootstrapSpec(defs []parse.Definition, deps []deployment.Deployment, envs []naming.Environment, names naming.Table) (bootstrap.Spec, error) {
	policy, err := Permissions(defs)
	if err != nil {
		return bootstrap.Spec{}, err
	}
	spec := bootstrap.Spec{Project: projectOf(defs), Profile: deployment.DefaultStateProfile, Permissions: policy}
	for _, dep := range deps {
		if dep.StateProfile != "" && dep.StateProfile != spec.Profile {
			return spec, fmt.Errorf("internal error: the deployment %s asks for the state profile %q, and only %q is generated", dep.Path, dep.StateProfile, spec.Profile)
		}
	}
	for _, env := range envs {
		e := bootstrap.Environment{Environment: env, AccountName: env.Account}
		if err := e.FillNames(names); err != nil {
			return spec, fmt.Errorf("internal error: %w", err)
		}
		spec.Environments = append(spec.Environments, e)
	}
	return spec, nil
}

// pipelineSpec is what the pipeline needs from the definitions: no deployment
// data (the pipeline reads that from the deployment's JSON at run time).
func pipelineSpec(b bootstrap.Spec) (pipeline.Spec, error) {
	hash, err := bootstrap.RolesTemplateSHA256(b.Permissions)
	if err != nil {
		return pipeline.Spec{}, err
	}
	spec := pipeline.Spec{Project: b.Project}
	for _, g := range b.Permissions.Grants {
		p := pipeline.Permission{ID: g.ID}
		for _, a := range g.Askers {
			p.Definitions = append(p.Definitions, a.Definition)
		}
		p.Definitions = slices.Compact(p.Definitions)
		spec.Permissions = append(spec.Permissions, p)
	}
	for _, e := range b.Environments {
		spec.Environments = append(spec.Environments, pipeline.Environment{
			Name: e.Name, Type: e.Type, AccountName: e.AccountName,
			StateKey: path.Join(b.Project, e.Name, "terraform.tfstate"),
			Stack:    e.Stack, RolesTemplateSHA256: hash, RolesVersion: bootstrap.RolesVersion,
			PlanRole: e.PlanRole, ApplyRole: e.ApplyRole, RolePath: e.RolePath, Boundary: e.Boundary,
		})
	}
	return spec, nil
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

// module resolves d to its Module kind, as resource does.
func module(d parse.Definition) (m kind.Module, ok bool, err error) {
	k, found := kind.Lookup(d.Kind)
	if !found {
		return nil, false, fmt.Errorf("%s: unknown kind %q", d.File, d.Kind)
	}
	m, ok = k.(kind.Module)
	return m, ok, nil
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
