package deploytest

import (
	"context"
	"errors"
	"fmt"
)

// Token logs in with the test login that data describes, in the form that NewLogin finds in its
// variable, and returns a token that has just been made. It is for rdk's own program that logs in
// for browser tests (DD-63), so a project gets this file with that alone: tests in Go need no token.
// The name is for messages, and logf for what takes long. No message has the token in it.
func Token(ctx context.Context, data, name string, logf func(string, ...any)) (string, error) {
	login, ok := newLogin(data, name)
	if !ok {
		return "", errors.New("nothing says how to log in as " + name + ": rdk and the deployment may not be of one version")
	}
	token, err := login.token(ctx, logf)
	if isAWS(err, "AccessDeniedException") {
		err = fmt.Errorf("%w. If the pool is another project's, that project has to name this one in the login's used_by_projects, and be deployed", err)
	}
	return token, err
}
