package settings

import (
	"fmt"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/policy"
	"github.com/jarrod-lowe/rdk/internal/parse"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// What is recorded of each definition, in its log and its traces (DD-90).

// helperKind is in the place of a kind for a function of rdk's own (kind.HelperUser), which has a log and no
// definition. No kind can have this name.
const helperKind = "rdk's own function"

// helpers is a definition for each function of rdk's own that defs need, by what the root calls its module. So its
// log follows the project's defaults, as every other does.
func helpers(defs []parse.Definition) []parse.Definition {
	var kinds []kind.Kind
	for _, d := range defs {
		if k, ok := kind.Lookup(d.Kind); ok {
			kinds = append(kinds, k)
		}
	}
	var out []parse.Definition
	for _, h := range kind.HelpersOf(kinds) {
		out = append(out, parse.Definition{Kind: helperKind, Name: h.Call()})
	}
	return out
}

// recordItems is the settings of d's log and of its traces.
func recordItems(k kind.Kind, d parse.Definition) []item {
	has, _ := kind.RecordsOf(k, d.Attrs)
	var out []item
	if has.Logs {
		out = logItems(said(d.Logs), at(d.Logs), has.Levels)
	}
	if has.Traces {
		out = append(out, entryItems(schema.InputTraces, policy.TraceField(), said(d.Traces), at(d.Traces))...)
	}
	return out
}

// logItems is the settings of a log that asks for an entry by a name, at a field. Without levels there is no lowest one.
func logItems(name, at string, levels bool) []item {
	var out []item
	for _, i := range entryItems(schema.InputLogs, policy.LogField(), name, at) {
		if levels || i.field.Name != schema.LowestLevel {
			out = append(out, i)
		}
	}
	return out
}

func entryItems(input string, asks schema.Field, name, at string) []item {
	var out []item
	for _, s := range asks.Entry {
		out = append(out, item{path: []string{input, s.Name}, field: s, entry: asks.EntryBlock(), beside: asks.Entry,
			use: &schema.EntryUse{About: input, Field: asks, Name: name, At: at, To: []string{input}}})
	}
	return out
}

func said(r *parse.Recording) string {
	if r == nil {
		return ""
	}
	return r.Policy
}

func at(r *parse.Recording) string {
	if r == nil {
		return ""
	}
	return r.Place.Field
}

// lineOf is the line where d names the entry, if that is known.
func lineOf(d parse.Definition, use schema.EntryUse) int {
	for _, r := range []*parse.Recording{d.Logs, d.Traces} {
		if r != nil && r.Place.Field == use.At {
			return r.Place.Line
		}
	}
	return 0
}

// checkRecords refuses a $logs or a $traces of a definition that has no log or no traces, though others of its kind may.
func checkRecords(d parse.Definition) []diag.Diagnostic {
	k, _ := kind.Lookup(d.Kind)
	has, _ := kind.RecordsOf(k, d.Attrs)
	var ds []diag.Diagnostic
	check := func(name string, r *parse.Recording, there bool, why string) {
		if r == nil || there {
			return
		}
		field := "connections." + name
		ds = append(ds, diag.Diagnostic{Code: diag.CodeBadConnections, File: d.File, At: r.Place.Line, Field: field,
			Summary: fmt.Sprintf("%q is for something that %q (kind %q) does not have: %s", field, d.Name, d.Kind, why),
			Hint:    "remove it. What has " + name + ": " + parse.WhatRecords(name)})
	}
	check(schema.LogsName, d.Logs, has.Logs, has.NoLogs)
	check(schema.TracesName, d.Traces, has.Traces, has.NoTraces)
	return ds
}
