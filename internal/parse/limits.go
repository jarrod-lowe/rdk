package parse

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/jarrod-lowe/rdk/internal/diag"
	"github.com/jarrod-lowe/rdk/internal/offer"
	"github.com/jarrod-lowe/rdk/internal/schema"
)

// limitsField is the reserved field name for what one caller of a definition may do. As
// for connectionsField, parse owns its shape, and the kind only says (by implementing
// kind.Limiter) whether it may be used.
const limitsField = "limits"

// Limit is one entry of `limits:`. The resolver checks its settings, as for a Connection.
type Limit struct {
	Name, Description string
	Values            []offer.LimitValue // sorted by name
	Allow             []Connection       // sorted by target, then by entry
	Line              int                // of its name in the file; 0 when unknown
}

// The rules for names of values, claims and fields. A name has to be good for a placeholder
// (package lambdalimits has the same rule), and none may be able to end one.
var (
	valueNamePattern  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)
	claimPattern      = regexp.MustCompile(`^[!-~]+$`)
	inputFieldPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)
)

// Placeholder is where a caller's value goes in a setting of a limit: ${name}.
var Placeholder = regexp.MustCompile(`\$\{([^{}]*)\}`)

const limitsExample = "write limits: { <name>: { description: <words>, values: { user: { from: token.sub } }, allow: { <target>: [ { <setting>: <value> } ] } } }"

// parseLimits checks the shape of a definition's `limits`, and where each value comes from.
// Everything is visited in sorted order, for the same reason as in parseConnections.
func parseLimits(file string, raw any, yaml []byte) ([]Limit, error) {
	bad := func(field, format string, args ...any) error {
		return diag.New(diag.Diagnostic{
			Code: diag.CodeBadLimits, File: file, Field: field,
			Summary: fmt.Sprintf("%q "+format, append([]any{field}, args...)...),
			Hint:    limitsExample,
		})
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, bad(limitsField, "must be a mapping of names to limits, got %s", showValue(raw))
	}
	if len(m) == 0 {
		return nil, bad(limitsField, "has no limits: add one, or remove it")
	}
	lines := keyLines(yaml, limitsField)
	var out []Limit
	for _, name := range slices.Sorted(maps.Keys(m)) {
		field := limitsField + "." + name
		if !identifierPattern.MatchString(name) {
			return nil, bad(field, "is not a legal name; names are lowercase letters, digits and dashes, starting with a letter and not ending with a dash")
		}
		entry, ok := m[name].(map[string]any)
		if !ok {
			return nil, bad(field, "must be a mapping, got %s", showValue(m[name]))
		}
		words := maps.Clone(entry)
		delete(words, "values")
		delete(words, "allow")
		attrs, err := checkFields(file, field, fmt.Sprintf("field %q", field), []schema.Field{
			{Name: "description", Type: schema.StringType, Required: true, Description: "what a caller may do, in words", Example: "The caller's own folder"},
		}, words, "values", "allow")
		if err != nil {
			return nil, err
		}
		limit := Limit{Name: name, Line: lines[name]}
		limit.Description, _ = attrs["description"].(string)

		for _, part := range []struct{ name, is, example string }{
			{"values", "the values of the caller that the limit uses", "{ user: { from: token.sub } }"},
			{"allow", "what the caller may do, by connection", "{ uploads: [ { profile: read-only } ] }"},
		} {
			if _, there := entry[part.name]; !there {
				return nil, diag.New(diag.Diagnostic{
					Code: diag.CodeMissingField, File: file, Field: field + "." + part.name,
					Summary: fmt.Sprintf("field %q has required field %q — %s", field, field+"."+part.name, part.is),
					Hint:    "example: " + part.example,
				})
			}
		}
		if limit.Values, err = parseLimitValues(file, field+".values", entry["values"], bad); err != nil {
			return nil, err
		}
		limit.Allow, err = parseEntries(file, field+".allow", entry["allow"], keyLines(yaml, limitsField, name, "allow"), bad, func(target string, entries int) error {
			if entries == 0 {
				return bad(field+".allow."+target, "has no entries: write `- {}` to take the target's defaults, or remove it")
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if len(limit.Allow) == 0 {
			return nil, bad(field+".allow", "allows nothing: name one or more of the connections")
		}
		out = append(out, limit)
	}
	return out, nil
}

func parseLimitValues(file, field string, raw any, bad func(field, format string, args ...any) error) ([]offer.LimitValue, error) {
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, bad(field, "must be a mapping of names to where each comes from, got %s", showValue(raw))
	}
	if len(m) == 0 {
		return nil, bad(field, "has no value, so the limit would be the same for every caller, which a connection already is")
	}
	var out []offer.LimitValue
	for _, name := range slices.Sorted(maps.Keys(m)) {
		at := field + "." + name
		if !valueNamePattern.MatchString(name) {
			return nil, bad(at, "is not a name for a value: a letter, and then letters, digits, _ and -")
		}
		entry, ok := m[name].(map[string]any)
		if !ok {
			return nil, bad(at, "must say where the value comes from, as in { from: token.sub }, got %s", showValue(m[name]))
		}
		if from, ok := entry["from"].(map[string]any); ok && from["rows"] != nil {
			return nil, notSupportedYet(file, at+".from", `"from: rows", for ids in the caller's rows of a table,`)
		}
		attrs, err := checkFields(file, at, fmt.Sprintf("field %q", at), []schema.Field{
			{Name: "from", Type: schema.StringType, Required: true, Description: "where the value comes from", Example: "token.sub"},
		}, entry)
		if err != nil {
			return nil, err
		}
		value, err := limitSource(file, at+".from", attrs["from"].(string))
		if err != nil {
			return nil, err
		}
		value.Name = name
		out = append(out, value)
	}
	return out, nil
}

// limitSource reads a value's `from`.
func limitSource(file, field, from string) (offer.LimitValue, error) {
	source, detail, _ := strings.Cut(from, ".")
	if source == "rows" {
		return offer.LimitValue{}, notSupportedYet(file, field, `"from: rows", for ids in the caller's rows of a table,`)
	}
	fail := func(why, hint string) (offer.LimitValue, error) {
		return offer.LimitValue{}, diag.New(diag.Diagnostic{
			Code: diag.CodeLimitSourceUnknown, File: file, Field: field,
			Summary: fmt.Sprintf("%q cannot be %q: %s", field, from, why), Hint: hint,
		})
	}
	v := offer.LimitValue{Source: offer.LimitSource(source), Detail: detail}
	switch v.Source {
	case offer.FromToken:
		if !claimPattern.MatchString(detail) {
			return fail("it names no claim of the token", "write token. and the claim, as in token.sub")
		}
	case offer.FromCaller:
		if detail != "role" {
			return fail("only the caller's role is known for certain", "write caller.role; whoever assumes a role chooses the name of the session")
		}
	case offer.FromInput:
		if !inputFieldPattern.MatchString(detail) {
			return fail("it names no field at the top level of the input", "write input. and one name, as it is in the JSON")
		}
	default:
		return fail("there is no such source"+didYouMean(source, []string{"token", "caller", "input"}),
			"write token.<claim>, caller.role or input.<field>; a path, a query, a header and a body are what the caller types, so none can say who it is")
	}
	return v, nil
}

// ValidateLimitSettings is ValidateSettings for an entry of a limit: a setting that the
// target marks (schema.Field.InLimit) may hold placeholders, in each item if it is a list. The
// other rules for the setting apply to it with an x in place of each. Whether the values exist
// is not checked.
func ValidateLimitSettings(file, prefix string, fields []schema.Field, doc map[string]any) (map[string]any, error) {
	return checkWithPlaceholders(file, prefix, "this entry", fields, doc)
}

func checkWithPlaceholders(file, prefix, subject string, fields []schema.Field, doc map[string]any) (map[string]any, error) {
	fields = slices.Clone(fields)
	filled := maps.Clone(doc)
	repeats := map[string]schema.Field{}
	for i, f := range fields {
		if !f.InLimit {
			continue
		}
		switch given := doc[f.Name].(type) {
		case string:
			filled[f.Name] = Placeholder.ReplaceAllString(given, "x")
		case []any:
			items := slices.Clone(given)
			for j, item := range items {
				if text, ok := item.(string); ok {
					items[j] = Placeholder.ReplaceAllString(text, "x")
				}
			}
			filled[f.Name] = items
			// Two items can differ only in their placeholders.
			repeats[f.Name] = f
			fields[i].Unique = false
		}
	}
	out, err := checkFields(file, prefix, subject, fields, filled)
	if err != nil {
		return nil, err
	}
	for _, f := range fields {
		if _, given := doc[f.Name]; !given || !f.InLimit {
			continue
		}
		asWritten := Texts(doc[f.Name])
		list, isList := repeats[f.Name]
		if !isList {
			out[f.Name] = asWritten[0]
			continue
		}
		list.Name = prefix + "." + f.Name
		if err := checkRepeats(file, list, asWritten); err != nil {
			return nil, err
		}
		out[f.Name] = asWritten
	}
	return out, nil
}

// Texts is what a setting says that can hold placeholders: its text, or those of a list, as
// a file has them or as they are once checked. Any other setting has none.
func Texts(setting any) []string {
	switch s := setting.(type) {
	case string:
		return []string{s}
	case []string:
		return s
	case []any:
		var out []string
		for _, item := range s {
			if text, ok := item.(string); ok {
				out = append(out, text)
			}
		}
		return out
	}
	return nil
}
