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
	for _, p := range perm.Creations(declared) {
		ds = append(ds, diag.Diagnostic{Code: p.Code, File: p.File, Field: p.Field, Summary: p.Summary, Hint: p.Hint})
	}
	var own, access []part
	for _, d := range declared {
		n, err := permissionsSize([]perm.Declared{d})
		if err != nil {
			return nil, err
		}
		own = append(own, part{d.Definition, d.File, n})
	}
	for i, d := range profiles {
		if i > 0 && profiles[i-1].Definition == d.Definition {
			continue
		}
		var of []perm.Profile
		for _, p := range profiles {
			if p.Definition == d.Definition {
				of = append(of, p)
			}
		}
		n, err := boundarySize(of)
		if err != nil {
			return nil, err
		}
		access = append(access, part{d.Definition, d.File, n - bootstrap.BoundaryOwn})
	}
	size, err := permissionsSize(declared)
	if err != nil {
		return nil, err
	}
	boundary, err := boundarySize(profiles)
	if err != nil {
		return nil, err
	}
	const hint = "use fewer or shorter statements: a wildcard in the action, or one statement with several resources"
	fits := true
	if len(own) > 0 && size > perm.MaxSize {
		fits = false
		file, list := largest(own)
		ds = append(ds, diag.Diagnostic{
			Code:    diag.CodePermissionsTooLarge,
			File:    file,
			Field:   perm.Field,
			Summary: fmt.Sprintf("the definitions' permissions are %d characters together, and IAM takes %d in the one policy that holds them; each alone, with what rdk adds, largest first: %s", size, perm.MaxSize, list),
			Hint:    hint,
		})
	}
	if boundary > perm.MaxSize {
		fits = false
		file, list := largest(access)
		ds = append(ds, diag.Diagnostic{
			Code:    diag.CodePermissionsTooLarge,
			File:    file,
			Field:   "access",
			Summary: fmt.Sprintf("with the definitions' access, the permissions boundary is %d characters, and IAM takes %d; rdk's own part is %d, and each definition alone adds, largest first: %s", boundary, perm.MaxSize, bootstrap.BoundaryOwn, list),
			Hint:    hint + ", or resources by their outputs, which take the least",
		})
	}
	if !fits {
		return ds, nil
	}
	policy, err := generate.Permissions(defs)
	if err != nil {
		return nil, err
	}
	roles, err := bootstrap.RolesTemplate(policy)
	if err != nil {
		return nil, err
	}
	if len(roles) > bootstrap.MaxTemplate {
		file, field, hint := "", perm.Field, "shorten the reasons in without_tags"
		if len(own) > 0 {
			file = own[0].file
		} else {
			file, field, hint = access[0].file, "access", "use fewer or shorter statements"
		}
		ds = append(ds, diag.Diagnostic{
			Code:    diag.CodePermissionsTooLarge,
			File:    file,
			Field:   field,
			Summary: fmt.Sprintf("with the definitions' permissions, and who asks for each and why, the roles' CloudFormation template is %d bytes, and CloudFormation takes %d", len(roles), bootstrap.MaxTemplate),
			Hint:    hint,
		})
	}
	return ds, nil
}

// part is what one definition adds to a policy.
type part struct {
	definition, file string
	size             int
}

// largest gives the file of the largest, and all of them in words.
func largest(parts []part) (file, list string) {
	slices.SortFunc(parts, func(a, b part) int {
		return cmp.Or(b.size-a.size, strings.Compare(a.definition, b.definition))
	})
	var words []string
	for _, p := range parts {
		words = append(words, fmt.Sprintf("%s (%d)", p.definition, p.size))
	}
	return parts[0].file, strings.Join(words, ", ")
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

// boundarySize is the same for the boundary, with rdk's own part.
func boundarySize(profiles []perm.Profile) (int, error) {
	access, err := perm.BuildAccess(profiles)
	if err != nil {
		return 0, err
	}
	return bootstrap.BoundarySize(access)
}
