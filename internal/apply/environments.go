package apply

import (
	"cmp"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/bootstrap"
	"github.com/jarrod-lowe/rdk/internal/deployment"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/gitremote"
	"github.com/jarrod-lowe/rdk/internal/kind/config"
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
// regions (NameClashes). Until Task 9 of the deployment-data plan the account
// is still whatever the definition's account field holds.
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
		Hint:    "add a definition such as rdk/dev.yaml with kind: environment, name, description, type, account and region",
	}
}

// maxBucketNameLen is S3's limit on a bucket name.
const maxBucketNameLen = 63

// diagFile is how a diagnostic names a file that holds deployment data. A
// definition is named relative to rdk/, as every diagnostic about one is; a
// deployment file keeps its full repository-relative path.
func diagFile(file string) string {
	if strings.HasPrefix(file, deployment.DefaultDir+"/") {
		return file
	}
	return strings.TrimPrefix(file, DefsDir+"/")
}

// deploymentFromDefinitions is the temporary adapter that builds the one
// deployment today's fields describe: the config's repository, ids and state
// settings, and each environment definition's account, region and reviewers,
// at github.com/<repository>. Each account number stands as its own account
// name. With no config there is no deployment. Task 9 of the deployment-data
// plan deletes it, when the data lives in rdk/deployments/ files and the old
// fields are removed.
func deploymentFromDefinitions(defs []parse.Definition) []deployment.Deployment {
	var cfg *parse.Definition
	for i, d := range defs {
		if d.Kind == "config" {
			cfg = &defs[i]
		}
	}
	if cfg == nil {
		return nil
	}
	owner, name, _ := strings.Cut(config.Repository(cfg.Attrs), "/")
	dep := deployment.Deployment{
		Path:         deployment.Path{Host: "github.com", Owner: owner, Name: name},
		File:         path.Join(DefsDir, cfg.File),
		RepositoryID: config.RepositoryID(cfg.Attrs),
		OwnerID:      config.RepositoryOwnerID(cfg.Attrs),
		StatePrefix:  config.StatePrefix(cfg.Attrs),
		StateProfile: config.StateProfile(cfg.Attrs),
		Accounts:     map[string]string{},
		Environments: map[string]deployment.DeployedEnvironment{},
	}
	for _, d := range defs {
		if d.Kind != "environment" {
			continue
		}
		env := environment.FromAttrs(d.Attrs)
		reviewers := slices.Clone(environment.Reviewers(d.Attrs))
		if reviewers == nil {
			reviewers = []string{}
		}
		dep.Accounts[env.Account] = env.Account
		dep.Environments[env.Name] = deployment.DeployedEnvironment{
			AccountName: env.Account, Account: env.Account, Region: env.Region,
			Reviewers: reviewers, File: path.Join(DefsDir, d.File),
		}
	}
	return []deployment.Deployment{dep}
}

// checkDeployment reports what the deployment settings need of the
// definitions together, which no single definition can know: a repository once
// an environment exists (the config's own fields, until they move), and, for
// each deployment, a state bucket name that fits in every environment's region
// and a production environment nobody has to approve. The result is sorted by
// file, field and code, so it does not depend on the order definitions or
// deployments were read in (DD-1).
func checkDeployment(defs []parse.Definition, deps []deployment.Deployment) []diag.Diagnostic {
	var ds []diag.Diagnostic
	var cfg *parse.Definition
	types := map[string]string{}
	for i, d := range defs {
		switch d.Kind {
		case "config":
			cfg = &defs[i]
		case "environment":
			types[d.Name] = environment.FromAttrs(d.Attrs).Type
		}
	}
	if cfg == nil || len(types) == 0 {
		return nil
	}
	if config.Repository(cfg.Attrs) == "" {
		ds = append(ds, diag.Diagnostic{
			Code:    diag.CodeRepositoryMissing,
			File:    cfg.File,
			Field:   "repository",
			Summary: "an environment is defined, so the deployment roles need to know which GitHub repository deploys it, but this config has no repository",
			Hint:    "add repository: <owner>/<name>, for example repository: acme-org/acme",
		})
	}
	var missingIDs []string
	if config.RepositoryID(cfg.Attrs) == "" {
		missingIDs = append(missingIDs, "repository_id")
	}
	if config.RepositoryOwnerID(cfg.Attrs) == "" {
		missingIDs = append(missingIDs, "repository_owner_id")
	}
	if len(missingIDs) > 0 {
		repo := cmp.Or(config.Repository(cfg.Attrs), "<owner>/<name>")
		ds = append(ds, diag.Diagnostic{
			Code:    diag.CodeRepositoryIDsMissing,
			File:    cfg.File,
			Field:   missingIDs[0],
			Summary: fmt.Sprintf("an environment is defined, and GitHub's immutable OIDC subjects name the repository and its owner by numeric id, so the deployment roles need repository_id and repository_owner_id, but this config has no %s", strings.Join(missingIDs, " and ")),
			Hint:    fmt.Sprintf("look them up with: gh api repos/%s --jq '.id, .owner.id' (the first is repository_id, the second repository_owner_id), and write both in quotes", repo),
		})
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
	file := diagFile(dep.File)
	for _, r := range bootstrap.ReservedBucketPrefixes {
		if strings.HasPrefix(prefix, r) && len(names) > 0 {
			ds = append(ds, diag.Diagnostic{
				Code:    diag.CodeStatePrefixReserved,
				File:    file,
				Field:   "state.prefix",
				Summary: fmt.Sprintf("the state prefix %q starts with %q, which S3 reserves, so no state bucket can be named with it", prefix, r),
				Hint:    "choose a state.prefix that does not start with xn--, sthree- or amzn-s3-demo-",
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
			Field:   "state.prefix",
			Summary: fmt.Sprintf("the state bucket name %s-<account>-<region>-an would be %d characters for %s %s in %s, over the limit of %d; the prefix may have at most %d characters there (it has %d)", prefix, len(name), noun, strings.Join(quoted, ", "), b.region, maxBucketNameLen, room, len(prefix)),
			Hint:    fmt.Sprintf("shorten state.prefix to %d characters or fewer", room),
		})
	}
	for _, n := range names {
		if env := dep.Environments[n]; types[n] == "production" && len(env.Reviewers) == 0 {
			ds = append(ds, diag.Diagnostic{
				Code:    diag.CodeProductionUnreviewed,
				File:    diagFile(env.File),
				Field:   "reviewers",
				Summary: fmt.Sprintf("production environment %q lists no reviewers, so nothing but the branch rule stands between a merge and a deployment to it", n),
				Hint:    "add reviewers: [<user or org/team>], or accept that merging deploys",
			})
		}
	}
	return ds
}

// originWarning compares the config's repository with the GitHub repository
// the origin remote names. IAM compares the trust policy's repository exactly
// and GitHub's remotes are case-insensitive, so any difference is worth saying,
// and a difference of capitalisation alone is said to be one. It says nothing
// when there is no origin, when origin is not on github.com, or when no
// environment exists (no roles are generated). The remote URL is not echoed.
func originWarning(defs []parse.Definition, origin func() (string, bool)) []diag.Diagnostic {
	if origin == nil {
		return nil
	}
	var cfg *parse.Definition
	envs := 0
	for i, d := range defs {
		switch d.Kind {
		case "config":
			cfg = &defs[i]
		case "environment":
			envs++
		}
	}
	if cfg == nil || envs == 0 {
		return nil
	}
	raw, ok := origin()
	if !ok {
		return nil
	}
	remote, ok := gitremote.Repository(raw)
	configured := config.Repository(cfg.Attrs)
	if !ok || configured == "" || remote == configured {
		return nil
	}
	summary := fmt.Sprintf("%s/%s says repository: %s, but origin is %s; the deploy roles will trust %s", DefsDir, cfg.File, configured, remote, configured)
	hint := "if origin is right, change repository in rdk/config.yaml; if the config is right, nothing needs doing"
	if strings.EqualFold(remote, configured) {
		summary += "; they differ only in capitalisation"
		hint = "the trust policy must use GitHub's exact capitalisation, because IAM compares it exactly: set repository to the repository's name as GitHub shows it"
	}
	return []diag.Diagnostic{{
		Code:    diag.CodeRepositoryDiffersFromOrigin,
		File:    cfg.File,
		Field:   "repository",
		Summary: summary,
		Hint:    hint,
	}}
}
