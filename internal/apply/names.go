package apply

import (
	"errors"
	"fmt"
	"slices"
	"strings"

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
	var table naming.Table
	envs := environments(defs)
	if len(envs) == 0 {
		return table, nil
	}
	var project string
	files := map[string]string{} // resource name -> file
	var resources []parse.Definition
	for _, d := range defs {
		switch d.Kind {
		case "config":
			project, _ = d.Attrs["name"].(string)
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

// clashDiagnostic describes a clash. forceInternal is for a clash the policy
// failed to report, which is internal whoever it is between.
func clashDiagnostic(c naming.Clash, files map[string]string, why string, forceInternal bool) diag.Diagnostic {
	side := func(s naming.Side) string {
		return fmt.Sprintf("the %s of %q in environment %q", s.Tag, s.Data.Resource, s.Data.Environment.Name)
	}
	both := fmt.Sprintf("%s and %s are both named %q", side(c.A), side(c.B), c.Name)
	sameDefinition := c.A.Data.Resource == c.B.Data.Resource && c.A.Data.Environment.Name == c.B.Data.Environment.Name
	file := files[c.A.Data.Resource]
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
			files[c.A.Data.Resource], files[c.B.Data.Resource]),
		Hint: "rename one of the resources or environments; the default policy joins names with dashes, so for example environment prod with resource eu-api matches environment prod-eu with resource api",
	}
}
