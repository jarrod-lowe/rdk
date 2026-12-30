package apply

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/bootstrap"
	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// answered is one successful request, kept for the re-check.
type answered struct {
	req  naming.NameRequest
	name string
}

// NameTable asks the policy for every physical name every resource needs in
// every environment and returns them as a table, plus a diagnostic for each
// thing that went wrong, sorted. It is the one place that makes requests, so
// the answers are checked here, independently of the policy: each name against
// its shape, and all of them in a fresh tracker, so a faulty policy produces an
// internal error and never a bad deploy. With no environments nothing is
// requested.
//
// A clash is the user's (name-clash) when it is between different resources or
// different environments, which the default policy allows: names are joined
// with dashes and may contain them. It is an rdk bug (internal) when it is
// between two requests of one resource in one environment, meaning a kind
// asked twice in one namespace without qualifiers.
func NameTable(defs []parse.Definition, policy naming.Policy) (naming.Table, []diag.Diagnostic) {
	return nameTable(defs, policy, kind.Lookup)
}

// nameTable is NameTable with the kind lookup passed in, so a test can supply
// a kind that misbehaves with no package-level seam.
func nameTable(defs []parse.Definition, policy naming.Policy, lookup func(string) (kind.Kind, bool)) (naming.Table, []diag.Diagnostic) {
	envs := environments(defs)
	if len(envs) == 0 {
		return naming.Table{}, nil
	}
	run := requestNames(defs, envs, policy, lookup)
	table, ds, files, answers := run.table, run.ds, run.files, run.answers

	reported := map[naming.Clash]bool{}
	for _, c := range run.policyClashes() {
		reported[c] = true
		ds = append(ds, clashDiagnostic(c, files, "", false))
	}
	// Independent of the policy: whatever it did or did not report, equal
	// names in one namespace are found again here. One it left out is its bug.
	var tracker naming.Tracker
	for _, a := range answers {
		tracker.Add(a.req, a.name)
	}
	for _, c := range tracker.Clashes() {
		if !reported[c] {
			ds = append(ds, clashDiagnostic(c, files, "naming policy returned equal names without reporting the clash", true))
		}
	}

	slices.SortFunc(ds, func(a, b diag.Diagnostic) int {
		return strings.Compare(a.File+"\x00"+a.Code+"\x00"+a.Summary, b.File+"\x00"+b.Code+"\x00"+b.Summary)
	})
	return table, ds
}

// namingRun is everything one pass over the resources and environments gives.
type namingRun struct {
	table   naming.Table
	ds      []diag.Diagnostic // every problem except clashes
	files   map[string]string
	namer   naming.Namer
	answers []answered // whole names, suffix included
	// suffixes is the suffix added to each request's answer.
	suffixes map[suffixKey]string
}

// suffixKey identifies a request, as a clash's side does.
type suffixKey struct {
	namespace string
	data      naming.NameData
	tag       string
}

// requestNames asks the policy for every name every resource needs in each of
// envs, and checks each answer against its shape. It is the whole of a naming
// pass, so the definition-only pass (account names, no regions) and each
// deployment's pass (real numbers and regions) differ only in the environments
// they are given.
func requestNames(defs []parse.Definition, envs []naming.Environment, policy naming.Policy, lookup func(string) (kind.Kind, bool)) namingRun {
	var table naming.Table
	var project string
	// files maps a name to the definition's file. "rdk" is no definition: its
	// names are rdk's own, so it maps to the config that supplies the project.
	files := map[string]string{}
	var resources []parse.Definition
	for _, d := range defs {
		switch d.Kind {
		case "config":
			project, _ = d.Attrs["name"].(string)
			files[bootstrap.Resource] = d.File
		case "environment":
		default:
			resources = append(resources, d)
			files[d.Name] = d.File
		}
	}
	slices.SortFunc(resources, func(a, b parse.Definition) int { return strings.Compare(a.Name, b.Name) })

	var ds []diag.Diagnostic
	internal := func(file, format string, args ...any) {
		ds = append(ds, diag.Diagnostic{Code: diag.CodeInternal, File: file, Field: "name",
			Summary: fmt.Sprintf(format, args...), Hint: "this is an rdk bug: report it"})
	}

	namer := policy.NewNamer()
	var answers []answered
	suffixes := map[suffixKey]string{}
	paths := map[string]string{} // environment to its IAM role path
	parameterPaths := map[string]string{}
	published, _ := connect.Published(resources, lookup) // connect.Resolve reports what is wrong with them
	addresses := addressNamer{namer: namer, project: project, resources: resources, lookup: lookup, published: published, config: files[bootstrap.Resource],
		table: &table, report: func(d diag.Diagnostic) { ds = append(ds, d) }, internal: internal, paths: map[string]string{}}
	for _, env := range envs {
		addresses.name(env)
		for _, d := range resources {
			k, _ := lookup(d.Kind)
			named, ok := k.(kind.Named)
			if !ok || connect.WithoutRole(d, defs, lookup) {
				continue
			}
			needs, err := named.NameNeeds(d.Attrs, env)
			if err != nil {
				internal(d.File, "kind %q cannot describe the names %q needs in environment %q: %v", d.Kind, d.Name, env.Name, err)
				continue
			}
			seenInputs := map[string]bool{}
			dup := false
			for _, need := range needs {
				if seenInputs[need.Input] {
					// Table.Set would silently keep only one of the two.
					internal(d.File, "kind %q lists the input %q twice for %q in environment %q", d.Kind, need.Input, d.Name, env.Name)
					dup = true
				}
				seenInputs[need.Input] = true
			}
			if dup {
				continue
			}
			for order, need := range needs {
				req := request(project, env, d.Name, need)
				name, err := namer.Name(req)
				if err != nil {
					ds = append(ds, notPossible(project, d, env, need, err))
					continue
				}
				name += need.Suffix
				suffixes[suffixKey{req.Namespace, req.Data, req.Tag}] = need.Suffix
				if err := naming.Check(need.Shape, name); err != nil {
					internal(d.File, "naming policy returned %q for the %s of %q in environment %q, which breaks its shape: %v", name, need.Label, d.Name, env.Name, err)
					continue
				}
				if prefix := bootstrap.NamePrefix(project, env.Name, need.Shape.Style); !strings.HasPrefix(name, prefix) {
					internal(d.File, "naming policy returned %q for the %s of %q in environment %q, which does not begin with %q; the deployment's permissions cover no other name", name, need.Label, d.Name, env.Name, prefix)
					continue
				}
				answers = append(answers, answered{req, name})
				table.Set(env.Name, d.Name, naming.Item{Input: need.Input, Label: need.Label, Name: name, Order: order})
			}
		}
		// rdk's own roles and stack, in the same run and the same checks as
		// every resource: a user resource that happens to be named like one
		// (rdk-plan, in the right environment) is found as the clash it is.
		answers = append(answers, nameBootstrap(namer, project, env, files[bootstrap.Resource], &table, &ds, internal)...)
		answers = append(answers, nameHelpers(resources, lookup, namer, project, env, files[bootstrap.Resource], &table, &ds, internal)...)
		roleFile := files[bootstrap.Resource]
		p, err := namer.RolePath(project, pathEnvironment(env))
		if err != nil {
			ds = append(ds, diag.Diagnostic{Code: diag.CodeNameNotPossible, File: roleFile, Field: "name",
				Summary: fmt.Sprintf("environment %q: cannot make the IAM path of the roles rdk deploys: %v", env.Name, err),
				Hint:    "shorten or correct the project name or the environment name"})
			continue
		}
		if err := checkRolePath(namer, project, env, p); err != nil {
			internal(roleFile, "naming policy returned a bad IAM role path for environment %q: %v", env.Name, err)
			continue
		}
		params, err := namer.ParameterPath(project, pathEnvironment(env))
		if err != nil {
			ds = append(ds, diag.Diagnostic{Code: diag.CodeNameNotPossible, File: roleFile, Field: "name",
				Summary: fmt.Sprintf("environment %q: cannot make the path of its SSM parameters: %v", env.Name, err),
				Hint:    "shorten or correct the project name or the environment name"})
			continue
		}
		if err := checkParameterPath(namer, project, env, params); err != nil {
			internal(roleFile, "naming policy returned a bad path of SSM parameters for environment %q: %v", env.Name, err)
			continue
		}
		for _, other := range slices.Sorted(maps.Keys(paths)) {
			if naming.PathsOverlap(p, paths[other]) {
				internal(roleFile, "naming policy returned the IAM role path %q for environment %q and %q for environment %q; one holds the other, so one environment's deployment could reach the other's roles", paths[other], other, p, env.Name)
			}
		}
		for _, other := range slices.Sorted(maps.Keys(parameterPaths)) {
			if naming.PathsOverlap(params, parameterPaths[other]) {
				internal(roleFile, "naming policy returned the path of SSM parameters %q for environment %q and %q for environment %q; one holds the other, so any branch could read one environment's parameters where the other's are opened", parameterPaths[other], other, params, env.Name)
			}
		}
		paths[env.Name], parameterPaths[env.Name] = p, params
		table.Set(env.Name, bootstrap.Resource, naming.Item{Input: bootstrap.InputRolePath, Label: "path of the roles it deploys", Name: p, Order: rolePathOrder})
		table.Set(env.Name, bootstrap.Resource, naming.Item{Input: bootstrap.InputParameterPath, Label: "path of its SSM parameters", Name: params, Order: rolePathOrder + 1})
	}
	addresses.checkParameters(envs, parameterPaths)
	return namingRun{table: table, ds: ds, files: files, namer: namer, answers: answers, suffixes: suffixes}
}

// rolePathOrder lists the paths after every one of bootstrap.Needs.
const rolePathOrder = 100

// pathEnvironment is what the policy is told of an environment when it decides a
// role path: the path is a function of the definitions, and the account and
// region are a deployment's.
func pathEnvironment(env naming.Environment) naming.Environment {
	return naming.Environment{Name: env.Name, Type: env.Type}
}

// checkRolePath holds the policy's answer to what the deployment's permissions
// need of it. rdk cannot see the other projects that share an account, so it
// asks the policy about one that is not there: a policy whose path does not tell
// projects apart is refused. That is a probe, not a proof, and says nothing
// about a repository that uses another policy.
func checkRolePath(namer naming.Namer, project string, env naming.Environment, p string) error {
	if err := naming.CheckRolePath(p); err != nil {
		return err
	}
	other := probe(project)
	if q, err := namer.RolePath(other, pathEnvironment(env)); err == nil && naming.PathsOverlap(p, q) {
		return fmt.Errorf("path %q for project %q and %q for another project overlap, so two projects in one account could reach each other's roles", p, project, q)
	}
	return nil
}

// checkParameterPath is checkRolePath for the path of SSM parameters.
func checkParameterPath(namer naming.Namer, project string, env naming.Environment, p string) error {
	if err := naming.CheckParameterPath(p); err != nil {
		return err
	}
	if q, err := namer.ParameterPath(probe(project), pathEnvironment(env)); err == nil && naming.PathsOverlap(p, q) {
		return fmt.Errorf("path %q for project %q and %q for another project overlap, so one project could read the parameters of another in the account", p, project, q)
	}
	return nil
}

// probe is a project that is not this one.
func probe(project string) string {
	if project == "rdk-probe" {
		return "rdk-probe-2"
	}
	return "rdk-probe"
}

// request is the policy's question for one need. A need with a Suffix asks for
// a name that leaves room for it; the caller appends it to the answer.
func request(project string, env naming.Environment, resource string, need naming.Need) naming.NameRequest {
	return naming.NameRequest{
		Data:      naming.NameData{Project: project, Environment: env, Resource: resource, Qualifier: need.Qualifier},
		Shape:     need.PolicyShape(),
		Namespace: need.Namespace,
		Tag:       need.Label,
	}
}

// policyClashes is what the policy reports, with whole names: the policy was
// never told of a need's Suffix, so its clashes show the names without it.
func (r namingRun) policyClashes() []naming.Clash {
	cs := slices.Clone(r.namer.Clashes())
	for i, c := range cs {
		cs[i].Name += r.suffixes[suffixKey{c.Namespace, c.A.Data, c.A.Tag}]
	}
	return cs
}

// nameBootstrap asks for rdk's own names in env and returns the answers for the
// re-check. file is where a problem is reported: the config, since the names
// come from the project and environment names and not from a definition of
// their own.
func nameBootstrap(namer naming.Namer, project string, env naming.Environment, file string, table *naming.Table, ds *[]diag.Diagnostic, internal func(file, format string, args ...any)) []answered {
	needs, err := bootstrap.Needs(env)
	if err != nil {
		internal(file, "rdk cannot describe the names its own roles need in environment %q: %v", env.Name, err)
		return nil
	}
	return nameOwn(needs, bootstrap.Resource, namer, project, env, file, table, ds, internal)
}

// nameHelpers does the same for the functions of rdk's own that the definitions need (DD-65). The
// deployment's permissions cover only names that begin as a resource's do.
func nameHelpers(resources []parse.Definition, lookup func(string) (kind.Kind, bool), namer naming.Namer, project string, env naming.Environment, file string, table *naming.Table, ds *[]diag.Diagnostic, internal func(file, format string, args ...any)) []answered {
	var kinds []kind.Kind
	for _, d := range resources {
		if k, ok := lookup(d.Kind); ok {
			kinds = append(kinds, k)
		}
	}
	var out []answered
	for _, h := range kind.HelpersOf(kinds) {
		needs, err := h.NameNeeds(env)
		if err != nil {
			internal(file, "rdk cannot describe the names that its helper %q needs in environment %q: %v", h.Name, env.Name, err)
			continue
		}
		for _, a := range nameOwn(needs, h.Call(), namer, project, env, file, table, ds, internal) {
			if prefix := bootstrap.NamePrefix(project, env.Name, a.req.Shape.Style); !strings.HasPrefix(a.name, prefix) {
				internal(file, "naming policy returned %q for the %s %q in environment %q, which does not begin with %q; the deployment's permissions cover no other name", a.name, a.req.Tag, h.Name, env.Name, prefix)
				continue
			}
			out = append(out, a)
		}
	}
	return out
}

// nameOwn asks for names of rdk's own, which the table has under key.
func nameOwn(needs []naming.Need, key string, namer naming.Namer, project string, env naming.Environment, file string, table *naming.Table, ds *[]diag.Diagnostic, internal func(file, format string, args ...any)) []answered {
	var out []answered
	for order, need := range needs {
		req := request(project, env, bootstrap.Resource, need)
		name, err := namer.Name(req)
		if err != nil {
			nd := notPossible(project, parse.Definition{Name: bootstrap.Resource, File: file}, env, need, err)
			// The generic hint tells the author to shorten a resource name
			// they do not have.
			nd.Summary = fmt.Sprintf("environment %q: cannot name the %s that rdk deploys with: %v", env.Name, need.Label, err)
			nd.Hint = "shorten the project name or the environment name"
			*ds = append(*ds, nd)
			continue
		}
		if err := naming.Check(need.Shape, name); err != nil {
			internal(file, "naming policy returned %q for the %s in environment %q, which breaks its shape: %v", name, need.Label, env.Name, err)
			continue
		}
		out = append(out, answered{req, name})
		table.Set(env.Name, key, naming.Item{Input: need.Input, Label: need.Label, Name: name, Order: order})
	}
	return out
}

// notPossible turns a policy error into name-not-possible, with the numbers
// when the policy said the name was the wrong length.
func notPossible(project string, d parse.Definition, env naming.Environment, need naming.Need, err error) diag.Diagnostic {
	nd := diag.Diagnostic{
		Code:    diag.CodeNameNotPossible,
		File:    d.File,
		Field:   "name",
		Summary: fmt.Sprintf("environment %q: cannot name the %s of %q: %v", env.Name, need.Label, d.Name, err),
		Hint:    "shorten or correct the resource name, the project name or the environment name",
	}
	var le *naming.LengthError
	if errors.As(err, &le) {
		n := le.Length
		if n > le.Max {
			if need.Suffix != "" {
				nd.Summary += fmt.Sprintf(" (the provider requires %q after it, which takes up to %d of the %d characters)",
					need.Suffix, len(naming.WithStandIns(need.Suffix)), need.Shape.MaxLength)
			}
			room := len(d.Name) - (n - le.Max)
			if room >= 1 {
				nd.Hint = fmt.Sprintf("shorten the resource name %q to at most %d characters for environment %q; a shorter project or environment name also helps", d.Name, room, env.Name)
			} else {
				nd.Hint = fmt.Sprintf("even a one-character resource name would be too long for environment %q; shorten the project or environment name", env.Name)
			}
			if need.LengthHint != "" {
				nd.Hint += "; " + need.LengthHint
			}
		} else {
			nd.Hint = fmt.Sprintf("make the resource name %q at least %d characters longer", d.Name, le.Min-n)
		}
	}
	var we *naming.WordError
	if errors.As(err, &we) {
		// No word goes over the dashes between the parts, so at least one part has it whole.
		var parts []string
		for _, p := range []struct{ what, name string }{{"project's", project}, {"environment's", env.Name}, {"resource's", d.Name}} {
			if strings.Contains(p.name, we.Word) {
				parts = append(parts, fmt.Sprintf("the %s name, %q", p.what, p.name))
			}
		}
		if len(parts) > 0 {
			nd.Hint = fmt.Sprintf("change %s: it may not have %q in it, in a longer word either", strings.Join(parts, ", and "), we.Word)
		}
	}
	return nd
}

// where says which file a clash side comes from; rdk's own names have none.
func where(resource string, files map[string]string) string {
	if resource == bootstrap.Resource {
		return "rdk's own names"
	}
	return files[resource]
}

// clashDiagnostic describes a clash. forceInternal is for a clash the policy
// failed to report, which is internal whoever it is between.
func clashDiagnostic(c naming.Clash, files map[string]string, why string, forceInternal bool) diag.Diagnostic {
	side := func(s naming.Side) string {
		if s.Data.Resource == bootstrap.Resource {
			return fmt.Sprintf("the %s that rdk deploys with in environment %q", s.Tag, s.Data.Environment.Name)
		}
		return fmt.Sprintf("the %s of %q in environment %q", s.Tag, s.Data.Resource, s.Data.Environment.Name)
	}
	both := fmt.Sprintf("%s and %s are both named %q", side(c.A), side(c.B), c.Name)
	sameDefinition := c.A.Data.Resource == c.B.Data.Resource && c.A.Data.Environment.Name == c.B.Data.Environment.Name
	file := files[c.A.Data.Resource]
	if c.A.Data.Resource == bootstrap.Resource && !sameDefinition {
		// rdk's side has no file of its own; the author's is the one to fix.
		file = files[c.B.Data.Resource]
	}
	switch {
	case forceInternal:
		return diag.Diagnostic{Code: diag.CodeInternal, File: file, Field: "name",
			Summary: why + ": " + both, Hint: "this is an rdk bug: report it"}
	case sameDefinition:
		return diag.Diagnostic{Code: diag.CodeInternal, File: file, Field: "name",
			Summary: "a kind asked for two names in one namespace without qualifiers: " + both,
			Hint:    "this is an rdk bug: report it"}
	}
	return diag.Diagnostic{
		Code:  diag.CodeNameClash,
		File:  file,
		Field: "name",
		Summary: fmt.Sprintf("%s (%s and %s; the same name in the same namespace is refused by the provider)", both,
			where(c.A.Data.Resource, files), where(c.B.Data.Resource, files)),
		Hint: "rename one of the resources or environments; the default policy joins names with dashes, so for example environment prod with resource eu-api matches environment prod-eu with resource api",
	}
}

// NameClashes repeats the clash check for each deployment with its real
// account numbers and regions, which the definitions do not have: NameTable
// keys the namespaces by account name and cannot see that two account names are
// one number. A clash found only this way is reported once per deployment,
// against its file; one NameTable already found is not repeated. So is a bucket
// with the name of the deployment's state bucket (stateBucketClashes). Names, their
// lengths and shapes are the same as in NameTable (the policy makes them from
// the definitions alone), so only clashes are looked at. An environment the
// deployment has no entry for is skipped: the deployment's own checks report it.
// The result is sorted, so it does not depend on the order of the definitions
// or the deployments.
func NameClashes(defs []parse.Definition, deps []deployment.Deployment, policy naming.Policy) []diag.Diagnostic {
	return nameClashes(defs, deps, policy, kind.Lookup)
}

func nameClashes(defs []parse.Definition, deps []deployment.Deployment, policy naming.Policy, lookup func(string) (kind.Kind, bool)) []diag.Diagnostic {
	declared := environments(defs)
	if len(declared) == 0 {
		return nil
	}
	// What the definitions alone already show, to leave out below. A clash is
	// known by what clashes, not by the accounts and regions its namespace was
	// built from.
	type key struct{ a, b, name string }
	side := func(s naming.Side) string {
		return s.Data.Resource + "\x00" + s.Data.Environment.Name + "\x00" + s.Tag
	}
	known := map[key]bool{}
	base := requestNames(defs, declared, policy, lookup)
	for _, c := range clashesOf(base.answers) {
		known[key{side(c.A), side(c.B), c.Name}] = true
	}
	var ds []diag.Diagnostic
	for _, dep := range deps {
		var envs []naming.Environment
		for _, e := range declared {
			if data, ok := dep.Environments[e.Name]; ok {
				envs = append(envs, naming.Environment{Name: e.Name, Type: e.Type, Account: data.Account, Region: data.Region})
			}
		}
		run := requestNames(defs, envs, policy, lookup)
		for _, c := range clashesOf(run.answers) {
			if known[key{side(c.A), side(c.B), c.Name}] {
				continue
			}
			d := clashDiagnostic(c, run.files, "", false)
			d.File = dep.File
			d.Field = ""
			a, b := dep.Environments[c.A.Data.Environment.Name], dep.Environments[c.B.Data.Environment.Name]
			if a.AccountName == b.AccountName {
				// One account name is one account in the definitions too, so
				// what only the deployment shows is that the regions are equal.
				d.Summary += fmt.Sprintf("; in this deployment both environments use the account %q in the region %s", a.AccountName, a.Region)
				d.Hint = "the deployment puts both environments in one region of one account, so their names share one namespace; give them different regions, or rename a resource or environment"
			} else {
				d.Summary += fmt.Sprintf("; in this deployment %q and %q are one account", a.AccountName, b.AccountName)
				d.Hint = "the deployment maps different account names to the same account number, so their names share one namespace; give them different numbers, or rename a resource or environment"
			}
			ds = append(ds, d)
		}
		ds = append(ds, stateBucketClashes(dep, run)...)
	}
	slices.SortFunc(ds, func(a, b diag.Diagnostic) int {
		return strings.Compare(a.File+"\x00"+a.Summary, b.File+"\x00"+b.Summary)
	})
	return ds
}

// stateBucketClashes finds the names in one deployment's pass that are the name
// of one of its Terraform state buckets. The state bucket is no request: its
// name is the deployment's aws.state_prefix, not the policy's answer, and
// several environments may share one. Looking at one deployment at a time is
// enough, because two may not share an account (deployment-account-shared).
func stateBucketClashes(dep deployment.Deployment, run namingRun) []diag.Diagnostic {
	state := map[string]bool{} // namespace and name
	for _, e := range dep.Environments {
		ns, err := bootstrap.StateBucketNamespace(e.Account, e.Region)
		if err != nil {
			continue // no usable account or region, which other checks report
		}
		state[ns+"\x00"+bootstrap.StateBucketName(dep.StatePrefix, e.Account, e.Region)] = true
	}
	var ds []diag.Diagnostic
	for _, a := range run.answers {
		env := a.req.Data.Environment
		if !state[a.req.Namespace+"\x00"+naming.Expand(a.name, env.Account, env.Region)] {
			continue
		}
		ds = append(ds, diag.Diagnostic{
			Code:  diag.CodeNameClash,
			File:  dep.File,
			Field: "aws.state_prefix",
			Summary: fmt.Sprintf("the %s of %q in environment %q (%s) and the Terraform state bucket that aws.state_prefix %q gives are both named %q",
				a.req.Tag, a.req.Data.Resource, env.Name, where(a.req.Data.Resource, run.files), dep.StatePrefix, a.name),
			Hint: "rename the resource, or choose another aws.state_prefix; if this account is already bootstrapped, rename the resource, because its state is in the bucket the prefix names",
		})
	}
	return ds
}

// clashesOf finds the equal names among the answers, independently of the
// policy that gave them.
func clashesOf(answers []answered) []naming.Clash {
	var tracker naming.Tracker
	for _, a := range answers {
		tracker.Add(a.req, a.name)
	}
	return tracker.Clashes()
}
