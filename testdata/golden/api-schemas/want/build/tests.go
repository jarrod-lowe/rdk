package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
)

// testsDir is where the tests that run on a schedule are, a directory for each definition: the user's
// own are in this one, and what rdk made for them in the one of the same name in rdk-managed/.
const testsDir = "scheduled-tests"

// testProgram is one of the compiled test programs of a zip, as rdk-managed/testrunner reads it.
type testProgram struct {
	Package string `json:"package"`
	Program string `json:"program"`
	Dir     string `json:"dir"`
}

// testPackage is the part of `go list -json` used here.
type testPackage struct {
	Dir                       string
	TestGoFiles, XTestGoFiles []string
}

// buildTests compiles the tests of one definition, a program for each Go package that has any, and
// replaces its zip. Beside them is rdk's runner, which Lambda starts.
func buildTests(root, name string, r Runner) error {
	top := filepath.Join(root, testsDir, name)
	if !isDir(top) {
		return fmt.Errorf("there is no directory %s/%s: run rdk apply, and commit the tests that it writes", testsDir, name)
	}
	packages, err := testPackages(root, name, r)
	if err != nil {
		return err
	}
	if len(packages) == 0 {
		return fmt.Errorf("there are no tests in %s/%s: write one, or remove the definition", testsDir, name)
	}
	tmp, err := os.MkdirTemp("", "rdk-build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	runner, err := compile(root, buildEnv(), r, filepath.Join(tmp, "bootstrap"), "./rdk-managed/testrunner")
	if err != nil {
		return err
	}
	files := []zipped{{"bootstrap", runner}}
	var list []testProgram
	for i, p := range packages {
		rel, err := filepath.Rel(root, p.Dir)
		if err != nil {
			return err
		}
		pkg, n := filepath.ToSlash(rel), strconv.Itoa(i)
		data, err := compileWith(root, buildEnv(), r, filepath.Join(tmp, "tests-"+n), "./"+pkg, "test", "-c")
		if err != nil {
			return err
		}
		this := testProgram{Package: pkg, Program: "programs/" + n}
		files = append(files, zipped{this.Program, data})
		beside, err := testdata(p.Dir, "files/"+n)
		if err != nil {
			return err
		}
		if len(beside) > 0 {
			this.Dir = "files/" + n
		}
		files, list = append(files, beside...), append(list, this)
	}
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	files = append(files, zipped{"tests.json", append(raw, '\n')})

	dir := filepath.Join(root, ".rdk", "build")
	if err := ensureScratch(root, dir); err != nil {
		return err
	}
	return writeFileAtomic(dir, name+".zip", func(w io.Writer) error { return writeZip(w, files...) })
}

// testPackages is the packages with tests in the directory and below it, in go's order, which is
// always the same.
func testPackages(root, name string, r Runner) ([]testPackage, error) {
	out, err := r.Run(root, buildEnv(), "list", "-tags", "lambda.norpc", "-json=Dir,TestGoFiles,XTestGoFiles", "./"+path.Join(testsDir, name)+"/...")
	if err != nil {
		return nil, fmt.Errorf("go list failed:\n%w", err)
	}
	var packages []testPackage
	for dec := json.NewDecoder(bytes.NewReader(out)); ; {
		var p testPackage
		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			return packages, nil
		} else if err != nil {
			return nil, fmt.Errorf("reading go list output: %w", err)
		}
		if len(p.TestGoFiles)+len(p.XTestGoFiles) > 0 {
			packages = append(packages, p)
		}
	}
}

// testdata is the files of a package's testdata directory, in the order of their names. Go's tests
// run beside it, and nothing else of the repository is there in AWS.
func testdata(dir, to string) ([]zipped, error) {
	var files []zipped
	top := filepath.Join(dir, "testdata")
	err := filepath.WalkDir(top, func(name string, e fs.DirEntry, err error) error {
		if err != nil {
			if name == top && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		rel, err := filepath.Rel(dir, name)
		if err != nil || e.IsDir() {
			return err
		}
		if !e.Type().IsRegular() {
			return fmt.Errorf("%s is not a file, and only files can go to AWS: if it is a link, put the file in its place", name)
		}
		data, err := os.ReadFile(name) //nolint:gosec // nobody else changes the project while it is built
		files = append(files, zipped{to + "/" + filepath.ToSlash(rel), data})
		return err
	})
	return files, err
}
