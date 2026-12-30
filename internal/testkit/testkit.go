// Package testkit has what the tests of several packages share. Nothing else uses it.
package testkit

import (
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"maps"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Parts is how many parts CI runs the slow packages' tests in, each in a job of its own.
const Parts = 4

// PartVariable names the part that a run is, from 1 to Parts. Without it, all tests run.
const PartVariable = "RDK_TEST_PART"

// Main runs a package's tests, for its TestMain, or only those of the part that
// PartVariable names. listed gives the slow tests a part each. The others, and so any new
// test, are spread over the parts in rest by their names. So each test is in one part. A
// package that does not use this runs whole in every part, which is waste if it is slow.
func Main(m *testing.M, rest []int, listed map[int][]string) int {
	if value := os.Getenv(PartVariable); value != "" {
		flag.Parse()
		tests, err := testsOf(value, rest, listed)
		if err == nil && (flag.Lookup("test.run").Value.String() != "" || flag.Lookup("test.skip").Value.String() != "") {
			err = fmt.Errorf("%s cannot be used with -run or -skip", PartVariable)
		}
		if err != nil {
			_, _ = os.Stderr.WriteString(err.Error() + "\n")
			return 2
		}
		if len(tests) == 0 { // not a pattern, as go test warns of one that matches no test
			return 0
		}
		_ = flag.Set("test.run", only(tests))
	}
	return m.Run()
}

// testsOf is selection for the tests of this program, which it asks for their names.
func testsOf(part string, rest []int, listed map[int][]string) ([]string, error) {
	program, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(program, "-test.list=.")
	cmd.Env = append(os.Environ(), PartVariable+"=")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("the tests cannot be listed: %w", err)
	}
	there := strings.Fields(string(out))
	if len(there) == 0 {
		return nil, errors.New("this package has no tests to divide")
	}
	return selection(part, there, rest, listed)
}

// selection is those of the tests there that are in a part.
func selection(part string, there []string, rest []int, listed map[int][]string) ([]string, error) {
	n, err := strconv.Atoi(part)
	if err != nil || n < 1 || n > Parts {
		return nil, fmt.Errorf("%s is %q, which is not a number from 1 to %d", PartVariable, part, Parts)
	}
	if len(rest) == 0 {
		return nil, errors.New("there is no part for the tests that are not listed")
	}
	for i, p := range rest {
		if slices.Contains(rest[:i], p) {
			return nil, fmt.Errorf("part %d has the tests that are not listed twice", p)
		}
	}
	for _, p := range slices.Concat(rest, slices.Collect(maps.Keys(listed))) {
		if p < 1 || p > Parts {
			return nil, fmt.Errorf("there is no part %d", p)
		}
	}
	of := map[string]int{}
	for p, tests := range listed {
		for _, name := range tests {
			if of[name] != 0 {
				return nil, fmt.Errorf("%s is listed twice", name)
			}
			if !slices.Contains(there, name) {
				return nil, fmt.Errorf("there is no test %s, and part %d lists it", name, p)
			}
			of[name] = p
		}
	}
	var in []string
	for _, name := range there {
		if of[name] == 0 {
			h := fnv.New32a()
			_, _ = h.Write([]byte(name))
			of[name] = rest[int(h.Sum32())%len(rest)]
		}
		if of[name] == n {
			in = append(in, name)
		}
	}
	return in, nil
}

// only is a pattern for these tests, and no others.
func only(tests []string) string {
	var names []string
	for _, name := range tests {
		names = append(names, regexp.QuoteMeta(name))
	}
	return "^(" + strings.Join(names, "|") + ")$"
}
