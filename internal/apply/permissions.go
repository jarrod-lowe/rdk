package apply

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jarrod-lowe/rdk/internal/bootstrap"
	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/generate"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/pipeline"
)

// checkPermissions compares what the definitions ask the deployment, and in their
// access the roles of the environment, to be allowed with where it runs, and with the size of one policy. An error is an rdk bug.
func checkPermissions(defs []parse.Definition, deps []deployment.Deployment) ([]diag.Diagnostic, error) {
	declared, profiles := generate.Declared(defs), generate.Profiles(defs)
	if len(declared) == 0 && len(profiles) == 0 {
		return nil, nil
	}
	project := ""
	places := map[string]perm.Place{} // sorted by key below
	for _, d := range defs {
		switch d.Kind {
		case "config":
			project = d.Name
		case "environment":
			places[d.Name] = perm.Place{Environment: d.Name}
		}
	}
	for _, dep := range deps {
		for name, e := range dep.Environments {
			delete(places, name)
			places[name+" "+dep.Path.String()] = perm.Place{Environment: name, Deployment: dep.Path.String(), Partition: pipeline.Partition(e.Region)}
		}
	}
	var where []perm.Place
	for _, key := range slices.Sorted(maps.Keys(places)) {
		where = append(where, places[key])
	}
	var ds []diag.Diagnostic
	for _, d := range declared {
		for _, p := range perm.Check(d.Statements, project, where) {
			ds = append(ds, diag.Diagnostic{Code: p.Code, File: d.File, Field: p.Field, Summary: p.Summary, Hint: p.Hint})
		}
	}
	for _, d := range profiles {
		for _, p := range perm.Check(d.Statements, project, where) {
			ds = append(ds, diag.Diagnostic{Code: p.Code, File: d.File, Field: p.Field, Summary: p.Summary, Hint: p.Hint})
		}
	}
	if len(declared) == 0 {
		return ds, nil
	}
	for _, p := range perm.Creations(declared) {
		ds = append(ds, diag.Diagnostic{Code: p.Code, File: p.File, Field: p.Field, Summary: p.Summary, Hint: p.Hint})
	}
	size, err := permissionsSize(declared)
	if err != nil {
		return nil, err
	}
	if size <= perm.MaxSize {
		policy, err := perm.Build(declared)
		if err != nil {
			return nil, err
		}
		roles, err := bootstrap.RolesTemplate(policy)
		if err != nil {
			return nil, err
		}
		if len(roles) > bootstrap.MaxTemplate {
			ds = append(ds, diag.Diagnostic{
				Code:    diag.CodePermissionsTooLarge,
				File:    declared[0].File,
				Field:   perm.Field,
				Summary: fmt.Sprintf("with the definitions' permissions, and who asks for each and why, the roles' CloudFormation template is %d bytes, and CloudFormation takes %d", len(roles), bootstrap.MaxTemplate),
				Hint:    "shorten the reasons in without_tags",
			})
		}
		return ds, nil
	}
	type part struct {
		perm.Declared
		size int
	}
	var parts []part
	for _, d := range declared {
		n, err := permissionsSize([]perm.Declared{d})
		if err != nil {
			return nil, err
		}
		parts = append(parts, part{d, n})
	}
	slices.SortFunc(parts, func(a, b part) int { return cmp.Or(b.size-a.size, strings.Compare(a.Definition, b.Definition)) })
	var list []string
	for _, p := range parts {
		list = append(list, fmt.Sprintf("%s (%d)", p.Definition, p.size))
	}
	return append(ds, diag.Diagnostic{
		Code:    diag.CodePermissionsTooLarge,
		File:    parts[0].File,
		Field:   perm.Field,
		Summary: fmt.Sprintf("the definitions' permissions are %d characters together, and IAM takes %d in the one policy that holds them; each alone, with what rdk adds, largest first: %s", size, perm.MaxSize, strings.Join(list, ", ")),
		Hint:    "use fewer or shorter statements: a wildcard in the action, or one statement with several resources",
	}), nil
}

// permissionsSize is the policy's length in the environment with the longest names.
func permissionsSize(declared []perm.Declared) (int, error) {
	policy, err := perm.Build(declared)
	if err != nil {
		return 0, err
	}
	doc, err := perm.Document(policy.Statements(), perm.Longest.Fill)
	return utf8.RuneCount(doc), err
}
