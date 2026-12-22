package apply

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/bootstrap"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/config"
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
	var table naming.Table
	envs := environments(defs)
	if len(envs) == 0 {
		return table, nil
	}
	var project, statePrefix string
	// files maps a name to the definition's file. "rdk" is no definition: its
	// names are rdk's own, so it maps to the config that supplies the project.
	files := map[string]string{}
	var resources []parse.Definition
	for _, d := range defs {
		switch d.Kind {
		case "config":
			project, _ = d.Attrs["name"].(string)
			statePrefix = config.StatePrefix(d.Attrs)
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
	var fixed []answered
	var answers []answered
	// The account stack is named by state.prefix: one per account and region,
	// whatever environments share it. Fixed, so it skips the policy, but it is
	// registered in the same namespace as every roles stack.
	accountStacks := map[[2]string]bool{}
	for _, env := range envs {
		key := [2]string{env.Account, env.Region}
		if accountStacks[key] {
			continue
		}
		accountStacks[key] = true
		ns, err := bootstrap.AccountStackNamespace(env.Account, env.Region)
		if err != nil {
			internal(files[bootstrap.Resource], "rdk cannot describe the namespace of its account stack in %s %s: %v", env.Account, env.Region, err)
			continue
		}
		fixed = append(fixed, answered{naming.NameRequest{
			Data:      naming.NameData{Project: project, Environment: naming.Environment{Account: env.Account, Region: env.Region}, Resource: bootstrap.Resource, Qualifier: bootstrap.AccountStackQualifier},
			Namespace: ns,
			Tag:       bootstrap.AccountStackLabel,
		}, statePrefix})
	}
	for _, env := range envs {
		for _, d := range resources {
			k, _ := lookup(d.Kind)
			named, ok := k.(kind.Named)
			if !ok {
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
				req := naming.NameRequest{
					Data:      naming.NameData{Project: project, Environment: env, Resource: d.Name, Qualifier: need.Qualifier},
					Shape:     need.Shape,
					Namespace: need.Namespace,
					Tag:       need.Label,
				}
				name, err := namer.Name(req)
				if err != nil {
					ds = append(ds, notPossible(d, env, need, err))
					continue
				}
				if err := naming.Check(need.Shape, name); err != nil {
					internal(d.File, "naming policy returned %q for the %s of %q in environment %q, which breaks its shape: %v", name, need.Label, d.Name, env.Name, err)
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
	}

	reported := map[naming.Clash]bool{}
	for _, c := range namer.Clashes() {
		reported[c] = true
		ds = append(ds, clashDiagnostic(c, files, "", false))
	}
	// Independent of the policy: whatever it did or did not report, equal
	// names in one namespace are found again here. One it left out is its bug.
	var tracker naming.Tracker
	for _, a := range answers {
		tracker.Add(a.req, a.name)
	}
	for _, a := range fixed {
		tracker.Add(a.req, a.name)
	}
	for _, c := range tracker.Clashes() {
		if isAccountStack(c.A) || isAccountStack(c.B) {
			// The policy never saw the fixed name, so it could not report it:
			// this is the only place the clash is found, and it is the user's.
			ds = append(ds, clashDiagnostic(c, files, "", false))
			continue
		}
		if !reported[c] {
			ds = append(ds, clashDiagnostic(c, files, "naming policy returned equal names without reporting the clash", true))
		}
	}

	slices.SortFunc(ds, func(a, b diag.Diagnostic) int {
		return strings.Compare(a.File+"\x00"+a.Code+"\x00"+a.Summary, b.File+"\x00"+b.Code+"\x00"+b.Summary)
	})
	return table, ds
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
	var out []answered
	for order, need := range needs {
		req := naming.NameRequest{
			Data:      naming.NameData{Project: project, Environment: env, Resource: bootstrap.Resource, Qualifier: need.Qualifier},
			Shape:     need.Shape,
			Namespace: need.Namespace,
			Tag:       need.Label,
		}
		name, err := namer.Name(req)
		if err != nil {
			nd := notPossible(parse.Definition{Name: bootstrap.Resource, File: file}, env, need, err)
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
		table.Set(env.Name, bootstrap.Resource, naming.Item{Input: need.Input, Label: need.Label, Name: name, Order: order})
	}
	return out
}

// notPossible turns a policy error into name-not-possible, with the numbers
// when the policy said the name was the wrong length.
func notPossible(d parse.Definition, env naming.Environment, need naming.Need, err error) diag.Diagnostic {
	nd := diag.Diagnostic{
		Code:    diag.CodeNameNotPossible,
		File:    d.File,
		Field:   "name",
		Summary: fmt.Sprintf("environment %q: cannot name the %s of %q: %v", env.Name, need.Label, d.Name, err),
		Hint:    "shorten or correct the resource name, the project name or the environment name",
	}
	var le *naming.LengthError
	if errors.As(err, &le) {
		n := len(le.Name)
		if n > le.Max {
			room := len(d.Name) - (n - le.Max)
			if room >= 1 {
				nd.Hint = fmt.Sprintf("shorten the resource name %q to at most %d characters for environment %q; a shorter project or environment name also helps", d.Name, room, env.Name)
			} else {
				nd.Hint = fmt.Sprintf("even a one-character resource name would be too long for environment %q; shorten the project or environment name", env.Name)
			}
		} else {
			nd.Hint = fmt.Sprintf("make the resource name %q at least %d characters longer", d.Name, le.Min-n)
		}
	}
	return nd
}

// where says which file a clash side comes from; rdk's own names have none.
func where(s naming.Side, files map[string]string) string {
	if isAccountStack(s) {
		return files[bootstrap.Resource]
	}
	if s.Data.Resource == bootstrap.Resource {
		return "rdk's own names"
	}
	return files[s.Data.Resource]
}

// isAccountStack says whether the side is the account stack, whose name is
// the state prefix and has no environment of its own.
func isAccountStack(s naming.Side) bool {
	return s.Data.Resource == bootstrap.Resource && s.Data.Qualifier == bootstrap.AccountStackQualifier
}

// clashDiagnostic describes a clash. forceInternal is for a clash the policy
// failed to report, which is internal whoever it is between.
func clashDiagnostic(c naming.Clash, files map[string]string, why string, forceInternal bool) diag.Diagnostic {
	side := func(s naming.Side) string {
		if isAccountStack(s) {
			return fmt.Sprintf("the %s of account %s in %s", s.Tag, s.Data.Environment.Account, s.Data.Environment.Region)
		}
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
	accountStack := isAccountStack(c.A) || isAccountStack(c.B)
	if accountStack {
		file = files[bootstrap.Resource]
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
	hint := defaultHint
	if accountStack {
		hint = "change state.prefix, or rename the environment or the project so the roles stack's name differs; the account stack is named by state.prefix alone"
	}
	return diag.Diagnostic{
		Code:  diag.CodeNameClash,
		File:  file,
		Field: "name",
		Summary: fmt.Sprintf("%s (%s and %s; the same name in the same namespace is refused by the provider)", both,
			where(c.A, files), where(c.B, files)),
		Hint: hint,
	}
}

const defaultHint = "rename one of the resources or environments; the default policy joins names with dashes, so for example environment prod with resource eu-api matches environment prod-eu with resource api"
