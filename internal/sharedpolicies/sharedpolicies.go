// Package sharedpolicies reads the policies that a definition of external-policies takes from
// another repository (DD-79). rdk fetch writes copies of them, and a record of what they are
// copies of; everything else in rdk reads only those, and checks that they are as recorded.
package sharedpolicies

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/classification"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/gitsource"
	"github.com/jarrod-lowe/rdk/internal/kind/externalpolicies"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// RecordFile is the name of the record, beside the copies.
const RecordFile = gitsource.RecordFile

// Record says what the copies are copies of.
type Record = gitsource.Record

// NewRecord is the record of files that were in a source.
func NewRecord(source externalpolicies.Source, commit string, files map[string][]byte) Record {
	return gitsource.NewRecord(source, commit, files)
}

var nameRE = regexp.MustCompile(`^[0-9A-Za-z_][0-9A-Za-z._-]{0,99}\.yaml$`)

// ValidName reports whether a policy file of a source can have the name: one that is safe
// everywhere, and is the same in any file system.
func ValidName(name string) bool { return nameRE.MatchString(name) }

// instead is what to do in place of an edit of a copy.
const instead = "To have another value here, give it in a policy in rdk/. To change it for everyone, change it in the source, and take its new version"

// Read gives each definition of external-policies its policies, from the copies. It says what is
// wrong with them: every copy has to be there, of the version that the definition names, and as
// rdk fetch wrote it. defs is not modified.
func Read(store repofs.Store, defs []parse.Definition) ([]parse.Definition, []diag.Diagnostic) {
	out := slices.Clone(defs)
	var ds []diag.Diagnostic
	for i, d := range out {
		if d.Kind != externalpolicies.Name {
			continue
		}
		files, wrong := gitsource.Read(store, d.Name, d.File, externalpolicies.FromAttrs(d.Attrs), ValidName, instead)
		if len(wrong) == 0 {
			out[i].Shared, wrong = Parse(parse.Source{Name: d.Name, Version: externalpolicies.FromAttrs(d.Attrs).Version}, schema.FetchedPath(d.Name, ""), files)
			for i := range wrong {
				wrong[i].Code = diag.CodeFetchedUnusable
				wrong[i].Hint += ". The copy is as rdk fetch wrote it, so this rdk may be older than that one, or newer. If it is older, upgrade it. Else take another version of " + d.Name + " and run rdk fetch"
			}
		}
		ds = append(ds, wrong...)
	}
	return out, ds
}

// Parse reads the policies of a source from its files, by their names, and checks them by
// themselves. dir is where the files are, for the messages. All text in those is short and
// printable, as a stranger can have written it.
func Parse(from parse.Source, dir string, files map[string][]byte) ([]parse.Definition, []diag.Diagnostic) {
	var out []parse.Definition
	var ds []diag.Diagnostic
	names := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		file := path.Join(dir, name)
		d, err := parse.Text(file, files[name])
		if err != nil {
			ds = append(ds, refused(file, err)...)
			continue
		}
		if !policy.Is(d.Kind) {
			ds = append(ds, diag.Diagnostic{Code: diag.CodeFetchedUnusable, File: file, Field: "kind",
				Summary: fmt.Sprintf("its kind is %s, and only a policy can be shared", d.Kind),
				Hint:    "every file has to be of a kind that begins with " + policy.Prefix})
			continue
		}
		if first, twice := names[d.Name]; twice {
			ds = append(ds, diag.Diagnostic{Code: diag.CodeDuplicateName, File: file, Field: "name",
				Summary: fmt.Sprintf("the name %q is also that of %s", d.Name, first),
				Hint:    "give each policy of a source a name of its own"})
			continue
		}
		names[d.Name] = file
		d.From = from
		out = append(out, d)
	}
	if len(ds) > 0 {
		return nil, ds
	}
	ds = slices.Concat(settings.CheckShared(out), classification.CheckShared(out), classification.CheckSharedSchemaRules(out))
	for i := range ds {
		ds[i].Summary, ds[i].Hint = gitsource.Quoted(ds[i].Summary), gitsource.Quoted(ds[i].Hint)
	}
	return out, ds
}

// refused is what parse says of a file.
func refused(file string, err error) []diag.Diagnostic {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		var out []diag.Diagnostic
		for _, e := range joined.Unwrap() {
			out = append(out, refused(file, e)...)
		}
		return out
	}
	var d *diag.Error
	if !errors.As(err, &d) {
		return []diag.Diagnostic{{Code: diag.CodeFetchedUnusable, File: file, Summary: gitsource.Quoted(err.Error()), Hint: "correct the file"}}
	}
	says := d.Summary
	if d.Cause != nil {
		cause, _, _ := strings.Cut(d.Cause.Error(), "\n") // the rest shows the file
		says += ": " + cause
	}
	return []diag.Diagnostic{{Code: d.Code, File: file, Field: d.Field, Summary: gitsource.Quoted(says), Hint: gitsource.Quoted(d.Hint)}}
}
