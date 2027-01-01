package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Writing to a stream directly is how "one way to output" decays: the first
// hurried commit adds a fmt.Println, and the JSONL mode quietly stops being
// complete. internal/logger is the one place allowed to touch a stream.
var streamWriters = []string{
	"fmt.Print",
	"fmt.Fprint",
	"os.Stdout",
	"os.Stderr",
	"println(",
}

func TestOnlyTheLoggerWritesToTheStreams(t *testing.T) {
	// In .claude/worktrees there are other copies of the repository.
	skipDirs := map[string]bool{".git": true, "testdata": true, "docs": true, filepath.Join(".claude", "worktrees"): true}

	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipDirs[d.Name()] || skipDirs[p] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		// The logger is the exception: it is what everything else routes through.
		// So is lambdaruntime: it is not rdk's CLI but the code rdk ships into
		// the user's Lambda, where stdout is the log stream CloudWatch reads.
		// So is lambdalimits, which has to log a failure before lambdaruntime starts.
		// And buildtool: a standalone program rdk ships into the user's repo,
		// whose own stdout and stderr are its user interface.
		// And the program that gets a login's token for browser tests, for the same reason.
		// And the relay of a table's events, which is a function in Lambda too.
		// And the program that runs scheduled tests, likewise: their output is the log.
		// And testkit, which only tests use.
		if q := filepath.ToSlash(p); strings.HasPrefix(q, "internal/logger/") ||
			strings.HasPrefix(q, "internal/kind/lambda/lambdaruntime/") ||
			strings.HasPrefix(q, "internal/kind/lambda/lambdalimits/") ||
			strings.HasPrefix(q, "internal/kind/lambda/buildtool/") ||
			strings.HasPrefix(q, "internal/kind/browsertests/login/") ||
			strings.HasPrefix(q, "internal/kind/dynamodbtable/relay/") ||
			strings.HasPrefix(q, "internal/kind/scheduledtests/runner/") ||
			strings.HasPrefix(q, "internal/testkit/") {
			return nil
		}
		body, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(body), "\n") {
			for _, w := range streamWriters {
				if strings.Contains(line, w) {
					t.Errorf("%s:%d writes to a stream directly (%s); use internal/logger", p, i+1, w)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
