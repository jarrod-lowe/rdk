// Package testkit has what the tests of several packages share. Nothing else uses it.
package testkit

import (
	"flag"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// Parts is how many parts CI runs the slow packages' tests in, each in a job of its own.
const Parts = 4

// PartVariable names the part that a run is, from 1 to Parts. Without it, all tests run.
const PartVariable = "RDK_TEST_PART"

// Main runs a package's tests, for its TestMain, or only those of the part that
// PartVariable names. All belong to the part home, but the ones that elsewhere lists by
// name, under theirs. So each test is in one part, and one that is new, or has a new
// name, is in home. A package that does not use this runs whole in every part.
func Main(m *testing.M, home int, elsewhere map[int][]string) int {
	if value := os.Getenv(PartVariable); value != "" {
		flag.Parse()
		run, skip, err := selection(value, home, elsewhere)
		if err == nil && (flag.Lookup("test.run").Value.String() != "" || flag.Lookup("test.skip").Value.String() != "") {
			err = fmt.Errorf("%s cannot be used with -run or -skip", PartVariable)
		}
		if err != nil {
			_, _ = os.Stderr.WriteString(err.Error() + "\n")
			return 2
		}
		if run == nothing {
			return 0
		}
		_ = flag.Set("test.run", run)
		_ = flag.Set("test.skip", skip)
	}
	return m.Run()
}

// nothing stands for a part with no tests. It is not a pattern, as go test warns of one
// that matches no test.
const nothing = "nothing"

// selection is go test's -run and -skip for a part.
func selection(part string, home int, elsewhere map[int][]string) (run, skip string, err error) {
	n, err := strconv.Atoi(part)
	if err != nil || n < 1 || n > Parts {
		return "", "", fmt.Errorf("%s is %q, which is not a number from 1 to %d", PartVariable, part, Parts)
	}
	if n != home {
		if len(elsewhere[n]) == 0 {
			return nothing, "", nil
		}
		return only(elsewhere[n]), "", nil
	}
	var others []string
	for _, tests := range elsewhere {
		others = append(others, tests...)
	}
	if len(others) == 0 {
		return "", "", nil
	}
	slices.Sort(others)
	return "", only(others), nil
}

// only is a pattern for these tests, and no others.
func only(tests []string) string {
	var names []string
	for _, name := range tests {
		names = append(names, regexp.QuoteMeta(name))
	}
	return "^(" + strings.Join(names, "|") + ")$"
}

// WriteFile is os.WriteFile, for a program that a test then runs. While the file is open
// for writing, no other test can start a process, which would have it open for a moment
// too: to run the program then fails with "text file busy" (https://go.dev/issue/22315).
func WriteFile(name string, data []byte, perm os.FileMode) error {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	return os.WriteFile(name, data, perm)
}
