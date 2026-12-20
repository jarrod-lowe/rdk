// Package gomod reads the repository's Go module path. go.mod is the user's
// file (rdk init seeds it once and never touches it again), so apply only
// ever reads it, and only when a definition generates Go code.
package gomod

import (
	"errors"
	"io/fs"

	"golang.org/x/mod/modfile"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/repofs"
)

const file = "go.mod"

const hint = "run `rdk init --module <path>` or `go mod init <path>`, then re-run"

// ModulePath returns the module path declared by go.mod. Read through the
// store like every other repo file (DD-18).
func ModulePath(store repofs.Store) (string, error) {
	b, err := store.ReadFile(file)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", diag.New(diag.Diagnostic{
				Code:    diag.CodeGoModMissing,
				File:    file,
				Summary: "this repository has no go.mod, and a definition needs the module path to generate Go code",
				Hint:    hint,
			})
		}
		// Not "missing": a permission or I/O failure on a go.mod that exists
		// must not send the reader off to create one.
		return "", diag.Wrap(err, diag.Diagnostic{
			Code:    diag.CodeReadFile,
			File:    file,
			Summary: "cannot read go.mod",
			Hint:    "check its permissions, then re-run",
		})
	}

	// ParseLax, not Parse: go.mod may carry directives this rdk's x/mod does
	// not know (a newer toolchain's), and refusing those would block apply
	// over a file whose only job here is its module line.
	f, err := modfile.ParseLax(file, b, nil)
	if err != nil {
		return "", diag.Wrap(err, diag.Diagnostic{
			Code:    diag.CodeGoModInvalid,
			File:    file,
			Summary: "go.mod does not parse",
			Hint:    hint,
		})
	}
	if f.Module == nil || f.Module.Mod.Path == "" {
		return "", diag.New(diag.Diagnostic{
			Code:    diag.CodeGoModInvalid,
			File:    file,
			Summary: "go.mod has no module line",
			Hint:    hint,
		})
	}
	return f.Module.Mod.Path, nil
}
