package parse

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/kind"
	"github.com/jarrod-lowe/rdk/internal/reasons"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// OutputName is where a function says which data its result is, among its connections. No resource can have
// such a name.
const OutputName = "$output"

const statementExample = "write { " + schema.DataClassification + ": internal, " + schema.LoweredFrom + ": protected, " + schema.ClassificationReason + ": Only the IDs of threads that changed }"

// takeStatement takes out of an entry of `connections` what it says of the data that it carries, and checks its
// form. The entry can be shared through a YAML alias, so the rest is a copy.
func takeStatement(file, field string, entry map[string]any, line int) (*schema.DataStatement, map[string]any, error) {
	fields := schema.DataStatementFields()
	var names []string
	for _, f := range fields {
		names = append(names, f.Name)
	}
	said, rest := map[string]any{}, maps.Clone(entry)
	for _, key := range slices.Sorted(maps.Keys(entry)) {
		if slices.Contains(names, key) {
			said[key] = entry[key]
			delete(rest, key)
		} else if near, ok := Nearest(key, names); ok {
			// The setting of a target would be reported by the resolver, with the target's settings only.
			return nil, nil, diag.New(diag.Diagnostic{Code: diag.CodeUnknownField, File: file, At: line, Field: field + "." + key,
				Summary: fmt.Sprintf("unknown field %q for a connection; did you mean %q?", field+"."+key, near), Hint: statementExample})
		}
	}
	if len(said) == 0 {
		return nil, entry, nil
	}
	if one, ok := said[schema.LoweredFrom].(string); ok {
		said[schema.LoweredFrom] = []any{one}
	}
	attrs, err := checkFields(file, field, "what a connection says of its data", fields, said)
	if err != nil {
		return nil, nil, err
	}
	out := &schema.DataStatement{Place: schema.Place{Line: line, Field: field + "." + schema.DataClassification}}
	out.Class, _ = attrs[schema.DataClassification].(string)
	out.LoweredFrom, _ = attrs[schema.LoweredFrom].([]string)
	if reason, given := attrs[schema.ClassificationReason].(string); given {
		problem, hint := "", ""
		if found := reasons.Check(reason); len(found) > 0 {
			problem, hint = found[0].Text, found[0].Hint
		} else if reasons.Hidden(reason) {
			problem, hint = "must be one line with no control, invisible or bidirectional character", "write it again on one line"
		}
		if problem != "" {
			at := field + "." + schema.ClassificationReason
			if hint == "" {
				hint = "say why the data here is of this classification: the generated README shows it to whoever reviews the project"
			}
			return nil, nil, diag.New(diag.Diagnostic{Code: diag.CodeFieldBadFormat, File: file, At: line, Field: at, Summary: fmt.Sprintf("%q %s", at, problem), Hint: hint})
		}
		out.Reason = strings.TrimSpace(reason)
	}
	return out, rest, nil
}

// oneEntry is the one mapping in the list of a name such as $output, or a code and what is wrong with the list. why
// is why there is only one.
func oneEntry(value any, why string) (entry map[string]any, code, problem string) {
	list, ok := value.([]any)
	switch {
	case !ok:
		return nil, diag.CodeBadConnections, "must be a list with one mapping, got " + showValue(value)
	case len(list) == 0:
		return nil, diag.CodeConnectionEmpty, "has no entries"
	case len(list) > 1:
		return nil, diag.CodeConnectionMultiple, fmt.Sprintf("has %d entries, and %s", len(list), why)
	}
	if entry, ok = list[0].(map[string]any); !ok {
		return nil, diag.CodeBadConnections, "must be a list with one mapping, got " + showValue(list[0]) + " in it"
	}
	return entry, "", ""
}

// parseOutput takes $output out of the value of `connections`, and reads it. The rest is a copy, if there is one.
func parseOutput(file string, k kind.Kind, raw any, lines map[string]int) (*schema.DataStatement, any, error) {
	all, _ := raw.(map[string]any)
	value, there := all[OutputName]
	if !there {
		return nil, raw, nil
	}
	field := connectionsField + "." + OutputName
	bad := func(code, format string, args ...any) (*schema.DataStatement, any, error) {
		return nil, nil, diag.New(diag.Diagnostic{Code: code, File: file, At: lines[OutputName], Field: field,
			Summary: fmt.Sprintf("%q "+format, append([]any{field}, args...)...),
			Hint:    "write " + OutputName + ": [ " + strings.TrimPrefix(statementExample, "write ") + " ]"})
	}
	if _, ok := k.(kind.OutputStater); !ok {
		return nil, nil, diag.New(diag.Diagnostic{Code: diag.CodeBadConnections, File: file, At: lines[OutputName], Field: field,
			Summary: fmt.Sprintf("%q is for the result of a function, and this is of the kind %q", field, k.Name()),
			Hint:    "remove it, or say on the connection which data it carries, with " + schema.DataClassification})
	}
	entry, code, problem := oneEntry(value, "a function has one result")
	if code != "" {
		return bad(code, "%s", problem)
	}
	said, rest, err := takeStatement(file, field+"[0]", entry, lines[OutputName])
	if err != nil {
		return nil, nil, err
	}
	if len(rest) > 0 {
		return bad(diag.CodeUnknownField, "has no field %q: it says only which data the result is", slices.Sorted(maps.Keys(rest))[0])
	}
	if said == nil {
		return bad(diag.CodeMissingField, "says nothing")
	}
	all = maps.Clone(all)
	delete(all, OutputName)
	return said, all, nil
}
