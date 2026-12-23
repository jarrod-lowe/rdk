package apply

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/bootstrap"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/generate"
	"github.com/jarrod-lowe/rdk/internal/gitremote"
	"github.com/jarrod-lowe/rdk/internal/kind/config"
	"github.com/jarrod-lowe/rdk/internal/kind/environment"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
)

// environments returns the declared environments sorted by name.
func environments(defs []parse.Definition) []naming.Environment { return generate.Environments(defs) }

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

// checkDeployment reports what the deployment settings need of the
// definitions together, which no single definition can know: a repository once
// an environment exists, a state bucket name that fits in every environment's
// region, and a production environment nobody has to approve. The
// result is sorted by file, field and code, so it does not depend on the
// order definitions were read in (DD-1).
func checkDeployment(defs []parse.Definition) []diag.Diagnostic {
	var ds []diag.Diagnostic
	var cfg *parse.Definition
	var envs []parse.Definition
	for i, d := range defs {
		switch d.Kind {
		case "config":
			cfg = &defs[i]
		case "environment":
			envs = append(envs, d)
		}
	}
	if cfg == nil || len(envs) == 0 {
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
	prefix := config.StatePrefix(cfg.Attrs)
	for _, r := range bootstrap.ReservedBucketPrefixes {
		if strings.HasPrefix(prefix, r) {
			ds = append(ds, diag.Diagnostic{
				Code:    diag.CodeStatePrefixReserved,
				File:    cfg.File,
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
	for _, e := range envs {
		env := environment.FromAttrs(e.Attrs)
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
		b.envs = append(b.envs, env.Name)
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
			File:    cfg.File,
			Field:   "state.prefix",
			Summary: fmt.Sprintf("the state bucket name %s-<account>-<region>-an would be %d characters for %s %s in %s, over the limit of %d; the prefix may have at most %d characters there (it has %d)", prefix, len(name), noun, strings.Join(quoted, ", "), b.region, maxBucketNameLen, room, len(prefix)),
			Hint:    fmt.Sprintf("shorten state.prefix to %d characters or fewer", room),
		})
	}
	for _, e := range envs {
		env := environment.FromAttrs(e.Attrs)
		if env.Type == "production" && len(environment.Reviewers(e.Attrs)) == 0 {
			ds = append(ds, diag.Diagnostic{
				Code:    diag.CodeProductionUnreviewed,
				File:    e.File,
				Field:   "reviewers",
				Summary: fmt.Sprintf("production environment %q lists no reviewers, so nothing but the branch rule stands between a merge and a deployment to it", env.Name),
				Hint:    "add reviewers: [<user or org/team>], or accept that merging deploys",
			})
		}
	}
	slices.SortFunc(ds, func(a, b diag.Diagnostic) int {
		return cmp.Or(strings.Compare(a.File, b.File), strings.Compare(a.Field, b.Field), strings.Compare(a.Code, b.Code), strings.Compare(a.Summary, b.Summary))
	})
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
