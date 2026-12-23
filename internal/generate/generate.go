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
	"github.com/jarrod-lowe/rdk/internal/emit"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/config"
	"github.com/jarrod-lowe/rdk/internal/kind/environment"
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
func Build(defs []parse.Definition, graph connect.Graph, names naming.Table, ctx Context) (*repofs.FileSet, error) {
	set := repofs.NewFileSet()
	if err := set.Bytes(repofs.Managed("README.md"), []byte(readme+environmentsSection(defs)+namesSection(defs, names)+bootstrapSection(defs)+pipelineSection(defs)+githubSection(defs)+hooksSection(defs)+deploySection(defs)+connectionsSection(graph))); err != nil {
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

	spec, err := bootstrapSpec(defs, names)
	if err != nil {
		return nil, err
	}
	for _, e := range spec.Environments {
		if err := set.Bytes(repofs.Managed(path.Join("terraform/environments", e.Name+".s3.tfbackend")), []byte(backendFile(spec, e.Environment))); err != nil {
			return nil, err
		}
	}
	if err := bootstrap.Add(set, spec); err != nil {
		return nil, err
	}
	if err := pipeline.Add(set, pipelineSpec(defs, spec)); err != nil {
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

	// Code generation runs in definition order (parse sorts by file name), but
	// the result does not depend on it: the emitter rejects any path two
	// definitions would fill differently.
	out := newEmitter(set)
	// The hooks (DD-10) are seeds like a handler's, through the same emitter
	// so a kind cannot seed the same path. Only with an environment: with
	// none there is no pipeline to call them.
	if len(Environments(defs)) > 0 {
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

// bootstrapSpec gathers what bootstrap needs from the definitions and the names
// table. With no environments the spec has none, and bootstrap writes nothing.
// The names must be there: the naming run asks for them with every other name,
// so a missing one is an rdk bug and not the author's.
func bootstrapSpec(defs []parse.Definition, names naming.Table) (bootstrap.Spec, error) {
	var spec bootstrap.Spec
	for _, d := range defs {
		if d.Kind == "config" {
			spec.Project, _ = d.Attrs["name"].(string)
			spec.Repository = config.Repository(d.Attrs)
			spec.RepositoryID = config.RepositoryID(d.Attrs)
			spec.RepositoryOwnerID = config.RepositoryOwnerID(d.Attrs)
			spec.StatePrefix = config.StatePrefix(d.Attrs)
			spec.Profile = config.StateProfile(d.Attrs)
		}
	}
	reviewers, files := map[string][]string{}, map[string]string{}
	for _, d := range defs {
		if d.Kind == "environment" {
			reviewers[d.Name] = environment.Reviewers(d.Attrs)
			files[d.Name] = path.Join("rdk", d.File)
		}
	}
	for _, env := range Environments(defs) {
		e := bootstrap.Environment{Environment: env, Reviewers: reviewers[env.Name], File: files[env.Name]}
		for input, dst := range map[string]*string{bootstrap.InputPlanRole: &e.PlanRole, bootstrap.InputApplyRole: &e.ApplyRole, bootstrap.InputStack: &e.Stack} {
			name, ok := names.Get(env.Name, bootstrap.Resource, input)
			if !ok {
				return spec, fmt.Errorf("internal error: no %s name for rdk in environment %q", input, env.Name)
			}
			*dst = name
		}
		spec.Environments = append(spec.Environments, e)
	}
	return spec, nil
}

// pipelineSpec is what the pipeline needs, from the bootstrap spec (which has
// the roles' names and the environments) and the definitions (the reviewers).
func pipelineSpec(defs []parse.Definition, b bootstrap.Spec) pipeline.Spec {
	reviewers := map[string][]string{}
	for _, d := range defs {
		if d.Kind == "environment" {
			reviewers[d.Name] = environment.Reviewers(d.Attrs)
		}
	}
	profile, _ := bootstrap.ProfileTag(b.Profile) // checked when bootstrap rendered
	spec := pipeline.Spec{Project: b.Project, Repository: b.Repository, RepositoryID: b.RepositoryID, Profile: profile}
	for _, e := range b.Environments {
		spec.Environments = append(spec.Environments, pipeline.Environment{
			Name: e.Name, Type: e.Type, Account: e.Account, Region: e.Region,
			PlanRole: e.PlanRole, ApplyRole: e.ApplyRole,
			StateBucket: bootstrap.StateBucketName(b.StatePrefix, e.Account, e.Region),
			StateKey:    path.Join(b.Project, e.Name, "terraform.tfstate"),
			Reviewers:   reviewers[e.Name],
			Stack:       e.Stack, RolesTemplateSHA256: bootstrap.RolesTemplateSHA256(),
		})
	}
	return spec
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
