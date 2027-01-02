package fetch

import (
	"bytes"
	"cmp"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/goccy/go-yaml"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/gitsource"
	"github.com/jarrod-lowe/rdk/internal/kind/externalpolicies"
	"github.com/jarrod-lowe/rdk/internal/kind/externalschemas"
	"github.com/jarrod-lowe/rdk/internal/manifest"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/schemas"
	"github.com/jarrod-lowe/rdk/internal/sharedpolicies"
	"github.com/jarrod-lowe/rdk/internal/sharedschemas"
)

// source is a repository that a definition takes files from, at a version (DD-79, DD-89).
type source struct {
	def parse.Definition
	gitsource.Source
	content
}

// content is which files such a definition takes, and how they are checked and compared.
type content struct {
	// dir is where the repository has them, and what and one are words for them.
	dir, what, one string
	// most is how many there can be.
	most int
	// passOver says what in dir is left where it is, without a word. Everything else has to be valid, or the source is refused:
	// then notValid says why.
	passOver func(name string, file, directory bool) bool
	valid    func(name string) bool
	notValid func(name string) string
	// rule is what dir can have, for a hint.
	rule string
	// check is what is wrong with the files, by their names.
	check func(d parse.Definition, files map[string][]byte) []diag.Diagnostic
	// values is every value in the files, by what it is in and where it is there.
	values func(files map[string][]byte) map[[2]string]value
	// attr is the name of the first of those two in a record of the log.
	attr string
}

// contents is what each kind of such a definition takes.
var contents = map[string]content{
	externalpolicies.Name: {
		dir: apply.DefsDir, what: "policies", one: "policy", most: 100,
		passOver: func(name string, file, directory bool) bool {
			return directory && name == parse.DeploymentsDir || !directory && file && name == "config.yaml"
		},
		valid: sharedpolicies.ValidName,
		notValid: func(string) string {
			return "is not a policy: the name of one ends in .yaml, and has only letters, digits, dots, dashes and underscores"
		},
		rule: "there can be policies, config.yaml and " + parse.DeploymentsDir + "/, and nothing else",
		check: func(d parse.Definition, files map[string][]byte) []diag.Diagnostic {
			_, ds := sharedpolicies.Parse(parse.Source{Name: d.Name, Version: gitsource.FromAttrs(d.Attrs).Version}, apply.DefsDir, files)
			return ds
		},
		values: valuesIn, attr: "policy",
	},
	externalschemas.Name: {
		dir: schema.SchemasDir, what: "schemas", one: "schema", most: 500,
		passOver: func(name string, _, directory bool) bool { // as rdk apply does in the source itself
			_, ignorable := parse.Ignorable(name)
			return directory || ignorable || !slices.Contains([]string{".yaml", ".yml", ".json"}, path.Ext(name))
		},
		valid: sharedschemas.ValidName,
		notValid: func(name string) string {
			if name == gitsource.RecordFile {
				return "has the name of rdk's own record beside the copies, so it has to be YAML, or to have another name"
			}
			return "has no name for a schema: small letters, digits and dashes, and .yaml or .json"
		},
		rule: "the name of each schema has small letters, digits and dashes, and ends in .yaml or .json",
		check: func(d parse.Definition, files map[string][]byte) []diag.Diagnostic {
			return schemas.Check(sharedschemas.NewSource(d.Name, schema.SchemasDir, files))
		},
		values: valuesOfSchemas, attr: "schema",
	},
}

func (s source) path(file string) string { return schema.FetchedPath(s.def.Name, file) }

// problem is a diagnostic of the definition.
func (s source) problem(code, summary, hint string) diag.Diagnostic {
	return diag.Diagnostic{Code: code, File: s.def.File, Field: externalpolicies.VersionField, Summary: summary, Hint: hint}
}

// files is what the source's directory in rdk-fetched/ is to have, by the names, from the archive
// that was got, and the commit that it is of, or everything that is wrong with that.
func (s source) files(raw []byte, failed error) (files map[string][]byte, commit string, wrong []diag.Diagnostic) {
	if failed != nil {
		return nil, "", []diag.Diagnostic{s.problem(diag.CodeFetchFailed, fmt.Sprintf("could not get %s: %v", s, failed),
			"nothing was written. Check that the repository has the tag "+s.Version+", and correct the definition if not")}
	}
	const hint = "nothing was written. Only the owner of the source can correct it, in a new version"
	got, err := unpack(raw, s.content)
	if err != nil {
		return nil, "", []diag.Diagnostic{s.problem(diag.CodeFetchedUnusable, fmt.Sprintf("rdk cannot use %s: %v", s, err), hint)}
	}
	if len(got.refused) > 0 {
		return nil, "", []diag.Diagnostic{s.problem(diag.CodeFetchedUnusable, fmt.Sprintf("rdk cannot use %s: %s", s, strings.Join(got.refused, "; ")),
			hint+". In "+s.dir+"/ of a source "+s.rule)}
	}
	for _, w := range s.check(s.def, got.files) {
		wrong = append(wrong, s.problem(diag.CodeFetchedUnusable, fmt.Sprintf("rdk cannot use %s: %s: %s", s, place(w), w.Summary),
			w.Hint+". Nothing was written. If the source is right, it needs a newer rdk than this one: upgrade rdk"))
	}
	if len(wrong) > 0 {
		return nil, "", wrong
	}
	files = maps.Clone(got.files)
	files[gitsource.RecordFile] = gitsource.NewRecord(s.Source, got.commit, got.files).Bytes()
	return files, got.commit, nil
}

// update adds to write each of the files that is not as it was, and says so, with the values that differ.
func (s source) update(store repofs.Store, files map[string][]byte, commit string, write map[string][]byte) []diag.Diagnostic {
	var ds []diag.Diagnostic
	record, unread := gitsource.ReadRecord(store, s.def.Name, s.valid)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		file := s.path(name)
		before, err := store.ReadFile(file)
		if err == nil && bytes.Equal(before, files[name]) {
			continue
		}
		says := fmt.Sprintf("a new copy of %s/%s in %s", s.dir, name, s)
		switch {
		case name == gitsource.RecordFile && unread != nil:
			says = "the record of the copies of " + s.String()
		case name == gitsource.RecordFile && record.Repository == s.URL && record.Version == s.Version && record.Commit != commit:
			says = fmt.Sprintf("the tag %s was moved: its commit was %s before, and is %s now. Ask the owner of the source why", s.Version, quoted(record.Commit), commit)
		case name == gitsource.RecordFile:
			says = fmt.Sprintf("the copies are of %s now, and were of %s", s, quoted(record.Repository+" at "+record.Version))
		case err == nil:
			says = fmt.Sprintf("changed, to %s/%s in %s", s.dir, name, s)
		}
		write[file] = files[name]
		ds = append(ds, diag.Diagnostic{Code: diag.CodeFetchedFile, File: file, Summary: says,
			Attrs: []diag.Attr{diag.Str("path", file), diag.Str("did", "wrote")}})
	}
	return append(ds, s.changes(store, files)...)
}

// value is one value of a file, and the file that has it.
type value struct{ text, file string }

// changes says which values the new files have that the copies did not, and the other way round. A
// value that is only in another file now is the same.
func (s source) changes(store repofs.Store, files map[string][]byte) []diag.Diagnostic {
	saved := map[string][]byte{}
	entries, _ := store.ReadDir(s.path("")) // without any, every value is new
	for _, e := range entries {
		if raw, err := store.ReadFile(s.path(e.Name)); err == nil && s.valid(e.Name) {
			saved[e.Name] = raw
		}
	}
	before, after := s.values(saved), s.values(files)
	names := maps.Clone(before)
	maps.Copy(names, after)
	var ds []diag.Diagnostic
	for _, setting := range slices.SortedFunc(maps.Keys(names), func(a, b [2]string) int { return cmp.Or(cmp.Compare(a[0], b[0]), cmp.Compare(a[1], b[1])) }) {
		was, had := before[setting]
		is, has := after[setting]
		attrs := []diag.Attr{diag.Str(s.attr, setting[0]), diag.Str("setting", setting[1])}
		says, did := "", ""
		switch {
		case had && has && was.text == is.text:
			continue
		case had && has:
			says, did = fmt.Sprintf("%s is %s, and was %s", setting[1], is.text, was.text), "changed"
		case has:
			says, did = fmt.Sprintf("%s is new: %s", setting[1], is.text), "added"
		default:
			says, did = fmt.Sprintf("%s is gone, and was %s", setting[1], was.text), "removed"
		}
		attrs = append(attrs, diag.Str("did", did))
		if has {
			attrs = append(attrs, diag.Str("value", is.text))
		}
		if had {
			attrs = append(attrs, diag.Str("before", was.text))
		}
		ds = append(ds, diag.Diagnostic{Code: diag.CodeFetchedValue, File: s.path(cmp.Or(is.file, was.file)), Summary: quoted(setting[0] + ": " + says), Attrs: attrs})
	}
	return ds
}

// valuesIn is every value in the policies, by the kind of policy and where it is in it. What cannot be
// read, such as a copy that somebody edited, has none.
func valuesIn(files map[string][]byte) map[[2]string]value {
	out := map[[2]string]value{}
	for name, raw := range files {
		if !sharedpolicies.ValidName(name) {
			continue // the record
		}
		d, err := parse.Text(name, raw)
		if err != nil {
			continue
		}
		var add func(at string, v any)
		add = func(at string, v any) {
			inside, ok := v.(map[string]any)
			if !ok {
				out[[2]string{d.Kind, at}] = value{quoted(schema.ValueText(v)), name}
				return
			}
			for key, v := range inside {
				add(at+"."+key, v)
			}
		}
		for block, v := range d.Attrs {
			if block != "name" && block != "description" {
				add(block, v)
			}
		}
	}
	return out
}

// place is the file of a diagnostic, with its line if that is known.
func place(d diag.Diagnostic) string {
	if d.At > 0 {
		return fmt.Sprintf("%s:%d", d.File, d.At)
	}
	return d.File
}

// says is the keys of a schema that are only for people.
var says = []string{"$schema", "$comment", "title", "description", "examples"}

// valuesOfSchemas is every rule of each schema, by the schema's name and where the rule is in it, such as
// properties.total.type. What cannot be read has none.
func valuesOfSchemas(files map[string][]byte) map[[2]string]value {
	out := map[[2]string]value{}
	for name, raw := range files {
		if !sharedschemas.ValidName(name) {
			continue // the record
		}
		var root map[string]any
		if err := yaml.Unmarshal(raw, &root); err != nil {
			continue
		}
		of := strings.TrimSuffix(name, path.Ext(name))
		// named says that the keys are names of fields, or of parts, and not words of JSON Schema.
		var add func(at string, v map[string]any, named bool)
		add = func(at string, v map[string]any, named bool) {
			for key, inner := range v {
				if !named && slices.Contains(says, key) {
					continue
				}
				if more, ok := inner.(map[string]any); ok && len(more) > 0 {
					add(at+key+".", more, !named && (key == "properties" || key == "$defs"))
					continue
				}
				out[[2]string{of, at + key}] = value{quoted(schema.ValueText(inner)), name}
			}
		}
		add("", root, false)
	}
	return out
}

// found is what a comparison of the copies with the source came to.
type found int

const (
	isSame      found = iota
	isMoved           // the tag is of another commit, with the same files
	isDifferent       // the copies are not what the source has at the tag
	isUnchecked       // the source could not be read
)

// compare compares the copies with the archive as it is now.
func (s source) compare(store repofs.Store, raw []byte, failed error) (found, diag.Diagnostic, error) {
	dir := s.path("") + "/"
	var now archive
	if failed == nil {
		now, failed = unpack(raw, s.content)
	}
	if failed != nil {
		return isUnchecked, s.problem(diag.CodeFetchUnchecked, fmt.Sprintf("%s was not compared with %s: %v", dir, s, failed),
			"nothing is known to be wrong. Run rdk fetch --check "+s.def.Name+" where the repository can be read"), nil
	}
	record, err := gitsource.ReadRecord(store, s.def.Name, s.valid)
	if err != nil {
		return isUnchecked, diag.Diagnostic{}, err
	}
	differs := now.refused
	for _, name := range slices.Sorted(maps.Keys(record.Files)) {
		saved, err := store.ReadFile(s.path(name))
		if err != nil {
			return isUnchecked, diag.Diagnostic{}, err
		}
		text, there := now.files[name]
		if !there {
			differs = append(differs, name+" is not there any more")
		} else if !bytes.Equal(manifest.LF(saved), text) {
			differs = append(differs, name+" is not the same")
		}
	}
	for _, name := range slices.Sorted(maps.Keys(now.files)) {
		if _, copied := record.Files[name]; !copied {
			differs = append(differs, name+" is there, and was not copied")
		}
	}
	if len(differs) > 0 {
		return isDifferent, s.problem(diag.CodeFetchChanged, fmt.Sprintf("%s is not what %s has now: %s", dir, s, strings.Join(differs, "; ")),
			"somebody moved the tag, or changed the copies here. Ask the owner of the source, and take a version that stays as it is. To take what is there now, run rdk fetch "+s.def.Name+" and rdk apply"), nil
	}
	if now.commit != record.Commit {
		return isMoved, s.problem(diag.CodeFetchOutdated, fmt.Sprintf("the tag %s of %s is of another commit than the one that was copied, with the same %s", s.Version, s.URL, s.what),
			"a version should stay as it is: ask the owner of the source. rdk fetch "+s.def.Name+" records the commit that it is of now"), nil
	}
	return isSame, diag.Diagnostic{}, nil
}
