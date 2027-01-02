// Package schemas is the project's own schemas, each in a file in schemas/ (DD-89). It reads them, and says what rdk apply
// has to know of them: their types in Go, which of them a function can tell apart, and whether what a definition sends
// fits one.
package schemas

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

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/openapi"
	"github.com/jarrod-lowe/rdk/internal/openapi/apigen"
	"github.com/jarrod-lowe/rdk/internal/openapi/apigen/httpapi"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Set is all of a project's schemas. The zero Set has none.
type Set struct {
	doc    *openapi.Document
	checks httpapi.Schemas
	files  map[string][]byte
	raw    map[string][]byte
}

// schemaName is the rule for a file's name, which is that for the name of a definition.
var schemaName = regexp.MustCompile(`^[a-z]([a-z0-9-]*[a-z0-9])?$`)

// codes is a documented code for each group of rules that a file can break.
var codes = map[openapi.Rule]string{
	openapi.RuleSyntax:      diag.CodeSchemaInvalid,
	openapi.RuleStructure:   diag.CodeSchemaInvalid,
	openapi.RuleReference:   diag.CodeSchemaInvalid,
	openapi.RuleExtension:   diag.CodeSchemaInvalid,
	openapi.RuleUnsupported: diag.CodeSchemaUnsupported,
	openapi.RuleName:        diag.CodeSchemaName,
}

// Load reads the schemas of a project. Without the directory there are none. It returns warnings of the files there that are
// no schemas too, and there is no Set if anything else is wrong.
func Load(store repofs.Store) (Set, []diag.Diagnostic) {
	entries, err := store.ReadDir(schema.SchemasDir)
	if errors.Is(err, fs.ErrNotExist) {
		return Set{}, nil
	}
	if err != nil {
		return Set{}, []diag.Diagnostic{{Code: diag.CodeSchemaInvalid, File: schema.SchemasDir, Summary: "cannot read the directory with the schemas: " + err.Error(), Hint: "check that it is a directory that you may read"}}
	}
	var ds []diag.Diagnostic
	var files []openapi.SchemaFile
	of := map[string]string{} // the file of each name
	for _, e := range entries {
		file := path.Join(schema.SchemasDir, e.Name)
		wrong := func(summary, hint string) {
			ds = append(ds, diag.Diagnostic{Code: diag.CodeSchemaName, File: file, Summary: summary, Hint: hint})
		}
		name, ending := strings.TrimSuffix(e.Name, path.Ext(e.Name)), path.Ext(e.Name)
		if w, ok := parse.Ignorable(e.Name); ok && !e.IsDir {
			w.File = file
			w.Hint = strings.ReplaceAll(w.Hint, "the definitions dir", schema.SchemasDir+"/")
			ds = append(ds, w)
			continue
		}
		switch {
		case e.IsDir || ending != ".yaml" && ending != ".json" && ending != ".yml":
			ds = append(ds, diag.Diagnostic{Code: diag.CodeSchemaFileIgnored, File: file, Summary: "ignored, as it is no schema: each is a .yaml or .json file in " + schema.SchemasDir + "/ itself", Hint: "keep other files somewhere else"})
			continue
		case ending == ".yml":
			wrong("a schema's file has to end in .yaml or .json", "rename it to "+name+".yaml")
			continue
		case !schemaName.MatchString(name):
			wrong(fmt.Sprintf("the schema's name would be %q, which cannot be one", name), "use small letters, digits and dashes, and begin with a letter, as in index-job.yaml")
			continue
		case of[name] != "":
			wrong(fmt.Sprintf("the schema %q is in %s too", name, of[name]), "remove one of the two")
			continue
		}
		of[name] = file
		raw, err := store.ReadFile(file)
		if err != nil {
			ds = append(ds, diag.Diagnostic{Code: diag.CodeSchemaInvalid, File: file, Summary: "cannot read it: " + err.Error(), Hint: "check that it is a file, and not a link, and that you may read it"})
			continue
		}
		files = append(files, openapi.SchemaFile{Path: file, Raw: raw})
	}
	if slices.ContainsFunc(ds, func(d diag.Diagnostic) bool { return !d.IsWarning() }) || len(files) == 0 {
		return Set{}, ds
	}
	set, err := read(files)
	var problems openapi.Problems
	switch {
	case errors.As(err, &problems):
		return Set{}, append(ds, diagnostics(problems)...)
	case err != nil:
		return Set{}, append(ds, diag.Diagnostic{Code: diag.CodeInternal, File: schema.SchemasDir, Summary: err.Error(), Hint: "this is an rdk bug: report it"})
	}
	return set, ds
}

func read(files []openapi.SchemaFile) (Set, error) {
	doc, err := openapi.ReadSchemas(files)
	if err != nil {
		return Set{}, err
	}
	code, err := apigen.Schemas(doc)
	if err != nil {
		return Set{}, err
	}
	checks, err := apigen.Checks(doc)
	if err != nil {
		return Set{}, err
	}
	out := Set{doc, checks, map[string][]byte{}, map[string][]byte{}}
	for _, f := range files {
		out.raw[f.Path] = f.Raw
	}
	for _, f := range code {
		out.files[f.Name] = f.Content
	}
	return out, nil
}

func diagnostics(problems openapi.Problems) []diag.Diagnostic {
	var out []diag.Diagnostic
	for _, p := range problems {
		code, ok := codes[p.Rule]
		if !ok {
			code = diag.CodeInternal
		}
		summary := p.Summary
		if p.Field != "" {
			summary = p.Field + ": " + summary
		}
		out = append(out, diag.Diagnostic{Code: code, File: p.File, At: p.Line, Summary: summary, Hint: p.Hint})
	}
	return out
}

// Names are the names of the schemas, sorted.
func (s Set) Names() []string {
	if s.doc == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(s.doc.Schemas))
}

// Has reports whether there is a schema of this name.
func (s Set) Has(name string) bool { return s.doc != nil && s.doc.Schemas[name] != nil }

// File is where a schema is.
func (s Set) File(name string) string {
	if !s.Has(name) {
		return ""
	}
	return s.doc.Schemas[name].At.File
}

// GoFiles is the package with the types, by the files' names.
func (s Set) GoFiles() map[string][]byte { return s.files }

// Raw is the files of the schemas, as they are written, by their paths.
func (s Set) Raw() map[string][]byte { return s.raw }

// Bundled is the named schemas, and all that they refer to, for $defs at the top of a JSON file that other projects read.
func (s Set) Bundled(names []string) (map[string]json.RawMessage, error) {
	var files []openapi.SchemaFile
	for _, file := range slices.Sorted(maps.Keys(s.raw)) {
		files = append(files, openapi.SchemaFile{Path: file, Raw: s.raw[file]})
	}
	defs, err := openapi.Bundle(files, names)
	var problems openapi.Problems
	if errors.As(err, &problems) {
		var all []error
		for _, d := range diagnostics(problems) {
			all = append(all, diag.New(d))
		}
		return nil, errors.Join(all...)
	}
	return defs, err
}

// Classes is the data classifications that some schemas say they have, and what is in them, or those of every schema without
// names.
func (s Set) Classes(names ...string) openapi.Classes {
	if len(names) == 0 {
		names = s.Names()
	}
	var of []*openapi.Schema
	for _, name := range names {
		if s.Has(name) {
			of = append(of, s.doc.Schemas[name])
		}
	}
	if len(of) == 0 {
		return nil
	}
	return s.doc.ClassesIn(of...)
}

// CanBeNull reports whether null fits the schema as a whole.
func (s Set) CanBeNull(name string) bool {
	if !s.Has(name) {
		return false
	}
	_, nullable := s.base(s.doc.Schemas[name])
	return nullable
}

// base is what a schema stands for, and whether it can be null.
func (s Set) base(of *openapi.Schema) (b *openapi.Schema, nullable bool) {
	for of.Ref != "" {
		nullable = nullable || of.Nullable
		of = s.doc.Schemas[of.Ref]
	}
	return of, nullable || of.Nullable
}

// ToldApart finds the field that says which of several schemas a message is of: one that all of them require, with a
// different fixed value of one type in each, which is no fraction. values are those, in the order of names, as text. The first such field of the
// first schema is the answer, so the order of names changes nothing that matters.
func (s Set) ToldApart(names []string) (field string, values []string, ok bool) {
	if len(names) == 0 || slices.ContainsFunc(names, func(n string) bool { return !s.Has(n) }) {
		return "", nil, false
	}
	fixed := func(name, field string) *openapi.Schema {
		b, _ := s.base(s.doc.Schemas[name])
		for _, p := range b.Properties {
			if v, nullable := s.base(p.Schema); p.Name == field && p.Required && v.Const && !nullable && v.Type != openapi.TypeNumber {
				return v
			}
		}
		return nil
	}
	first, _ := s.base(s.doc.Schemas[names[0]])
	for _, p := range first.Properties {
		var is []string
		var typ openapi.Type
		for _, name := range names {
			v := fixed(name, p.Name)
			if v == nil || typ != "" && v.Type != typ || slices.Contains(is, v.Enum[0].Value) {
				is = nil
				break
			}
			typ, is = v.Type, append(is, v.Enum[0].Value)
		}
		if is != nil {
			return p.Name, is, true
		}
	}
	return "", nil, false
}
