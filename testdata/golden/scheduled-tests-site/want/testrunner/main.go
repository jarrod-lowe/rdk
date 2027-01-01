// Command testrunner is what Lambda starts for a definition of the kind scheduled-tests (DD-82).
// Each run of the function runs the definition's compiled tests once, which the build program put
// beside it in the zip. The run is an error for AWS unless a test passed and none failed.
//
// rdk copies this program, byte for byte, to rdk-managed/testrunner/ on every apply, so edits
// made there are lost. It is also a real package in rdk's own module, so that it is compiled and
// tested there.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-lambda-go/lambda"
)

// listFile is the file of the zip that says which programs there are. The build program
// (rdk-managed/build) writes it.
const listFile = "tests.json"

// program is the compiled tests of one Go package.
type program struct {
	Package string `json:"package"` // for messages, such as scheduled-tests/health
	Program string `json:"program"` // the file in the zip
	Dir     string `json:"dir"`     // where it runs, which has the package's testdata; empty if it has none
}

func main() {
	root, err := filepath.Abs(filepath.Dir(os.Args[0]))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	lambda.Start(func(ctx context.Context, asked json.RawMessage) error {
		err := about(asked, os.Stdout)
		if err != nil {
			return err
		}
		err = run(ctx, root, os.Getenv("RDK_ENVIRONMENT"), os.Getenv("RDK_ENVIRONMENT_TYPE"), os.Stdout)
		if err != nil {
			fmt.Println("FAILED: " + err.Error()) // AWS does not write it in the log
		}
		return err
	})
}

// deployment is what the pipeline says when it starts the tests during a rollout (DD-86). The schedule says nothing of
// the sort.
type deployment struct {
	Commit   string            `json:"commit"`
	Versions map[string]string `json:"new_versions"` // of each function that changed
}

// about writes in the log which new versions a run is for, if it is for any. Each text is quoted, so it is on one line.
func about(asked []byte, out io.Writer) error {
	var d deployment
	if json.Unmarshal(asked, &d) != nil || len(d.Versions) == 0 { // somebody can start it with anything
		return nil
	}
	var versions []string
	for _, function := range slices.Sorted(maps.Keys(d.Versions)) {
		versions = append(versions, fmt.Sprintf("version %q of %q", d.Versions[function], function))
	}
	_, err := fmt.Fprintf(out, "these tests are for the commit %q: %s\n", d.Commit, strings.Join(versions, ", "))
	return err
}

const (
	// stopBefore is how long before Lambda stops the function the tests have to end, which leaves Go
	// time to say where each test was.
	stopBefore = 10 * time.Second
	// killBefore is how long before that they are killed.
	killBefore = 5 * time.Second
)

// results are the names of the tests that ended in each way. A test inside another counts as part
// of that one, as it does for the tests after a deployment.
type results struct{ passed, failed, skipped []string }

// run runs the tests of every package, and says what is wrong if anything is. The rules are those
// of rdk-managed/pipeline/deploy-tests.sh.
func run(ctx context.Context, root, environment, typ string, out io.Writer) error {
	raw, err := os.ReadFile(filepath.Join(root, listFile)) //nolint:gosec // it is beside this program
	if err != nil {
		return err
	}
	var programs []program
	if err := json.Unmarshal(raw, &programs); err != nil {
		return fmt.Errorf("%s: %w", listFile, err)
	}
	var all results
	var broken []string
	for _, p := range programs {
		if err := runOne(ctx, root, p, out, &all); err != nil {
			broken = append(broken, fmt.Sprintf("%s (%v)", p.Package, err))
		}
	}
	passed, failed, skipped := names(all.passed), names(all.failed), names(all.skipped)
	switch {
	case failed != "":
		return fmt.Errorf("the tests found something wrong in %s: %s. The log above says what", environment, failed)
	case len(broken) > 0:
		return fmt.Errorf("the tests did not run to their end in %s: %s. The log above says why", environment, strings.Join(broken, ", "))
	case passed == "" && skipped == "":
		return fmt.Errorf("there are no tests, so nothing was tested in %s: write one, or remove the definition", environment)
	case passed == "" && typ != "prod":
		return fmt.Errorf("every test was skipped, so nothing was tested in %s: %s", environment, skipped)
	case passed == "":
		_, err = fmt.Fprintf(out, "every test was skipped in %s, which is allowed in production: %s\n", environment, skipped)
	case skipped != "":
		_, err = fmt.Fprintf(out, "the tests passed in %s: %s. Skipped: %s\n", environment, passed, skipped)
	default:
		_, err = fmt.Fprintf(out, "the tests passed in %s: %s\n", environment, passed)
	}
	return err
}

func names(of []string) string {
	slices.Sort(of)
	return strings.Join(slices.Compact(of), ", ")
}

// runOne runs the tests of one package as a process of its own, and adds how they ended.
func runOne(ctx context.Context, root string, p program, out io.Writer, all *results) error {
	// The names of the tests are in the output, each after a byte that Go puts there for programs.
	args := []string{"-test.v=test2json", "-test.paniconexit0", "-test.count=1"}
	if end, ok := ctx.Deadline(); ok {
		left := time.Until(end) - stopBefore
		if left <= 0 {
			return errors.New("there was no time left")
		}
		args = append(args, "-test.timeout="+left.String())
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, end.Add(-killBefore))
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, filepath.Join(root, filepath.FromSlash(p.Program)), args...) //nolint:gosec // the zip says which, and rdk made it
	cmd.Dir = filepath.Join(root, filepath.FromSlash(p.Dir))
	// A test has no business with Lambda's own interface, which would take its answer for this one's.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "AWS_LAMBDA_RUNTIME_API=") })
	var ended results
	l := &log{out: bufio.NewWriter(out), all: &ended}
	cmd.Stdout, cmd.Stderr = l, l
	ownGroup(cmd)
	cmd.Cancel = func() error { return stop(cmd) }
	cmd.WaitDelay = time.Second // for what a test started and left behind, which has the output open
	err := cmd.Run()
	if cmd.Process != nil {
		_ = stop(cmd) // nothing of this run may be there in the next
	}
	flushed := l.end()
	// Whether a test failed is for the program to say, as it knows. Its output only says which, and a test can
	// print anything. With -test.paniconexit0 a test that ends the program itself does not pass either.
	if err == nil {
		ended.failed = nil
	}
	all.passed = append(all.passed, ended.passed...)
	all.failed = append(all.failed, ended.failed...)
	all.skipped = append(all.skipped, ended.skipped...)
	if err == nil {
		err = flushed
	}
	if ctx.Err() != nil {
		return errors.New("they took too long")
	}
	return err
}

const (
	// marker is the byte that Go puts before the lines that are its own.
	marker = "\x16"
	// escaped is what Go 1.27 makes of that byte in the log of a test. Go 1.26 leaves it as it is.
	escaped = "\x1b" + marker
)

// ended is such a line for a test that ended. What a test printed can be before it on the line.
var ended = regexp.MustCompile(marker + ` *--- (PASS|FAIL|SKIP): (\S+) \(`)

// logged is how a line of a test's log starts: four spaces, and then the place in the code, or as many again
// if the log has more than one line. Go's own lines have the marker before any space.
var logged = regexp.MustCompile(`^ {4}( {4}|\S+\.go:\d+: | *` + marker + `)`)

// longest is how much of a line is kept until its end comes.
const longest = 64 << 10

// log passes on the output line by line, and reads from it how each test ended.
type log struct {
	out  *bufio.Writer
	all  *results
	line []byte
}

func (l *log) Write(b []byte) (int, error) {
	for _, part := range bytes.SplitAfter(b, []byte("\n")) {
		l.line = append(l.line, part...)
		if bytes.HasSuffix(l.line, []byte("\n")) || len(l.line) > longest {
			if err := l.pass(); err != nil {
				return 0, err
			}
		}
	}
	return len(b), nil
}

func (l *log) pass() error {
	l.line = bytes.ReplaceAll(l.line, []byte(escaped), nil)
	if m := ended.FindSubmatch(l.line); m != nil && !logged.Match(l.line) && !bytes.Contains(m[2], []byte("/")) {
		name := string(m[2])
		switch string(m[1]) {
		case "PASS":
			l.all.passed = append(l.all.passed, name)
		case "FAIL":
			l.all.failed = append(l.all.failed, name)
		case "SKIP":
			l.all.skipped = append(l.all.skipped, name)
		}
	}
	_, err := l.out.Write(bytes.ReplaceAll(l.line, []byte(marker), nil))
	l.line = l.line[:0]
	return errors.Join(err, l.out.Flush())
}

// end passes on a last line that has no end.
func (l *log) end() error {
	if len(l.line) == 0 {
		return nil
	}
	l.line = append(l.line, '\n')
	return l.pass()
}
