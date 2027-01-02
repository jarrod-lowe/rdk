// Package schemas is the schemas that a project can name (DD-89): its own, each in a file in schemas/, and those of other
// sources, such as another repository. It reads them, and says what rdk apply has to know of them: their types in Go, which of them a function can tell apart, and whether what a definition sends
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
	"github.com/jarrod-lowe/rdk/internal/gitsource"
	"github.com/jarrod-lowe/rdk/internal/openapi"
	"github.com/jarrod-lowe/rdk/internal/openapi/apigen"
	"github.com/jarrod-lowe/rdk/internal/openapi/apigen/httpapi"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Source is where a project gets schemas from that are not its own. What a definition names is the source's name, a / and
// the schema's.
type Source interface {
	Name() string
	// Files are the schemas, all in one directory, which can refer to each other and to nothing else.
	Files() []openapi.SchemaFile
}

// Set is all the schemas that a project can name. The zero Set has none.
type Set struct {
	// parts are the project's own, under "", and those of each source, under its name.
	parts map[string]part
}

// part is the schemas of one place. Their names are without the source's here.
type part struct {
	doc    *openapi.Document
	checks httpapi.Schemas
	files  map[string][]byte
	raw    map[string][]byte
}

var split = schema.SplitSchema

// find is a schema, and the part that it is in.
func (s Set) find(name string) (p part, of *openapi.Schema, ok bool) {
	source, own := split(name)
	p, ok = s.parts[source]
	if !ok {
		return part{}, nil, false
	}
	of = p.doc.Schemas[own]
	return p, of, of != nil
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

// Load reads the schemas of a project, and those of its sources. It returns warnings of the files in schemas/ that are no
// schemas too, and there is no Set if anything else is wrong.
func Load(store repofs.Store, sources ...Source) (Set, []diag.Diagnostic) {
	set := Set{map[string]part{}}
	p, ds := own(store)
	if p.doc != nil {
		set.parts[""] = p
	}
	for _, source := range sources {
		p, wrong := readSource(source)
		for i := range wrong {
			wrong[i].Code = diag.CodeFetchedUnusable
			wrong[i].Hint += ". It is not this project's to correct: take another version of " + source.Name() + ". If the schema is right, this rdk may be older than what made it: upgrade rdk"
		}
		ds = append(ds, wrong...)
		if p.doc != nil {
			set.parts[source.Name()] = p
		}
	}
	if slices.ContainsFunc(ds, func(d diag.Diagnostic) bool { return !d.IsWarning() }) {
		return Set{}, ds
	}
	return set, ds
}

// Check is what is wrong with the schemas of a source. All text in it is short and printable, as a stranger can have
// written it.
func Check(source Source) []diag.Diagnostic {
	_, ds := readSource(source)
	return ds
}

func readSource(source Source) (part, []diag.Diagnostic) {
	files := source.Files()
	if len(files) == 0 {
		return part{}, nil
	}
	of := map[string]string{} // the file of each name
	for _, f := range files {
		name := strings.TrimSuffix(path.Base(f.Path), path.Ext(f.Path))
		if of[name] != "" {
			return part{}, []diag.Diagnostic{{Code: diag.CodeSchemaName, File: f.Path, Summary: fmt.Sprintf("the schema %q is in %s too", name, of[name]), Hint: "one of the two has to go"}}
		}
		of[name] = f.Path
	}
	p, ds := read(files, schema.SchemaPackage(source.Name()), path.Dir(files[0].Path))
	for i := range ds {
		ds[i].Summary, ds[i].Hint = gitsource.Quoted(ds[i].Summary), gitsource.Quoted(ds[i].Hint)
	}
	return p, ds
}

// own reads the project's own schemas. Without the directory there are none.
func own(store repofs.Store) (part, []diag.Diagnostic) {
	entries, err := store.ReadDir(schema.SchemasDir)
	if errors.Is(err, fs.ErrNotExist) {
		return part{}, nil
	}
	if err != nil {
		return part{}, []diag.Diagnostic{{Code: diag.CodeSchemaInvalid, File: schema.SchemasDir, Summary: "cannot read the directory with the schemas: " + err.Error(), Hint: "check that it is a directory that you may read"}}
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
		return part{}, ds
	}
	p, wrong := read(files, apigen.SharedPackage, schema.SchemasDir)
	return p, append(ds, wrong...)
}

// read reads files that are all in the directory dir, for a Go package of this name.
func read(files []openapi.SchemaFile, name, dir string) (part, []diag.Diagnostic) {
	p, err := readAll(files, name, dir)
	var problems openapi.Problems
	switch {
	case errors.As(err, &problems):
		return part{}, diagnostics(problems)
	case err != nil:
		return part{}, []diag.Diagnostic{{Code: diag.CodeInternal, File: dir, Summary: err.Error(), Hint: "this is an rdk bug: report it"}}
	}
	return p, nil
}

func readAll(files []openapi.SchemaFile, name, dir string) (part, error) {
	doc, err := openapi.ReadSchemas(files)
	if err != nil {
		return part{}, err
	}
	code, err := apigen.Schemas(doc, name, dir)
	if err != nil {
		return part{}, err
	}
	checks, err := apigen.Checks(doc)
	if err != nil {
		return part{}, err
	}
	out := part{doc, checks, map[string][]byte{}, map[string][]byte{}}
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

// Names are the names of the schemas, sorted: the project's own first, and then those of each source.
func (s Set) Names() []string {
	var out []string
	for _, source := range slices.Sorted(maps.Keys(s.parts)) {
		out = append(out, s.NamesOf(source)...)
	}
	return out
}

// NamesOf are those of one source, or with "" the project's own.
func (s Set) NamesOf(source string) []string {
	p, ok := s.parts[source]
	if !ok {
		return nil
	}
	out := slices.Sorted(maps.Keys(p.doc.Schemas))
	if source != "" {
		for i := range out {
			out[i] = source + "/" + out[i]
		}
	}
	return out
}

// Has reports whether there is a schema of this name.
func (s Set) Has(name string) bool {
	_, _, ok := s.find(name)
	return ok
}

// File is where a schema is.
func (s Set) File(name string) string {
	_, of, ok := s.find(name)
	if !ok {
		return ""
	}
	return of.At.File
}

// Bundled is the named schemas, and all that they refer to, for $defs at the top of a JSON file that other projects read. Each
// has its schema.BundledName there.
func (s Set) Bundled(names []string) (map[string]json.RawMessage, error) {
	in := map[string][]string{} // the names of each source
	for _, name := range names {
		source, own := split(name)
		in[source] = append(in[source], own)
	}
	out, from := map[string]json.RawMessage{}, map[string]string{}
	var all []error
	for _, source := range slices.Sorted(maps.Keys(in)) {
		var files []openapi.SchemaFile
		raw := s.parts[source].raw
		for _, file := range slices.Sorted(maps.Keys(raw)) {
			files = append(files, openapi.SchemaFile{Path: file, Raw: raw[file]})
		}
		prefix := ""
		if source != "" {
			prefix = schema.BundledName(source + "/")
		}
		defs, err := openapi.Bundle(files, in[source], prefix)
		var problems openapi.Problems
		if errors.As(err, &problems) {
			for _, d := range diagnostics(problems) {
				if source != "" {
					d.Summary, d.Hint = gitsource.Quoted(d.Summary), gitsource.Quoted(d.Hint)
				}
				all = append(all, diag.New(d))
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, name := range slices.Sorted(maps.Keys(defs)) {
			file := s.File(strings.TrimPrefix(source+"/", "/") + strings.TrimPrefix(name, prefix))
			if from[name] != "" {
				all = append(all, diag.New(diag.Diagnostic{Code: diag.CodeSchemaName, File: from[name],
					Summary: fmt.Sprintf("other projects get this schema with an event, as %q, and %s would have the same name there", name, file),
					Hint:    "rename one of the two, or the definition that the other schema comes from"}))
				continue
			}
			out[name], from[name] = defs[name], file
		}
	}
	if len(all) > 0 {
		return nil, errors.Join(all...)
	}
	return out, nil
}

// GoFiles is the packages with the types, by the files' paths in the directory of the project's own.
func (s Set) GoFiles() map[string][]byte {
	out := map[string][]byte{}
	for source, p := range s.parts {
		for name, text := range p.files {
			out[path.Join(source, name)] = text
		}
	}
	return out
}

// Raw is the files of the project's own schemas, as they are written, by their paths.
func (s Set) Raw() map[string][]byte { return s.parts[""].raw }

// Classes is the data classifications that some schemas say they have, and what is in them.
func (s Set) Classes(names ...string) openapi.Classes {
	in := map[string][]*openapi.Schema{}
	for _, name := range names {
		if _, of, ok := s.find(name); ok {
			source, _ := split(name)
			in[source] = append(in[source], of)
		}
	}
	var out openapi.Classes
	for _, source := range slices.Sorted(maps.Keys(in)) {
		out = append(out, s.parts[source].doc.ClassesIn(in[source]...)...)
	}
	return out
}

// CanBeNull reports whether null fits the schema as a whole.
func (s Set) CanBeNull(name string) bool {
	p, of, ok := s.find(name)
	if !ok {
		return false
	}
	_, nullable := p.base(of)
	return nullable
}

// base is what a schema stands for, and whether it can be null.
func (s part) base(of *openapi.Schema) (b *openapi.Schema, nullable bool) {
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
		in, of, _ := s.find(name)
		b, _ := in.base(of)
		for _, p := range b.Properties {
			if v, nullable := in.base(p.Schema); p.Name == field && p.Required && v.Const && !nullable && v.Type != openapi.TypeNumber {
				return v
			}
		}
		return nil
	}
	in, of, _ := s.find(names[0])
	first, _ := in.base(of)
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
