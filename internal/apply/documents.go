package apply

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/schema"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// readDocuments reads the files that definitions name, such as an API's OpenAPI document,
// and puts what is in each with its definition. Everything after it depends on that, so as
// with a definition that does not parse, any problem is reported at once and alone. defs is
// not modified.
func readDocuments(store repofs.Store, defs []parse.Definition) ([]parse.Definition, []diag.Diagnostic) {
	out := slices.Clone(defs)
	var ds []diag.Diagnostic
	for i, d := range out {
		k, _ := kind.Lookup(d.Kind)
		r, ok := k.(kind.DocumentReader)
		if !ok {
			continue
		}
		file, field := r.DocumentPath(d.Attrs)
		raw, err := store.ReadFile(file)
		if err != nil {
			summary, hint := fmt.Sprintf("%q is %q, and there is no such file", field, file), "write the path from the root of the repository, or create the file"
			if !errors.Is(err, fs.ErrNotExist) {
				summary, hint = fmt.Sprintf("%q is %q, which cannot be read: %v", field, file, err), "it has to be an ordinary file in this repository"
			}
			ds = append(ds, diag.Diagnostic{Code: diag.CodeAPIDocumentUnreadable, File: d.File, Field: field, Summary: summary, Hint: hint})
			continue
		}
		attrs, wrong := r.WithDocument(d.Attrs, raw)
		ds = append(ds, wrong...)
		out[i].Attrs = attrs
	}
	return out, ds
}

// checkCalledFunctions checks each function that a document names: that it is one, that it
// takes and returns what it is called with, and that it answers in time in every environment.
func checkCalledFunctions(defs []parse.Definition, given settings.Table, envs []naming.Environment) []diag.Diagnostic {
	byName := map[string]parse.Definition{}
	var functions []string
	for _, d := range defs {
		if d.Kind == "config" {
			continue // its name is the project's, and not a resource's
		}
		byName[d.Name] = d
		if d.Kind == "lambda" {
			functions = append(functions, d.Name)
		}
	}
	slices.Sort(functions)
	callers := slices.Clone(defs)
	slices.SortFunc(callers, func(a, b parse.Definition) int { return strings.Compare(a.Name, b.Name) })
	calledBy := map[string]string{}
	var ds []diag.Diagnostic
	for _, c := range callers {
		k, _ := kind.Lookup(c.Kind)
		caller, ok := k.(kind.FunctionCaller)
		if !ok {
			continue
		}
		for _, use := range caller.CallsFunctions(c.Attrs) {
			at := func(code, summary, hint string) {
				ds = append(ds, diag.Diagnostic{Code: code, File: use.File, At: use.Line, Field: use.Field, Summary: summary, Hint: hint})
			}
			f, ok := byName[use.Function]
			if !ok || f.Kind != "lambda" {
				summary := fmt.Sprintf("there is no function called %q", use.Function)
				if ok {
					summary = fmt.Sprintf("%q is not a function: its kind is %s", use.Function, f.Kind)
				}
				hint := "add rdk/" + use.Function + ".yaml, with kind: lambda"
				if near, ok := parse.Nearest(use.Function, functions); ok {
					hint = fmt.Sprintf("did you mean %q?", near)
				} else if len(functions) > 0 {
					hint += ", or name one of the functions there are: " + strings.Join(functions, ", ")
				}
				at(diag.CodeAPIFunctionUnknown, summary, hint)
				continue
			}
			if other, taken := calledBy[f.Name]; taken {
				at(diag.CodeAPIFunctionShared, fmt.Sprintf("the function %q answers calls of %q already, and a function belongs to one API", f.Name, other),
					"give the two APIs a function each; they can share Go packages")
				continue
			}
			calledBy[f.Name] = c.Name
			for _, t := range []struct{ field, want string }{{"input", use.Input}, {"output", use.Output}} {
				if have, _ := f.Attrs[t.field].(schema.TypeRef); have.AWS != t.want {
					ds = append(ds, diag.Diagnostic{Code: diag.CodeAPIFunctionTypes, File: f.File, Field: t.field,
						Summary: fmt.Sprintf("%q answers calls of the API %q, so its %s has to be { aws: %s }", f.Name, c.Name, t.field, t.want),
						Hint:    fmt.Sprintf("write %s: { aws: %s }", t.field, t.want)})
				}
			}
			ds = append(ds, tooSlow(f, c.Name, use.MaxTimeoutSeconds, given, envs)...)
		}
	}
	return ds
}

// tooSlow reports a function that may run for longer than the API that calls it waits.
func tooSlow(f parse.Definition, api string, most int, given settings.Table, envs []naming.Environment) []diag.Diagnostic {
	types := settings.Types
	if len(envs) > 0 {
		types = nil
		for _, e := range envs {
			types = append(types, e.Type)
		}
	}
	for _, s := range given.All(f.Name) {
		if s.Name != "timeout_seconds" {
			continue
		}
		var over []string
		longest := 0
		for _, typ := range types {
			if n, _ := given.Why(f, s, typ)[0].Value.(int); n > most {
				over, longest = append(over, typ), max(longest, n)
			}
		}
		slices.Sort(over)
		if over = slices.Compact(over); len(over) > 0 {
			return []diag.Diagnostic{{Code: diag.CodeAPIFunctionTimeout, File: f.File, Field: s.Name,
				Summary: fmt.Sprintf("%q answers calls of the API %q, which waits %d seconds for an answer, and it may run for %d in an environment of the type %s", f.Name, api, most, longest, strings.Join(over, ", ")),
				Hint:    fmt.Sprintf("set timeout_seconds to %d or less, here or in the policy that gives it; give work that takes longer to another function", most)}}
		}
	}
	return nil
}
