// Package sharedpolicies reads the policies that a definition of external-policies takes from
// another repository (DD-79). rdk fetch writes copies of them, and a record of what they are
// copies of; everything else in rdk reads only those, and checks that they are as recorded.
package sharedpolicies

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/classification"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/externalpolicies"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/manifest"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// RecordFile is the name of the record, beside the copies.
const RecordFile = "record.json"

// Record says what the copies are copies of.
type Record struct {
	Repository string            `json:"repository"`
	Version    string            `json:"version"`
	Commit     string            `json:"commit"`
	Files      map[string]string `json:"files"` // the SHA-256 of each, by its name
}

// NewRecord is the record of files that were in a source.
func NewRecord(source externalpolicies.Source, commit string, files map[string][]byte) Record {
	r := Record{Repository: source.URL, Version: source.Version, Commit: commit, Files: map[string]string{}}
	for name, raw := range files {
		r.Files[name] = hash(raw)
	}
	return r
}

// hash is of the file with Git's line endings, as Git can check it out with others.
func hash(raw []byte) string { return manifest.Hash(manifest.LF(raw)) }

// Bytes is the file.
func (r Record) Bytes() []byte {
	out, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		panic(err) // unreachable: it is only texts
	}
	return append(out, '\n')
}

// ReadRecord reads the record of the definition with a name.
func ReadRecord(store repofs.Store, name string) (Record, error) {
	raw, err := store.ReadFile(schema.FetchedPath(name, RecordFile))
	if err != nil {
		return Record{}, err
	}
	var r Record
	if err := json.Unmarshal(raw, &r); err != nil {
		return Record{}, errors.New("it is not a record that rdk fetch wrote")
	}
	for file := range r.Files {
		if !ValidName(file) {
			return Record{}, fmt.Errorf("it names %q, which no copy is called", file)
		}
	}
	if len(r.Files) == 0 {
		return Record{}, errors.New("it names no copies")
	}
	return r, nil
}

var nameRE = regexp.MustCompile(`^[0-9A-Za-z_][0-9A-Za-z._-]{0,99}\.yaml$`)

// ValidName reports whether a policy file of a source can have the name: one that is safe
// everywhere, and is the same in any file system.
func ValidName(name string) bool { return nameRE.MatchString(name) }

// Names is the files that the record of a definition says there are, and the record itself.
// There are none if it cannot be read.
func Names(store repofs.Store, name string) []string {
	r, err := ReadRecord(store, name)
	if err != nil {
		return nil
	}
	return append(slices.Sorted(maps.Keys(r.Files)), RecordFile)
}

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
		files, wrong := read(store, d)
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

// read reads the copies of one definition, and compares them with the record.
func read(store repofs.Store, d parse.Definition) (map[string][]byte, []diag.Diagnostic) {
	source := externalpolicies.FromAttrs(d.Attrs)
	record := schema.FetchedPath(d.Name, RecordFile)
	fetch := "run rdk fetch " + d.Name
	r, err := ReadRecord(store, d.Name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, []diag.Diagnostic{{Code: diag.CodeFetchedMissing, File: d.File, Field: externalpolicies.VersionField,
			Summary: fmt.Sprintf("there is no %s, the record of the copies of %s that rdk works with", record, source),
			Hint:    fetch + ", and commit the files that it writes"}}
	}
	if err != nil {
		return nil, []diag.Diagnostic{{Code: diag.CodeFetchedUnusable, File: d.File, Field: externalpolicies.VersionField,
			Summary: fmt.Sprintf("cannot read %s: %v", record, err),
			Hint:    fetch + ", which writes it again"}}
	}
	if r.Repository != source.URL || r.Version != source.Version {
		return nil, []diag.Diagnostic{{Code: diag.CodeFetchedOtherVersion, File: d.File, Field: externalpolicies.VersionField,
			Summary: fmt.Sprintf("the copies in %s/ are of %s, and the definition asks for %s", schema.FetchedPath(d.Name, ""), quoted(r.Repository+" at "+r.Version), source),
			Hint:    fetch + ", look at what it says has changed, and commit the files that it writes"}}
	}
	files := map[string][]byte{}
	var ds []diag.Diagnostic
	for _, name := range slices.Sorted(maps.Keys(r.Files)) {
		file := schema.FetchedPath(d.Name, name)
		raw, err := store.ReadFile(file)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			ds = append(ds, diag.Diagnostic{Code: diag.CodeFetchedMissing, File: d.File, Field: externalpolicies.VersionField,
				Summary: fmt.Sprintf("there is no %s, which is one of the copies of %s", file, source),
				Hint:    fetch + ", and commit the files that it writes"})
		case err != nil:
			ds = append(ds, diag.Diagnostic{Code: diag.CodeFetchedUnusable, File: d.File, Field: externalpolicies.VersionField,
				Summary: fmt.Sprintf("cannot read %s: %v", file, err),
				Hint:    "check that it is a file, and not a directory or a link, and that you may read it"})
		case hash(raw) != r.Files[name]:
			ds = append(ds, diag.Diagnostic{Code: diag.CodeFetchedEdited, File: file,
				Summary: fmt.Sprintf("it was changed after rdk fetch copied it from %s", source),
				Hint:    fetch + ", which writes it again. To have another value here, give it in a policy in rdk/. To change it for everyone, change it in the source, and take its new version"})
		}
		files[name] = raw
	}
	return files, ds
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
		ds[i].Summary, ds[i].Hint = quoted(ds[i].Summary), quoted(ds[i].Hint)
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
		return []diag.Diagnostic{{Code: diag.CodeFetchedUnusable, File: file, Summary: quoted(err.Error()), Hint: "correct the file"}}
	}
	says := d.Summary
	if d.Cause != nil {
		cause, _, _ := strings.Cut(d.Cause.Error(), "\n") // the rest shows the file
		says += ": " + cause
	}
	return []diag.Diagnostic{{Code: d.Code, File: file, Field: d.Field, Summary: quoted(says), Hint: quoted(d.Hint)}}
}

// quoted is text that can be somebody else's: short, and in printable ASCII.
func quoted(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r > '~' {
			return ' '
		}
		return r
	}, s)
	if len(s) > 400 {
		s = s[:400] + "..."
	}
	return s
}
