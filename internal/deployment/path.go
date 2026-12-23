package deployment

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/config"
)

// GitHubHost is the only host supported so far. A GitHub Enterprise Server's
// OIDC issuer is not the one the account stack's provider is for.
const GitHubHost = "github.com"

const pathShape = "<host>/<owner>/<repo>.yaml"

// hostRE is a lowercase DNS name: dot-separated labels of 1 to 63 letters,
// digits and dashes, not starting or ending with a dash. No port, no scheme.
var hostRE = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$`)

// maxHostLen is DNS's limit on a whole name.
const maxHostLen = 253

// ParsePath reads rel, a file's path under the deployments directory:
// <host>/<owner>/<repo>.yaml, the host lowercase DNS labels, the owner and
// name by GitHub's rules (those of config's repository), and exactly one owner
// level for a GitHub host. A host other than github.com is
// deployment-host-unsupported; anything else that does not fit is
// deployment-path-bad. Diagnostics name rel as the file; Load makes it
// repository-relative.
func ParsePath(rel string) (Path, error) {
	bad := func(why string) error {
		return diag.New(diag.Diagnostic{
			Code:    diag.CodeDeploymentPathBad,
			File:    rel,
			Summary: fmt.Sprintf("%q is not a deployment file path: %s", rel, why),
			Hint:    fmt.Sprintf("deployment files are %s under %s, in the repository's exact capitalisation; for example %s/github.com/acme/app.yaml", pathShape, DefaultDir, DefaultDir),
		})
	}
	segs := strings.Split(rel, "/")
	if len(segs) < 3 {
		return Path{}, bad("it is not at " + pathShape)
	}
	host := segs[0]
	if len(host) > maxHostLen || !hostRE.MatchString(host) {
		return Path{}, bad(fmt.Sprintf("the host %q is not lowercase DNS labels (no port or scheme)", host))
	}
	if host != GitHubHost {
		return Path{}, diag.New(diag.Diagnostic{
			Code:    diag.CodeDeploymentHostUnsupported,
			File:    rel,
			Summary: fmt.Sprintf("the host %q is not supported: only %s is, so far", host, GitHubHost),
			Hint:    fmt.Sprintf("move the file under %s, or remove it", GitHubHost),
		})
	}
	if len(segs) != 3 {
		return Path{}, bad("a GitHub repository has exactly one owner level, so it is not at " + pathShape)
	}
	name, ok := strings.CutSuffix(segs[2], ".yaml")
	if !ok {
		return Path{}, bad("the file must end in .yaml, not another extension")
	}
	owner := segs[1]
	if !config.ValidRepository(owner + "/" + name) {
		return Path{}, bad(fmt.Sprintf("%s/%s is not a GitHub owner and repository name", owner, name))
	}
	return Path{Host: host, Owner: owner, Name: name}, nil
}
