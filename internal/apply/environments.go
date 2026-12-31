package apply

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/bootstrap"
	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/gitremote"
	"github.com/jarrod-lowe/rdk/internal/kind/environment"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// environments returns the declared environments sorted by name, as the
// definitions alone describe them: each with the name of its account (a
// definition says which account an environment uses, not its number) and no
// known region. The region is the deployment's data, so each environment gets a
// region of its own, which no other environment shares: a name that depends on
// the region is never found clashing here, only against a deployment's real
// regions (NameClashes).
func environments(defs []parse.Definition) []naming.Environment {
	var out []naming.Environment
	for _, d := range defs {
		if d.Kind == "environment" {
			e := environment.FromAttrs(d.Attrs)
			e.Region = "unknown-region-of-" + e.Name
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b naming.Environment) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// noEnvironments is the warning for a repo that declares none: rdk still
// generates everything, but no names exist yet and nothing can be deployed.
func noEnvironments() diag.Diagnostic {
	return diag.Diagnostic{
		Code:    diag.CodeNoEnvironments,
		File:    DefsDir,
		Summary: "no environment is defined, so no physical names or variables files are generated and nothing can be deployed yet",
		Hint:    "add a definition such as rdk/dev.yaml with kind: environment, name, description, type and account (an account name), and give that account's number and the environment's region in a deployment file under rdk/deployments/",
	}
}

// maxBucketNameLen is S3's limit on a bucket name.
const maxBucketNameLen = 63

// resolveDeployments checks every loaded deployment file against the
// definitions (each on its own) and against one another (an account number
// belongs to one deployment), and resolves each into the Deployment the
// generators read. A file with a problem still resolves to what it does have,
// so the checks that follow can run and report with it, and the problems are
// returned as errors the caller must stop on. The deployments are in file
// order, and the diagnostics sorted, whatever the order of files.
//
// zones is the zones of domain names, with what asks them for names.
func resolveDeployments(defs []parse.Definition, files []deployment.File, zones []deployment.ViewZone) ([]deployment.Deployment, []diag.Diagnostic) {
	view := deployment.View{Zones: zones}
	accountOf := map[string]string{} // environment name -> account name
	for _, d := range defs {
		if d.Kind == "environment" {
			e := environment.FromAttrs(d.Attrs)
			view.Environments = append(view.Environments, deployment.ViewEnvironment{Name: e.Name, Account: e.Account})
			accountOf[e.Name] = e.Account
		}
	}
	files = slices.Clone(files)
	slices.SortFunc(files, func(a, b deployment.File) int { return strings.Compare(a.File, b.File) })
	var ds []diag.Diagnostic
	var deps []deployment.Deployment
	for _, f := range files {
		ds = append(ds, deployment.Check(f, view)...)
		dep := deployment.Deployment{
			Path: f.Path, File: f.File, RepositoryID: f.RepositoryID, OwnerID: f.OwnerID,
			StatePrefix: f.StatePrefix, StateProfile: f.StateProfile,
			Accounts: maps.Clone(f.Accounts), Environments: map[string]deployment.DeployedEnvironment{},
		}
		for name, e := range f.Environments {
			// Here, not with the state prefix's checks, so an environment
			// whose account is missing is told about its region in the same run.
			if slices.Contains(bootstrap.UnsupportedRegions, e.Region) {
				ds = append(ds, diag.Diagnostic{
					Code:    diag.CodeDeploymentRegionUnsupported,
					File:    f.File,
					Field:   "environments." + name + ".region",
					Summary: fmt.Sprintf("the environment %q is in %s, where rdk cannot deploy: AWS does not offer S3's account regional namespace there, and the Terraform state bucket needs it", name, e.Region),
					Hint:    "choose another region for this environment; a bucket's account_local option does not help, because the state bucket needs the namespace whatever it says",
				})
			}
			acct, defined := accountOf[name]
			number, hasNumber := f.Accounts[acct]
			if !defined || !hasNumber {
				continue // Check has said so
			}
			dep.Environments[name] = deployment.DeployedEnvironment{
				AccountName: acct, Account: number, Region: e.Region, Reviewers: slices.Clone(e.Reviewers), AlarmTopic: e.AlarmTopic, DNSZones: e.Resolved(zones), File: f.File,
			}
		}
		deps = append(deps, dep)
	}
	ds = append(ds, deployment.CheckAcross(files)...)
	slices.SortFunc(ds, func(a, b diag.Diagnostic) int {
		return cmp.Or(strings.Compare(a.File, b.File), strings.Compare(a.Field, b.Field), strings.Compare(a.Code, b.Code), strings.Compare(a.Summary, b.Summary))
	})
	return deps, ds
}

// checkDeployment reports what the deployment settings need of the
// definitions together, which no single file can know: for each deployment, a
// state bucket name that fits in every environment's region and a production
// environment nobody has to approve. The result is sorted by file, field and
// code, so it does not depend on the order definitions or deployments were read
// in (DD-1).
func checkDeployment(defs []parse.Definition, deps []deployment.Deployment) []diag.Diagnostic {
	var ds []diag.Diagnostic
	types := map[string]string{}
	for _, d := range defs {
		if d.Kind == "environment" {
			types[d.Name] = environment.FromAttrs(d.Attrs).Type
		}
	}
	for _, dep := range deps {
		ds = append(ds, checkOneDeployment(dep, types)...)
	}
	slices.SortFunc(ds, func(a, b diag.Diagnostic) int {
		return cmp.Or(strings.Compare(a.File, b.File), strings.Compare(a.Field, b.Field), strings.Compare(a.Code, b.Code), strings.Compare(a.Summary, b.Summary))
	})
	return ds
}

// checkOneDeployment is the checks that need one deployment's data: its state
// prefix against S3's reserved prefixes and the bucket name limit in each
// account and region, and a production environment with no reviewers. types
// gives each defined environment's type.
func checkOneDeployment(dep deployment.Deployment, types map[string]string) []diag.Diagnostic {
	var ds []diag.Diagnostic
	names := slices.Sorted(maps.Keys(dep.Environments))
	prefix := dep.StatePrefix
	file := dep.File
	for _, r := range bootstrap.ReservedBucketPrefixes {
		if strings.HasPrefix(prefix, r) && len(names) > 0 {
			ds = append(ds, diag.Diagnostic{
				Code:    diag.CodeStatePrefixReserved,
				File:    file,
				Field:   "aws.state_prefix",
				Summary: fmt.Sprintf("the state prefix %q starts with %q, which S3 reserves, so no state bucket can be named with it", prefix, r),
				Hint:    "choose an aws.state_prefix that does not start with xn--, sthree- or amzn-s3-demo-",
			})
		}
	}
	// One bucket per account and region, shared by the environments in it, so
	// one error per bucket, naming them all.
	type bucket struct {
		account, region string
		envs            []string
	}
	var buckets []*bucket
	for _, n := range names {
		env := dep.Environments[n]
		var b *bucket
		for _, c := range buckets {
			if c.account == env.Account && c.region == env.Region {
				b = c
			}
		}
		if b == nil {
			b = &bucket{account: env.Account, region: env.Region}
			buckets = append(buckets, b)
		}
		b.envs = append(b.envs, n)
	}
	for _, b := range buckets {
		name := bootstrap.StateBucketName(prefix, b.account, b.region)
		if len(name) <= maxBucketNameLen {
			continue
		}
		room := len(prefix) - (len(name) - maxBucketNameLen)
		slices.Sort(b.envs)
		quoted := make([]string, len(b.envs))
		for i, n := range b.envs {
			quoted[i] = fmt.Sprintf("%q", n)
		}
		noun := "environment"
		if len(b.envs) > 1 {
			noun = "environments"
		}
		ds = append(ds, diag.Diagnostic{
			Code:    diag.CodeStatePrefixTooLong,
			File:    file,
			Field:   "aws.state_prefix",
			Summary: fmt.Sprintf("the state bucket name %s-<account>-<region>-an would be %d characters for %s %s in %s, over the limit of %d; the prefix may have at most %d characters there (it has %d)", prefix, len(name), noun, strings.Join(quoted, ", "), b.region, maxBucketNameLen, room, len(prefix)),
			Hint:    fmt.Sprintf("shorten aws.state_prefix to %d characters or fewer", room),
		})
	}
	for _, n := range names {
		if env := dep.Environments[n]; types[n] == naming.TypeProd && len(env.Reviewers) == 0 {
			ds = append(ds, diag.Diagnostic{
				Code:    diag.CodeProductionUnreviewed,
				File:    env.File,
				Field:   "environments." + n + ".reviewers",
				Summary: fmt.Sprintf("production environment %q lists no reviewers, so nothing but the branch rule stands between a merge and a deployment to it", n),
				Hint:    fmt.Sprintf("add reviewers: [<user or org/team>] to environments.%s in this deployment file, or accept that merging deploys", n),
			})
		}
	}
	return ds
}

// originWarning compares the deployment files with the GitHub repository the
// origin remote names. A repository that origin names and no file is for means
// the pipeline in that repository would fail for want of its file; a file whose
// path matches only in capitalisation is reported without deciding which
// spelling is right (origin may be the wrong one): the roles' trust policies
// and the pipeline's selection compare the path exactly, against GitHub's own
// spelling. It says nothing when there is no origin, when origin is not on
// github.com, or when no environment is defined (no roles are generated). The
// remote URL, which may hold credentials, is never echoed.
func originWarning(files []deployment.File, environments int, origin func() (string, bool)) []diag.Diagnostic {
	if origin == nil || environments == 0 {
		return nil
	}
	raw, ok := origin()
	if !ok {
		return nil
	}
	remote, ok := gitremote.Repository(raw)
	if !ok {
		return nil
	}
	want := deployment.Path{Host: remote.Host, Owner: remote.Owner, Name: remote.Name}
	var folded *deployment.File
	for i, f := range files {
		if f.Path == want {
			return nil
		}
		if strings.EqualFold(f.Path.String(), want.String()) && folded == nil {
			folded = &files[i]
		}
	}
	if folded != nil {
		return []diag.Diagnostic{{
			Code:    diag.CodeDeploymentMissingForOrigin,
			File:    folded.File,
			Summary: fmt.Sprintf("origin is %s and the deployment file is %s; they differ only in capitalisation, so one of them is wrong", want, folded.File),
			Hint:    "the file's path must match the capitalisation GitHub itself uses, which is what the pipeline compares: check it with gh repo view --json nameWithOwner, then correct the file's path (or the origin remote) to match",
		}}
	}
	return []diag.Diagnostic{{
		Code:    diag.CodeDeploymentMissingForOrigin,
		File:    deployment.DefaultDir,
		Summary: fmt.Sprintf("origin is %s, but there is no deployment file for it, so the pipeline in that repository would fail: expected %s/%s.yaml", want, deployment.DefaultDir, want),
		Hint:    "run rdk init to seed it for origin (the AWS accounts and environments are then yours to add), or ignore this if this checkout is of another repository's copy",
	}}
}
