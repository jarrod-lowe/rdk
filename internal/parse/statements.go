package parse

import (
	"maps"
	"regexp"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/perm"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// withStatements reads a kind's StatementsType fields from the file's text, as
// decoding it loses digits (an account number that starts with 0), and returns doc
// with the checked statements in their place. The author's mistakes are errs, for
// the caller to report once the other fields are right; err is an rdk bug.
func withStatements(file string, k schema.Kind, raw []byte, doc map[string]any) (out map[string]any, warnings []diag.Diagnostic, errs []error, err error) {
	out = doc
	for _, f := range k.Fields {
		if _, given := doc[f.Name]; !given || f.Type != schema.StatementsType {
			continue
		}
		node, ok, err := perm.FromYAML(raw, f.Name)
		if err != nil || !ok {
			return nil, nil, nil, diag.New(diag.Diagnostic{
				Code:    diag.CodeInvalidYAML,
				File:    file,
				Field:   f.Name,
				Summary: "rdk cannot find this field in the file's text",
				Hint:    "write it at the top level of the file, and not through a YAML merge or alias",
			})
		}
		statements, problems := perm.Parse(node)
		for _, d := range permissionDiagnostics(file, problems) {
			if diag.IsWarning(d.Code) {
				warnings = append(warnings, d)
			} else {
				errs = append(errs, diag.New(d))
			}
		}
		out = maps.Clone(out)
		out[f.Name] = statements
	}
	return out, warnings, errs, nil
}

func permissionDiagnostics(file string, problems []perm.Problem) []diag.Diagnostic {
	var out []diag.Diagnostic
	for _, p := range problems {
		out = append(out, diag.Diagnostic{Code: p.Code, File: file, Field: p.Field, Summary: p.Summary, Hint: p.Hint})
	}
	return out
}

// unquoted finds, in a file with permissions, what YAML does not take without
// quotes: a * that begins a text, and a ${...} in a list or mapping on one line.
var unquoted = regexp.MustCompile(`(?ms)^permissions:.*(?:[:\-\[,]\s*\*|[\[{,][^"'\n]*\$\{)`)

// yamlHint is what is likely to be wrong with a file that is not YAML, or "".
func yamlHint(raw []byte) string {
	if unquoted.Match(raw) {
		return "in permissions, put every text that has a * or a ${...} in quotes"
	}
	return ""
}
