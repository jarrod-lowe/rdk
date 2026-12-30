// Browser-login gets a token of a test login for the tests in a browser (DD-63), and prints it on
// its standard output, and nothing else there. rdk-managed/pipeline/browser-tests.sh runs it, outside
// the container that the tests are in, with AWS credentials that may make a secret for the login.
// It makes one, gets the token with it, and deletes it, as the tests in Go do (package deploytest).
//
// What it logs in to is in the variable RDK_LOGIN, as the user pool's module says it. That has no
// secret in it.
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/jarrod-lowe/rdk/internal/kind/deploytests/deploytest"
)

func main() {
	say := func(format string, args ...any) { fmt.Fprintf(os.Stderr, format+"\n", args...) }
	token, err := deploytest.Token(context.Background(), os.Getenv("RDK_LOGIN"), "the test login", say)
	if err != nil {
		say("%v", err)
		os.Exit(1)
	}
	fmt.Println(token)
}
