// Command build compiles every Lambda that rdk generated into
// .rdk/build/<name>.zip, ready for Terraform to deploy. rdk copies it, byte
// for byte, to rdk-managed/build/ on every apply, so edits made there are
// lost; it is also a real package in rdk's own module so that it is compiled
// and unit tested there. Run it from the repository root:
//
//	go run ./rdk-managed/build
//
// It uses only the standard library: the generated tree must add no build
// dependency of its own, and being Go it needs no zip tool and runs anywhere.
//
// Unlike the rest of rdk it is a standalone program, so it talks to stdout and
// stderr itself rather than through rdk's logger.
package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// scratchGitignore is the content of .rdk/.gitignore. It must equal what
// rdk's repofs writes; a test in rdk asserts the two stay identical.
const scratchGitignore = "*\n"

// Runner runs the go tool with the given arguments (not including "go") and
// returns what it wrote to stdout. A failure's error carries go's stderr text,
// kept apart from stdout so that go's progress chatter ("go: finding
// module...") cannot end up inside a diff. env is the complete environment, or
// nil for the process's own.
type Runner interface {
	Run(env []string, args ...string) ([]byte, error)
}

// goRunner is the real Runner. dir is the working directory for go.
type goRunner struct{ dir string }

func (g goRunner) Run(env []string, args ...string) ([]byte, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = g.dir
	cmd.Env = env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			err = fmt.Errorf("%w\n%s", err, msg)
		}
	}
	return out, err
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, goRunner{dir: "."}, "."))
}

// run is main with its dependencies passed in, so tests can drive it. It
// returns the process exit code and never panics: every failure becomes a
// message on stderr that names the Lambda it concerns.
func run(args []string, stdout, stderr io.Writer, r Runner, root string) int {
	if len(args) > 0 {
		fmt.Fprintln(stderr, "usage: go run ./rdk-managed/build (takes no arguments; run it from the repository root)")
		return 2
	}

	// The Lambdas are whatever directories rdk apply left under
	// rdk-managed/lambda/, in sorted order. There is deliberately no
	// generated list of them: that keeps this program identical for every
	// repo, which is what lets rdk test it as ordinary code.
	names, err := lambdaNames(root)
	if err != nil {
		fmt.Fprintf(stderr, "build: finding the Lambdas: %v\n", err)
		return 1
	}
	if len(names) == 0 {
		// Nothing to do is not a failure: a repo with no kind: lambda
		// definitions has a correct, empty build, so scripts can run this
		// unconditionally.
		fmt.Fprintln(stdout, "build: no Lambdas found in rdk-managed/lambda/; nothing to build (run rdk apply first if you expected some)")
		return 0
	}

	if err := checkModule(root, r); err != nil {
		fmt.Fprintf(stderr, "build: %v\n", err)
		return 1
	}

	for _, name := range names {
		if err := buildOne(root, name, r); err != nil {
			fmt.Fprintf(stderr, "build: lambda %s: %v\n", name, err)
			return 1
		}
		fmt.Fprintf(stdout, "built .rdk/build/%s.zip\n", name)
	}
	return 0
}

func lambdaNames(root string) ([]string, error) {
	ents, err := os.ReadDir(filepath.Join(root, "rdk-managed", "lambda"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range ents { // ReadDir sorts by name
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// goGetCommand is the exact remedy for a go.mod that lacks the runtime's
// dependencies: the pinned versions, not whatever is latest.
func goGetCommand() string {
	parts := []string{"go get"}
	for _, p := range pinned {
		parts = append(parts, p.Path+"@"+p.Version)
	}
	return strings.Join(parts, " ")
}

// checkModule makes sure the user's go.mod is ready to build the generated
// code, without writing anything: `go mod tidy -diff` only prints what it
// would change, and a build never edits go.mod (see buildEnv).
func checkModule(root string, r Runner) error {
	out, err := r.Run(nil, "mod", "tidy", "-diff")
	if diff := strings.TrimSpace(string(out)); err != nil || diff != "" {
		msg := "go.mod is missing something the generated Lambda code needs (or go.sum is out of date)."
		if diff != "" {
			msg += " `go mod tidy` would change:\n" + diff + "\n"
		} else {
			// No diff, so go itself failed (not installed, no go.mod, offline).
			msg += " `go mod tidy -diff` failed: " + err.Error() + "\n"
		}
		// Plain `go mod tidy` would pick the latest versions, not the ones
		// rdk tested the runtime against; go get pins them first.
		return fmt.Errorf("%sTo fix it, run:\n  %s\n  go mod tidy", msg, goGetCommand())
	}

	gomod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return err
	}
	have := parseRequires(gomod)
	for _, p := range pinned {
		v, ok := have[p.Path]
		if !ok {
			return fmt.Errorf("go.mod does not require %s; run:\n  %s\n  go mod tidy", p.Path, goGetCommand())
		}
		c, err := compareVersions(v, p.Version)
		if err != nil {
			return fmt.Errorf("go.mod requires %s at %s: %v", p.Path, v, err)
		}
		if c < 0 {
			return fmt.Errorf("go.mod requires %s at %s, but the generated code needs %s or later; raise it with:\n  go get %s@%s\n  go mod tidy", p.Path, v, p.Version, p.Path, p.Version)
		}
	}
	return nil
}

// buildEnv is the environment for go build: the user's, with the target set
// to what the Lambda runtime runs (later entries win).
func buildEnv() []string {
	// -mod=readonly is appended to whatever flags the user has, so a
	// GOFLAGS=-mod=mod in their environment cannot make a build edit go.mod.
	// rdk never edits go.mod after seeding it, and neither does this program.
	flags := strings.TrimSpace(os.Getenv("GOFLAGS") + " -mod=readonly")
	return append(os.Environ(), "GOOS=linux", "GOARCH=arm64", "CGO_ENABLED=0", "GOFLAGS="+flags)
}

// buildOne compiles one Lambda and replaces its zip. A failure leaves any
// previous zip untouched.
func buildOne(root, name string, r Runner) error {
	tmp, err := os.MkdirTemp("", "rdk-build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	bin := filepath.Join(tmp, "bootstrap")

	out, err := r.Run(buildEnv(), "build", "-trimpath", "-buildvcs=false", "-tags", "lambda.norpc",
		"-ldflags=-s -w -buildid=", "-o", bin, "./rdk-managed/lambda/"+name)
	if err != nil {
		return fmt.Errorf("go build failed: %v\n%s", err, strings.TrimRight(string(out), "\n"))
	}
	data, err := os.ReadFile(bin)
	if err != nil {
		return err
	}

	dir := filepath.Join(root, ".rdk", "build")
	if err := ensureScratch(root, dir); err != nil {
		return err
	}
	return writeFileAtomic(dir, name+".zip", func(w io.Writer) error { return writeZip(w, data) })
}

// ensureScratch creates dir and, if .rdk lacks it, rdk's self-ignoring
// .gitignore so build output never reaches git.
func ensureScratch(root, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	gi := filepath.Join(root, ".rdk", ".gitignore")
	if b, err := os.ReadFile(gi); err == nil && string(b) == scratchGitignore {
		return nil
	}
	return writeFileAtomic(filepath.Join(root, ".rdk"), ".gitignore", func(w io.Writer) error {
		_, err := io.WriteString(w, scratchGitignore)
		return err
	})
}

// writeFileAtomic writes dir/name through a temp file in dir and a rename, so
// a reader (Terraform) never sees a half-written file.
func writeFileAtomic(dir, name string, write func(io.Writer) error) (err error) {
	f, err := os.CreateTemp(dir, "."+name+".tmp-")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(f.Name())
		}
	}()
	if err = write(f); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Chmod(f.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, name))
}

// writeZip writes a zip holding exactly one entry, bootstrap, that is a pure
// function of the bytes: fixed time, fixed mode, no wall clock. The same
// binary therefore always gives the same archive (for one Go toolchain, whose
// deflate output is stable), so Terraform sees no change on a rebuild.
func writeZip(w io.Writer, bootstrap []byte) error {
	zw := zip.NewWriter(w)
	h := &zip.FileHeader{
		Name:     "bootstrap",
		Method:   zip.Deflate,
		Modified: time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	h.SetMode(0o755) // also pins the creator OS to Unix, whatever runs this
	fw, err := zw.CreateHeader(h)
	if err != nil {
		return err
	}
	if _, err := fw.Write(bootstrap); err != nil {
		return err
	}
	return zw.Close()
}
