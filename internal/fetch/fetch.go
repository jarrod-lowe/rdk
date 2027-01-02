// Package fetch keeps the copies in rdk-fetched/ of files that are somewhere else (DD-48). What a
// definition wants, and how a file is checked, is its kind's to say (kind.Fetcher). The policies and
// the schemas of another repository (DD-79, DD-89) are in shared.go: nobody knows their files before they are there. It is the one
// part of rdk that asks a network for what a definition names: rdk apply only reads the copies.
package fetch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/gitsource"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// atOnce is how many files are on their way at a time.
const atOnce = 4

// Report is what the command line says.
type Report struct {
	Warnings []diag.Diagnostic
	// Files says what happened to each copy that is not as it was, sorted, and after each shared policy
	// or schema which of its values are not.
	Files []diag.Diagnostic
	Done  diag.Diagnostic
}

// item is one file that a definition wants.
type item struct {
	def  parse.Definition
	kind kind.Fetcher
	schema.FetchedFile
	path string // of the copy
}

// Run gets the files that the definitions want, or those with the given names, and writes the
// copies. It writes nothing unless it has every one. It deletes the copies that no definition
// wants, or with names, those in the directories of these.
func Run(ctx context.Context, store repofs.Store, get Getter, names []string) (Report, error) {
	defs, items, sources, report, err := wanted(store, names)
	if err != nil {
		return report, err
	}
	raw, failed := download(ctx, get, items, sources)
	// What the project uses is only for the messages, and is not known before the first copies.
	uses, _ := apply.Uses(store, defs)
	write := map[string][]byte{}
	var wrong []diag.Diagnostic
	for i, it := range items {
		if failed[i] != nil {
			wrong = append(wrong, diag.Diagnostic{Code: diag.CodeFetchFailed, File: it.def.File, Field: it.Field,
				Summary: fmt.Sprintf("could not get %s: %v", it.Shown(), failed[i]),
				Hint:    "nothing was written. Look at the address in a browser, and correct it here if it has changed"})
			continue
		}
		text, fe := it.kind.FormatFetched("the document", raw[i])
		if fe != nil {
			wrong = append(wrong, diag.Diagnostic{Code: fe.Code, File: it.def.File, Field: it.Field,
				Summary: "what is at " + it.Shown() + " " + fe.Summary, Hint: "nothing was written. " + fe.Hint})
			continue
		}
		before, err := store.ReadFile(it.path)
		if err == nil && bytes.Equal(before, text) {
			continue
		}
		says := "a new copy of " + it.Shown()
		if err == nil {
			says = changed(it, before, text, uses[it.def.Name])
		} else if !errors.Is(err, fs.ErrNotExist) {
			says = "a copy of " + it.Shown() + ", in the place of what could not be read"
		}
		write[it.path] = text
		report.Files = append(report.Files, diag.Diagnostic{Code: diag.CodeFetchedFile, File: it.path, Summary: says,
			Attrs: []diag.Attr{diag.Str("path", it.path), diag.Str("did", "wrote")}})
	}
	total := len(items)
	shared := map[string][]string{} // the files that each source has now
	for i, s := range sources {
		files, commit, ds := s.files(raw[len(items)+i], failed[len(items)+i])
		wrong = append(wrong, ds...)
		if len(ds) > 0 {
			continue
		}
		shared[s.def.Name] = slices.Collect(maps.Keys(files))
		total += len(files)
		report.Files = append(report.Files, s.update(store, files, commit, write)...)
	}
	if err := connect.Error(wrong); err != nil {
		report.Files = nil
		return report, err
	}
	remove, err := unwanted(store, defs, shared, names)
	if err != nil {
		return report, writeFailure(err)
	}
	for _, path := range remove {
		report.Files = append(report.Files, diag.Diagnostic{Code: diag.CodeFetchedFile, File: path, Summary: "deleted, as no definition wants it",
			Attrs: []diag.Attr{diag.Str("path", path), diag.Str("did", "deleted")}})
	}
	slices.SortStableFunc(report.Files, func(a, b diag.Diagnostic) int { return strings.Compare(a.File, b.File) })
	if len(write)+len(remove) > 0 {
		if err := store.Update(schema.FetchedDir, write, remove); err != nil {
			report.Files = nil
			return report, writeFailure(err)
		}
	}
	report.Done = diag.Diagnostic{Code: diag.CodeFetchComplete,
		Summary: fmt.Sprintf("rdk fetch: wrote %s to %s/, left %d as before, and deleted %d", count(len(write), "file"), schema.FetchedDir, total-len(write), len(remove)),
		Attrs:   []diag.Attr{diag.Int("written", len(write)), diag.Int("unchanged", total-len(write)), diag.Int("deleted", len(remove))}}
	if len(write)+len(remove) > 0 {
		report.Done.Summary += ". Run rdk apply, and commit both"
	}
	return report, nil
}

// Check compares the copies with the files as they are now, and writes nothing. The error is for a
// change to what the project uses, and for a shared policy or schema that is not as the source has it at its tag.
// Anything else is a warning, as is a file that could not be got:
// the other project's server is not this one's to keep up.
func Check(ctx context.Context, store repofs.Store, get Getter, names []string) (Report, error) {
	defs, items, sources, report, err := wanted(store, names)
	if err != nil {
		return report, err
	}
	uses, err := apply.Uses(store, defs)
	if err != nil {
		return report, err
	}
	raw, failed := download(ctx, get, items, sources)
	var broken []diag.Diagnostic
	same, unchecked := 0, 0
	for i, it := range items {
		saved, err := store.ReadFile(it.path)
		if err != nil {
			return report, err // unreachable but for a change since apply.Uses read it
		}
		var change schema.FetchedChange
		if err = failed[i]; err == nil {
			change, err = it.kind.CompareFetched(saved, raw[i], uses[it.def.Name])
		}
		if err != nil {
			unchecked++
			report.Warnings = append(report.Warnings, diag.Diagnostic{Code: diag.CodeFetchUnchecked, File: it.def.File, Field: it.Field,
				Summary: fmt.Sprintf("%s was not compared with %s: %v", it.path, it.Shown(), err),
				Hint:    "nothing is known to be wrong. Run rdk fetch --check " + it.def.Name + " where the address can be read; if the address has changed, correct it here"})
			continue
		}
		if change.Same() {
			same++
		}
		at := fmt.Sprintf("%s is not as at %s (version %s in the copy, %s now): ", it.path, it.Shown(), change.Before, change.After)
		for _, text := range change.Breaks {
			broken = append(broken, diag.Diagnostic{Code: diag.CodeFetchChanged, File: it.def.File, Field: it.Field, Summary: at + text,
				Hint: "a connection of this project names it. Run rdk fetch " + it.def.Name + " and rdk apply, and correct what uses it"})
		}
		if len(change.Others) > 0 {
			report.Warnings = append(report.Warnings, diag.Diagnostic{Code: diag.CodeFetchOutdated, File: it.def.File, Field: it.Field, Summary: at + strings.Join(change.Others, "; "),
				Hint: "nothing that this project's connections name is in this. Run rdk fetch " + it.def.Name + " and rdk apply when it suits you"})
		}
	}
	for i, s := range sources {
		found, d, err := s.compare(store, raw[len(items)+i], failed[len(items)+i])
		if err != nil {
			return report, err // unreachable but for a change since apply.Uses read them
		}
		switch found {
		case isSame:
			same++
		case isMoved:
			report.Warnings = append(report.Warnings, d)
		case isUnchecked:
			unchecked++
			report.Warnings = append(report.Warnings, d)
		case isDifferent:
			broken = append(broken, d)
		}
	}
	total := len(items) + len(sources)
	report.Done = diag.Diagnostic{Code: diag.CodeFetchComplete,
		Summary: fmt.Sprintf("rdk fetch --check: of %s, %d the same, %d changed, %d not compared", count(total, "copy"), same, total-same-unchecked, unchecked),
		Attrs:   []diag.Attr{diag.Int("same", same), diag.Int("changed", total-same-unchecked), diag.Int("unchecked", unchecked)}}
	return report, connect.Error(broken)
}

func count(n int, of string) string {
	switch {
	case n == 1:
		return "1 " + of
	case strings.HasSuffix(of, "y"):
		return fmt.Sprintf("%d %sies", n, strings.TrimSuffix(of, "y"))
	}
	return fmt.Sprintf("%d %ss", n, of)
}

// changed says how a copy differs from the one before it.
func changed(it item, before, after []byte, uses []map[string]any) string {
	change, err := it.kind.CompareFetched(before, after, uses)
	switch {
	case err != nil: // for a connection to a call that the copy never had, or a copy that is no document
		return "a copy of " + it.Shown() + ", in the place of one that could not be compared"
	case change.Same():
		return "written again, as rdk now has it; nothing that matters in it has changed"
	}
	says := fmt.Sprintf("changed (version %s before, %s now): ", change.Before, change.After)
	if len(change.Breaks) > 0 {
		says += "this project's connections name what has changed: " + strings.Join(change.Breaks, "; ")
		if len(change.Others) > 0 {
			says += ". And: "
		}
	}
	return says + strings.Join(change.Others, "; ")
}

// wanted reads the definitions, and lists the files that those with the names want, or all.
func wanted(store repofs.Store, names []string) ([]parse.Definition, []item, []source, Report, error) {
	defs, warnings, err := parse.Dir(store, apply.DefsDir)
	report := Report{Warnings: warnings}
	if err != nil {
		return nil, nil, nil, report, err
	}
	if err := connect.Error(settings.CheckOnlyForRdk(defs)); err != nil {
		return nil, nil, nil, report, err
	}
	var items []item
	var sources []source
	var known []string
	kinds := map[string]string{}
	for _, d := range defs {
		kinds[d.Name] = d.Kind
		k, _ := kind.Lookup(d.Kind)
		f, ok := k.(kind.Fetcher)
		from, takes := contents[d.Kind]
		if !ok && !takes {
			continue
		}
		known = append(known, d.Name)
		if len(names) > 0 && !slices.Contains(names, d.Name) {
			continue
		}
		if !ok {
			sources = append(sources, source{d, gitsource.FromAttrs(d.Attrs), from})
			continue
		}
		for _, file := range f.Fetches(d.Attrs) {
			items = append(items, item{def: d, kind: f, FetchedFile: file, path: schema.FetchedPath(d.Name, file.Name)})
		}
	}
	slices.Sort(known)
	slices.SortFunc(items, func(a, b item) int { return strings.Compare(a.path, b.path) })
	var unknown []diag.Diagnostic
	for _, name := range slices.Compact(slices.Sorted(slices.Values(names))) {
		if slices.Contains(known, name) {
			continue
		}
		summary := fmt.Sprintf("there is no definition called %q", name)
		if k, ok := kinds[name]; ok {
			summary = fmt.Sprintf("%q wants nothing fetched: its kind is %s", name, k)
		}
		hint := "no definition here wants anything fetched"
		if near, ok := parse.Nearest(name, known); ok {
			hint = fmt.Sprintf("did you mean %q?", near)
		} else if len(known) > 0 {
			hint = "name one of these, or none for all: " + strings.Join(known, ", ")
		}
		unknown = append(unknown, diag.Diagnostic{Code: diag.CodeFetchNameUnknown, Summary: summary, Hint: hint})
	}
	slices.SortFunc(sources, func(a, b source) int { return strings.Compare(a.def.Name, b.def.Name) })
	return defs, items, sources, report, connect.Error(unknown)
}

// download gets every file, and then the archive of every source, a few at a time. Each has either its
// content or an error.
func download(ctx context.Context, get Getter, items []item, sources []source) ([][]byte, []error) {
	var addresses []string
	for _, it := range items {
		addresses = append(addresses, it.Address)
	}
	for _, s := range sources {
		addresses = append(addresses, s.Archive())
	}
	raw, failed := make([][]byte, len(addresses)), make([]error, len(addresses))
	var all sync.WaitGroup
	turn := make(chan struct{}, atOnce)
	for i, address := range addresses {
		all.Go(func() {
			turn <- struct{}{}
			defer func() { <-turn }()
			raw[i], failed[i] = get(ctx, address)
		})
	}
	all.Wait()
	return raw, failed
}

func unwanted(store repofs.Store, defs []parse.Definition, shared map[string][]string, names []string) ([]string, error) {
	files, err := apply.Unwanted(store, defs, func(name string) []string { return shared[name] })
	if err != nil || len(names) == 0 {
		return files, err
	}
	return slices.DeleteFunc(files, func(file string) bool {
		return !slices.ContainsFunc(names, func(n string) bool { return strings.HasPrefix(file, schema.FetchedPath(n, "")+"/") })
	}), nil
}

func writeFailure(err error) error {
	if d, ok := apply.LockTargetDiagnostic(err); ok {
		return diag.Wrap(err, d)
	}
	if d, ok := apply.LockedDiagnostic(err); ok {
		return diag.New(d)
	}
	d := diag.Diagnostic{Code: diag.CodeFetchWrite, File: schema.FetchedDir, Summary: "could not bring the copies up to date",
		Hint: "check permissions and free space, then run rdk fetch again, which finishes what is not done"}
	if file, _, ok := repofs.OutsideFilePath(err); ok {
		d.File = file
	}
	if errors.Is(err, repofs.ErrUnsafePath) {
		d.Code, d.Hint = diag.CodeUnsafePath, "remove or rename the path named above, then run rdk fetch again"
	}
	return diag.Wrap(err, d)
}
