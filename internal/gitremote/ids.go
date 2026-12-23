package gitremote

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"time"

	"os/exec"

	"github.com/jarrod-lowe/rdk/internal/kind/config"
)

// ghTimeout bounds the lookup: init must not hang on a network that does not
// answer.
const ghTimeout = 15 * time.Second

// GitHubIDs asks the gh CLI for the numeric ids of a GitHub repository and its
// owner, which GitHub's immutable OIDC subjects carry. It returns an error
// when gh is missing, not signed in, or answers with anything but two ids;
// the error never carries gh's output, which could name an account or echo a
// credential. The repository must already be a valid owner/name (it comes from
// Repository), so it cannot be read as a gh option or another API path.
func GitHubIDs(repository string) (repositoryID, ownerID string, err error) {
	if !config.ValidRepository(repository) || strings.HasPrefix(repository, "-") {
		return "", "", errors.New("not a GitHub owner/name")
	}
	ctx, cancel := context.WithTimeout(context.Background(), ghTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", "api", "repos/"+repository, "--jq", ".id, .owner.id")
	var out bytes.Buffer
	cmd.Stdout = &out // stderr is discarded: it may hold anything
	if err := cmd.Run(); err != nil {
		return "", "", errors.New("gh could not look the repository up (is it installed and signed in?)")
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || !config.ValidID(strings.TrimSpace(lines[0])) || !config.ValidID(strings.TrimSpace(lines[1])) {
		return "", "", errors.New("gh did not answer with two numeric ids")
	}
	return strings.TrimSpace(lines[0]), strings.TrimSpace(lines[1]), nil
}
