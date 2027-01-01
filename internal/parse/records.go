package parse

import (
	"fmt"
	"maps"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/kind/encryptionkey"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// Recording is what a definition says of its log or of its traces, in the one entry of $logs or $traces (DD-90).
type Recording struct {
	// Policy is the entry of a policy/logs or a policy/traces that it names, or empty.
	Policy string
	// Stated is which data is in there, if that is not what the definition is prepared for.
	Stated *schema.DataStatement
	// Key is the encryption-key that the log has, or empty for one of AWS's. Traces never have one (DD-90).
	Key   string
	Place schema.Place // of Policy, or of the entry if it names none
}

// whatRecords is what has each of the two, for a message. A test over the registry compares it with the kinds.
var whatRecords = map[string]string{
	schema.LogsName:   "a lambda, an http-api, a scheduled-tests, a stepfunction of the type express, and a dynamodb-table that sends events",
	schema.TracesName: "only a lambda",
}

// KeyReference is the log's reference to its key, as a store has one to its own (DD-84).
func (r *Recording) KeyReference() (offer.Reference, bool) {
	if r == nil || r.Key == "" {
		return offer.Reference{}, false
	}
	return encryptionkey.LogReference(r.Key, connectionsField+"."+schema.LogsName+"[0]."+schema.EncryptionKey), true
}

// WhatRecords is which definitions have $logs or $traces, in words.
func WhatRecords(name string) string { return whatRecords[name] }

// checkRecorder refuses $logs and $traces in a definition of a kind that can never have them. Whether this one of
// another kind has them can depend on its connections, so that is for internal/settings.
func checkRecorder(file string, k kind.Kind, conns any, raw []byte) error {
	all, _ := conns.(map[string]any)
	if _, ok := k.(kind.Recorder); ok {
		return nil
	}
	for _, name := range []string{schema.LogsName, schema.TracesName} {
		if _, there := all[name]; !there {
			continue
		}
		return diag.New(diag.Diagnostic{Code: diag.CodeBadConnections, File: file, At: keyLines(raw, connectionsField)[name], Field: connectionsField + "." + name,
			Summary: fmt.Sprintf("%q is for what rdk records of a definition, and not for one of the kind %q", connectionsField+"."+name, k.Name()),
			Hint:    "remove it. What has " + name + ": " + whatRecords[name]})
	}
	return nil
}

// parseRecording takes $logs or $traces out of the value of `connections`, and reads it. field is the one with which
// it names an entry of a policy, and more are the others, beside those of a statement. The rest is a copy, if there is one.
func parseRecording(file, name string, field schema.Field, raw any, lines map[string]int, more ...schema.Field) (*Recording, any, error) {
	all, _ := raw.(map[string]any)
	value, there := all[name]
	if !there {
		return nil, raw, nil
	}
	at, what := connectionsField+"."+name, strings.TrimPrefix(name, "$")
	bad := func(code, problem string) (*Recording, any, error) {
		return nil, nil, diag.New(diag.Diagnostic{Code: code, File: file, At: lines[name], Field: at,
			Summary: fmt.Sprintf("%q %s", at, problem),
			Hint:    "write " + name + ": [ { " + field.Name + ": " + field.Example + " } ], or remove it to have the default policy"})
	}
	entry, code, problem := oneEntry(value, "a definition has one connection to its "+what)
	if code != "" {
		return bad(code, problem)
	}
	stated, rest, err := takeStatement(file, at+"[0]", entry, lines[name])
	if err != nil {
		return nil, nil, err
	}
	attrs, err := checkFields(file, at+"[0]", "the connection to "+what, append([]schema.Field{field}, more...), rest, recordStatementFields()...)
	if err != nil {
		return nil, nil, err
	}
	out := &Recording{Stated: stated, Place: schema.Place{Line: lines[name], Field: at + "[0]"}}
	if out.Policy, _ = attrs[field.Name].(string); out.Policy != "" {
		out.Place.Field += "." + field.Name
	}
	out.Key, _ = attrs[schema.EncryptionKey].(string)
	if stated == nil && out.Policy == "" && out.Key == "" {
		return bad(diag.CodeMissingField, "says nothing")
	}
	all = maps.Clone(all)
	delete(all, name)
	return out, all, nil
}

// recordStatementFields is the names of the fields of a statement, which are right beside the other one.
func recordStatementFields() []string {
	var out []string
	for _, f := range schema.DataStatementFields() {
		out = append(out, f.Name)
	}
	return out
}
