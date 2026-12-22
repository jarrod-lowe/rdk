package apply

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/generate"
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

// stateBucketName is how the state bucket is named: <prefix>-<account>-
// <region>-an, the "-an" marking the account regional namespace. It is the
// one place the shape is written down for the length check.
func stateBucketName(prefix, account, region string) string {
	return prefix + "-" + account + "-" + region + "-an"
}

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
	prefix := config.StatePrefix(cfg.Attrs)
	for _, e := range envs {
		env := environment.FromAttrs(e.Attrs)
		if name := stateBucketName(prefix, env.Account, env.Region); len(name) > maxBucketNameLen {
			room := len(prefix) - (len(name) - maxBucketNameLen)
			ds = append(ds, diag.Diagnostic{
				Code:    diag.CodeStatePrefixTooLong,
				File:    cfg.File,
				Field:   "state.prefix",
				Summary: fmt.Sprintf("the state bucket name %s-<account>-<region>-an would be %d characters for environment %q in %s, over the limit of %d; the prefix may have at most %d characters there (it has %d)", prefix, len(name), env.Name, env.Region, maxBucketNameLen, room, len(prefix)),
				Hint:    fmt.Sprintf("shorten state.prefix to %d characters or fewer", room),
			})
		}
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
