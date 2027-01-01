package parse

import (
	"maps"
	"regexp"
	"slices"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// withStatements reads a kind's StatementsType fields, and those of AccessType in its
// maps, from the file's text, as decoding it loses digits (an account number that
// starts with 0), and returns doc with the checked statements in their place. The
// author's mistakes are errs, for the caller to report once the other fields are
// right; err is an rdk bug.
func withStatements(file string, k schema.Kind, raw []byte, doc map[string]any) (out map[string]any, warnings []diag.Diagnostic, errs []error, err error) {
	out = doc
	found := func(problems []perm.Problem) {
		for _, d := range permissionDiagnostics(file, problems) {
			if diag.IsWarning(d.Code) {
				warnings = append(warnings, d)
			} else {
				errs = append(errs, diag.New(d))
			}
		}
	}
	lost := func(field string) error {
		return diag.New(diag.Diagnostic{
			Code:    diag.CodeInvalidYAML,
			File:    file,
			Field:   field,
			Summary: "rdk cannot find this field in the file's text",
			Hint:    "write it in full where it belongs, and not through a YAML merge or alias",
		})
	}
	for _, f := range k.Fields {
		given, present := doc[f.Name]
		nested := accessField(f)
		if !present || f.Type != schema.StatementsType && f.Type != schema.AccessType && nested == "" {
			continue
		}
		node, ok, err := perm.FromYAML(raw, f.Name)
		if err != nil || !ok {
			return nil, nil, nil, lost(f.Name)
		}
		if f.Type == schema.StatementsType || f.Type == schema.AccessType {
			statements, problems := perm.Parse(node)
			if f.Type == schema.AccessType {
				statements, problems = perm.ParseAccess(node, f.Name)
			}
			found(problems)
			out = maps.Clone(out)
			out[f.Name] = statements
			continue
		}
		entries, ok := given.(map[string]any)
		if !ok {
			continue // checkFields says what is wrong
		}
		entries = maps.Clone(entries)
		for _, name := range slices.Sorted(maps.Keys(entries)) {
			settings, ok := entries[name].(map[string]any)
			if _, has := settings[nested]; !ok || !has {
				continue
			}
			at := f.Name + "." + name + "." + nested
			entry, ok := node.Get(name)
			if ok {
				entry, ok = entry.Get(nested)
			}
			if !ok {
				return nil, nil, nil, lost(at)
			}
			statements, problems := perm.ParseAccess(entry, at)
			found(problems)
			settings = maps.Clone(settings)
			settings[nested] = statements
			entries[name] = settings
		}
		out = maps.Clone(out)
		out[f.Name] = entries
	}
	return out, warnings, errs, nil
}

// accessField is the name of the AccessType setting of a map's objects, or "".
func accessField(f schema.Field) string {
	if f.Type != schema.MapType || f.Item == nil {
		return ""
	}
	for _, s := range f.Item.Fields {
		if s.Type == schema.AccessType {
			return s.Name
		}
	}
	return ""
}

func permissionDiagnostics(file string, problems []perm.Problem) []diag.Diagnostic {
	var out []diag.Diagnostic
	for _, p := range problems {
		out = append(out, diag.Diagnostic{Code: p.Code, File: file, Field: p.Field, Summary: p.Summary, Hint: p.Hint})
	}
	return out
}

// unquoted finds, in a file with permissions, extra_permissions or access, what YAML does not take without
// quotes: a * that begins a text, and a ${...} in a list or mapping on one line.
var unquoted = regexp.MustCompile(`(?ms)^(?:permissions|extra_permissions|access):.*(?:[:\-\[,]\s*\*|[\[{,][^"'\n]*\$\{)`)

// yamlHint is what is likely to be wrong with a file that is not YAML, or "".
func yamlHint(raw []byte) string {
	if unquoted.Match(raw) {
		return "in permissions, extra_permissions and access, put every text that has a * or a ${...} in quotes"
	}
	return ""
}
