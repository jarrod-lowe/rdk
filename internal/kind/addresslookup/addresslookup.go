// Package addresslookup is the Terraform that finds the addresses that another project
// publishes (DD-43). Each kind that reads some has it in its module, as lookup.tf. What to do
// about one that is missing is the kind's.
package addresslookup

import (
	"embed"
	"io"
	"io/fs"
	"slices"
	"strings"
)

//go:embed lookup.tf
var lookup embed.FS

const file = "lookup.tf"

// In is a module with lookup.tf in it. The module has the variables path, names and project.
func In(module fs.FS) fs.FS { return withLookup{module} }

type withLookup struct{ module fs.FS }

func (w withLookup) Open(name string) (fs.File, error) {
	switch name {
	case file:
		return lookup.Open(name)
	case ".":
		f, err := w.module.Open(name)
		if err != nil {
			return nil, err
		}
		entries, err := w.ReadDir(name)
		return &root{File: f, entries: entries}, err
	}
	return w.module.Open(name)
}

// root is the module's directory when it is open.
type root struct {
	fs.File
	entries []fs.DirEntry
}

func (r *root) ReadDir(n int) ([]fs.DirEntry, error) {
	if n <= 0 {
		n = len(r.entries)
	} else if len(r.entries) == 0 {
		return nil, io.EOF
	}
	out := r.entries[:min(n, len(r.entries))]
	r.entries = r.entries[len(out):]
	return out, nil
}

func (w withLookup) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(w.module, name)
	if err != nil || name != "." {
		return entries, err
	}
	more, err := lookup.ReadDir(".")
	entries = append(entries, more...)
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, err
}
