package gitsource

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/manifest"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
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
func NewRecord(source Source, commit string, files map[string][]byte) Record {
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

// ReadRecord reads the record of the definition with a name. valid says which names a copy can have.
func ReadRecord(store repofs.Store, name string, valid func(string) bool) (Record, error) {
	raw, err := store.ReadFile(schema.FetchedPath(name, RecordFile))
	if err != nil {
		return Record{}, err
	}
	var r Record
	if err := json.Unmarshal(raw, &r); err != nil {
		return Record{}, errors.New("it is not a record that rdk fetch wrote")
	}
	for file := range r.Files {
		if !valid(file) {
			return Record{}, fmt.Errorf("it names %q, which no copy is called", file)
		}
	}
	if len(r.Files) == 0 {
		return Record{}, errors.New("it names no copies")
	}
	return r, nil
}

// Names is the files that the record of a definition says there are, and the record itself.
// There are none if it cannot be read.
func Names(store repofs.Store, name string, valid func(string) bool) []string {
	r, err := ReadRecord(store, name, valid)
	if err != nil {
		return nil
	}
	return append(slices.Sorted(maps.Keys(r.Files)), RecordFile)
}

// Read reads the copies of the definition with a name, in a file, and compares them with the record: every copy has to be there, of the version that
// the definition names, and as rdk fetch wrote it. instead is what to do in place of an edit of one.
func Read(store repofs.Store, name, definition string, source Source, valid func(string) bool, instead string) (map[string][]byte, []diag.Diagnostic) {
	record := schema.FetchedPath(name, RecordFile)
	fetch := "run rdk fetch " + name
	r, err := ReadRecord(store, name, valid)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, []diag.Diagnostic{{Code: diag.CodeFetchedMissing, File: definition, Field: VersionField,
			Summary: fmt.Sprintf("there is no %s, the record of the copies of %s that rdk works with", record, source),
			Hint:    fetch + ", and commit the files that it writes"}}
	}
	if err != nil {
		return nil, []diag.Diagnostic{{Code: diag.CodeFetchedUnusable, File: definition, Field: VersionField,
			Summary: fmt.Sprintf("cannot read %s: %v", record, err),
			Hint:    fetch + ", which writes it again"}}
	}
	if r.Repository != source.URL || r.Version != source.Version {
		return nil, []diag.Diagnostic{{Code: diag.CodeFetchedOtherVersion, File: definition, Field: VersionField,
			Summary: fmt.Sprintf("the copies in %s/ are of %s, and the definition asks for %s", schema.FetchedPath(name, ""), Quoted(r.Repository+" at "+r.Version), source),
			Hint:    fetch + ", look at what it says has changed, and commit the files that it writes"}}
	}
	files := map[string][]byte{}
	var ds []diag.Diagnostic
	for _, copied := range slices.Sorted(maps.Keys(r.Files)) {
		file := schema.FetchedPath(name, copied)
		raw, err := store.ReadFile(file)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			ds = append(ds, diag.Diagnostic{Code: diag.CodeFetchedMissing, File: definition, Field: VersionField,
				Summary: fmt.Sprintf("there is no %s, which is one of the copies of %s", file, source),
				Hint:    fetch + ", and commit the files that it writes"})
		case err != nil:
			ds = append(ds, diag.Diagnostic{Code: diag.CodeFetchedUnusable, File: definition, Field: VersionField,
				Summary: fmt.Sprintf("cannot read %s: %v", file, err),
				Hint:    "check that it is a file, and not a directory or a link, and that you may read it"})
		case hash(raw) != r.Files[copied]:
			ds = append(ds, diag.Diagnostic{Code: diag.CodeFetchedEdited, File: file,
				Summary: fmt.Sprintf("it was changed after rdk fetch copied it from %s", source),
				Hint:    fetch + ", which writes it again. " + instead})
		}
		files[copied] = raw
	}
	return files, ds
}

// Quoted is text that can be somebody else's: short, and in printable ASCII.
func Quoted(s string) string {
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
