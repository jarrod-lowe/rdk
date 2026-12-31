package fetch

import (
	"bytes"
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/apply"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind/externalpolicies"
	"github.com/jarrod-lowe/rdk/internal/manifest"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/sharedpolicies"
)

// source is a repository whose policies a definition takes (DD-79).
type source struct {
	def parse.Definition
	externalpolicies.Source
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
	got, err := unpack(raw)
	if err != nil {
		return nil, "", []diag.Diagnostic{s.problem(diag.CodeFetchedUnusable, fmt.Sprintf("rdk cannot use %s: %v", s, err), hint)}
	}
	if len(got.refused) > 0 {
		return nil, "", []diag.Diagnostic{s.problem(diag.CodeFetchedUnusable, fmt.Sprintf("rdk cannot use %s: %s", s, strings.Join(got.refused, "; ")),
			hint+". In "+apply.DefsDir+"/ of a source there can be policies, config.yaml and "+parse.DeploymentsDir+"/, and nothing else")}
	}
	_, ds := sharedpolicies.Parse(parse.Source{Name: s.def.Name, Version: s.Version}, apply.DefsDir, got.files)
	for _, w := range ds {
		wrong = append(wrong, s.problem(diag.CodeFetchedUnusable, fmt.Sprintf("rdk cannot use %s: %s: %s", s, w.File, w.Summary),
			w.Hint+". Nothing was written. If the source is right, it needs a newer rdk than this one: upgrade rdk"))
	}
	if len(wrong) > 0 {
		return nil, "", wrong
	}
	files = maps.Clone(got.files)
	files[sharedpolicies.RecordFile] = sharedpolicies.NewRecord(s.Source, got.commit, got.files).Bytes()
	return files, got.commit, nil
}

// update adds to write each of the files that is not as it was, and says so, with the values that differ.
func (s source) update(store repofs.Store, files map[string][]byte, commit string, write map[string][]byte) []diag.Diagnostic {
	var ds []diag.Diagnostic
	record, unread := sharedpolicies.ReadRecord(store, s.def.Name)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		file := s.path(name)
		before, err := store.ReadFile(file)
		if err == nil && bytes.Equal(before, files[name]) {
			continue
		}
		says := fmt.Sprintf("a new copy of %s/%s in %s", apply.DefsDir, name, s)
		switch {
		case name == sharedpolicies.RecordFile && unread != nil:
			says = "the record of the copies of " + s.String()
		case name == sharedpolicies.RecordFile && record.Repository == s.URL && record.Version == s.Version && record.Commit != commit:
			says = fmt.Sprintf("the tag %s was moved: its commit was %s before, and is %s now. Ask the owner of the source why", s.Version, quoted(record.Commit), commit)
		case name == sharedpolicies.RecordFile:
			says = fmt.Sprintf("the copies are of %s now, and were of %s", s, quoted(record.Repository+" at "+record.Version))
		case err == nil:
			says = fmt.Sprintf("changed, to %s/%s in %s", apply.DefsDir, name, s)
		}
		write[file] = files[name]
		ds = append(ds, diag.Diagnostic{Code: diag.CodeFetchedFile, File: file, Summary: says,
			Attrs: []diag.Attr{diag.Str("path", file), diag.Str("did", "wrote")}})
	}
	return append(ds, s.values(store, files)...)
}

// value is one value of a policy, and the file that has it.
type value struct{ text, file string }

// values says which values the new files have that the copies did not, and the other way round. A
// value that is only in another file now is the same.
func (s source) values(store repofs.Store, files map[string][]byte) []diag.Diagnostic {
	saved := map[string][]byte{}
	entries, _ := store.ReadDir(s.path("")) // without any, every value is new
	for _, e := range entries {
		if raw, err := store.ReadFile(s.path(e.Name)); err == nil && sharedpolicies.ValidName(e.Name) {
			saved[e.Name] = raw
		}
	}
	before, after := valuesIn(saved), valuesIn(files)
	names := maps.Clone(before)
	maps.Copy(names, after)
	var ds []diag.Diagnostic
	for _, setting := range slices.SortedFunc(maps.Keys(names), func(a, b [2]string) int { return cmp.Or(cmp.Compare(a[0], b[0]), cmp.Compare(a[1], b[1])) }) {
		was, had := before[setting]
		is, has := after[setting]
		attrs := []diag.Attr{diag.Str("policy", setting[0]), diag.Str("setting", setting[1])}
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

// found is what a comparison of the copies with the source came to.
type found int

const (
	isSame      found = iota
	isMoved           // the tag is of another commit, with the same policies
	isDifferent       // the copies are not what the source has at the tag
	isUnchecked       // the source could not be read
)

// compare compares the copies with the archive as it is now.
func (s source) compare(store repofs.Store, raw []byte, failed error) (found, diag.Diagnostic, error) {
	dir := s.path("") + "/"
	var now archive
	if failed == nil {
		now, failed = unpack(raw)
	}
	if failed != nil {
		return isUnchecked, s.problem(diag.CodeFetchUnchecked, fmt.Sprintf("%s was not compared with %s: %v", dir, s, failed),
			"nothing is known to be wrong. Run rdk fetch --check "+s.def.Name+" where the repository can be read"), nil
	}
	record, err := sharedpolicies.ReadRecord(store, s.def.Name)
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
		return isMoved, s.problem(diag.CodeFetchOutdated, fmt.Sprintf("the tag %s of %s is of another commit than the one that was copied, with the same policies", s.Version, s.URL),
			"a version should stay as it is: ask the owner of the source. rdk fetch "+s.def.Name+" records the commit that it is of now"), nil
	}
	return isSame, diag.Diagnostic{}, nil
}
