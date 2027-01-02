package apply

import (
	"cmp"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jarrod-lowe/rdk/internal/bootstrap"
	"github.com/jarrod-lowe/rdk/internal/classification"
	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/generate"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/lambda"
	"github.com/jarrod-lowe/rdk/internal/kind/scheduledtests"
	"github.com/jarrod-lowe/rdk/internal/kind/stepfunction"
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
	var own, reads, access []part
	for _, d := range declared {
		n, read, err := permissionsSize([]perm.Declared{d})
		if err != nil {
			return nil, err
		}
		own = append(own, part{d.Definition, d.File, n})
		reads = append(reads, part{d.Definition, d.File, read - bootstrap.ReadOwn})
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
	size, read, err := permissionsSize(declared)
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
	if read > perm.MaxSize {
		fits = false
		file, list := largest(reads)
		ds = append(ds, diag.Diagnostic{
			Code:    diag.CodePermissionsTooLarge,
			File:    file,
			Field:   perm.Field,
			Summary: fmt.Sprintf("with what the definitions' permissions let both deploy roles read, the policy of that is %d characters, and IAM takes %d; rdk's own part is %d, and each definition alone adds, largest first: %s", read, perm.MaxSize, bootstrap.ReadOwn, list),
			Hint:    "each service that a statement names takes some 60 to 80 characters, and up to 400 where rdk denies calls that return contents; and each resource of iam, lambda, logs and s3, and of a statement with ssm:GetParameter, takes its length: name one path with a wildcard in place of several",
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

// checkInlinePolicies finds the consumers that get more by `access` than IAM takes in
// a role's own policies. The boundary's size says nothing of it: there, the actions of a
// statement are together, and here each has one of its own. A module of the user's may
// give each policy to another role, so there each has to fit alone. A function, or tests that run
// all the time, whose classification lists Regions has one more policy, and then all of its connections are counted, whether or not one
// has `access`.
func checkInlinePolicies(defs []parse.Definition, graph connect.Graph, classes classification.Table) ([]diag.Diagnostic, error) {
	var ds []diag.Diagnostic
	for _, d := range defs {
		node, _ := graph.Node(d.Name)
		access := map[string][]perm.Statement{}
		documents := map[string]int{} // the sizes of policies that the target's module writes
		var others []perm.Out
		for _, r := range node.Rendered() {
			if statements, ok := r.Access(); ok {
				access[r.Source()] = append(access[r.Source()], statements...)
			}
			if d, ok := r.Document(); ok {
				documents[r.Source()] = d.Size
			}
			if p, ok := r.Policy(); ok {
				others = append(others, perm.Out{Actions: p.Actions, Resources: p.Resources, Condition: p.Condition})
			}
		}
		var parts []part
		total := 0
		for _, target := range slices.Sorted(maps.Keys(access)) {
			n, ok := documents[target]
			if !ok {
				var err error
				if n, err = perm.InlineSize(access[target]); err != nil {
					return nil, err
				}
			}
			parts, total = append(parts, part{target, d.File, n}), total+n
		}
		k, _ := kind.Lookup(d.Kind)
		if a, ok := k.(kind.Accessor); ok && d.Kind == stepfunction.Name { // its own are for its one role
			for _, p := range a.Access(d.Attrs) {
				n, err := perm.InlineSize(p.Statements)
				if err != nil {
					return nil, err
				}
				parts, total = append(parts, part{"its own " + p.Name, d.File, n}), total+n
			}
		}
		if rule, ok := classes.RegionRule(d.Name); ok && (d.Kind == lambda.Name || d.Kind == scheduledtests.Name || d.Kind == stepfunction.Name) {
			n := lambda.RegionsPolicySize(rule)
			parts, total = append(parts, part{"the Regions of its classification", d.File, n}), total+n
		}
		if len(parts) == 0 {
			continue
		}
		if d.Kind == lambda.Name {
			parts, total = append(parts, part{"the one about its traces", d.File, lambda.TracesPolicySize}), total+lambda.TracesPolicySize
		}
		who, all := "the function's role gets", "for all of a role's own policies together"
		by := "connections"
		if d.Kind == stepfunction.Name {
			who, by = "the step function's role gets", "connections and extra_permissions"
		}
		if _, ok := k.(kind.UserModule); ok {
			parts = slices.DeleteFunc(parts, func(p part) bool { return p.size <= perm.MaxInline })
			who, all = "the module gets a policy_json of", "for a role's own policies"
			total = 0
			for _, p := range parts {
				total = max(total, p.size)
			}
		} else if len(others) > 0 {
			doc, err := perm.Document(others, func(s string) string {
				return reference.ReplaceAllString(s, strings.Repeat("x", perm.OutputLength))
			})
			if err != nil {
				return nil, err
			}
			n := utf8.RuneCount(doc)
			parts, total = append(parts, part{"rdk's own for the other connections", d.File, n}), total+n
		}
		if total <= perm.MaxInline {
			continue
		}
		file, list := largest(parts)
		ds = append(ds, diag.Diagnostic{
			Code:    diag.CodePermissionsTooLarge,
			File:    file,
			Field:   "connections",
			Summary: fmt.Sprintf("by its %s, %s about %d characters, and IAM takes %d %s; largest first: %s (an output is counted as %d, as its length is not known yet)", by, who, total, perm.MaxInline, all, list, perm.OutputLength),
			Hint:    "each action takes a statement of its own there, so in the access of the largest use a wildcard in the action, such as dynamodb:Get*, in place of several; or connect to fewer profiles",
		})
	}
	return ds, nil
}

// reference is a value of another module's, in Terraform's form.
var reference = regexp.MustCompile(`\$\{[^}]*\}`)

// permissionsSize is the length of the deploy role's policy in the environment with the
// longest names, and that of the policy of what both roles may read.
func permissionsSize(declared []perm.Declared) (own, read int, err error) {
	policy, err := perm.Build(declared)
	if err != nil {
		return 0, 0, err
	}
	doc, err := perm.Document(policy.Statements(), perm.Longest.Fill)
	if err != nil {
		return 0, 0, err
	}
	read, err = bootstrap.ReadSize(policy)
	return utf8.RuneCount(doc), read, err
}

// boundarySize is the same for the boundary, with rdk's own part.
func boundarySize(profiles []perm.Profile) (int, error) {
	access, err := perm.BuildAccess(profiles)
	if err != nil {
		return 0, err
	}
	return bootstrap.BoundarySize(access)
}
