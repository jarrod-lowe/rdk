// Package explain says what each setting of a resource comes to in each environment, and
// which file says so (DD-31). It only reads the definitions. The values are those that
// rdk apply uses, as internal/settings decides both.
package explain

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/connect"
	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/environment"
	"github.com/jarrod-lowe/rdk/internal/naming"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/repofs"
	"github.com/jarrod-lowe/rdk/internal/settings"
)

// Resource explains one resource: a line for each value of each setting, as results. The
// warnings are of files in dir that were passed over, one of which may be what the user
// is looking for, so they are returned with an error too.
func Resource(store repofs.Store, dir, name string) (lines, warnings []diag.Diagnostic, err error) {
	defs, warnings, err := parse.Dir(store, dir)
	if err != nil {
		return nil, warnings, err
	}
	d, k, err := find(defs, dir, name)
	if err != nil {
		return nil, warnings, err
	}
	// With any size or default that rdk apply refuses, no value is certain.
	table, wrong := settings.Resolve(defs)
	if err := connect.Error(wrong); err != nil {
		return nil, warnings, err
	}

	say := func(summary string, attrs ...diag.Attr) {
		lines = append(lines, diag.Diagnostic{Code: diag.CodeExplained, Summary: summary,
			Attrs: append([]diag.Attr{diag.Str("resource", name)}, attrs...)})
	}
	file := dir + "/" + d.File
	say(fmt.Sprintf("%s has the kind %s, and is defined in %s", name, d.Kind, file), diag.Str("kind", d.Kind), diag.Str("source", file))
	in := places(defs)
	hasSettings := false
	for _, f := range k.Schema().Fields {
		if f.RdkDefault == nil {
			continue
		}
		hasSettings = true
		for _, g := range group(in, func(typ string) []settings.Value { return table.Why(d, f, typ) }) {
			won := g.values[0]
			about := append(attrs(dir, d, won), diag.Str("setting", f.Name), diag.Str(in.attr, strings.Join(g.in, ",")))
			if won.Value == nil { // only for types that no environment has yet
				say(fmt.Sprintf("%s has no value in %s: size %q in %s/%s gives none, so rdk apply will refuse such an environment",
					f.Name, g.where(in), won.Source.Size, dir, won.Source.File), about...)
				continue
			}
			text := fmt.Sprintf("%s is %v in %s: %s", f.Name, won.Value, g.where(in), source(dir, d, won.Source))
			var lost []string
			for _, v := range g.values[1:] {
				lost = append(lost, fmt.Sprintf("%v (%s)", v.Value, source(dir, d, v.Source)))
			}
			if len(lost) > 0 {
				text += ", in place of " + settings.And(lost)
			}
			say(text, about...)
		}
	}
	if !hasSettings {
		say(fmt.Sprintf("no policy can give a value to a resource of this kind: each setting is as %s says, or is rdk's own default", file))
	}
	if hasSettings && in.attr == "types" {
		say("there are no environments yet, so this is by type of environment")
	}
	say("its names in AWS and its connections are in rdk-managed/README.md, after rdk apply")
	return lines, warnings, nil
}

// find is the definition of a resource, or an error that lists all there are.
func find(defs []parse.Definition, dir, name string) (parse.Definition, kind.Kind, error) {
	var known []string
	summary := ""
	for _, d := range defs {
		k, _ := kind.Lookup(d.Kind)
		if _, ok := k.(kind.Module); ok {
			if d.Name == name {
				return d, k, nil
			}
			known = append(known, d.Name)
		} else if d.Name == name {
			summary = fmt.Sprintf("%q is not a resource: its kind is %s (%s/%s)", name, d.Kind, dir, d.File)
		}
	}
	slices.Sort(known)
	if summary == "" {
		summary = fmt.Sprintf("there is no resource called %q", name)
		if near, ok := parse.Nearest(name, known); ok {
			summary += fmt.Sprintf("; did you mean %q?", near)
		}
	}
	hint := "the resources are " + settings.And(known)
	switch len(known) {
	case 0:
		hint = "there are none yet: add a definition in " + dir + "/"
	case 1:
		hint = "the only resource is " + known[0]
	}
	return parse.Definition{}, nil, diag.New(diag.Diagnostic{Code: diag.CodeResourceUnknown, Summary: summary, Hint: hint})
}

// where is all the environments, or all the types while there are none.
type where struct {
	attr string // "environments" or "types"
	all  []naming.Environment
}

func places(defs []parse.Definition) where {
	out := where{attr: "environments"}
	for _, d := range defs {
		if d.Kind == "environment" {
			out.all = append(out.all, environment.FromAttrs(d.Attrs))
		}
	}
	slices.SortFunc(out.all, func(a, b naming.Environment) int { return strings.Compare(a.Name, b.Name) })
	if len(out.all) == 0 {
		out.attr = "types"
		for _, typ := range settings.Types {
			out.all = append(out.all, naming.Environment{Name: typ, Type: typ})
		}
	}
	return out
}

// same is the environments in which a setting has one value for the same reasons.
type same struct {
	in     []string
	values []settings.Value // the first holds
}

func (s same) where(in where) string {
	if len(s.in) == len(in.all) {
		return "every environment"
	}
	return settings.And(s.in)
}

func group(in where, why func(typ string) []settings.Value) []same {
	var out []same
	for _, e := range in.all {
		values := why(e.Type)
		i := slices.IndexFunc(out, func(s same) bool { return reflect.DeepEqual(s.values, values) })
		if i < 0 {
			out = append(out, same{values: values})
			i = len(out) - 1
		}
		out[i].in = append(out[i].in, e.Name)
	}
	return out
}

// source is where a value came from, in words.
func source(dir string, d parse.Definition, s settings.Source) string {
	switch {
	case s == settings.Source{}:
		return "rdk's own default"
	case s.Size != "":
		return fmt.Sprintf("size %q in %s/%s, under %s", s.Size, dir, s.File, s.Key)
	case s.Key != "":
		return fmt.Sprintf("a default in %s/%s, under %s", dir, s.File, s.Key)
	}
	return "from " + dir + "/" + d.File
}

// attrs is a value and its source for a script. With no source it is rdk's own
// default. (The key "file" is the logger's own.)
func attrs(dir string, d parse.Definition, v settings.Value) []diag.Attr {
	var out []diag.Attr
	switch value := v.Value.(type) {
	case nil: // a size with none
	case int:
		out = append(out, diag.Int("value", value))
	default:
		out = append(out, diag.Str("value", fmt.Sprint(value)))
	}
	for _, a := range []struct{ key, value string }{{"size", v.Source.Size}, {"key", v.Source.Key}} {
		if a.value != "" {
			out = append(out, diag.Str(a.key, a.value))
		}
	}
	if v.Source.File != "" {
		out = append(out, diag.Str("source", dir+"/"+v.Source.File))
	}
	return out
}
